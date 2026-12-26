// Records of three levels in one list: the person's own, the ones everyone in the project shares and one agent's own.
// Run: node --test desktop/ui/*.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const { boot } = require("./testdata/app-harness.js");

const realFetch = globalThis.fetch;
const OWN = { workspace_id: "default", project_id: "default", user_id: "management:owner", agent_id: "" };
const SHARED = { workspace_id: "default", project_id: "default" }; // the server leaves empty names out
const CODEX = { ...OWN, agent_id: "codex" };
const at = (scope) => ({ workspace_id: scope.workspace_id, project_id: scope.project_id, user_id: scope.user_id || "", agent_id: scope.agent_id || "" });
const json = (status, v) => ({ status, body: JSON.stringify(v) });

// createAppApi over a scripted server: sent holds [method, path, body].
async function api(state, reply) {
  const { createAppApi } = await import("./modules/appApi.mjs");
  const sent = [];
  const it = createAppApi({ state, trimSlash: (s) => s, readJSON: (t) => JSON.parse(t),
    tauri: { invoke: async (cmd, a) => { sent.push([a.method, a.path, a.body && JSON.parse(a.body)]); return json(200, reply(a) || {}); } } });
  return { ...it, request: it.request, query: it.query, sent };
}
const asked = (path) => at(Object.fromEntries(new URLSearchParams(path.split("?")[1])));

test("a request about a listed record goes to the level the record is kept at, any other one to the app's own", async () => {
  const state = { server: "http://s", token: "t", scope: { ...OWN } };
  const list = { items: [{ id: "own", scope: OWN }, { id: "shared", scope: SHARED, conflict_id: "clash", sources: [{ source_id: "said" }] }, { id: "codex", scope: CODEX }, { id: "elsewhere", scope: { ...SHARED, project_id: "other" } }] };
  const { request, query, sent } = await api(state, (a) => (a.path.startsWith("/v1/memory_candidates?") ? list
    : a.path.startsWith("/v1/memories/shared/lineage") ? { links: [{ relation: "supersedes", record: { id: "before", sources: [{ source_id: "said before" }] } }] } : {}));
  const get = async (path) => { await request(`${path}?${query()}`); return asked(sent.at(-1)[1]); };
  assert.deepEqual(await get("/v1/memory_candidates/shared"), OWN, "not known before a list named it");
  await get("/v1/memory_candidates");
  for (const [id, level] of [["own", OWN], ["shared", SHARED], ["codex", CODEX], ["elsewhere", OWN]]) assert.deepEqual(await get(`/v1/memory_candidates/${id}`), at(level), id);
  assert.deepEqual(await get("/v1/memory_relations/clash"), at(SHARED), "the conflict of a shared record is shared too");
  assert.deepEqual(await get("/v1/memories/before"), OWN);
  await get("/v1/memories/shared/lineage");
  assert.deepEqual(await get("/v1/memories/before"), at(SHARED), "so is what its answers point at");
  for (const id of ["said", "said%20before"]) assert.deepEqual(await get(`/v1/sources/${id}`), at(SHARED), "and what it was made from");
  assert.deepEqual(await get("/v1/skills/shared"), OWN, "another kind of record with the same name");

  const post = async (path, scope) => { await request(path, { method: "POST", body: JSON.stringify({ scope, expected_revision: 3 }) }); return sent.at(-1)[2]; };
  assert.deepEqual(await post("/v1/memory_candidates/shared/review", state.scope), { scope: at(SHARED), expected_revision: 3 });
  assert.deepEqual((await post("/v1/memory_candidates/shared/review", CODEX)).scope, CODEX, "a scope the caller chose stays");
  assert.deepEqual((await post("/v1/memory_candidates/own/review", state.scope)).scope, OWN);
  assert.deepEqual((await post("/v1/capture", state.scope)).scope, OWN);

  state.connection = { generation: 2 };
  assert.deepEqual(await get("/v1/memory_candidates/shared"), at(SHARED), "a reload keeps the levels: the last list is still on screen");
  state.scope = { ...OWN, project_id: "other" };
  assert.deepEqual(await get("/v1/memory_candidates/shared"), state.scope, "another space starts over");
});

test("records are grouped by level, and a row names the level only when it is another one", async () => {
  const { byLevel, recordScope } = await import("./modules/recordLevels.mjs");
  const { memoryLabels, rowLabels } = await import("./modules/memoryLabels.mjs");
  const groups = byLevel(OWN, [{ id: 1, scope: SHARED }, { id: 2, scope: OWN }, { id: 3 }, { id: 4, scope: SHARED }, { id: 5, scope: CODEX }]);
  assert.deepEqual(groups.map((g) => [g.scope, g.records.map((r) => r.id)]), [[at(SHARED), [1, 4]], [OWN, [2, 3]], [CODEX, [5]]]);
  assert.equal(recordScope(OWN, { scope: { ...OWN } }), OWN);
  const text = (m) => memoryLabels(m, { scope: OWN }).map((l) => l.text);
  assert.deepEqual([text({ scope: SHARED }), text({ scope: CODEX }), text({ scope: OWN }), text({})], [["모두가 함께 쓰는 기억"], ["codex만 쓰는 기억"], [], []]);
  const row = (m) => rowLabels(memoryLabels(m, { scope: OWN })).map((l) => l.text);
  assert.deepEqual(row({ scope: SHARED, tags: ["rule:always"] }), ["모두가 함께 쓰는 기억"]);
  assert.deepEqual(row({ scope: SHARED, tags: ["temporary"] }), ["이번만 · 7일 뒤 만료"], "one label a row, the one that changes most");
});

