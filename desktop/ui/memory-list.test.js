// Run with: node --test desktop/ui/*.test.js
// Memory list (modules/memoryList.mjs) and focus retention (listFocus.mjs).
const test = require("node:test");
const assert = require("node:assert/strict");
require("./keep.js"); // the shared stale-reply and redraw guards the screens use
require("./failure.js"); // the words of a failed request
const dom = require("./testdata/fake-dom.cjs");

const DAY = 86400000;
const old = new Date(Date.now() - 40 * DAY).toISOString();
const now = new Date().toISOString();

function setup(overrides = {}) {
  const { document } = dom.install();
  require("./memory-evaluation.js");
  require("./memory-management.js");
  delete require.cache[require.resolve("./delete-reason.js")]; require("./delete-reason.js");
  const h = dom.helpers(document);
  const main = h.el("div", "main"), head = h.el("div", "page-head");
  main.append(head);
  for (const id of ["head-actions", "controls", "chips", "stats", "table"]) { const n = h.el("div"); n.id = id; main.append(n); }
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
    idle: (m) => !!m.idle,
    digests: { title: () => "주제 3개", draw: () => log.push("digests") },
    relations: panel("relations"), traits: panel("traits"), reflections: panel("reflections"), memoryTime: panel("past"), originals: panel("originals"),
    insight: { ask: panel("ask"), search: panel("search"), rules: panel("rules"), entities: panel("entities") },
    catalogQuery: { snapshot: snap, ensure: (n) => log.push(`ensure:${n}`), more: async (n) => log.push(`more:${n}`), refreshVisible: async () => log.push("refreshVisible") },
    memUse: () => null,
    go: (...a) => gone.push(a),
    reviewOverdue: (m) => !!m.overdue,
    memStat: () => null, usageOf: () => null, overlapReview: (m) => !!m.often,
    segment: (opts, value, pick) => { const s = h.el("div", "segment"); for (const [k, l] of opts) s.append(h.button(l, k === value ? "on" : "", null, () => pick(k))); return s; },
    KINDS: { user: 1, project: 1 }, kindLabel: (k) => ({ user: "사용자", project: "프로젝트" }[k] || "기억"),
    row: (id, tpl, cells, onClick) => { const r = h.el("div", "row"); r.dataset.id = id; r.append(...cells); r.addEventListener("click", onClick); return r; },
    ago: () => "방금", shortDate: (v) => String(v).slice(0, 10), renderDetail: () => log.push("renderDetail"),
    virtualList: { mount: ({ container, items, row }) => container.replaceChildren(...items.map(row)) },
    render: (reset) => log.push(`render:${reset}`), markSelected: () => log.push("mark"), openDetail: () => log.push("open"),
    request: async (path, opts) => { calls.push([path, opts]); return (deps.reply || (() => ({})))(path, opts); },
    query: () => "w=w",
    notice: (m) => notices.push(m), failNotice: (e, a, b) => notices.push(b), stateNotice: (k, _, o) => notices.push(o.text),
    collectionPaging: { read: async (n) => state.data[n] },
    memoryPages: { refresh: async () => state.data.memories }, memoryKey: () => "k",
    loadMaintenance: async () => "maint", loadPairs: async () => ["pair"], memoryResults: { reset: () => log.push("resetResults") },
    hydrateMaintenance: () => log.push("hydrate"), loadMemoryTotals: () => log.push("totals"),
    // app.js idleCount: every row is loaded here, so a count is the rows' length
    idleCount: () => { const n = state.data.memories.filter(deps.idle).length; return { state: "loaded", n, min: n, text: String(n) }; },
    ...overrides
  };
  return { document, h, deps, state, snaps, snap, calls, notices, gone, log };
}

async function list(env) {
  const { createMemoryList } = await import("./modules/memoryList.mjs");
  return createMemoryList(env.deps);
}

