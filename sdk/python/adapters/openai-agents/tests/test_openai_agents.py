"""Offline tests of the adapter against the SDK's local fake server and a scripted model (no OpenAI calls). They
skip when openai-agents is not installed."""

import asyncio
import json
import os
import sys
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
SDK = os.path.join(HERE, "..", "..", "..")
sys.path[:0] = [os.path.join(HERE, ".."), SDK, os.path.join(SDK, "tests")]

from arkism_client import RECALL_HEADER, ArkismClient, ArkismError  # noqa: E402
from test_client import SCOPE, FakeServer, dead_url  # noqa: E402

try:
    from agents import Agent, RunConfig, Runner, SQLiteSession  # noqa: E402
    from agents.items import ModelResponse  # noqa: E402
    from agents.models.interface import Model  # noqa: E402
    from agents.run_config import CallModelData, ModelInputData  # noqa: E402
    from agents.tool_context import ToolContext  # noqa: E402
    from agents.usage import Usage  # noqa: E402
    from openai.types.responses import ResponseOutputMessage, ResponseOutputText  # noqa: E402

    import arkism_openai_agents  # noqa: E402
except ImportError:
    arkism_openai_agents = None

SAVED = {"items": [{"status": "candidate", "reason": "review_required", "candidate_id": "c1"}]}
REFUSED = {"items": [{"status": "rejected", "reason": "secret_detected"}]}
HITS = {"items": [{"id": "m1", "kind": "procedural", "text": "Run staging first", "score": 0.9}, {"kind": "semantic"}]}
RECALLED = RECALL_HEADER + "\n- [procedural] Run staging first"


if arkism_openai_agents is not None:
    class ScriptedModel(Model):
        """Answers every call with one assistant message and records the instructions and input it was given."""

        def __init__(self, reply):
            self.reply, self.calls = reply, []

        async def get_response(self, system_instructions, input, model_settings, tools, output_schema, handoffs,
                               tracing, *, previous_response_id=None, conversation_id=None, prompt=None, **_):
            self.calls.append((system_instructions, input))
            text = ResponseOutputText(type="output_text", text=self.reply, annotations=[])
            message = ResponseOutputMessage(id="msg_1", type="message", role="assistant", status="completed", content=[text])
            return ModelResponse(output=[message], usage=Usage(), response_id=None)

        def stream_response(self, *args, **kwargs):
            raise NotImplementedError


