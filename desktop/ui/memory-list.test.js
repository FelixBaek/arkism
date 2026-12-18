// Run with: node --test desktop/ui/*.test.js
// Memory list (modules/memoryList.mjs), candidate groups (candidateGroups.mjs) and focus retention (listFocus.mjs).
const test = require("node:test");
const assert = require("node:assert/strict");
require("./keep.js"); // the shared stale-reply and redraw guards the screens use
const dom = require("./testdata/fake-dom.cjs");

const DAY = 86400000;
const old = new Date(Date.now() - 40 * DAY).toISOString();
const now = new Date().toISOString();

function setup(overrides = {}) {
  const { document } = dom.install();
  require("./memory-evaluation.js");
  require("./memory-management.js");
  const h = dom.helpers(document);
  const main = h.el("div", "main"), head = h.el("div", "page-head");
  main.append(head);
  for (const id of ["controls", "chips", "stats", "table"]) { const n = h.el("div"); n.id = id; main.append(n); }
  const search = h.el("input"); search.id = "search"; search.value = "";
  document.body.append(main, search);
  const calls = [], notices = [], gone = [], log = [];
  const snaps = {};
  const snap = (name) => (snaps[name] ||= { items: [], ready: true, total: undefined, facets: {}, error: null, loading: false, cursor: "" });
  const state = { data: { candidates: [], memories: [], conflicted: [], maintenance: null }, usageDone: true, view: "memories", selected: null, caps: { actions: { review_decide: true } }, scope: { workspace_id: "w" } };
  const panel = (name) => ({ draw: () => log.push(`draw:${name}`) });
  const deps = {
    state, $: h.$, el: h.el, icon: h.icon, button: h.button, raw: h.raw, DAY,
    memory: { memTab: "active", repo: "", sort: "recent", kind: "all", query: "" },
    generation: 1,
    approvalUnproven: (m) => !!m.unproven, idle: (m) => !!m.idle,
    digests: { mergeCount: () => 0, notesCount: () => 0, title: () => "주제 3개", draw: () => log.push("digests"), drawMerge: () => log.push("merge"), drawNotes: () => log.push("notes") },
    relations: panel("relations"), traits: panel("traits"), reflections: panel("reflections"), memoryTime: panel("past"), originals: panel("originals"),
    insight: { ask: panel("ask"), search: panel("search"), rules: panel("rules"), entities: panel("entities") },
    catalogQuery: { snapshot: snap, ensure: (n) => log.push(`ensure:${n}`), more: async (n) => log.push(`more:${n}`), refreshVisible: async () => log.push("refreshVisible") },
    memUse: () => null, memoryCount: () => 7,
    go: (...a) => gone.push(a),
    reviewOverdue: (m) => !!m.overdue, standing: (m) => !!m.standing,
    memStat: () => null, usageOf: () => null, overlapReview: (m) => !!m.often,
    segment: (opts, value, pick) => { const s = h.el("div", "segment"); for (const [k, l] of opts) s.append(h.button(l, k === value ? "on" : "", null, () => pick(k))); return s; },
    inject: { button: () => h.button("주입", "") },
    KINDS: { user: 1, project: 1 }, kindLabel: (k) => ({ user: "사용자", project: "프로젝트" }[k] || "기억"),
    row: (id, tpl, cells, onClick) => { const r = h.el("div", "row"); r.dataset.id = id; r.append(...cells); r.addEventListener("click", onClick); return r; },
    originOf: () => "Codex", ago: () => "방금", shortDate: (v) => String(v).slice(0, 10), memRepo: (m) => m.repo || "", renderDetail: () => log.push("renderDetail"),
    virtualList: { mount: ({ container, items, row }) => container.replaceChildren(...items.map(row)) },
    render: (reset) => log.push(`render:${reset}`), markSelected: () => log.push("mark"), openDetail: () => log.push("open"),
    riskLabel: () => "위험 낮음", withAgent: () => "Claude", savedHow: () => "자동", waitReason: (c) => c.warn ? ["이유 — 자세히", true] : ["대기", false],
    request: async (path, opts) => { calls.push([path, opts]); return (deps.reply || (() => ({})))(path, opts); },
    query: () => "w=w",
    notice: (m) => notices.push(m), failNotice: (e, a, b) => notices.push(b), stateNotice: (k, _, o) => notices.push(o.text),
    collectionPaging: { read: async (n) => state.data[n] },
    memoryPages: { refresh: async () => state.data.memories }, memoryKey: () => "k",
    loadMaintenance: async () => "maint", memoryResults: { reset: () => log.push("resetResults") },
    hydrateMaintenance: () => log.push("hydrate"), loadMemoryTotals: () => log.push("totals"),
    // app.js listCount/idleCount: every row is loaded here, so a count is the rows' length
    listCount: (name) => { const n = state.data[name].length; return { state: "loaded", n, min: n, text: String(n) }; },
    idleCount: () => { const n = state.usageDone ? state.data.memories.filter(deps.idle).length : null; return { state: n === null ? "loading" : "loaded", n, min: n ?? 0, text: n === null ? "…" : String(n) }; },
    partialMemories: () => false,
    ...overrides
  };
  return { document, h, deps, state, snaps, snap, calls, notices, gone, log };
}

async function list(env) {
  const { createMemoryList } = await import("./modules/memoryList.mjs");
  return createMemoryList(env.deps);
}

