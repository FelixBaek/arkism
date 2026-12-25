"""Offline tests of the store against the SDK's local fake server, including a compiled graph whose node uses it.
They skip when langgraph is not installed."""

import asyncio
import os
import sys
import unittest
from typing import TypedDict

HERE = os.path.dirname(os.path.abspath(__file__))
SDK = os.path.join(HERE, "..", "..", "..")
sys.path[:0] = [os.path.join(HERE, ".."), SDK, os.path.join(SDK, "tests")]

from arkism_client import ArkismClient, ArkismError  # noqa: E402
from test_client import SCOPE, FakeServer, dead_url  # noqa: E402

try:
    from langgraph.graph import END, START, StateGraph  # noqa: E402
    from langgraph.runtime import Runtime  # noqa: E402

    import arkism_langgraph  # noqa: E402
except ImportError:
    arkism_langgraph = None

HITS = {"items": [{"id": "m1", "kind": "procedural", "text": "Run staging first", "score": 0.9, "created_at": "2026-01-02T03:04:05Z"},
                  {"id": "m2", "kind": "semantic", "text": "Uses pnpm", "score": 0.5}, {"kind": "semantic"}]}
SAVED = {"items": [{"status": "candidate", "reason": "review_required", "candidate_id": "c1"}]}
REFUSED = {"items": [{"status": "rejected", "reason": "secret_detected"}]}
RECORD = {"id": "m1", "status": "active", "kind": "procedural", "text": "Run staging first",
          "created_at": "2026-01-02T03:04:05Z", "updated_at": "2026-01-03T03:04:05Z"}


class State(TypedDict):
    question: str
    answer: str


@unittest.skipIf(arkism_langgraph is None, "langgraph is not installed")
class LanggraphStoreTest(unittest.TestCase):
    def serve(self, replies):
        server = FakeServer([(status, r, None) for status, r in replies])
        self.addCleanup(server.close)
        return server, arkism_langgraph.ArkismStore(ArkismClient(server.url, retries=0), SCOPE)

    def test_search_recalls_approved_memories(self):
        server, store = self.serve([(200, HITS)] * 3)
        got = store.search(("memories", "u1"), query="deploy", limit=5)
        self.assertEqual([(i.key, i.value, i.score, i.namespace) for i in got],
                         [("m1", {"text": "Run staging first", "kind": "procedural"}, 0.9, ("memories", "u1")),
                          ("m2", {"text": "Uses pnpm", "kind": "semantic"}, 0.5, ("memories", "u1"))])
        self.assertEqual(got[0].created_at.year, 2026)
        self.assertEqual(server.calls[0][1:4:2], ("/v1/search", {"limit": 5, "scope": SCOPE, "query": "deploy"}))
        self.assertEqual([i.key for i in store.search(("m",), query="deploy", filter={"kind": "semantic"})], ["m2"])
        self.assertEqual([i.key for i in store.search(("m",), query="deploy", limit=1, offset=1)], ["m2"])
        self.assertEqual(server.calls[2][3]["limit"], 2)
        self.assertEqual(store.search(("m",)), [])
        self.assertEqual(store.list_namespaces(), [])
        self.assertEqual(len(server.calls), 3)

    def test_get_reads_only_usable_memories(self):
        server, store = self.serve([(200, RECORD), (200, dict(RECORD, status="candidate")), (404, {"code": "not_found"}),
                                    (500, {"code": "internal"})])
        item = store.get(("memories",), "m1")
        self.assertEqual((item.key, item.value, item.namespace, item.updated_at.day), ("m1", {"text": "Run staging first", "kind": "procedural"}, ("memories",), 3))
        self.assertEqual((server.calls[0][0], server.calls[0][1]), ("GET", "/v1/memories/m1?workspace_id=w&project_id=p"))
        self.assertIsNone(store.get(("memories",), "m1"))
        self.assertIsNone(store.get(("memories",), "gone"))
        with self.assertRaises(ArkismError):
            store.get(("memories",), "m1")

    def test_put_proposes_a_candidate_and_delete_is_refused(self):
        server, store = self.serve([(200, SAVED)])
        store.put(("memories", "u1"), "package-manager", {"text": "Uses pnpm", "extra": 1})
        store.put(("memories", "u1"), "style", {"tone": "short", "lang": "en"})
        bodies = [c[3] for c in server.calls]
        self.assertEqual([(b["event"]["type"], b["event"]["origin_product"], b["claims"][0]["subject"], b["claims"][0]["text"]) for b in bodies],
                         [("explicit_remember", "langgraph-adapter", "package-manager", "Uses pnpm"),
                          ("explicit_remember", "langgraph-adapter", "style", '{"lang": "en", "tone": "short"}')])
        with self.assertRaises(NotImplementedError):
            store.delete(("memories", "u1"), "package-manager")
        self.assertEqual(len(server.calls), 2)

    def test_a_refused_put_is_logged_or_raised(self):
        server, store = self.serve([(200, REFUSED)])
        with self.assertLogs("arkism_langgraph", "WARNING") as logs:
            store.put(("m",), "k", {"text": "a secret"})
        self.assertIn("secret_detected", logs.output[0])
        self.assertNotIn("a secret", logs.output[0])
        strict = arkism_langgraph.ArkismStore(ArkismClient(server.url), SCOPE, strict=True)
        with self.assertRaisesRegex(ValueError, "secret_detected"):
            strict.put(("m",), "k", {"text": "a secret"})

    def test_an_outage_is_logged_or_raised(self):
        store = arkism_langgraph.ArkismStore(ArkismClient(dead_url()), SCOPE)
        with self.assertLogs("arkism_langgraph", "WARNING") as logs:
            self.assertEqual(store.search(("m",), query="q"), [])
            store.put(("m",), "k", {"text": "x"})
        self.assertEqual(len(logs.output), 2)
        with self.assertRaises(ArkismError):
            store.get(("m",), "m1")
        strict = arkism_langgraph.ArkismStore(ArkismClient(dead_url()), SCOPE, strict=True)
        for call in (lambda: strict.search(("m",), query="q"), lambda: strict.put(("m",), "k", {"text": "x"})):
            with self.assertRaises(ArkismError):
                call()

    def test_async_and_batch(self):
        server, store = self.serve([(200, HITS), (200, SAVED)])
        got = asyncio.run(store.asearch(("m",), query="deploy", limit=1))
        self.assertEqual([i.key for i in got], ["m1"])
        self.assertIsNone(asyncio.run(store.aput(("m",), "k", {"text": "Uses pnpm"})))
        self.assertEqual([c[1] for c in server.calls], ["/v1/search", "/v1/capture"])

    def test_graph_node_uses_the_store(self):
        server, store = self.serve([(200, HITS), (200, SAVED)])

        def answer(state: State, runtime: Runtime):
            memories = runtime.store.search(("memories",), query=state["question"], limit=1)
            runtime.store.put(("memories",), "asked", {"text": "Asked: " + state["question"]})
            return {"answer": "; ".join(m.value["text"] for m in memories)}

        builder = StateGraph(State)
        builder.add_node("answer", answer)
        builder.add_edge(START, "answer")
        builder.add_edge("answer", END)
        graph = builder.compile(store=store)
        self.assertEqual(graph.invoke({"question": "how do we deploy?"})["answer"], "Run staging first")
        self.assertEqual([c[1] for c in server.calls], ["/v1/search", "/v1/capture"])
        self.assertEqual(server.calls[1][3]["claims"][0]["text"], "Asked: how do we deploy?")


if __name__ == "__main__":
    unittest.main()
