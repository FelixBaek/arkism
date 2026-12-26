// Run with: node --test desktop/ui/*.test.js
const test = require("node:test");
const assert = require("node:assert/strict");
const dom = require("./testdata/fake-dom.cjs");
const { document } = dom.install();
const h = dom.helpers(document);
dom.Element.prototype.setCustomValidity = function (m) { this.validity = m; };
dom.Element.prototype.reportValidity = function () { this.reported = (this.reported || 0) + 1; return !this.validity; };
const store = new Map();
let storageBroken = false;
globalThis.localStorage = {
  getItem: (k) => (store.has(k) ? store.get(k) : null),
  setItem: (k, v) => { if (storageBroken) throw new Error("quota"); store.set(k, String(v)); },
  removeItem: (k) => store.delete(k)
};
require("./failure.js");
require("./memory-management.js");
require("./privacy.js");

let answers = [], texts = [];
const asked = [];
globalThis.ask = async (message, ok) => { asked.push([message, ok]); return answers.shift(); };
globalThis.askText = async () => texts.shift();

function setup(handler, more = {}) {
  const calls = [], notices = [];
  let changed = 0;
  const state = { server: "s", token: "t", scope: { workspace_id: "w" }, selected: "m1", ...more };
  const request = async (path, opts) => { calls.push({ path, opts, body: opts?.body ? JSON.parse(opts.body) : null }); return handler(path, opts, state); };
  const section = (title, aside) => { const s = h.el("section", "section"); const t = h.el("h3", "", title); if (aside) t.append(h.el("small", "", aside)); s.append(t); return s; };
  const api = window.ArkismPrivacy({ state, el: h.el, button: h.button, request, query: (o = {}) => h.query(o), notice: (m) => notices.push(m), section, recordScope: (own, m) => (m.scope ? { ...own, ...m.scope } : own), afterChange: async () => { changed++; } });
  return { api, calls, notices, state, changed: () => changed };
}
const btn = (root, label) => dom.buttons(root, label)[0];
const memory = { id: "m1", revision: 3, status: "active", text: "홍길동 메일", sources: [{ source_id: "s2" }, {}], source_event_id: "s1" };

test("expiry picks post the chosen time and report each failure without locking the buttons", async () => {
  let fail = null;
  const t = setup(() => { if (fail) throw new Error(fail); return {}; });
  const [expiry, danger] = t.api.memorySections({ ...memory, expires_at: "2030-01-01T00:00:00Z" });
  assert.match(expiry.textContent, /만료일/);
  assert.match(danger.textContent, /개인정보 지우기/);
  btn(expiry, "1주").click(); await dom.flush();
  const week = Date.parse(t.calls[0].body.expires_at) - Date.now();
  assert.ok(Math.abs(week - 7 * 86400000) < 3 * 86400000);
  assert.equal(t.calls[0].path, "/v1/memories/m1/expiry");
  assert.equal(t.calls[0].body.expected_revision, 3);
  assert.match(t.notices[0], /까지만 써요/);
  assert.equal(t.changed(), 1);
  assert.ok(btn(expiry, "1개월").disabled, "buttons stay locked until the view is redrawn");
  const fresh = () => t.api.memorySections({ ...memory, expires_at: "2030-01-01T00:00:00Z" })[0];
  btn(fresh(), "1개월").click(); await dom.flush();
  btn(fresh(), "3개월").click(); await dom.flush();
  btn(fresh(), "만료일 지우기").click(); await dom.flush();
  assert.equal(t.calls.length, 4);
  assert.equal(t.calls.at(-1).body.expires_at, null);
  assert.equal(t.notices.at(-1), "만료일을 지웠어요. 계속 써요.");
  const again = fresh();
  for (const [code, want] of [["revision_conflict", /그새 바뀐/], ["access_denied", /바꿀 수 없어요/], ["boom", /만료일을 바꾸지 못했어요 \(알 수 없는 문제가 생겼어요\)/]]) {
    fail = code; btn(again, "1주").click(); await dom.flush();
    assert.match(t.notices.at(-1), want);
    assert.ok(again.querySelectorAll("button, input").every((b) => !b.disabled));
  }
});

