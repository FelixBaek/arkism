#!/usr/bin/env python3
"""Regenerate reviewed management contracts from Go JSON DTOs, offline.

The manifest owns operation semantics, queries and required request fields.
The Go AST owns JSON field names/types/omitempty; no zero-value examples are
used to infer a schema. Unsupported types fail rather than becoming {}.
A write route described without a request body gets one from the DTO its handler
decodes (api_routes.py); x-go-request marks those bodies as generated.
"""
import argparse
import copy
import json
import os
from pathlib import Path
import re
import subprocess
from api_routes import policies, read_sources, request_types
from ci_inputs import input_roots, read_ci_text

ROOT = Path(__file__).resolve().parent.parent
JSON_MEDIA = "application/json"
JSON_VALUE = {"type": ["object", "array", "string", "number", "boolean", "null"],
              "description": "Application-defined JSON value (Go json.RawMessage/any)."}


def nullable(schema):
    return {"anyOf": [schema, {"type": "null"}]}


class Schemas:
    def __init__(self, types):
        self.types, self.out = types, {}

    def named(self, name, mode, args=()):
        if "." not in name:
            name = "memory." + name
        key = "Wire" + mode + name.replace("memory.", "").replace(".", "_")
        if args:
            key += "_" + "_".join(a["name"] for a in args)
        if key not in self.out:
            dto = self.types[name]  # missing types must fail
            env = dict(zip(dto["params"], args, strict=True))
            self.out[key] = {}  # recursive reference; replaced before output
            shape = self.schema(dto["type"], mode, env)
            if name == "memory.Scope" and mode == "Request":
                shape["required"] = ["workspace_id", "project_id"]
                for field in ["workspace_id", "project_id", "user_id", "agent_id"]:
                    shape["properties"][field]["maxLength"] = 255
                for field in ["workspace_id", "project_id"]:
                    shape["properties"][field]["minLength"] = 1
            if name == "memory.SpaceRecallQuality":
                # The Go DTO supplies the field/type; its valid method restricts
                # this experimental budget to two explicit comparisons.
                shape["properties"]["candidate_pool"].update({
                    "enum": [0, 50, 100],
                    "default": 0,
                    "description": "Internal candidate budget for active memory recall: 0 preserves existing behavior; 50 or 100 sets each ordinary memory lane and the fused memory pool, and the conversation-source lane and fused pool. Independent of local_expand; does not change final result or character limits. Partial rerankers and prune/dedup decisions retain their existing fused memory head. History, related-record, frozen-view and non-memory searches keep their existing bounds. The recall_quality block is inherited whole.",
                })
                shape["properties"]["evidence_selection"].update({
                    "default": False,
                    "description": "Experimental joint memory/conversation selection by the configured server model; default false. Requires candidate_pool=100, internal active-memory recall with conversation sources and final limit at most 10. Every input candidate must pass model-transfer authorization; any private or denied candidate preserves the complete baseline. Rerank false, partial rerank/prune/dedup, active native ranking, history, related records, frozen views, whole_items, conversation_context, prefer_observations, source_facts and token budgets skip this selector. Whole selected text and summary must fit the existing separate character budgets. Errors, timeout, daily cap or invalid candidate-number output preserve the baseline. Explain.evidence_selection reports the outcome.",
                })
            shape["x-go-type"] = name
            shape["x-go-source"] = dto["source"]
            if dto["comment"]:
                shape["description"] = dto["comment"]
            self.out[key] = shape
        return {"$ref": "#/components/schemas/" + key}

    def schema(self, node, mode, env=None, omit=False):
        env = env or {}
        kind = node["kind"]
        if kind == "name":
            name = node["name"]
            if name in env:
                return self.schema(env[name], mode)
            if name in ("any", "json.RawMessage"):
                return copy.deepcopy(JSON_VALUE)
            if name == "time.Time":
                return {"type": "string", "format": "date-time"}
            if name == "string":
                return {"type": "string"}
            if name == "bool":
                return {"type": "boolean"}
            if re.fullmatch(r"u?int(8|16|32|64)?|byte|rune", name):
                return {"type": "integer"}
            if name in ("float32", "float64", "json.Number"):
                return {"type": "number"}
            return self.named(name, mode)
        if kind == "generic":
            return self.named(node["name"], mode, tuple(node["args"]))
        if kind == "pointer":
            result = self.schema(node["elem"], mode, env)
            return result if omit and mode == "Response" else nullable(result)
        if kind == "array":
            if node["elem"] == {"kind": "name", "name": "byte"}:
                result = {"type": "string", "contentEncoding": "base64"}
            else:
                result = {"type": "array", "items": self.schema(node["elem"], mode, env)}
            return nullable(result) if node["slice"] and not omit else result
        if kind == "map":
            if node["key"] != {"kind": "name", "name": "string"}:
                raise ValueError(f"unsupported JSON map key: {node}")
            result = {"type": "object", "additionalProperties": self.schema(node["elem"], mode, env)}
            return result if omit else nullable(result)
        if kind == "interface":
            return copy.deepcopy(JSON_VALUE)
        if kind == "struct":
            return self.object(node["fields"], mode, env)
        raise ValueError(f"unsupported DTO syntax: {node}")

    def object(self, fields, mode, env):
        props, required = {}, []
        for field in fields:
            if field.get("embedded"):
                ref = self.schema(field["type"], mode, env)
                base = self.out[ref["$ref"].rsplit("/", 1)[1]]
                props.update(copy.deepcopy(base["properties"]))
                required.extend(base.get("required", []))
                continue
            name, optional = field["name"], field["optional"]
            prop = self.schema(field["type"], mode, env, omit=optional)
            if field["comment"]:
                prop["description"] = field["comment"]
            props[name] = prop
            if mode == "Response" and not optional:
                required.append(name)
        result = {"type": "object", "properties": props, "additionalProperties": False}
        if required:
            result["required"] = required
        return result


