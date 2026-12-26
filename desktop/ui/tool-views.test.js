// MCP·플러그인 (modules/toolViews.mjs): the list, details, switches, sign-in, reconnect and the add-server dialog.
const test = require("node:test");
const assert = require("node:assert/strict");
require("./failure.js"); // the words of a failed request
const { createDocument, house, flush } = require("./testdata/views-dom.js");
const mod = import("./modules/toolViews.mjs");

// Timers run on the next turn so polling, waiting and the 1.5 s auto-close finish inside a test.
let ticks = [];
globalThis.setTimeout = (fn, ms, ...a) => setImmediate(fn, ...a);
globalThis.clearTimeout = (id) => clearImmediate(id);
globalThis.setInterval = (fn) => { ticks.push(fn); return 1; };

const AGENTS = [["claude_code", "Claude Code", "cc"], ["codex", "Codex", "cx"], ["gemini", "Gemini", "gm"], ["kiro", "Kiro", "kr"]];
const NOW = new Date().toISOString();

function tools() {
  return {
    servers: [
      { name: "github", transport: "stdio", target: "npx gh", desc: "깃허브", agents: { claude_code: "on", codex: "off" }, calls: { today: 2, recent: [{ agent: "codex", tool: "list", ok: true, at: NOW }, { agent: "zz", tool: "push", ok: false, at: NOW }] },
        tools: Array.from({ length: 7 }, (_, i) => ({ name: `t${i}`, desc: i ? "" : "첫 도구", risky: i === 3 })) },
      { name: "cloudflare", transport: "http", target: "https://cf", agents: { claude_code: "on", codex: "on" }, login: { codex: "needed", claude_code: "ok" } },
      { name: "broken", transport: "stdio", note: "끊김", agents: { claude_code: "on" } },
      { name: "remote-broken", transport: "http", note: "인증 만료", agents: { codex: "on" } },
      { name: "off", transport: "http", agents: { claude_code: "off" } },
      { name: "arkism", transport: "stdio", agents: {} },
    ],
    plugins: [
      { name: "superpowers", transport: "plugin", version: "1.2", desc: "플러그인", agents: { claude_code: "on" }, contents: [{ kind: "skill", name: "brainstorm" }, { kind: "mcp", name: "db", desc: "디비", risky: true }, { kind: "hook", name: "h" }] },
      { name: "quiet", transport: "plugin", note: "고장", agents: { claude_code: "off" } },
    ],
    requests: [
      { id: "q1", name: "github", kind: "mcp", agent: "claude_code", status: "pending", enabled: true, requested_at: NOW },
      { id: "q2", name: "github", kind: "mcp", agent: "codex", status: "failed", enabled: false, error: "denied", requested_at: NOW },
      { id: "q3", name: "github", kind: "mcp", agent: "codex", status: "odd", enabled: true },
      { id: "q4", name: "new", kind: "mcp_add", status: "done" },
      { id: "q5", name: "cloudflare", kind: "mcp_login", status: "waiting", error: "x" },
      { id: "q6", name: "zz", kind: "mcp", status: "weird", enabled: false },
    ],
    collected_at: NOW,
  };
}

function setup({ handler, data = tools(), tauri = null } = {}) {
  ticks = [];
  const doc = createDocument();
  globalThis.document = doc;
  globalThis.window = { ArkismCatalog: { PRESETS: [{ id: "gh", name: "GitHub", how: "stdio" }, { id: "cf", name: "Cloudflare", how: "http" }] } };
  const h = house(doc);
  for (const id of ["head-actions", "controls", "chips", "stats", "table"]) doc.body.append(Object.assign(h.el("div"), { id }));
  const calls = [], notices = [], log = [], watched = [];
  const state = { token: "t", toolTab: "mcp", toolAgent: "", toolCat: "all", toolStatus: "all", selected: null, scope: { project_id: "p" }, server: "local", data: { tools: data, skills: [], crew: [] } };
  const deps = {
    ...h, state, AGENTS, generation: 1, tauri,
    agentName: (k) => Object.fromEntries(AGENTS.map(([a, n]) => [a, n]))[k] || k,
    agentLogo: (logo, n) => Object.assign(h.el("img", "logo"), { title: n }),
    query: () => "q=1",
    renderStatusCard: () => log.push("status"), render: (x) => log.push(["render", x]), renderDetail: () => log.push("detail"), openDetail: () => log.push("open"),
    notice: (t) => notices.push(t),
    headExtras: (x) => log.push(["head", x]),
    keepFocus: () => { log.push(["keep"]); return () => log.push("restored"); },
    shownAgents: () => AGENTS.slice(0, 3), agentsOff: [],
    filterMenu: (key, groups) => Object.assign(h.el("div", "v4s-filter"), { key, groups }),
    barActions: () => [h.button("설치")],
    matches: () => true,
    detailShell: (t) => { const b = h.el("div", "detail"); b.heading = t; doc.body.append(b); return b; },
    ago: () => "방금", copyButton: (t, label) => { const b = h.el("button", "copy", label || "복사"); b.copyText = t; return b; },
    catalog: {
      presetField: ({ name, how, cmd, url, sync }) => {
        const f = h.el("label", "field", "프리셋");
        const s = h.el("select");
        for (const v of ["", "gh", "cf", "unknown"]) { const o = h.el("option", "", v); o.value = v; s.append(o); }
        s.addEventListener("change", () => { if (s.value === "cf") { name.value = "cloudflare"; how.value = "http"; url.value = "https://cf.example/mcp"; } else { name.value = "github"; how.value = "stdio"; cmd.value = "npx -y 'server gh' \"--flag x\""; } sync(); });
        f.append(s);
        return f;
      },
      watchAdd: (r, n) => watched.push(n),
    },
    request: async (path, opt) => { const body = opt?.body && JSON.parse(opt.body); calls.push([path, body]); return handler ? handler(path, body, state) : { agent_tools: state.data.tools }; },
  };
  return { doc, h, deps, state, calls, notices, log, watched };
}
async function views(o) { const s = setup(o); const { createToolViews } = await mod; s.v = createToolViews(s.deps); return s; }
const until = async (fn, n = 200) => { for (let i = 0; i < n; i++) { const v = fn(); if (v) return v; await new Promise((r) => setImmediate(r)); } throw new Error("never happened"); };
const btn = (root, label) => root.querySelectorAll("button").find((b) => b.textContent.includes(label));
const dialogs = (s) => s.doc.body.children.filter((x) => x.tagName === "DIALOG");

