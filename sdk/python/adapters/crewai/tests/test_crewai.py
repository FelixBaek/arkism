"""Offline tests of the adapter against the SDK's local fake server, including a real crew kickoff driven by a
scripted LLM (no model provider is called). They skip when crewai is not installed."""

import os
import sys
import unittest

os.environ.setdefault("CREWAI_DISABLE_TELEMETRY", "true")
os.environ.setdefault("CREWAI_DISABLE_TRACKING", "true")
os.environ.setdefault("OTEL_SDK_DISABLED", "true")
os.environ.setdefault("CREWAI_TRACING_ENABLED", "false")

HERE = os.path.dirname(os.path.abspath(__file__))
SDK = os.path.join(HERE, "..", "..", "..")
sys.path[:0] = [os.path.join(HERE, ".."), SDK, os.path.join(SDK, "tests")]

from arkism_client import RECALL_HEADER, ArkismClient, ArkismError  # noqa: E402
from test_client import SCOPE, FakeServer, dead_url  # noqa: E402

try:
    from crewai import Agent, Crew, Task  # noqa: E402
    from crewai.llms.base_llm import BaseLLM  # noqa: E402

    import arkism_crewai  # noqa: E402
except ImportError:
    arkism_crewai = None

SAVED = {"items": [{"status": "candidate", "reason": "review_required", "candidate_id": "c1"}]}
REFUSED = {"items": [{"status": "rejected", "reason": "secret_detected"}]}
HITS = {"items": [{"id": "m1", "kind": "procedural", "text": "Run staging first", "score": 0.9}, {"kind": "semantic"}]}
RECALLED = RECALL_HEADER + "\n- [procedural] Run staging first"


if arkism_crewai is not None:
    class ScriptedLLM(BaseLLM):
        """Answers with queued ReAct-style replies and records the prompts it was given."""

        replies: list = []
        prompts: list = []

        def call(self, messages, tools=None, callbacks=None, available_functions=None, from_task=None,
                 from_agent=None, response_model=None, **kwargs):
            self.prompts.append(messages if isinstance(messages, str) else "\n".join(str(m.get("content")) for m in messages))
            return self.replies.pop(0)

        def supports_function_calling(self):
            return False

        def supports_stop_words(self):
            return False

        def get_context_window_size(self):
            return 8192


@unittest.skipIf(arkism_crewai is None, "crewai is not installed")
class CrewAIAdapterTest(unittest.TestCase):
    def serve(self, replies):
        server = FakeServer([(200, r, None) for r in replies])
        self.addCleanup(server.close)
        return server, ArkismClient(server.url)

    def test_tools(self):
        server, client = self.serve([HITS, {"items": []}, SAVED, REFUSED])
        recall, remember = arkism_crewai.memory_tools(client, SCOPE, limit=3)
        self.assertEqual((recall.name, remember.name), ("recall_memory", "remember"))
        self.assertEqual(recall.run(query="deploy"), RECALLED)
        self.assertEqual(server.calls[0][1:4:2], ("/v1/search", {"limit": 3, "scope": SCOPE, "query": "deploy"}))
        self.assertEqual(recall.run(query="none"), "No matching memories.")
        self.assertIn("candidate", remember.run(text="Uses pnpm"))
        refused = remember.run(text="Uses pnpm")
        self.assertIn("Not saved", refused)
        self.assertIn("secret_detected", refused)
        body = server.calls[2][3]
        self.assertEqual((server.calls[2][1], body["event"]["type"], body["event"]["origin_product"], body["claims"][0]["text"]),
                         ("/v1/capture", "explicit_remember", "crewai-adapter", "Uses pnpm"))

    def test_recall_context(self):
        server, client = self.serve([HITS, {"items": []}])
        self.assertEqual(arkism_crewai.recall_context(client, SCOPE, "deploy"), RECALLED)
        self.assertEqual(arkism_crewai.recall_context(client, SCOPE, "none"), "")
        self.assertEqual(arkism_crewai.recall_context(client, SCOPE, ""), "")
        self.assertEqual(len(server.calls), 2)

    def test_crew_kickoff_uses_tools_and_captures_tasks(self):
        server, client = self.serve([HITS, {"job_id": "j"}, {"job_id": "j2"}])
        llm = ScriptedLLM(model="scripted")
        llm.replies[:] = [
            'Thought: I should check memory.\nAction: recall_memory\nAction Input: {"query": "deploy"}',
            "Thought: I know the answer.\nFinal Answer: Run staging first, then production.",
        ]
        agent = Agent(role="release helper", goal="Answer deploy questions", backstory="Knows the team.", llm=llm,
                      tools=arkism_crewai.memory_tools(client, SCOPE), verbose=False)
        task = Task(description="How do we deploy?", expected_output="One sentence.", agent=agent)
        crew = Crew(agents=[agent], tasks=[task], task_callback=arkism_crewai.capture_task_output(client, SCOPE, "run-7"))
        result = crew.kickoff()

        self.assertEqual(result.raw, "Run staging first, then production.")
        self.assertTrue(any(RECALLED in p for p in llm.prompts[1:]))
        self.assertEqual([c[1] for c in server.calls[:2]], ["/v1/search", "/v1/memories/ingest"])
        item = server.calls[1][3]["items"][0]
        self.assertEqual((item["content"], item["document_id"], item["context"]),
                         ("task: How do we deploy?\nrelease helper: Run staging first, then production.", "run-7", "crew task"))
        arkism_crewai.capture_crew_output(client, SCOPE, result, session_id="run-7")
        self.assertEqual(server.calls[2][3]["items"][0]["content"], item["content"])
        self.assertIsNone(arkism_crewai.capture_crew_output(client, SCOPE, object()))
        self.assertEqual(len(server.calls), 3)

    def test_an_outage_is_logged_or_raised(self):
        client = ArkismClient(dead_url())
        output = type("Output", (), {"description": "d", "agent": "a", "raw": "r"})()

        def uses(strict):
            return [(lambda: arkism_crewai.recall_context(client, SCOPE, "q", strict=strict), ""),
                    (lambda: arkism_crewai.capture_task_output(client, SCOPE, strict=strict)(output), None)]

        for call, want in uses(False):
            with self.assertLogs("arkism_crewai", "WARNING"):
                self.assertEqual(call(), want)
        for call, _ in uses(True):
            with self.assertRaises(ArkismError):
                call()
        recall, remember = arkism_crewai.memory_tools(client, SCOPE)
        with self.assertLogs("arkism_crewai", "WARNING"):
            self.assertIn("failed", recall.run(query="q"))
            self.assertIn("did not confirm", remember.run(text="x"))


if __name__ == "__main__":
    unittest.main()