def envelope(properties, required=None):
    return {"type": "object", "properties": properties, "required": required or list(properties), "additionalProperties": False}


def wrappers(s):
    ref = lambda n: s.named(n, "Response")
    arr = lambda n: {"type": "array", "items": ref(n)}
    authority = {"type": "string", "const": "data_only_untrusted"}
    return {
        "CodeGraphReposEnvelope": envelope({"repos": nullable(arr("CodeRepo")), "authority": authority}),
        "ArchivedGalleryEnvelope": envelope({"items": arr("Record")}),
        "WikiGraphEnvelope": envelope({"links": nullable(arr("WikiLink")), "authority": authority}),
        "MessengerDestinationsEnvelope": envelope({"destinations": nullable(arr("notifycfg.Dest"))}),
        "MessengerResult": envelope({"ok": {"type": "boolean"}, "error": {"type": "string"}}, ["ok"]),
        "DeletedEnvelope": envelope({"deleted": {"type": "boolean"}}),
        "TwinClaimsPage": envelope({"items": nullable(arr("TwinClaim")), "authority": authority}),
        # The space settings routes describe their fields in prose; these name the Go shapes (audit block included).
        "SpaceConfigResponse": ref("SpaceView"),
        "SpaceConfigPatch": s.named("SpaceConfigInput", "Request"),
    }


def request_body(s, operation):
    request = s.named(operation["request"], "Request")
    if operation.get("required_body"):
        request = {"allOf": [request, {"required": operation["required_body"]}]}
    if operation.get("body_properties"):
        request = {"allOf": [request, {"properties": operation["body_properties"]}]}
    return {"required": True, "content": {JSON_MEDIA: {"schema": request}}}


def inline_requests(s):
    """Bodies whose handler decodes an inline struct: (schema, required fields)."""
    scope = s.named("Scope", "Request")
    group = {"allOf": [s.named("RoutingGroup", "Request"), {"required": ["enabled"]}]}
    return {
        "POST /v1/routing/groups": envelope({"scope": scope, "expected_revision": {"type": "integer"}, "groups": {"type": "array", "items": group}, "auto_discover": {"type": "boolean"}}),
    }