test("a typed expiry date must be after today", async () => {
  const t = setup(() => ({}));
  const [expiry] = t.api.memorySections(memory);
  assert.equal(btn(expiry, "만료일 지우기"), undefined);
  const date = expiry.querySelector("input");
  btn(expiry, "날짜로 정하기").click();
  assert.equal(date.validity, "오늘 이후 날짜를 고르세요.");
  date.value = "2000-01-01"; btn(expiry, "날짜로 정하기").click();
  assert.equal(t.calls.length, 0);
  dom.fire(date, "input"); assert.equal(date.validity, "");
  date.value = "2999-02-03"; btn(expiry, "날짜로 정하기").click(); await dom.flush();
  assert.equal(new Date(t.calls[0].body.expires_at).getFullYear(), 2999);
});

test("erasing one memory asks twice, erases its sources and keeps a receipt id", async () => {
  store.clear();
  const t = setup((path) => {
    if (path.startsWith("/v1/sources/s1/derived")) return { items: [{ id: "m1" }, { id: "m9" }] };
    if (path.startsWith("/v1/sources/s2/derived")) throw new Error("down");
    if (path === "/v1/privacy/deletions") return { id: "job-1" };
    return {};
  });
  const [danger] = t.api.memorySections({ ...memory, status: "candidate" });
  answers = [false];
  btn(danger, "영구 삭제").click(); await dom.flush();
  assert.equal(t.calls.filter((c) => c.opts?.method === "POST").length, 0);
  answers = [true, false];
  btn(danger, "영구 삭제").click(); await dom.flush();
  assert.equal(t.calls.filter((c) => c.opts?.method === "POST").length, 0);
  answers = [true, true]; asked.length = 0;
  btn(danger, "영구 삭제").click(); await dom.flush();
  // both steps name the act and what goes with it; the last button says 영구 삭제, not a bare 확인
  assert.match(asked[0][0], /영구 삭제할까요/); assert.match(asked[0][0], /원본 대화 기록 2개/); assert.match(asked[0][0], /되살릴 수 없어요/);
  assert.match(asked[1][0], /원본 대화 기록 2개/); assert.equal(asked[1][1], "영구 삭제");
  const post = t.calls.find((c) => c.path === "/v1/privacy/deletions");
  assert.deepEqual(post.body.target_ids, ["s1", "s2"]);
  assert.equal(post.body.target_type, "source_event");
  assert.match(post.body.idempotency_key, /^desktop:/);
  assert.equal(t.state.selected, null);
  assert.equal(t.changed(), 1);
  assert.match(t.notices.at(-1), /삭제 요청을 접수했어요/);
  const saved = JSON.parse([...store.values()][0]);
  assert.equal(saved[0].id, "job-1");
  assert.equal(btn(danger, "영구 삭제").disabled, false);
});

test("a memory without sources is deleted directly and errors are explained", async () => {
  let fail = null;
  const t = setup(() => { if (fail) throw new Error(fail); return {}; });
  const m = { id: "m2", revision: 1, status: "candidate", text: "x" };
  const [danger] = t.api.memorySections(m);
  answers = [true, true];
  btn(danger, "영구 삭제").click(); await dom.flush();
  assert.equal(t.calls[0].opts.method, "DELETE");
  assert.equal(t.calls[0].path, "/v1/memories/m2");
  for (const [code, want] of [["access_denied", /지울 수 없어요/], ["revision_conflict", /진행 중/], ["not_found", /이미 지워졌/], ["odd", /지우지 못했어요 \(알 수 없는 문제가 생겼어요\)/]]) {
    fail = code; answers = [true, true];
    btn(danger, "영구 삭제").click(); await dom.flush();
    assert.match(t.notices.at(-1), want);
  }
});

test("source erasure is split into the server's 64-id batches", async () => {
  storageBroken = true;
  const t = setup((path) => (path === "/v1/privacy/deletions" ? {} : { items: [] }));
  const many = { id: "m3", revision: 1, status: "candidate", text: "x", sources: Array.from({ length: 65 }, (_, i) => ({ source_id: `id${String(i).padStart(3, "0")}` })) };
  answers = [true, true];
  btn(t.api.memorySections(many)[0], "영구 삭제").click(); await dom.flush(20);
  const posts = t.calls.filter((c) => c.path === "/v1/privacy/deletions");
  assert.deepEqual(posts.map((p) => p.body.target_ids.length), [64, 1]);
  storageBroken = false;
});

