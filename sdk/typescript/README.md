# arkism-client

Typed client for the Arkism memory server API, generated from `api/openapi.yaml`.
No runtime dependencies; Node 20 or later (or any runtime with `fetch`).

```bash
npm install arkism-client
```

For changes that are not on [npm](https://www.npmjs.com/package/arkism-client) yet, build it from a checkout and install the packed file in your project:

```bash
git clone --depth 1 https://github.com/FelixBaek/arkism.git
npm install --prefix arkism/sdk/typescript --no-audit --no-fund
npm run build --prefix arkism/sdk/typescript
npm pack ./arkism/sdk/typescript        # writes arkism-client-X.Y.Z.tgz
npm install ./arkism-client-X.Y.Z.tgz   # run in your project, with the path to that file
```

```ts
import { ArkismClient } from "arkism-client";

const client = new ArkismClient({ baseUrl: "http://127.0.0.1:8091", token: process.env.ARKISM_TOKEN });
const scope = { workspace_id: "default", project_id: "default" }; // the space of a new install

const lines = await client.recallText(scope, "what did we decide about the cache?");
await client.remember(scope, "The cache keeps entries for one hour."); // a candidate; pass { userRequest: true } only when the user told you to remember it
```

Recall stays empty right after `remember`: a new memory is a candidate, and it is only used
once Arkism's review has activated it. `remember` also resolves normally when Arkism refused
the memory: read `items[0].status`, or use `rememberText` (releases after 0.2.1), which says
in one sentence whether it was saved. `captureText` needs more than recall: with an
agent's token the server answers 403 until a person lists `add_document` under the space's
MCP tools (`mcp_tools`).

A failed request throws `ArkismError` with the status and the server's reason. In releases
after 0.2.1, status 0 means that no answer came within `timeoutMs`. The default is 60000, more for calls
that the server gives more time: 610000 to rename, import or download a space, and for a body
over 240 KB 15 s and 1 s for every 16 KB more, so that a slow upload can finish. Node.js itself
ends a `fetch` that gets no answer for 5 minutes, also while its body is still being sent: to rename
a large space, or to send a file that takes longer than that, pass a `fetch` with a longer limit.

Each API route is one method named by its `operationId`; `request(method, path, query, body, headers)`
reaches any route. Retries, errors and the helper methods are described in
[guide/development.md](https://github.com/FelixBaek/arkism/blob/main/guide/development.md#client-libraries).

License: MIT.
