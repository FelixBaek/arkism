// 설정 › 연결 › 서비스 연결: connector cards driven through their buttons against a fake API.
const test = require("node:test");
const assert = require("node:assert/strict");
const { createDocument, house, flush } = require("./testdata/views-dom.js");

const doc = createDocument();
globalThis.window = globalThis;
globalThis.document = doc;
require("./connectors.js");

const all = (root, sel = "button") => [root, ...root.querySelectorAll("*")].filter((n) => n.matches?.(sel));
const btn = (root, text) => all(root).find((b) => b.textContent.trim() === text);
const has = (root, text) => root.textContent.includes(text);

const VIEWS = [
  { provider: "gdrive", available: true, enabled: true, state: "connected", account: "owner@example.com", last_sync_at: "2026-12-01T10:00:00Z", stats: { imported: 3, removed: 1 }, pending_deletes: 2 },
  { provider: "notion", available: true, enabled: false, state: "needs_reauth", stats: {} },
  { provider: "gmail", available: false, enabled: false, state: "not_connected", stats: {} },
];

function setup(routes) {
  const calls = [], notices = [], opened = [];
  window.open = (url) => { opened.push(url); };
  window.ask = async () => true;
  const ctx = {
    state: { scope: { workspace_id: "w", project_id: "p" }, view: "settings", settingsTab: "connect" },
    ...house(doc),
    notice: (t) => notices.push(t),
    render: () => {},
    request: async (path, opts) => {
      calls.push([opts?.method || "GET", path, opts && JSON.parse(opts.body)]);
      const key = Object.keys(routes).filter((k) => path.startsWith(k)).sort((a, b) => b.length - a.length)[0];
      const r = routes[key];
      return typeof r === "function" ? r(path, opts) : r;
    },
  };
  const m = window.ArkismConnectors(ctx);
  const side = [];
  const kit = {
    side: (n) => side.push(n), sideNote: (t) => doc.createElement("p").appendChild(doc.createTextNode(t)) && doc.createElement("p"),
    group: (title) => { const g = doc.createElement("section"); g.append(doc.createTextNode(title)); return g; },
    sw: (on, label, onToggle) => { const b = doc.createElement("button"); b.textContent = `${label}:${on}`; b.addEventListener("click", () => onToggle(!on)); return b; },
  };
  const view = () => { const box = doc.createElement("div"); box.append(...m.tab(kit)); return box; };
  return { calls, notices, opened, view };
}

test("pure helpers: stats line and actions per state", () => {
  const { statsLine, actions } = window.ArkismConnectors;
  assert.equal(statsLine({ imported: 2, updated: 0, removed: 1 }), "가져옴 2 · 지움 1");
  assert.equal(statsLine({}), "바뀐 것 없음");
  assert.deepEqual(actions({ available: false, state: "connected" }), []);
  assert.deepEqual(actions({ available: true, state: "needs_reauth" }), ["connect"]);
  assert.deepEqual(actions({ available: true, state: "connected" }), ["sync", "schedule", "disconnect"]);
});

test("cards: status, connect opens the provider page, sync, schedule and disconnect", async () => {
  const s = setup({
    "/v1/connectors?": { items: VIEWS, scheduled: false },
    "/v1/connectors/notion/authorize": { authorization_url: "https://api.notion.com/v1/oauth/authorize?state=x" },
    "/v1/connectors/gdrive/sync": { provider: "gdrive", stats: { imported: 1 }, more: true },
    "/v1/connectors/gdrive/disconnect": { provider: "gdrive", state: "not_connected" },
    "/v1/connectors/gdrive": { provider: "gdrive", enabled: false },
  });
  assert.equal(s.view().children.length, 0, "part of 설정 › 연결: nothing until there is something to connect");
  await flush();
  let v = s.view();
  assert.equal(s.calls[0][1], "/v1/connectors?workspace_id=w&project_id=p");
  for (const t of ["Google Drive", "연결됨", "owner@example.com", "가져옴 3 · 지움 1", "지울 문서 2개", "다시 연결 필요", "서버 설정 필요", "자동 동기화가 꺼져"]) assert.ok(has(v, t), t);
  assert.ok(!has(v, "acc-") && !has(v, "token"), "no token on screen");
  btn(v, "다시 연결").click(); await flush();
  assert.deepEqual(s.calls.find(([, p]) => p.endsWith("/authorize")).slice(2), [{ scope: { workspace_id: "w", project_id: "p" } }]);
  assert.equal(s.opened[0], "https://api.notion.com/v1/oauth/authorize?state=x");
  v = s.view();
  btn(v, "지금 동기화").click(); await flush();
  assert.ok(s.notices.some((n) => n.includes("가져옴 1") && n.includes("다음 실행")));
  v = s.view();
  btn(v, "자동 동기화:true").click(); await flush();
  assert.deepEqual(s.calls.find(([m]) => m === "PATCH").slice(1), ["/v1/connectors/gdrive", { scope: { workspace_id: "w", project_id: "p" }, enabled: false }]);
  v = s.view();
  btn(v, "연결 끊기").click(); await flush();
  assert.deepEqual(s.calls.find(([, p]) => p.endsWith("/disconnect"))[2], { scope: { workspace_id: "w", project_id: "p" }, remove_documents: false });
});

