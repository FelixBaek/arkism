const test = require("node:test"), assert = require("node:assert/strict");

test("loadFailure tells an unreachable server from each kind of answer", async () => {
  const { loadFailure } = await import("./modules/appApi.mjs");
  const cases = [
    [{ code: "memory_list_invalid" }, true, "서버 답을 읽지 못했어요"],
    [{ status: 401 }, true, "서버가 접속을 거절했어요"],
    [{ code: "access_denied" }, true, "서버가 접속을 거절했어요"],
    [{ status: 503, code: "dependency_unavailable" }, true, "서버에 문제가 생겼어요"],
    [{ status: 404 }, true, "서버가 요청을 받지 않았어요"],
    [new Error("Failed to fetch"), false, "서버 연결이 끊겼어요"],
    [undefined, false, "서버 연결이 끊겼어요"],
  ];
  for (const [error, reached, title] of cases) {
    const got = loadFailure(error);
    assert.equal(got.reached, reached, title);
    assert.equal(got.title, title);
  }
  assert.equal(loadFailure({ code: "x_invalid" }).code, "x_invalid");
});

test("binary requests return the file's bytes from the app bridge, and an error stays a coded error", async () => {
  const { createAppApi } = await import("./modules/appApi.mjs");
  const sent = [];
  const replies = [{ status: 200, body: "AQID" }, { status: 413, body: "{\"code\":\"payload_too_large\"}" }, { status: 200, body: "{\"ok\":1}" }];
  const deps = { state: { server: "http://s", token: "t", scope: {} }, trimSlash: (s) => s, readJSON: (t) => { try { return JSON.parse(t); } catch (_) { return null; } },
    tauri: { invoke: async (cmd, a) => { sent.push(a); return replies.shift(); } } };
  const api = createAppApi(deps);
  assert.deepEqual([...await api.request("/v1/wiki/export", { binary: true })], [1, 2, 3]);
  assert.equal(sent[0].binary, true);
  await assert.rejects(api.request("/v1/wiki/export", { binary: true }), (e) => e.code === "payload_too_large" && e.status === 413);
  assert.deepEqual(await api.request("/v1/x"), { ok: 1 });
  assert.equal("binary" in sent[2], false); // plain calls keep the old command shape
});

test("requests carry the app's language for the server's date reading, and no language sends none", async () => {
  const { createAppApi } = await import("./modules/appApi.mjs");
  const sent = [];
  const deps = { state: { server: "http://s", token: "t", scope: {} }, trimSlash: (s) => s, readJSON: (t) => JSON.parse(t), lang: () => "de",
    tauri: { invoke: async (cmd, a) => { sent.push(a); return { status: 200, body: "{}" }; } } };
  await createAppApi(deps).request("/v1/recall");
  await createAppApi({ ...deps, lang: () => "" }).request("/v1/recall");
  assert.deepEqual(sent.map((a) => a.lang), ["de", null]);
});

test("a form upload goes to the app bridge as multipart bytes with its boundary, and a browser posts the same bytes", async () => {
  const { createAppApi } = await import("./modules/appApi.mjs");
  const calls = [];
  const deps = { state: { server: "http://s", token: "t", scope: {} }, trimSlash: (s) => s, readJSON: (t) => { try { return JSON.parse(t); } catch (_) { return null; } },
    tauri: { invoke: async (cmd, body, o) => { calls.push([cmd, body, o]); return { status: 200, body: "{\"files\":[]}" }; } } };
  const form = new FormData();
  form.append("metadata", "{\"scope\":{}}");
  form.append("file", new Blob(["hello"]), "a.md");
  assert.deepEqual(await createAppApi(deps).request("/v1/files/memories/batch", { form }), { files: [] });
  const [cmd, body, o] = calls[0], text = new TextDecoder().decode(body), type = o.headers["x-arkism-content-type"];
  assert.equal(cmd, "api_upload");
  assert.ok(body instanceof Uint8Array && /^multipart\/form-data; boundary=/.test(type), type);
  assert.ok(text.indexOf('name="metadata"') < text.indexOf('filename="a.md"') && text.includes("hello"), "metadata first, then the file");
  assert.equal(o.headers["x-arkism-base"], "http://s");
  const fetched = [];
  const saved = global.fetch;
  global.fetch = async (url, init) => { fetched.push([url, init]); return { status: 413, text: async () => "{\"code\":\"artifact_too_large\"}" }; };
  try { await assert.rejects(createAppApi({ ...deps, tauri: null }).request("/v1/files/memories/batch", { form }), (e) => e.code === "artifact_too_large"); }
  finally { global.fetch = saved; }
  assert.equal(fetched[0][0], "http://s/v1/files/memories/batch");
  assert.match(fetched[0][1].headers["Content-Type"], /^multipart\/form-data; boundary=/);
});

