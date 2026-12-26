// Settings (pages.js) driven through the booted app: every tab's buttons, the desktop shell calls they make and what they say.
// Run: node --test desktop/ui/*.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("fs");
const path = require("path");
const { boot } = require("./testdata/app-harness.js");

const fixture = (name) => JSON.parse(fs.readFileSync(path.join(__dirname, "testdata/preview/v1", name), "utf8"));
let app, answers = [], nextFile = null, blobs = [], postFails = false, lastAssist = "", rolePosts = [], providersPatch = null, judged = null;

// The server's agent list with an agent found but off, one more off, a pending request and a second shared folder.
function agentTools() {
  const d = fixture("agent_tools.json"), t = d.agent_tools;
  t.agents.push({ id: "opencode", name: "OpenCode", enabled: true, found: true }, { id: "cursor", name: "Cursor", enabled: true, found: false }, { id: "aider", name: "Aider", enabled: false, found: true, skills_dirs: ["~/.aider/skills"] }, { id: "cline", name: "Cline", enabled: false });
  t.shared_dirs = ["~/.agents/skills", "~/team/skills"];
  t.pc_links = [{ agent: "claude_code", last_seen: new Date().toISOString() }]; // Claude Code's hooks report in; Codex's never did
  t.requests.push({ id: "r2", kind: "agent", agent: "orbit", enabled: true, status: "pending" });
  return d;
}
let retentionDays = 7, keepsForMemories, archivePosts = []; // keepsForMemories: undefined on a server that knows no such exception
// 기억 공간: a stored config with one rule of its own under one template rule; writes are recorded, not applied
const TEMPLATE_RULE = { name: "사번", pattern: "EMP-\\d{4}", action: "block" };
const spaceStored = () => ({ display_name: "기본", extraction_enabled: true, extraction_mode: "verbose", defense_rules: [{ name: "고객번호", pattern: "고객번호-\\d{6}", action: "redact" }], mcp_tools: ["recall"] });
let spaceWrites = [], spaceConflict = false, spaceReads = 0;
function spaceConfig(a, p) {
  const base = "/v1/spaces/default/default/config";
  if (p === base && a.method === "GET") { spaceReads++; return { status: 200, body: JSON.stringify({ revision: 2, config: spaceStored() }) }; }
  if (p === base) {
    spaceWrites.push([a.method, JSON.parse(a.body)]);
    if (spaceConflict) return { status: 409, body: JSON.stringify({ code: "revision_conflict" }) };
    return { status: 200, body: JSON.stringify({ revision: 3, config: spaceStored() }) };
  }
  if (p === `${base}/effective`) {
    const c = spaceStored();
    return { status: 200, body: JSON.stringify({ revision: 2, config: { ...c, defense_rules: [TEMPLATE_RULE, ...c.defense_rules], auto_derive: { threshold: 20, interval: "24h" } },
      sources: { extraction_mode: "space", extraction_enabled: "space", defense_rules: "template+space", mcp_tools: "space", "auto_derive.threshold": "server", "auto_derive.interval": "template" } }) };
  }
  return null;
}
async function api(a) {
  const p = a.path.split("?")[0];
  const sc = spaceConfig(a, p); if (sc) return sc;
  if (judged && p === "/v1/routing/skills") return judged;
  if (a.method === "GET" && p === "/v1/agent_tools") return { status: 200, body: JSON.stringify(agentTools()) };
  // the capabilities echo the asked scope, so the account checks of the transfer buttons pass
  if (p === "/v1/capabilities") return { status: 200, body: JSON.stringify({ ...fixture("capabilities.json"), scope: Object.fromEntries(new URLSearchParams(a.path.split("?")[1])) }) };
  // the category AI puts every unsorted skill in the first category, plus one name it never asked about
  if (a.method === "POST" && p === "/v1/crew/assists" && /Categories:/.test(a.body)) { lastAssist = JSON.parse(a.body).assist.prompt; return { status: 200, body: '{"id":"cat"}' }; }
  if (p === "/v1/crew/assists/cat") {
    const cat = /Categories: ([^,\n]+)/.exec(lastAssist)[1], skills = lastAssist.split("(name: description):\n")[1].split("\n\n")[0].split("\n").map((l) => l.split(":")[0]);
    const map = Object.fromEntries([...skills.map((n) => [n, cat]), ["no-such-skill", cat], [skills[0] + "x", "no-such-category"]]);
    return { status: 200, body: JSON.stringify({ crew_assist: { status: "done", output: "답: " + JSON.stringify(map) } }) };
  }
  // the providers report as the runner sends it after a key or login was added in 설정 › 에이전트
  if (providersPatch && a.method === "GET" && p === "/v1/providers") { const d = fixture("providers.json"); providersPatch(d.providers); return { status: 200, body: JSON.stringify(d) }; }
  // 역할별 모델 on a server: the reply carries the pick back with the defaults
  if (a.method === "POST" && p === "/v1/providers/role_model") {
    const pick = JSON.parse(a.body); rolePosts.push(pick);
    if (pick.role === "reflect") return { status: 403, body: JSON.stringify({ code: "access_denied" }) };
    const d = fixture("providers.json").providers;
    d.roles = { ...d.roles, [pick.role]: { model: pick.model, provider: pick.provider, off: pick.off } };
    return { status: 200, body: JSON.stringify({ providers: d }) };
  }
  // 대화 원문 보관 기간 on the server
  if (p === "/v1/session-archives/settings") {
    if (a.method === "POST") {
      const b = JSON.parse(a.body); archivePosts.push(b);
      if (postFails) return { status: 500, body: JSON.stringify({ code: "boom" }) };
      retentionDays = b.days; if (keepsForMemories !== undefined) keepsForMemories = b.keep_for_memories ?? keepsForMemories;
    }
    return { status: 200, body: JSON.stringify({ days: retentionDays, keep_for_memories: keepsForMemories }) };
  }
  // 기억 공간 옮기기: export and import answer with a job that is done on the first read
  if (a.method === "POST" && /^\/v1\/spaces\/[^/]+\/[^/]+\/(export|import)$/.test(p)) return { status: 202, body: JSON.stringify({ id: "sj", state: "queued" }) };
  if (p === "/v1/spaces/exports/sj/download") return { status: 200, body: btoa('{"format":"arkism.space"}\n') }; // the desktop app sends a file base64
  if (/^\/v1\/spaces\/(exports|imports)\/sj$/.test(p)) return { status: 200, body: JSON.stringify({ id: "sj", state: "done", manifest: { covers: "everyone", sections: [{ name: "memories", count: 4 }], skipped: [] }, report: { imported: 2, merged: 1, rejected: 0, skipped: [] } }) };
  if (postFails && a.method === "POST" && p === "/v1/agent_tools/requests") return { status: 500, body: JSON.stringify({ code: "boom" }) };
  return null;
}

test.before(async () => {
  app = await boot({
    stored: { "arkism.prefs": "{broken", "arkism.theme": "light" },
    invoke: { app_defaults: { local: true, updates: true }, ssh_host_key_check: { state: "trusted" } },
    beforeEntry: (env) => {
      env.window.apiOverride = api;
      env.window.__TAURI__.app = { getVersion: async () => "0.1.1" };
      globalThis.ask = async () => (answers.length ? answers.shift() : true);
      env.document.styleSheets = [
        { get cssRules() { throw new Error("cross-origin"); } },
        { cssRules: [{ selectorText: "body", style: [] }, { selectorText: ":root", style: Object.assign(["--bg-window", "--neutral-100", "--amber-500", "--type-heading", "--type-body", "--type-heading-tracking", "--space-4", "--space-0", "--radius-8", "--radius-full", "--shadow-sm", "plain"], { getPropertyValue: (n) => ({ "--space-4": "16px", "--space-0": "0", "--radius-8": "8px", "--radius-full": "999px", "--type-heading": "600 16px var(--font-family-sans)" })[n] || "#000" }) }] }
      ];
    }
  });
  const click = app.window.Element.prototype.click;
  app.window.Element.prototype.click = function () {
    if (this.localName === "input" && this.type === "file") { this.files = nextFile ? [nextFile] : []; this.dispatchEvent(new app.window.Event("change")); return; }
    return click.call(this);
  };
  URL.createObjectURL = (blob) => { blobs.push(blob); return "blob:test"; };
  URL.revokeObjectURL = () => {};
});
test.after(() => app?.stop());

const text = (n) => app.dom.text(n);
const notice = () => text(app.$$(".dlg-notice").at(-1) || app.$("#notice"));
const find = (label, root = app.document) => root.querySelectorAll("button").find((b) => text(b) === label || b.getAttribute("aria-label") === label);
async function press(label, root, ms) { const b = find(label, root); assert.ok(b, `button ${label}`); b.click(); await app.settle(ms); return b; }
// Waits on fake timers until `re` shows in the notice (a save that restarts the built-in Arkism takes a few rounds).
async function until(re) { for (let i = 0; i < 40 && !re.test(notice()); i++) await app.settle(100); assert.match(notice(), re); }
async function mode(title) { app.$$(".mode-card").find((c) => text(c).startsWith(title)).click(); await app.settle(); }
async function settings(tab) { app.window.dispatchEvent(new app.window.CustomEvent("arkism:open-settings", { detail: { tab } })); await app.settle(); }
const file = (content, size = 10) => ({ size, text: async () => content });
const cmd = (name) => app.calls.filter(([c]) => c === name);