test("memTitle names each tab and counts from the catalog or local data", async () => {
  const env = setup(); const api = await list(env);
  env.state.data.candidates = [{ id: "c" }]; env.state.data.conflicted = [{ id: "x" }, { id: "y" }];
  env.state.data.memories = [{ id: "a", unproven: true, idle: true }];
  assert.deepEqual(api.memTitle(), ["기억", "AI가 답할 때 참고하는 내용이에요.", ""]); // no count by the title: the open kind tab has it
  env.deps.memUse = () => ({ injections: 4, used: 1 }); env.snap("memories").total = 12;
  assert.match(api.memTitle()[1], /25%/); assert.equal(api.memTitle()[2], "");
  env.deps.memory.memTab = "candidate";
  assert.equal(api.memTitle()[2], "4개", "the check title counts everything waiting (the sub-tabs count their own), not every memory");
  assert.deepEqual(api.checkTotal(), { sum: 4, text: "4" }); // 1 candidate + 2 conflicted + 1 idle; provenance not counted
  env.snap("candidates").total = 9; assert.equal(api.memTitle()[2], `${api.checkTotal().text}개`);
  env.deps.memory.memTab = "conflicted"; assert.equal(api.memTitle()[2], `${api.checkTotal().text}개`);
  env.deps.memory.memTab = "provenance"; assert.equal(api.memTitle()[0], "승인 기록");
  env.deps.memory.memTab = "digests"; assert.deepEqual(api.memTitle()[2], "주제 3개");
  env.deps.memory.memTab = "traits"; assert.equal(api.memTitle()[0], "사용자 특성");
  // a 모아보기 panel draws its own tab strip, so its title (the tab name) is hidden; pages without that strip keep theirs
  assert.equal(api.titleIsTab(), true);
  for (const tab of ["past", "relations", "entities"]) { env.deps.memory.memTab = tab; assert.equal(api.titleIsTab(), true, tab); }
  for (const tab of ["active", "candidate", "provenance", "removed", "digests"]) { env.deps.memory.memTab = tab; assert.equal(api.titleIsTab(), false, tab); }
  env.deps.memory.memTab = "traits";
  env.state.usageDone = false; env.snap("memories").total = undefined; env.snap("candidates").total = undefined;
  assert.equal(api.checkTotal().text, "3+"); // idle use counts still loading: at least the 3 known, not exactly 3 (#465)
  env.state.usageDone = true; env.deps.digests.mergeCount = () => false; // the merge proposal read failed (#465)
  assert.equal(api.checkTotal().text, "4+", "a failed merge count makes the total open-ended, not +0");
});