test("a call the server answers later (202) is followed to its operation: the result comes back, a failure keeps its code", async () => {
  const { createAppApi } = await import("./modules/appApi.mjs");
  const sent = [], accepted = { status: 202, body: JSON.stringify({ operation_id: "deferred-1", kind: "deferred_call", status: "running", location: "/v1/operations/deferred-1?workspace_id=w" }) };
  const replies = [accepted, { status: 200, body: "{\"status\":\"running\"}" }, { status: 200, body: "{\"status\":\"done\",\"result\":{\"draft\":7}}" },
    accepted, { status: 200, body: "{\"status\":\"failed\",\"error\":\"conflict\"}" }, { status: 202, body: "{\"job_id\":\"j\"}" }];
  const deps = { state: { server: "http://s", token: "t", scope: {} }, trimSlash: (s) => s, readJSON: (t) => JSON.parse(t), wait: async () => {},
    tauri: { invoke: async (cmd, a) => { sent.push(`${a.method} ${a.path}`); return replies.shift(); } } };
  const api = createAppApi(deps);
  assert.deepEqual(await api.request("/v1/skills/generate", { method: "POST", body: "{}" }), { draft: 7 });
  assert.deepEqual(sent, ["POST /v1/skills/generate", "GET /v1/operations/deferred-1?workspace_id=w", "GET /v1/operations/deferred-1?workspace_id=w"]);
  await assert.rejects(api.request("/v1/skills/generate", { method: "POST", body: "{}" }), (e) => e.code === "conflict" && e.status === 500);
  assert.deepEqual(await api.request("/v1/spaces/w/p/export", { method: "POST" }), { job_id: "j" }); // other 202 answers pass through
});

test("no answer reads as words, whoever failed: the browser, the app's bridge or the proxy in front of the server", async () => {
  const { createAppApi } = await import("./modules/appApi.mjs");
  const heard = [], readJSON = (t) => { try { return JSON.parse(t); } catch (_) { return null; } };
  const deps = { state: { server: "http://s", token: "t", scope: {} }, trimSlash: (s) => s, readJSON, heard: (...a) => heard.push(a) };
  const bridge = (answer) => createAppApi({ ...deps, tauri: { invoke: async () => { if (typeof answer === "string") throw answer; return answer; } } }).request("/v1/x").then(() => null, (e) => e);
  const saved = global.fetch;
  global.fetch = async () => { throw new TypeError("Failed to fetch"); };
  const direct = () => createAppApi({ ...deps, tauri: null }).request("/v1/x").then(() => null, (e) => e);
  let browser, aborted;
  try {
    browser = await direct();
    global.fetch = async () => { throw new DOMException("stopped", "AbortError"); };
    aborted = await direct();
  } finally { global.fetch = saved; }
  const html = "<html><body>502 Bad Gateway</body></html>";
  for (const [e, code, words] of [
    [browser, "server_unreachable", "서버에 닿지 못했어요"],
    [await bridge("server_unreachable: error sending request for url"), "server_unreachable", "서버에 닿지 못했어요"],
    [await bridge({ status: 502, body: html }), "server_unreachable", "서버에 닿지 못했어요"],
    [await bridge({ status: 504, body: html }), "server_timeout", "서버가 제때 답하지 않았어요"],
    [await bridge("server_unreachable: operation timed out"), "server_timeout", "서버가 제때 답하지 않았어요"]
  ]) {
    assert.deepEqual([e.code, e.message, e.status], [code, words, 0]);
    assert.ok(e.cause, "the technical reason stays on the error");
  }
  assert.deepEqual(heard.splice(0), [[false], [false], [false], [false], [false]]);

  const busy = await bridge({ status: 503, body: "{\"code\":\"dependency_unavailable\"}" });
  assert.deepEqual([busy.code, busy.status], ["dependency_unavailable", 503]); // Arkism itself answered: its code decides
  const refused = await bridge("path_not_allowed");
  assert.deepEqual([refused.message, refused.code], ["path_not_allowed", undefined]); // the app's own refusal says nothing about the server
  assert.equal(aborted.name, "AbortError"); // the app stopped it itself
  assert.deepEqual(heard, [[true, 503]]);
});
