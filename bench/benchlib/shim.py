"""Loopback chat-completions bridge so the Arkism server model can be any bench backend.

The isolated benchmark server is started with SKILL_LLM_PRESET=local and
SKILL_LLM_BASE_URL=http://127.0.0.1:<port>/v1; every extraction call it makes then goes
through this bridge to the chosen backend (for example claude-cli:haiku), and each call is
written to a JSONL ledger with its token usage and list-price cost.

  python bench/benchlib/shim.py --port 28473 --model claude-cli:haiku --ledger calls.jsonl
"""
import argparse
import json
import os
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from benchlib.llm import Backend  # noqa: E402


def _text(content):
    if isinstance(content, str):
        return content
    return "".join(p.get("text", "") for p in content or [] if isinstance(p, dict))


def split_messages(body):
    """(system, user) text of an OpenAI-style chat body; JSON mode adds a JSON-only instruction."""
    msgs = body.get("messages", [])
    system = "\n".join(_text(m.get("content")) for m in msgs if m.get("role") == "system")
    user = "\n\n".join(_text(m.get("content")) for m in msgs if m.get("role") != "system")
    if (body.get("response_format") or {}).get("type") in ("json_object", "json_schema"):
        schema = (body["response_format"].get("json_schema") or {}).get("schema")
        system += "\nAnswer with one JSON object only, no prose, no code fence."
        if schema:
            system += "\nThe object must match this JSON schema:\n" + json.dumps(schema)
    return system or "You are a helpful assistant.", user


def strip_fence(text):
    text = text.strip()
    if text.startswith("```"):
        text = text.split("\n", 1)[1] if "\n" in text else ""
        text = text.rsplit("```", 1)[0]
    return text.strip()


def make_handler(backend, ledger, lock, max_calls):
    calls = [0]

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass  # the ledger records every call; per-request access lines would only add noise

        def _send(self, code, obj):
            data = json.dumps(obj).encode()
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def do_GET(self):
            self._send(200, {"object": "list", "data": [{"id": backend.spec, "object": "model"}]})

        def do_POST(self):
            body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", "0"))) or b"{}")
            with lock:
                calls[0] += 1
                n = calls[0]
            if max_calls and n > max_calls:
                return self._send(429, {"error": {"message": "bench call cap reached"}})
            system, user = split_messages(body)
            out = backend.complete(user, system=system, max_tokens=int(body.get("max_tokens") or 4096))
            with lock, open(ledger, "a", encoding="utf-8") as f:
                f.write(json.dumps({"n": n, "model": out.model, "input_tokens": out.input_tokens, "output_tokens": out.output_tokens,
                                    "cache_read_tokens": out.cache_read_tokens, "cache_write_tokens": out.cache_write_tokens,
                                    "cost_usd": out.cost_usd, "latency_ms": round(out.latency_ms), "error": out.error}) + "\n")
            if out.error:
                return self._send(502, {"error": {"message": "backend failed"}})
            self._send(200, {"id": f"bench-{n}", "object": "chat.completion", "model": body.get("model", backend.spec),
                             "choices": [{"index": 0, "message": {"role": "assistant", "content": strip_fence(out.text)}, "finish_reason": "stop"}],
                             "usage": {"prompt_tokens": out.input_tokens + out.cache_read_tokens + out.cache_write_tokens,
                                       "completion_tokens": out.output_tokens}})

    return Handler


def main():
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--port", type=int, required=True)
    ap.add_argument("--model", required=True, help="backend spec, e.g. claude-cli:haiku")
    ap.add_argument("--ledger", required=True)
    ap.add_argument("--max-calls", type=int, default=0, help="refuse calls past this count (0 = no cap)")
    a = ap.parse_args()
    handler = make_handler(Backend(a.model), a.ledger, threading.Lock(), a.max_calls)
    ThreadingHTTPServer(("127.0.0.1", a.port), handler).serve_forever()


if __name__ == "__main__":
    main()