test("the main list draws filters, chips, badges, paging and empty state", async () => {
  const env = setup(); const api = await list(env);
  const { deps, state, h } = env;
  state.data.candidates = [{ id: "c1" }]; state.data.conflicted = [];
  deps.digests.mergeCount = () => 2;
  const fresh = { created_at: now }, stale = { created_at: old };
  const items = [
    { id: "m1", text: "a", kind: "user", overdue: true, ...stale },
    { id: "m2", text: "b", standing: true, ...stale },
    { id: "m3", text: "c", idle: true, ...stale },
    { id: "m4", text: "d", stat: { injected: 3, used: 2 }, ...stale },
    { id: "m5", text: "e", stat: { injected: 0 }, ...fresh },
    { id: "m6", text: "f", stat: { injected: 0 }, ...stale },
    { id: "m7", text: "g", ...stale },
    { id: "m8", text: "h", use: { d30: 0 }, ...fresh },
    { id: "m9", text: "i", use: { d30: 0 }, ...stale },
    { id: "m10", text: "j", use: { d30: 5 }, repo: "o/r", ...stale }
  ];
  deps.memStat = (id) => items.find((m) => m.id === id).stat;
  deps.usageOf = (id) => items.find((m) => m.id === id).use;
  Object.assign(env.snap("memories"), { items, total: 60, cursor: "next", facets: { repositories: { "o/r": 4, "": 2 }, kinds: { user: 3 } } });
  deps.memory.repo = "x/y";
  api.renderMemories();
  assert.deepEqual(env.log.slice(0, 1), ["ensure:memories"]);
  const controls = h.$("#controls");
  assert.equal(controls.querySelector(".mem-check"), null, "no 확인해 주세요 banner: the rail and the side panel tell it");
  assert.deepEqual(api.checkLines(), [["새 기억 확인", "1"], ["합치기 제안", "2"]], "확인할 것 lists only what waits, decisions first");
  assert.equal(h.$("#mem-back").hidden, true);
  const badges = h.$("#table").querySelectorAll(".mem-badge").map((b) => b.textContent);
  assert.deepEqual(badges, ["재검토 예정일 지남", "항상 적용", "안 쓰임", "답에 보임 2번", "새 기억", "—", "…", "새 기억", "안 불림", "5번 참고"]);
  assert.match(h.$("#table .collection-more").textContent, /불러온 10개 중 10개 표시/);
  const chips = h.$("#chips").querySelectorAll("button");
  assert.deepEqual(chips.filter((c) => /mem-kind/.test(c.className)).map((c) => c.textContent), ["전체3", "사용자", "프로젝트"], "only the open tab shows its count");
  chips[1].click(); assert.equal(deps.memory.kind, "user");
  assert.equal(api.firstCheck(), "candidate", "하나씩 확인하기 starts at the first non-empty list");
  // 정리 제안 (cleanup and agent change proposals in the review window) join the total and 확인할 것; with nothing else waiting, 하나씩 확인하기 opens them
  let opened = 0; const before = api.checkTotal().sum; deps.overview = { proposals: () => 3 }; deps.openProposals = () => opened++;
  assert.deepEqual(api.checkLines().at(-1), ["정리 제안", "3"]); assert.equal(api.checkTotal().sum, before + 3);
  api.openCheck(); assert.equal(opened, 0, "a memory list waits first"); assert.deepEqual(env.gone.at(-1), ["memories", "candidate"]);
  state.data.candidates = []; deps.digests.mergeCount = () => 0;
  api.openCheck(); assert.equal(opened, 1, "only proposals wait: the review window opens on 정리 제안");
  delete deps.overview; delete deps.openProposals; state.data.candidates = [{ id: "c1" }]; deps.digests.mergeCount = () => 2;
  // the toolbar keeps search, add, view selection and overview together
  const tools = controls.querySelector(".mem-tools");
  assert.deepEqual(tools.children.map((n) => n.tagName === "BUTTON" ? n.textContent : n.className), ["panel-search", "기억 추가", "segment mem-seg mem-view-seg", "한눈에"]);
  assert.equal(controls.querySelectorAll("select").length, 0);
  const more = h.$("#chips .mem-more-pop");
  assert.equal(more.querySelector("summary").textContent, "자세히");
  assert.ok(more.querySelector(".mem-when-pick"), "시점 is under 자세히");
  assert.deepEqual(more.querySelectorAll("button").map((b) => b.textContent), ["주입", "기억 범위 제안", "지운 기억", "보관된 기억"]);
  const [repo, sort] = more.querySelectorAll("select");
  assert.deepEqual(repo.options.map((o) => o.textContent), ["저장소: 모두", "저장소: 공용 2", "저장소: r 4", "저장소: y 0"]);
  dom.input(repo, "o/r"); assert.equal(deps.memory.repo, "o/r");
  // 모아보기 is one menu: one tap opens that view
  const look = h.$("#chips .mem-look");
  assert.equal(look.querySelector("summary").textContent, "모아보기");
  assert.deepEqual(look.querySelectorAll("button").map((c) => c.textContent), ["승인 기록", "주제 요약", "작업 관계", "사용자 특성", "반성 교훈", "과거 시점", "대화", "물어보기", "검색 살펴보기", "규칙", "자주 나온 이름"]);
  dom.buttons(look, "사용자 특성")[0].click(); assert.deepEqual(env.gone.at(-1), ["memories", "traits"]);
  assert.equal(dom.buttons(controls, "기억 추가").length, 1); // in the toolbar, not alone above the panel
  dom.input(sort, "used"); assert.equal(deps.memory.sort, "used");
  // an open 자세히 stays open across the redraw a choice makes
  more.open = true; dom.fire(more, "toggle"); api.renderMemories();
  assert.equal(h.$("#chips .mem-more-pop").open, true);
  // a picked past day stays in the toolbar, so the list never looks like today's
  deps.memory.validAt = "2026-09-15"; api.renderMemories();
  assert.ok(h.$("#controls .mem-tools .mem-when-pick")); assert.equal(h.$("#chips .mem-more-pop .mem-when-pick"), null);
  deps.memory.validAt = ""; api.renderMemories();
  // search box mirrors into #search and the memory query
  const q = controls.querySelector(".panel-search input");
  q.value = "  Hello "; q.selectionStart = 3; dom.fire(q, "input");
  assert.equal(h.$("#search").value, "  Hello "); assert.equal(deps.memory.query, "hello");
  // "더 보기" fetches the next server page
  await h.$("#table .collection-more button").click();
  await dom.flush();
  assert.ok(env.log.includes("more:memories"));
  // a row click opens detail
  h.$("#table .row").click(); assert.ok(env.log.includes("renderDetail"));
  // the back button is reused and leads back to the main list
  deps.memory.memTab = "past"; api.renderMemories();
  assert.equal(h.$("#mem-back").hidden, false); h.$("#mem-back").click();
  assert.deepEqual(env.gone.at(-1), ["memories", "active"]);
  assert.ok(env.log.includes("draw:past"));
  dom.buttons(h.$("#controls"), "작업 관계")[0].click(); assert.deepEqual(env.gone.at(-1), ["memories", "relations"]);
});

test("an empty main list explains why and kinds show no numbers on an older server", async () => {
  const env = setup(); const api = await list(env);
  env.snap("memories").error = new Error("x");
  api.renderMemories();
  assert.doesNotMatch(env.h.$("#table").textContent, /아직 기억이 없어요/, "a failed list is not a fresh start");
  assert.match(env.h.$("#stats").textContent, /불러오지 못했어요/);
  assert.equal(env.h.$("#controls .mem-check"), null);
  assert.deepEqual(env.h.$("#chips").querySelectorAll("output").map((o) => o.textContent), []);
  env.deps.memory.query = "zz"; env.snap("memories").error = null; env.snap("memories").loading = true;
  api.renderMemories();
  assert.doesNotMatch(env.h.$("#table").textContent, /검색과 맞는 기억이 없어요/);
  assert.match(env.h.$("#stats").textContent, /찾는 중/);
  env.deps.memory.memTab = "digests"; api.renderMemories(); assert.ok(env.log.includes("digests"));
  env.deps.memory.memTab = "merge"; api.renderMemories(); assert.ok(env.log.includes("merge"));
});

test("memory tabs show an empty search only after the last page succeeds", async () => {
  const env = setup(); const api = await list(env);
  env.deps.memory.query = "absent";
  for (const [tab, collection] of [["active", "memories"], ["removed", "memories"], ["candidate", "candidates"], ["conflicted", "conflicted"], ["provenance", "memories"], ["idle", "memories"]]) {
    env.deps.memory.memTab = tab;
    const page = env.snap(collection);
    for (const state of [{ ready: false }, { loading: true }, { error: "offline" }, { cursor: "next" }, {}]) {
      Object.assign(page, { ready: true, loading: false, cursor: "", error: null }, state);
      api.renderMemories();
      assert.equal(env.h.$("#table").textContent.includes("검색과 맞는 기억이 없어요"), !Object.keys(state).length, tab + " " + JSON.stringify(state));
    }
  }
});

