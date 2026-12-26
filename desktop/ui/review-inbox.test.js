// 검토 in the booted app (testdata/app-harness.js): what each card says, what its buttons send, and what stays when the server
// says no. One boot per file: entry.mjs is cached per process. `waits` is what the server holds for a decision; the memories,
// the summaries and everything else come from the preview server.
// Run: node --test desktop/ui/*.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const { boot } = require("./testdata/app-harness.js");

const ok = (body) => ({ status: 200, body: JSON.stringify(body) });
const fail = (status, code) => ({ status, body: JSON.stringify({ code }) });
const page = (items) => ok({ authority: "data_only_untrusted", items, next_cursor: "", total: items.length });
const ago = (days) => new Date(Date.now() - days * 86400000).toISOString();
const cand = (id, o = {}) => ({ id, revision: 1, kind: "lesson", status: "candidate", text: `새 내용 ${id}`, tags: [], created_at: ago(1), updated_at: ago(1), ...o });
const clash = (id, conflict_id, o = {}) => cand(id, { status: "conflicted", kind: "decision", conflict_id, ...o });
const change = (id, action, o = {}) => ({ id, revision: 1, created_at: ago(1), maintenance: { type: "change", reason: action, change: { action, ...o } } });
const doubt = (id, maintenance) => ({ id, revision: 1, created_at: ago(1), maintenance });
const pair = (id, type, keep, retire) => doubt(id, { type, reason: type === "contradiction" ? "newer_replaces_older" : "same_meaning", keep: { id: keep, revision: 1 }, retire: { id: retire, revision: 1 } });

// two saved memories a person marked as contradicting: the relation, and its two members (null: deleted since)
const marked = (id, first, second, hold = "both") => {
  const at = [`${id}-1`, `${id}-2`], held = [hold !== "second", hold !== "first"];
  return { hold, relation: { id, revision: 4, status: "active", text: `이유 ${id}`, created_at: ago(1), conflict: { hold }, relations: at.map((m) => ({ collection: "memories", id: m, revision: 3 })) },
    members: [first, second].map((m, i) => m && { id: at[i], revision: 3, kind: "decision", status: held[i] ? "conflicted" : "active", conflict_id: id, approved_by: "management:owner", tags: [], text: `기억 ${at[i]}`, ...m }) };
};

const none = () => ({ candidates: [], conflicted: [], pairs: [], maintenance: [], merges: [], notes: false });
let waits = none();
// [method, path prefix or RegExp, answer(args)], asked before `waits` and the preview server
const routes = [];
const route = (method, path, answer) => { const r = [method, path, answer]; routes.unshift(r); return () => routes.splice(routes.indexOf(r), 1); };

function serve(a) {
  for (const [m, p, answer] of routes) if (a.method === m && (p instanceof RegExp ? p.test(a.path) : a.path.startsWith(p))) return answer(a);
  if (a.method === "POST" && a.path === "/v1/memory_candidates/query") return ok({ items: [], total: waits[JSON.parse(a.body).state === "all" ? "none" : "candidates"]?.length || 0 });
  if (a.method !== "GET") return null;
  if (/^\/v1\/memory_candidates\?.*status=candidate/.test(a.path)) return page(waits.candidates);
  if (/^\/v1\/memory_candidates\?.*status=conflicted/.test(a.path)) return page(waits.conflicted);
  if (/^\/v1\/memories\?.*status=conflicted/.test(a.path)) return page(waits.pairs.flatMap((p) => p.members).filter((m) => m?.status === "conflicted"));
  const named = a.path.match(/^\/v1\/(memories|memory_relations)\/([^/?]+)\?/), pair = named && waits.pairs.find((p) => named[2].startsWith(p.relation.id));
  if (pair) { const found = named[1] === "memories" ? pair.members.find((m) => m?.id === named[2]) : pair.relation; return found ? ok(found) : fail(404, "not_found"); }
  if (a.path.startsWith("/v1/maintenance_proposals?")) return page(waits.maintenance);
  if (a.path.startsWith("/v1/merge_proposals?")) return page(waits.merges);
  if (!waits.notes && /^\/v1\/(digests|observations|mental-models|causal-links)\?.*status=(candidate|proposed)/.test(a.path)) return page([]);
  if (!waits.notes && a.path.startsWith("/v1/mental-models?")) return page([]);
  return null;
}

let app, home; // home: what app.js hands ArkismHome (go, state, …)
test.before(async () => {
  app = await boot({
    beforeEntry(env) {
      env.window.apiOverride = serve;
      let make;
      Object.defineProperty(env.window, "ArkismHome", { configurable: true, get: () => make, set: (f) => { make = (ctx) => { home = ctx; return f(ctx); }; } });
    }
  });
});
test.after(() => { Date.now = clock; app?.stop(); });

const text = (n) => app.dom.text(n);
const cards = () => [...app.$$(".rv-card")];
const card = (id) => cards().find((c) => c.dataset.id === id);
const ids = () => cards().map((c) => c.dataset.id);
const labels = (id) => [...card(id).querySelectorAll(".rv-act button")].map(text);
const main = (id) => [...card(id).querySelectorAll(".rv-act button.primary")].map(text);
const btn = (root, label) => [...root.querySelectorAll("button")].find((b) => text(b) === label);
// a click right after the cards moved is dropped (HOLD in reviewInbox.mjs): a person's next press comes later than that
const later = () => { ahead += 800; };
const press = async (root, label, ms = 60) => { later(); const b = btn(root, label); assert.ok(b, `button ${label}`); b.click(); await app.settle(ms); return b; };
const chips = () => [...app.$$(".rv-chip")].map(text);
const tab = async (label) => { [...app.$$(".rv-chip")].find((c) => text(c).startsWith(label)).click(); await app.settle(30); };
const notice = () => text(app.$("#notice"));
const dropped = () => text(app.$("#undo")); // the line of 버리기 with its 되돌리기, apart from the other messages
const undo = () => btn(app.$("#undo"), "되돌리기");
const over = () => app.settle(6100); // the time of 되돌리기 after 버리기 runs out
const posted = (path) => app.apiCalls.filter(([m, p]) => m === "POST" && p === path).map(([, , b]) => JSON.parse(String(b)));
const last = (path) => posted(path).at(-1);
const unfold = async (id) => { const d = card(id).querySelector(".rv-fold"); d.open = true; app.dom.fire(d, "toggle"); await app.settle(60); return card(id).querySelector(".rv-fold"); };
// what the server holds changes, the app loads anew and 검토 is opened; the drafts of the AI are read again once a minute
const clock = Date.now;
let ahead = 0;
async function show(next) {
  waits = { ...none(), ...next };
  ahead += 61000; Date.now = () => clock() + ahead;
  app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); await app.settle(200);
  app.$('.nav-item[data-menu="home"]').click(); await app.settle(120);
}
const drop = (list, id) => { waits[list] = waits[list].filter((x) => x.id !== id); };
// the refresh of every ten seconds, which also runs when the window comes to the front
const refresh = async () => { app.dom.fire(app.window, "focus"); await app.settle(80); };
const focused = () => app.document.activeElement;
// a key on a control; false when the page kept it from the browser (a button is not pressed, a text box gets no line)
const enter = (at, repeat) => at.dispatchEvent(new app.window.Event("keydown", { bubbles: true, cancelable: true, key: "Enter", repeat }));
// a decision the server takes: the item leaves its list
const takes = (list, method, path) => route(method, path, (a) => { drop(list, a.path.split("/")[3]); return ok({}); });

test("what waits is on the page itself: a tab per kind with its count, whole texts, and nothing opens a window", async () => {
  const long = `긴 내용 ${"아주 길게 ".repeat(60)}끝`;
  await show({ candidates: [cand("a1", { text: long }), cand("a2")], conflicted: [clash("a3", "r1")], maintenance: [pair("a4", "duplicate", "m1", "m2"), change("a5", "space_create", { params: { project_id: "side" } })], notes: true });
  assert.deepEqual(chips().slice(0, 4), ["새 기억2", "서로 다른 기억1", "정리 제안1", "변경 제안1"]);
  assert.match(chips()[4], /^AI 정리\d+$/);
  assert.equal(app.$(".rv-chip.on").getAttribute("aria-pressed"), "true");
  assert.deepEqual(ids(), ["a1", "a2"]);
  assert.equal(text(card("a1").querySelector(".rv-text")), long, "the whole text, not its first lines");
  assert.deepEqual(labels("a2"), ["버리기", "고치기", "저장"]);
  assert.deepEqual(main("a2"), ["저장"]);
  assert.match(text(card("a2").querySelector(".rv-meta")), /^새 기억/);
  for (const [label, id] of [["서로 다른 기억", "a3"], ["정리 제안", "a4"], ["변경 제안", "a5"]]) { await tab(label); assert.deepEqual(ids(), [id]); }
  await tab("AI 정리");
  assert.equal(chips()[4], `AI 정리${cards().length}`); assert.ok(cards().length >= 5, "the drafts of the preview server");
  assert.equal(app.$$("dialog[open]").length, 0);
  assert.equal(app.$("#detail .rv-card"), null, "no side panel either");
});

test("nothing waits: the page says so and the slower things stay below", async () => {
  await show({});
  assert.equal(cards().length, 0);
  assert.equal(text(app.$(".rv-none")), "지금 정할 것은 없어요.");
  assert.ok(app.$(".rv-later"), "천천히 봐도 되는 것");
});

