// 설정 › 연결 › 서비스 연결: connector cards driven through their buttons and fields against a fake API.
const test = require("node:test");
const assert = require("node:assert/strict");
const { createDocument, house, flush } = require("./testdata/views-dom.js");

const doc = createDocument();
globalThis.window = globalThis;
globalThis.document = doc;
require("./keep.js");
require("./failure.js");
require("./connectors.js");

const all = (root, sel = "button") => [root, ...root.querySelectorAll("*")].filter((n) => n.matches?.(sel));
const btn = (root, text) => all(root).find((b) => b.textContent.trim() === text);
const has = (root, text) => root.textContent.includes(text);
const SCOPE = { workspace_id: "w", project_id: "p" };
const FOLDER = "1AbCdEfGhIjKlMnOpQrStUvWxYz012345";

const VIEWS = [
  { provider: "gdrive", available: true, enabled: true, interval_minutes: 360, config: { folders: [FOLDER] }, state: "connected", account: "owner@example.com", last_sync_at: "2026-12-01T10:00:00Z", stats: { imported: 3, removed: 1 }, items: 9, pending_deletes: 2 },
  { provider: "notion", available: true, enabled: false, interval_minutes: 60, state: "needs_reauth", stats: {} },
  { provider: "gmail", available: false, enabled: false, interval_minutes: 60, state: "not_connected", stats: {} },
];

function setup(routes) {
  const calls = [], notices = [], opened = [], asked = [], needs = [];
  const s = { calls, notices, opened, asked, needs, answer: true, tick: false };
  window.open = (url) => { opened.push(url); };
  window.ask = async (message) => { asked.push(message); return s.answer; };
  window.askCheck = async (message, label) => { asked.push(`${message} [${label}]`); return s.answer ? s.tick : null; };
  window.ArkismNeed = (field, why) => { needs.push([field?.getAttribute("name"), why]); };
  const ctx = {
    state: { server: "s", token: "t", scope: { ...SCOPE }, view: "settings", settingsTab: "connect" },
    ...house(doc),
    notice: (t) => notices.push(t),
    render: () => { throw new Error("only this part of the page is drawn again"); },
    request: async (path, opts) => {
      calls.push([opts?.method || "GET", path, opts && JSON.parse(opts.body)]);
      const key = Object.keys(routes).filter((k) => path.startsWith(k)).sort((a, b) => b.length - a.length)[0];
      const r = routes[key];
      return typeof r === "function" ? r(path, opts && JSON.parse(opts.body)) : r;
    },
  };
  const m = window.ArkismConnectors(ctx);
  const kit = { group: (title) => { const g = doc.createElement("section"), h = doc.createElement("h2"); h.textContent = title; g.append(h); return g; } };
  // the page as pages.js draws it: every full draw asks for the tab again
  const view = () => { const box = doc.createElement("div"); box.append(...m.tab(kit)); doc.body.replaceChildren(box); return box; };
  const lists = () => calls.filter(([, p]) => p.startsWith("/v1/connectors?")).length;
  const field = (name) => all(doc.body, `[name="${name}"]`)[0];
  const type = (name, value) => { const f = field(name); f.value = value; f.dispatchEvent({ type: f.tagName === "SELECT" ? "change" : "input" }); return f; };
  const card = (name) => all(doc.body, ".cn-service").find((c) => has(c, name));
  const sent = (method, end) => calls.filter(([me, p]) => me === method && p.endsWith(end)).map(([, , body]) => body);
  return Object.assign(s, { state: ctx.state, view, lists, field, type, card, sent });
}

test("pure helpers: stats line, actions per state and folder links", () => {
  const { statsLine, actions, folderId } = window.ArkismConnectors;
  assert.equal(statsLine({ imported: 2, updated: 0, removed: 1 }), "가져옴 2 · 지움 1");
  assert.equal(statsLine({}), "바뀐 것 없음");
  assert.deepEqual(actions({ available: false, state: "connected" }), []);
  assert.deepEqual(actions({ available: true, state: "not_connected" }), ["connect"]);
  assert.deepEqual(actions({ available: true, state: "not_connected", items: 3 }), ["connect", "remove"]);
  assert.deepEqual(actions({ available: true, state: "needs_reauth" }), ["connect", "disconnect"]);
  assert.deepEqual(actions({ available: true, state: "connected" }), ["sync", "disconnect"]);
  for (const link of [`https://drive.google.com/drive/folders/${FOLDER}`, `https://drive.google.com/drive/u/1/folders/${FOLDER}?usp=sharing`, `https://drive.google.com/open?id=${FOLDER}&x=1`, FOLDER]) assert.equal(folderId(link), FOLDER, link);
  for (const no of ["Reports", "업무", "https://drive.google.com/drive/my-drive", `https://drive.google.com/file/d/${FOLDER}/view`, ""]) assert.equal(folderId(no), "", no);
});