test("check lists draw provenance, idle and conflicted rows with their reasons", async () => {
  const env = setup(); const api = await list(env);
  const { deps, h } = env;
  deps.memory.memTab = "provenance";
  env.snap("memories").items = [{ id: "p1", text: "p", created_at: old }];
  api.renderMemories();
  assert.match(h.$("#table").textContent, /확인 기록 없음/);
  assert.equal(h.$("#chips").children.length, 0);
  deps.memory.memTab = "idle"; deps.memUse = () => ({ days: 7 }); deps.memStat = () => ({ injected: 4, used: 0 });
  env.snap("memories").items = [{ id: "i1", text: "a", overdue: true }, { id: "i2", text: "b", often: true }, { id: "i3", text: "c" }];
  api.renderMemories();
  assert.deepEqual(h.$("#table").querySelectorAll(".mem-badge").map((b) => b.textContent), ["재검토 예정일 지남", "답에 안 보임", "최근 호출 없음"]);
  assert.match(h.$("#table").textContent, /최근 7일 4번 전달 · 답에 보임 0번/);
  deps.memory.memTab = "conflicted";
  env.snap("conflicted").items = [{ id: "x1", text: "x", warn: true }, { id: "x2", text: "y" }];
  api.renderMemories();
  assert.deepEqual(h.$("#table").querySelectorAll(".mem-badge").map((b) => b.className), ["mem-badge warn", "mem-badge"]);
  assert.equal(h.$("#table .mem-badge").textContent, "이유");
  env.snap("conflicted").items = []; deps.memory.query = "q";
  api.renderMemories();
  assert.match(h.$("#table").textContent, /검색과 맞는 기억이 없어요/);
  deps.memory.query = ""; api.renderMemories();
  assert.match(h.$("#table").textContent, /확인할 기억이 없어요/);
  dom.buttons(h.$("#controls"), "서로 다른 기억")[0].click(); assert.deepEqual(env.gone.at(-1), ["memories", "conflicted"]);
});

test("candidates group, offer batch and stale cleanup, and expire through the server", async () => {
  const env = setup(); const api = await list(env);
  const { deps, state, h } = env;
  deps.memory.memTab = "candidate";
  const c = (id, text, extra = {}) => ({ id, status: "candidate", kind: "user", text, created_at: old, scope: { workspace_id: "w" }, ...extra });
  const items = [c("a", "응답은 짧게"), c("b", "응답은 짧게"), c("d", "다른 것", { conflict_id: "k" })];
  state.data.candidates = items; env.snap("candidates").items = items;
  api.renderMemories();
  assert.match(h.$("#chips").textContent, /새 기억 3개/);
  dom.buttons(h.$("#chips"), "한 번에 확인")[0].click();
  assert.equal(state.selected, "batch"); assert.deepEqual(env.log.slice(-3), ["mark", "renderDetail", "open"]);
  const stale = dom.buttons(h.$("#chips"), "30일 지난 것 정리 2")[0];
  assert.ok(h.$("#table details.candidate-group"));
  assert.equal(h.$("#table").querySelectorAll(".row").length, 1); // collapsed group draws no children; single draws a row
  // declined: nothing sent
  globalThis.ask = async () => false;
  await stale.click(); await dom.flush();
  assert.equal(env.calls.length, 0);
  // accepted: server expires, notice and reload
  globalThis.ask = async () => { deps.generation++; return true; };
  await stale.click(); await dom.flush();
  assert.equal(env.calls.length, 0);
  globalThis.ask = async () => true;
  deps.reply = () => ({ expired: [1, 2] });
  stale.click(); await dom.flush();
  assert.equal(env.calls[0][0], "/v1/memory_candidates/expire");
  const body = JSON.parse(env.calls[0][1].body);
  assert.equal(body.limit, 100); assert.deepEqual(body.scope, { workspace_id: "w" });
  assert.equal(env.notices.at(-1), "후보 2개를 정리했어요.");
  assert.ok(env.log.includes("refreshVisible") && env.log.includes("hydrate") && env.log.includes("totals"));
  assert.equal(stale.disabled, true); // stays off until the list redraws
  stale.disabled = false; deps.reply = () => ({});
  stale.click(); await dom.flush();
  assert.equal(env.notices.at(-1), "정리할 후보가 없었어요.");
  stale.disabled = false; deps.reply = () => { throw new Error("forbidden"); };
  stale.click(); await dom.flush();
  assert.equal(env.notices.at(-1), "정리하지 못했어요 (forbidden).");
  assert.equal(stale.disabled, false);
  // no decide capability: no batch or stale buttons; empty list message
  state.caps = {}; api.renderMemories();
  assert.equal(dom.buttons(h.$("#chips")).length, 0);
  env.snap("candidates").items = []; api.renderMemories();
  assert.match(h.$("#table").textContent, /확인할 새 기억이 없어요/);
  deps.memory.query = "q"; api.renderMemories();
  assert.match(h.$("#table").textContent, /검색과 맞는 기억이 없어요/);
});