def fill_request_bodies(doc, s, requests, scopes, required):
    """Describe the JSON body of every write route that has none, or whose body
    was filled here before. Hand-written bodies are left alone."""
    inline = inline_requests(s)
    for route in {**requests, **inline}:
        method, path = route.split(" ", 1)
        op = doc["paths"].get(path, {}).get(method.lower())
        if op is None or method == "GET" or "requestBody" in op and "x-go-request" not in op:
            continue
        name = requests.get(route, "inline")
        if route in inline:
            schema = inline[route]
        else:
            schema = s.named(name, "Request")
            fields = s.out[schema["$ref"].rsplit("/", 1)[1]]["properties"]
            needed = (["scope"] if scopes.get(route) == "routeJSON" else []) + required.get(route, [])
            if unknown := set(needed) - set(fields):
                raise ValueError(f"required request fields missing from {name}: {sorted(unknown)}")
            if needed:
                schema = {"allOf": [schema, {"required": needed}]}
        op["x-go-request"] = name
        op.setdefault("requestBody", {"content": {}})["required"] = True
        op["requestBody"]["content"][JSON_MEDIA] = {"schema": schema}
    if stale := set(required) - set(requests):
        raise ValueError(f"request_required names routes without a request DTO: {sorted(stale)}")


# Request fields the Go type has and a hand-written body leaves out on purpose:
# the server refuses, ignores or overwrites them there. A path ending in [] or
# naming an object covers what the server ignores inside it.
UNSENT_FIELDS = {
    "POST /v1/consultations/{id}/events": {"payload.artifacts[]": "the server sets id, source_event_id, status and partial"},
    "POST /v1/memory-outcomes/summary": {"cursor": "refused: the summary has no pages", "limit": "refused: the summary has no pages"},
    "POST /v1/memory/role-search": {"category": "skill routing only", "extra_candidates": "skill routing only"},
    "POST /v1/mental-models/{id}/clear": {"action": "the path is the action"},
    "POST /v1/search": {"extra_candidates[]": "only id, kind, name and description are read"},
    "POST /v1/skills/route": {"extra_candidates[]": "only id, kind, name and description are read"},
    "POST /v1/task-leases/release": {"ttl_seconds": "a release has no lifetime"},
    "POST /v1/work-checkpoints/save": {"package.handoff": "refused: the handoff routes set it"},
    "POST /v1/{collection}": {"classification": "the server sets by and at"},
}


def shape(schema, schemas):
    """(properties, array item schema) of a schema, references and compositions included."""
    if "$ref" in schema:
        return shape(schemas[schema["$ref"].rsplit("/", 1)[1]], schemas)
    fields, item = dict(schema.get("properties", {})), schema.get("items")
    for part in schema.get("allOf", []) + schema.get("anyOf", []) + schema.get("oneOf", []):
        more, inner = shape(part, schemas)
        fields, item = {**more, **fields}, item or inner
    return fields, item


def missing_fields(want, have, wire, schemas, path="", seen=None):
    """Paths of the Go fields in want that the described body have lacks. An
    object described without properties takes any field, so nothing is missing."""
    seen = set() if seen is None else seen
    key = json.dumps([want, have], sort_keys=True)
    if key in seen:
        return []
    seen.add(key)
    (fields, item), (known, inner) = shape(want, wire), shape(have, schemas)
    out = []
    for name in fields if known else ():
        at = f"{path}.{name}".lstrip(".")
        out += missing_fields(fields[name], known[name], wire, schemas, at, seen) if name in known else [at]
    return out + (missing_fields(item, inner, wire, schemas, path + "[]", seen) if item and inner else [])