test("memTitle names each tab; on the main list the open kind tab has the count, not the title", async () => {
  const env = setup(); const api = await list(env);
  assert.deepEqual(api.memTitle(), ["기억", "AI가 답할 때 참고하는 내용이에요.", ""]);
  env.deps.memUse = () => ({ injections: 4, used: 1 }); env.snap("memories").total = 12;
  assert.match(api.memTitle()[1], /25%/); assert.equal(api.memTitle()[2], "");
  env.state.data.memories = [{ id: "a", idle: true }, { id: "b" }];
  env.deps.memory.memTab = "idle"; assert.deepEqual([api.memTitle()[0], api.memTitle()[2]], ["다시 볼 기억", "1개"]);
  env.deps.memory.memTab = "removed"; assert.deepEqual([api.memTitle()[0], api.memTitle()[2]], ["지운 기억", "12개"]);
  env.deps.memory.memTab = "digests"; assert.equal(api.memTitle()[2], "주제 3개");
  env.deps.memory.memTab = "traits"; assert.equal(api.memTitle()[0], "사용자 특성");
});

test("the main list draws filters, chips, badges, paging and empty state", async () => {
  const env = setup(); const api = await list(env);
  const { deps, h } = env;
  const fresh = { created_at: now }, stale = { created_at: old };
  const items = [
    { id: "m1", text: "a", kind: "user", overdue: true, ...stale },
    { id: "m2", text: "b", ...stale },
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
  assert.ok(!controls.querySelector(".mem-check") && !dom.buttons(h.$("#head-actions"), "검토").length, "what waits for a decision is on 검토, not here");
  assert.equal(h.$("#mem-back").hidden, true);
  const badges = h.$("#table").querySelectorAll(".mem-badge").map((b) => b.textContent);
  assert.deepEqual(badges, ["재검토 예정일 지남"], "a quiet row: only what needs a look");
  assert.match(h.$("#table .collection-more").textContent, /불러온 10개 중 10개 표시/);
  const chips = h.$("#chips").querySelectorAll("button");
  assert.deepEqual(chips.filter((c) => /mem-kind/.test(c.className)).map((c) => c.textContent), ["전체3", "사용자", "프로젝트"], "only the open tab shows its count");
  chips[1].click(); assert.equal(deps.memory.kind, "user");
  // beside the title: the two menus, then add; no search box, 통합 검색 finds memories
  assert.deepEqual(h.$("#head-actions").children.map((n) => n.tagName === "BUTTON" ? n.textContent : n.className), ["mem-pops", "추가"]);
  assert.equal(controls.querySelector(".panel-search"), null);
  // the kinds are one line of chips; 태그 is picked in 필터 and only then gets a line of its own
  assert.equal(h.$("#chips").querySelectorAll(".mem-filter").length, 1);
  const more = h.$("#head-actions .mem-filter-pop");
  assert.equal(more.querySelector("summary").textContent, "필터1", "the picked repository counts");
  assert.ok(more.querySelector(".mem-when-pick"), "시점 is under 필터");
  assert.ok(more.querySelector(".mem-tags-open"), "태그 too");
  const [sort, repo] = more.querySelectorAll("select");
  assert.deepEqual(repo.options.map((o) => o.textContent), ["저장소: 모두", "저장소: 공용 2", "저장소: r 4", "저장소: y 0"]);
  dom.input(repo, "o/r"); assert.equal(deps.memory.repo, "o/r");
  // 더 보기 is one short menu: one tap opens that view
  const look = h.$("#head-actions .mem-more-pop");
  assert.equal(look.querySelector("summary").textContent, "더 보기");
  assert.deepEqual(look.querySelectorAll("button").map((c) => c.textContent), ["날짜별로 보기", "물어보기", "주제 요약", "대화", "기억 문서", "규칙", "지운 기억", "보관된 기억"]);
  dom.buttons(look, "규칙")[0].click(); assert.deepEqual(env.gone.at(-1), ["memories", "rules"]);
  // text and files: what became of them stands above the list, and 기억 문서 lists them
  const card = h.el("div", "v4k-import"); deps.knowledge = { importCard: () => card, documents: { draw: () => env.log.push("draw:documents") } }; api.renderMemories();
  assert.equal(controls.children[0], card);
  const at = deps.memory.memTab; deps.memory.memTab = "documents"; api.renderMemories(); assert.ok(env.log.includes("draw:documents")); assert.equal(api.memTitle()[0], "기억 문서");
  deps.memory.memTab = at; delete deps.knowledge; api.renderMemories();
  assert.equal(dom.buttons(h.$("#head-actions"), "추가").length, 1);
  dom.input(sort, "used"); assert.equal(deps.memory.sort, "used");
  api.renderMemories();
  assert.ok(h.$("#table").querySelectorAll(".mem-badge").some((b) => b.textContent === "답에 보임 2번"), "sorted by use, the count shows");
  // an open 필터 stays open across the redraw a choice makes
  more.open = true; dom.fire(more, "toggle"); api.renderMemories();
  assert.equal(h.$("#head-actions .mem-filter-pop").open, true);
  // a picked past day stays in the toolbar, so the list never looks like today's
  deps.memory.validAt = "2026-09-15"; api.renderMemories();
  assert.ok(h.$("#controls .mem-when-pick")); assert.equal(h.$("#head-actions .mem-filter-pop"), null);
  deps.memory.validAt = ""; api.renderMemories();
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
  dom.buttons(h.$("#head-actions"), "규칙")[0].click(); assert.deepEqual(env.gone.at(-1), ["memories", "rules"]);
});

test("an empty main list explains why and kinds show no numbers on an older server", async () => {
  const env = setup(); const api = await list(env);
  env.snap("memories").error = new Error("x");
  api.renderMemories();
  assert.doesNotMatch(env.h.$("#table").textContent, /아직 기억이 없어요/, "a failed list is not a fresh start");
  assert.match(env.h.$("#stats").textContent, /불러오지 못했어요/);
  assert.deepEqual(env.h.$("#chips").querySelectorAll("output").map((o) => o.textContent), []);
  env.deps.memory.query = "zz"; env.snap("memories").error = null; env.snap("memories").loading = true;
  api.renderMemories();
  assert.doesNotMatch(env.h.$("#table").textContent, /검색과 맞는 기억이 없어요/);
  assert.match(env.h.$("#stats").textContent, /찾는 중/);
  env.deps.memory.memTab = "digests"; api.renderMemories(); assert.ok(env.log.includes("digests"));
});

test("a past day without memories says so and leads back to now; it is not a fresh install", async () => {
  const env = setup({ savedFromName: (k) => k }); const api = await list(env), { deps, h } = env, table = () => h.$("#table").textContent;
  Object.assign(deps.memory, { validAt: "2026-09-15", validAsOf: now, repo: "o/r", savedFrom: "codex" }); // a past day is read without these two
  api.renderMemories();
  assert.match(table(), /고른 날에는 맞던 기억이 없어요/); assert.doesNotMatch(table(), /아직 기억이 없어요|검색과 맞는/);
  assert.equal(h.$("#stats").textContent, "", "no line about the content of that day");
  dom.buttons(h.$("#table"), "지금 기억 보기")[0].click();
  assert.deepEqual([deps.memory.validAt, deps.memory.validAsOf, env.log.at(-1)], ["", "", "render:false"]);
  api.renderMemories(); assert.match(table(), /검색과 맞는 기억이 없어요/, "now the repository counts again");
  env.snap("memories").items = [{ id: "a", text: "a", created_at: old }]; deps.memory.validAt = "2026-09-15";
  api.renderMemories(); assert.match(h.$("#stats").textContent, /고른 날 맞던 내용이에요/);
});

test("memory tabs show an empty search only after the last page succeeds", async () => {
  const env = setup(); const api = await list(env);
  for (const [tab, none] of [["active", "검색과 맞는 기억이 없어요"], ["removed", "검색과 맞는 기억이 없어요"], ["archived", "검색과 맞는 기억이 없어요"], ["idle", "확인할 기억이 없어요"]]) {
    env.deps.memory.memTab = tab; env.deps.memory.query = "absent"; if (tab === "active") env.deps.memory.kind = "user"; else env.deps.memory.kind = "all"; // the main list has filters, no search box
    const page = env.snap("memories");
    for (const state of [{ ready: false }, { loading: true }, { error: "offline" }, { cursor: "next" }, {}]) {
      Object.assign(page, { ready: true, loading: false, cursor: "", error: null }, state);
      api.renderMemories();
      assert.equal(env.h.$("#table").textContent.includes(none), !Object.keys(state).length, tab + " " + JSON.stringify(state));
    }
  }
});

test("다시 볼 기억 says for each memory why it is asked about", async () => {
  const env = setup(); const api = await list(env);
  const { deps, h } = env;
  deps.memory.memTab = "idle"; deps.memUse = () => ({ days: 7 }); deps.memStat = () => ({ injected: 4, used: 0 });
  env.snap("memories").items = [{ id: "i1", text: "a", overdue: true }, { id: "i2", text: "b", often: true }, { id: "i3", text: "c" }];
  api.renderMemories();
  assert.deepEqual(h.$("#table").querySelectorAll(".mem-badge").map((b) => b.textContent), ["재검토 예정일 지남", "답에 안 보임", "최근 호출 없음"]);
  assert.match(h.$("#table").textContent, /최근 7일 4번 전달 · 답에 보임 0번/);
  assert.equal(h.$("#chips").children.length, 0);
});

test("오래된 후보 정리 asks first, lets the server expire them and says how many went", async () => {
  const env = setup(); const api = await list(env);
  const { deps, state, h } = env;
  const c = (id, extra = {}) => ({ id, status: "candidate", kind: "user", text: id, created_at: old, ...extra });
  state.data.candidates = [c("a"), c("b"), c("new", { created_at: now }), c("edited", { updated_at: now }), c("against", { conflict_id: "k" })];
  assert.deepEqual(api.staleCandidates().map((x) => x.id), ["a", "b"], "only what nobody touched for 30 days, and no conflict");
  const stale = h.button("정리", "");
  // declined, or the server was changed while the question was open: nothing is sent
  globalThis.ask = async () => false;
  await api.expireStale(2, stale);
  globalThis.ask = async () => { deps.generation++; return true; };
  await api.expireStale(2, stale);
  assert.equal(env.calls.length, 0);
  let asked = "";
  globalThis.ask = async (text) => { asked = text; return true; };
  deps.reply = () => ({ expired: [1, 2] });
  await api.expireStale(2, stale);
  assert.match(asked, /오래된 후보 2개가 있어요/);
  assert.equal(env.calls[0][0], "/v1/memory_candidates/expire");
  const body = JSON.parse(env.calls[0][1].body);
  assert.equal(body.limit, 100); assert.deepEqual(body.scope, { workspace_id: "w" });
  assert.equal(env.notices.at(-1), "후보 2개를 정리했어요.");
  assert.ok(env.log.includes("refreshVisible") && env.log.includes("hydrate") && env.log.includes("totals"));
  assert.equal(stale.disabled, true); // stays off until the list is drawn again
  stale.disabled = false; deps.reply = () => ({});
  await api.expireStale(2, stale);
  assert.equal(env.notices.at(-1), "정리할 후보가 없었어요.");
  // one request takes one scope: what is kept elsewhere gets its own, 100 in all
  const mine = { workspace_id: "w", user_id: "me" }, sent = env.calls.length;
  state.scope = mine;
  state.data.candidates = [c("a", { scope: mine }), c("b", { scope: { workspace_id: "w" } }), c("e", { scope: { ...mine, agent_id: "codex" } })];
  stale.disabled = false; deps.reply = (_, { body }) => ({ expired: JSON.parse(body).scope.user_id === "me" ? [1] : Array(99).fill(1) });
  await api.expireStale(3, stale);
  assert.deepEqual(env.calls.slice(sent).map(([, o]) => { const b = JSON.parse(o.body); return [b.scope.user_id, b.limit]; }), [["me", 100], ["", 99]]);
  assert.equal(env.notices.at(-1), "후보 100개를 정리했어요.");
  // what one level refuses is said, and what the others did stands
  stale.disabled = false; env.log.length = 0;
  deps.reply = (_, { body }) => { if (!JSON.parse(body).scope.user_id) throw new Error("forbidden"); return { expired: [1] }; };
  await api.expireStale(3, stale);
  assert.equal(env.notices.at(-1), "후보 2개를 정리했고, 나머지는 정리하지 못했어요 (알 수 없는 문제가 생겼어요).");
  assert.ok(env.log.includes("refreshVisible"), "the expired ones leave the screen");
  state.scope = { workspace_id: "w" };
  stale.disabled = false; deps.reply = () => { throw new Error("forbidden"); };
  await api.expireStale(2, stale);
  assert.equal(env.notices.at(-1), "정리하지 못했어요 (알 수 없는 문제가 생겼어요).");
  assert.equal(stale.disabled, false);
});

test("reloadMemories never fails: a list that does not load keeps its rows and the others are new", async () => {
  const env = setup(); const api = await list(env);
  const { deps, state } = env;
  deps.collectionPaging.read = async (n) => { if (n === "conflicted") throw Object.assign(new Error("permission_denied"), { status: 403 }); return ["fresh"]; };
  deps.memoryPages.refresh = async () => { throw new Error("offline"); };
  deps.catalogQuery.refreshVisible = async () => { throw new Error("offline"); };
  state.data.conflicted = ["kept"]; state.data.memories = ["kept too"];
  await api.reloadMemories();
  assert.deepEqual([state.data.candidates, state.data.conflicted, state.data.pairs, state.data.memories, state.data.maintenance], [["fresh"], ["kept"], ["pair"], ["kept too"], "maint"]);
  assert.ok(env.log.includes("render:undefined"), "the screen is drawn again all the same");
  deps.loadMaintenance = deps.loadPairs = async () => { throw new Error("offline"); };
  await api.reloadMemories();
  assert.deepEqual([state.data.maintenance, state.data.pairs], ["maint", ["pair"]]);
  // an answer that arrives after the server was changed is dropped
  deps.loadMaintenance = async () => { deps.generation++; return "late"; };
  await api.reloadMemories();
  assert.equal(state.data.maintenance, "maint");
});

test("a saved decision is not called a failure when a list does not load afterwards", async () => {
  const env = setup(); const api = await list(env);
  env.deps.collectionPaging.read = async () => { throw new Error("offline"); };
  env.deps.memoryPages.refresh = async () => { throw new Error("offline"); };
  assert.equal(await api.decide({ id: "c1", revision: 1 }, "approve"), true);
  assert.deepEqual(env.notices, ["기억으로 저장했어요."]);
  delete require.cache[require.resolve("./delete-reason.js")]; require("./delete-reason.js");
  await api.restore({ id: "g1", revision: 3 });
  assert.equal(env.notices.at(-1), "되살렸어요. 에이전트가 다시 써요.");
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
  // 버리기 is only prepared here (reviewInbox.mjs sends it): nothing goes out before send(), and it says what went wrong
  const said = env.notices.length, before = env.calls.length, pinned = [];
  let answer = async () => ({});
  env.deps.pinned = () => (...a) => { pinned.push(a); return answer(); };
  const send = api.dropper({ id: "c/2", revision: 1 }, "틀림");
  env.state.scope = { workspace_id: "other" };
  assert.deepEqual([pinned.length, env.calls.length], [0, before]);
  assert.equal(await send(), "");
  const dropped = JSON.parse(pinned[0][1].body);
  assert.deepEqual([pinned[0][0], dropped.action, dropped.reason, dropped.expected_revision, dropped.scope], ["/v1/memory_candidates/c%2F2/review", "reject", "틀림", 1, { workspace_id: "w" }]);
  answer = async () => { throw new Error("revision_conflict"); }; assert.match(await send(), /이미 처리됐거나/);
  answer = async () => { throw new Error("boom"); }; assert.match(await send(), /^처리하지 못했어요 \(/);
  assert.equal(env.notices.length, said);
  env.deps.reply = () => { throw new Error("revision_conflict"); };
  await api.decide({ id: "c3" }, "approve");
  assert.match(env.notices.at(-1), /이미 처리됐거나/);
  env.deps.reply = () => { throw new Error("boom"); };
  env.deps.collectionPaging.read = async () => { throw new Error("reload failed"); };
  assert.equal(await api.reviewOnce("z", async () => { throw new Error("boom"); }), false, "a failure says so to the caller");
  assert.equal(await api.reviewOnce("z", async () => {}), true);
  assert.equal(env.notices.at(-1), "처리하지 못했어요 (알 수 없는 문제가 생겼어요).");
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

test("a choice that got no answer is sent once more as the same operation; one of an earlier connection is not", async () => {
  const env = setup(); const api = await list(env);
  const { createAppApi } = await import("./modules/appApi.mjs"); // the errors of the real client, not made up ones
  const rel = { id: "rel", revision: 2, relations: [{ collection: "memories", id: "m1", revision: 5 }] };
  let review, sent = [];
  Object.assign(env.state, { server: "https://one.example", token: "t", connection: { generation: 1 } });
  const { request } = createAppApi({ state: env.state, trimSlash: (x) => x, readJSON: (x) => { try { return JSON.parse(x); } catch { return null; } },
    tauri: { invoke: async (_, a) => { if (a.method === "GET") return { status: 200, body: JSON.stringify(rel) }; sent.push([a.base, JSON.parse(a.body)]); return review(); } } });
  env.deps.request = request;
  const c = { id: "c1", conflict_id: "k1", revision: 4 }, lost = () => { throw "server_unreachable: connection closed"; };
  const answers = (...list) => { sent = []; review = () => list.shift()(); }, ok = () => ({ status: 200, body: "{}" });
  answers(lost, ok);
  assert.equal(await api.resolveConflict(c, "new"), true);
  assert.equal(sent.length, 2); assert.ok(sent[0][1].operation_id); assert.deepEqual(sent[0], sent[1]);
  assert.match(env.notices.at(-1), /^새 내용으로 바꿨어요/);
  answers(lost, lost, ok);
  assert.equal(await api.resolveConflict(c, "both"), false);
  assert.equal(sent.length, 2, "once more, not for ever"); assert.match(env.notices.at(-1), /처리하지 못했어요/);
  answers(() => ({ status: 409, body: JSON.stringify({ code: "revision_conflict" }) }), ok);
  assert.equal(await api.resolveConflict(c, "keep_old"), false);
  assert.equal(sent.length, 1, "a refusal is an answer");
  // another server is open by the time the answer, or the news that there is none, arrives
  for (const late of [ok, lost]) {
    answers(() => { env.state.server = "https://two.example"; return late(); }, ok);
    assert.equal(await api.resolveConflict(c, "both"), false);
    assert.deepEqual(sent.map(([base]) => base), ["https://one.example"]);
    env.state.server = "https://one.example";
  }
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

test("retainListFocus finds a button of a review card by its words, else the card itself", async () => {
  const { document } = dom.install(); require("./keep.js");
  const h = dom.helpers(document), { retainListFocus } = await import("./modules/listFocus.mjs");
  const table = h.el("div"); table.id = "table"; document.body.append(table);
  const mkCard = (id, ...labels) => { const c = h.el("article", "rv-card"); c.dataset.id = id; c.append(...labels.map((l) => h.button(l, ""))); return c; };
  table.append(mkCard("a", "저장"), mkCard("b", "버리기", "저장"));
  const redraw = (...cards) => { const restore = retainListFocus(document); table.replaceChildren(...cards); document.activeElement = document.body; restore(); };
  table.children[1].querySelectorAll("button")[1].focus();
  redraw(mkCard("b", "버리기", "고치기", "저장")); // another place, the same button
  assert.equal(document.activeElement, table.querySelectorAll("button")[2]);
  redraw(mkCard("b", "버리기", "고치기", "그대로 저장"));
  assert.equal(document.activeElement, table.firstChild, "no other button is chosen for the person");
  redraw(mkCard("c", "저장"));
  assert.equal(document.activeElement, document.body);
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

test("보관된 기억 also lists memories whose end date passed, by that date", async () => {
  const env = setup({ ago: (v) => `<${v}>` }); const api = await list(env);
  env.deps.memory.memTab = "archived";
  env.snap("memories").items = [{ id: "a1", text: "오래된 내용", status: "archived", revision: 4, updated_at: "2026-12-02", created_at: old },
    { id: "e1", text: "연말 할인", status: "expired", expires_at: "2026-12-20", updated_at: "2026-12-21", revision: 2, created_at: old },
    { id: "e2", text: "이번 주 당번", status: "active", expires_at: "2026-12-22", updated_at: old, revision: 1, created_at: old }];
  api.renderMemories();
  const lines = [...env.h.$("#table").querySelectorAll(".mem-removed-line")].map((n) => n.textContent);
  assert.match(lines[0], /<2026-12-02> 보관/);
  assert.match(lines[1], /<2026-12-20> 기한 지남.*되살리기/);
  assert.match(lines[2], /<2026-12-22> 기한 지남.*되살리기/);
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
});

test("a known 0 shows no number on the open kind tab; other counts stay", async () => {
  const env = setup(); const api = await list(env);
  const tabs = () => { api.renderMemories(); return env.h.$("#chips").querySelectorAll(".mem-kind").map((c) => c.textContent); };
  env.snap("memories").facets = { kinds: { user: 2, project: 0 } };
  assert.deepEqual(tabs(), ["전체2", "사용자", "프로젝트"]);
  env.deps.memory.kind = "user"; assert.deepEqual(tabs(), ["전체", "사용자2", "프로젝트"]);
  env.deps.memory.kind = "project"; assert.deepEqual(tabs(), ["전체", "사용자", "프로젝트"], "a known 0 stays hidden on the open tab too");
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
  const on = () => env.h.$("#chips").querySelectorAll(".mem-tag-on");
  assert.deepEqual(on().map((c) => c.getAttribute("aria-label")), ["Shift A 빼기", "lab,west 빼기"], "each picked tag is its own chip");
  on()[0].click(); assert.deepEqual(env.deps.memory.tagsAll, ["lab,west"]);
  api.renderMemories();
  const clear = [...env.h.$("#chips").querySelectorAll("button")].find(b => b.textContent === "태그 조건 해제");
  clear.click(); assert.deepEqual(env.deps.memory.tagsAll, []);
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
  btn("다음 페이지").click(); await dom.flush(); btn("제안 적용").click();
  const said = [], field = root.querySelector("input"); field.setCustomValidity = (s) => said.push(s); field.reportValidity = () => {};
  btn("확인").click(); field.value = "team repo"; btn("확인").click();
  assert.deepEqual(said, ["프로젝트 키를 적어 주세요.", "owner/repo처럼 적거나 저장소 주소를 붙여 넣어 주세요."]);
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
  assert.ok(!h.$("#head-actions .mem-filter-pop").querySelectorAll("select").some((s) => s.getAttribute("aria-label") === "출처"));
  Object.assign(env.snap("memories"), { facets: { kinds: {}, saved_from: { codex: 3, Pickle: 1 } } });
  api.renderMemories();
  const from = h.$("#head-actions .mem-filter-pop").querySelectorAll("select").find((s) => s.getAttribute("aria-label") === "출처");
  assert.deepEqual(from.options.map((o) => o.textContent), ["출처: 모두", "출처: Codex 3", "출처: Pickle 1"]);
  dom.input(from, "Pickle"); assert.equal(deps.memory.savedFrom, "Pickle");
});