test("loadTools fills defaults, reports a missing host as null, and the minute tick respects context", async () => {
  const s = await views({ handler: () => { if (s.fail) throw new Error("down"); return s.answer; } });
  s.answer = { agent_tools: { servers: [{ name: "a" }] } };
  const t = await s.v.loadTools();
  assert.deepEqual(t.plugins, []);
  assert.equal(t.agents, null);
  s.answer = {};
  assert.deepEqual((await s.v.loadTools()).servers, []);
  const warn = console.warn; console.warn = () => {};
  s.fail = true;
  assert.equal(await s.v.loadTools(), null);
  console.warn = warn;
  assert.equal(s.v.pendingTool(null), false);
  assert.equal(s.v.pendingTool(tools()), true);
  assert.equal(s.v.toolEntries().length, 8);
  s.state.data.tools = null;
  assert.deepEqual(s.v.toolEntries(), []);
  // The minute tick: skipped without a token or while hidden, kept on failure, dropped after a context change.
  const tick = ticks[0];
  s.state.token = ""; await tick(); assert.equal(s.log.length, 0);
  s.state.token = "t"; s.doc.hidden = true; await tick(); assert.equal(s.log.length, 0);
  s.doc.hidden = false;
  console.warn = () => {};
  await tick(); assert.deepEqual(s.log, ["status"]); assert.equal(s.state.data.tools, null);
  console.warn = warn;
  s.fail = false; s.answer = { agent_tools: { servers: [] } };
  await tick(); assert.deepEqual(s.state.data.tools.servers, []);
  s.answer = { agent_tools: { servers: [{ name: "late" }] } };
  const p = tick(); s.deps.generation = 2; await p;
  assert.deepEqual(s.state.data.tools.servers, []);
  // refreshTools reads and redraws.
  await s.v.refreshTools();
  assert.deepEqual(s.state.data.tools.servers, [{ name: "late" }]);
  s.answer = { agent_tools: { servers: [{ name: "old-space" }] } };
  const previous = s.v.refreshTools();
  s.deps.generation++;
  s.state.data.tools = tools();
  const current = s.state.data.tools;
  await previous;
  assert.equal(s.state.data.tools, current);
  s.fail = true;
  await s.v.refreshTools();
  assert.equal(s.state.data.tools, current);
});

test("renderTools: stale warning, agent filter, rows, mini buttons and the plugin tab", async () => {
  const s = await views();
  s.state.data.tools.collected_at = "2020-01-01T00:00:00Z";
  s.v.renderTools();
  assert.match(s.doc.querySelector("#stats .cn-stale").textContent, /지금 켜거나 꺼도 적용되지 않아요/); // the sync stopped long ago
  s.state.data.tools.collected_at = new Date(Date.now() - 10 * 60000).toISOString();
  s.v.renderTools();
  assert.equal(s.doc.querySelector("#stats .cn-stale"), null);
  assert.match(s.notices[0], /5분 넘게 새로 오지 않았어요/);
  assert.equal(s.state.selected, null); // nothing opens until a row is clicked (the detail is a popup)
  const rows = s.doc.querySelectorAll("#table .cn-row");
  assert.equal(rows.length, 6);
  assert.match(rows[0].textContent, /깃허브github · 도구 7개/);
  assert.match(rows[0].textContent, /적용 대기/);
  assert.match(rows[1].textContent, /Codex 로그인 필요/);
  assert.match(rows[3].textContent, /다시 연결/);
  assert.match(rows[5].textContent, /꺼짐/);
  assert.equal(rows[5].querySelector(".cn-quiet").textContent, "에이전트 없음");
  rows[2].click();
  assert.equal(s.state.selected, "tool:broken");
  await rows[4].fire("keydown", { key: "Enter", target: rows[4], preventDefault() {} });
  assert.equal(s.state.selected, "tool:off");
  await rows[4].fire("keydown", { key: "a", target: rows[4] });
  await rows[4].fire("keydown", { key: " ", target: rows[0] });
  assert.equal(s.state.selected, "tool:off");
  // 로그인 mini opens the agent popup straight into sign-in (the row does not open).
  s.deps.request = async () => { throw new Error("no"); };
  btn(rows[1], "로그인").click();
  assert.equal(s.state.selected, "tool:off");
  const pop = dialogs(s).at(-1);
  assert.match(pop.textContent, /Codex · cloudflare/);
  await until(() => /로그인하지 못했어요: no/.test(pop.textContent));
  pop.close();
  // 다시 연결 mini on an http server opens the sign-in popup too.
  btn(rows[3], "다시 연결").click();
  assert.match(dialogs(s).at(-1).textContent, /Codex · remote-broken/);
  dialogs(s).at(-1).close();
  // Agent filter: the host reads every agent's servers, so no agent has a note; an unknown one resets.
  const menu = s.doc.querySelector("#head-actions .v4s-filter");
  assert.equal(menu.key, "mcp");
  assert.deepEqual(menu.groups.map((g) => g.title), ["카테고리", "상태", "에이전트"]);
  assert.deepEqual(menu.groups[2].chips.map((c) => `${c[0]} ${c[1]}`.trim()), ["모든 에이전트", "Claude Code 3", "Codex 2", "Gemini 0"]);
  assert.equal(menu.groups[1].chips.find((c) => c[2])[0], "전체");
  assert.equal(menu.groups[2].zero, true); // one chip per agent, Gemini 0 included
  assert.deepEqual(s.doc.querySelectorAll("#head-actions .btn").map((b) => b.textContent), ["설치"]);
  menu.groups[2].chips[3][3]();
  assert.equal(s.state.toolAgent, "gemini");
  s.v.renderTools();
  assert.equal(s.doc.querySelector("#head-actions .v4s-filter").groups[2].set, true);
  assert.equal(s.doc.querySelector("#chips").textContent, "");
  assert.match(s.doc.querySelector("#table").textContent, /조건에 맞는 항목이 없어요/);
  // A chip counts what picking it shows: the other filters stay on, its own does not.
  const counted = () => s.doc.querySelector("#head-actions .v4s-filter").groups.map((g) => g.chips.filter((c) => c[1] !== "" && c[1]).map((c) => `${c[0]} ${c[1]}`).join(", "));
  s.state.toolAgent = "codex"; s.v.renderTools();
  assert.deepEqual(counted(), ["전체 2, 주소로 연결 2", "로그인 필요 1, 연결 안 됨 1", "Claude Code 3, Codex 2"]);
  s.state.toolStatus = "broken"; s.v.renderTools();
  assert.equal(s.doc.querySelectorAll("#table .cn-row").length, 1);
  assert.deepEqual(counted(), ["전체 1, 주소로 연결 1", "로그인 필요 1, 연결 안 됨 1", "Claude Code 1, Codex 1"]);
  s.state.toolStatus = "all";
  s.state.toolAgent = "kiro"; s.v.renderTools();
  assert.equal(s.state.toolAgent, "");
  // A fresh install: no 0개 tiles, one next step in the list (MCP: add a server; plugins: where they come from).
  const servers = s.state.data.tools.servers, plugins = s.state.data.tools.plugins;
  s.state.data.tools.servers = []; s.v.renderTools();
  assert.equal(s.doc.querySelectorAll("#stats .cn-tile").length, 0);
  assert.match(s.doc.querySelector("#table").textContent, /아직 MCP 서버가 없어요/);
  assert.ok(btn(s.doc.querySelector("#table"), "MCP 서버 추가"));
  s.state.toolTab = "plugin"; s.state.data.tools.plugins = []; s.v.renderTools();
  assert.match(s.doc.querySelector("#table").textContent, /아직 플러그인이 없어요\. 서버의 Claude Code에서 \/plugin/);
  s.state.toolTab = "mcp"; s.state.data.tools.servers = servers; s.state.data.tools.plugins = plugins;
  // Plugin tab.
  s.state.toolTab = "plugin"; s.state.selected = null; s.v.renderTools();
  const prow = s.doc.querySelectorAll("#table .cn-row");
  assert.equal(prow.length, 2);
  assert.equal(s.doc.querySelector("#head-actions .v4s-filter").key, "plugin");
  assert.match(prow[0].textContent, /스킬 1 · MCP 1 · hook 1/);
  assert.equal(s.state.selected, null);
  assert.equal(s.doc.querySelector("#stats").children.length, 0);
  // No report from the host.
  s.state.data.tools = null; s.v.renderTools();
  assert.match(s.doc.querySelector("#table").textContent, /MCP 목록을 불러오지 못했어요/);
  assert.match(s.doc.querySelector("#table").textContent, /서버에서 arkism agents sync가/);
  s.state.mode = "local"; s.v.renderTools();
  assert.match(s.doc.querySelector("#table").textContent, /앱이 1분마다/);
  delete s.state.mode;
  assert.deepEqual(s.doc.querySelectorAll("#head-actions .btn").map((b) => b.textContent), ["arrows-clockwise다시 불러오기", "설치"]);
  s.state.data.tools = tools();
  // Never collected: treated as stale.
  s.state.data.tools.collected_at = ""; s.state.toolTab = "mcp"; s.v.renderTools();
  assert.match(s.notices.at(-1), /5분 넘게/);
});