test("reloadMemories ignores a result from an older connection and tolerates a failed conflicted read", async () => {
  const env = setup(); const api = await list(env);
  env.deps.collectionPaging.read = async (n) => { if (n === "conflicted") throw new Error("x"); return ["fresh"]; };
  env.state.data.conflicted = ["kept"];
  await api.reloadMemories();
  assert.deepEqual(env.state.data.conflicted, ["kept"]); assert.equal(env.state.data.maintenance, "maint");
  env.deps.loadMaintenance = async () => { env.deps.generation++; return "late"; };
  await api.reloadMemories();
  assert.equal(env.state.data.maintenance, "maint");
});

test("decide reviews once per item with an operation id and reports conflicts", async () => {
  const env = setup(); const api = await list(env);
  let release; env.deps.reply = () => new Promise((r) => { release = r; });
  const first = api.decide({ id: "c/1", revision: 3 }, "approve");
  await api.decide({ id: "c/1", revision: 3 }, "approve"); // ignored while the first is running
  assert.equal(env.calls.length, 1);
  release({}); await first;
  const [path, opts] = env.calls[0];
  assert.equal(path, "/v1/memory_candidates/c%2F1/review");
  const body = JSON.parse(opts.body);
  assert.equal(body.action, "approve"); assert.equal(body.expected_revision, 3); assert.ok(body.operation_id);
  assert.equal(env.notices.at(-1), "기억으로 저장했어요.");
  env.deps.reply = () => ({});
  await api.decide({ id: "c2", revision: 1 }, "reject", "틀림");
  assert.equal(JSON.parse(env.calls.at(-1)[1].body).reason, "틀림");
  assert.equal(env.notices.at(-1), "후보를 버렸어요.");
  env.deps.reply = () => { throw new Error("revision_conflict"); };
  await api.decide({ id: "c3" }, "approve");
  assert.match(env.notices.at(-1), /이미 처리됐거나/);
  env.deps.reply = () => { throw new Error("boom"); };
  env.deps.collectionPaging.read = async () => { throw new Error("reload failed"); };
  assert.equal(await api.reviewOnce("z", async () => { throw new Error("boom"); }), false, "a failure says so to the caller");
  assert.equal(await api.reviewOnce("z", async () => {}), true);
  assert.equal(env.notices.at(-1), "처리하지 못했어요: boom");
});

test("resolveConflict sends the chosen resolution and removes the old memory with a reason on drop", async () => {
  const env = setup(); const api = await list(env);
  delete require.cache[require.resolve("./delete-reason.js")]; require("./delete-reason.js");
  const rel = { id: "rel", revision: 2, relations: [{ collection: "memories", id: "m1", revision: 5 }] };
  env.deps.reply = (path) => (path.startsWith("/v1/memory_relations/") ? rel : {});
  const c = { id: "c1", conflict_id: "k1", revision: 4 };
  for (const [choice, action, resolution, note] of [["new", "approve", "replace_old", "새 내용으로"], ["both", "approve", "keep_both", "둘 다"], ["keep_old", "reject", "keep_old", "기존 기억을"]]) {
    env.calls.length = 0;
    await api.resolveConflict(c, choice);
    assert.equal(env.calls[0][0], "/v1/memory_relations/k1?w=w");
    const body = JSON.parse(env.calls[1][1].body);
    assert.equal(body.action, action); assert.equal(body.conflict.resolution, resolution);
    assert.equal(body.conflict.memory.id, "m1"); assert.equal(!!body.reason, action === "reject");
    assert.ok(env.notices.at(-1).startsWith(note));
  }
  env.calls.length = 0;
  await api.resolveConflict(c, "drop", { code: "duplicate", note: "같은 말" });
  assert.equal(JSON.parse(env.calls[1][1].body).reason_code, "duplicate", "the candidate reject carries the reason");
  assert.equal(env.calls[2][0], "/v1/memories/m1/transition");
  const removal = JSON.parse(env.calls[2][1].body);
  assert.deepEqual([removal.expected_revision, removal.status, removal.reason_code, removal.reason], [6, "rejected", "duplicate", "같은 말"]);
  assert.match(env.notices.at(-1), /모두 지웠어요/);
  env.deps.reply = (path) => { if (/\/transition$/.test(path)) throw new Error("x"); return path.startsWith("/v1/memory_relations/") ? rel : {}; };
  await api.resolveConflict(c, "drop");
  assert.match(env.notices.at(-1), /지금 기억은 지우지 못했어요/);
  env.deps.reply = () => ({ relations: [] });
  await api.resolveConflict(c, "new");
  assert.match(env.notices.at(-1), /이미 처리됐거나/);
  assert.equal(typeof api.memSelect, "function");
});