test("cards: status, connect opens the provider page, sync and disconnect", async () => {
  const s = setup({
    "/v1/connectors?": { items: VIEWS, scheduled: false },
    "/v1/connectors/notion/authorize": { authorization_url: "https://api.notion.com/v1/oauth/authorize?state=x" },
    "/v1/connectors/gdrive/sync": { provider: "gdrive", stats: { imported: 1 }, more: true },
    "/v1/connectors/gdrive/disconnect": { provider: "gdrive", state: "not_connected" },
  });
  const v = s.view();
  assert.ok(v.children[0].hidden, "part of 설정 › 연결: nothing until there is something to connect");
  await flush();
  assert.ok(!v.children[0].hidden);
  assert.equal(s.calls[0][1], "/v1/connectors?workspace_id=w&project_id=p");
  for (const t of ["Google Drive", "연결됨", "owner@example.com", "가져옴 3 · 지움 1", "지울 문서 2개", "다시 연결 필요", "서버 설정 필요", "자동 동기화가 꺼져"]) assert.ok(has(v, t), t);
  assert.ok(!has(v, "acc-") && !has(v, "token"), "no token on screen");
  btn(v, "다시 연결").click(); await flush();
  assert.deepEqual(s.sent("POST", "/authorize"), [{ scope: SCOPE }]);
  assert.equal(s.opened[0], "https://api.notion.com/v1/oauth/authorize?state=x");
  btn(v, "지금 동기화").click(); await flush();
  assert.ok(s.notices.some((n) => n.includes("가져옴 1") && n.includes("다음 실행")));
  assert.deepEqual(s.sent("PATCH", ""), [], "nothing was changed, so nothing is stored first");
  btn(s.card("Google Drive"), "연결 끊기").click(); await flush();
  assert.deepEqual(s.sent("POST", "/disconnect"), [{ scope: SCOPE, remove_documents: false }]);
  assert.match(s.asked[0], /^Google Drive 연결을 끊을까요\?\n가져온 문서와 거기서 나온 기억은 남아요\. \[가져온 문서와 기억도 지우기/);
  s.answer = false;
  btn(s.card("Google Drive"), "연결 끊기").click(); await flush();
  assert.equal(s.sent("POST", "/disconnect").length, 1, "called off");
});

test("Gmail reads nothing until it has a search or labels: the card says so and takes them", async () => {
  let gmail = { provider: "gmail", available: true, enabled: false, interval_minutes: 60, config: {}, state: "connected", account: "owner@example.com", stats: {} };
  const s = setup({
    "/v1/connectors?": () => ({ items: [gmail], scheduled: true }),
    "/v1/connectors/gmail/sync": { stats: { imported: 4 } },
    "/v1/connectors/gmail": (_, body) => { gmail = { ...gmail, ...(body.config && { config: body.config }), ...("enabled" in body && { enabled: body.enabled }), ...(body.interval_minutes && { interval_minutes: body.interval_minutes }) }; return gmail; },
  });
  s.view(); await flush();
  assert.ok(has(s.card("Gmail"), "검색어나 라벨을 정해야 메일을 가져와요."));
  assert.ok(all(doc.body, "details")[0].open, "what is missing is in view");
  btn(doc.body, "지금 동기화").click(); await flush();
  assert.deepEqual(s.needs, [["gmail-query", "검색어나 라벨을 하나는 적어 주세요."]]);
  s.type("gmail-every", "15"); btn(doc.body, "저장").click(); await flush();
  assert.equal(s.needs.length, 2, "an automatic sync needs one too");
  assert.equal(s.calls.length, 1, "and nothing was sent");
  s.type("gmail-query", "x".repeat(501)); btn(doc.body, "저장").click();
  s.type("gmail-query", "가".repeat(167)); btn(doc.body, "저장").click();
  assert.deepEqual(s.needs.slice(2), Array(2).fill(["gmail-query", "검색어가 너무 길어요. 줄여 주세요."]), "500 bytes, as the server counts");
  s.type("gmail-query", " from:team@example.com "); s.type("gmail-labels", "업무,, 계약 , 업무");
  assert.ok(!btn(doc.body, "저장").disabled);
  btn(doc.body, "저장").click(); await flush();
  assert.deepEqual(s.sent("PATCH", "/gmail"), [{ scope: SCOPE, enabled: true, interval_minutes: 15, config: { query: "from:team@example.com", labels: ["업무", "계약"] } }]);
  assert.equal(s.notices.at(-1), "저장했어요.");
  assert.deepEqual([s.field("gmail-query").value, s.field("gmail-labels").value, s.field("gmail-every").value], ["from:team@example.com", "업무, 계약", "15"], "as the server stored them");
  assert.ok(has(s.card("Gmail"), "동기화 설정 · 15분마다") && !has(s.card("Gmail"), "정해야 메일을"));
  assert.ok(btn(doc.body, "저장").disabled, "nothing left to store");
  s.type("gmail-labels", ""); s.type("gmail-every", "0");
  btn(doc.body, "지금 동기화").click(); await flush();
  assert.deepEqual(s.sent("PATCH", "/gmail").at(-1), { scope: SCOPE, enabled: false, config: { query: "from:team@example.com", labels: [] } }, "a sync reads what the fields say");
  assert.deepEqual(s.calls.slice(-3).map(([m]) => m), ["PATCH", "POST", "GET"]);
  assert.equal(all(doc.body, "summary")[0].textContent, "동기화 설정", "off");
  s.type("gmail-labels", Array.from({ length: 21 }, (_, i) => `L${i}`).join(",")); btn(doc.body, "저장").click();
  assert.deepEqual(s.needs.at(-1), ["gmail-labels", "라벨은 20개까지 적을 수 있어요."]);
});

test("Google Drive folders are taken from their links; a refused change keeps what was typed", async () => {
  let refuse = true;
  let drive = { ...VIEWS[0] };
  const s = setup({
    "/v1/connectors?": () => ({ items: [drive], scheduled: true }),
    "/v1/connectors/gdrive": (_, body) => { if (refuse) throw new Error("invalid_request"); drive = { ...drive, config: body.config }; return drive; },
  });
  s.view(); await flush();
  assert.ok(!all(doc.body, "details")[0].open, "set already: folded");
  assert.equal(s.field("gdrive-folders").value, `https://drive.google.com/drive/folders/${FOLDER}`);
  assert.equal(s.field("gdrive-every").value, "360");
  const two = "0AAbCdEfGhIjKlMnOpQ";
  s.type("gdrive-folders", `https://drive.google.com/drive/folders/${FOLDER}\nReports`); btn(doc.body, "저장").click();
  assert.equal(s.needs[0][0], "gdrive-folders");
  assert.match(s.needs[0][1], /폴더 이름으로는 찾지 못해요/);
  assert.ok(all(doc.body, "details")[0].open, "the field to correct is in view");
  const typed = `https://drive.google.com/drive/folders/${FOLDER}?usp=sharing\nhttps://drive.google.com/drive/u/0/folders/${two}\n`;
  s.type("gdrive-folders", typed);
  btn(doc.body, "저장").click(); await flush();
  assert.equal(s.notices.at(-1), "설정 값을 확인해 주세요.");
  assert.equal(s.field("gdrive-folders").value, typed);
  s.view(); // the whole page is drawn again
  assert.equal(s.field("gdrive-folders").value, typed);
  refuse = false;
  btn(doc.body, "저장").click(); await flush();
  assert.deepEqual(s.sent("PATCH", "/gdrive").at(-1), { scope: SCOPE, config: { folders: [FOLDER, two] } });
  assert.equal(s.field("gdrive-folders").value, [FOLDER, two].map((id) => `https://drive.google.com/drive/folders/${id}`).join("\n"));
  s.type("gdrive-folders", ""); btn(doc.body, "저장").click(); await flush();
  assert.deepEqual(s.sent("PATCH", "/gdrive").at(-1).config, { folders: [] }, "empty: everything the account sees");
  s.type("gdrive-folders", Array.from({ length: 21 }, (_, i) => `${FOLDER}${i}`).join("\n")); btn(doc.body, "저장").click();
  assert.deepEqual(s.needs.at(-1), ["gdrive-folders", "폴더는 20개까지 넣을 수 있어요."]);
  const other = s.field("gdrive-folders");
  s.state.scope.project_id = "q";
  s.view(); await flush();
  assert.notEqual(s.field("gdrive-folders").value, other.value, "another space: what was typed for this one is gone");
});

test("before it is connected: only what to read; Notion has nothing to set", async () => {
  const off = (provider) => ({ provider, available: true, enabled: false, interval_minutes: 60, config: {}, state: "not_connected", stats: {} });
  let views = [off("gmail"), off("gdrive"), off("notion")];
  const s = setup({
    "/v1/connectors?": () => ({ items: views, scheduled: true }),
    "/v1/connectors/gmail/authorize": { authorization_url: "https://accounts.google.com/o/oauth2/v2/auth?state=x" },
    "/v1/connectors/gmail": {},
  });
  s.view(); await flush();
  assert.ok(s.field("gmail-query") && s.field("gdrive-folders") && !s.field("gmail-every") && !s.field("gdrive-every"));
  assert.equal(all(s.card("Notion"), "details").length, 0);
  s.type("gmail-query", "label:contracts");
  btn(s.card("Gmail"), "연결하기").click(); await flush();
  assert.deepEqual(s.calls.slice(1, 3).map(([m, p]) => [m, p]), [["PATCH", "/v1/connectors/gmail"], ["POST", "/v1/connectors/gmail/authorize"]], "what was typed is stored on the way");
  views = [{ ...off("notion"), state: "connected" }];
  s.view(); s.state.scope.project_id = "q"; s.view(); await flush();
  assert.ok(has(s.card("Notion"), "페이지는 Notion에서 골라요") && s.field("notion-every").value === "0");
});

test("coming back from the sign-in page shows the connection; until then its page can be opened again", async (t) => {
  t.mock.timers.enable({ apis: ["Date"], now: Date.parse("2026-12-26T00:00:00Z") });
  const onFocus = [];
  window.addEventListener = (type, fn) => { if (type === "focus") onFocus.push(fn); };
  let state = "not_connected";
  const url = "https://api.notion.com/v1/oauth/authorize?state=x";
  const s = setup({
    "/v1/connectors?": () => ({ items: [{ provider: "notion", available: true, state, stats: {} }], scheduled: true }),
    "/v1/connectors/notion/authorize": { authorization_url: url },
  });
  delete window.addEventListener;
  const back = async () => { for (const fn of onFocus) fn(); await flush(); };
  s.view(); await flush();
  await back();
  assert.equal(s.lists(), 1, "nothing to look for before a sign-in");
  btn(doc.body, "연결하기").click(); await flush();
  assert.ok(s.notices.some((n) => n.includes("여기로 돌아와")));
  await back();
  assert.ok(has(doc.body, "연결 안 됨"), "came back without allowing");
  btn(doc.body, "로그인 창 열기").click();
  assert.deepEqual(s.opened, [url, url], "a browser that refused the window opens it from the click itself");
  assert.equal(s.sent("POST", "/authorize").length, 1);
  t.mock.timers.tick(10 * 60000);
  await back();
  assert.ok(btn(doc.body, "연결하기"), "the sign-in page is too old: ask for a new one");
  state = "connected";
  await back();
  assert.ok(has(doc.body, "연결됨") && btn(doc.body, "지금 동기화"));
  assert.equal(s.notices.at(-1), "", "the notice about the sign-in page is gone");
  const seen = s.lists();
  await back();
  assert.equal(s.lists(), seen, "connected: no more looking");
});

test("disconnecting can delete what was imported, at once or later", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  let v = { provider: "notion", available: true, enabled: true, interval_minutes: 60, state: "connected", stats: {}, items: 12, last_sync_at: "2026-12-01T10:00:00Z" };
  let answer = {};
  const s = setup({
    "/v1/connectors?": () => ({ items: [v], scheduled: true }),
    "/v1/connectors/notion/disconnect": () => answer,
  });
  const later = async () => { t.mock.timers.tick(3000); await flush(); };
  s.view(); await flush();
  s.tick = true;
  answer = { running: true, pending_deletes: 11 };
  v = { ...v, enabled: false, state: "not_connected", running: true, pending_deletes: 11, stats: { removed: 1 } };
  btn(doc.body, "연결 끊기").click(); await flush();
  assert.deepEqual(s.sent("POST", "/disconnect"), [{ scope: SCOPE, remove_documents: true }]);
  assert.equal(s.notices.at(-1), "가져온 문서를 지우고 있어요.");
  assert.ok(has(doc.body, "가져온 문서를 지우는 중 · 지움 1 · 남은 문서 11개") && !has(doc.body, "동기화하는 중"));
  assert.ok(btn(doc.body, "연결하기").disabled && btn(doc.body, "가져온 문서 지우기").disabled);
  v = { ...v, running: false, items: 2, pending_deletes: 2, stats: { removed: 10 } }; await later();
  assert.equal(s.notices.at(-1), "Notion: 지움 10");
  assert.ok(has(doc.body, "가져온 문서 2개가 남아 있어요.") && !has(doc.body, "다음 실행에서 지워요"));
  answer = { pending_deletes: 1 };
  btn(doc.body, "가져온 문서 지우기").click(); await flush();
  assert.equal(s.asked.at(-1), "Notion에서 가져온 문서 2개를 지울까요?\n거기서 나온 기억도 지우고, 되돌릴 수 없어요.");
  assert.equal(s.notices.at(-1), "문서 1개는 아직 지우지 못했어요. 조금 뒤 다시 해 주세요.");
  answer = {}; v = { ...v, items: 0, pending_deletes: 0 };
  btn(doc.body, "가져온 문서 지우기").click(); await flush();
  assert.equal(s.notices.at(-1), "가져온 문서를 지웠어요.");
  assert.ok(!btn(doc.body, "가져온 문서 지우기"));
  v = { ...v, state: "connected" }; s.state.scope.project_id = "q"; s.view(); await flush();
  btn(doc.body, "연결 끊기").click(); await flush();
  assert.equal(s.asked.at(-1), "Notion 연결을 끊을까요?", "nothing imported: nothing more to decide");
  assert.equal(s.sent("POST", "/disconnect").at(-1).remove_documents, false);
});

