# arkism-crewai

Arkism memory for crews built on `crewai` (1.15). It is a thin layer over
`arkism-client`; every request goes through that client.

CrewAI's own `Memory` takes a vector storage backend: it hands the backend
embeddings, not text, and stores what its LLM extracts straight away. Arkism
recalls by text and keeps every model-made memory as a candidate until its AI
review activates it. So this adapter plugs in through tools and callbacks, and the
crew's own `memory` setting stays as you choose.

| Piece | What it does |
|---|---|
| `memory_tools(client, scope, limit=8)` | Two tools for `Agent(tools=...)`: `recall_memory` (search approved memories) and `remember` (propose one memory; it waits as a candidate for a person's review). |
| `recall_context(client, scope, query, limit=8)` | Approved memories for a query under a header that marks them as data, to add to a task description or an agent backstory; `""` when nothing matched. |
| `capture_task_output(client, scope, session_id=None)` | A callback for `Task(callback=...)` or `Crew(task_callback=...)`. It sends each finished task (`task: description` and `<agent role>: result`) to `POST /v1/memories/ingest`, appended to one document per `session_id`. The server makes candidates; each is used once the AI review activates it, and a few, such as a password written out, wait for a person. |
| `capture_crew_output(client, scope, crew_output, session_id=None)` | The same for a finished `kickoff()` result, all tasks in one call. |

Quickstart (the token comes from the environment):

```python
import os
from crewai import Agent, Crew, Task
from arkism_client import ArkismClient
from arkism_crewai import capture_task_output, memory_tools, recall_context

client = ArkismClient(os.environ.get("ARKISM_URL", "http://127.0.0.1:8091"), token=os.environ["ARKISM_TOKEN"])
scope = {"workspace_id": "default", "project_id": "default"}  # the space of a new install
helper = Agent(role="release helper", goal="Answer deploy questions", backstory="Knows the team.", tools=memory_tools(client, scope))
question = "How do we deploy?"
task = Task(description=question + "\n\n" + recall_context(client, scope, question), expected_output="One sentence.", agent=helper)
print(Crew(agents=[helper], tasks=[task], task_callback=capture_task_output(client, scope, "run-7")).kickoff().raw)
```

CrewAI warns that a function callback is not saved in a crew checkpoint; after a
restore, set `task_callback` again.

This package is not on PyPI; install it from a checkout:
`python3 -m pip install ./sdk/python ./sdk/python/adapters/crewai`.

## When a call fails, and when recall is empty

- A failed request (server down, permission missing) is logged (`arkism_crewai`) and the
  run goes on without the memory. `strict=True` raises the error instead.
- Capturing tasks needs more than recall: with an agent's
  token the server answers 403 until a person lists `add_document` under the
  space's MCP tools (`mcp_tools`).
- Recall stays empty right after `remember`: a new memory is only used once
  Arkism's review has activated it.

## Tests

Tests (offline, against the SDK's local fake server, including a crew kickoff
driven by a scripted LLM; they skip when `crewai` is not installed):

```bash
python3 -m pip install --require-hashes -r sdk/python/adapters/crewai/requirements-test.txt
python3 -m unittest discover -s sdk/python/adapters/crewai/tests
```