test("an update found at start is announced and installs from 정보", async () => {
  await settings("info");
  assert.ok(cmd("update_check").length);
  assert.match(text(app.$("#table")), /새 버전 0\.1\.2이 있어요/);
  for (const [error, said] of [["update_manual", /GitHub Releases/], ["bad hash", /맞지 않아/], ["other", /설치하지 못했어요/]]) {
    app.fake.update_install = new Error(error);
    await press("지금 업데이트");
    assert.match(text(app.$("#table")), said);
  }
  app.fake.update_check = new Error("unreachable");
  await press("다시 확인");
  assert.match(text(app.$("#table")), /업데이트 서버에 연결하지 못했어요/);
  app.fake.update_check = new Error("x");
  await press("다시 확인");
  assert.match(text(app.$("#table")), /업데이트를 확인하지 못했어요/);
  app.fake.update_check = { current: "0.1.2", latest: "0.1.2", newer: false };
  await press("다시 확인");
  assert.match(text(app.$("#table")), /최신 버전이에요/);
  app.fake.update_install = null;
});

test("일반: start at login, capture switch, excluded folders and the memo", async () => {
  await settings("general");
  app.fake.autostart_set = null;
  await press("로그인할 때 Arkism 시작");
  assert.match(notice(), /시작하지 않아요/);
  delete app.fake.autostart_set;
  await press("로그인할 때 Arkism 시작");
  assert.match(notice(), /시작 설정을 바꾸지 못했어요/);
  app.fake.set_capture_settings = null;
  await press("수집");
  assert.match(notice(), /수집을 멈췄어요/);
  await press("수집");
  const input = app.$('[aria-label="뺄 폴더 경로"]');
  await press("제외 폴더 추가"); // empty: nothing happens
  input.value = "~/private";
  await press("제외 폴더 추가");
  assert.match(notice(), /이미 뺀 폴더/);
  input.value = "C:\\work";
  app.dom.key(input, "Enter"); await app.settle();
  assert.match(notice(), /수집하지 않아요/);
  assert.doesNotMatch(text(app.$("#table")), /이 폴더와 그 안의 폴더/); // Figma: an excluded folder row is the path alone
  await press("삭제");
  assert.match(notice(), /다시 수집해요/);
  const keep = app.$('[aria-label="대화 원문 보관 기간"]');
  assert.equal(keep.value, "7"); assert.equal(keep.disabled, false);
  keep.value = "30"; app.dom.fire(keep, "change"); await app.settle();
  assert.equal(retentionDays, 30);
  assert.match(notice(), /보관 기간을 바꿨어요/);
  // beside it: a conversation a memory came from outlasts the period; an older server gets no switch
  const stay = () => app.$('[role="switch"][aria-label="기억이 나온 대화는 계속 보관"]');
  assert.equal(stay().closest(".set-line, [hidden]").hidden, true);
  keepsForMemories = true; await settings("info"); await settings("general");
  assert.equal(stay().getAttribute("aria-checked"), "true"); assert.ok(!stay().closest("[hidden]"));
  assert.match(text(app.$("#table")), /기간이 지나도 그 기억이 있는 동안은 지우지 않아요/);
  stay().click(); await app.settle();
  assert.deepEqual([archivePosts.at(-1).days, archivePosts.at(-1).keep_for_memories], [30, false], "the period stays what it was");
  assert.equal(stay().getAttribute("aria-checked"), "false"); assert.match(notice(), /이제 기억이 나온 대화도 기간이 지나면 지워요/);
  postFails = true; stay().click(); await app.settle(); postFails = false;
  assert.equal(stay().getAttribute("aria-checked"), "false", "a refused change is taken back"); assert.match(notice(), /설정을 저장하지 못했어요/);
  stay().click(); await app.settle(); assert.equal(keepsForMemories, true);
  assert.equal(app.$(".ex-ai-field textarea"), null, "Figma 198:5962: the memo is a plain field, no AI sparkle");
  app.dom.type(app.$('[aria-label="기억할 것에 대한 메모"]'), "고객 이름은 빼"); await app.settle();
  assert.match(notice(), /메모를 저장했어요/);
  delete app.fake.set_capture_settings;
  await press("수집");
  assert.match(notice(), /수집 설정을 저장하지 못했어요/);
  app.fake.autostart_get = new Error("x"); app.fake.capture_settings = new Error("x");
  await settings("info"); await settings("general");
  assert.match(text(app.$("#table")), /확인 못 함/);
  assert.match(text(app.$("#table")), /수집 설정을 읽지 못했어요/);
  app.fake.autostart_get = true; app.fake.capture_settings = { paused: true, exclude: [] };
});

test("일반: keep running, the open shortcut, language and the alerts", async () => {
  await settings("general");
  await press("창을 닫아도 계속 실행");
  assert.match(notice(), /창을 닫으면 Arkism이 끝나요/);
  assert.deepEqual(cmd("general_set").at(-1)[1], { keepRunning: false, shortcut: "Ctrl+Shift+Space" });
  assert.match(text(app.$(".pg-shortcut")), /Ctrl \+ Shift \+ Space/);
  await press("바꾸기");
  assert.match(text(app.$(".pg-shortcut")), /키를 누르세요/);
  app.dom.key(app.document, "k", { code: "KeyK" }); // no modifier: still waiting
  app.dom.key(app.document, "k", { code: "KeyK", ctrlKey: true, altKey: true }); await app.settle();
  assert.equal(cmd("general_set").at(-1)[1].shortcut, "Ctrl+Alt+KeyK");
  assert.match(notice(), /Ctrl \+ Alt \+ K로 바꿨어요/);
  app.fake.general_set = new Error("shortcut_taken");
  await press("바꾸기");
  app.dom.key(app.document, "Backspace"); await app.settle();
  assert.match(notice(), /다른 앱이 이미 쓰는 키/);
  app.fake.general_set = (a) => ({ keep_running: a.keepRunning, shortcut: a.shortcut, shortcut_error: "" });
  await press("바꾸기");
  app.dom.key(app.document, "Escape"); await app.settle();
  assert.match(text(app.$(".pg-shortcut")), /Ctrl \+ Alt \+ K/);
  // 화면 언어, theme and size are one page: 화면
  const langs = app.$('select[aria-label="화면 언어"]');
  assert.ok(langs.hasAttribute("data-no-i18n"), "each language keeps its own name");
  assert.deepEqual(langs.querySelectorAll("option").map((o) => o.value), ["ko", "en", "ja", "zh-CN", "zh-TW", "es", "de", "fr", "pt", "vi", "id"]);
  assert.equal(langs.value, "ko");
  langs.value = "de"; app.dom.fire(langs, "change"); await app.settle();
  assert.equal(app.window.ArkismLook.get().lang, "de");
  const back = app.$('select[aria-label="화면 언어"]') || app.$("select[data-no-i18n]");
  back.value = "ko"; app.dom.fire(back, "change"); await app.settle();
  assert.equal(app.window.ArkismLook.get().lang, "ko");
  await settings("appearance"); // an older link still lands on the page
  assert.match(text(app.$("#table")), /글자 크기.*밝기.*화면 언어/);
  await settings("space"); await press("답에 안 드러난 기억 모으기");
  await press("더 보기");
  assert.deepEqual(app.$$(".set-more-row strong").map(text), ["역할별 모델", "기억 설정", "스킬 카테고리", "통계", "데이터와 개인정보", "정보"]);
  await settings("general");
  const before = app.window.ArkismAlerts.get().sound;
  await press("알림 소리");
  assert.equal(app.window.ArkismAlerts.get().sound, !before);
  await press("알림 소리");
});

test("every page behind 더 보기 shows its own name once and a way back to the row that led there", async () => {
  await settings("more");
  const names = app.$$(".set-more-row strong").map(text);
  assert.equal(names.length, 6);
  for (const [i, name] of names.entries()) {
    app.$$(".set-more-row")[i].click(); await app.settle();
    const head = app.$("#table .set-sub"), title = head.querySelector("h2"), back = head.querySelector("button.mem-back");
    assert.equal(text(title), name); assert.equal(text(back), "더 보기");
    assert.ok(app.$("#table .v4-set").firstElementChild === head, `${name}: first on the page`);
    assert.equal(app.$$("#table h2").filter((h) => text(h) === name).length, 1, `${name}: named once`);
    assert.ok(app.document.activeElement === title, `${name}: opening the page moves the focus to its name`);
    back.focus(); back.click(); await app.settle();
    assert.ok(app.$("#table .set-more")); assert.ok(app.document.activeElement === app.$$(".set-more-row")[i], `${name}: back on its row`);
  }
  // The other pages are named by their tab.
  for (const tab of ["general", "agents", "connect", "more"]) { await settings(tab); assert.ok(!app.$(".set-sub"), tab); }
});

test("a redraw behind an open 더 보기 page does not move the focus", async () => {
  await settings("info");
  const redraw = async () => { const was = app.$(".set-sub"); await press("다시 확인"); assert.ok(app.$(".set-sub") !== was, "the page was drawn anew"); };
  app.$(".set-sub .mem-back").focus(); await redraw();
  assert.ok(app.document.activeElement === app.$(".set-sub .mem-back"));
  app.$(".set-sub h2").focus(); await redraw();
  assert.ok(app.document.activeElement === app.$(".set-sub h2"));
  app.document.activeElement.blur(); await redraw();
  assert.ok(app.document.activeElement !== app.$(".set-sub h2"), "nothing is taken when the focus was elsewhere");
});