test("a server is 정상 only after it answered; one that failed says 연결 안 됨 and why", async () => {
  const s = await views();
  const on = { claude_code: "on" }, at = "2026-01-02T03:04:05Z";
  s.deps.request = async () => ({ agent_tools: { collected_at: NOW, servers: [
    { name: "ci", transport: "stdio", target: "ci-mcp", agents: on },
    { name: "works", transport: "stdio", agents: on },
    { name: "older-host", transport: "stdio", agents: on, tools: [{ name: "t" }] },
    { name: "web", transport: "http", target: "https://x.example", agents: { codex: "on" } },
    { name: "asleep", transport: "stdio", agents: { codex: "off" } },
    { name: "sign", transport: "http", agents: on, login: { claude_code: "needed" }, note: "로그인 필요" }],
    server_checks: [{ name: "ci", ok: false, at, reason: "not_found" }, { name: "works", ok: true, at }] } });
  s.state.data.tools = await s.v.loadTools();
  s.v.renderTools();
  const chips = Object.fromEntries(s.doc.querySelector("#head-actions .v4s-filter").groups[1].chips.map((c) => [c[0], c[1]]));
  assert.deepEqual(chips, { "전체": "", "정상": 2, "켜짐": 1, "로그인 필요": 1, "연결 안 됨": 1, "꺼짐": 1 });
  const row = s.doc.querySelectorAll("#table .cn-row")[0];
  assert.match(row.textContent, /연결 안 됨/);
  assert.ok(btn(row, "다시 연결"));
  s.state.toolStatus = "broken"; s.v.renderTools();
  assert.equal(s.doc.querySelectorAll("#table .cn-row").length, 1);
  const detail = (name) => { s.v.toolDetail(s.state.data.tools.servers.find((e) => e.name === name)); return s.doc.querySelectorAll(".detail").at(-1).textContent; };
  const seen = []; s.deps.ago = (t) => { seen.push(t); return "그때"; };
  assert.match(detail("ci"), /MCP 서버 · 연결 안 됨/);
  assert.match(detail("ci"), /‘ci-mcp’ 프로그램을 찾지 못했어요\..*고친 뒤 ‘다시 연결’을 누르면/);
  assert.match(detail("ci"), /마지막 확인그때.*연결되지 않아 도구 목록을 읽지 못했어요/);
  assert.ok(seen.includes(at), "the time of the check, not of the list");
  assert.match(detail("works"), /MCP 서버 · 정상.*이 서버는 도구를 제공하지 않아요/);
  assert.match(detail("older-host"), /MCP 서버 · 정상/);
  assert.match(detail("web"), /MCP 서버 · 켜짐.*마지막 확인확인 안 함/);
  assert.match(detail("asleep"), /MCP 서버 · 꺼짐/);
  assert.match(detail("sign"), /Claude Code 로그인 필요/);
  // every reason has its own sentence, and one this app does not know still says something
  const words = ["not_allowed", "stopped", "refused", "timeout", "unreachable", "newer_reason"].map((reason) => {
    s.v.toolDetail({ name: "x", transport: "stdio", agents: on, note: "연결 안 됨", check: { ok: false, at, reason } });
    return s.doc.querySelectorAll(".detail .cn-callout").at(-1).textContent;
  });
  assert.equal(new Set(words).size, words.length);
  assert.match(words.at(-1), /서버가 답하지 않았어요/);
});