test("documents the last run left out: name and reason", async () => {
  const skipped = [{ locator: "Release plan", reason: "source_deleted" }, { locator: "untitled", reason: "secret_detected" }, { locator: "Odd", reason: "not_found" }];
  const s = setup({ "/v1/connectors?": { items: [{ provider: "notion", available: true, state: "connected", stats: { skipped: 25 }, skipped }], scheduled: true } });
  s.view(); await flush();
  const box = all(doc.body, "details")[0];
  for (const t of ["건너뛴 문서 25개", "Release plan · 여기서 지운 글이라", "제목 없음 · 키나 토큰처럼", "Odd · 읽지 못했어요. 나중에 다시 읽어요 (이미 지워졌거나 찾을 수 없어요)"]) assert.ok(has(box, t), t);
  assert.ok(all(box, "[data-no-i18n]").some((n) => n.textContent === "Release plan"), "a title is never translated");
});

test("a sync that goes on after its request: the card follows it, leaves the fields alone and says how it ended", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  let v = { provider: "gdrive", available: true, enabled: false, interval_minutes: 60, state: "connected", last_sync_at: "2026-12-01T10:00:00Z", stats: { imported: 1 }, waiting: 0, running: false };
  let down = false;
  const s = setup({
    "/v1/connectors?": () => { if (down) throw new Error("unreachable"); return { items: [v], scheduled: true }; },
    "/v1/connectors/gdrive/sync": () => { v = { ...v, running: true, stats: { imported: 12 }, waiting: 128 }; return { running: true, more: true, stats: {} }; },
  });
  const later = async () => { t.mock.timers.tick(3000); await flush(); };
  s.view(); await flush();
  btn(doc.body, "지금 동기화").click();
  assert.ok(has(doc.body, "동기화하는 중") && !has(doc.body, "가져옴 1"), "at once, without the last run's counts");
  await flush();
  assert.ok(has(doc.body, "동기화하는 중 · 가져옴 12 · 남은 문서 128개"));
  assert.ok(btn(doc.body, "지금 동기화").disabled && !btn(doc.body, "연결 끊기").disabled, "it can still be disconnected");
  const field = s.type("gdrive-folders", "https://drive.google.com/drive/fold");
  down = true; await later();
  assert.ok(has(doc.body, "남은 문서 128개"), "a look that failed changes nothing");
  down = false; v = { ...v, stats: { imported: 90 }, waiting: 50 }; await later();
  assert.ok(has(doc.body, "가져옴 90 · 남은 문서 50개"));
  assert.ok(s.field("gdrive-folders") === field && field.value.endsWith("/fold"), "the field being typed in is the same one");
  assert.deepEqual(s.notices, []);
  v = { ...v, running: false, stats: { imported: 140 }, waiting: 0 }; await later();
  assert.equal(s.notices.at(-1), "Google Drive: 가져옴 140");
  assert.ok(has(doc.body, "마지막 동기화") && !btn(doc.body, "지금 동기화").disabled);
  const seen = s.lists();
  await later();
  assert.equal(s.lists(), seen, "over: no more looking");
});