test("candidate groups page 50 at a time and read evidence when opened", async () => {
  const { document } = dom.install();
  require("./memory-management.js");
  const h = dom.helpers(document);
  const { candidateGroup } = await import("./modules/candidateGroups.mjs");
  const row = (c) => { const r = h.el("div", "row", c.text); r.dataset.id = c.id; return r; };
  const reqs = [];
  const request = async (path) => { reqs.push(path); if (path.includes("bad")) throw new Error("x"); return { complete: true, user_mention_keys: [path] }; };
  assert.equal(candidateGroup({ items: [{ id: "one", text: "t" }] }, { el: h.el, button: h.button, row, request, query: () => "q" }).textContent, "t");
  const items = Array.from({ length: 60 }, (_, i) => ({ id: i === 1 ? "bad" : `c${i}`, text: `후보 ${i}` }));
  const box = candidateGroup({ items }, { el: h.el, button: h.button, row, request, query: () => "q=1" });
  document.body.append(box);
  assert.match(box.textContent, /비슷한 후보 60개/);
  box.open = true; dom.fire(box, "toggle");
  dom.fire(box, "toggle"); // second toggle while loading only repaints
  assert.equal(box.querySelectorAll(".row").length, 50);
  await dom.flush(20);
  assert.equal(reqs.length, 32);
  assert.equal(reqs[0], "/v1/memory_candidates/c0/evidence-summary?q=1");
  assert.match(box.querySelector("[aria-live]").textContent, /서로 다른 사용자 발화 31회 이상 확인/);
  const [prev, next] = ["이전 후보", "다음 후보"].map((l) => dom.buttons(box, l)[0]);
  assert.equal(prev.disabled, true);
  next.click();
  assert.equal(box.querySelectorAll(".row").length, 10);
  assert.match(box.textContent, /60개 중 51–60개 표시/);
  box.querySelectorAll("button").find((b) => b.textContent === "이전 후보").click();
  assert.match(box.textContent, /1–50개 표시/);
  box.open = false; dom.fire(box, "toggle");
  assert.equal(box.querySelectorAll(".row").length, 0);
  // a box removed before evidence arrives does not write its label
  const gone = candidateGroup({ items: items.slice(0, 3) }, { el: h.el, button: h.button, row, request, query: () => "" });
  document.body.append(gone); gone.open = true; dom.fire(gone, "toggle"); gone.remove();
  await dom.flush();
  assert.match(gone.querySelector("[aria-live]").textContent, /확인하는 중/);
});

test("retainListFocus restores a row control, a filter input, or nothing", async () => {
  const { document, window } = dom.install();
  const h = dom.helpers(document);
  const { retainListFocus } = await import("./modules/listFocus.mjs");
  const table = h.el("div"); table.id = "table"; const controls = h.el("div"); controls.id = "controls";
  document.body.append(controls, table);
  const mkRow = (id) => { const r = h.el("div", "row"); r.dataset.id = id; r.append(h.button("a", ""), h.button("b", "")); return r; };
  table.append(mkRow("x"));
  table.querySelectorAll("button")[1].focus();
  let restore = retainListFocus(document);
  table.replaceChildren(mkRow("x")); document.activeElement = document.body;
  restore();
  assert.equal(document.activeElement, table.querySelectorAll("button")[1]);
  // focus moved elsewhere meanwhile: left alone
  restore = retainListFocus(document);
  const other = h.button("o", ""); document.body.append(other); other.focus();
  restore(); assert.equal(document.activeElement, other);
  // row not drawn yet: retried on the next frames
  table.querySelectorAll("button")[0].focus();
  restore = retainListFocus(document);
  table.replaceChildren(); document.activeElement = document.body;
  restore();
  table.append(mkRow("x"));
  await dom.flush();
  assert.equal(document.activeElement, table.querySelector("button"));
  // a filter input keeps its caret
  const q = h.el("input"); q.setAttribute("aria-label", "검색"); q.selectionStart = 2; q.selectionEnd = 3; controls.append(q); q.focus();
  restore = retainListFocus(document);
  const q2 = h.el("input"); q2.setAttribute("aria-label", "검색"); let range;
  q2.setSelectionRange = (a, b) => { range = [a, b]; };
  controls.replaceChildren(q2); document.activeElement = document.body;
  restore();
  assert.equal(document.activeElement, q2); assert.deepEqual(range, [2, 3]);
  restore = retainListFocus(document); q2.focus(); restore(); // still focused: untouched
  // a select is found by its label; nothing else is tracked
  const s = h.el("select"); s.setAttribute("aria-label", "정렬"); controls.replaceChildren(s); s.focus();
  restore = retainListFocus(document);
  const s2 = h.el("select"); s2.setAttribute("aria-label", "정렬"); controls.replaceChildren(s2); document.activeElement = document.body;
  restore(); assert.equal(document.activeElement, s2);
  other.focus(); retainListFocus(document)();
  assert.equal(document.activeElement, other);
  void window;
});

test("지운 기억 lists deleted memories and 되살리기 brings one back with its revision", async () => {
  const env = setup(); const api = await list(env);
  delete require.cache[require.resolve("./delete-reason.js")]; require("./delete-reason.js");
  env.deps.memory.memTab = "removed";
  assert.equal(api.memTitle()[0], "지운 기억");
  env.snap("memories").items = [{ id: "g1", text: "지운 내용", status: "rejected", revision: 3, removal: { at: now, reason_code: "wrong" }, created_at: old }];
  api.renderMemories();
  assert.ok(env.log.includes("ensure:memories"));
  const btn = [...env.h.$("#table").querySelectorAll("button")].find((b) => b.textContent === "되살리기");
  assert.ok(btn, "each removed row has 되살리기");
  btn.click(); await new Promise((r) => setTimeout(r, 0));
  assert.equal(env.calls[0][0], "/v1/memories/g1/restore");
  assert.deepEqual(JSON.parse(env.calls[0][1].body), { scope: { workspace_id: "w" }, expected_revision: 3 });
  assert.equal(env.notices.at(-1), "되살렸어요. 에이전트가 다시 써요.");
  env.deps.reply = () => { throw new Error("revision_conflict"); };
  await api.restore({ id: "g1", revision: 3 });
  assert.equal(env.notices.at(-1), "그새 바뀐 기억이에요. 목록을 새로 불러왔어요.");
  env.state.caps.actions.review_decide = false; env.snap("memories").items = [];
  api.renderMemories();
  assert.match(env.h.$("#table").textContent, /지운 기억이 없어요/);
});