test("coming back from the sign-in page shows the connection", async () => {
  const onFocus = [];
  window.addEventListener = (type, fn) => { if (type === "focus") onFocus.push(fn); };
  let state = "not_connected";
  const s = setup({
    "/v1/connectors?": () => ({ items: [{ provider: "notion", available: true, state, stats: {} }], scheduled: true }),
    "/v1/connectors/notion/authorize": { authorization_url: "https://api.notion.com/v1/oauth/authorize?state=x" },
  });
  delete window.addEventListener;
  const back = async () => { for (const fn of onFocus) fn(); await flush(); };
  const lists = () => s.calls.filter(([, p]) => p.startsWith("/v1/connectors?")).length;
  s.view(); await flush();
  await back();
  assert.equal(lists(), 1, "nothing to look for before a sign-in");
  btn(s.view(), "연결").click(); await flush();
  assert.ok(s.notices.some((n) => n.includes("여기로 돌아와")));
  await back();
  assert.ok(has(s.view(), "연결 안 됨"), "came back without allowing");
  state = "connected";
  await back();
  assert.ok(has(s.view(), "연결됨") && btn(s.view(), "지금 동기화"));
  assert.equal(s.notices.at(-1), "", "the notice about the sign-in page is gone");
  const seen = lists();
  await back();
  assert.equal(lists(), seen, "connected: no more looking");
});

test("documents the last run left out: name and reason", async () => {
  const skipped = [{ locator: "Release plan", reason: "source_deleted" }, { locator: "untitled", reason: "secret_detected" }, { locator: "Odd", reason: "not_found" }];
  const s = setup({ "/v1/connectors?": { items: [{ provider: "notion", available: true, state: "connected", stats: { skipped: 25 }, skipped }], scheduled: true } });
  s.view(); await flush();
  const box = all(s.view(), "details")[0];
  for (const t of ["건너뛴 문서 25개", "Release plan · 여기서 지운 글이라", "제목 없음 · 키나 토큰처럼", "Odd · 읽지 못했어요. 나중에 다시 읽어요 (not_found)"]) assert.ok(has(box, t), t);
  assert.ok(all(box, "[data-no-i18n]").some((n) => n.textContent === "Release plan"), "a title is never translated");
});

test("a sync that goes on after its request: the card follows it and says how it ended", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  let v = { provider: "notion", available: true, enabled: false, state: "connected", last_sync_at: "2026-12-01T10:00:00Z", stats: { imported: 1 }, waiting: 0, running: false };
  let down = false;
  const s = setup({
    "/v1/connectors?": () => { if (down) throw new Error("unreachable"); return { items: [v], scheduled: true }; },
    "/v1/connectors/notion/sync": () => { v = { ...v, running: true, stats: { imported: 12 }, waiting: 128 }; return { running: true, more: true, stats: {} }; },
  });
  const lists = () => s.calls.filter(([, p]) => p.startsWith("/v1/connectors?")).length;
  const later = async () => { t.mock.timers.tick(3000); await flush(); };
  s.view(); await flush();
  btn(s.view(), "지금 동기화").click();
  assert.ok(has(s.view(), "동기화하는 중") && !has(s.view(), "가져옴 1"), "at once, without the last run's counts");
  await flush();
  let card = s.view();
  assert.ok(has(card, "동기화하는 중 · 가져옴 12 · 남은 문서 128개"));
  assert.ok(btn(card, "지금 동기화").disabled && !btn(card, "연결 끊기").disabled, "it can still be disconnected");
  down = true; await later();
  assert.ok(has(s.view(), "남은 문서 128개"), "a look that failed changes nothing");
  down = false; v = { ...v, stats: { imported: 90 }, waiting: 50 }; await later();
  assert.ok(has(s.view(), "가져옴 90 · 남은 문서 50개"));
  assert.deepEqual(s.notices, []);
  v = { ...v, running: false, stats: { imported: 140 }, waiting: 0 }; await later();
  assert.equal(s.notices.at(-1), "Notion: 가져옴 140");
  card = s.view();
  assert.ok(has(card, "마지막 동기화") && !btn(card, "지금 동기화").disabled);
  const seen = lists();
  await later();
  assert.equal(lists(), seen, "over: no more looking");
});

test("a sync that waits: what for, and how many documents are left", async () => {
  const { working } = window.ArkismConnectors;
  const s = setup({ "/v1/connectors?": { items: [{ provider: "notion", available: true, enabled: true, state: "connected", last_sync_at: new Date().toISOString(), last_error: "candidate_daily_limit", stats: { imported: 50 }, waiting: 90 }], scheduled: true } });
  s.view(); await flush();
  for (const t of ["마지막 동기화", "가져옴 50", "오늘 만들 수 있는 후보 수가 찼어요", "남은 문서 90개는 다음 실행에서"]) assert.ok(has(s.view(), t), t);
  const between = { enabled: true, waiting: 5, last_sync_at: new Date().toISOString() };
  assert.ok(working(between, true), "between two of the worker's turns");
  assert.ok(!working(between, false) && !working({ ...between, last_sync_at: "2026-12-01T10:00:00Z" }, true) && !working({ ...between, waiting: 0 }, true));
});

test("errors: an old server and a refused owner", async () => {
  const old = setup({ "/v1/connectors?": () => { throw new Error("HTTP 404"); } });
  old.view(); await flush();
  assert.equal(old.view().children.length, 0);
  const denied = setup({ "/v1/connectors?": () => { throw new Error("access_denied"); } });
  denied.view(); await flush();
  assert.ok(has(denied.view(), "공간의 주인만"));
});