test("에이전트: Hermes says whether it is connected, when it last sent something and what to do in Hermes", async () => {
  // a server never sees the Hermes of this PC in its own folders: the app's diagnosis and the last contact say it is here
  const tools = app.window.apiOverride;
  let links = [];
  app.window.apiOverride = async (a) => {
    if (a.method !== "GET" || a.path.split("?")[0] !== "/v1/agent_tools") return tools(a);
    const d = agentTools(), t = d.agent_tools;
    t.agents = t.agents.filter((x) => x.id !== "hermes").concat({ id: "hermes", name: "Hermes Agent", enabled: true, found: false });
    t.pc_links = links;
    return { status: 200, body: JSON.stringify(d) };
  };
  const wait = async (re) => { for (let i = 0; i < 40 && !re.test(text(app.$(".ag-link"))); i++) await app.settle(100); return text(app.$(".ag-link")); };
  const reread = async () => { await press("~/team/skills 빼기", app.document, 1000); }; // any change of the agents reads the list again
  const pick = async () => { app.$$(".ag-row-main").find((b) => text(b).startsWith("Hermes Agent")).click(); await app.settle(); };
  let check = { id: "agent.hermes", status: "warn", message: "", details: { waiting: ["pre_llm_call", "post_llm_call"] } };
  app.fake.doctor = ({ fix }) => { assert.equal(fix, false); return { checks: [{ id: "cli.codex", status: "ok" }, check] }; };
  // the diagnosis is asked at most once a minute, and an earlier test may just have asked
  const clock = Date.now;
  Date.now = () => clock() + 61000;
  await settings("agents");
  Date.now = clock;
  await reread();
  // the list itself says so, before the row is opened
  const row = () => app.$$(".ag-row").find((r) => /Hermes Agent/.test(text(r)));
  for (let i = 0; i < 40 && !/허용 필요/.test(text(row())); i++) await app.settle(100);
  assert.match(text(row()), /허용 필요/);
  assert.doesNotMatch(text(row()), /설치 안 됨/);
  assert.ok(!row().querySelector("[role=switch], input")?.disabled, "the switch works");
  await pick();
  const waiting = await wait(/훅 허용/);
  assert.doesNotMatch(text(app.$(".v4-side")), /설치되어 있지 않아/);
  assert.match(waiting, /기억 연결 ?일부만 연결됨.*마지막 통신 ?아직 없음.*Hermes에서 허용해야 해요.*hermes chat을 실행하고, 훅을 허용할지 물을 때마다 y로 답한 뒤 새 대화를 여세요/);
  assert.ok(!app.$$(".ag-link button").some((b) => text(b) === "지금 연결"), "connecting again does not allow a hook");
  assert.doesNotMatch(text(app.$$(".ag-row").find((r) => /Hermes Agent/.test(text(r)))), /설치 안 됨/);
  // allowed in Hermes, and a first message came
  check = { id: "agent.hermes", status: "ok", message: "" };
  links = [{ agent: "hermes", last_seen: new Date(Date.now() - 5 * 60000).toISOString() }];
  await press("다시 확인");
  assert.match(text(app.$(".ag-link")), /기억 연결 ?연결됨.*마지막 통신 ?아직 없음/);
  await reread();
  await pick();
  const linked = await wait(/기억 연결 ?연결됨/);
  assert.match(linked, /기억 연결 ?연결됨.*마지막 통신 ?5분 전/);
  assert.doesNotMatch(linked, /훅 허용/);
  assert.doesNotMatch(text(row()), /허용 필요/);
  app.window.apiOverride = tools;
  delete app.fake.doctor;
  await reread();
  app.$(".ag-row-main").click(); await app.settle();
});

