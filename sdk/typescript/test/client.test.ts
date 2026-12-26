// Offline tests of the generated client: a fake fetch stands in for the server.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createServer, type AddressInfo } from "node:net";
import { ArkismClient, ArkismError, RECALL_HEADER, rememberMessage, retryAfterMs } from "../src/index.ts";

type Call = { url: string; method: string; headers: Record<string, string>; body: unknown };

function fake(answers: Array<{ status: number; body?: unknown; headers?: Record<string, string> }>) {
  const calls: Call[] = [];
  const fetchFn = (async (url: URL, init: RequestInit) => {
    calls.push({ url: String(url), method: String(init.method), headers: init.headers as Record<string, string>, body: init.body ? JSON.parse(String(init.body)) : undefined });
    const a = answers[Math.min(calls.length - 1, answers.length - 1)];
    return new Response(a.body === undefined ? "" : JSON.stringify(a.body), { status: a.status, headers: a.headers });
  }) as unknown as typeof fetch;
  return { calls, fetchFn };
}

const scope = { workspace_id: "w", project_id: "p" };

test("retries 429 and 503 honoring Retry-After, bounded by maxDelayMs", async () => {
  const { calls, fetchFn } = fake([{ status: 429, headers: { "Retry-After": "2" } }, { status: 503, headers: { "Retry-After": "120" } }, { status: 200, body: { ok: true } }]);
  const waits: number[] = [];
  const client = new ArkismClient({ baseUrl: "http://x/", token: "t", fetch: fetchFn, retry: { maxDelayMs: 5000, sleep: async (ms) => { waits.push(ms); } } });
  assert.deepEqual(await client.request("GET", "/v1/ping"), { ok: true });
  assert.equal(calls.length, 3);
  assert.deepEqual(waits, [2000, 5000]);
  assert.equal(calls[0].headers.Authorization, "Bearer t");
});

test("without Retry-After the wait doubles; after the last retry the error surfaces", async () => {
  const { calls, fetchFn } = fake([{ status: 503, body: { code: "busy" } }]);
  const waits: number[] = [];
  const client = new ArkismClient({ baseUrl: "http://x", fetch: fetchFn, retry: { retries: 3, baseDelayMs: 10, sleep: async (ms) => { waits.push(ms); } } });
  await assert.rejects(client.request("GET", "/v1/ping"), (e: unknown) => e instanceof ArkismError && e.status === 503 && (e.body as { code: string }).code === "busy");
  assert.equal(calls.length, 4);
  assert.deepEqual(waits, [10, 20, 40]);
});

test("other errors and retries: 0 are not retried", async () => {
  for (const [status, retries] of [[500, 2], [429, 0]] as const) {
    const { calls, fetchFn } = fake([{ status }]);
    const client = new ArkismClient({ baseUrl: "http://x", fetch: fetchFn, retry: { retries, sleep: async () => {} } });
    await assert.rejects(client.request("GET", "/v1/ping"), ArkismError);
    assert.equal(calls.length, 1);
  }
});

test("POST is retried only when turned away (Retry-After) or with retryUnsafe", async () => {
  const bare = fake([{ status: 503, body: { code: "dependency_unavailable" } }]);
  const noSleep = { sleep: async () => {} };
  await assert.rejects(new ArkismClient({ baseUrl: "http://x", fetch: bare.fetchFn, retry: noSleep }).request("POST", "/v1/capture", undefined, {}), ArkismError);
  assert.equal(bare.calls.length, 1);
  const turned = fake([{ status: 429, headers: { "Retry-After": "1" } }, { status: 200, body: { ok: true } }]);
  assert.deepEqual(await new ArkismClient({ baseUrl: "http://x", fetch: turned.fetchFn, retry: noSleep }).request("POST", "/v1/capture", undefined, {}), { ok: true });
  assert.equal(turned.calls.length, 2);
  const optIn = fake([{ status: 503 }, { status: 200, body: { ok: true } }]);
  assert.deepEqual(await new ArkismClient({ baseUrl: "http://x", fetch: optIn.fetchFn, retry: { ...noSleep, retryUnsafe: true } }).request("POST", "/v1/search", undefined, {}), { ok: true });
  assert.equal(optIn.calls.length, 2);
});