test("deletion history reads each stored receipt and never treats a failed read as done", async () => {
  store.clear();
  const t = setup((path) => {
    if (path.startsWith("/v1/privacy/deletions/bad")) throw new Error("x");
    return { privacy_deletion: { state: "completed", report: { live_access_removed: true, backup_expiry_pending: true } } };
  });
  const key = `arkism.privacyReceipts:${JSON.stringify([t.state.server, t.state.scope])}`;
  const now = new Date().toISOString();
  store.set(key, JSON.stringify([{ id: "ok-1", at: now }, { id: "bad", at: now }, { id: "bad id!", at: now }, { id: "old", at: "2000-01-01" }]));
  const g = t.api.settingsGroup(); document.body.append(g);
  const box = g.querySelector("details");
  dom.fire(box, "toggle"); // closed: nothing
  assert.equal(t.calls.length, 0);
  box.open = true; dom.fire(box, "toggle"); dom.fire(box, "toggle"); await dom.flush();
  assert.deepEqual(t.calls.map((c) => c.path.split("?")[0]), ["/v1/privacy/deletions/bad", "/v1/privacy/deletions/ok-1"]);
  assert.match(box.textContent, /서버에서 다 지웠어요/);
  assert.match(box.textContent, /목록과 검색에서 빼기: 끝났어요/);
  assert.match(box.textContent, /실행 기록 지우기: 아직이에요/);
  assert.match(box.textContent, /백업: 지우기 전에 만든 백업에 아직 남아 있을 수 있어요/);
  assert.match(box.textContent, /상태를 읽지 못했어요\. 다 지워졌는지는 아직 알 수 없어요/);
  store.set(key, "not json"); box.open = true; dom.fire(box, "toggle"); await dom.flush();
  assert.match(box.textContent, /접수한 삭제 요청 기록이 없어요/);
  store.set(key, JSON.stringify({ id: "x" })); dom.fire(box, "toggle"); await dom.flush();
  assert.match(box.textContent, /기록이 없어요/);
  g.remove();
});

test("the storage audit says what it checked and never claims a clean archive on failure", async () => {
  let result = null;
  const t = setup(() => { if (!result) throw new Error("x"); return result; });
  const g = t.api.settingsGroup();
  const audit = btn(g, "남은 조각 찾아보기"), out = audit.nextSibling;
  assert.match(out.textContent, /지우지는 않아요/);
  for (const [r, want] of [[{ state: "checked_scope", orphan_candidates: 0 }, /남은 조각이 없어요\. 따로 만든 백업과 내려받은 파일은 확인하지 못해요/], [{ state: "checked_scope", orphan_candidates: 2 }, /조각이 2개 있어요/], [{ state: "partial", orphan_candidates: 5 }, /5개 이상/],
    [{ state: "incomplete" }, /끝까지 찾아보지 못했어요\. 남은 조각이 없다는 뜻은 아니에요/], [null, /찾아보지 못했어요 \(.+\)\. 남은 조각이 없다는 뜻은 아니에요/]]) {
    result = r; audit.click(); await dom.flush();
    assert.match(out.textContent, want);
    assert.equal(audit.disabled, false);
  }
});

test("a memory of another level is erased where it is kept, and its receipt says where", async () => {
  store.clear();
  const t = setup((path) => (path === "/v1/privacy/deletions" ? { id: "job-2" } : { items: [] }), { scope: { workspace_id: "w", user_id: "me" } });
  answers = [true, true];
  btn(t.api.memorySections({ ...memory, scope: { user_id: "", agent_id: "" } })[1], "영구 삭제").click(); await dom.flush();
  assert.deepEqual(t.calls.find((c) => c.path === "/v1/privacy/deletions").body.scope, { workspace_id: "w", user_id: "", agent_id: "" });
  const g = t.api.settingsGroup(); document.body.append(g);
  const box = g.querySelector("details"); box.open = true; t.calls.length = 0; dom.fire(box, "toggle"); await dom.flush();
  assert.match(t.calls[0].path, /^\/v1\/privacy\/deletions\/job-2\?/);
  assert.equal(new URLSearchParams(t.calls[0].path.split("?")[1]).get("user_id"), null, "asked at the shared level");
  g.remove();
});

