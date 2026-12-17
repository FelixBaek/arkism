# arkism-openai-agents

Arkism memory for agents built on the OpenAI Agents SDK (`openai-agents` 0.27).
It is a thin layer over `arkism-client`; every request goes through that client.

| Piece | What it does |
|---|---|
| `recall_filter(client, scope, limit=8)` | A `RunConfig.call_model_input_filter`. Before each model call it recalls approved memories for the latest user message and appends them to the instructions, under a header that marks them as data. It recalls once per user message; tool-loop calls reuse the result. The input items are not changed. |
| `ArkismSession(inner, client, scope)` | A `Session` that keeps the history in another session (for example `SQLiteSession`) and sends each added user or assistant message to `POST /v1/memories/ingest`, appended to one document per `session_id`. The server extracts memory candidates; each is used once the AI review activates it, and high-risk ones wait for a person. A failed capture is logged and the run goes on. |
| `capture_items(client, scope, items, session_id=None)` | The same capture for items you hold yourself (for example `result.to_input_list()`). |
| `memory_tools(client, scope, limit=8)` | Two function tools: `recall_memory` (search approved memories) and `remember` (propose one memory; it waits as a candidate for a person's review). |

Quickstart (the token comes from the environment):

```python
import os
from agents import Agent, RunConfig, Runner, SQLiteSession
from arkism_client import ArkismClient
from arkism_openai_agents import ArkismSession, memory_tools, recall_filter

client = ArkismClient(os.environ.get("ARKISM_URL", "http://127.0.0.1:8787"), token=os.environ["ARKISM_TOKEN"])
scope = {"workspace_id": "my-team", "project_id": "my-app"}
agent = Agent(name="assistant", instructions="Be brief.", tools=memory_tools(client, scope))
session = ArkismSession(SQLiteSession("chat-42"), client, scope)
config = RunConfig(call_model_input_filter=recall_filter(client, scope))
print(Runner.run_sync(agent, "How do we deploy?", session=session, run_config=config).final_output)
```

Model output never becomes an active memory here: `remember` and the session
capture only create candidates. Arkism's AI review activates the low- and
medium-risk ones and leaves high-risk ones for a person.

Install from a checkout until the package is published:
`python3 -m pip install ./sdk/python ./sdk/python/adapters/openai-agents`.

Tests (offline, against the SDK's local fake server and a scripted model; they
skip when `openai-agents` is not installed):

```bash
python3 -m pip install --require-hashes -r sdk/python/adapters/openai-agents/requirements-test.txt
python3 -m unittest discover -s sdk/python/adapters/openai-agents/tests
```
