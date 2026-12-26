# arkism-langchain

Arkism memory for agents built on `langchain-core` (0.3 or later), including
graphs whose nodes take and return its messages. It is a thin layer over
`arkism-client`; every request goes through that client.

| Piece | What it does |
|---|---|
| `ArkismRetriever(client=, scope=, limit=8)` | A retriever: approved memories matching the query as `Document`s (`page_content` is the memory text; `id`, `kind`, `score`, `created_at` in metadata). |
| `recall_message(client, scope, query, limit=8)` | A `SystemMessage` with the matching memories under a header that marks them as data, or `None` when nothing matched. Put it before the conversation. |
| `capture_messages(client, scope, messages, session_id=None)` | Sends the conversation (one `role: text` line per message, system messages left out) to `POST /v1/memories/ingest`. The server extracts memory candidates; each is used once the AI review activates it, and a few, such as a password written out, wait for a person. The same `session_id` appends to one document. |
| `memory_tools(client, scope, limit=8)` | Two tools: `recall_memory` (search approved memories) and `remember` (propose one memory; it waits as a candidate for a person's review). |

```bash
pip install arkism-langchain
```

```python
import os
from langchain_core.messages import HumanMessage
from arkism_client import ArkismClient
from arkism_langchain import capture_messages, memory_tools, recall_message

client = ArkismClient("http://127.0.0.1:8091", token=os.environ["ARKISM_TOKEN"])
scope = {"workspace_id": "default", "project_id": "default"}  # the space of a new install

# chat_model, history (a list of messages) and question are your own.
memory = recall_message(client, scope, question)
model = chat_model.bind_tools(memory_tools(client, scope))
reply = model.invoke(([memory] if memory else []) + history + [HumanMessage(question)])
capture_messages(client, scope, history + [HumanMessage(question), reply], session_id="chat-42")
```

Model output never becomes an active memory here: `remember` and
`capture_messages` only create candidates. Arkism's AI review activates
what is worth keeping and rejects the rest; a few, such as a password written
out, wait for a person.

## When a call fails, and when recall is empty

- In releases after 0.2.1, a failed request (server down, permission missing) is logged (`arkism_langchain`) and the
  run goes on without the memory. `strict=True` raises the error instead.
- `capture_messages` needs more than recall: with an agent's
  token the server answers 403 until a person lists `add_document` under the
  space's MCP tools (`mcp_tools`).
- Recall stays empty right after `remember`: a new memory is only used once
  Arkism's review has activated it.

## Tests

Tests (offline, against the SDK's local fake server; they skip when
`langchain-core` is not installed):

```bash
python3 -m pip install --require-hashes -r sdk/python/adapters/langchain/requirements-test.txt
python3 -m unittest discover -s sdk/python/adapters/langchain/tests
```