// ---- the whole search, on a server that has one
const found = (collection, id, more = {}) => ({ collection, id, erasable: true, user_id: "me", ...more });
const page = (items, more = {}) => ({ items, covers: "everyone", erasing: 0, unreadable: 0, denied: [], ...more });
const kinds = (g) => g.querySelectorAll(".privacy-kinds label").map((l) => [l.querySelector("span").textContent, l.querySelector("small").textContent, l.querySelector("input").checked, !!l.querySelector("input").disabled]);
const tick = (g, label, on) => { const box = g.querySelectorAll(".privacy-kinds label").find((l) => l.querySelector("span").textContent === label).querySelector("input"); box.checked = on; dom.fire(box, "change"); };
const whole = (handler, more) => setup(handler, { caps: { privacy_search: true }, scope: { workspace_id: "w", project_id: "p", user_id: "me" }, ...more });
function screen(t) {
  const g = t.api.settingsGroup(); document.body.append(g);
  const form = g.querySelector("form"), input = form.querySelector("input"), status = g.querySelector("[role=status]");
  return { g, input, status, search: async (phrase) => { input.value = phrase; dom.fire(form, "submit"); await dom.flush(20); } };
}

test("the whole search lists every kind it found, what it cannot erase and where it did not look", async () => {
  store.clear();
  const pages = [
    page([found("memories", "m1"), found("memory_candidates", "m1"), found("memory_candidates", "c2"), found("sources", "s1")], { next_cursor: "a", store: "directives", erasing: 2 }),
    page([found("directives", "d1", { user_id: undefined }), found("skills", "k1", { user_id: undefined, erasable: false }), found("sources", "k2", { erasable: false })], { next_cursor: "b", store: "session_archives", denied: ["crew_runs"] }),
    page([found("session_archives", "h1", { user_id: "bob" }), found("evaluations", "e1", { erasable: false })], { unreadable: 3 })
  ];
  const said = [];
  let s;
  const t = whole((path) => { if (path !== "/v1/privacy/search") return {}; said.push(s.status.textContent); return pages[t.calls.filter((c) => c.path === path).length - 1]; });
  s = screen(t);
  assert.match(s.g.textContent, /종류별로 찾아 보여 드려요/);
  await s.search(" 홍길동 ");
  assert.deepEqual(t.calls.map((c) => c.body), [undefined, "a", "b"].map((cursor) => ({ scope: t.state.scope, q: "홍길동", ...(cursor ? { cursor } : {}) })));
  assert.deepEqual(said, ["찾는 중…", "찾는 중… 규칙 확인 중 · 지금까지 3개", "찾는 중… 대화 기록 확인 중 · 지금까지 6개"]);
  assert.equal(s.status.textContent, "“홍길동”가 들어간 기록 8개를 찾았어요.", "an approved memory and its candidate are one");
  assert.deepEqual(kinds(s.g), [
    ["기억과 원본 기록", "3개", true, false], ["규칙", "1개", true, false], ["대화 기록", "1개", true, false], ["다른 사람의 기록도 지우기", "1개", true, false],
    ["스킬", "2개 · 여기서 지울 수 없어요", false, true], ["처리 기록", "1개 · 여기서 지울 수 없어요", false, true], ["에이전트 작업", "볼 권한이 없어 찾지 못했어요", false, true]]);
  for (const line of [/이미 지우고 있는 기록 2개/, /열 수 없는 기록 3개/, /서버 백업.*찾지 않아요/]) assert.match(s.g.textContent, line);
  assert.doesNotMatch(s.g.textContent, /관리자만/);
  // the choice changes how many go, and a redrawn page keeps it
  assert.ok(btn(s.g, "고른 5개 영구 삭제"));
  tick(s.g, "규칙", false); assert.ok(btn(s.g, "고른 4개 영구 삭제"));
  tick(s.g, "다른 사람의 기록도 지우기", false); assert.ok(btn(s.g, "고른 3개 영구 삭제"));
  const again = t.api.settingsGroup();
  assert.equal(again.querySelector("input").value, "홍길동");
  assert.deepEqual(kinds(again).slice(0, 4).map((k) => k[2]), [true, false, true, false]);
  tick(again, "기억과 원본 기록", false); assert.equal(btn(again, "고른 0개 영구 삭제").disabled, true);
  s.g.remove();
});