test("에이전트: switches, removal, shared folders and the add dialog", async () => {
  await settings("agents");
  assert.match(text(app.$("#table")), /적용 대기/);
  // one 에이전트 추가 at the end of the agent list (the owner asked for a single entry); 역할별 모델 has its own tab now
  const adds = app.$$("button").filter((b) => ["에이전트 추가"].includes(text(b)));
  assert.deepEqual(adds.map((b) => [text(b), b.className]), [["에이전트 추가", "ag-add-agent"]]);
  assert.equal(app.$(".ag-roles"), null);
  assert.deepEqual(app.$$("#area-tabs button").map(text), ["화면", "에이전트", "연결", "더 보기"]);
  await settings("roles");
  // one card per kind of work; the page's own name stands above them, not in them
  assert.deepEqual(app.$$(".ag-roles").map((g) => text(g.querySelector("h2"))), ["기억", "스킬", "요청 처리"]);
  assert.match(app.$$(".ag-roles").map(text).join(" "), /기억 추출.*반성·검토.*임베딩.*스킬 요약.*스킬 후보 찾기.*스킬 판정.*스킬 보안 검사/);
  await settings("agents");
  // the first row is chosen: its detail (계정, Arkism 연결) is in the right column
  assert.ok(app.$(".ag-row.on"));
  assert.match(text(app.$(".ag-link")), /Arkism 연결/);
  // an agent that is not installed starts off, its switch can't be pressed, and the row says why
  const cursorRow = app.$$(".ag-row").find((r) => /Cursor/.test(text(r)));
  assert.match(text(cursorRow), /설치 안 됨/);
  const cursorSw = cursorRow.querySelector('[aria-label="Cursor 켜기"]') || cursorRow.querySelector("input,button[role=switch]");
  assert.ok(cursorSw?.disabled, "the switch of an agent that is not installed is disabled");
  // Figma 1300:5254: the row line reads 기억 · 스킬 N · 훅 · MCP, and the link card opens with 훅 before MCP
  const rowSub = (name) => text(app.$$(".ag-row-main").find((b) => text(b).startsWith(name)).querySelector("small"));
  assert.match(rowSub("Claude Code"), /^기억 · 스킬 \d+ · 훅 · MCP$/);
  assert.doesNotMatch(rowSub("Codex"), /훅/);
  assert.match(text(app.$(".ag-link")), /훅.*연결됨 · 최근 PC 통신.*MCP/);
  assert.ok(app.$$(".v4-side input").some((i) => i.placeholder === "모델 검색" || /모델 \d+개에서 찾기/.test(i.placeholder)));
  app.$$(".ag-row-main").find((b) => text(b).startsWith("Codex")).click(); await app.settle();
  assert.match(text(app.$(".ag-link")), /훅연결 안 됨|훅 ?연결 안 됨/);
  // 지금 연결 says which settings file kept this agent out, and only claims a link the installer made
  const connect = async (setup) => { app.fake.agents_setup_retry = setup; await press("지금 연결"); return notice(); };
  assert.match(await connect({ ok: true, summary: { files: [], agents: ["claude_code"], skipped: ["/home/a/.codex/config.toml"] } }), /설정 파일을 고치지 못해.*\/home\/a\/\.codex\/config\.toml/);
  assert.match(await connect({ ok: false, error: "agents_setup_failed" }), /기억을 연결하지 못했어요/);
  assert.match(await connect({ ok: true, summary: { files: [], agents: ["claude_code", "codex"], skipped: ["/home/a/.gemini/settings.json"] } }), /Codex에 기억을 연결했어요/);
  app.$$(".ag-row-main").find((b) => text(b).startsWith("Codex")).click(); await app.settle();
  // what the old ROUTER › 모델 설정 tab held lives here now: account names, typed-in models, providers with no agent
  assert.ok(app.$$(".ag-account button").some((x) => /이름 고치기$/.test(x.getAttribute("aria-label") || "")));
  assert.ok(app.$$(".v4-side button").some((x) => text(x) === "목록 새로고침"));
  assert.ok(!app.$$(".v4-side button").some((x) => text(x) === "모델 추가"));
  // the right column is wider here and its border resizes it: arrows step it, the width is kept per viewer
  const grip = app.$(".panel > .ag-resize");
  assert.equal(grip.getAttribute("role"), "separator");
  assert.equal(grip.getAttribute("aria-valuenow"), "480");
  grip.dispatchEvent(new window.KeyboardEvent("keydown", { key: "ArrowLeft", bubbles: true }));
  assert.equal(grip.getAttribute("aria-valuenow"), "496");
  assert.equal(window.localStorage.getItem("arkism.agentsDetailWidth"), "496");
  // dragged in a page zoomed to 160%: the border stays under the pointer
  const side = app.$("#detail"); side._rect = { left: 0, top: 0, width: 768, height: 100 };
  Object.defineProperty(side, "offsetWidth", { value: 480, configurable: true });
  app.dom.fire(grip, "pointerdown", { clientX: 700, pointerId: 1 });
  app.dom.fire(grip, "pointermove", { clientX: 620 });
  app.dom.fire(grip, "pointerup", { clientX: 620 });
  assert.equal(grip.getAttribute("aria-valuenow"), "530", "80 of the window's pixels are 50 of the page's");
  delete side._rect; delete side.offsetWidth;
  grip.dispatchEvent(new window.KeyboardEvent("keydown", { key: "End", bubbles: true }));
  assert.equal(grip.getAttribute("aria-valuenow"), "360");
  assert.match(rowSub("DeepSeek"), /^키 1 · 모델 \d+개 켜짐$/);
  app.$$(".ag-row-main").find((b) => text(b).startsWith("DeepSeek")).click(); await app.settle();
  assert.match(text(app.$(".v4-side")), /직접 추가한 제공자는 키로만 연결해요.*API 키.*모델/);
  assert.equal(app.$(".v4-side .ag-link"), null);
  assert.ok(app.$$("#area-tabs button").every((x) => text(x) !== "모델 설정"));
  // 공급자 추가 → 제공자 추가 (Figma 1355:50848): 구독요금제 opens 구독 추가 (1361:3819), 엔드포인트 the address form (1361:3932)
  await press("에이전트 추가");
  assert.match(text(app.$("dialog.add-provider")), /제공자 추가.*구독요금제.*API 키.*엔드포인트/);
  await press("다음", app.$("dialog.add-provider"));
  let cli = app.$("dialog.add-cli");
  assert.ok(cli.open);
  const tile = (n) => cli.querySelectorAll(".agent-choice").find((b) => text(b.querySelector("strong")) === n);
  assert.match(text(tile("Claude Code")), /로그인됨 · Max/);
  assert.match(text(tile("Cline")), /설치 안 됨/);
  assert.ok(tile("Cline").classList.contains("dim"));
  assert.match(text(tile("Aider")), /설치됨$/);
  assert.match(text(cli.querySelector(".key-result")), /Claude Code 로그인을 확인했어요 · 모델 \d+개.*다른 Claude Code 계정 추가/);
  tile("Gemini CLI").click(); await app.settle();
  assert.match(text(cli.querySelector(".key-result")), /Gemini CLI에 로그인해 주세요/);
  tile("Aider").click(); await app.settle();
  assert.ok(cli.querySelector(".key-result").hidden);
  app.dom.type(cli.querySelector('input[placeholder="이름으로 찾기 · 예: codex, cursor"]'), "codex");
  assert.deepEqual(cli.querySelectorAll(".agent-choice").map((b) => text(b.querySelector("strong"))), ["Codex"]);
  await press("다시 찾기", cli);
  await press("추가", cli); // Aider is off: it is asked for like 에이전트 추가 does
  assert.match(notice(), /Aider를 추가했어요/);
  await press("에이전트 추가"); await press("다음", app.$("dialog.add-provider"));
  cli = app.$("dialog.add-cli");
  await press("추가", cli); // Claude Code is on already: its row opens
  assert.equal(app.$("dialog.add-cli"), null);
  assert.match(text(app.$(".ag-detail-head")), /^Claude Code/);
  await press("에이전트 추가");
  app.$$("dialog.add-provider .provider-way")[2].click(); await app.settle();
  await press("다음", app.$("dialog.add-provider"));
  const keyDlg = app.$("dialog.key-dialog");
  assert.match(text(keyDlg), /엔드포인트 추가.*주소.*API 키 \(선택\)/);
  keyDlg.close(); await app.settle();
  // built-in agents: the switch only shows or hides them in this app's skill tables; an added one: whether Arkism reads its skills and chats
  const swOf = (name) => find(`${name} 스킬 표에 보이기`) || find(`${name} 스킬·대화 읽기`);
  for (const name of ["Codex", "Gemini CLI", "Antigravity", "ZCode", "Grok", "Cursor", "OpenCode", "Hermes Agent"]) { const b = swOf(name); if (b) { b.click(); await app.settle(); } }
  await press("Claude Code 스킬 표에 보이기");
  assert.match(notice(), /하나는 켜져 있어야/);
  await press("Codex 스킬 표에 보이기");
  assert.match(swOf("Codex").title, /스킬 표에 보여요.*대화 수집은 그대로/);
  assert.match(swOf("Orbit").title, /스킬과 대화를 읽어요/);
  await press("Orbit 스킬·대화 읽기");
  assert.match(notice(), /Orbit를 껐어요/);
  app.$$(".ag-row-main").find((b) => text(b).startsWith("Orbit")).click(); await app.settle();
  answers.push(false); await press("에이전트 제거");
  await press("에이전트 제거");
  assert.match(notice(), /Orbit를 뺐어요/);
  await press("~/team/skills 빼기");
  assert.match(notice(), /공용 폴더를 뺐어요/);
  const dir = app.$('input[placeholder="~/team/skills"]'); // a refused folder keeps the page as it is
  for (const bad of ["../x", "C:\\a\\..\\b", "C:x", "relative"]) { dir.value = bad; await press("폴더 추가"); assert.match(notice(), /~\/, \/ 또는 C:\\ 로 시작/, bad); }
  for (const ok of ["C:\\Users\\me\\skills", "D:/team/skills", "\\\\nas\\team"]) { app.$('input[placeholder="~/team/skills"]').value = ok; await press("폴더 추가"); assert.match(notice(), /공용 폴더를 넣었어요/, ok); } // a sent add redraws the page, so find the box again
  app.$('input[placeholder="~/team/skills"]').value = "~/more"; await press("폴더 추가");
  assert.match(notice(), /공용 폴더를 넣었어요/);
  postFails = true;
  await press("~/team/skills 빼기");
  assert.match(notice(), /보내지 못했어요/);
  postFails = false;

  await app.click(".found-bar");
  let dlg = app.$("dialog.add-agent");
  assert.ok(dlg.open);
  assert.equal(text(find("Aider 추가", dlg)), "Aider 추가");
  app.dom.type(dlg.querySelector('input[placeholder="에이전트 이름으로 찾기"]'), "cl");
  await press("Cline~/.aider/skills".replace("~/.aider/skills", ""), dlg).catch(() => {});
  dlg.querySelector(".agent-choice").click(); await app.settle();
  await press("Cline 추가", dlg);
  assert.match(notice(), /Cline를 추가했어요/);

  await app.click(".found-bar");
  dlg = app.$$("dialog.add-agent").at(-1);
  const name = dlg.querySelector('input[placeholder="예: Aider"]');
  app.dom.type(name, "My Tool!");
  await press("My Tool! 추가", dlg);
  assert.match(notice(), /영문 이름과/);
  assert.ok(dlg.open);
  dlg.querySelector('input[placeholder="~/.aider/skills"]').value = "~/.mytool/skills";
  dlg.querySelector('input[placeholder="~/.aider/history"]').value = "~/.mytool/chats";
  await press("My Tool! 추가", dlg);
  assert.match(notice(), /My Tool!를 추가했어요/);
  const posted = app.apiCalls.filter(([m, p]) => m === "POST" && p === "/v1/agent_tools/requests").map(([, , b]) => JSON.parse(b));
  assert.ok(posted.some((b) => b.agent === "my-tool" && b.chats_dir === "~/.mytool/chats"));
  app.dom.type(name, ""); // name cleared: back to the choice, or nothing
  await app.click(".found-bar");
  dlg = app.$$("dialog.add-agent").at(-1);
  app.dom.type(dlg.querySelector('input[placeholder="예: Aider"]'), "x");
  app.dom.type(dlg.querySelector('input[placeholder="예: Aider"]'), "");
  await press("취소", dlg);
  assert.equal(app.$("dialog.add-agent"), null);
});

test("역할별 모델 › 판정 모델과 폴더 위치는 빠진 값을 알려 주고 저장한다", async () => {
  await settings("roles");
  app.fake.set_model_roles = null;
  const kit = () => app.$(".v4-kit-body");
  const roles = () => app.$(".ag-roles").parentNode;
  const save = () => press("저장", kit());
  const choose = async (label, value) => { const sel = roles().querySelector(`[aria-label="${label}"]`); sel.value = value; app.dom.fire(sel, "change"); await app.settle(); };
  await choose("스킬 판정 모델", "clef"); await save();
  assert.match(notice(), /Cloudflare 계정 ID와 토큰/);
  await choose("스킬 판정 모델", "jev"); await save();
  assert.match(notice(), /API 키가 필요/);
  await choose("스킬 판정 모델", "fixed");
  answers.push(false); await choose("임베딩", "ollama"); // re-indexing is asked first; no keeps the old one
  assert.equal(roles().querySelector('[aria-label="임베딩"]').value, "auto");
  await choose("임베딩", "none");
  kit().querySelector('[aria-label="스킬 폴더"]').value = "relative/path";
  await save();
  assert.match(notice(), /전체 경로여야/);
  kit().querySelector('[aria-label="스킬 폴더"]').value = "C:\\skills";
  await press("저장", kit());
  await until(/^저장했어요/);
  assert.equal(cmd("set_model_roles").at(-1)[1].roles.skills_root, "C:\\skills");
  assert.equal(cmd("set_model_roles").at(-1)[1].roles.extract_model, "haiku"); // what runs with nothing picked stays
  assert.equal(cmd("set_model_roles").at(-1)[1].roles.embedder, "none");
  app.fake.set_model_roles = new Error("invalid model");
  await save();
  assert.match(notice(), /모델 이름이나 주소/);
  app.fake.set_model_roles = new Error("x");
  await save();
  assert.match(notice(), /저장하지 못했어요/);
  app.fake.set_model_roles = null;
  const saved = app.fake.model_roles;
  app.fake.model_roles = new Error("x");
  await settings("info"); await settings("roles");
  assert.match(text(app.$(".ag-roles")), /역할별 모델을 읽지 못했어요/);
  app.fake.model_roles = saved;
});

