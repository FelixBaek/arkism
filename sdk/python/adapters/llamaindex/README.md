# arkism-llamaindex

Arkism memory for agents built on `llama-index-core` (0.14). It is a thin layer
over `arkism-client`; every request goes through that client.

| Piece | What it does |
|---|---|
| `ArkismMemoryBlock(client=, scope=, limit=8)` | A long-term memory block for `Memory.from_defaults(memory_blocks=[...])`. On every memory read it recalls approved memories for the latest user message and inserts them under a header that marks them as data. Messages flushed out of short-term memory are sent to `POST /v1/memories/ingest`, appended under the Memory's `session_id`; the server makes candidates and each is used once the AI review activates it, and high-risk ones wait for a person. `accept_short_term_memory=False` makes it read-only. |
| `capture_messages(client, scope, messages, session_id=None)` | Sends a conversation (one `role: text` line per message, system messages left out) for extraction whenever you choose, not only on flush. |
| `memory_tools(client, scope, limit=8)` | Two `FunctionTool`s: `recall_memory` (search approved memories) and `remember` (propose one memory; it waits as a candidate for a person's review). |

Quickstart (the token comes from the environment):

```python
import os
from llama_index.core.agent.workflow import FunctionAgent
from llama_index.core.memory import Memory
from arkism_client import ArkismClient
from arkism_llamaindex import ArkismMemoryBlock, memory_tools

client = ArkismClient(os.environ.get("ARKISM_URL", "http://127.0.0.1:8787"), token=os.environ["ARKISM_TOKEN"])
scope = {"workspace_id": "my-team", "project_id": "my-app"}
memory = Memory.from_defaults(session_id="chat-42", memory_blocks=[ArkismMemoryBlock(client=client, scope=scope)])
agent = FunctionAgent(llm=llm, tools=memory_tools(client, scope), system_prompt="Be brief.")
print(await agent.run("How do we deploy?", memory=memory))
```

Install from a checkout until the package is published:
`python3 -m pip install ./sdk/python ./sdk/python/adapters/llamaindex`.

Tests (offline, against the SDK's local fake server, including a real `Memory`
that reads and flushes through the block; they skip when `llama-index-core` is
not installed):

```bash
python3 -m pip install --require-hashes -r sdk/python/adapters/llamaindex/requirements-test.txt
python3 -m unittest discover -s sdk/python/adapters/llamaindex/tests
```