test("server detail: facts, switches, tools with more, calls, history, skills, workflows and disconnect", async () => {
  const s = await views();
  s.state.data.skills = [
    { id: "k1", name: "github-mcp", description: "PR 리뷰" },
    { id: "k2", name: "other", description: "uses github api" },
    { id: "k3", name: "github", status: "deprecated" },
  ];
  s.state.data.crew = [
    { crew: { type: "workflow", handle: "reviewer", graph: { nodes: [{ type: "ai", config: { tools: "github" } }] } } },
    { crew: { type: "workflow", handle: "none", graph: {} } },
    { crew: { type: "expert", handle: "x" } },
  ];
  s.deps.request = async (path, opt) => {
    s.calls.push([path, opt && JSON.parse(opt.body)]);
    if (path === "/v1/skills/resolve") { const ref = JSON.parse(opt.body).refs[0]; if (ref.startsWith("k2")) throw new Error("x"); return { items: [{ bundle: { files: [{ path: "scripts/run.sh" }, { path: "SKILL.md" }] } }] }; }
    return { agent_tools: { requests: [...s.state.data.tools.requests, { id: "n", name: "github", kind: "mcp", agent: "claude_code", status: "done", enabled: false }] } };
  };
  const gh = s.state.data.tools.servers[0];
  s.v.toolDetail(gh);
  const d = s.doc.querySelector(".detail");
  assert.equal(d.heading, "MCP 서버");
  assert.match(d.textContent, /MCP 서버 · 적용 대기/);
  assert.match(d.textContent, /stdio · npx gh/);
  assert.match(d.textContent, /설정 파일~\/\.claude\.json마지막 확인/, "only the file of the agent that has it on");
  const chips = d.querySelectorAll(".cn-chip");
  assert.deepEqual(chips.map((c) => c.textContent), ["Claude Code · 켜는 중", "Codex", "Gemini"]);
  assert.match(d.textContent, /‘확인’ 표시는 바꾸거나 보내는 도구예요 · 1개/);
  assert.equal(d.querySelectorAll(".cn-sec")[2].querySelectorAll(".cn-subrow").length, 5);
  btn(d, "2개 더 보기").click();
  assert.equal(d.querySelectorAll(".cn-sec")[2].querySelectorAll(".cn-subrow").length, 7);
  assert.match(d.textContent, /오늘 2번/);
  assert.match(d.textContent, /성공/);
  assert.match(d.textContent, /\$reviewer/);
  assert.match(d.textContent, /연결된 스킬2개/);
  await until(() => d.querySelectorAll(".cn-sec").some((x) => x.textContent.startsWith("스크립트") && !x.hidden));
  assert.match(d.textContent, /scripts\/run\.sh/);
  assert.match(d.textContent, /스크립트 목록을 불러오지 못했어요/, "k2's failed read says so instead of hiding (#465)");
  assert.match(d.textContent, /최근 요청3건/);
  assert.match(d.textContent, /Codex · 끄기방금 · denied/);
  assert.equal(btn(d, "다시 연결").textContent, "다시 연결");
  // Cached scripts: a second detail asks again only for k2, whose read failed (#465); a server change asks for both.
  const before = s.calls.length;
  s.v.toolDetail(gh); await flush();
  assert.equal(s.calls.length, before + 1);
  s.state.server = "other"; s.v.toolDetail(gh); await flush();
  assert.equal(s.calls.length, before + 3);
  // A context change while a script answer is out drops it.
  s.state.server = "third";
  s.v.toolDetail(gh);
  s.state.server = "fourth";
  await flush();
  // 연결 끊기: cancel, then confirm.
  const foot = btn(d, "연결 끊기");
  foot.click();
  let pop = dialogs(s).at(-1);
  assert.match(pop.textContent, /연결을 끊을까요/);
  btn(pop, "취소").click();
  await flush();
  const n = s.calls.length;
  foot.click();
  pop = dialogs(s).at(-1);
  btn(pop, "연결 끊기").click();
  await until(() => s.notices.some((x) => /github 끄기를 요청했어요/.test(x)));
  assert.deepEqual(s.calls[n][1], { scope: { project_id: "p" }, agent: "claude_code", kind: "mcp", name: "github", enabled: false });
  // A server with no tools, no calls, nothing on, a short name.
  s.v.toolDetail({ name: "ab", transport: "http", agents: {} });
  const bare = s.doc.querySelectorAll(".detail").at(-1);
  assert.match(bare.textContent, /주소로 연결하는 서버는 로그인이 필요해/);
  assert.match(bare.textContent, /오늘은 이 서버의 도구를 부르지 않았어요/);
  assert.match(bare.textContent, /아직 없어요/);
  assert.ok(!btn(bare, "연결 끊기"));
  assert.ok(!/설정 파일/.test(bare.textContent), "no agent's file holds it");
  s.v.toolDetail({ name: "abc", transport: "stdio", agents: { gemini: "on" }, calls: { today: 0 } });
  assert.match(s.doc.querySelectorAll(".detail").at(-1).textContent, /하루에 한 번 도구 목록을/);
});

test("login and broken callouts in the detail, and a plugin's contents, remove and turn-off", async () => {
  const s = await views();
  const [, cf, broken] = s.state.data.tools.servers;
  s.deps.request = async () => { throw new Error("nope"); };
  s.v.toolDetail(cf);
  const d = s.doc.querySelector(".detail");
  assert.match(d.textContent, /Codex 로그인 필요/);
  btn(d, "Codex 로그인").click();
  await until(() => /로그인하지 못했어요/.test(dialogs(s).at(-1).textContent));
  dialogs(s).at(-1).close();
  s.v.toolDetail(broken);
  const b = s.doc.querySelectorAll(".detail")[1];
  assert.match(b.textContent, /끊김/);
  assert.match(b.textContent, /‘다시 연결’을 누르거나/);
  const plugin = tools().plugins[0];
  s.state.data.tools = tools();
  let answer = { agent_tools: { requests: [{ id: "r", kind: "plugin_remove" }] } };
  s.deps.request = async (path, opt) => { s.calls.push([path, JSON.parse(opt.body)]); if (answer instanceof Error) throw answer; return answer; };
  s.v.toolDetail(plugin);
  const p = s.doc.querySelectorAll(".detail")[2];
  assert.equal(p.heading, "플러그인");
  assert.match(p.textContent, /들어 있는 것3개/);
  assert.match(p.textContent, /확인/);
  assert.match(p.textContent, /켜 둔 에이전트1 \/ 3/);
  assert.equal(btn(p, "Codex").disabled, true);
  btn(p, "제거").click();
  btn(dialogs(s).at(-1), "취소").click(); await flush();
  assert.equal(s.calls.length, 0);
  btn(p, "제거").click();
  btn(dialogs(s).at(-1), "제거").click();
  await until(() => s.notices.some((x) => /superpowers 제거를 요청했어요/.test(x)));
  assert.equal(s.calls[0][1].kind, "plugin_remove");
  assert.deepEqual(s.state.data.tools.requests, [{ id: "r", kind: "plugin_remove" }]);
  answer = {};
  btn(p, "제거").click(); btn(dialogs(s).at(-1), "제거").click(); await flush();
  answer = new Error("fail");
  btn(p, "제거").click(); btn(dialogs(s).at(-1), "제거").click();
  await until(() => s.notices.some((x) => x === "요청하지 못했어요 (알 수 없는 문제가 생겼어요)."));
  s.notices.length = 0;
  btn(p, "끄기").click(); btn(dialogs(s).at(-1), "끄기").click();
  await until(() => s.notices.some((x) => x === "요청하지 못했어요 (알 수 없는 문제가 생겼어요)."));
  // A plugin with a note and nothing read yet.
  s.v.toolDetail(tools().plugins[1]);
  const q = s.doc.querySelectorAll(".detail")[3];
  assert.match(q.textContent, /\/plugin 으로 다시 확인/);
  assert.match(q.textContent, /서버가 아직 이 플러그인 폴더를 읽지 않았어요/);
});