test("a row that waits is not headed by a line that says nothing does", async () => {
  const off = route("GET", "/v1/skill-drafts", () => ok({ items: [{ id: "v9", skill_id: "code-review", name: "code-review", created_at: ago(1) }] }));
  await show({});
  assert.match(text(app.$("#table .home-first")), /스킬 새 버전 확인: code-review/);
  assert.ok(!app.$(".rv-none"));
  off();
});

test("the slower things: a server that needs a sign-in counts once, and a counting line is in the app's language", async () => {
  const servers = [{ name: "mail", transport: "http", agents: { claude_code: "on" }, login: { claude_code: "needed" }, note: "로그인 필요" }, { name: "wiki", transport: "stdio", agents: { claude_code: "on" }, note: "연결 안 됨" }];
  const off = route("GET", "/v1/agent_tools", () => ok({ agent_tools: { servers, plugins: [], requests: [], agents: [{ id: "claude_code", found: true }] } }));
  await show({});
  const row = [...app.$$(".home-menus .todo-item")].find((r) => /^MCP/.test(text(r)));
  assert.match(text(row), /mail 로그인 필요 · wiki 설정 확인/);
  assert.equal(text(row.querySelector("output")), "2");
  const again = async () => { home.state.data.skillUse = new Map([[home.state.data.skills[0].id, { count: 0 }]]); home.render(false); await app.settle(30); };
  const unused = () => [...app.$$(".todo-rest .todo-item")].find((r) => r.dataset.id === "todo:unused");
  await again();
  assert.match(text(unused()), /60일 동안 안 쓴 스킬 \d+개/);
  await app.window.ArkismI18n.setLang("en"); await again();
  assert.doesNotMatch(text(unused()), /[가-힣]/);
  await app.window.ArkismI18n.setLang("ko");
  off();
});

test("저장 is one press, the card leaves at once, and a refused decision brings it back with the reason", async () => {
  await show({ candidates: [cand("b1", { revision: 4 }), cand("b2"), cand("b3")] });
  const review = (id) => `/v1/memory_candidates/${id}/review`;
  let off = route("POST", review("b1"), () => fail(500, "boom"));
  await press(card("b1"), "저장");
  assert.match(notice(), /처리하지 못했어요/);
  assert.ok(card("b1"), "still to decide");
  assert.ok(![...card("b1").querySelectorAll(".rv-act button")].some((b) => b.disabled), "its buttons work again");
  off();
  // the press is seen before the server answered, and a second press sends nothing
  let answer; off = route("POST", review("b1"), () => new Promise((r) => { answer = r; }));
  const save = btn(card("b1"), "저장"), sent = posted(review("b1")).length;
  later(); save.click(); await app.dom.flush(10);
  assert.ok(save.disabled); save.click(); await app.dom.flush(10);
  assert.equal(posted(review("b1")).length, sent + 1);
  drop("candidates", "b1"); answer(ok({})); await app.settle(80);
  off();
  const body = last(review("b1"));
  assert.deepEqual([body.action, body.expected_revision, body.reach, body.occurred], ["approve", 4, undefined, undefined], "nothing was picked, so nothing is said about it");
  assert.equal(notice(), "기억으로 저장했어요.");
  assert.deepEqual(ids(), ["b2", "b3"]);
  // decided elsewhere meanwhile
  off = route("POST", review("b2"), () => { drop("candidates", "b2"); return fail(409, "revision_conflict"); });
  await press(card("b2"), "저장");
  off();
  assert.match(notice(), /이미 처리됐거나 다른 곳에서 바뀌었어요/);
  assert.deepEqual(ids(), ["b3"]);
});

test("버리기 is one press that can be taken back for a while; only then is the server told, once", async () => {
  await show({ candidates: [cand("n1", { revision: 4 }), cand("n2"), cand("n3")] });
  const review = (id) => `/v1/memory_candidates/${id}/review`, sent = (id) => posted(review(id)).length, count = () => [chips()[0], text(app.$('.nav-item[data-menu="home"] .nav-count'))];
  const off = ["n1", "n2", "n3"].map((id) => takes("candidates", "POST", review(id)));
  btn(card("n1"), "버리기").focus(); await press(card("n1"), "버리기");
  assert.match(dropped(), /^버렸어요\./); assert.ok(undo()); assert.equal(app.$("#undo").hidden, false);
  assert.deepEqual(ids(), ["n2", "n3"]); assert.equal(focused(), card("n2")); assert.deepEqual(count(), ["새 기억2", "2"]);
  await refresh(); await app.settle(3000); // the server still has it, and it stays away all the same
  assert.deepEqual([ids(), count(), sent("n1")], [["n2", "n3"], ["새 기억2", "2"], 0]);
  undo().click(); await app.settle(60);
  assert.deepEqual([ids(), count(), dropped()], [["n1", "n2", "n3"], ["새 기억3", "3"], ""]);
  assert.equal(focused(), card("n1"), "back where it was, with the focus");
  await over(); await over();
  assert.equal(sent("n1"), 0, "taken back is not sent at all");
  // left alone: sent when the time is over
  await press(card("n1"), "버리기"); await over();
  assert.equal(app.$("#undo").hidden, true); assert.equal(sent("n1"), 1);
  assert.deepEqual([last(review("n1")).action, last(review("n1")).reason, last(review("n1")).expected_revision], ["reject", "Arkism 앱 검토에서 버림", 4]);
  assert.deepEqual([ids(), count()], [["n2", "n3"], ["새 기억2", "2"]]);
  await over(); assert.equal(sent("n1"), 1);
  // the next decision ends it, and so does ×
  await press(card("n2"), "버리기"); assert.equal(sent("n2"), 0);
  await press(card("n3"), "버리기"); assert.deepEqual([sent("n2"), sent("n3")], [1, 0]);
  assert.equal(cards().length, 0); assert.ok(undo(), "of the last one");
  app.$("#undo .notice-close").click(); await app.settle(60); assert.equal(sent("n3"), 1);
  await over(); assert.deepEqual([sent("n1"), sent("n2"), sent("n3")], [1, 1, 1]);
  for (const o of off) o();
});

test("되돌리기 waits for whoever is on it, answers to Ctrl+Z, and is over when the person leaves the screen or the page", async () => {
  await show({ candidates: ["o1", "o2", "o3", "o4", "o5"].map((id) => cand(id)), conflicted: [clash("o9", "r1")] });
  const review = (id) => `/v1/memory_candidates/${id}/review`, sent = (id) => posted(review(id)).length;
  const off = [route("POST", /\/review$/, (a) => { drop("candidates", a.path.split("/")[3]); return ok({}); })];
  await press(card("o1"), "버리기"); undo().focus(); await over();
  assert.equal(sent("o1"), 0); assert.equal(focused(), undo());
  undo().blur(); await app.settle(1100); assert.equal(sent("o1"), 1);
  const key = (o) => app.document.dispatchEvent(new app.window.Event("keydown", { bubbles: true, cancelable: true, key: "z", ctrlKey: true, ...o }));
  assert.ok(key(), "nothing to take back: the key is left alone");
  await press(card("o2"), "버리기"); assert.match(undo().getAttribute("aria-keyshortcuts"), /Control\+Z/);
  await tab("서로 다른 기억"); assert.ok(!key()); await app.settle(60);
  assert.deepEqual([ids()[0], focused() === card("o2"), sent("o2")], ["o2", true, 0], "its own tab opens again");
  await press(card("o3"), "고치기"); await press(card("o2"), "버리기"); card("o3").querySelector("textarea").focus();
  assert.ok(key(), "in a text box it belongs to the text"); assert.ok(!card("o2"));
  // another screen
  home.go("skills"); await app.settle(80); assert.equal(sent("o2"), 1); assert.equal(dropped(), "");
  home.go("todo"); await app.settle(120);
  // the page is hidden or closed
  await press(card("o4"), "버리기"); app.dom.fire(app.window, "pagehide"); await app.dom.flush(10); assert.equal(sent("o4"), 1);
  await app.settle(60); await press(card("o5"), "버리기");
  Object.defineProperty(app.document, "hidden", { configurable: true, value: true }); app.dom.fire(app.document, "visibilitychange"); await app.settle(60); delete app.document.hidden;
  assert.equal(sent("o5"), 1);
  await over(); assert.deepEqual(["o1", "o2", "o4", "o5"].map(sent), [1, 1, 1, 1]);
  for (const o of off) o();
});