test("a read sent as POST is retried", async () => {
  const { calls, fetchFn } = fake([{ status: 503 }, { status: 200, body: { items: [] } }]);
  await new ArkismClient({ baseUrl: "http://x", fetch: fetchFn, retry: { sleep: async () => {} } }).recall(scope, "q");
  assert.equal(calls.length, 2);
});

test("an error names the server's code and detail", async () => {
  const { fetchFn } = fake([{ status: 400, body: { code: "invalid_request", detail: "limit: use 1 to 100" } }, { status: 502 }]);
  const client = new ArkismClient({ baseUrl: "http://x", fetch: fetchFn });
  await assert.rejects(client.request("GET", "/v1/ping"), { message: "arkism api 400: invalid_request: limit: use 1 to 100" });
  await assert.rejects(client.request("GET", "/v1/ping"), { message: "arkism api 502" });
});

test("no answer is an ArkismError with status 0", async () => {
  const server = createServer(() => {}); // accepts and never answers
  await new Promise<void>((done) => server.listen(0, "127.0.0.1", done));
  const baseUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  const sockets: Array<{ destroy(): void }> = [];
  server.on("connection", (socket) => sockets.push(socket));
  await assert.rejects(new ArkismClient({ baseUrl, timeoutMs: 200 }).request("GET", "/v1/ping"),
    (e: unknown) => e instanceof ArkismError && e.status === 0 && e.message === "arkism api did not answer: timeout: no answer within 200 ms");
  sockets.forEach((s) => s.destroy());
  await new Promise((done) => server.close(done));
  await assert.rejects(new ArkismClient({ baseUrl, token: "secret" }).request("GET", "/v1/ping"),
    (e: unknown) => e instanceof ArkismError && e.status === 0 && e.message === "arkism api did not answer: network_error: ECONNREFUSED");
});

test("waits longer than the server works unless told otherwise", async (t) => {
  const waits: number[] = [];
  const timeout = AbortSignal.timeout;
  t.after(() => { AbortSignal.timeout = timeout; });
  AbortSignal.timeout = (ms: number) => { waits.push(ms); return new AbortController().signal; };
  const { fetchFn } = fake([{ status: 200, body: { text: "ok" } }]);
  for (const timeoutMs of [undefined, 5000, 0]) {
    const client = new ArkismClient({ baseUrl: "http://x", fetch: fetchFn, timeoutMs });
    await client.reflect(scope, "why?");
    await client.request("GET", "/v1/ping");
  }
  assert.deepEqual(waits.splice(0), [60000, 60000, 5000, 5000]); // the server works up to 45 s on a call; 0 sets no limit
  const client = new ArkismClient({ baseUrl: "http://x", fetch: async () => new Response("{}") });
  const form = new FormData();
  form.append("metadata", "{}");
  form.append("file", new Blob(["가".repeat(1 << 20)])); // 3 MB
  await client.request("POST", "/v1/files/memories", undefined, { data: "가".repeat(1 << 20) });
  await client.request("POST", "/v1/files/memories/batch", undefined, form);
  await client.request("POST", "/v1/spaces/w/p/rename", undefined, {});
  await client.request("POST", "/v1/spaces/w/p/import", undefined, {});
  await client.request("GET", "/v1/spaces/exports/j1/download");
  // A whole space has 10 minutes, and a body may come at 16 KB a second: 3 MB takes 192 s.
  assert.deepEqual(waits, [268000, 268000, 610000, 610000, 610000]);
});

test("retryAfterMs reads seconds and HTTP dates", () => {
  assert.equal(retryAfterMs("3"), 3000);
  assert.equal(retryAfterMs(new Date(1_000_000 + 4000).toUTCString(), 1_000_000), 4000);
  assert.equal(retryAfterMs("soon"), undefined);
  assert.equal(retryAfterMs(null), undefined);
});

