"""What the Go route table and handlers say about a request, read from source.

update_api_contracts.py fills missing request bodies from request_types();
check_openapi.py compares the published description with both. A handler that
decodes its body in another way than `var in SomeDTO` is described by hand; the
check still demands a body for it when its policy reads the scope from JSON.
"""
from pathlib import Path
import re

SOURCES = Path(__file__).resolve().parent.parent / "internal" / "memory"
POLICY = re.compile(r'"((?:GET|POST|PUT|PATCH|DELETE) /[^"]*)":\s*\{action:[^\n]*?\bscope:\s*(route\w+)')
ROUTE = re.compile(r'mux\.HandleFunc\("((?:GET|POST|PUT|PATCH|DELETE) /[^"]*)",[ ]*(?:s\.(\w+)\)|func\()')
METHOD = re.compile(r"^func \(s \*Service\) (\w+)\(w http\.ResponseWriter, r \*http\.Request\)", re.M)
BODY = re.compile(r"^\t+var in (\w+)$", re.M)


def read_sources():
    return [p.read_text(encoding="utf-8") for p in sorted(SOURCES.glob("*.go")) if not p.name.endswith("_test.go")]


def policies(sources):
    """{"POST /v1/crew": "routeJSON"}: where each protected route reads its scope from."""
    out = {route: scope for text in sources for route, scope in POLICY.findall(text)}
    if not out:
        raise ValueError("no HTTP route policy found; the scan needs updating")
    return out


def request_types(sources):
    """{"POST /v1/crew": "CrewInput"}: the DTO each handler decodes its JSON body into."""
    methods = {m[1]: text[m.start():text.index("\n}", m.start())] for text in sources for m in METHOD.finditer(text)}
    out = {}
    for text in sources:
        for m in ROUTE.finditer(text):
            line = text[m.start():text.find("\n", m.start())]
            if m[2]:
                handler = methods.get(m[2], "")
            elif line.endswith("{"):
                handler = text[m.start():text.index("\n\t})", m.start())]
            else:
                handler = line
            if found := BODY.search(handler):
                out[m[1]] = found[1]
    if not out:
        raise ValueError("no request DTO found; the scan needs updating")
    return out