test("보관된 기억 lists what the dream archived and 되살리기 brings one back", async () => {
  const env = setup(); const api = await list(env);
  delete require.cache[require.resolve("./delete-reason.js")]; require("./delete-reason.js");
  env.deps.memory.memTab = "archived";
  assert.equal(api.memTitle()[0], "보관된 기억");
  env.snap("memories").items = [{ id: "a1", text: "오래된 내용", status: "archived", revision: 4, updated_at: now, created_at: old }];
  api.renderMemories();
  assert.match(env.h.$("#table").textContent, /보관/);
  const btn = [...env.h.$("#table").querySelectorAll("button")].find((b) => b.textContent === "되살리기");
  assert.ok(btn, "each archived row has 되살리기");
  btn.click(); await new Promise((r) => setTimeout(r, 0));
  assert.equal(env.calls[0][0], "/v1/memories/a1/restore");
  assert.deepEqual(JSON.parse(env.calls[0][1].body), { scope: { workspace_id: "w" }, expected_revision: 4 });
  env.snap("memories").items = [];
  api.renderMemories();
  assert.match(env.h.$("#table").textContent, /보관된 기억이 없어요/);
});

test("the main list says what to do when there are no memories yet", async () => {
  const env = setup({ openMemoryAdd: () => env.log.push("add") }); const api = await list(env);
  env.state.caps.actions.propose = true;
  api.renderMemories();
  assert.match(env.h.$("#table").textContent, /아직 기억이 없어요/);
  const add = [...env.h.$("#table").querySelectorAll("button")].find((b) => /직접 추가/.test(b.textContent));
  assert.ok(add); add.click(); assert.ok(env.log.includes("add"));
  assert.ok(api.isCheck("merge") && !api.isCheck("active") && api.firstCheck());
});

test("a known 0 shows no number on the check sub-tabs and kind chips; other counts stay", async () => {
  let seen = [];
  const env = setup({ segment: (opts) => { seen = opts; const s = dom.helpers(globalThis.document).el("div", "segment"); return s; } });
  const api = await list(env);
  env.deps.memory.memTab = "candidate"; api.renderMemories();
  assert.deepEqual(seen.map(([k, , n]) => [k, n]), [["candidate", undefined], ["conflicted", undefined], ["merge", undefined], ["notes", undefined], ["idle", undefined]]);
  env.state.data.candidates = [{ id: "c1", text: "a", created_at: now }]; env.state.usageDone = false; api.renderMemories();
  assert.equal(seen[0][2].text, "1");
  assert.equal(seen[4][2].text, "…", "a count still loading is not a 0");
  env.deps.digests.notesCount = () => 2; env.deps.memory.memTab = "notes"; api.renderMemories();
  assert.equal(seen[3][2].text, "2"); assert.equal(env.log.at(-1), "notes", "AI 정리 is drawn by digests.js");
  env.deps.digests.notesCount = () => 0;
  env.deps.memory.memTab = "active"; env.snap("memories").facets = { kinds: { user: 2, project: 0 } }; api.renderMemories();
  assert.deepEqual(env.h.$("#chips").querySelectorAll(".mem-kind").map((c) => c.textContent), ["전체2", "사용자", "프로젝트"]);
  env.deps.memory.kind = "user"; api.renderMemories();
  assert.deepEqual(env.h.$("#chips").querySelectorAll(".mem-kind").map((c) => c.textContent), ["전체", "사용자2", "프로젝트"]);
  env.deps.memory.kind = "project"; api.renderMemories();
  assert.deepEqual(env.h.$("#chips").querySelectorAll(".mem-kind").map((c) => c.textContent), ["전체", "사용자", "프로젝트"], "a known 0 stays hidden on the open tab too");
});