test("recall, reflect and remember send the documented bodies", async () => {
  const { calls, fetchFn } = fake([{ status: 200, body: { items: [] } }]);
  const client = new ArkismClient({ baseUrl: "http://x", fetch: fetchFn });
  await client.recall(scope, "deploy steps", { limit: 5 });
  await client.reflect(scope, "why?", { max_tokens: 100 });
  await client.remember(scope, "Run staging first", { kind: "procedural", sessionId: "s1" });
  assert.deepEqual([calls[0].url, calls[0].body], ["http://x/v1/search", { limit: 5, scope, query: "deploy steps" }]);
  assert.deepEqual([calls[1].url, calls[1].body], ["http://x/v1/reflect", { max_tokens: 100, scope, query: "why?" }]);
  const capture = calls[2].body as { event: { id: string; type: string; session_id: string; occurred_at: string }; claims: Array<{ kind: string; text: string; basis: string }>; generator: object };
  assert.equal(calls[2].url, "http://x/v1/capture");
  assert.match(capture.event.id, /^sdk:/);
  assert.equal(capture.event.type, "turn_completed");
  assert.equal(capture.event.session_id, "s1");
  assert.ok(!Number.isNaN(Date.parse(capture.event.occurred_at)));
  assert.deepEqual([capture.claims[0].kind, capture.claims[0].text, capture.claims[0].basis], ["procedural", "Run staging first", "inferred"]);
});

test("a token is trimmed, and a bad one is refused without being repeated", async () => {
  const { calls, fetchFn } = fake([{ status: 200, body: {} }]);
  await new ArkismClient({ baseUrl: "http://x", token: "secret-token\r\n", fetch: fetchFn }).request("GET", "/v1/ping");
  assert.equal(calls[0].headers.Authorization, "Bearer secret-token");
  for (const token of ["secret\ntoken", "secret token", "secret\u00e9"]) {
    assert.throws(() => new ArkismClient({ baseUrl: "http://x", token }), (e: Error) => e instanceof TypeError && !e.message.includes("secret"));
  }
  await assert.rejects(new ArkismClient({ baseUrl: "http://x", headers: { "X-Key": "secret\nkey" }, fetch: fetchFn }).request("GET", "/v1/ping"),
    (e: Error) => e instanceof TypeError && e.message.includes("X-Key") && !e.message.includes("secret"));
});

test("rememberText reports whether the claim was saved", async () => {
  const { fetchFn } = fake([{ status: 200, body: { items: [{ status: "rejected", reason: "secret_detected" }] } }]);
  assert.equal(await new ArkismClient({ baseUrl: "http://x", fetch: fetchFn }).rememberText(scope, "x"), "Not saved: Arkism refused it (secret_detected).");
  for (const [status, start] of [["accepted", /^Saved;/], ["candidate", /^Saved as a candidate/], ["merged", /^Nothing new was saved/]] as const) {
    assert.match(rememberMessage({ items: [{ status, reason: "r" }] }), start);
  }
  assert.match(rememberMessage({ items: [{ status: "merged", reason: "review_required:credential" }] }), /waits for a person/);
  for (const empty of [undefined, {}, { items: [] }]) assert.match(rememberMessage(empty), /^Not saved/);
});

test("remember is an order only when the user asked", async () => {
  const { calls, fetchFn } = fake([{ status: 200, body: { items: [] } }]);
  const client = new ArkismClient({ baseUrl: "http://x", fetch: fetchFn });
  await client.remember(scope, "Allergic to peanuts", { basis: "explicit_user" });
  await client.remember(scope, "Meetings are on Tuesday", { userRequest: true });
  const sent = calls.map(call => call.body as { event: { type: string }; claims: Array<{ basis: string }>; generator: { pipeline_version: string } });
  assert.deepEqual(sent.map(c => [c.event.type, c.claims[0].basis, c.generator.pipeline_version]),
    [["turn_completed", "explicit_user", "sdk-v2"], ["explicit_remember", "explicit_user", "sdk-v2"]]);
});

test("recallText formats approved hits; captureText queues one ingest item", async () => {
  const { calls, fetchFn } = fake([{ status: 200, body: { items: [{ kind: "procedural", text: "Run staging first" }, { kind: "semantic" }] } }, { status: 200, body: { items: [] } }]);
  const client = new ArkismClient({ baseUrl: "http://x", fetch: fetchFn });
  assert.equal(await client.recallText(scope, "deploy", { limit: 3 }), `${RECALL_HEADER}\n- [procedural] Run staging first`);
  assert.equal(await client.recallText(scope, "nothing"), "");
  await client.captureText(scope, "user: hi", { documentId: "s1", context: "chat" });
  await client.captureText(scope, "plain");
  assert.deepEqual(calls[0].body, { limit: 3, scope, query: "deploy" });
  assert.deepEqual([calls[2].url, calls[2].body], ["http://x/v1/memories/ingest", { scope, async: true, items: [{ content: "user: hi", context: "chat", document_id: "s1", update_mode: "append" }] }]);
  assert.deepEqual((calls[3].body as { items: unknown[] }).items, [{ content: "plain" }]);
});