// The built-in Arkism keeps these two picks as a server does, so every program of this PC that can do the work is offered.
test("역할별 모델 on this PC: memory work takes another program's model at once, and what is typed below stays", async () => {
  await settings("info"); await settings("roles");
  const field = (label) => app.$(".ag-roles").parentNode.querySelector(`[aria-label^="${label}"]`);
  const choose = async (label, value) => { field(label).value = value; app.dom.fire(field(label), "change"); await app.settle(); };
  assert.equal(field("기억 추출").options[0].textContent, "기본값 · Claude Haiku");
  assert.equal(field("반성·검토").options[0].textContent, "기본값 · 반성 Claude Sonnet · 검토 gpt-6-luna (API)");
  assert.doesNotMatch(text(app.$(".ag-roles")), /서버/);
  await choose("스킬 판정 모델", "jev");
  field("Jev API 키").value = "typed";
  await choose("기억 추출", "google|antigravity-gemini-3-pro");
  assert.deepEqual({ ...rolePosts.at(-1), scope: 0 }, { scope: 0, role: "extract", model: "antigravity-gemini-3-pro", provider: "google", via: "subscription" });
  assert.match(notice(), /^기억 추출: gemini-3-pro · .+\. 다음 실행부터 써요\.$/);
  assert.equal(field("기억 추출").value, "google|antigravity-gemini-3-pro");
  assert.equal(field("Jev API 키").value, "typed");
  await choose("기억 추출", "");
  assert.equal(rolePosts.at(-1).model, "");
  assert.equal(notice(), "기억 추출: 기본값 · Claude Haiku. 다음 실행부터 써요.");
  // before the first report the PC's own setting names what runs
  providersPatch = (d) => { delete d.role_defaults; d.roles = {}; };
  try {
    for (let i = 0; i < 2; i++) { await settings("info"); await settings("roles"); }
    assert.equal(field("기억 추출").selectedOptions[0].textContent, "기본값 · Claude Haiku");
    assert.equal(field("반성·검토").selectedOptions[0].textContent, "기본값 · Claude Sonnet");
  } finally { providersPatch = null; }
  await settings("info"); await settings("roles");
});

// 직접 입력 금지: with this PC's Ollama list the embedding and judge models are picked, embedding models only for embedding.
test("역할별 모델 picks Ollama models from the list and keeps what runs today", async () => {
  const saved = app.fake.model_roles;
  app.fake.model_roles = { ...saved, embed_model: "", picker_model: "", picker_url: "", ollama_models: ["qwen3:4b", "llama3.2:3b", "nomic-embed-text:latest", "qwen3-embedding:0.6b"] };
  await settings("info"); await settings("roles");
  const field = (label) => app.$(`.ag-roles [aria-label="${label}"]`);
  const values = (label) => [...field(label).querySelectorAll("option")].map((o) => o.value);
  assert.equal(field("임베딩 모델").tagName, "SELECT");
  assert.deepEqual(values("임베딩 모델"), ["nomic-embed-text:latest", "qwen3-embedding:0.6b"]);
  assert.equal(field("임베딩 모델").value, "qwen3-embedding:0.6b", "nothing saved: the default stays picked");
  assert.equal(field("라우팅 판정 모델"), null);
  const summary = app.$('.ag-roles [aria-label="스킬 요약 모델"]'); summary.value = "chat"; app.dom.fire(summary, "change"); await app.settle();
  assert.equal(field("요약 모델").tagName, "SELECT", "the summary model is picked too");
  assert.ok(!values("요약 모델").includes("nomic-embed-text:latest"));
  app.fake.model_roles = { ...saved, ollama_models: [] }; // Ollama off: no list, so the name is typed
  await settings("info"); await settings("roles");
  assert.equal(field("임베딩 모델").tagName, "INPUT");
  app.fake.model_roles = saved;
});

test("역할별 모델 reads the providers report again and shows how each model is connected", async () => {
  await settings("info"); await settings("roles");
  const picker = () => app.$('.ag-roles [aria-label="AI 도구 기본 모델"]');
  const groups = (name) => picker().querySelectorAll("optgroup").filter((g) => g.label === name);
  assert.ok(picker());
  assert.ok(!picker().querySelectorAll("option").some((o) => o.value === "anthropic|claude-new"));
  // an API key and a MAX login reported for Anthropic, a PRO login for OpenAI
  providersPatch = (d) => {
    const a = d.providers.find((p) => p.id === "anthropic");
    a.models.push("claude-new"); a.accounts[0].plan = "max"; a.keys = [{ id: "k9", name: "api", last4: "9999" }];
    d.providers.find((p) => p.id === "openai").accounts[0].plan = "pro";
  };
  try {
    await settings("info"); await settings("roles"); // the card draws from the loaded report, reads it again and redraws its pickers in place
    assert.ok(picker().querySelectorAll("option").some((o) => o.value === "anthropic|claude-new"));
    // a provider with a login and a key shows twice, like its 설정 › 에이전트 rows: the subscription, then the key; each value is unique
    assert.deepEqual(groups("Anthropic").map((g) => g.dataset.badges), ["Max", "API"]);
    assert.deepEqual(groups("OpenAI").map((g) => g.dataset.badges), ["Pro", "API"]);
    assert.ok(groups("Anthropic")[1].querySelectorAll("option").every((o) => o.dataset.badges === "API" && o.value.startsWith("anthropic|api|")));
    const vals = picker().querySelectorAll("option").map((o) => o.value).filter(Boolean);
    assert.equal(new Set(vals).size, vals.length);
    assert.ok(vals.includes("anthropic|claude-new"));
  } finally { providersPatch = null; }
});

test("역할별 모델 › 스킬 요약·후보 찾기·판정·보안 검사를 고르고 저장한다", async () => {
  await settings("info"); await settings("roles"); // a fresh 역할별 모델 card
  app.fake.set_model_roles = null;
  const roles = () => app.$(".ag-roles").parentNode;
  const save = () => press("저장", app.$(".v4-kit-body"));
  const choose = async (label, value) => { const sel = roles().querySelector(`[aria-label="${label}"]`); sel.value = value; app.dom.fire(sel, "change"); await app.settle(); };
  for (const t of ["스킬 요약", "스킬 후보 찾기", "스킬 판정", "스킬 보안 검사"]) assert.match(text(roles()), new RegExp(t));
  // 스킬 판정 alone on Clef asks for the Clef fields under itself.
  await choose("스킬 판정 모델", "clef");
  assert.ok(roles().querySelector('[aria-label="Cloudflare 계정 ID"]'));
  await save();
  assert.match(notice(), /Cloudflare 계정 ID와 토큰/);
  await choose("스킬 판정 모델", "same");
  assert.equal(roles().querySelector('[aria-label="Cloudflare 계정 ID"]'), null);
  await choose("스킬 요약 모델", "chat");
  await save();
  assert.match(notice(), /요약하려면 주소와 모델 이름/);
  roles().querySelector('[aria-label="요약 모델 주소"]').value = "http://127.0.0.1:11434/v1";
  roles().querySelector('[aria-label="요약 모델"]').value = "qwen3:4b";
  await choose("스킬 후보 수", "4");
  const cisco = roles().querySelector('[aria-label="Cisco Skill Scanner"]');
  cisco.click(); await app.settle();
  assert.equal(cisco.getAttribute("aria-checked"), "false");
  await save();
  await until(/^저장했어요/);
  const r = cmd("set_model_roles").at(-1)[1].roles;
  assert.deepEqual([r.summary, r.summary_model, r.skill_candidates, r.skill_judge, r.scanners], ["chat", "qwen3:4b", 4, "same", ["spector", "evaluator"]]);
});

test("카테고리 › AI로 전부 다시 분류 proposes and applies before 저장", async () => {
  await settings("categories");
  await press("AI로 전부 다시 분류");
  const chip = app.$$(".ex-ai-chip").find((c) => text(c) === "전부 분류해 줘");
  chip.click();
  for (let i = 0; i < 30 && !find("모두 적용"); i++) await app.settle(500);
  await press("모두 적용");
  assert.match(text(app.$("#table")), /저장하지 않은 변경/);
  await press("되돌리기");
});

test("에이전트 · 카테고리: a picked row brings its detail into view where that stands below the list (a narrow window)", async () => {
  const side = app.$("#detail"), table = app.$("#table");
  const place = (top) => { side._rect = { left: 0, top, width: 400, height: 500 }; table._rect = { left: 0, top: 150, width: 400, height: 600 }; side._scrolled = null; };
  try {
    for (const [tab, rows] of [["agents", ".ag-row-main"], ["agents", ".ag-chev"], ["categories", ".cat-table button.v4-tr"]]) {
      await settings(tab); await app.settle(20);
      place(750); app.$$(rows)[1].click(); await app.settle();
      assert.equal(side._scrolled?.block, "start", `${rows}: below the list`);
      place(150); app.$$(rows)[0].click(); await app.settle();
      assert.equal(side._scrolled, null, `${rows}: beside the list nothing moves`);
    }
    place(750); await press("새 카테고리");
    assert.equal(side._scrolled?.block, "start", "a new category opens its editor");
    await press("취소");
  } finally { delete side._rect; delete table._rect; }
});