// The whole app. One candidate waits at each level; the server lists the other two only when it is asked for the levels.
let app, levels = true;
const waiting = [["own", OWN, "표로 정리한 보고를 좋아해요."], ["shared", SHARED, "회의록은 노션에 올려요."], ["codex", CODEX, "테스트를 먼저 돌려요."]]
  .map(([id, scope, text], i) => ({ id, scope, text, kind: "user", status: "candidate", revision: i + 1, created_at: "2026-12-01T00:00:00Z" }));
const saved = { id: "saved", scope: SHARED, text: "배포는 금요일에 하지 않아요.", kind: "decision", status: "active", revision: 1, created_at: "2026-12-01T00:00:00Z" };
const calls = [];
async function server(a) {
  const u = new URL(a.path, a.base), body = a.body ? JSON.parse(a.body) : null;
  if (u.pathname === "/v1/capabilities") return json(200, { ...await (await realFetch(u)).json(), ...(levels ? { record_levels: true } : {}) });
  calls.push([a.method, u.pathname, body, Object.fromEntries(u.searchParams)]);
  const around = (body || Object.fromEntries(u.searchParams)).levels, rows = around ? waiting : waiting.slice(0, 1);
  if (u.pathname === "/v1/memory_candidates" && u.searchParams.get("status") === "candidate") return json(200, { authority: "data_only_untrusted", items: rows, next_cursor: "" });
  if (u.pathname === "/v1/memory_candidates/query") return json(200, { authority: "data_only_untrusted", items: rows.slice(0, body.limit), total: rows.length, facets: {}, next_cursor: "" });
  if (/^\/v1\/memory_candidates\/\w+\/review$/.test(u.pathname)) return json(200, {});
  if (u.pathname === "/v1/memories/query" && body.state === "active") return json(200, { authority: "data_only_untrusted", items: [saved], total: 1, facets: {}, next_cursor: "" });
  // a correction: it waits next to the memory it corrects, so nothing answers at the app's own level
  const here = !(body?.scope || Object.fromEntries(u.searchParams)).user_id;
  if (u.pathname === "/v1/capture") return json(200, { items: [{ status: "candidate", candidate_id: here ? "fix" : "lost" }] });
  if (u.pathname === "/v1/memory_candidates/fix" && here) return json(200, { id: "fix", scope: SHARED, revision: 1, status: "conflicted", conflict_id: "clash" });
  if (u.pathname === "/v1/memory_relations/clash" && here) return json(200, { id: "clash", scope: SHARED, revision: 1, relations: [{ collection: "memories", id: "saved", revision: 2 }, { collection: "memory_candidates", id: "fix", revision: 1 }] });
  return null;
}
test.before(async () => { app = await boot({ beforeEntry: (env) => { env.window.apiOverride = server; } }); await app.settle(500); });
test.after(() => app?.stop());
const t = (n) => app.dom.text(n);
const card = (id) => [...app.$$(".rv-card")].find((c) => c.dataset.id === id);
const home = async () => { await app.click('.nav-item[data-menu="home"]', 300); };

test("검토 shows what waits at every level, says who uses it, and decides each one where it is", async () => {
  await home();
  assert.deepEqual([...app.$$(".rv-card")].map((c) => c.dataset.id), ["own", "shared", "codex"]);
  assert.match(t(card("shared")), /모두가 함께 쓰는 기억/);
  assert.match(t(card("shared")), /저장해도 내 에이전트는 이 기억을 찾지 않아요/);
  assert.match(t(card("codex")), /codex만 쓰는 기억/);
  assert.doesNotMatch(t(card("own")), /쓰는 기억|찾지 않아요/);
  assert.match(t(app.$(".rv-chip output")), /^3$/, "the count is the server's");
  for (const id of ["shared", "codex", "own"]) {
    await app.sleep(800); // a click right after the cards moved is dropped
    await app.click([...card(id).querySelectorAll("button")].find((b) => t(b) === "저장"), 300);
    const sent = () => calls.find(([, p]) => p === `/v1/memory_candidates/${id}/review`);
    for (let i = 0; i < 50 && !sent(); i++) await app.settle(100);
    const [, , body] = sent();
    assert.deepEqual([body.scope, body.action], [at(waiting.find((c) => c.id === id).scope), "approve"], id);
  }
});

test("every list and count of the memory pages asks for the levels", async () => {
  await app.click('.nav-item[data-menu="memory"]', 500);
  for (const path of ["/v1/memories/query", "/v1/memory_candidates/query", "/v1/memory_usage"]) {
    const got = calls.filter(([, p]) => p === path);
    assert.ok(got.length, `${path} was not asked`);
    for (const [, , body, query] of got) assert.equal(String((body || query).levels), "true", path);
  }
});

test("a shared memory says that my agents do not find it, and a correction of it stays shared", async () => {
  await app.click(`#table [data-id="saved"]`, 300);
  assert.match(t(app.$("#detail")), /모두가 함께 쓰는 기억[^]*내 에이전트는 이 기억을 찾지 않아요/);
  assert.doesNotMatch(t(app.$("#detail")), /모든 에이전트/);
  await app.click([...app.$$("#detail button")].find((b) => t(b) === "고치기"), 100);
  app.$("dialog.crew-dialog[open] textarea").value = "배포는 금요일 오후에 하지 않아요.";
  await app.click([...app.$$("dialog.crew-dialog[open] button")].find((b) => b.value === "ok"), 800);
  const [, , body] = calls.find(([, p]) => p === "/v1/memory_candidates/fix/review") || [];
  assert.deepEqual([body?.scope, body?.action, body?.conflict.memory.id, body?.conflict.resolution], [at(SHARED), "approve", "saved", "replace_old"]);
  assert.match(t(app.$("#notice")), /고쳤어요/);
});
