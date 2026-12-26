# arkism-langgraph

Arkism memory as a LangGraph long-term memory store (`langgraph` 1.3). `ArkismStore`
implements `BaseStore`, so you pass it to `compile(store=...)` (or any API that
takes a store) and nodes reach it through `runtime.store`. It is a thin layer
over `arkism-client`; every request goes through that client.

Arkism is a reviewed memory, not a key-value table, so the store keeps its rules:

| Store call | What happens in Arkism |
|---|---|
| `search(namespace, query=...)` | Recalls approved memories for the query (`POST /v1/search`). Results are `SearchItem`s with `value = {"text", "kind"}`, the memory id as `key`, the score, and the namespace you asked for. `filter` matches on those value fields; `limit` and `offset` page the result. |
| `search(namespace)` with no query, `list_namespaces()` | Return nothing: Arkism recalls by meaning, not by listing. |
| `put(namespace, key, value)` | Proposes `value["text"]` (or `content`, or the whole value as JSON) as one memory candidate, with `key` as its subject. Search and get return it once Arkism's AI review activates it; a few, such as a password written out, wait for a person. |
| `get(namespace, key)` | Reads one approved memory by its Arkism id; `None` for candidates, rejected or missing ones. |
| `delete(namespace, key)` | Refused with `NotImplementedError`: retiring a memory is a person's decision in Arkism. |

Every namespace maps onto the one Arkism scope given to the store. The async
methods run the same calls in a worker thread. For message-level helpers
(recall as a system message, conversation capture, tools) in LangGraph nodes, use
`arkism-langchain`, which works on the same `langchain-core` messages.

Quickstart (the token comes from the environment):

```python
import os
from langgraph.graph import START, MessagesState, StateGraph
from langgraph.runtime import Runtime
from arkism_client import ArkismClient
from arkism_langgraph import ArkismStore

store = ArkismStore(ArkismClient(os.environ.get("ARKISM_URL", "http://127.0.0.1:8091"), token=os.environ["ARKISM_TOKEN"]),
                    {"workspace_id": "default", "project_id": "default"}  # the space of a new install)

def respond(state: MessagesState, runtime: Runtime):  # model is your chat model
    memories = runtime.store.search(("memories",), query=state["messages"][-1].content, limit=5)
    return {"messages": [model.invoke([("system", "\n".join(m.value["text"] for m in memories))] + state["messages"])]}

graph = StateGraph(MessagesState).add_node(respond).add_edge(START, "respond").compile(store=store)
```

This package is not on PyPI; install it from a checkout:
`python3 -m pip install ./sdk/python ./sdk/python/adapters/langgraph`.

## When a call fails, and when search is empty

- A `search` or `put` that fails (server down, permission missing) is logged
  (`arkism_langgraph`) and the graph goes on. `ArkismStore(..., strict=True)` raises
  the error instead. `get` always raises, because `None` means there is no such memory.
- A value Arkism refuses to save is logged with the reason; `strict=True` raises `ValueError`.
- Search stays empty right after `put`: a new memory is only used once Arkism's
  review has activated it.

## Tests

Tests (offline, against the SDK's local fake server, including a compiled graph;
they skip when `langgraph` is not installed):

```bash
python3 -m pip install --require-hashes -r sdk/python/adapters/langgraph/requirements-test.txt
python3 -m unittest discover -s sdk/python/adapters/langgraph/tests
```
