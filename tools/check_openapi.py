#!/usr/bin/env python3
"""Offline OpenAPI structure, reference and real-response contract checks."""
import argparse
import hashlib
import json
import re
from pathlib import Path
from urllib.parse import unquote
from api_routes import policies, read_sources, request_types
from ci_inputs import input_roots, read_ci_text
from jsonschema import Draft202012Validator, FormatChecker

ROOT = Path(__file__).resolve().parent.parent
META_SHA256 = "da01ba28852cac0de53893797cb8d1942bc3b05084f526dcc216717dec314ed0"
METHODS = {"get", "put", "post", "delete", "options", "head", "patch", "trace"}


def read_json(path):
    def unique(pairs):
        out = {}
        for key, value in pairs:
            if key in out:
                raise ValueError(f"duplicate JSON key: {key}")
            out[key] = value
        return out
    return json.loads(read_ci_text(path, input_roots(ROOT / "api")), object_pairs_hook=unique)


def pointer(doc, ref):
    if not ref.startswith("#/"):
        raise ValueError(f"external or unsupported reference: {ref}")
    item = doc
    for key in unquote(ref[2:]).split("/"):
        key = key.replace("~1", "/").replace("~0", "~")
        item = item[int(key)] if isinstance(item, list) else item[key]
    return item


def walk(item):
    yield item
    if isinstance(item, dict):
        for value in item.values():
            yield from walk(value)
    elif isinstance(item, list):
        for value in item:
            yield from walk(value)


def check_document(doc, meta):
    Draft202012Validator(meta).validate(doc)
    for item in walk(doc):
        if isinstance(item, dict):
            for name in ("$ref", "$dynamicRef"):
                if name in item:
                    pointer(doc, item[name])
    for name, schema in doc.get("components", {}).get("schemas", {}).items():
        Draft202012Validator.check_schema(schema)
    operations, ids = 0, set()
    for path, path_item in doc["paths"].items():
        for method, operation in path_item.items():
            if method not in METHODS:
                continue
            operations += 1
            # operationIds are the SDK method names: present, identifiers, unique.
            op_id = operation.get("operationId", "")
            if not re.fullmatch(r"[A-Za-z][A-Za-z0-9_]*", op_id) or op_id in ids:
                raise ValueError(f"missing, invalid or duplicate operationId: {method} {path} (run python3 tools/update_api_contracts.py)")
            ids.add(op_id)
            parameters = path_item.get("parameters", []) + operation.get("parameters", [])
            resolved = [pointer(doc, p["$ref"]) if "$ref" in p else p for p in parameters]
            identities = [(p["in"], p["name"]) for p in resolved]
            if len(identities) != len(set(identities)):
                raise ValueError(f"duplicate parameter: {method} {path}")
            expected = set(re.findall(r"\{([^}]+)\}", path))
            actual = {p["name"] for p in resolved if p["in"] == "path" and p.get("required")}
            if expected != actual:
                raise ValueError(f"path parameter mismatch: {method} {path}: {expected} != {actual}")
            for item in walk(operation):
                if isinstance(item, dict) and "schema" in item:
                    Draft202012Validator.check_schema(item["schema"])
    return operations


def check_requests(doc, scopes, types):
    """A route that reads a JSON or multipart body must describe one, and a route
    that reads its scope from the query must list it: otherwise the generated SDK
    method cannot send what the handler requires."""
    def canonical(route):
        return re.sub(r"\{[^}]*\}", "{}", route)
    operations = {canonical(method.upper() + " " + path): (operation, item.get("parameters", []))
                  for path, item in doc["paths"].items() for method, operation in item.items() if method in METHODS}
    bodies = {r for r, scope in scopes.items() if scope in ("routeJSON", "routeMultipart")} | {r for r in types if not r.startswith("GET ")}
    problems = []
    for route in sorted(bodies | set(scopes)):
        operation, shared = operations.get(canonical(route), (None, []))
        if operation is None:
            continue  # TestOpenAPIRouteCoverage reports undocumented routes
        if route in bodies and not operation.get("requestBody", {}).get("content"):
            problems.append(f"{route}: no requestBody (run python3 tools/update_api_contracts.py, or describe it by hand)")
        if scopes.get(route) == "routeQuery":
            resolved = [pointer(doc, p["$ref"]) if "$ref" in p else p for p in shared + operation.get("parameters", [])]
            listed = {p["name"] for p in resolved if p["in"] == "query" and p.get("required")}
            if missing := {"workspace_id", "project_id"} - listed:
                problems.append(f"{route}: required query parameters not listed: {sorted(missing)}")
    if problems:
        raise ValueError("requests the SDK cannot send:\n  " + "\n  ".join(problems))


def validate_value(doc, schema, value):
    bound = {**doc, **schema}
    Draft202012Validator(bound, format_checker=FormatChecker()).validate(value)


def check_cases(doc, cases, require_management=False):
    successful, anonymous = set(), set()
    for case in cases:
        method, path = case["operation"].split(" ", 1)
        operation = doc["paths"][path][method.lower()]
        response = operation["responses"][str(case["status"]) ]
        if "$ref" in response:
            response = pointer(doc, response["$ref"])
        schema = response["content"]["application/json"]["schema"]
        validate_value(doc, schema, case["body"])
        if case["status"] == 401:
            anonymous.add(case["operation"])
        if case["status"] == 200:
            successful.add(case["operation"])
            if "request" in case:
                request = operation["requestBody"]["content"]["application/json"]["schema"]
                validate_value(doc, request, case["request"])
            if "query" in case:
                check_query(doc, operation, case["query"])
    if require_management:
        expected = {method.upper() + " " + path for path, item in doc["paths"].items() for method, op in item.items() if isinstance(op, dict) and op.get("x-go-contract")}
        if expected - successful or expected - anonymous:
            raise ValueError(f"incomplete real management coverage: successful={sorted(expected-successful)}, anonymous={sorted(expected-anonymous)}")
    return len(cases)


def check_query(doc, operation, query):
    for param in operation.get("parameters", []):
        if "$ref" in param:
            param = pointer(doc, param["$ref"])
        if param["in"] != "query":
            continue
        values = query.get(param["name"], [])
        if not values:
            if param.get("required"):
                raise ValueError(f"missing actual query parameter: {param['name']}")
            continue
        if len(values) != 1:
            raise ValueError(f"duplicate actual query parameter: {param['name']}")
        value = int(values[0]) if param["schema"].get("type") == "integer" else values[0]
        validate_value(doc, param["schema"], value)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--spec", type=Path, default=ROOT / "api/openapi.yaml")
    parser.add_argument("--cases", type=Path)
    args = parser.parse_args()
    meta_path = ROOT / "api/schema/openapi-3.1-2022-10-07.json"
    if hashlib.sha256(meta_path.read_bytes()).hexdigest() != META_SHA256:
        raise ValueError("pinned official OpenAPI schema changed")
    doc = read_json(args.spec)
    count = check_document(doc, read_json(meta_path))
    sources = read_sources()
    check_requests(doc, policies(sources), request_types(sources))
    cases = check_cases(doc, read_json(args.cases), require_management=True) if args.cases else 0
    print(f"OpenAPI: {count} operations, references and schemas valid; {cases} real HTTP responses and successful request bodies validated")


if __name__ == "__main__":
    main()