test("getProfile reads GET /v1/profile with its options", async () => {
  const { calls, fetchFn } = fake([{ status: 200, body: { memory_ids: [], sections: [], text: "" } }]);
  const client = new ArkismClient({ baseUrl: "http://x", fetch: fetchFn });
  assert.deepEqual((await client.getProfile(scope)).sections.map((s) => s.name), []); // the type says they are there
  await client.getProfile(scope, { maxTokens: 300, projectKey: "billing", includePrivate: true, includeSections: false });
  assert.deepEqual([calls[0].method, calls[0].url], ["GET", "http://x/v1/profile?workspace_id=w&project_id=p"]);
  assert.equal(calls[1].url, "http://x/v1/profile?workspace_id=w&project_id=p&max_tokens=300&project_key=billing&include_private=true&include_sections=false");
});

test("pages follows next_cursor until empty and stops at maxPages", async () => {
  const seen: Array<string | undefined> = [];
  const client = new ArkismClient({ baseUrl: "http://x" });
  const page = async (cursor?: string) => {
    seen.push(cursor);
    return cursor === "c2" ? { items: [3], next_cursor: "" } : { items: cursor ? [2] : [1], next_cursor: cursor ? "c2" : "c1" };
  };
  const all: number[] = [];
  for await (const item of client.pages(page)) all.push(item);
  assert.deepEqual(all, [1, 2, 3]);
  assert.deepEqual(seen, [undefined, "c1", "c2"]);
  const capped: number[] = [];
  for await (const item of client.pages(page, 2)) capped.push(item);
  assert.deepEqual(capped, [1, 2]);
});

test("generated methods build paths and queries", async () => {
  const { calls, fetchFn } = fake([{ status: 200, body: { items: [], next_cursor: null, authority: {} } }]);
  const client = new ArkismClient({ baseUrl: "http://x", fetch: fetchFn });
  await client.getV1Memories({ workspace_id: "w s", project_id: "p", limit: 2 });
  assert.equal(calls[0].url, "http://x/v1/memories?workspace_id=w+s&project_id=p&limit=2");
});

test("routes that need a body or a scope take one", async () => {
  const { calls, fetchFn } = fake([{ status: 200, body: {} }]);
  const client = new ArkismClient({ baseUrl: "http://x", fetch: fetchFn });
  await client.postV1MentalModels({ scope, title: "Deploys", query: "how do we deploy?" });
  await client.getV1Prompts(scope);
  // @ts-expect-error title and query are required
  await client.postV1MentalModels({ scope });
  assert.deepEqual(calls[0].body, { scope, title: "Deploys", query: "how do we deploy?" });
  assert.equal(calls[1].url, "http://x/v1/prompts?workspace_id=w&project_id=p");
});

test("a deferred call (202) is followed to its operation result", async () => {
  const { calls, fetchFn } = fake([{ status: 202, body: { kind: "deferred_call", location: "/v1/operations/d1?workspace_id=w" } }, { status: 200, body: { status: "running" } }, { status: 200, body: { status: "done", result: { ok: 1 } } }]);
  const client = new ArkismClient({ baseUrl: "http://x", fetch: fetchFn, retry: { sleep: async () => {} } });
  assert.deepEqual(await client.request("POST", "/v1/skills/generate", undefined, {}), { ok: 1 });
  assert.equal(calls[2].url, "http://x/v1/operations/d1?workspace_id=w");
  const failed = fake([{ status: 202, body: { kind: "deferred_call", location: "/v1/operations/d2" } }, { status: 200, body: { status: "failed", error: "dependency_unavailable" } }]);
  const other = new ArkismClient({ baseUrl: "http://x", fetch: failed.fetchFn, retry: { sleep: async () => {} } });
  await assert.rejects(other.request("POST", "/v1/skills/generate", undefined, {}), (e: ArkismError) => e.status === 500 && (e.body as { code: string }).code === "dependency_unavailable");
});