test("the picked records are erased where they are kept, and what is left is explained", async () => {
  store.clear();
  const many = Array.from({ length: 60 }, (_, i) => found("sources", `s${i}`));
  const t = whole((path, opts) => {
    if (path === "/v1/privacy/search") return page([found("directives", "d1", { user_id: undefined }), found("agent_runs", "r1"), ...many, found("memories", "m1", { agent_id: "codex" }), found("memory_candidates", "m1", { agent_id: "codex" }), found("wiki_pages", "w1")], { covers: "own" });
    const items = JSON.parse(opts.body).items, failed = [];
    for (const it of items) if (it.id === "d1") failed.push({ ...it, code: "access_denied" }); else if (it.id === "m1") failed.push({ ...it, code: "revision_conflict" });
    return { erased: items.length - failed.length, failed, deletions: items.some((it) => it.id === "s0") ? [{ id: "del-1" }, { id: "del-2", user_id: "me" }] : [] };
  });
  const s = screen(t); await s.search("홍길동");
  assert.match(s.g.textContent, /관리자만 찾을 수 있어요/);
  tick(s.g, "위키", false);
  answers = [true]; texts = ["홍길동"]; asked.length = 0;
  btn(s.g, "고른 63개 영구 삭제").click(); await dom.flush(30);
  assert.match(asked[0][0], /기록 63개를 영구히 지울까요/); assert.match(asked[0][0], /대화와 문서는 전체가/); assert.doesNotMatch(asked[0][0], /다른 사람/);
  const sent = t.calls.filter((c) => c.path === "/v1/privacy/erase").map((c) => c.body);
  assert.deepEqual(sent.map((b) => b.items.length), [50, 14]);
  for (const body of sent) assert.deepEqual([body.q, body.scope], ["홍길동", t.state.scope]);
  const items = sent.flatMap((b) => b.items);
  assert.ok(!items.some((it) => it.collection === "wiki_pages"));
  assert.deepEqual(items.filter((it) => it.id === "m1"), [{ collection: "memories", id: "m1", user_id: "me", agent_id: "codex" }, { collection: "memory_candidates", id: "m1", user_id: "me", agent_id: "codex" }]);
  assert.deepEqual(items.find((it) => it.id === "d1"), { collection: "directives", id: "d1" });
  const levels = items.map((it) => `${it.user_id || ""}/${it.agent_id || ""}`);
  assert.equal(levels.filter((l, i) => l !== levels[i - 1]).length, 3, "one level after the other");
  assert.match(s.status.textContent, /^기록 61개를 지웠어요/);
  assert.match(s.status.textContent, /1개는 지우지 못했어요\. 이 계정에 지울 권한이 없어요\./);
  assert.match(s.status.textContent, /1개는 지우지 못했어요\. 그새 바뀌었거나/, "a memory and its candidate are one");
  assert.equal(t.notices.at(-1), "기록 2개는 지우지 못했어요."); assert.equal(t.changed(), 1);
  assert.equal(kinds(s.g).length, 0);
  // the receipts keep the level of their records
  const saved = JSON.parse([...store.values()][0]).map(({ id, user_id, agent_id }) => ({ id, user_id, agent_id }));
  assert.deepEqual(saved, [{ id: "del-1", user_id: "", agent_id: "" }, { id: "del-2", user_id: "me", agent_id: "" }]);
  s.g.remove();
});