@unittest.skipIf(arkism_openai_agents is None, "openai-agents is not installed")
class OpenAIAgentsAdapterTest(unittest.TestCase):
    def serve(self, replies):
        server = FakeServer([(200, r, None) for r in replies])
        self.addCleanup(server.close)
        return server, ArkismClient(server.url)

    def test_transcript_reads_every_item_shape(self):
        items = [{"role": "system", "content": "x"}, {"role": "developer", "content": "y"},
                 {"role": "user", "content": "I prefer pnpm"},
                 {"role": "user", "content": [{"type": "input_text", "text": "and short answers"}, {"type": "input_image"}]},
                 {"type": "function_call", "name": "f", "arguments": "{}", "call_id": "c"},
                 {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "Noted."}]},
                 {"role": "assistant", "content": []}]
        self.assertEqual(arkism_openai_agents.transcript(items),
                         "user: I prefer pnpm\nuser: and short answers\nassistant: Noted.")

    def test_filter_appends_recall_once_per_user_message(self):
        server, client = self.serve([HITS, {"items": []}])
        filt = arkism_openai_agents.recall_filter(client, SCOPE, limit=3)

        def call(items, instructions="Be brief."):
            data = CallModelData(model_data=ModelInputData(input=items, instructions=instructions), agent=None, context=None)
            return asyncio.run(filt(data))

        turn = [{"role": "user", "content": "how do we deploy?"}]
        got = call(turn)
        self.assertEqual(got.instructions, "Be brief.\n\n" + RECALLED)
        self.assertIs(got.input, turn)
        self.assertEqual(call(turn + [{"type": "function_call_output", "call_id": "c", "output": "ok"}], None).instructions, RECALLED)
        self.assertEqual(len(server.calls), 1)
        self.assertEqual(server.calls[0][1:4:2], ("/v1/search", {"limit": 3, "scope": SCOPE, "query": "how do we deploy?"}))
        self.assertEqual(call([{"role": "user", "content": "nothing"}]).instructions, "Be brief.")
        self.assertEqual(call([{"role": "assistant", "content": "hi"}]).instructions, "Be brief.")
        self.assertEqual(len(server.calls), 2)

    def test_full_run_recalls_and_captures(self):
        # The runner stores the user input in the session before the model call, and the reply after it.
        job = {"job_id": "j"}
        server, client = self.serve([job, HITS, job, job, {"items": []}, job])
        model = ScriptedModel("Noted.")
        agent = Agent(name="helper", instructions="Be brief.", model=model)
        session = arkism_openai_agents.ArkismSession(SQLiteSession("chat-42"), client, SCOPE)
        config = RunConfig(call_model_input_filter=arkism_openai_agents.recall_filter(client, SCOPE), tracing_disabled=True)

        result = Runner.run_sync(agent, "how do we deploy?", session=session, run_config=config)
        self.assertEqual(result.final_output, "Noted.")
        self.assertEqual(model.calls[0][0], "Be brief.\n\n" + RECALLED)
        result = Runner.run_sync(agent, "thanks", session=session, run_config=config)
        self.assertEqual(model.calls[1][0], "Be brief.")
        self.assertEqual([arkism_openai_agents.item_text(i) for i in model.calls[1][1]],
                         ["how do we deploy?", "Noted.", "thanks"])

        paths = [(c[1], (c[3] or {}).get("query")) for c in server.calls]
        ingest = ("/v1/memories/ingest", None)
        self.assertEqual(paths, [ingest, ("/v1/search", "how do we deploy?"), ingest, ingest, ("/v1/search", "thanks"), ingest])
        ingested = [c[3]["items"][0] for c in server.calls if c[1] == "/v1/memories/ingest"]
        self.assertEqual([i["content"] for i in ingested],
                         ["user: how do we deploy?", "assistant: Noted.", "user: thanks", "assistant: Noted."])
        self.assertEqual({(i["document_id"], i["update_mode"]) for i in ingested}, {("chat-42", "append")})
        self.assertEqual(len(asyncio.run(session.get_items())), 4)
        self.assertEqual(arkism_openai_agents.item_text(asyncio.run(session.pop_item())), "Noted.")
        asyncio.run(session.clear_session())
        self.assertEqual(asyncio.run(session.get_items()), [])

    def test_failed_capture_keeps_the_conversation(self):
        server = FakeServer([(503, {"code": "dependency_unavailable"}, None)])
        self.addCleanup(server.close)
        session = arkism_openai_agents.ArkismSession(SQLiteSession("s"), ArkismClient(server.url, retries=0), SCOPE)
        with self.assertLogs("arkism_openai_agents", "WARNING"):
            asyncio.run(session.add_items([{"role": "user", "content": "hello"}]))
        self.assertEqual(len(asyncio.run(session.get_items())), 1)

    def test_a_run_goes_on_without_the_server(self):
        client = ArkismClient(dead_url())
        model = ScriptedModel("Noted.")
        agent = Agent(name="helper", instructions="Be brief.", model=model)

        def run(strict):
            config = RunConfig(call_model_input_filter=arkism_openai_agents.recall_filter(client, SCOPE, strict=strict), tracing_disabled=True)
            session = arkism_openai_agents.ArkismSession(SQLiteSession("s"), client, SCOPE)
            return Runner.run_sync(agent, "hi", session=session, run_config=config)

        with self.assertLogs("arkism_openai_agents", "WARNING"):
            self.assertEqual(run(False).final_output, "Noted.")
            with self.assertRaises(ArkismError):
                run(True)
        self.assertEqual([c[0] for c in model.calls], ["Be brief."])

    def test_tools(self):
        server, client = self.serve([HITS, {"items": []}, SAVED, REFUSED])
        recall, remember = arkism_openai_agents.memory_tools(client, SCOPE)
        self.assertEqual((recall.name, remember.name), ("recall_memory", "remember"))

        def invoke(tool, args):
            raw = json.dumps(args)
            ctx = ToolContext(context=None, tool_name=tool.name, tool_call_id="call_1", tool_arguments=raw)
            return asyncio.run(tool.on_invoke_tool(ctx, raw))

        self.assertEqual(invoke(recall, {"query": "deploy"}), RECALLED)
        self.assertEqual(invoke(recall, {"query": "none"}), "No matching memories.")
        self.assertIn("candidate", invoke(remember, {"text": "Uses pnpm"}))
        refused = invoke(remember, {"text": "Uses pnpm"})
        self.assertIn("Not saved", refused)
        self.assertIn("secret_detected", refused)
        body = server.calls[2][3]
        self.assertEqual((server.calls[2][1], body["event"]["type"], body["event"]["origin_product"], body["claims"][0]["text"]),
                         ("/v1/capture", "explicit_remember", "openai-agents-adapter", "Uses pnpm"))


if __name__ == "__main__":
    unittest.main()