test("agent popup switches a server on and off, and polls until the request lands", async () => {
  let polls = 0;
  const s = await views({ handler: (path, body, state) => {
    if (path.startsWith("/v1/agent_tools?")) { polls++; return { agent_tools: { ...state.data.tools, requests: polls > 2 ? [] : state.data.tools.requests } }; }
    return { agent_tools: { requests: [{ id: "x", name: body.name, kind: body.kind, status: "pending", agent: body.agent }] } };
  } });
  const gh = s.state.data.tools.servers[0];
  s.v.toolDetail(gh);
  const d = s.doc.querySelector(".detail");
  btn(d, "Codex").click();
  const pop = dialogs(s).at(-1);
  assert.match(pop.textContent, /지금 Codex에서 꺼져 있어요/);
  assert.ok(!/로그인이 필요할 수 있어요/.test(pop.textContent));
  btn(pop, "켜기").click();
  await until(() => s.notices.some((x) => /Codex에서 github 켜기를 요청했어요/.test(x)));
  await until(() => polls >= 3);
  assert.equal(pop.open, false);
  // On, and an answer without requests keeps the old list.
  s.deps.request = async (path) => (path.startsWith("/v1/agent_tools?") ? { agent_tools: { requests: [] } } : {});
  btn(d, "Claude Code").click();
  const off = dialogs(s).at(-1);
  assert.match(off.textContent, /지금 Claude Code에서 켜져 있어요/);
  btn(off, "끄기").click();
  await until(() => s.notices.some((x) => /github 끄기를 요청했어요/.test(x)));
  // The x closes the popup without doing anything.
  btn(d, "Gemini").click();
  dialogs(s).at(-1).querySelector(".icon-btn").click();
  assert.equal(dialogs(s).filter((x) => x.open).length, 0);
});

function loginHandler(s, { ready = "waiting", end = "done", mine = true, error } = {}) {
  let step = 0;
  return async (path, opt) => {
    const body = opt?.body && JSON.parse(opt.body);
    s.calls.push([path, body]);
    if (path === "/v1/agent_tools/requests") return { agent_tools: { requests: mine ? [{ id: "L1", kind: "mcp_login", agent: body.agent, name: body.name, status: "pending" }] : [] } };
    if (path.endsWith("/login")) { step = 2; return {}; }
    if (path.startsWith("/v1/agent_tools?")) {
      step++;
      if (step === 1) return { agent_tools: { requests: [{ id: "L1", status: "pending" }] } };
      if (step === 2) return { agent_tools: { requests: [{ id: "L1", status: ready, auth_url: "https://auth", error }] } };
      return { agent_tools: { requests: [{ id: "L1", status: end, error }] } };
    }
    return {};
  };
}

test("sign-in through the desktop app: waits for the server, opens the page, replays the callback", async () => {
  const invoked = [];
  let shown = "";
  const s = await views({ tauri: { invoke: async (cmd, a) => { invoked.push([cmd, a]); shown = dialogs(s).at(-1).textContent; if (s.tauriError) throw s.tauriError; return "/cb?code=1"; } } });
  const cf = s.state.data.tools.servers[1];
  s.deps.request = loginHandler(s);
  s.v.toolDetail(cf);
  const d = s.doc.querySelector(".detail");
  btn(d, "Codex 로그인").click();
  const pop = dialogs(s).at(-1);
  await until(() => /Codex에 로그인했어요/.test(pop.textContent));
  assert.match(shown, /브라우저에 auth 로그인 창을 열었어요/); // names the site while the browser is open
  assert.deepEqual(invoked, [["mcp_login", { authUrl: "https://auth" }]]);
  assert.deepEqual(s.calls.find((c) => c[0].endsWith("/login"))[1], { scope: { project_id: "p" }, callback: "/cb?code=1" });
  await until(() => !pop.open);
  // 다시 로그인 on an agent already signed in; a second click while busy does nothing.
  for (const [err, re] of [["port_busy", /받을 칸이 이미 쓰이고/], ["timeout", /10분 안에 로그인하지 않았어요/], ["other", /other/]]) {
    s.tauriError = err;
    s.deps.request = loginHandler(s);
    btn(d, "Claude Code").click();
    const p2 = dialogs(s).at(-1);
    const lg = btn(p2, "다시 로그인");
    lg.click(); lg.disabled = false; lg.click();
    await until(() => re.test(p2.textContent));
    p2.close();
  }
  s.tauriError = null;
  for (const [opts, re] of [[{ mine: false }, /요청을 찾지 못했어요/], [{ ready: "failed", error: "no browser" }, /no browser/], [{ ready: "failed" }, /로그인 창을 열지 못했어요/], [{ end: "failed", error: "denied" }, /denied/], [{ end: "failed" }, /실패/]]) {
    s.deps.request = loginHandler(s, opts);
    btn(d, "Claude Code").click();
    const p3 = dialogs(s).at(-1);
    btn(p3, "다시 로그인").click();
    await until(() => re.test(p3.textContent));
    p3.close();
  }
});

test("sign-in in a plain browser takes the pasted address; closing the popup or a slow server gives up", async () => {
  const s = await views();
  const cf = s.state.data.tools.servers[1];
  s.deps.request = loginHandler(s);
  s.v.toolDetail(cf);
  const d = s.doc.querySelector(".detail");
  btn(d, "Codex 로그인").click();
  const pop = dialogs(s).at(-1);
  const box = await until(() => pop.querySelector(".apply-paste"));
  assert.equal(box.querySelector("a").href, "https://auth");
  assert.match(pop.textContent, /auth 로그인 창을 열고 허용한 뒤/);
  const input = box.querySelector("input");
  input.value = "https://evil.test/cb";
  btn(box, "확인").click();
  assert.match(pop.textContent, /http:\/\/localhost: 로 시작하는 주소/);
  input.value = "not a url";
  btn(box, "확인").click();
  input.value = " http://localhost:1234/callback?code=9 ";
  btn(box, "확인").click();
  await until(() => /Codex에 로그인했어요/.test(pop.textContent));
  assert.equal(s.calls.find((c) => c[0].endsWith("/login"))[1].callback, "/callback?code=9");
  // Closing the window while it waits for the pasted address.
  s.deps.request = loginHandler(s);
  btn(d, "Codex 로그인").click();
  const p2 = dialogs(s).at(-1);
  await until(() => p2.querySelector(".apply-paste"));
  p2.close();
  await flush();
  // The server never answers: the wait gives up.
  const realNow = Date.now;
  let now = realNow();
  Date.now = () => (now += 30000);
  s.deps.request = async (path) => (path === "/v1/agent_tools/requests" ? { agent_tools: { requests: [{ id: "L9", kind: "mcp_login", agent: "codex", name: "cloudflare" }] } } : { agent_tools: { requests: [] } });
  btn(d, "Codex 로그인").click();
  const p3 = dialogs(s).at(-1);
  try { await until(() => /서버가 답하지 않아요/.test(p3.textContent)); } finally { Date.now = realNow; }
});

