# arkism-openai-agents

Arkism memory for agents built on the OpenAI Agents SDK (`openai-agents` 0.27).
It is a thin layer over `arkism-client`; every request goes through that client.

| Piece | What it does |
|---|---|
| `recall_filter(client, scope, limit=8)` | A `RunConfig.call_model_input_filter`. Before each model call it recalls approved memories for the latest user message and appends them to the instructions, under a header that marks them as data. It recalls once per user message; tool-loop calls reuse the result. The input items are not changed. |
| `ArkismSession(inner, client, scope)` | A `Session` that keeps the history in another session (for example `SQLiteSession`) and sends each added user or assistant message to `POST /v1/memories/ingest`, appended to one document per `session_id`. The server extracts memory candidates; each is used once the AI review activates it, and a few, such as a password written out, wait for a person. |
| `capture_items(client, scope, items, session_id=None)` | The same capture for items you hold yourself (for example `result.to_input_list()`). |
| `memory_tools(client, scope, limit=8)` | Two function tools: `recall_memory` (search approved memories) and `remember` (propose one memory; it waits as a candidate for a person's review). |

Quickstart (the token comes from the environment):

```python
import os
from agents import Agent, RunConfig, Runner, SQLiteSession
from arkism_client import ArkismClient
from arkism_openai_agents import ArkismSession, memory_tools, recall_filter

client = ArkismClient(os.environ.get("ARKISM_URL", "http://127.0.0.1:8091"), token=os.environ["ARKISM_TOKEN"])
scope = {"workspace_id": "default", "project_id": "default"}  # the space of a new install
agent = Agent(name="assistant", instructions="Be brief.", tools=memory_tools(client, scope))
session = ArkismSession(SQLiteSession("chat-42"), client, scope)
config = RunConfig(call_model_input_filter=recall_filter(client, scope))
print(Runner.run_sync(agent, "How do we deploy?", session=session, run_config=config).final_output)
```

Model output never becomes an active memory here: `remember` and the session
capture only create candidates. Arkism's AI review activates what is
worth keeping and rejects the rest; a few, such as a password written out, wait
for a person.

This package is not on PyPI; install it from a checkout:
`python3 -m pip install ./sdk/python ./sdk/python/adapters/openai-agents`.

## When a call fails, and when recall is empty

- A failed request (server down, permission missing) is logged (`arkism_openai_agents`) and the
  run goes on without the memory. `strict=True` raises the error instead.
- Capturing the session needs more than recall: with an agent's
  token the server answers 403 until a person lists `add_document` under the
  space's MCP tools (`mcp_tools`).
- Recall stays empty right after `remember`: a new memory is only used once
  Arkism's review has activated it.

## Tests

Tests (offline, against the SDK's local fake server and a scripted model; they
skip when `openai-agents` is not installed):

```bash
python3 -m pip install --require-hashes -r sdk/python/adapters/openai-agents/requirements-test.txt
python3 -m unittest discover -s sdk/python/adapters/openai-agents/tests
```