test("a sync that waits: what for, and how many documents are left", async () => {
  const { working } = window.ArkismConnectors;
  const s = setup({ "/v1/connectors?": { items: [{ provider: "notion", available: true, enabled: true, state: "connected", last_sync_at: new Date().toISOString(), last_error: "candidate_daily_limit", stats: { imported: 50 }, waiting: 90 }], scheduled: true } });
  s.view(); await flush();
  for (const t of ["마지막 동기화", "가져옴 50", "오늘 만들 수 있는 후보 수가 찼어요", "남은 문서 90개는 다음 실행에서"]) assert.ok(has(doc.body, t), t);
  const between = { enabled: true, waiting: 5, last_sync_at: new Date().toISOString() };
  assert.ok(working(between, true), "between two of the worker's turns");
  assert.ok(!working(between, false) && !working({ ...between, last_sync_at: "2026-12-01T10:00:00Z" }, true) && !working({ ...between, waiting: 0 }, true));
});

test("an answer about another space or sign-in is not shown", async () => {
  const waits = [];
  const s = setup({ "/v1/connectors?": () => new Promise((resolve) => waits.push(resolve)) });
  const one = (account) => ({ items: [{ provider: "notion", available: true, state: "connected", account, stats: {} }], scheduled: true });
  s.view();
  s.state.scope.project_id = "q"; s.view();
  waits.shift()(one("first@example.com")); await flush();
  assert.ok(!has(doc.body, "first@example.com"));
  assert.ok(s.calls.at(-1)[1].endsWith("project_id=q"));
  waits.shift()(one("second@example.com")); await flush();
  assert.ok(has(doc.body, "second@example.com"));
  s.state.token = "other"; s.view();
  assert.ok(!has(doc.body, "second@example.com"), "another sign-in starts empty");
  waits.shift()(one("third@example.com")); await flush();
  assert.ok(has(doc.body, "third@example.com"));
});

test("a list asked for before an action ended is asked for again", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const waits = [];
  const s = setup({ "/v1/connectors?": () => new Promise((resolve) => waits.push(resolve)), "/v1/connectors/notion/disconnect": {} });
  const one = (state, running) => ({ items: [{ provider: "notion", available: true, state, running, stats: {} }], scheduled: true });
  s.view(); waits.shift()(one("connected", true)); await flush();
  t.mock.timers.tick(3000); await flush();
  assert.equal(waits.length, 1, "a look at the running sync is on its way");
  btn(doc.body, "연결 끊기").click(); await flush();
  waits.shift()(one("connected", true)); await flush();
  assert.equal(waits.length, 1, "its answer is from before the disconnect");
  waits.shift()(one("not_connected", false)); await flush();
  assert.ok(has(doc.body, "연결 안 됨"));
});

test("errors: an old server and a refused owner", async () => {
  const old = setup({ "/v1/connectors?": () => { throw new Error("HTTP 404"); } });
  old.view(); await flush();
  assert.ok(old.view().children[0].hidden);
  const denied = setup({ "/v1/connectors?": () => { throw new Error("access_denied"); } });
  denied.view(); await flush();
  assert.ok(has(denied.view(), "공간의 주인만"));
});