test("reconnect a program server: one request per agent, sent together, that the host finishes on its own", async () => {
  const s = await views();
  const broken = { name: "broken", transport: "stdio", note: "연결 안 됨", check: { ok: false, at: NOW, reason: "stopped" }, agents: { claude_code: "on", codex: "on", kiro: "on" } };
  let fail = "", missing = false, still = false, old = false, waiting = 0;
  s.deps.request = async (path, opt) => {
    const body = opt?.body && JSON.parse(opt.body);
    if (body) {
      s.calls.push(body);
      if (old) throw Object.assign(new Error("값이 올바르지 않아요"), { status: 400 });
      return { agent_tools: missing ? {} : { requests: [{ id: body.agent, kind: "mcp_restart", agent: body.agent, name: body.name, status: "pending", enabled: true }] } };
    }
    s.calls.push("read");
    const status = waiting-- > 0 ? "pending" : "done";
    return { agent_tools: { servers: [{ name: "broken", transport: "stdio", agents: broken.agents }], server_checks: [{ name: "broken", ok: !still, at: NOW, ...(still ? { reason: "stopped" } : {}) }],
      requests: [{ id: "claude_code", status }, { id: "codex", status: fail ? "failed" : status, error: fail }] } };
  };
  const press = () => {
    s.v.toolDetail(broken);
    btn(s.doc.querySelectorAll(".detail").at(-1).querySelector(".cn-callout"), "다시 연결").click();
    const pop = dialogs(s).at(-1), go = btn(pop.querySelector(".dialog-foot"), "다시 연결");
    go.click(); go.disabled = false; go.click(); // a second press while it runs does nothing
    return pop;
  };
  waiting = 2;
  const pop = press();
  assert.match(pop.textContent, /Claude Code·Codex 설정에서 broken 항목을 뺐다가/);
  assert.match(pop.textContent, /창을 닫아도 서버가 끝까지 해요/);
  await until(() => /다시 연결했어요/.test(pop.textContent));
  assert.deepEqual(s.calls.filter((c) => c !== "read").map((c) => [c.agent, c.kind, c.enabled]), [["claude_code", "mcp_restart", true], ["codex", "mcp_restart", true]]);
  assert.deepEqual(s.calls.slice(0, 2).filter((c) => c === "read"), [], "every agent is asked before the app waits for the first one");
  await until(() => !pop.open);
  still = true;
  const p2 = press();
  await until(() => /다시 넣었지만 아직 연결되지 않아요\. 켜자마자 꺼졌어요/.test(p2.textContent));
  assert.equal(p2.open, true);
  still = false;
  for (const [f, m, o, re] of [["bad", false, false, /다시 연결하지 못했어요: Codex: bad/], ["", true, false, /요청을 찾지 못했어요/], ["", false, true, /서버를 새 버전으로 올려 주세요/]]) {
    fail = f; missing = m; old = o;
    const p = press();
    await until(() => re.test(p.textContent));
  }
  // A healthy program server shows 다시 연결 among the buttons too.
  s.v.toolDetail({ name: "fine", transport: "stdio", agents: { codex: "on" } });
  btn(s.doc.querySelectorAll(".detail").at(-1).querySelector(".cn-btns"), "다시 연결").click();
  assert.match(dialogs(s).at(-1).textContent, /다시 연결 · fine/);
  // While it waits, the list, the agent and the history say so.
  s.state.data.tools = { ...tools(), servers: [broken], requests: [{ id: "r1", name: "broken", kind: "mcp_restart", agent: "codex", status: "pending", enabled: true, requested_at: NOW }] };
  s.v.toolDetail(broken);
  const d = s.doc.querySelectorAll(".detail").at(-1);
  assert.match(d.textContent, /MCP 서버 · 적용 대기/);
  assert.equal(btn(d, "Codex").textContent, "Codex · 다시 연결 중");
  assert.match(d.textContent, /최근 요청1건Codex · 다시 연결방금적용 대기/);
});