test("a search can be stopped, never mixes two spaces and shows no half result after an error", async () => {
  let answer;
  const t = whole(() => answer());
  const s = screen(t);
  let release; answer = () => new Promise((r) => { release = r; });
  await s.search("홍길동");
  assert.equal(s.g.querySelector("form button").disabled, true);
  btn(s.g, "그만 찾기").click();
  assert.equal(s.status.textContent, ""); assert.equal(btn(s.g, "그만 찾기").hidden, true);
  release(page([found("memories", "m1")])); await dom.flush();
  assert.equal(s.status.textContent, ""); assert.equal(kinds(s.g).length, 0);
  // the account changes while the server answers
  await s.search("홍길동"); t.state.token = "other"; release(page([found("memories", "m1")], { next_cursor: "x", store: "sources" })); await dom.flush();
  assert.equal(t.calls.length, 2); t.state.token = "t";
  assert.equal(t.api.settingsGroup().querySelector("[role=status]").textContent, "");
  // an error after the first part
  let n = 0; answer = () => { if (n++) throw new Error("down"); return page([found("memories", "m1")], { next_cursor: "x", store: "sources" }); };
  const u = screen(t); await u.search("홍길동");
  assert.match(u.status.textContent, /찾지 못했어요/); assert.equal(kinds(u.g).length, 0); assert.equal(btn(u.g, "영구 삭제"), undefined);
  answer = () => { throw new Error("access_denied"); }; await u.search("홍길동"); assert.match(u.status.textContent, /이 계정은 개인정보를 찾아 지울 수 없어요/);
  answer = () => page([]); await u.search("홍길동"); assert.equal(u.status.textContent, "“홍길동”가 들어간 기록을 찾지 못했어요."); assert.match(u.g.textContent, /서버 백업/);
  s.g.remove(); u.g.remove();
});

test("an erasure that breaks off says that some records may be gone", async () => {
  const t = whole((path) => { if (path === "/v1/privacy/erase") throw new Error("down"); return page([found("directives", "d1", { user_id: "bob" })]); });
  const s = screen(t); await s.search("홍길동");
  answers = [true]; texts = ["홍길동"]; asked.length = 0;
  btn(s.g, "고른 1개 영구 삭제").click(); await dom.flush(20);
  assert.match(asked[0][0], /다른 사람의 기록 1개도 들어 있어요/); assert.doesNotMatch(asked[0][0], /바탕이 된 원본/);
  assert.equal(s.status.textContent, "지우지 못했어요 (알 수 없는 문제가 생겼어요).\n일부는 이미 지워졌을 수 있어요. 다시 찾아 확인해 주세요.");
  s.g.remove();
});

test("an erasure never goes on in another account", async () => {
  const many = Array.from({ length: 60 }, (_, i) => found("sources", `s${i}`));
  const t = whole((path, opts, state) => { if (path === "/v1/privacy/search") return page(many); state.token = "other"; return { erased: 50, failed: [], deletions: [] }; });
  const s = screen(t); await s.search("홍길동");
  answers = [true]; texts = ["홍길동"];
  btn(s.g, "고른 60개 영구 삭제").click(); await dom.flush(20);
  assert.equal(t.calls.filter((c) => c.path === "/v1/privacy/erase").length, 1);
  assert.equal(t.changed(), 0);
  s.g.remove();
});