test("exact memory tags apply as distinct full lines, respect UTF-8 limits and clear independently", async () => {
  const env = setup(), api = await list(env);
  env.deps.memory.query = "roster";
  const edit = () => {
    api.renderMemories();
    env.h.$(".mem-tags-open").click();
    const dialog = env.h.$("dialog[open]"), field = dialog.querySelector("textarea");
    field.setCustomValidity = value => { field.validationMessage = value; };
    return { field, submit: () => dom.fire(dialog.querySelector("form"), "submit") };
  };
  let form = edit();
  for (const invalid of ["가".repeat(43), Array.from({ length: 33 }, (_, i) => "tag" + i).join("\n")]) {
    form.field.value = invalid; form.submit(); assert.match(form.field.validationMessage, /128/);
    dom.fire(form.field, "input"); assert.equal(form.field.validationMessage, "");
    assert.equal(env.deps.memory.tagsAll, undefined);
  }
  form.field.value = " Shift A \n\nlab,west\nShift A"; form.submit();
  assert.deepEqual(env.deps.memory.tagsAll, ["Shift A", "lab,west"]);
  form = edit(); assert.equal(form.field.value, "Shift A\nlab,west");
  env.state.scope = { workspace_id: "other" }; form.field.value = "foreign"; form.submit();
  assert.deepEqual(env.deps.memory.tagsAll, ["Shift A", "lab,west"]);
  api.renderMemories();
  const clear = [...env.h.$("#chips").querySelectorAll("button")].find(b => b.textContent === "태그 조건 해제");
  clear.click(); assert.deepEqual(env.deps.memory.tagsAll, []); assert.equal(env.deps.memory.query, "roster");
});
test("tag choices use only visible active rows from the current catalog and do not duplicate a line", async () => {
  const env = setup(), api = await list(env), page = env.snap("memories");
  const row = (id, tags, status = "active") => ({ id, status, tags, text: id, kind: "user" });
  page.items = [row("a", ["capture", "sys:one", "repo:west", "shared", "Case A"]), row("b", ["shared", "B"]),
    row("hidden", ["hidden label"]), row("off", ["offscreen"]), row("old", ["inactive"], "superseded")];
  env.state.data.memories = [row("unrelated", ["elsewhere"])];
  api.renderMemories();
  const table = env.h.$("#table"), rect = top => ({ top, bottom: top + 15, width: 100, height: 15 });
  table.getBoundingClientRect = () => ({ top: 0, bottom: 80 });
  for (const el of table.querySelectorAll("[data-id]")) {
    el.getBoundingClientRect = () => rect(el.dataset.id === "off" ? 120 : 10);
    if (el.dataset.id === "hidden") el.setAttribute("hidden", "");
  }
  env.h.$(".mem-tags-open").click();
  const dialog = env.h.$("dialog[open]"), options = [...dialog.querySelectorAll("option")], select = dialog.querySelector("select");
  assert.deepEqual(options.map(o => o.value), ["shared", "Case A", "B"]);
  const field = dialog.querySelector("textarea"), add = [...dialog.querySelectorAll("button")].find(b => b.textContent === "추가");
  field.setCustomValidity = () => {}; field.value = "own"; select.value = "Case A"; add.click(); add.click();
  assert.equal(field.value, "own\nCase A"); assert.equal(env.calls.length, 0);
  assert.equal(env.deps.memory.tagsAll, undefined);
});
test("approved reach proposals follow an empty cursor page, confirm choices, and re-read the reviewed version", async () => {
  const item = { memory_id: "fixture/a", revision: 4, text: "sample", reach: "general", suggestion: { reach: "project", reason: "sample reason" }, suggestion_hash: "f".repeat(64) };
  let version = 4, available = true;
  const posts = [];
  const env = setup({ query: o => new URLSearchParams(o).toString(), request: async (path, opts) => {
    if (opts) { posts.push([path, JSON.parse(opts.body)]); available = false; return {}; }
    if (!path.includes("cursor=")) return { items: [], next_cursor: "after-first" };
    return { items: available ? [{ ...item, revision: version }] : [] };
  } });
  env.state.caps = { role: "human", actions: { supersede: true } }; env.deps.memory.memTab = "reach";
  const api = await list(env); api.renderMemories(); await dom.flush();
  const root = env.h.$("#table"), btn = label => root.querySelectorAll("button").find(b => b.textContent === label);
  btn("다음 페이지").click(); await dom.flush(); btn("제안 적용").click(); btn("확인").click();
  assert.equal(posts.length, 0, "project-only reach needs an explicit project key");
  root.querySelector("input").value = "team/repo"; version = 5; btn("확인").click(); await dom.flush();
  assert.equal(posts.length, 0); assert.match(root.textContent, /제안이 바뀌었어요/);
  btn("제안 기각").click(); btn("취소").click(); await dom.flush(); assert.equal(posts.length, 0);
  btn("제안 적용").click(); root.querySelector("input").value = "team/repo"; btn("확인").click(); await dom.flush();
  assert.deepEqual(posts, [["/v1/memories/fixture%2Fa/reach", { scope: env.state.scope, expected_revision: 5, reach: "project", expected_suggestion_hash: item.suggestion_hash, reach_project: "team/repo" }]]);
  assert.doesNotMatch(root.textContent, /sample reason/);
});

test("approved reach review suppresses a late private page and holds decisions after an authority change", async () => {
  let finish;
  const first = new Promise(resolve => { finish = resolve; });
  const item = { memory_id: "m", revision: 1, text: "sensitive synthetic material", reach: "personal", suggestion: { reach: "general" } };
  const posts = []; let reads = 0;
  const env = setup({ request: async (path, opts) => { if (opts) posts.push(path); return ++reads === 1 ? first : { items: [item] }; } });
  env.deps.memory.memTab = "reach"; env.state.caps = { role: "human", actions: { supersede: true } };
  const api = await list(env); api.renderMemories(); env.deps.generation++; finish({ items: [item] }); await dom.flush();
  const root = env.h.$("#table"), btn = label => root.querySelectorAll("button").find(b => b.textContent === label);
  assert.doesNotMatch(root.textContent, /sensitive synthetic/);
  api.renderMemories(); await dom.flush(); btn("제안 기각").click(); env.state.caps.actions.supersede = false; btn("확인").click();
  api.renderMemories(); await dom.flush(); assert.deepEqual(posts, []); assert.equal(btn("제안 기각"), undefined);
});

test("출처 lists the agents and apps memories were saved from and picks one; an older server sends none and shows no choice", async () => {
  const env = setup({ savedFromName: (k) => ({ codex: "Codex" }[k] || k) }); const api = await list(env);
  const { deps, h } = env;
  Object.assign(env.snap("memories"), { items: [{ id: "m1", text: "a", created_at: now }], total: 1, facets: { kinds: {} } });
  api.renderMemories();
  assert.ok(!h.$("#chips .mem-more-pop").querySelectorAll("select").some((s) => s.getAttribute("aria-label") === "출처"));
  Object.assign(env.snap("memories"), { facets: { kinds: {}, saved_from: { codex: 3, Pickle: 1 } } });
  api.renderMemories();
  const from = h.$("#chips .mem-more-pop").querySelectorAll("select").find((s) => s.getAttribute("aria-label") === "출처");
  assert.deepEqual(from.options.map((o) => o.textContent), ["출처: 모두", "출처: Codex 3", "출처: Pickle 1"]);
  dom.input(from, "Pickle"); assert.equal(deps.memory.savedFrom, "Pickle");
});