test("add server: presets, method switch, agent picks, validation, sends per agent and its errors", async () => {
  const s = await views();
  let fail = null;
  s.deps.request = async (path, opt) => { const body = JSON.parse(opt.body); s.calls.push([path, body]); if (fail) throw new Error(fail); return { agent_tools: s.answerEmpty ? {} : { requests: [{ id: "a", kind: "mcp_add", name: body.name, status: "pending" }] } }; };
  s.v.openAddServer();
  const dlg = dialogs(s).at(-1);
  assert.equal(dlg.open, true);
  assert.match(dlg.textContent, /최근 요청5건/);
  assert.match(dlg.textContent, /cloudflare · 로그인방금 · x로그인 대기/);
  assert.match(dlg.textContent, /zz · 끄기방금weird/);
  const inputs = dlg.querySelectorAll("input");
  const [name, cmd, url] = [inputs[0], inputs.find((i) => i.placeholder.startsWith("npx")), inputs.find((i) => i.placeholder.startsWith("https"))];
  const form = dlg.querySelector("form");
  const submit = () => form.fire("submit", { submitter: { value: "ok" }, preventDefault() {} });
  // Bad name → notice, nothing sent.
  name.value = "bad name!";
  await submit();
  assert.match(s.notices.at(-1), /이름, 프로그램이나 https 주소/);
  await form.fire("submit", { submitter: { value: "cancel" } });
  // Preset chips fill the form; http needs https.
  const presets = dlg.querySelectorAll(".mcp-preset");
  assert.deepEqual(presets.map((p) => p.textContent), ["GitHub프로그램", "Cloudflare주소", "unknown프로그램"]);
  presets[1].click();
  assert.ok(presets[1].classList.contains("on"));
  assert.equal(url.closest("label").hidden, false);
  assert.equal(cmd.closest("label").hidden, true);
  url.value = "http://plain";
  await submit();
  assert.equal(s.calls.length, 0);
  // Method pills, then agents: none picked is refused.
  const how = dlg.querySelectorAll(".mcp-how button");
  how[0].click();
  assert.ok(how[0].classList.contains("active"));
  presets[0].click();
  const sws = dlg.querySelectorAll(".mcp-agent .switch");
  assert.equal(sws.length, 3);
  assert.deepEqual(sws.map((x) => x.getAttribute("aria-checked")), ["true", "true", "true"]); // every agent starts picked
  sws[0].click(); sws[1].click(); sws[2].click();
  assert.equal(sws[0].getAttribute("aria-checked"), "false");
  await submit();
  assert.equal(s.calls.length, 0);
  sws[0].click(); sws[2].click();
  await submit();
  assert.deepEqual(s.calls.map((c) => [c[1].agent, c[1].command]), [["claude_code", ["npx", "-y", "server gh", "--flag x"]], ["gemini", ["npx", "-y", "server gh", "--flag x"]]]);
  assert.equal(dlg.open, false);
  assert.deepEqual(s.watched, ["github"]);
  assert.match(s.notices.at(-1), /github 추가를 요청했어요/);
  // http add, an answer without requests, then the two errors.
  s.answerEmpty = true;
  s.v.openAddServer();
  const d2 = dialogs(s).at(-1);
  // The address is the default field; an empty name comes from the address.
  assert.equal(d2.querySelectorAll("input").find((i) => i.placeholder.startsWith("https")).closest("label").hidden, false);
  d2.querySelectorAll("input").find((i) => i.placeholder.startsWith("https")).value = "https://mcp.notes.example.com/mcp";
  await d2.querySelector("form").fire("submit", { submitter: { value: "ok" }, preventDefault() {} });
  assert.equal(s.calls.at(-1)[1].name, "example");
  s.v.openAddServer();
  const d4 = dialogs(s).at(-1);
  d4.querySelectorAll(".mcp-preset")[1].click();
  await d4.querySelector("form").fire("submit", { submitter: { value: "ok" }, preventDefault() {} });
  assert.equal(s.calls.at(-1)[1].url, "https://cf.example/mcp");
  // A key: a bearer header by default, the name the server asks for otherwise, an environment variable for a program.
  const withKey = async (fill) => { s.v.openAddServer(); const d = dialogs(s).at(-1); const by = (p) => d.querySelectorAll("input").find((i) => i.placeholder === p || i.type === p); fill(d, by); await d.querySelector("form").fire("submit", { submitter: { value: "ok" }, preventDefault() {} }); return [s.calls.at(-1)[1].secrets, d]; };
  const address = (by) => { by("https://mcp.example.com/mcp").value = "https://mcp.notes.example.com/mcp"; };
  let [sent, kd] = await withKey((d, by) => { address(by); by("password").value = " k-1 "; });
  assert.deepEqual(sent, [{ name: "Authorization", value: "Bearer k-1" }]);
  assert.equal(kd.open, false, "sent, and the window is gone with the key");
  [sent] = await withKey((d, by) => { address(by); by("password").value = "Basic abc"; });
  assert.deepEqual(sent, [{ name: "Authorization", value: "Basic abc" }]);
  [sent] = await withKey((d, by) => { address(by); by("password").value = "k-2"; by("Authorization").value = "X-API-Key"; });
  assert.deepEqual(sent, [{ name: "X-API-Key", value: "k-2" }]);
  [sent] = await withKey((d, by) => { address(by); });
  assert.equal(sent, undefined, "no key, no secrets field");
  const before = s.calls.length;
  await withKey((d, by) => { d.querySelectorAll(".mcp-preset")[0].click(); by("password").value = "k-3"; });
  assert.equal(s.calls.length, before, "a program's key needs its variable");
  assert.match(s.notices.at(-1), /환경 변수 이름을 넣어/);
  [sent] = await withKey((d, by) => { d.querySelectorAll(".mcp-preset")[0].click(); by("password").value = "k-3"; by("GITHUB_TOKEN").value = "GH_TOKEN"; });
  assert.deepEqual(sent, [{ name: "GH_TOKEN", value: "k-3" }]);
  // Only the agents the host found start picked.
  s.state.data.tools.agents = [{ id: "codex", found: true }, { id: "gemini", found: false }];
  s.v.openAddServer();
  assert.deepEqual(dialogs(s).at(-1).querySelectorAll(".mcp-agent .switch").map((x) => x.getAttribute("aria-checked")), ["false", "true", "false"]);
  s.state.data.tools.agents = [{ id: "codex", found: false }]; // reported, none found: none picked
  s.v.openAddServer();
  assert.deepEqual(dialogs(s).at(-1).querySelectorAll(".mcp-agent .switch").map((x) => x.getAttribute("aria-checked")), ["false", "false", "false"]);
  delete s.state.data.tools.agents;
  for (const [f, re] of [["secret_detected", /키나 토큰처럼 보이는 값/], ["boom", /요청하지 못했어요 \(알 수 없는 문제가 생겼어요\)/]]) {
    fail = f;
    s.v.openAddServer();
    const d3 = dialogs(s).at(-1);
    d3.querySelectorAll(".mcp-preset")[0].click();
    await d3.querySelector("form").fire("submit", { submitter: { value: "ok" }, preventDefault() {} });
    assert.match(s.notices.at(-1), re);
    assert.equal(btn(d3, "추가 요청").disabled, false);
  }
  // No requests sent yet.
  s.state.data.tools.requests = [];
  s.v.openAddServer();
  assert.match(dialogs(s).at(-1).textContent, /아직 보낸 요청이 없어요/);
  s.state.data.tools = null;
  s.v.openAddServer();
  dialogs(s).at(-1).close();
});

test("the requests in the add window: the app's words are translated, a server's name is not", async () => {
  const s = await views();
  s.deps.raw = (n) => { n.setAttribute("data-no-i18n", ""); return n; };
  const ask = (kind, more) => ({ id: kind, name: "로그인", kind, agent: "codex", status: "done", enabled: true, requested_at: NOW, ...more });
  s.state.data.tools.requests = [ask("skill_install"), ask("mcp_add"), ask("mcp", { enabled: false }), ask("mcp_login"), ask("mcp_restart"), ask("mcp_remove", { agent: "shared", status: "failed", error: "why" })];
  s.v.openAddServer();
  const rows = dialogs(s).at(-1).querySelectorAll(".mcp-side .cn-subrow");
  assert.deepEqual(rows.map((r) => r.textContent), ["로그인 · 목록에서 지우기방금 · why실패", "로그인 · 다시 연결Codex · 방금적용됨", "로그인 · 로그인Codex · 방금적용됨", "로그인 · 끄기Codex · 방금적용됨", "로그인 · 추가Codex · 방금적용됨"]);
  for (const r of rows) assert.deepEqual(r.querySelectorAll("[data-no-i18n]").map((n) => n.textContent), ["로그인"]);
});

test("a new server is asked for only at the agents in use", async () => {
  const s = await views();
  s.deps.shownAgents = () => [AGENTS[0], AGENTS[3]]; // Codex and Gemini are not installed; nothing can be added to Kiro
  s.v.openAddServer();
  const dlg = dialogs(s).at(-1);
  assert.deepEqual(dlg.querySelectorAll(".mcp-agent .switch").map((x) => x.getAttribute("aria-label")), ["Claude Code"]);
  dlg.querySelectorAll("input").find((i) => i.placeholder.startsWith("https")).value = "https://mcp.example.com/mcp";
  await dlg.querySelector("form").fire("submit", { submitter: { value: "ok" }, preventDefault() {} });
  assert.deepEqual(s.calls.filter((c) => c[1]).map((c) => c[1].agent), ["claude_code"]);
});

test("a typed key goes into its request and is kept nowhere", async () => {
  const s = await views(), secret = "typed-key-1";
  const open = () => {
    s.v.openAddServer();
    const d = dialogs(s).at(-1), by = (p) => d.querySelectorAll("input").find((i) => i.placeholder === p || i.type === p);
    return { d, key: () => by("password").value, fill: () => { by("https://mcp.example.com/mcp").value = "https://mcp.notes.example.com/mcp"; by("password").value = secret; },
      send: () => d.querySelector("form").fire("submit", { submitter: { value: "ok" }, preventDefault() {} }) };
  };
  const nowhere = () => {
    assert.ok(!JSON.stringify(s.state).includes(secret), "not in the page's state");
    assert.ok(!JSON.stringify([s.notices, s.log, s.watched]).includes(secret), "not in a notice or a redraw");
    const again = open(); assert.equal(again.key(), "", "the window opened again starts empty"); again.d.close();
  };
  const left = open(); left.fill(); left.d.close(); nowhere();
  const refused = open(); refused.fill();
  const real = s.deps.request; s.deps.request = async () => { throw new Error("invalid_request"); };
  await refused.send();
  assert.equal(refused.d.open, true); assert.equal(refused.key(), secret, "a refused request leaves the form as it was");
  assert.match(s.notices.at(-1), /키 이름이나 값을 확인해 주세요/);
  s.deps.request = real; refused.d.close(); nowhere();
  const sent = open(); sent.fill(); await sent.send();
  assert.deepEqual(s.calls.filter(([, b]) => b).at(-1)[1].secrets, [{ name: "Authorization", value: `Bearer ${secret}` }]);
  nowhere();
});

