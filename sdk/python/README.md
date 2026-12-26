# arkism-client

Thin client for the Arkism memory server API, generated from `api/openapi.yaml`.
Standard library only; Python 3.9 or later.

```bash
pip install arkism-client
```

For changes that are not on [PyPI](https://pypi.org/project/arkism-client/) yet, install from this repository (pip 21 or later):

```bash
pip install "arkism-client @ git+https://github.com/FelixBaek/arkism.git#subdirectory=sdk/python"
```

```python
import os
from arkism_client import ArkismClient

client = ArkismClient("http://127.0.0.1:8091", token=os.environ.get("ARKISM_TOKEN"))
scope = {"workspace_id": "default", "project_id": "default"}  # the space of a new install

lines = client.recall_text(scope, "what did we decide about the cache?")
client.remember(scope, "The cache keeps entries for one hour.")  # a candidate; pass user_request=True only when the user told you to remember it
```

Recall stays empty right after `remember`: a new memory is a candidate, and it is only used
once Arkism's review has activated it. `remember` also returns normally when Arkism refused
the memory: read `items[0]["status"]`, or use `remember_text` (releases after 0.2.1), which
says in one sentence whether it was saved. `capture_text` needs more than recall: with an
agent's token the server answers 403 until a person lists `add_document` under the space's
MCP tools (`mcp_tools`).

A failed request raises `ArkismError` with the status and the server's reason. In releases
after 0.2.1, status 0 means that no answer came within `timeout`. The default is 60 seconds, more
for calls that the server gives more time: 610 to rename, import or download a space, and for
a body over 240 KB 15 and 1 for every 16 KB more, so that a slow upload can finish.

Each API route is one method named by its `operationId`; `request(method, path, query, body, headers)`
reaches any route. Retries, errors and the helper methods are described in
[guide/development.md](https://github.com/FelixBaek/arkism/blob/main/guide/development.md#client-libraries).

License: MIT.