test("카테고리: draft edits, the save bar, order and delete", async () => {
  await settings("categories");
  await press("새 카테고리");
  const side = () => app.$("#detail");
  const name = side().querySelector('[aria-label="카테고리 이름"]');
  name.value = "릴리스"; app.dom.fire(name, "input"); app.dom.fire(name, "change"); await app.settle();
  side().querySelectorAll(".icon-pick button")[1].click(); await app.settle();
  const kind = side().querySelector('[aria-label="규칙 종류"]');
  kind.value = "path"; app.dom.fire(kind, "change"); await app.settle();
  const val = side().querySelector('[aria-label="규칙 값"]');
  val.value = "release"; app.dom.fire(val, "change"); await app.settle();
  // another page in between: nothing typed is lost, and the bar still says that it is not saved
  await settings("general"); await settings("categories");
  assert.match(text(app.$("#table")), /저장하지 않은 변경/);
  assert.deepEqual([side().querySelector('[aria-label="카테고리 이름"]').value, side().querySelector('[aria-label="규칙 값"]').value], ["릴리스", "release"]);
  await press("조건 추가");
  await press("조건 지우기");
  await press("위로");
  assert.match(text(app.$("#table")), /저장하지 않은 변경/);
  await press("취소");
  assert.doesNotMatch(text(app.$("#table")), /저장하지 않은 변경/);
  app.$("#table").querySelectorAll(".cat-table .v4-tr:not(.th)")[1].click(); await app.settle();
  await press("카테고리 지우기");
  await press("저장");
  assert.match(notice(), /카테고리를 저장했어요/);
  for (let i = 0; i < 6; i++) { const b = find("카테고리 지우기"); if (!b) break; b.click(); await app.settle(); }
  assert.match(text(app.$("#table")), /카테고리가 없어요/);
  await press("저장");
});


test("고급: ComfyUI address, settings transfer, doctor, backups and erase", async ctx => {
  Object.assign(app.fake, {
    doctor: ({ fix }) => ({ checks: [{ status: "ok", message: "연결" }, { status: "warn", message: "수집 늦음", fix: "다시 시도" }, { status: "fail", message: "디스크 부족" }], summary: { ok: 1, warn: 1, fail: 1 }, fixes: fix ? [{ message: "수집을 다시 시도했어요." }] : [] }),
    local_backups: { backups: Array.from({ length: 12 }, (_, i) => ({ name: `arkism-202610${String(i + 10)}-010203`, created: `202610${String(i + 10)}-010203`, bytes: i ? 4096 : 3 * 1048576, auto: i % 2 === 0, app_version: i ? "0.1.1" : "" })) },
    local_restore: { safety_copy: "arkism-20261023-090000" }, local_backup: { bytes: 2048 }, local_erase: null, search_mode: "keyword",
    open_backups: new Error("x")
  });
  await settings("advanced");
  const table = () => text(app.$("#table")), side = () => app.$("#table .v4-side-in");
  assert.match(table(), /키워드 검색/);
  assert.match(table(), /오래된 백업 2개/);
  const comfy = side().querySelector('input[type="url"]');
  comfy.value = "http://127.0.0.1:8188//"; app.dom.fire(comfy, "change"); await app.settle();
  assert.match(notice(), /ComfyUI 주소를 저장/);
  const kept = () => JSON.parse(app.window.localStorage.getItem("arkism.prefs")).comfyUrl;
  assert.equal(kept(), "http://127.0.0.1:8188");
  for (const typed of ["javascript:alert(1)", "127.0.0.1:8188", "http://a b", "http://"]) {
    comfy.value = typed; app.dom.fire(comfy, "change"); await app.settle();
    assert.equal(kept(), "http://127.0.0.1:8188", typed);
    assert.equal(comfy.getAttribute("aria-invalid"), "true"); assert.match(text(side()), /주소는 http:\/\/나 https:\/\/로 시작하고/);
    assert.equal(comfy.value, typed, "what was typed stays, to be corrected");
  }
  comfy.value = "https://comfy.example/ui/"; app.dom.fire(comfy, "change"); await app.settle();
  assert.equal(kept(), "https://comfy.example/ui"); assert.equal(comfy.getAttribute("aria-invalid"), "false"); assert.doesNotMatch(text(side()), /주소는 http/);

  // 문제 해결 sits at the top of 정보.
  await settings("info");
  assert.match(table(), /^더 보기정보문제 해결/);
  await press("점검", app.$("#table"));
  assert.match(table(), /정상 1 · 확인 필요 1 · 문제 1/);
  assert.match(table(), /디스크 부족/);
  await press("바로 고치기", app.$("#table"));
  assert.match(table(), /수집을 다시 시도했어요/);
  app.fake.doctor = new Error("x");
  await press("점검", app.$("#table"));
  assert.match(table(), /점검하지 못했어요/);
  const legacy = JSON.stringify({items:[{name:"legacy-notes", title:"Legacy notes", why:"", examples:[], skill_md:"# Legacy fixture"}], dismissed:[]});
  app.window.localStorage.setItem("arkism.skillSuggest", legacy);
  await settings("advanced");

  blobs = [];
  await press("화면 설정 내보내기", side());
  assert.match(notice(), /설정 파일 다운로드를 시작했어요/);
  nextFile = file(await blobs[0].text());
  const reloads = app.window._reloaded || 0;
  await press("화면 설정 가져오기", side()); await app.settle(700);
  assert.ok(app.window._reloaded > reloads);
  nextFile = file("{}");
  await press("화면 설정 가져오기", side());
  assert.match(notice(), /가져오지 못했어요/);
  nextFile = file("{}", 2 * 1048576); // too big: nothing happens
  await press("화면 설정 가져오기", side());
  for (const [out, inn, said] of [["기억 정리 설정 내보내기", "기억 정리 설정 가져오기", /기억 정리 설정을 가져왔어요/], ["스킬 제안 내보내기", "스킬 제안 가져오기", /스킬 제안 초안 \d+개를 가져왔어요/]]) {
    blobs = [];
    await press(out, side());
    assert.ok(blobs.length, out);
    nextFile = file(await blobs[0].text());
    await press(inn, side()); await app.settle(700);
    assert.match(notice(), said);
    nextFile = file("not json");
    await press(inn, side());
    assert.match(notice(), /가져오지 못했어요/);
  }
  blobs = [];
  await press("계정 구분 전 스킬 제안 내보내기", side());
  const legacyFile = await blobs[0].text();
  assert.equal(JSON.parse(legacyFile).source, "legacy-unscoped");
  assert.equal(JSON.parse(legacyFile).values.items[0].name, "legacy-notes");
  nextFile = file(legacyFile);
  await press("스킬 제안 가져오기", side());
  blobs = [];
  await press("스킬 제안 내보내기", side());
  const scoped = JSON.parse(await blobs[0].text());
  assert.equal(scoped.source, "account-scoped");
  assert.equal(scoped.values.items[0].name, "legacy-notes");
  assert.equal(app.window.localStorage.getItem("arkism.skillSuggest"), legacy);
  const originalWrite = app.storage.setItem.bind(app.storage);
  const blocked = ctx.mock.method(app.storage, "setItem", (k,v) => {
    if (/^arkism\.(skillSuggest|similarDismissed)\.v2\./.test(k)) throw new DOMException("storage blocked", "SecurityError");
    originalWrite(k,v);
  });
  try {
    const previousReloads = app.window._reloaded;
    nextFile = file(legacyFile);
    await press("스킬 제안 가져오기", side()); await app.settle(700);
    assert.match(notice(), /이번 연결에서만/);
    assert.equal(app.window._reloaded, previousReloads);
    blobs = [];
    await press("스킬 제안 내보내기", side());
    assert.equal(JSON.parse(await blobs[0].text()).values.items[0].name, "legacy-notes");
  } finally { blocked.mock.restore(); }
  nextFile = null;

  answers.push(false); await press("이 백업으로 되돌리기");
  answers.push(true); await press("이 백업으로 되돌리기");
  await until(/바꾸기 전 데이터는/);
  app.fake.local_restore = { safety_copy: "" };
  answers.push(true); await press("이 백업으로 되돌리기");
  await until(/^되돌렸어요\.$/);
  app.fake.local_restore = new Error("local_restore_failed: 20261023-090000");
  await settings("advanced");
  answers.push(true); await press("이 백업으로 되돌리기");
  await until(/되돌리지 못했어요/);
  await settings("advanced");
  await press("지금 백업");
  await until(/백업했어요 · 2KB/);
  app.fake.local_backup = new Error("local_backup_nothing");
  await press("지금 백업");
  assert.match(notice(), /백업할 데이터가 없어요/);
  app.fake.local_backup = new Error("x");
  await press("지금 백업");
  assert.match(notice(), /작업하지 못했어요/);
  await press("백업 폴더 열기");
  assert.match(notice(), /폴더를 열지 못했어요/);
  answers.push(false); await press("모든 데이터 지우기");
  answers.push(true, false); await press("모든 데이터 지우기");
  assert.equal(cmd("local_erase").length, 0);
  answers.push(true, true); await press("모든 데이터 지우기");
  await until(/모두 지웠어요/);
  app.fake.local_erase = new Error("local_busy");
  await settings("advanced");
  answers.push(true, true); await press("모든 데이터 지우기");
  await until(/다른 작업이 끝난 뒤/);
  app.fake.local_backups = new Error("x"); app.fake.search_mode = "ollama:qwen3";
  await settings("advanced");
  assert.match(table(), /백업 목록을 읽지 못했어요/);
  assert.match(table(), /의미 검색/);
  app.fake.local_backups = { backups: [] };
  await settings("advanced");
  assert.match(table(), /아직 백업이 없어요/);
  app.fake.search_mode = new Error("x"); // a failed check says so instead of staying on "확인하는 중…"
  await settings("advanced");
  assert.match(table(), /검색 방식을 확인하지 못했어요/);
  assert.doesNotMatch(table(), /확인하는 중…/);
  app.window.ArkismPerf.note("load.all", 12); app.window.ArkismPerf.note("render.memories", 8, 40); app.window.ArkismPerf.note("sync.settings", 5); app.window.ArkismPerf.note("render.crew", 3); app.window.ArkismPerf.note("longtask", 60);
  await settings("advanced");
  assert.match(table(), /목록 모두 불러오기/); assert.match(table(), /기억 · 화면 그리기/); assert.match(table(), /설정 · 새로고침/); assert.match(table(), /다른 화면 · 화면 그리기/); assert.match(table(), /화면이 멈칫한 시간/);
  assert.doesNotMatch(table(), /load\.|render\.|sync\.|longtask/, "no names of the program");
  await press("기록 지우기"); assert.match(notice(), /속도 기록을 지웠어요/);
  answers.push(false); await press("가져오기");
});