test("an address without a word of its own still gives a name an agent takes", async () => {
  const s = await views();
  s.state.data.tools.requests = [];
  for (const [url, name] of [["https://127.0.0.1:9/mcp", "127-0-0-1"], ["https://[2001:db8::1]/mcp", "2001-db8-1"], ["https://localhost:3000/mcp", "localhost"], ["https://mcp.example.com/mcp", "example"],
    ["https://mcp.example.co.kr/", "example"], ["https://api.go.dev/mcp", "go"], ["https://x.ai", "x"]]) {
    s.v.openAddServer();
    const dlg = dialogs(s).at(-1);
    dlg.querySelectorAll("input").find((i) => i.placeholder.startsWith("https")).value = url;
    await dlg.querySelector("form").fire("submit", { submitter: { value: "ok" }, preventDefault() {} });
    assert.equal(s.calls.at(-1)[1].name, name, url);
  }
});

// Switched off everywhere, a server used to stay in the list for good.
test("a server that is off everywhere can be taken off the list, asked once more inside the card", async () => {
  const s = await views();
  const off = { name: "typo", transport: "http", target: "https://typo.example", agents: { claude_code: "off", codex: "off" } };
  let fail = null;
  s.deps.request = async (path, opt) => { if (fail) throw fail; const body = JSON.parse(opt.body); s.calls.push(body); return { agent_tools: { requests: [{ id: "r1", status: "pending", requested_at: NOW, ...body }] } }; };
  const open = (e) => { s.v.toolDetail(e); return s.doc.querySelectorAll(".detail").at(-1); };
  assert.ok(!btn(open({ ...off, agents: { codex: "on" } }), "목록에서 지우기"), "on somewhere: only 연결 끊기");
  for (const name of ["arkism", "skill-router"]) assert.ok(!btn(open({ ...off, name }), "목록에서 지우기"), "Arkism's own server stays, under both of its names");
  const d = open(off);
  btn(d, "목록에서 지우기").click();
  assert.match(d.textContent, /목록에서 지울까요\? 보관해 둔 설정도 함께 지워요\./);
  assert.equal(dialogs(s).length, 0, "no window on top of the card");
  btn(d, "취소").click();
  assert.ok(!/지울까요/.test(d.textContent));
  assert.equal(s.calls.length, 0);
  btn(d, "목록에서 지우기").click();
  assert.match(open(off).textContent, /지울까요/, "the question stays when the card is drawn again");
  const yes = () => d.querySelectorAll("button").find((b) => b.textContent === "목록에서 지우기" && b.closest(".cn-callout"));
  fail = Object.assign(new Error("invalid"), { status: 400 });
  yes().click();
  await until(() => s.notices.some((x) => /새 버전으로 올려 주세요/.test(x)));
  assert.equal(yes().disabled, false);
  fail = null;
  yes().click();
  await until(() => s.notices.some((x) => /typo 제거를 요청했어요/.test(x)));
  assert.deepEqual(s.calls, [{ scope: { project_id: "p" }, agent: "shared", kind: "mcp_remove", name: "typo", enabled: false }]);
  const after = open(off);
  assert.match(after.textContent, /MCP 서버 · 적용 대기/);
  assert.match(after.textContent, /최근 요청1건목록에서 지우기방금적용 대기/);
  assert.equal(after.querySelectorAll("button").filter((b) => /지우기/.test(b.textContent)).length, 0);
});

test("confirmPop resolves from the dialog's answer", async () => {
  const s = await views();
  const yes = s.v.confirmPop("제목", "본문", "확인");
  btn(dialogs(s).at(-1), "확인").click();
  assert.equal(await yes, true);
  const no = s.v.confirmPop("제목", "본문", "확인");
  dialogs(s).at(-1).close();
  assert.equal(await no, false);
});

test("what only an unused agent holds is left out, and its note leaves a shared entry", async () => {
  const s = await views();
  s.deps.agentsOff = ["gemini"];
  s.deps.request = async () => ({ agent_tools: { agents: [{ id: "claude_code", found: true }, { id: "codex", found: false }],
    plugins: [{ name: "only-codex", transport: "plugin", agents: { codex: "on" }, note: "Codex 목록을 갱신하지 못해 마지막 확인 상태를 표시해요." }, { name: "only-gemini", transport: "plugin", agents: { gemini: "off" } }, { name: "no-agent", transport: "plugin" }],
    servers: [{ name: "shared", agents: { claude_code: "on", codex: "on" }, login: { codex: "needed" }, note: "Codex 목록을 갱신하지 못해 마지막 확인 상태를 표시해요." }, { name: "broken", agents: { claude_code: "on" }, note: "연결 실패" }] } });
  const t = await s.v.loadTools();
  assert.deepEqual(t.plugins.map((p) => p.name), ["no-agent"]);
  assert.deepEqual(t.servers.map((e) => [e.name, e.agents, e.note]), [["shared", { claude_code: "on" }, ""], ["broken", { claude_code: "on" }, "연결 실패"]]);
  assert.deepEqual(t.servers[0].login, {});
});

test("a server that only a hidden agent has on does not look off", async () => {
  const s = await views();
  s.deps.agentsOff = ["codex"]; s.deps.shownAgents = () => s.deps.AGENTS.filter(([k]) => k !== "codex").slice(0, 2);
  s.deps.request = async () => ({ agent_tools: { servers: [{ name: "wake", transport: "stdio", agents: { claude_code: "off", codex: "on" } }, { name: "both", transport: "stdio", agents: { claude_code: "on", codex: "on" } }] } });
  const [wake, both] = (await s.v.loadTools()).servers;
  assert.deepEqual([wake.agents, both.agents], [{ claude_code: "off", codex: "on" }, { claude_code: "on" }]);
  s.v.toolDetail(wake);
  const d = s.doc.querySelectorAll(".detail").at(-1);
  assert.doesNotMatch(d.textContent, /꺼짐/);
  assert.ok(!btn(d, "목록에서 지우기"));
  assert.ok(btn(d, "연결 끊기"));
  assert.ok(d.querySelectorAll(".cn-chip.on").some((x) => /Codex/.test(x.textContent)), "the agent that has it can be picked");
});