// ---- an older server without the whole search
test("erase by phrase validates, previews counts, then needs the phrase typed again", async () => {
  let failScan = null, failErase = false;
  const t = setup((path, opts, state) => {
    if (failScan) { if (failScan === "owner") { state.token = "other"; return { items: [] }; } throw new Error(failScan); }
    if (path.startsWith("/v1/memories?")) {
      return path.includes("cursor=") ? { items: [{ id: "m5", text: "no source" }, { id: "m6", text: "no source 2" }] } : { items: [{ id: "m4", source_event_id: "e1" }], next_cursor: "c2" };
    }
    if (path.startsWith("/v1/sources?")) return { items: [{ id: "e2" }] };
    if (path === "/v1/privacy/deletions") { if (failErase) throw new Error("revision_conflict"); return { id: "job-9" }; }
    if (path === "/v1/memories/m6") throw new Error("gone");
    return {};
  }, { caps: {} });
  const g = t.api.settingsGroup(); document.body.append(g);
  assert.match(g.textContent, /내 기억과 원본 기록을 찾아 드려요.*서버를 업데이트하세요/);
  const form = g.querySelector("form"), input = form.querySelector("input"), status = g.querySelector("[role=status]");
  const submit = () => dom.fire(form, "submit");
  submit(); assert.equal(input.reported, 1);
  input.value = "가".repeat(100); submit(); assert.equal(input.validity, "조금 짧게 입력하세요.");
  dom.fire(input, "input"); assert.equal(input.validity, "");
  input.value = "a"; submit(); assert.equal(input.validity, "두 글자 이상 입력하세요.");

  for (const [code, want] of [["access_denied", /지울 수 없어요/], ["net", /연결을 확인/]]) {
    failScan = code; input.value = "홍길동"; submit(); await dom.flush();
    assert.match(status.textContent, want);
  }
  failScan = "owner"; submit(); await dom.flush();
  assert.equal(status.textContent, "찾는 중…");
  t.state.token = "t"; failScan = null;

  submit(); await dom.flush();
  assert.match(status.textContent, /기억 3개와 원본 기록 2개/);
  const erase = () => btn(g, "고른 5개 영구 삭제");
  assert.ok(erase());
  // a fresh settings page keeps the phrase and the preview for the same owner
  const again = t.api.settingsGroup();
  assert.equal(again.querySelector("input").value, "홍길동");
  assert.ok(btn(again, "고른 5개 영구 삭제"));

  const stale = erase();
  answers = [false]; erase().click(); await dom.flush();
  answers = [true]; texts = [null]; erase().click(); await dom.flush();
  answers = [true]; texts = ["다른 말"]; erase().click(); await dom.flush();
  assert.equal(t.notices.at(-1), "입력한 말이 달라 지우지 않았어요.");
  assert.equal(t.calls.filter((c) => c.opts?.method).length, 0);

  const status2 = again.querySelector("[role=status]"); // the page drawn last shows the progress
  failErase = true; answers = [true]; texts = [" 홍길동 "]; erase().click(); await dom.flush();
  assert.match(status2.textContent, /진행 중/);
  const last = screen(t); await last.search("홍길동");
  failErase = false; answers = [true]; texts = ["홍길동"]; btn(last.g, "고른 5개 영구 삭제").click(); await dom.flush();
  const request = t.calls.filter((c) => c.path === "/v1/privacy/deletions").at(-1);
  assert.deepEqual(request.body.target_ids, ["e1", "e2"]);
  assert.deepEqual(t.calls.filter((c) => c.opts?.method === "DELETE").map((c) => c.path), ["/v1/memories/m5", "/v1/memories/m6"]);
  assert.equal(t.notices.at(-1), "기록 1개는 지우지 못했어요.");
  assert.match(last.status.textContent, /^기록 4개를 지웠어요.*\n1개는 지우지 못했어요\. 오류 \(gone\)$/);
  assert.equal(btn(last.g, "영구 삭제"), undefined);
  // a button of an older result does nothing
  const before = t.calls.length; stale.click(); await dom.flush(); assert.equal(t.calls.length, before);
  g.remove(); last.g.remove();
});

test("a phrase found nowhere, and a clean erase, say so", async () => {
  let none = true;
  const t = setup((path) => {
    if (path.startsWith("/v1/memories?")) return { items: none ? [] : [{ id: "m7", sources: [{ source_id: "z" }] }] };
    if (path.startsWith("/v1/sources?")) return { items: [] };
    return {};
  }, { caps: {} });
  const g = t.api.settingsGroup();
  const form = g.querySelector("form"), input = form.querySelector("input"), status = g.querySelector("[role=status]");
  input.value = "없는말"; dom.fire(form, "submit"); await dom.flush();
  assert.match(status.textContent, /원본 기록이 없어요/);
  none = false; dom.fire(form, "submit"); await dom.flush();
  answers = [true]; texts = ["없는말"]; btn(g, "고른 2개 영구 삭제").click(); await dom.flush();
  assert.equal(status.textContent, "기록 2개를 지웠어요. 정리와 백업 처리 상태는 삭제 처리 내역에서 확인해 주세요.");
  assert.equal(t.notices.at(-1), "개인정보를 지웠어요.");
  // another owner sees an empty status
  t.state.scope = { workspace_id: "other" };
  assert.equal(t.api.settingsGroup().querySelector("[role=status]").textContent, "");
});