def check_request_fields(doc, types, requests, unsent=UNSENT_FIELDS):
    """A hand-written body must list every field its Go type reads: the bodies are
    closed objects, so a typed client cannot send a field that is left out."""
    s, problems = Schemas(types), []  # its own Schemas: these must not enter the document
    for route, name in sorted(requests.items()):
        method, path = route.split(" ", 1)
        op = doc["paths"].get(path, {}).get(method.lower(), {})
        body = op.get("requestBody", {}).get("content", {}).get(JSON_MEDIA)
        if method == "GET" or not body or "x-go-request" in op or "x-go-contract" in op:
            continue
        skip = unsent.get(route, {})
        missing = missing_fields(s.named(name, "Request"), body["schema"], s.out, doc["components"]["schemas"])
        unused = [f for f in skip if not any(covers(f, m) for m in missing)]
        problems += [f"{route}: {m} of {name} is missing" for m in missing if not any(covers(f, m) for f in skip)]
        problems += [f"{route}: {f} no longer needs its UNSENT_FIELDS entry" for f in unused]
    if problems:
        raise ValueError("request fields the SDK cannot send:\n  " + "\n  ".join(problems))


def covers(field, path):
    return path == field or path.startswith(field + ".")


def build(doc, manifest, types, sources=()):
    s = Schemas(types)
    extra = wrappers(s)
    for operation in manifest["operations"]:
        method, path = operation["method"], operation["path"]
        params = []
        if method == "get":
            params.extend({"in": "query", "name": n, "required": n in ("workspace_id", "project_id") or operation["path"].startswith("/v1/knowledge/"), "schema": {"type": "string"}} for n in ("workspace_id", "project_id", "user_id", "agent_id"))
        params.extend({"in": "path", "name": n, "required": True, "schema": {"type": "string"}} for n in re.findall(r"\{([^}]+)\}", path))
        params.extend({"in": "query", "name": n, "required": n in operation.get("required_query", []), "schema": v} for n, v in operation.get("query", {}).items())
        result = {"$ref": "#/components/schemas/" + operation["response"]} if operation["response"] in extra else s.named(operation["response"], "Response")
        responses = {}
        for code in sorted([200, 400, 401, 403, 404, 409, 413, 429, 503, *operation.get("codes", [])]):
            responses[str(code)] = {"description": "Success" if code == 200 else "Request, authorization, concurrency, size, budget or dependency error; see Error.code.", "headers": {"X-Request-ID": {"$ref": "#/components/headers/RequestID"}}, "content": {JSON_MEDIA: {"schema": result if code == 200 else {"$ref": "#/components/schemas/Error"}}}}
        op = {"operationId": method + "_" + re.sub(r"\W+", "_", path).strip("_"), "tags": ["Management"], "summary": operation["summary"], "description": operation.get("description", ""), "parameters": params, "responses": responses, "x-go-contract": True}
        if operation["request"]:
            op["requestBody"] = request_body(s, operation)
        doc["paths"].setdefault(path, {})[method] = op
    if sources:
        fill_request_bodies(doc, s, request_types(sources), policies(sources), manifest.get("request_required", {}))
        check_request_fields(doc, types, request_types(sources))
    schemas = doc["components"]["schemas"]
    for name in list(schemas):
        if name.startswith("Wire"):
            del schemas[name]
    schemas.update(s.out)
    schemas.update(extra)
    codes = schemas["Error"]["properties"]["code"]["enum"]
    if "authentication_required" not in codes:
        codes.append("authentication_required")
    # The shared registrar enforces this before decoding every protected route.
    # Keep legacy operations consistent with the stricter management corpus.
    fill_operation_ids(doc)
    for path in doc["paths"].values():
        for method, operation in path.items():
            if method not in ("get", "post", "put", "patch", "delete", "head", "options") or operation.get("security") == []:
                continue
            operation["responses"]["401"] = {
                "description": "Missing bearer credentials.",
                "headers": {"WWW-Authenticate": {"schema": {"type": "string", "const": 'Bearer realm="arkism"'}}, "X-Request-ID": {"$ref": "#/components/headers/RequestID"}},
                "content": {JSON_MEDIA: {"schema": {"$ref": "#/components/schemas/Error"}}},
            }
    return doc