test("a 버리기 that does not go through brings the memory back with the reason, also while the next one can be taken back", async () => {
  await show({ candidates: [cand("p1"), cand("p2"), cand("p3")] });
  const review = (id) => `/v1/memory_candidates/${id}/review`;
  let off = route("POST", review("p1"), () => fail(503, "dependency_unavailable"));
  await press(card("p1"), "버리기"); await over();
  assert.match(notice(), /처리하지 못했어요 \(/); assert.deepEqual(ids(), ["p1", "p2", "p3"]); assert.equal(chips()[0], "새 기억3");
  assert.match(text(card("p1").querySelector(".rv-warn")), /처리하지 못했어요 \(/);
  assert.equal(posted(review("p1")).length, 1);
  // refused while the next one is waiting: the reason is told at once, and the 되돌리기 of the next one stays
  await press(card("p1"), "버리기"); await press(card("p2"), "버리기", 120);
  assert.ok(undo()); assert.deepEqual(ids(), ["p1", "p3"]); assert.match(text(card("p1")), /처리하지 못했어요/); assert.match(notice(), /처리하지 못했어요/);
  undo().click(); await app.settle(60);
  assert.deepEqual(ids(), ["p1", "p2", "p3"]); assert.equal(posted(review("p2")).length, 0);
  off();
  // no answer at all, and the person is on another screen by then: it is back when they return
  off = route("POST", review("p1"), () => { throw new Error("server_unreachable: connection closed"); });
  await press(card("p1"), "버리기"); assert.ok(!card("p1")); home.go("skills"); await app.settle(120);
  assert.match(notice(), /처리하지 못했어요/); assert.equal(text(app.$('.nav-item[data-menu="home"] .nav-count')), "3");
  home.go("todo"); await app.settle(120); assert.ok(card("p1")); off();
  // changed elsewhere meanwhile: the new text was read by nobody, so it stays and is asked about
  off = route("POST", review("p1"), (a) => { assert.equal(JSON.parse(a.body).expected_revision, 1); return fail(409, "revision_conflict"); });
  await press(card("p1"), "버리기"); waits.candidates = [cand("p1", { revision: 2, text: "새로 바뀐 글" }), cand("p2")]; await over(); off();
  assert.match(text(card("p1")), /다른 곳에서 바뀌었어요.*새로 바뀐 글/); assert.deepEqual(ids(), ["p1", "p2"]);
  off = takes("candidates", "POST", review("p1")); await press(card("p1"), "저장", 120); off();
  assert.ok(!card("p1"));
});

test("the answer to an earlier card, another message or a refresh does not end the 되돌리기 of a later 버리기", async () => {
  await show({ candidates: ["w1", "w2", "w3", "w4"].map((id) => cand(id)), conflicted: [clash("w5", "r1")] });
  const review = (id) => `/v1/memory_candidates/${id}/review`, sent = (id) => posted(review(id)).length;
  const slow = (id, answer) => { let free; const wait = new Promise((r) => { free = r; }); const off = route("POST", review(id), async () => { await wait; return answer(); }); return async () => { free(); await app.settle(150); off(); }; };
  const off = takes("candidates", "POST", review("w2"));
  const saved = slow("w1", () => { drop("candidates", "w1"); return ok({ id: "w1", revision: 2, status: "active" }); });
  await press(card("w1"), "저장"); await press(card("w2"), "버리기"); await saved();
  assert.match(notice(), /^기억으로 저장했어요\./); assert.ok(btn(app.$("#notice"), "저장 취소"));
  assert.match(dropped(), /^버렸어요\./); assert.ok(undo()); assert.equal(sent("w2"), 0);
  home.notice("다른 소식"); home.notice(""); await refresh(); home.go("todo"); await app.settle(120);
  assert.ok(undo(), "the same screen opened again is no way out of it"); assert.equal(sent("w2"), 0);
  undo().click(); await app.settle(60); assert.deepEqual(ids(), ["w2", "w3", "w4"]);
  // an earlier decision that is refused, with a message of its own shape
  const refused = slow("w3", () => fail(409, "revision_conflict"));
  await press(card("w3"), "저장"); await press(card("w2"), "버리기"); await refused();
  assert.match(notice(), /다른 곳에서 바뀌었어요/); assert.ok(undo()); assert.equal(sent("w2"), 0);
  await over(); assert.equal(sent("w2"), 1); off();
});

test("the reason of a refused 버리기 is not told again after a later one of the same memory went through", async () => {
  await show({ candidates: [cand("v1"), cand("v2")] });
  const review = (id) => `/v1/memory_candidates/${id}/review`, two = takes("candidates", "POST", review("v2"));
  let one = route("POST", review("v1"), () => fail(503, "dependency_unavailable"));
  await press(card("v1"), "버리기"); await press(card("v2"), "버리기", 120); one();
  app.$("#undo .notice-close").click(); await app.settle(120);
  assert.match(notice(), /처리하지 못했어요/, "told, though the next one ended by ×"); assert.deepEqual(ids(), ["v1"]);
  one = takes("candidates", "POST", review("v1"));
  await press(card("v1"), "버리기"); assert.equal(notice(), "", "decided again: the old reason goes");
  await over(); one(); two();
  assert.deepEqual([notice(), dropped(), cards().length, posted(review("v1")).length], ["", "", 0, 2]);
});

test("버리기 goes to the server, account and space it was pressed in, or nowhere", async () => {
  await show({ candidates: [cand("z1"), cand("z2")] });
  const review = (id) => `/v1/memory_candidates/${id}/review`, sent = (id) => app.calls.filter(([cmd, a]) => cmd === "api" && a.path === review(id)).map(([, a]) => [a.token, JSON.parse(a.body).scope.project_id]);
  const { token, scope } = home.state, off = route("POST", /\/review$/, () => fail(500, "boom"));
  await press(card("z1"), "버리기");
  home.state.token = "another"; home.state.scope = { ...scope, project_id: "elsewhere" }; // another account signs in; the app draws anew
  home.render(false); await app.settle(120);
  assert.deepEqual(sent("z1"), [[token, scope.project_id]]);
  assert.deepEqual([notice(), dropped()], ["", ""], "its failure is no news of this account");
  home.state.token = token; home.state.scope = scope; await over();
  assert.equal(sent("z1").length, 1);
  await show({ candidates: [cand("z1"), cand("z2")] }); assert.deepEqual(ids(), ["z1", "z2"], "still waiting where it was");
  off();
});

test("고치기 turns the text into a box that keeps what was typed; unchanged text is saved as it is", async () => {
  await show({ candidates: [cand("c1", { text: "원래 문장" }), cand("c2", { text: "다른 문장" })] });
  const box = () => card("c1").querySelector("textarea.rv-edit"), review = "/v1/memory_candidates/c1/review";
  await press(card("c1"), "고치기");
  assert.equal(box().value, "원래 문장");
  assert.equal(app.document.activeElement, box());
  assert.deepEqual(labels("c1"), ["고쳐서 저장", "취소"], "only the two that belong to the box");
  app.dom.type(box(), "고친 문장");
  await press(card("c2"), "버리기"); // the page is drawn again underneath
  assert.equal(box().value, "고친 문장");
  app.dom.type(box(), "   "); await press(card("c1"), "고쳐서 저장");
  assert.equal(posted(review).length, 0, "an empty box is not saved");
  await press(card("c1"), "취소");
  assert.equal(text(card("c1").querySelector(".rv-text")), "원래 문장");
  await press(card("c1"), "고치기");
  assert.equal(box().value, "원래 문장", "취소 dropped what was typed");
  let off = route("POST", review, () => fail(500, "boom"));
  app.dom.type(box(), "고친 문장"); await press(card("c1"), "고쳐서 저장");
  assert.deepEqual([last(review).action, last(review).content], ["edit_approve", "고친 문장"]);
  assert.equal(box().value, "고친 문장", "a failed save keeps the text");
  off(); off = takes("candidates", "POST", review);
  app.dom.type(box(), "원래 문장"); await press(card("c1"), "고쳐서 저장");
  off();
  assert.deepEqual([last(review).action, last(review).content], ["approve", undefined]);
});

test("a second click decides nothing: whichever card takes the place of a decided one rests a moment, and has the focus itself", async () => {
  await show({ candidates: [cand("q1"), cand("q2"), cand("q3")], conflicted: [clash("q4", "r1")] });
  const review = (id) => `/v1/memory_candidates/${id}/review`, off = ["q1", "q2", "q3"].map((id) => takes("candidates", "POST", review(id)));
  btn(card("q1"), "저장").focus();
  await press(card("q1"), "저장", 120);
  assert.deepEqual(ids(), ["q2", "q3"]);
  assert.equal(focused(), card("q2"), "the next card, not one of its buttons");
  for (const label of ["저장", "버리기", "고치기"]) { btn(card("q2"), label).click(); await app.settle(30); } // the second click of a double click
  assert.equal(posted(review("q2")).length, 0); assert.ok(!card("q2").querySelector("textarea"));
  await press(card("q2"), "저장", 120);
  assert.equal(posted(review("q2")).length, 1, "after the pause it works again");
  await press(card("q3"), "버리기", 120);
  assert.deepEqual(ids(), ["q4"], "the last one of a tab: what waits on the next comes up in its place");
  btn(card("q4"), "새 내용이 맞아요").click(); await app.settle(30);
  assert.equal(posted(review("q4")).length, 0);
  // a card that is decided while something else has the focus takes it from nobody
  await show({ candidates: [cand("q5"), cand("q6"), cand("q7")] });
  const took = takes("candidates", "POST", review("q5"));
  btn(card("q7"), "고치기").focus();
  await press(card("q5"), "저장", 120); took();
  assert.equal(focused(), btn(card("q7"), "고치기"));
  off.forEach((o) => o());
});

test("a held Enter or a double click never presses what just opened: no reason, no save, no empty lines", async () => {
  await show({ candidates: [cand("s1"), cand("s2")], pairs: [marked("s3", { created_at: ago(9) }, null)] });
  const fix = btn(card("s1"), "고치기"); fix.focus(); assert.ok(enter(fix, false)); later(); fix.click();
  const box = card("s1").querySelector("textarea");
  assert.equal(focused(), box);
  assert.ok(!enter(box, true), "the Enter that opened the box adds no lines to it");
  for (const at of [btn(card("s1"), "고쳐서 저장"), btn(card("s2"), "저장")]) assert.ok(!enter(at, true), text(at));
  btn(card("s1"), "고쳐서 저장").click(); await app.settle(30);
  assert.equal(posted("/v1/memory_candidates/s1/review").length, 0); assert.ok(card("s1").querySelector("textarea"));
  assert.ok(enter(box, false)); assert.ok(enter(box, true), "an Enter begun in the box repeats there");
  await press(card("s1"), "취소");
  assert.equal(focused(), btn(card("s1"), "고치기"), "back on the button that opened it");
  // the reasons of 지우기
  await tab("서로 다른 기억"); const why = () => card("s3").querySelector(".del-reason");
  await press(card("s3"), "지우기");
  const first = btn(why(), "오래된 기억");
  assert.equal(focused(), first);
  assert.ok(!enter(first, true)); first.click();
  assert.equal(first.getAttribute("aria-pressed"), "false", "the second click of a double click picks no reason");
  btn(card("s3"), "지우기").click(); await app.settle(30); assert.ok(why(), "nor does it close the question again");
  await press(why(), "취소");
  assert.ok(!why()); assert.equal(focused(), btn(card("s3"), "지우기"));
});

test("a memory changed elsewhere while it is being fixed shows its text of now beside the typed one, and nothing is written over unseen", async () => {
  await show({ candidates: [cand("t1", { text: "원래 문장" }), cand("t2")] });
  const box = (id = "t1") => card(id).querySelector("textarea.rv-edit"), review = "/v1/memory_candidates/t1/review";
  await press(card("t1"), "고치기"); app.dom.type(box(), "내가 고친 글");
  assert.doesNotMatch(text(card("t1")), /다른 곳에서 바뀌었어요/);
  let off = route("POST", review, () => { waits.candidates = [cand("t1", { revision: 2, text: "남이 바꾼 글" }), cand("t2")]; return fail(409, "revision_conflict"); });
  await press(card("t1"), "고쳐서 저장", 120); off();
  assert.match(notice(), /이미 처리됐거나 다른 곳에서 바뀌었어요/);
  assert.match(text(card("t1")), /고치는 사이에 다른 곳에서 바뀌었어요/); assert.match(text(card("t1")), /지금 내용남이 바꾼 글/);
  assert.equal(box().value, "내가 고친 글");
  off = takes("candidates", "POST", review);
  await press(card("t1"), "고쳐서 저장", 120); off();
  assert.deepEqual([last(review).action, last(review).expected_revision, last(review).content], ["edit_approve", 2, "내가 고친 글"]);
  // the same when a refresh brings the change; while the box has the focus nothing is refreshed at all
  await press(card("t2"), "고치기"); app.dom.type(box("t2"), "쓰던 글");
  waits.candidates = [cand("t2", { revision: 2, text: "새로 들어온 글" })]; await refresh();
  assert.doesNotMatch(text(card("t2")), /새로 들어온 글/);
  box("t2").blur(); await refresh();
  assert.match(text(card("t2")), /지금 내용새로 들어온 글/); assert.equal(box("t2").value, "쓰던 글");
  await press(card("t2"), "취소");
  assert.equal(text(card("t2").querySelector(".rv-text")), "새로 들어온 글");
});

test("저장 취소 takes a saved memory back", async () => {
  await show({ candidates: [cand("u1"), cand("u2")] });
  const review = (id) => `/v1/memory_candidates/${id}/review`, unsave = () => btn(app.$("#notice"), "저장 취소");
  const saves = (id) => route("POST", review(id), () => { drop("candidates", id); return ok({ id, revision: 3, status: "active" }); });
  const off = ["u1", "u2"].map(saves);
  off.push(route("POST", "/v1/memories/u1/transition", () => ok({})), route("POST", "/v1/memories/u2/transition", () => fail(409, "revision_conflict")));
  await press(card("u1"), "저장", 120);
  assert.match(notice(), /^기억으로 저장했어요\./);
  unsave().click(); await app.settle(120);
  const back = last("/v1/memories/u1/transition");
  assert.deepEqual([back.status, back.expected_revision, back.scope], ["rejected", 3, home.state.scope]);
  assert.equal(notice(), "저장을 취소했어요. 「지운 기억」에서 되살릴 수 있어요.");
  await press(card("u2"), "고치기"); app.dom.type(card("u2").querySelector("textarea"), "고친 문장"); await press(card("u2"), "고쳐서 저장", 120);
  assert.match(notice(), /^고쳐서 저장했어요\./);
  unsave().click(); await app.settle(120);
  assert.equal(notice(), "저장을 취소하지 못했어요 (그사이 다른 곳에서 바뀌었어요). 기억 목록에서 지워 주세요.");
  for (const o of off) o();
});

test("only a change elsewhere is called one: any other failure says what it is and keeps the card with the focus", async () => {
  await show({ candidates: [cand("w1"), cand("w2")] });
  for (const [status, code, said] of [[403, "access_denied", /처리하지 못했어요 \(이 계정에는 권한이 없어요\)/], [409, "memory_quota_exceeded", /처리하지 못했어요 \(/], [503, "dependency_unavailable", /처리하지 못했어요 \(/]]) {
    const off = route("POST", "/v1/memory_candidates/w2/review", () => fail(status, code));
    btn(card("w2"), "저장").focus();
    await press(card("w2"), "저장", 120); off();
    assert.match(notice(), said); assert.doesNotMatch(notice(), /다른 곳에서 바뀌었어요|[a-z]+_[a-z]+/, code);
    assert.deepEqual(ids(), ["w1", "w2"]); assert.equal(focused(), card("w2"));
  }
});

test("a refresh keeps the place: the focus stays on the same button of the same card, or on the card when that button is gone", async () => {
  await show({ candidates: [cand("x1"), cand("x2"), cand("x3")], conflicted: [clash("x4", "r1")] });
  btn(card("x2"), "고치기").focus();
  waits.candidates = [cand("x1", { revision: 2, text: "바뀐 글" }), cand("x2"), cand("x3")]; await refresh();
  assert.equal(text(card("x1").querySelector(".rv-text")), "바뀐 글");
  assert.equal(focused(), btn(card("x2"), "고치기"));
  btn(card("x2"), "저장").focus();
  waits.candidates = [waits.candidates[0], cand("x2", { revision: 2, classification: { verdict: { action: "fix", text: "AI가 다듬은 글" } } }), cand("x3")]; await refresh();
  assert.deepEqual(labels("x2"), ["버리기", "고치기", "그대로 저장", "고친 문장 저장"]);
  assert.equal(focused(), card("x2"), "Enter must not press a button the person did not choose");
  const chip = () => [...app.$$(".rv-chip")].find((c) => text(c).startsWith("새 기억"));
  chip().focus();
  waits.candidates = waits.candidates.slice(0, 2); await refresh();
  assert.equal(text(chip()), "새 기억2"); assert.equal(focused(), chip());
});

test("the count follows a decision at once and is the same in the tab and in the menu, also while more pages wait", async () => {
  const all = Array.from({ length: 6 }, (_, i) => cand(`y${i}`)), menu = () => text(app.$('.nav-item[data-menu="home"] .nav-count'));
  let left = all.slice(), hold = null;
  const off = [route("GET", /^\/v1\/memory_candidates\?.*status=candidate/, () => ok({ authority: "data_only_untrusted", items: left.slice(0, 3), next_cursor: "more" })),
    route("POST", "/v1/memory_candidates/query", async () => { if (hold) await hold; return ok({ items: [], total: left.length }); }),
    route("POST", "/v1/memory_candidates/y0/review", () => { left = left.slice(1); return ok({}); })];
  await show({});
  assert.deepEqual([chips()[0], menu()], ["새 기억6", "6"]);
  assert.match(text(app.$(".rv")), /정하면 다음 것이 이어서 나와요/);
  let free; hold = new Promise((r) => { free = r; }); // the server's own count takes its time
  await press(card("y0"), "저장", 120);
  assert.deepEqual([ids(), chips()[0], menu()], [["y1", "y2", "y3"], "새 기억5", "5"]);
  free(); hold = null; await app.settle(120);
  assert.deepEqual([chips()[0], menu()], ["새 기억5", "5"]);
  // 버리기 counts at once, though the server's total has it until it is told
  off.push(route("POST", "/v1/memory_candidates/y1/review", () => { left = left.slice(1); return ok({}); }));
  await press(card("y1"), "버리기", 120); await refresh();
  assert.deepEqual([ids(), chips()[0], menu(), left.length], [["y2", "y3"], "새 기억4", "4", 5]);
  assert.match(text(app.$(".rv")), /정하면 다음 것이 이어서 나와요/);
  await over(); assert.equal(home.state.waitingTotals.total, 4, "the server's totals are read again"); await refresh();
  assert.deepEqual([ids(), chips()[0], menu(), left.length], [["y2", "y3", "y4"], "새 기억4", "4", 4]);
  for (const o of off) o();
});

test("a late answer about the totals does not bring back a memory that was decided since", async () => {
  let left = Array.from({ length: 6 }, (_, i) => cand(`z${i}`)); const held = [];
  let holding = false;
  const drop = (id) => route("POST", `/v1/memory_candidates/${id}/review`, () => { left = left.slice(1); return ok({}); });
  const off = [route("GET", /^\/v1\/memory_candidates\?.*status=candidate/, () => ok({ authority: "data_only_untrusted", items: left.slice(0, 3), next_cursor: "more" })),
    route("POST", "/v1/memory_candidates/query", async () => { const total = left.length; if (holding) await new Promise((r) => held.push(r)); return ok({ items: [], total }); }), drop("z0"), drop("z1")];
  await show({});
  holding = true; await press(card("z0"), "버리기", 120); await over(); // the server counts 5, and its answer is under way
  const late = held.splice(0); assert.ok(late.length);
  holding = false; await press(card("z1"), "버리기", 120); await over();
  assert.equal(home.state.waitingTotals.total, 4);
  for (const free of late) free();
  await app.settle(120);
  assert.deepEqual([home.state.waitingTotals.total, home.state.candidateTotal, chips()[0]], [4, 4, "새 기억4"]);
  for (const o of off) o();
});

test("what the AI thinks decides the main button: a corrected sentence, a duplicate, a sentence that orders an AI, a throw-away", async () => {
  const about = (risk, verdict, o = {}) => ({ classification: { risk, verdict, ...o } }), memory = (id) => home.state.data.memories.find((m) => m.id === id);
  const off = [["d6", ["m1", "m2"]], ["d7", ["m3"]]].map(([id, targets]) => route("GET", `/v1/merge_proposals/mg-${id}?`, () => ok({ proposal: { id: `mg-${id}` }, current: true, targets: targets.map(memory) })));
  await show({
    candidates: [cand("d1", { text: "테스트 실행", ...about("medium", { action: "fix", text: "고친 뒤 테스트를 실행한다", reason: "빠진 말" }, { dup_hint: "m7" }) }),
      cand("d2", { tags: ["review:instruction_like"] }), cand("d3", { tags: ["temporary"] }), cand("d4", { kind: "procedural", tags: ["rule:always"] }),
      cand("d5", about("high", { action: "discard", reason: "이번 작업에만 맞아요" }, { risk_reasons: ["모호한 문장"] })),
      cand("d6", { text: "합칠 내용" }), cand("d7", { text: "이미 아는 내용" })],
    merges: [["d6", "merge", ["m1", "m2"]], ["d7", "skip", ["m3"]]].map(([id, action, targets]) => ({ id: `mg-${id}`, revision: 5, merge: { proposal: { action, candidate: { id }, targets: targets.map((x) => ({ id: x })), reason_code: "same_meaning" } } }))
  });
  assert.deepEqual(labels("d1"), ["버리기", "고치기", "그대로 저장", "고친 문장 저장"]);
  assert.deepEqual(main("d1"), ["고친 문장 저장"]);
  assert.match(text(card("d1")), /AI가 고친 문장고친 뒤 테스트를 실행한다/);
  assert.ok(text(card("d1")).includes(`이미 있는 비슷한 기억${memory("m7").text}`));
  await press(card("d1"), "고치기");
  assert.equal(card("d1").querySelector("textarea").value, "고친 뒤 테스트를 실행한다", "the corrected sentence is the start");
  await press(card("d1"), "취소");
  assert.match(text(card("d2")), /AI에게 시키는 말처럼 보여요.*다른 에이전트가 이 말을 따를 수 있어요/); assert.deepEqual(main("d2"), ["버리기"]);
  assert.match(text(card("d3")), /7일 뒤에 사라져요/); assert.deepEqual(main("d3"), ["저장"]);
  assert.match(text(card("d4")), /AI가 매번 지키는 규칙/);
  assert.match(text(card("d5")), /위험도 주의 · 모호한 문장/); assert.match(text(card("d5")), /AI는 버리는 게 좋다고 봤어요 · 이번 작업에만 맞아요/); assert.deepEqual(main("d5"), ["버리기"]);
  assert.deepEqual(labels("d6"), ["버리기", "고치기", "따로 저장", "하나로 합치기"]); assert.deepEqual(main("d6"), ["하나로 합치기"]);
  for (const id of ["m1", "m2"]) assert.ok(text(card("d6")).includes(memory(id).text), "every memory it would take the place of");
  assert.match(text(card("d7")), /이미 있는 같은 기억/); assert.deepEqual(main("d7"), ["버리기"]);
  // the corrected sentence, and the merge
  const offs = [takes("candidates", "POST", "/v1/memory_candidates/d1/review"), route("POST", "/v1/merge_proposals/mg-d6/decide", () => { drop("candidates", "d6"); waits.merges.shift(); return ok({}); })];
  await press(card("d1"), "고친 문장 저장");
  assert.deepEqual([last("/v1/memory_candidates/d1/review").action, last("/v1/memory_candidates/d1/review").content], ["edit_approve", "고친 뒤 테스트를 실행한다"]);
  await press(card("d6"), "하나로 합치기", 120);
  const merged = last("/v1/merge_proposals/mg-d6/decide");
  assert.deepEqual([merged.decision, merged.expected_revision], ["accept", 5]);
  assert.equal(notice(), "합쳤어요. 옛 기억은 이력에 남아요.");
  assert.ok(!card("d6"));
  for (const o of [...off, ...offs]) o();
});

test("자세히 holds where it is used and when it happened: the AI's suggestion goes along unless the person picks", async () => {
  await show({ candidates: [cand("e1", { kind: "user", reach_suggestion: { reach: "general", reason: "저장소 표시 없음", confidence: 0.6 } }),
    cand("e2", { reach_suggestion: { reach: "project", reason: "어느 프로젝트인지는 사람이 고름" } }),
    cand("e3", { reach_suggestion: { reach: "project", reach_project: "repo:abc" }, occurred: { from: "2026-10-04T00:00:00Z", to: "2026-10-06T00:00:00Z" } })] });
  const review = (id) => `/v1/memory_candidates/${id}/review`, off = route("POST", /\/review$/, () => fail(500, "boom")); // each card stays
  const reach = (id) => [...card(id).querySelectorAll('.rv-picks[role="group"] button')], on = (id) => reach(id).filter((b) => b.getAttribute("aria-pressed") === "true").map(text);
  assert.match(text(card("e1").querySelector(".rv-meta")), /모든 프로젝트 \(범용\)/, "another reach than usual shows without opening anything");
  await unfold("e1");
  assert.deepEqual(on("e1"), ["모든 프로젝트 (범용) · AI 추천"]);
  assert.match(text(card("e1").querySelector(".rv-fold")), /저장소 표시 없음/);
  assert.ok(reach("e1").at(-1).disabled, "no project named, no project to pick");
  await press(card("e1"), "저장"); assert.equal(last(review("e1")).reach, "general");
  await press(card("e1"), "나만 (개인)");
  assert.deepEqual(on("e1"), ["나만 (개인)"]);
  assert.ok(card("e1").querySelector(".rv-fold").open, "자세히 stays open");
  await press(card("e1"), "저장");
  assert.deepEqual([last(review("e1")).reach, last(review("e1")).reach_project], ["personal", undefined]);
  // a project nobody can name: nothing is picked and nothing is sent until a press
  await unfold("e2");
  assert.deepEqual(on("e2"), []);
  await press(card("e2"), "저장"); assert.equal(last(review("e2")).reach, undefined);
  await press(card("e2"), "모든 프로젝트 (범용)"); await press(card("e2"), "저장"); assert.equal(last(review("e2")).reach, "general");
  await press(card("e3"), "저장");
  assert.deepEqual([last(review("e3")).reach, last(review("e3")).reach_project], ["project", "repo:abc"]);
  assert.equal(last(review("e3")).occurred, undefined, "days nobody touched are not sent");
  // the days: one of the two is that day, both empty clears it
  const day = (id, label) => [...card(id).querySelectorAll('input[type="date"]')].find((i) => i.getAttribute("aria-label") === label);
  const set = async (id, label, value) => { day(id, label).value = value; app.dom.fire(day(id, label), "change"); await app.settle(); };
  await set("e1", "일어난 첫날", "2026-11-01"); await press(card("e1"), "저장");
  const o = last(review("e1")).occurred;
  assert.match(o.from, /^2026-11-01T00:00:00[+-]\d\d:\d\d$/); assert.match(o.to, /^2026-11-02T00:00:00[+-]\d\d:\d\d$/);
  assert.equal(app.window.ArkismMemoryTime.span(o), "2026년 11월 1일");
  await unfold("e3");
  assert.ok(day("e3", "일어난 첫날").value, "the days the server read");
  await set("e3", "일어난 첫날", ""); await set("e3", "일어난 마지막 날", ""); await press(card("e3"), "저장");
  assert.deepEqual(last(review("e3")).occurred, {});
  off();
});

test("자세히 reads where it was said once, keeps it over a redraw, and asks again after a failure", async () => {
  let reads = 0, broken = true;
  const off = route("GET", "/v1/memory_candidates/f1/sources", () => { reads++; return broken ? fail(500, "boom")
    : ok({ authority: "data_only_untrusted", memory: { id: "f1", revision: 1 }, sources: [{ id: "s1", origin_product: "claude_code", collected_at: ago(1), excerpt: "배포 전에 꼭 확인해", archive_messages: [] }] }); });
  await show({ candidates: [cand("f1", { summary: "짧은 설명", keywords: ["배포"], classification: { risk: "low", risk_reasons: ["사용자가 직접 한 말"], evidence_span: "배포 전에 꼭 확인해", semantic: [{ check: "missing_content", ok: false, note: "언제인지" }] } }), cand("f2")] });
  assert.equal(reads, 0, "nothing is read before it is opened");
  let fold = await unfold("f1");
  assert.match(text(fold), /종류교훈/); assert.match(text(fold), /짧은 설명/); assert.match(text(fold), /빠진 내용이 있어요 · 언제인지/); assert.match(text(fold), /검색어배포/);
  assert.match(text(fold), /어디서 왔는지 불러오지 못했어요\. 접었다가 다시 펼쳐 주세요/);
  assert.match(text(fold), /대화에서 한 말배포 전에 꼭 확인해/, "the sentence it came from is there anyway");
  broken = false;
  fold.open = false; app.dom.fire(fold, "toggle"); fold = await unfold("f1");
  assert.doesNotMatch(text(fold), /불러오지 못했어요/); assert.match(text(fold), /이 대화에서 이렇게 말했어요배포 전에 꼭 확인해/); assert.equal(reads, 2);
  const took = takes("candidates", "POST", "/v1/memory_candidates/f2/review");
  await press(card("f2"), "저장", 120); took();
  assert.ok(card("f1").querySelector(".rv-fold").open, "still open after the page was drawn again");
  assert.equal(reads, 2, "and not read again");
  off();
});

test("자세히 names the conversation, and 대화 보기 reads it inside the card", async () => {
  const told = { known: true, agent: "claude_code", title: "가사 다듬기", at: ago(1), full_text: "available", archive_id: "a1", message: { archive_id: "a1" } };
  const off = [route("GET", "/v1/memory_candidates/v1/sources", () => ok({ authority: "data_only_untrusted", memory: { id: "v1", revision: 1 }, sources: [{ id: "s1", origin_product: "claude_code", excerpt: "반말로 써 줘", archive_messages: [{ archive_id: "a1" }] }] })),
    route("POST", "/v1/memories/conversations", () => ok({ authority: "data_only_untrusted", items: [{ id: "v1", conversation: told }] })),
    route("POST", "/v1/usage/sessions/transcript", () => ok({ authority: "data_only_untrusted", state: "active", at_message: true, items: [{ role: "user", text: "노랫말은 반말로 써 줘", at: ago(1) }] }))];
  await show({ candidates: [cand("v1"), cand("v2")] });
  const fold = await unfold("v1");
  assert.deepEqual([last("/v1/memories/conversations").ids, last("/v1/memories/conversations").collection], [["v1"], "memory_candidates"]);
  assert.match(text(fold), /Claude Code · 가사 다듬기 · /); assert.match(text(fold), /저장할 때 남긴 말반말로 써 줘/);
  await press(fold, "대화 보기", 120);
  assert.match(text(fold), /기억이 나온 메시지.*노랫말은 반말로 써 줘/);
  assert.doesNotMatch(text(fold.querySelector(".cv-read").parentNode), /저장할 때 남긴 말/);
  assert.equal(app.$$("dialog[open]").length, 0); assert.ok(card("v2"), "the other cards stay");
  assert.deepEqual(labels("v1"), ["버리기", "고치기", "저장"]);
  await refresh();
  assert.ok(card("v1").querySelector(".cv-read"), "still there after the refresh");
  await press(card("v1"), "돌아가기");
  assert.match(text(card("v1")), /저장할 때 남긴 말/);
  for (const f of off) f();
});

test("서로 다른 기억: both texts side by side and three answers; 둘 다 지우기 asks why under 자세히", async () => {
  const rel = (id, mem) => ({ id, revision: 7, relations: [{ collection: "memories", id: mem, revision: 1 }, { collection: "memory_candidates", id: "x", revision: 1 }] });
  const off = [route("GET", "/v1/memory_relations/", (a) => (a.path.includes("/rz?") ? fail(404, "not_found") : ok(rel(a.path.split("/")[3].split("?")[0], "m6"))))];
  await show({ conflicted: ["g1", "g2", "g3", "g4"].map((id) => clash(id, `r-${id}`)).concat(clash("g5", "rz")) });
  const m6 = home.state.data.memories.find((m) => m.id === "m6").text;
  assert.deepEqual(labels("g1"), ["새 내용이 맞아요", "지금 기억이 맞아요", "둘 다 맞아요"]);
  assert.ok(text(card("g1")).includes(`지금 기억${m6}`) && text(card("g1")).includes("새로 들어온 내용새 내용 g1"));
  assert.match(text(card("g5")), /지금 기억내용을 불러오지 못했어요/);
  const review = (id) => `/v1/memory_candidates/${id}/review`;
  for (const [id, label, action, resolution, said] of [["g1", "새 내용이 맞아요", "approve", "replace_old", /새 내용으로 바꿨어요/], ["g2", "지금 기억이 맞아요", "reject", "keep_old", /그대로 뒀어요/], ["g3", "둘 다 맞아요", "approve", "keep_both", /둘 다 기억으로/]]) {
    const took = takes("conflicted", "POST", review(id));
    await press(card(id), label, 120); took();
    const b = last(review(id));
    assert.deepEqual([b.action, b.conflict.resolution, b.conflict.id, b.conflict.expected_revision, b.conflict.memory.id], [action, resolution, `r-${id}`, 7, "m6"]);
    assert.match(notice(), said);
    assert.ok(!card(id));
  }
  // 둘 다 지우기: the reason goes with both, 취소 sends nothing
  await unfold("g4");
  await press(card("g4"), "둘 다 지우기");
  assert.match(text(card("g4").querySelector(".del-reason")), /두 내용을 왜 지우나요\?/);
  await press(card("g4").querySelector(".del-reason"), "취소");
  assert.equal(card("g4").querySelector(".del-reason"), null);
  assert.equal(posted(review("g4")).length, 0);
  const took = [takes("conflicted", "POST", review("g4")), route("POST", "/v1/memories/m6/transition", () => ok({}))];
  await press(card("g4"), "둘 다 지우기");
  await press(card("g4").querySelector(".del-reason"), "사실과 다름"); await press(card("g4").querySelector(".del-reason"), "지우기", 120);
  assert.deepEqual([last(review("g4")).action, last(review("g4")).reason_code], ["reject", "wrong"]);
  assert.deepEqual([last("/v1/memories/m6/transition").status, last("/v1/memories/m6/transition").reason_code, last("/v1/memories/m6/transition").expected_revision], ["rejected", "wrong", 2]);
  for (const o of [...off, ...took]) o();
});

test("서로 다른 기억: two saved memories a person marked wait as one card, and the answer names their relation", async () => {
  const older = { created_at: ago(9) }, newer = { created_at: ago(2) }, path = "/v1/memories/conflicts";
  const settles = (id) => route("POST", path, (a) => { assert.equal(JSON.parse(a.body).conflict_id, id); waits.pairs = waits.pairs.filter((p) => p.relation.id !== id); return ok({ status: "resolved" }); });
  const pairs = [marked("ra", newer, older), marked("rb", older, newer), marked("rc", older, newer), marked("rd", older, newer), marked("re", older, newer, "second"),
    marked("rf", { created_at: ago(9), effective_at: ago(1) }, newer)];
  // one side is a waiting correction (its card is on the list of those), and one relation is settled already
  const other = marked("rg", older, newer); other.relation.relations[1].collection = "memory_candidates";
  const past = marked("rh", older, newer); past.relation.status = "resolved";
  await show({ conflicted: [clash("rz-c", "rz")], pairs: [...pairs, other, past] });
  assert.equal(chips()[0], "서로 다른 기억7", "corrections and marked pairs are counted together");
  assert.deepEqual(ids(), ["rz-c", "ra", "rb", "rc", "rd", "re", "rf"]);
  assert.deepEqual(labels("ra"), ["위쪽만 남기기", "아래쪽만 남기기", "둘 다 두기"]);
  const texts = (id) => [...card(id).querySelectorAll(".rv-quote p")].map(text);
  assert.deepEqual(texts("ra"), ["기억 ra-1", "기억 ra-2"], "the newer one is above");
  assert.deepEqual(texts("rb"), ["기억 rb-2", "기억 rb-1"]);
  assert.deepEqual(texts("rf"), ["기억 rf-1", "기억 rf-2"], "by the day it holds from");
  assert.match(text(card("ra")), /서로 다른 기억.*서로 달라요.*두 기억을 모두 쓰지 않아요/s); assert.match(text(card("re")), /한쪽만 써요/);
  assert.match(text(await unfold("ra")), /이유이유 ra/);
  // refused first: the card is back, with a plain sentence
  let off = route("POST", path, () => fail(409, "revision_conflict"));
  await press(card("ra"), "위쪽만 남기기", 120); off();
  assert.match(notice(), /이미 처리됐거나 다른 곳에서 바뀌었어요/); assert.ok(card("ra"));
  for (const [id, label, resolution] of [["ra", "위쪽만 남기기", "first_supersedes_second"], ["rb", "위쪽만 남기기", "second_supersedes_first"], ["rc", "아래쪽만 남기기", "first_supersedes_second"], ["re", "둘 다 두기", "keep_both"]]) {
    off = settles(id);
    await press(card(id), label, 120); off();
    const { scope, ...sent } = last(path);
    assert.deepEqual(sent, { memories: marked(id).relation.relations, action: "resolve", conflict_id: id, expected_revision: 4, resolution, reason: "Arkism 앱에서 사용자가 선택" });
    assert.deepEqual(scope, home.state.scope);
    assert.ok(!card(id));
  }
  await unfold("rd");
  await press(card("rd"), "둘 다 지우기");
  const why = () => card("rd").querySelector(".del-reason");
  await press(why(), "사실과 다름"); app.dom.type(why().querySelector("textarea"), "둘 다 예전 요금");
  off = settles("rd");
  await press(why(), "지우기", 120); off();
  assert.deepEqual([last(path).resolution, last(path).reason], ["reject_both", "사실과 다름: 둘 다 예전 요금"]);
  assert.match(notice(), /둘 다 지웠어요/);
});

test("서로 다른 기억: when one of a marked pair was deleted, the other is still asked about", async () => {
  const path = "/v1/memories/conflicts";
  await show({ pairs: [marked("la", { created_at: ago(9) }, null), marked("lb", null, { created_at: ago(2) }), marked("lc", { created_at: ago(9) }, null)] });
  assert.deepEqual(ids(), ["la", "lb", "lc"]);
  for (const id of ids()) { assert.deepEqual(labels(id), ["지우기", "계속 쓰기"]); assert.match(text(card(id)), /다른 한쪽은 지워졌어요/); }
  for (const [id, resolution] of [["la", "keep_first"], ["lb", "keep_second"]]) {
    const off = route("POST", path, () => { waits.pairs = waits.pairs.filter((p) => p.relation.id !== id); return ok({}); });
    await press(card(id), "계속 쓰기", 120); off();
    assert.equal(last(path).resolution, resolution); assert.equal(notice(), "이 기억을 계속 써요."); assert.ok(!card(id));
  }
  const before = posted(path).length;
  await press(card("lc"), "지우기");
  assert.equal(posted(path).length, before, "asks why first");
  const box = () => card("lc").querySelector(".del-reason");
  await press(box(), "오래된 기억"); await press(box(), "지우기", 120);
  assert.deepEqual([last(path).resolution, last(path).reason], ["reject_both", "오래된 기억"]);
});

test("a saved memory that waits for a choice opens the card of its pair", async () => {
  const pairs = [marked("oa", { created_at: ago(9) }, { created_at: ago(2) }), marked("ob", { created_at: ago(9) }, { created_at: ago(2) }, "second")];
  await show({ candidates: [cand("oc")], pairs });
  assert.deepEqual(ids(), ["oc"]);
  home.openRecord(pairs[1].members[1]); await app.settle(80); // held back: named by a search answer or a relation
  assert.deepEqual(ids(), ["ob", "oa"], "its pair comes first");
  await show({ candidates: [cand("oc")], pairs });
  home.openRecord(pairs[1].members[0]); await app.settle(200); // the one still in use opens in 기억, and 고치기 asks for the choice first
  await press(app.$("#detail"), "고치기", 120);
  assert.deepEqual(ids().slice(0, 1), ["ob"]);
  assert.match(notice(), /먼저 정할 내용이 있어요/);
});

test("정리 제안: keep either one or both; 둘 다 지우기 needs a reason, and an older server is told apart", async () => {
  const items = [pair("h1", "duplicate", "m1", "m2"), pair("h2", "contradiction", "m5", "m4"), pair("h3", "duplicate", "m7", "m8"), pair("h4", "contradiction", "m3", "m6")];
  await show({ maintenance: items });
  const decide = (id) => `/v1/maintenance_proposals/${id}/decide`, memory = (id) => home.state.data.memories.find((m) => m.id === id).text;
  assert.deepEqual(labels("h1"), ["위쪽만 남기기", "아래쪽만 남기기", "둘 다 두기"]);
  assert.ok(text(card("h1")).includes(`남길 기억${memory("m1")}`) && text(card("h1")).includes(`뺄 기억${memory("m2")}`));
  assert.match(text(card("h1")), /같은 말이에요/); assert.match(text(card("h2")), /서로 달라요/);
  // refused first: the card is back, with a plain sentence
  let off = route("POST", decide("h1"), () => fail(409, "revision_conflict"));
  await press(card("h1"), "위쪽만 남기기", 120); off();
  assert.match(notice(), /이미 처리됐거나 다른 곳에서 바뀌었어요/); assert.ok(card("h1"));
  for (const [id, label, decision] of [["h1", "위쪽만 남기기", "accept"], ["h2", "아래쪽만 남기기", "swap"], ["h3", "둘 다 두기", "dismiss"]]) {
    off = takes("maintenance", "POST", decide(id));
    await press(card(id), label, 120); off();
    assert.deepEqual([last(decide(id)).decision, last(decide(id)).expected_revision, last(decide(id)).reason_code], [decision, 1, undefined]);
    assert.ok(!card(id));
  }
  await unfold("h4");
  await press(card("h4"), "둘 다 지우기");
  const why = () => card("h4").querySelector(".del-reason");
  await press(why(), "지우기");
  assert.match(text(why()), /이유를 하나 골라 주세요/); assert.equal(posted(decide("h4")).length, 0);
  // a server that does not know this choice
  off = route("POST", decide("h4"), () => fail(400, "invalid_request"));
  await press(why(), "사실과 다름"); await press(why(), "지우기", 120); off();
  assert.match(notice(), /서버를 최신 판으로 올린 뒤/); assert.doesNotMatch(notice(), /invalid_request/);
  assert.match(text(why()), /지우지 못했어요\./, "the question stays open on its card, with the reason picked");
  assert.equal(btn(why(), "사실과 다름").getAttribute("aria-pressed"), "true"); assert.ok(![...why().querySelectorAll("button")].some((b) => b.disabled));
  app.dom.type(why().querySelector("textarea"), "둘 다 예전 일정");
  off = takes("maintenance", "POST", decide("h4"));
  await press(why(), "지우기", 120); off();
  assert.deepEqual([last(decide("h4")).decision, last(decide("h4")).reason_code, last(decide("h4")).reason], ["forget_both", "wrong", "둘 다 예전 일정"]);
});

test("a server from before its version was named offers no 둘 다 지우기 for a pair", async () => {
  const off = route("GET", "/healthz", () => ok({ status: "ok" }));
  try {
    waits = { ...none(), maintenance: [pair("i1", "contradiction", "m5", "m4")] };
    await app.click("#local-retry", 80); // reconnecting reads /healthz again
    app.$('.nav-item[data-menu="home"]').click(); await app.settle(120);
    assert.equal(app.$("#server-banner").hidden, false);
    assert.deepEqual(labels("i1"), ["위쪽만 남기기", "아래쪽만 남기기", "둘 다 두기"]);
    assert.equal(btn(await unfold("i1"), "둘 다 지우기"), undefined);
  } finally { off(); await app.click("#local-retry", 80); }
  assert.equal(app.$("#server-banner").hidden, true);
});

test("변경 제안 about one memory: keep it, fix it or delete it with the reason the check found", async () => {
  await show({ maintenance: [doubt("j1", { type: "invalidation", reason: "path_missing", memory: { id: "m3", revision: 1 } }), doubt("j2", { type: "invalidation", reason: "incorrect", memory: { id: "m7", revision: 1 } }),
    doubt("j3", { type: "rule_often_violated", keep: {}, retire: {}, reason: "자주 어겨요", memory: { id: "m2", revision: 1 }, evidence: { samples: 12, passed: 7 } }), doubt("j4", { type: "invalidation", reason: "outdated", memory: { id: "m1", revision: 9 } })] });
  const decide = (id) => `/v1/maintenance_proposals/${id}/decide`;
  assert.deepEqual(ids(), ["j1", "j2", "j3"], "a memory that changed since is not asked about");
  assert.match(text(card("j1")), /적힌 파일을 찾지 못했어요/); assert.match(text(card("j1")), /고치기로 경로를 바꿔 주세요/);
  assert.deepEqual(labels("j1"), ["그대로 두기", "고치기", "지우기"]);
  let off = takes("maintenance", "POST", decide("j1"));
  await press(card("j1"), "지우기", 120); off();
  assert.deepEqual([last(decide("j1")).decision, last(decide("j1")).reason_code, last(decide("j1")).expected_revision], ["forget", "stale", 1]);
  assert.match(notice(), /「지운 기억」에서 되살릴 수 있어요/);
  // 고치기 saves the memory itself
  off = route("POST", "/v1/capture", () => { drop("maintenance", "j2"); return ok({ items: [{ status: "accepted", memory_id: "fixed" }] }); });
  await press(card("j2"), "고치기"); await press(card("j2"), "고쳐서 저장");
  assert.equal(notice(), "바뀐 내용이 없었어요"); assert.equal(posted("/v1/capture").length, 0); assert.ok(card("j2").querySelector("textarea"));
  app.dom.type(card("j2").querySelector("textarea"), "새 내용이에요"); await press(card("j2"), "고쳐서 저장", 200); off();
  assert.match(JSON.stringify(last("/v1/capture")), /새 내용이에요/);
  assert.equal(posted(decide("j2")).length, 0); assert.ok(!card("j2"));
  // a rule that is often broken: the reason is the person's
  assert.match(text(card("j3")), /이 규칙을 자주 어겨요/); assert.match(text(card("j3")), /최근 12번 중 7번만 지켜졌어요/);
  await press(card("j3"), "지우기");
  assert.equal(posted(decide("j3")).length, 0);
  assert.ok(card("j3").querySelector(".del-reason"));
  await press(card("j3"), "지우기"); // the same button closes it again
  assert.equal(card("j3").querySelector(".del-reason"), null);
  off = takes("maintenance", "POST", decide("j3"));
  await press(card("j3"), "그대로 두기", 120); off();
  assert.deepEqual([last(decide("j3")).decision, last(decide("j3")).reason_code], ["dismiss", undefined]);
  assert.equal(notice(), "그대로 뒀어요.");
});

test("변경 제안 an agent asks for: most only record a yes, and emptying the memories needs the project id typed", async () => {
  await show({ maintenance: [change("k1", "memories_clear"), change("k2", "knowledge_page_edit", { target: "wiki-setup", revision: 3, params: { title: "Local setup", text: "Run make dev before tests." } }),
    change("k3", "space_config_change", { params: { retention_days: 30 } }), change("k4", "something_newer")] });
  const decide = (id) => `/v1/maintenance_proposals/${id}/decide`, project = home.state.scope.project_id;
  assert.deepEqual(ids(), ["k1", "k2", "k3"], "a change this app does not know is not shown half");
  assert.match(text(card("k1").querySelector(".rv-warn")), /되돌릴 수 없어요/);
  assert.deepEqual([labels("k1"), main("k1")], [["그대로 두기", "비우기"], ["그대로 두기"]]);
  const real = app.window.askTyped, asked = [];
  let typed = false, off = takes("maintenance", "POST", decide("k1"));
  app.window.askTyped = async (...a) => { asked.push(a); return typed; };
  try {
    await press(card("k1"), "비우기");
    assert.equal(posted(decide("k1")).length, 0);
    assert.match(asked[0][0], /프로젝트 ID를 그대로 적어/); assert.equal(asked[0][1], project);
    typed = true; await press(card("k1"), "비우기", 120);
    assert.deepEqual([last(decide("k1")).decision, last(decide("k1")).confirm], ["accept", project]);
    assert.equal(notice(), "기억을 비웠어요.");
  } finally { app.window.askTyped = real; off(); }
  assert.match(text(card("k2")), /위키 페이지 고치기/); assert.match(text(card("k2")), /바꿀 내용Run make dev before tests\./);
  assert.match(text(card("k3")), /retention_days: 30/);
  off = takes("maintenance", "POST", decide("k2"));
  await press(card("k2"), "좋아요", 120); off();
  assert.deepEqual([last(decide("k2")).decision, last(decide("k2")).confirm], ["accept", undefined]);
  assert.equal(notice(), "동의했다고 적어 뒀어요.");
});

test("AI 정리: a draft shows what changes, its memories open under 자세히, and it is decided here", async () => {
  await show({ notes: true });
  const cards0 = ids();
  assert.ok(cards0.some((id) => id.startsWith("digest:")) && cards0.some((id) => id.startsWith("obs:")), cards0.join(" "));
  const topic = home.state && cards0.find((id) => id.startsWith("digest:") && card(id).querySelector(".dg-line"));
  assert.ok(topic, "a line by line change");
  const fold = await unfold(topic);
  assert.match(text(fold), /바탕이 된 기억 \d+개/); assert.ok(fold.querySelectorAll(".rv-basis li").length > 0);
  assert.deepEqual(labels(topic), ["버리기", "저장"]);
  const path = `/v1/digests/${topic.slice(7)}/decide`;
  let off = route("POST", path, () => fail(403, "access_denied"));
  await press(card(topic), "저장", 120); off();
  assert.match(notice(), /승인할 수 없어요/); assert.ok(card(topic), "back again");
  off = route("POST", path, () => ok({}));
  await press(card(topic), "저장", 120); off();
  assert.equal(last(path).decision, "approve");
  assert.ok(!card(topic), "gone, though the preview server still lists it");
});

test("another screen opens one item: its tab, its card first, read on its own when the page does not hold it", async () => {
  await show({ candidates: [cand("l1"), cand("l2"), cand("l3")], conflicted: [clash("l4", "r1")] });
  const open = async (...a) => { home.go("todo", ...a); await app.settle(80); };
  await open("", "l3"); assert.deepEqual(ids(), ["l3", "l1", "l2"]);
  assert.equal(focused(), card("l3")); assert.equal(text(app.document.getElementById(card("l3").getAttribute("aria-labelledby"))), "새 내용 l3", "read out by its text");
  await open("", "l4"); assert.deepEqual(ids(), ["l4"], "a conflict lies on its own tab");
  await open("new", cand("l9", { text: "건네받은 기억" })); assert.equal(text(cards()[0].querySelector(".rv-text")), "건네받은 기억");
  let off = route("GET", "/v1/memory_candidates/l50?", () => ok(cand("l50", { text: "둘째 쪽 기억" })));
  await open("new", "l50"); off();
  assert.equal(ids()[0], "l50"); assert.equal(focused(), card("l50"));
  off = route("GET", "/v1/memory_candidates/l51?", () => ok(cand("l51", { status: "rejected" })));
  await open("new", "l51"); off();
  assert.equal(notice(), "이미 정한 기억이에요."); assert.ok(!card("l51"));
  off = route("GET", "/v1/memory_candidates/l52?", () => fail(500, "boom"));
  await open("new", "l52"); off();
  assert.equal(notice(), "기억을 불러오지 못했어요.");
  await open("conflict"); assert.deepEqual(ids(), ["l4"]);
  // those the page never held are decided like the rest; one that was decided elsewhere leaves instead of coming back for good
  await open("new");
  assert.deepEqual(ids(), ["l9", "l50", "l1", "l2", "l3"]);
  const offs = [route("POST", "/v1/memory_candidates/l9/review", () => ok({})), route("POST", "/v1/memory_candidates/l50/review", () => fail(409, "revision_conflict")),
    route("GET", "/v1/memory_candidates/l50?", () => ok(cand("l50", { status: "approved" })))];
  await press(card("l9"), "저장", 120); assert.ok(!card("l9"));
  await press(card("l50"), "저장", 120); assert.match(notice(), /이미 처리됐거나 다른 곳에서 바뀌었어요/); assert.deepEqual(ids(), ["l1", "l2", "l3"]);
  for (const o of offs) o();
});

test("many wait: twenty at a time, and old ones can be cleared together", async () => {
  await show({ candidates: Array.from({ length: 45 }, (_, i) => cand(`n${i}`, i > 41 ? { created_at: ago(40), updated_at: ago(40) } : {})) });
  assert.deepEqual([cards().length, chips()[0]], [20, "새 기억45"]);
  const more = () => btn(app.$(".rv"), "더 보기");
  later(); more().focus(); more().click(); await app.settle(); assert.equal(cards().length, 40);
  assert.equal(focused(), cards()[20], "the first of the new ones");
  btn(cards()[20], "버리기").click(); await app.settle(30); assert.equal(cards().length, 40, "a double click on 더 보기 decides nothing");
  await press(app.$(".rv"), "더 보기"); assert.equal(cards().length, 45); assert.equal(more(), undefined);
  const real = globalThis.ask, off = route("POST", "/v1/memory_candidates/expire", () => { waits.candidates.splice(42); return ok({ expired: [{}, {}, {}] }); });
  globalThis.ask = async () => true;
  try { await press(app.$(".rv"), "30일 지난 것 정리 3", 120); } finally { off(); if (real === undefined) delete globalThis.ask; else globalThis.ask = real; }
  assert.equal(notice(), "후보 3개를 정리했어요.");
  assert.equal(chips()[0], "새 기억42");
});

test("an account that may only read sees the cards without choices", async () => {
  await show({ candidates: [cand("o1")], maintenance: [pair("o2", "duplicate", "m1", "m2"), change("o3", "space_delete")] });
  const caps = home.state.caps;
  home.state.caps = { ...caps, actions: { ...caps.actions, review_decide: false } };
  try {
    home.go("todo", "new"); await app.settle(30);
    assert.deepEqual(labels("o1"), []);
    await unfold("o1"); assert.equal(card("o1").querySelector(".rv-picks"), null);
    home.go("todo", "tidy"); await app.settle(30); assert.deepEqual(labels("o2"), []);
    home.go("todo", "change"); await app.settle(30);
    assert.deepEqual(labels("o3"), []); assert.match(text(card("o3")), /사람만 정할 수 있어요/);
  } finally { home.state.caps = caps; }
});

test("another account or space starts clean: nothing typed, picked or opened for the earlier one is kept", async () => {
  await show({ candidates: [cand("p1", { reach_suggestion: { reach: "general", reason: "x" } })] });
  await press(card("p1"), "고치기"); app.dom.type(card("p1").querySelector("textarea"), "앞 사람이 쓰던 글");
  const scope = home.state.scope;
  home.state.scope = { ...scope, project_id: "elsewhere" };
  try {
    home.go("todo", "new"); await app.settle(30);
    assert.equal(card("p1").querySelector("textarea"), null);
    assert.doesNotMatch(text(app.$("#table")), /앞 사람이 쓰던 글/);
    assert.ok(!card("p1").querySelector(".rv-fold").open);
  } finally { home.state.scope = scope; }
});
