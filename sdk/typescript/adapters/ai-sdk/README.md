# arkism-ai-sdk

Arkism memory for agents built on the [`ai`](https://www.npmjs.com/package/ai)
package (version 5 or later). It is a thin layer over `arkism-client`; every
request goes through that client.

| Piece | What it does |
|---|---|
| `arkismMemory(client, scope, {limit})` | Middleware for `wrapLanguageModel`. Before each call it recalls approved memories for the last user message and puts them first in the prompt as a system message marked as data. Nothing is added when nothing matched. |
| `captureMessages(client, scope, messages, {sessionId, context})` | Sends the conversation (one `role: text` line per message, system messages left out) to `POST /v1/memories/ingest`. The server extracts memory candidates; each is used once the AI review activates it, and a few, such as a password written out, wait for a person. The same `sessionId` appends to one document. |
| `arkismTools(client, scope, {limit})` | Two tools: `recall_memory` (search approved memories) and `remember` (propose one memory; it waits as a candidate for a person's review). |

```bash
npm install arkism-ai-sdk arkism-client ai
```

```ts
import { generateText, wrapLanguageModel, stepCountIs } from "ai";
import { ArkismClient } from "arkism-client";
import { arkismMemory, arkismTools, captureMessages } from "arkism-ai-sdk";

const client = new ArkismClient({ baseUrl: "http://127.0.0.1:8091", token: process.env.ARKISM_TOKEN });
const scope = { workspace_id: "default", project_id: "default" }; // the space of a new install

const result = await generateText({
  model: wrapLanguageModel({ model: yourModel, middleware: arkismMemory(client, scope) }),
  tools: arkismTools(client, scope),
  stopWhen: stepCountIs(5),
  messages,
});
await captureMessages(client, scope, [...messages, ...result.response.messages], { sessionId: "chat-42" });
```

Model output never becomes an active memory here: `remember` and
`captureMessages` only create candidates. Arkism's AI review activates
what is worth keeping and rejects the rest; a few, such as a password written
out, wait for a person.

## When a call fails, and when recall is empty

- In releases after 0.2.1, a failed request (server down, permission missing) is logged with `console.warn` and the
  run goes on without the memory. `strict: true` raises the error instead.
- `captureMessages` needs more than recall: with an agent's
  token the server answers 403 until a person lists `add_document` under the
  space's MCP tools (`mcp_tools`).
- Recall stays empty right after `remember`: a new memory is only used once
  Arkism's review has activated it.

## Tests

Tests (offline, fake server answers; they skip when `ai` is not installed
next to the adapter, so install the pinned versions first; the install links
the in-repo `arkism-client`, so nothing has to be published first):

```bash
npm ci --prefix sdk/typescript/adapters/ai-sdk --ignore-scripts
node --experimental-strip-types --test sdk/typescript/adapters/ai-sdk/test/*.test.ts
```