def fill_operation_ids(doc):
    """Give every operation without one a stable operationId: the method and the
    path words (a {param} reads by_param), numbered on a clash, in document order.
    These are the SDK method names, so an existing id never changes."""
    seen = {op["operationId"] for item in doc["paths"].values() for op in item.values() if isinstance(op, dict) and "operationId" in op}
    for path, item in doc["paths"].items():
        for method in ("get", "post", "put", "patch", "delete"):
            op = item.get(method)
            if op is None or "operationId" in op:
                continue
            base = method + "".join(w[:1].upper() + w[1:] for w in re.split(r"[^A-Za-z0-9]+", path.replace("{", "by_")) if w)
            name, n = base, 2
            while name in seen:
                name, n = f"{base}{n}", n + 1
            seen.add(name)
            op["operationId"] = name


def patch_json(raw, old, new, depth=0):
    """Keep the existing hand-formatted JSON untouched outside changed values."""
    if old == new:
        return raw
    if not isinstance(old, dict) or not isinstance(new, dict) or not old.keys() <= new.keys():
        return json.dumps(new, indent=2, ensure_ascii=False).replace("\n", "\n" + "  " * depth)
    decoder = json.JSONDecoder()
    cursor, edits = raw.index("{") + 1, []
    for key in old:
        while raw[cursor].isspace() or raw[cursor] == ",":
            cursor += 1
        found, end = decoder.raw_decode(raw, cursor)
        if found != key:
            raise ValueError("JSON member order mismatch")
        cursor = end
        while raw[cursor].isspace() or raw[cursor] == ":":
            cursor += 1
        value, end = decoder.raw_decode(raw, cursor)
        edits.append((cursor, end, patch_json(raw[cursor:end], value, new[key], depth + 1)))
        cursor = end
    added = [key for key in new if key not in old]
    if added:
        chunks = [json.dumps(key) + ": " + json.dumps(new[key], indent=2, ensure_ascii=False).replace("\n", "\n" + "  " * (depth + 1)) for key in added]
        text = ("," if old else "") + "\n" + "  " * (depth + 1) + (",\n" + "  " * (depth + 1)).join(chunks)
        edits.append((cursor, cursor, text))
    for start, end, value in sorted(edits, reverse=True):
        raw = raw[:start] + value + raw[end:]
    return raw


def unique_keys(pairs):
    """A JSON object whose keys are all different: json.loads would keep the last of two and hide the first."""
    out = {}
    for key, value in pairs:
        if key in out:
            raise SystemExit(f"api/openapi.yaml: the key {key!r} is written twice in one object ({str(value)[:80]!r})")
        out[key] = value
    return out


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true")
    parser.add_argument("--types", type=Path, help="Use previously exported Go AST metadata without compiling a tool")
    args = parser.parse_args()
    types = json.loads(read_ci_text(args.types, input_roots(ROOT / "api"))) if args.types else json.loads(subprocess.check_output(["go", "run", "./tools/apitypes"], cwd=ROOT, env={**os.environ, "GOTOOLCHAIN": "local", "GOPROXY": "off"}))
    dest = ROOT / "api/openapi.yaml"
    original = json.loads(dest.read_text(encoding="utf-8"), object_pairs_hook=unique_keys)
    manifest = json.loads((ROOT / "api/management-contracts.json").read_text(encoding="utf-8"))
    generated = build(copy.deepcopy(original), manifest, types, read_sources())
    if args.check:
        if original != generated:
            raise SystemExit("Go DTO / OpenAPI drift: run python3 tools/update_api_contracts.py, then review the contract diff")
        print(f"Management contracts: {len(manifest['operations'])} operations and Go DTO fields match")
    else:
        dest.write_text(patch_json(dest.read_text(encoding="utf-8"), original, generated), encoding="utf-8", newline="\n")


if __name__ == "__main__":
    main()
