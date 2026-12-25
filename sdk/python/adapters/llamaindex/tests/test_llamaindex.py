"""Offline tests of the adapter against the SDK's local fake server, including a real llama-index Memory that
reads and flushes through the block. They skip when llama-index-core is not installed."""

import asyncio
import os
import sys
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
SDK = os.path.join(HERE, "..", "..", "..")
sys.path[:0] = [os.path.join(HERE, ".."), SDK, os.path.join(SDK, "tests")]

from arkism_client import RECALL_HEADER, ArkismClient, ArkismError  # noqa: E402
from test_client import SCOPE, FakeServer, dead_url  # noqa: E402

try:
    from llama_index.core.llms import ChatMessage  # noqa: E402
    from llama_index.core.memory import Memory  # noqa: E402

    import arkism_llamaindex  # noqa: E402
except ImportError:
    arkism_llamaindex = None

SAVED = {"items": [{"status": "candidate", "reason": "review_required", "candidate_id": "c1"}]}
REFUSED = {"items": [{"status": "rejected", "reason": "secret_detected"}]}
HITS = {"items": [{"id": "m1", "kind": "procedural", "text": "Run staging first", "score": 0.9}, {"kind": "semantic"}]}
RECALLED = RECALL_HEADER + "\n- [procedural] Run staging first"


def words(text):
    return text.split()


@unittest.skipIf(arkism_llamaindex is None, "llama-index-core is not installed")
class LlamaIndexAdapterTest(unittest.TestCase):
    def serve(self, replies):
        server = FakeServer([(200, r, None) for r in replies])
        self.addCleanup(server.close)
        return server, ArkismClient(server.url)

    def test_memory_reads_the_block_for_the_latest_user_message(self):
        server, client = self.serve([HITS, {"items": []}])
        block = arkism_llamaindex.ArkismMemoryBlock(client=client, scope=SCOPE, limit=3)
        memory = Memory.from_defaults(session_id="chat-42", memory_blocks=[block], tokenizer_fn=words)
        memory.put_messages([ChatMessage(role="user", content="how do we deploy?")])
        got = asyncio.run(memory.aget())
        self.assertEqual(got[0].role.value, "system")
        self.assertIn(RECALLED, got[0].content)
        self.assertEqual(got[-1].content, "how do we deploy?")
        self.assertEqual(server.calls[0][1:4:2], ("/v1/search", {"limit": 3, "scope": SCOPE, "query": "how do we deploy?"}))
        got = asyncio.run(memory.aget(input="what else?"))
        self.assertNotIn(RECALL_HEADER, "".join(m.content or "" for m in got))
        self.assertEqual(server.calls[1][3]["query"], "what else?")
        empty = Memory.from_defaults(session_id="e", memory_blocks=[block], tokenizer_fn=words)
        self.assertEqual(asyncio.run(empty.aget()), [])
        self.assertEqual(len(server.calls), 2)

    def test_flushed_messages_are_captured_under_the_session(self):
        server, client = self.serve([{"job_id": "j"}])
        block = arkism_llamaindex.ArkismMemoryBlock(client=client, scope=SCOPE)
        memory = Memory.from_defaults(session_id="chat-42", memory_blocks=[block], tokenizer_fn=words,
                                      token_limit=40, chat_history_token_ratio=0.2, token_flush_size=4)
        for i in range(4):
            asyncio.run(memory.aput_messages([ChatMessage(role="user", content="I prefer pnpm %d" % i),
                                              ChatMessage(role="assistant", content="Noted %d." % i)]))
        ingests = [c[3]["items"][0] for c in server.calls if c[1] == "/v1/memories/ingest"]
        self.assertTrue(ingests)
        self.assertTrue(ingests[0]["content"].startswith("user: I prefer pnpm 0\nassistant: Noted 0."))
        self.assertEqual({(i["document_id"], i["update_mode"]) for i in ingests}, {("chat-42", "append")})

    def test_read_only_block_ignores_flushes(self):
        server, client = self.serve([{"job_id": "j"}])
        block = arkism_llamaindex.ArkismMemoryBlock(client=client, scope=SCOPE, accept_short_term_memory=False)
        asyncio.run(block.aput([ChatMessage(role="user", content="x")], from_short_term_memory=True))
        self.assertEqual(server.calls, [])

    def test_capture_messages(self):
        server, client = self.serve([{"job_id": "j"}])
        messages = [ChatMessage(role="system", content="x"), ChatMessage(role="user", content="I prefer pnpm"),
                    ChatMessage(role="assistant", content="Noted.")]
        arkism_llamaindex.capture_messages(client, SCOPE, messages, session_id="s1")
        self.assertIsNone(arkism_llamaindex.capture_messages(client, SCOPE, [ChatMessage(role="system", content="x")]))
        self.assertEqual(len(server.calls), 1)
        self.assertEqual(server.calls[0][1:4:2], ("/v1/memories/ingest", {"scope": SCOPE, "async": True, "items": [
            {"content": "user: I prefer pnpm\nassistant: Noted.", "context": "agent conversation", "document_id": "s1", "update_mode": "append"}]}))

    def test_tools(self):
        server, client = self.serve([HITS, {"items": []}, SAVED, REFUSED])
        recall, remember = arkism_llamaindex.memory_tools(client, SCOPE)
        self.assertEqual((recall.metadata.name, remember.metadata.name), ("recall_memory", "remember"))
        self.assertEqual(recall.call(query="deploy").content, RECALLED)
        self.assertEqual(asyncio.run(recall.acall(query="none")).content, "No matching memories.")
        self.assertIn("candidate", remember.call(text="Uses pnpm").content)
        refused = remember.call(text="Uses pnpm").content
        self.assertIn("Not saved", refused)
        self.assertIn("secret_detected", refused)
        body = server.calls[2][3]
        self.assertEqual((server.calls[2][1], body["event"]["type"], body["event"]["origin_product"], body["claims"][0]["text"]),
                         ("/v1/capture", "explicit_remember", "llamaindex-adapter", "Uses pnpm"))

    def test_an_outage_is_logged_or_raised(self):
        client, ask = ArkismClient(dead_url()), [ChatMessage(role="user", content="hi")]

        def uses(strict):
            block = arkism_llamaindex.ArkismMemoryBlock(client=client, scope=SCOPE, strict=strict)
            return [(lambda: asyncio.run(block.aget(ask)), ""),
                    (lambda: asyncio.run(block.aput(ask, from_short_term_memory=True)), None)]

        for call, want in uses(False):
            with self.assertLogs("arkism_llamaindex", "WARNING"):
                self.assertEqual(call(), want)
        for call, _ in uses(True):
            with self.assertRaises(ArkismError):
                call()
        recall, remember = arkism_llamaindex.memory_tools(client, SCOPE)
        with self.assertLogs("arkism_llamaindex", "WARNING"):
            self.assertIn("failed", recall.call(query="q").content)
            self.assertIn("did not confirm", remember.call(text="x").content)


if __name__ == "__main__":
    unittest.main()