test("정보: says what the server saves by itself, and no screen promises that a person approves every memory", async () => {
  await settings("info");
  const page = text(app.$("#table"));
  assert.match(page, /AI가 추론한 교훈·결정 ?위험하지 않은 것은 서버가 스스로 저장하고, 나머지는 내 확인을 기다려요 ?일부는 자동 저장/);
  const { statics, templates } = require("./i18n-extract.js").extract(__dirname);
  const promises = [...statics.keys(), ...templates.keys()].filter((s) => /검토를 거쳐|승인한 것만 저장|승인해야 기억이|승인한 기억만|후보는 .*승인해야/.test(s));
  assert.deepEqual(promises, []);
});

test("모양: theme, font size and zoom apply at once", async () => {
  await settings("appearance");
  await press("어둡게"); await press("크게");
  const zoom = () => app.$(".zoom-control");
  zoom().querySelectorAll("button")[1].click(); await app.settle();
  assert.equal(text(zoom().querySelector("output")), "110%");
  zoom().querySelectorAll("button")[0].click(); await app.settle();
  await press("기본값");
  assert.equal(text(zoom().querySelector("output")), "100%");
  assert.equal(app.document.documentElement.dataset.theme, "dark");
});

test("Arkism 토큰: the design system page reads the live tokens", async () => {
  await app.click('.nav-item[data-menu="gallery"]');
  const tab = app.$$("#area-tabs .area-tab").find((t) => /디자인/.test(text(t)));
  if (tab) await app.click(tab);
  await press("Arkism 토큰");
  assert.match(text(app.$("#table")), /bg-window/);
  for (const t of ["글자", "간격·모서리", "부품", "색"]) await press(t);
  await press("스위치 견본"); await press("스위치 견본");
  await press("라이트로 보기");
  assert.equal(app.document.documentElement.dataset.theme, "light");
  await press("다크로 보기");
  await press("라이브러리로");
});

test("연결: SSH test, connect, failure, then the server side", async () => {
  await settings("connect");
  await mode("SSH로 연결");
  await press("SSH 테스트", app.$("#table"));
  assert.match(text(app.$(".mode-out")), /서버 주소를 넣어 주세요/);
  await mode("이 PC");
  await press("저장하고 다시 연결");
  assert.match(text(app.$(".mode-out")), /이미 이 PC의 Arkism/);
  await mode("SSH로 연결");
  app.$(".mode-body input").value = "me@server";
  await press("SSH 테스트", app.$("#table"));
  assert.match(text(app.$(".mode-out")), /확인했어요/);
  app.fake.ssh_connect = new Error("ssh_unreachable");
  await press("저장하고 다시 연결");
  assert.match(text(app.$(".mode-out")), /서버에 닿지 못했어요/);
  app.fake.ssh_connect = { server: app.origin, token: "preview", workspace_id: "default", project_id: "default", ssh_host: "me@server" };
  await press("저장하고 다시 연결");
  for (let i = 0; i < 100 && app.storage.getItem("arkism.mode") !== "remote"; i++) { await app.sleep(5); await app.settle(200); }
  assert.equal(app.storage.getItem("arkism.mode"), "remote");
  // connected to the server: 설정 › 연결 opens on the SSH card, with 연결 끊기 beside 저장하고 다시 연결
  await settings("connect");
  assert.match(text(app.$(".mode-card.active")), /^SSH로 연결/);
  assert.ok(find("연결 끊기", app.$("#table")));
  await press("연결 끊기");
  await settings("connect");
  await settings("roles");
  // on a server every role is a pick saved per scope, starting from the server default
  const roles = () => app.$(".ag-roles").parentNode;
  const sel = (label) => roles().querySelector(`[aria-label="${label}"]`);
  const choose = async (label, value) => { sel(label).value = value; app.dom.fire(sel(label), "change"); await app.settle(); };
  assert.doesNotMatch(text(roles()), /서버가 정함/);
  // the first option names what the server runs: its own engines, and the models the host reported
  assert.equal(sel("스킬 판정: 모델").options[0].textContent, "서버 기본값 · Clef");
  // 반성·검토 names both models when the review runs another one (an endpoint model the server set)
  assert.equal(sel("반성·검토: 모델").options[0].textContent, "서버 기본값 · 반성 Claude Sonnet · 검토 gpt-6-luna (API)");
  assert.doesNotMatch(text(roles()), /Claude Haiku가 해요/); // the hint names no model: the default can be any
  // the embedder shows as its model; the full space id (dimensions, prefix hash) stays in the title
  assert.equal(sel("임베딩 모델").options[0].textContent, "서버 기본값 · qwen3-embedding:0.6b");
  assert.match(sel("임베딩 모델").options[0].title, /^ollama:qwen3-embedding:0\.6b:1024d:[0-9a-f]{64}$/);
  assert.ok(sel("임베딩 모델").closest(".v4-role-pick"), "the embedder select sits in the row's controls (app.css keeps them from squeezing the title)");
  assert.equal(sel("스킬 요약: 모델").options[0].textContent, "서버 기본값 · 스킬 설명 그대로");
  assert.equal(sel("기억 추출: 모델").value, "anthropic|claude-haiku-4-5"); // the preview's pick
  // 기억 추출 and 반성·검토 offer every provider the server says it can run (role_options), 스킬 요약 only Anthropic
  const groups = (label) => [...new Set([...sel(label).querySelectorAll("optgroup")].map((g) => g.querySelector("option").value.split("|")[0]))];
  for (const label of ["기억 추출: 모델", "반성·검토: 모델"]) assert.deepEqual(groups(label), ["anthropic", "openai", "google"], label);
  assert.deepEqual(groups("스킬 요약: 모델"), ["anthropic"]);
  assert.ok([...sel("기억 추출: 모델").options].some((o) => o.value === "google|antigravity-gemini-3-pro" && /^gemini-3-pro( |$)/.test(o.textContent)), "a model without its program's prefix");
  assert.ok(sel("임베딩 모델").disabled);
  await choose("스킬 판정: 모델", "jev");
  assert.deepEqual(rolePosts.at(-1), { scope: rolePosts.at(-1).scope, role: "skill_judge", model: "jev" });
  assert.match(notice(), /스킬 판정: Jev/);
  assert.equal(sel("스킬 판정: 모델").value, "jev");
  await choose("스킬 후보 찾기: 모델", "4");
  assert.equal(rolePosts.at(-1).model, "4");
  await choose("반성·검토: 모델", [...sel("반성·검토: 모델").options].find((o) => o.value.startsWith("anthropic|")).value);
  assert.equal(rolePosts.at(-1).provider, "anthropic");
  assert.match(notice(), /바꿀 수 없어요/);
  assert.equal(sel("반성·검토: 모델").value, ""); // refused: stays on the server default
  const evaluator = roles().querySelector('[aria-label="NVIDIA SkillEvaluator"]');
  assert.equal(evaluator.getAttribute("aria-checked"), "false"); // switched off in the preview
  evaluator.click(); await app.settle();
  assert.deepEqual(rolePosts.at(-1).off, []);
  assert.equal(roles().querySelector('[aria-label="Cisco Skill Scanner"]'), null); // not installed on this server
  await press("최근 판정", roles());
  // 관리 is off the menu (no tab of its own) but still opens here, under Skills
  assert.equal(app.$(".nav-item.active").dataset.menu, "skills");
  assert.ok(app.$("#table .mg-box"), "the 관리 screen draws");
  // a picked model Google keeps from this place: the row says so and what works instead
  providersPatch = (d) => { d.roles.extract = { model: "antigravity-gemini-3-pro", provider: "google" }; d.providers.find((p) => p.id === "google").accounts[1].blocked = "region"; };
  try {
    for (let i = 0; i < 2; i++) { await settings("info"); await settings("roles"); }
    const extract = roles().querySelector('[aria-label^="기억 추출"]');
    assert.equal(extract.value, "google|antigravity-gemini-3-pro");
    assert.match(extract.selectedOptions[0].textContent, /^이 지역에서 못 씀 · gemini-3-pro/);
    assert.equal(text(roles()).match(/Google이 Gemini를 막고 있어요\. 지금은 기본값으로 일해요\./g).length, 1, "only at the role that picked it");
  } finally { providersPatch = null; }
  // a server without role_defaults has no POST /v1/providers/role_model: no picker that would snap back
  providersPatch = (d) => { delete d.role_defaults; delete d.role_options; };
  try {
    for (let i = 0; i < 2; i++) { await settings("info"); await settings("roles"); }
    assert.equal(sel("스킬 판정: 모델"), null);
    assert.match(text(roles()), /서버가 정함/);
  } finally { providersPatch = null; }
  await settings("info"); await settings("roles"); await settings("info"); await settings("roles");
  assert.ok(sel("스킬 판정: 모델"));
  await settings("advanced");
  assert.doesNotMatch(text(app.$("#table")), /지금 백업/);
  await settings("connect");
  // last step: the reload does not restart the app in the DOM stand-in, so nothing runs after it
  await mode("이 PC");
  const reloads = app.window._reloaded || 0;
  await press("저장하고 다시 연결"); // back to the built-in Arkism: remembers this PC as the choice and reloads
  assert.ok(app.window._reloaded > reloads);
  assert.equal(app.storage.getItem("arkism.mode"), "local");
});

test("최근 판정 opens on the decisions, also when there are none yet or when they cannot be read", async () => {
  const first = async (answer) => {
    judged = answer;
    const saved = new app.window.Event("storage"); saved.key = "arkism.popout-saved"; app.window.dispatchEvent(saved); await app.settle(1500); // loads everything again
    await settings("roles"); await press("최근 판정", app.$("#table"));
    return text(app.$("#table .mg-box"));
  };
  assert.match(await first({ status: 200, body: '{"items":[]}' }), /^최근 판정0에이전트가 스킬을 찾으면 어떤 스킬을 골랐는지 여기에 남아요\.없어요$/);
  assert.match(await first({ status: 500, body: '{"code":"internal"}' }), /^최근 판정최근 판정을 불러오지 못했어요 \(서버가 지금 처리하지 못해요\)\.$/);
  const one = { id: "d1", at: new Date().toISOString(), provider: "rules", candidates: 3, selected: "s1", selected_name: "release-notes", confirmed: true };
  assert.match(await first({ status: 200, body: JSON.stringify({ items: [one] }) }), /^스킬 판정.*release-notes/);
  judged = null;
});

test("기억 공간: a space bundle goes out and comes back as candidates, in the app's own scope", async () => {
  await settings("space");
  blobs = [];
  await press("기억 내보내기", app.$("#table"), 1600);
  const out = app.apiCalls.find(([m, p]) => m === "POST" && /\/export$/.test(p));
  assert.equal(out[1], "/v1/spaces/default/default/export", "the current scope, not a guess");
  for (let i = 0; i < 30 && !blobs.length; i++) await app.settle(200);
  assert.ok(blobs.length, text(app.$("#table")));
  assert.equal(await blobs.at(-1).text(), '{"format":"arkism.space"}\n');
  assert.match(text(app.$("#table")), /파일 다운로드를 시작했어요/); assert.match(text(app.$("#table")), /들어 있는 것: 기억 4개/);
  nextFile = file('{"format":"arkism.space"}\n'); answers.length = 0; answers.push(true);
  await press("기억 가져오기", app.$("#table"), 1600); await app.settle(1600);
  nextFile = null;
  const inn = app.apiCalls.find(([m, p]) => m === "POST" && /\/import$/.test(p));
  assert.deepEqual(JSON.parse(inn[2]), { bundle: '{"format":"arkism.space"}\n', import_as: "candidate", document_conflict: "replace" });
  assert.match(text(app.$("#table")), /후보 2개를 가져왔어요/);
  assert.ok(find("후보 확인하러 가기", app.$("#table")));
});

test("기억 공간: each value says where it comes from; a save sends only what changed; the rule test runs as you type", async () => {
  spaceWrites = [];
  await settings("space"); await app.settle(200);
  const t = () => text(app.$("#table"));
  assert.match(t(), /이 공간에서 정함/);
  assert.match(t(), /템플릿 규칙이라 여기서 못 바꿔요/, "the template's rule is shown, not editable");
  const field = (label) => app.$$("#table textarea, #table input, #table select").find((n) => n.getAttribute("aria-label") === label);
  // 시험해 보기: the space's own rule hides, the template's rule blocks
  const sample = field("시험해 볼 글");
  sample.value = "고객번호-123456 으로 연락"; sample.dispatchEvent(new app.window.Event("input"));
  assert.match(t(), /가려서 저장해요 · 1곳/); assert.match(t(), /\[redacted\] 으로 연락/);
  sample.value = "EMP-1234"; sample.dispatchEvent(new app.window.Event("input"));
  assert.match(t(), /막혀요 · ‘사번’ 규칙/);
  // a new mode and a new tool: the PATCH carries those two keys and the revision it read
  const mode = field("뽑는 방식"); mode.value = "concise"; mode.dispatchEvent(new app.window.Event("change")); await app.settle();
  assert.ok(app.$(".pg-save"), "a change shows the save bar");
  assert.match(t(), /처음에는 꺼져 있어요\. 켜면 모델 사용량\(예산\)을 써요/);
  const tool = () => field("도구 이름");
  tool().value = "Bad Name"; tool().dispatchEvent(new app.window.Event("input")); await press("도구 추가"); assert.match(t(), /영어 소문자/);
  tool().value = "reflect"; tool().dispatchEvent(new app.window.Event("input")); await press("도구 추가");
  await press("저장"); await app.settle(200);
  assert.deepEqual(spaceWrites.at(-1), ["PATCH", { expected_revision: 2, extraction_mode: "concise", mcp_tools: ["recall", "reflect"] }]);
  // the space's own rule handed back: an empty list, not a missing key
  assert.ok(app.$$("#table button").filter((b) => text(b) === "기본값으로").length >= 3, "기본값으로 beside each value this space sets");
  await press("규칙 지우기"); await press("저장"); await app.settle(200);
  assert.deepEqual(spaceWrites.at(-1), ["PATCH", { expected_revision: 2, defense_rules: [] }]);
  // 모두 물려받기 asks, then PUTs only the name and switches
  answers.length = 0; answers.push(true);
  await press("모두 물려받기"); await app.settle(200);
  assert.deepEqual(spaceWrites.at(-1), ["PUT", { expected_revision: 2, display_name: "기본", default_reach: "", extraction_enabled: true, consolidation_schedule: "off", notes: "" }]);
  assert.equal(find("기본 템플릿 가져오기").disabled, true, "a space with saved settings cannot take the template");
});

test("기억 공간: finding settings save as a PATCH; a revision conflict says so, reloads the stored settings and keeps the choice", async () => {
  spaceWrites = []; spaceConflict = false;
  await settings("space"); await app.settle(200);
  const t = () => text(app.$("#table"));
  const sw = (label) => app.$$("#table [aria-label]").find((n) => n.getAttribute("aria-label") === label && n.tagName !== "INPUT");
  const field = (label) => app.$$("#table input").find((n) => n.getAttribute("aria-label") === label);
  assert.match(t(), /켜면 찾을 때마다 모델 사용량\(예산\)을 써요/, "rerank names its budget");
  sw("뜻으로 찾기").click(); await app.settle();
  sw("낱말로 찾기").click(); await app.settle();
  assert.match(notice(), /중 하나는 켜 두세요/, "the last way to find stays on");
  assert.equal(sw("낱말로 찾기").getAttribute("aria-checked"), "true");
  const budget = field("에이전트에 줄 기억 양"); budget.value = "3000"; budget.dispatchEvent(new app.window.Event("change")); await app.settle();
  const tok = field("답 길이 상한"); tok.value = "20"; tok.dispatchEvent(new app.window.Event("change")); await app.settle();
  await press("저장"); await app.settle(200);
  assert.deepEqual(spaceWrites.at(-1), ["PATCH", { expected_revision: 2, lanes: { vector: false }, recall_budget_tokens: 3000 }], "an out-of-range limit never goes out");
  // someone else saved first: the 409 is told plainly, the stored settings are read again and the choice waits for another save
  sw("시간으로 찾기").click(); await app.settle();
  spaceConflict = true; const reads = spaceReads;
  await press("저장"); await app.settle(200);
  spaceConflict = false;
  assert.equal(spaceWrites.at(-1)[1].expected_revision, 2);
  assert.ok(spaceReads > reads, "the stored settings are read again");
  assert.match(text(app.document.body), /다른 곳에서 먼저 바꿔서 새로 불러왔어요\. 고른 값은 그대로 있으니 확인하고 다시 저장해 주세요\./);
  assert.equal(sw("시간으로 찾기").getAttribute("aria-checked"), "false", "the choice stays");
  const refused = spaceWrites.at(-1);
  await press("저장"); await app.settle(200);
  assert.equal(spaceWrites.length, 3); assert.deepEqual(spaceWrites.at(-1), refused, "the same choice goes out again");
  assert.ok(!app.$(".pg-save"), "no unsaved change is left over");
});
