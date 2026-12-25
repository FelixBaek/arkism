// Run with: node --test desktop/ui/*.test.js
// 새 기억 확인 (modules/memoryReview.mjs): one list where every new memory shows in full and is saved, fixed or dropped in place.
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
require("./keep.js");
const dom = require("./testdata/fake-dom.cjs");

const text = (n) => n.textContent;
async function setup({ items = [], tab = "candidate", can = true, reply, parts = {} } = {}) {
  const { document } = dom.install();
  for (const f of ["./memory-evaluation.js", "./delete-reason.js", "./memory-time.js"]) { delete require.cache[require.resolve(f)]; require(f); }
  const h = dom.helpers(document), table = h.el("div"), controls = h.el("div"); table.id = "table"; controls.id = "controls";
  document.body.append(controls, table);
  const sent = [], notices = [], gone = [], reads = { reload: 0 };
  const state = { view: "memories", scope: { workspace_id: "w" }, selected: null, reviewSort: "risk", candidateTotal: items.length, caps: { actions: { review_decide: can } }, data: { candidates: [...items], conflicted: [], memories: [], maintenance: null } };
  const memory = { memTab: tab, query: "", kind: "all" };
  const env = { document, h, table, controls, sent, notices, gone, state, memory, items: [...items], reads, reply: reply || (() => ({})) };
  const deps = {
    state, memory, generation: 1, $: h.$, el: h.el, button: h.button, icon: h.icon, raw: h.raw,
    kindLabel: (k) => `종류:${k}`, riskLabel: () => "위험도 주의", withAgent: () => "대화 · Codex", ago: () => "10월 1일", memRepo: (c) => c.repo || "", query: () => "w=w",
    go: (view, to) => { gone.push([view, to]); state.view = view; memory.memTab = to; }, render: () => { env.review.draw(); },
    notice: (t, act) => notices.push([t, act]), originals: { sourceDetails: (box) => box.append(h.el("p", "", "원문 줄")) },
    overview: { review: () => ({ contextBox: () => null, dreamItems: () => [], dreamKey: () => "", ...parts }) },
    request: async (path, opts) => { const body = opts?.body && JSON.parse(opts.body); sent.push([path, body]); return env.reply(path, body); }
  };
  env.deps = deps;
  const lists = { source: () => env.items.filter((c) => !memory.query || c.text.includes(memory.query)), page: (x) => x, more: () => {}, complete: () => true, kinds: () => ({ user: 2, project: 1 }), staleButton: () => [],
    select: (label, options, value, pick) => { const s = h.el("select"); s.setAttribute("aria-label", label); s.addEventListener("change", () => pick(s.value)); return s; },
    reload: async () => { reads.reload++; await env.onReload?.(); } };
  const { createMemoryReview } = await import("./modules/memoryReview.mjs");
  env.review = createMemoryReview(deps, lists);
  env.start = () => { controls.replaceChildren(env.review.controls()); env.review.draw(); };
  env.cards = () => table.querySelectorAll(".mr-card");
  env.press = async (label, root) => { const b = dom.buttons(root, label)[0]; assert.ok(b, `button ${label}`); b.click(); await dom.flush(); return b; };
  env.later = (ms = 5000) => { const real = Date.now; Date.now = () => real() + ms; env.after = () => { Date.now = real; }; }; // past the click hold
  return env;
}
const cand = (id, extra = {}) => ({ id, revision: 1, kind: "user", status: "candidate", text: `기억 ${id}`, tags: [], ...extra });
const reviews = (env) => env.sent.filter(([p]) => /\/review$/.test(p));

test("every card shows the whole text, where it came from in one line, and its three buttons", async () => {
  const long = "아주 긴 문장 ".repeat(60).trim();
  const env = await setup({ items: [cand("a", { text: long, repo: "o/orbit" }), cand("b")] });
  env.start();
  const [a] = env.cards();
  assert.equal(text(a.querySelector(".mr-text")), long, "nothing is cut");
  assert.equal(text(a.querySelector(".mr-from")), "대화 · Codex · 10월 1일 · orbit");
  assert.deepEqual(a.querySelectorAll(".mr-body button").map(text), ["저장", "고치기", "버리기"]);
  assert.ok(dom.buttons(a, "저장")[0].classList.contains("primary"));
  assert.equal(env.document.querySelectorAll("dialog").length, 0, "no window");
});

test("a sentence that reads like an order to the AI is marked, leads with 버리기 and cannot be ticked", async () => {
  const env = await setup({ items: [cand("bad", { tags: ["review:instruction_like"] }), cand("rule", { tags: ["rule:always"] }), cand("ok")] });
  env.start();
  const [bad, rule, ok] = env.cards();
  assert.match(text(bad.querySelector(".mr-warn")), /명령하는 문장처럼 보여요/);
  const buttons = bad.querySelectorAll(".mr-body button");
  assert.deepEqual(buttons.map(text), ["버리기", "고치기", "저장"]);
  assert.ok(buttons[0].classList.contains("primary") && !buttons[2].classList.contains("primary"));
  assert.equal(bad.querySelector("input[type=checkbox]"), null);
  assert.match(text(rule.querySelector(".mr-warn")), /규칙이에요/);
  assert.equal(ok.querySelector(".mr-warn"), null);
  const all = env.controls.querySelector("input"); all.checked = true; dom.fire(all, "change");
  assert.match(text(env.controls), /선택한 1개 저장/, "모두 선택 leaves the order and the rule for a person to read");
});

test("저장 sends one review and moves on; a second click on the card that moved up decides nothing", async () => {
  const env = await setup({ items: [cand("a"), cand("b"), cand("c")], reply: () => ({ id: "a", revision: 2 }) });
  env.start();
  await env.press("저장", env.cards()[0]);
  assert.deepEqual(env.cards().map((n) => n.dataset.id), ["b", "c"]);
  assert.equal(env.document.activeElement, env.cards()[0], "the next card has the focus, not one of its buttons");
  assert.equal(env.state.candidateTotal, 2, "the count follows at once");
  await env.press("저장", env.cards()[0]); // the double click
  assert.equal(reviews(env).length, 1);
  assert.deepEqual([reviews(env)[0][0], reviews(env)[0][1].action, reviews(env)[0][1].expected_revision], ["/v1/memory_candidates/a/review", "approve", 1]);
  assert.ok(reviews(env)[0][1].operation_id);
  env.later(); try { await env.press("저장", env.cards()[0]); } finally { env.after(); }
  assert.equal(reviews(env).length, 2, "after the pause it works again");
});

test("저장 취소 takes the saved memory back; 버리기 offers no undo because the server has none", async () => {
  const env = await setup({ items: [cand("a"), cand("b")], reply: (p) => /\/review$/.test(p) ? { id: "a", revision: 2 } : {} });
  env.start();
  await env.press("저장", env.cards()[0]);
  const [said, act] = env.notices.at(-1);
  assert.equal(said, "저장했어요."); assert.equal(act[0], "저장 취소");
  act[1](); await dom.flush();
  const back = env.sent.find(([p]) => p === "/v1/memories/a/transition");
  assert.deepEqual([back[1].status, back[1].expected_revision], ["rejected", 2]);
  assert.match(env.notices.at(-1)[0], /저장을 취소했어요/);
  env.later(); try {
    await env.press("버리기", env.cards()[0]);
    assert.match(text(env.cards()[0]), /되돌릴 수 없어요/);
    assert.equal(reviews(env).length, 1, "asking sends nothing");
    env.after(); env.later(6000);
    await env.press("중복", env.cards()[0]);
  } finally { env.after(); }
  assert.deepEqual([reviews(env)[1][1].action, reviews(env)[1][1].reason_code], ["reject", "duplicate"]);
  assert.deepEqual(env.notices.at(-1), ["버렸어요.", undefined]);
  assert.match(text(env.table), /확인할 새 기억이 없어요/);
});

test("a held Enter or a double click on 버리기 never picks a reason", async () => {
  const env = await setup({ items: [cand("a"), cand("b")] });
  env.start();
  const card = env.cards()[0], drop = dom.buttons(card, "버리기")[0], held = (at) => !at.dispatchEvent(new dom.Event("keydown", { bubbles: true, key: "Enter", repeat: true }));
  dom.fire(drop, "keydown", { key: "Enter" }); drop.click();
  const reasons = card.querySelector(".mr-why"), first = reasons.querySelector("button");
  assert.equal(env.document.activeElement, reasons, "the group has the focus, not a reason");
  first.click(); await dom.flush();
  assert.equal(reviews(env).length, 0, "the second click of a double click is dropped");
  assert.ok(held(first), "a repeat presses nothing");
  for (const label of ["저장", "고치기"]) assert.ok(held(dom.buttons(env.cards()[1], label)[0]), `held Enter on ${label}, also on the next card`);
  env.later(); try { await env.press("고치기", env.cards()[1]); } finally { env.after(); }
  const box = env.cards()[1].querySelector("textarea");
  assert.ok(held(box), "the Enter that opened the box adds no lines to it");
  assert.ok(held(dom.buttons(env.cards()[1], "고쳐서 저장")[0]));
  dom.fire(box, "keydown", { key: "Enter" }); assert.ok(!held(box), "an Enter begun in the box repeats there");
});

test("고쳐서 저장 after a change elsewhere shows the new text beside the typed one and says so", async () => {
  const env = await setup({ items: [cand("a")], reply: () => { throw new Error("revision_conflict"); } });
  env.onReload = () => { env.items = [cand("a", { revision: 2, text: "남이 바꾼 글" })]; env.review.draw(); };
  env.start();
  await env.press("고치기", env.cards()[0]); dom.input(env.cards()[0].querySelector("textarea"), "내가 고친 글");
  assert.equal(env.cards()[0].querySelector(".mr-text").hidden, true);
  await env.press("고쳐서 저장", env.cards()[0]); await dom.flush();
  const card = env.cards()[0];
  assert.equal(text(card.querySelector(".mr-text")), "남이 바꾼 글"); assert.equal(card.querySelector(".mr-text").hidden, false);
  assert.equal(card.querySelector("textarea").value, "내가 고친 글");
  assert.match(text(card.querySelector(".mr-err")), /다른 곳에서 바뀌었어요/);
  env.reply = () => ({ id: "a", revision: 3 });
  await env.press("고쳐서 저장", card);
  assert.deepEqual([reviews(env)[1][1].expected_revision, reviews(env)[1][1].content], [2, "내가 고친 글"]);
});

test("고치기 edits in the card, keeps the typed text through a refresh and saves the new wording", async () => {
  const env = await setup({ items: [cand("a", { classification: { verdict: { action: "fix", text: "AI가 다듬은 글" } } }), cand("b")] });
  env.start();
  await env.press("고치기", env.cards()[0]);
  const box = env.cards()[0].querySelector("textarea");
  assert.equal(box.value, "AI가 다듬은 글", "starts from the AI wording when it advises a fix");
  assert.equal(env.document.activeElement, box);
  dom.input(box, "내가 고친 글");
  env.items = env.items.map((c) => ({ ...c })); env.review.draw(); // a sync brings new objects of the same revision
  assert.equal(env.cards()[0].querySelector("textarea"), box, "same card, same box");
  env.memory.query = "기억 b"; env.review.draw(); env.memory.query = ""; env.review.draw();
  assert.equal(env.cards()[0].querySelector("textarea").value, "내가 고친 글", "a search does not lose it");
  await env.press("고쳐서 저장", env.cards()[0]);
  assert.deepEqual([reviews(env)[0][1].action, reviews(env)[0][1].content], ["edit_approve", "내가 고친 글"]);
});

test("a refresh keeps the cards, the ticks and the focus; only a changed memory is drawn again", async () => {
  const env = await setup({ items: [cand("a"), cand("b"), cand("c")] });
  env.start();
  const [a, b] = env.cards(); const tick = a.querySelector("input"); tick.checked = true; dom.fire(tick, "change");
  dom.buttons(b, "고치기")[0].focus();
  const focused = env.document.activeElement;
  env.items = [cand("a", { revision: 2, text: "바뀐 글" }), { ...env.items[1] }, { ...env.items[2] }]; env.review.draw();
  assert.equal(env.cards()[1], b); assert.equal(env.document.activeElement, focused);
  assert.equal(text(env.cards()[0].querySelector(".mr-text")), "바뀐 글");
  assert.equal(env.cards()[0].querySelector("input").checked, false, "a changed memory has to be read again before it is ticked");
});

test("선택한 N개 저장 sends exactly the ticked ones, in calls of 20, also those a search hides", async () => {
  const items = Array.from({ length: 45 }, (_, i) => cand(`c${i}`));
  const env = await setup({ items, reply: (p, b) => /review_batch$/.test(p) ? { items: b.items.map((x, index) => ({ index, status: x.id === "c3" ? 409 : 200, ...(x.id === "c3" ? { code: "revision_conflict" } : { record: { id: x.id, revision: 2 } }) })) } : {} });
  env.start();
  for (const n of env.cards().slice(0, 41)) { const t = n.querySelector("input"); t.checked = true; dom.fire(t, "change"); }
  env.memory.query = "기억 c44"; env.review.draw();
  assert.equal(env.cards().length, 1);
  const save = dom.buttons(env.controls, "선택한 41개 저장")[0]; assert.ok(save && !save.disabled);
  save.click(); await dom.flush(60);
  const batches = env.sent.filter(([p]) => /review_batch$/.test(p)).map(([, b]) => b.items);
  assert.deepEqual(batches.map((b) => b.length), [20, 20, 1]);
  assert.deepEqual(batches.flat().map((x) => x.id), items.slice(0, 41).map((c) => c.id));
  assert.ok(batches.flat().every((x) => x.action === "approve" && x.expected_revision === 1));
  assert.equal(env.notices.at(-1)[0], "40개를 저장했어요. 1개는 다른 곳에서 바뀌어 저장하지 않았어요.");
  assert.equal(env.notices.at(-1)[1][0], "저장 취소");
});

test("a ticked memory with a suggested reach is sent on its own, so the reach is not lost", async () => {
  const env = await setup({ items: [cand("a", { reach_suggestion: { reach: "general", reason: "어디서나 맞아요" } }), cand("b")],
    reply: (p, b) => /review_batch$/.test(p) ? { items: b.items.map((x, index) => ({ index, status: 200, record: { id: x.id, revision: 2 } })) } : { id: "a", revision: 2 } });
  env.start();
  assert.match(text(env.cards()[0]), /쓰는 범위: 범용/, "what 저장 also sets is on the card");
  const all = env.controls.querySelector("input"); all.checked = true; dom.fire(all, "change");
  await env.press("선택한 2개 저장", env.controls); await dom.flush(20);
  assert.equal(reviews(env)[0][1].reach, "general");
  assert.deepEqual(env.sent.find(([p]) => /review_batch$/.test(p))[1].items.map((x) => x.id), ["b"]);
  assert.equal(env.notices.at(-1)[0], "2개를 저장했어요.");
});

test("선택 저장 sends the text typed in an open card, and leaves out an emptied one", async () => {
  const env = await setup({ items: [cand("a"), cand("b"), cand("c")], reply: (p, b) => /review_batch$/.test(p) ? { items: b.items.map((x, index) => ({ index, status: 200, record: { id: x.id, revision: 2 } })) } : { id: "a", revision: 2 } });
  env.start();
  const all = env.controls.querySelector("input"); all.checked = true; dom.fire(all, "change");
  await env.press("고치기", env.cards()[0]); dom.input(env.cards()[0].querySelector("textarea"), "내가 고친 글");
  await env.press("고치기", env.cards()[1]); dom.input(env.cards()[1].querySelector("textarea"), "  ");
  await env.press("선택한 2개 저장", env.controls); await dom.flush(20);
  assert.deepEqual([reviews(env).length, reviews(env)[0][1].action, reviews(env)[0][1].content], [1, "edit_approve", "내가 고친 글"]);
  assert.deepEqual(env.sent.find(([p]) => /review_batch$/.test(p))[1].items.map((x) => x.id), ["c"]);
  assert.equal(env.notices.at(-1)[0], "2개를 저장했어요.");
  assert.deepEqual(env.cards().map((n) => n.dataset.id), ["b"]);
});

test("a batch tells a change elsewhere from a failure, and a failure keeps its tick", async () => {
  const codes = { a: [409, "revision_conflict"], b: [403, "access_denied"] };
  const env = await setup({ items: [cand("a"), cand("b"), cand("c")], reply: (p, b) => ({ items: b.items.map((x, index) => codes[x.id] ? { index, status: codes[x.id][0], code: codes[x.id][1] } : { index, status: 200, record: { id: x.id, revision: 2 } }) }) });
  env.start();
  const all = env.controls.querySelector("input"); all.checked = true; dom.fire(all, "change");
  await env.press("선택한 3개 저장", env.controls); await dom.flush(20);
  assert.equal(env.notices.at(-1)[0], "1개를 저장했어요. 1개는 다른 곳에서 바뀌어 저장하지 않았어요. 1개는 저장하지 못했어요. 이 계정은 이 작업을 할 수 없어요.");
  assert.deepEqual(env.cards().map((n) => [n.dataset.id, n.querySelector("input").checked]), [["a", false], ["b", true]]);
});

test("a failed save stays on the card in plain words, never as a server code", async () => {
  const env = await setup({ items: [cand("a")], reply: () => { throw new Error("access_denied"); } });
  env.start();
  await env.press("저장", env.cards()[0]);
  assert.equal(env.cards().length, 1);
  assert.equal(text(env.cards()[0].querySelector(".mr-err")), "처리하지 못했어요. 이 계정은 이 작업을 할 수 없어요.");
  assert.equal(dom.buttons(env.cards()[0], "저장")[0].disabled, false);
  env.reply = () => { throw new Error("revision_conflict"); };
  await env.press("저장", env.cards()[0]);
  assert.match(text(env.cards()[0]), /이미 처리됐거나/); assert.equal(env.reads.reload, 1);
});

test("a reader without review rights sees the text and no buttons", async () => {
  const env = await setup({ items: [cand("a")], can: false });
  env.start();
  assert.equal(env.cards()[0].querySelectorAll("button, input").length, 0);
  assert.equal(env.controls.querySelectorAll("button, input").length, 0);
  assert.match(text(env.cards()[0]), /기억 a/);
});

test("자세히 holds the AI view, the dates and the source, and opens in the card", async () => {
  const env = await setup({ items: [cand("a", { summary: "두 번 말했어요", occurred: { from: "2026-10-01T00:00:00Z", to: "2026-10-02T00:00:00Z" }, classification: { by: "ai", dup_hint: "m1", verdict: { action: "discard", reason: "한 번뿐인 일이에요" }, semantic: [{ check: "no_additions", ok: false, note: "‘항상’이 원문에 없어요" }] } })] });
  env.state.data.memories = [{ id: "m1", text: "비슷한 옛 기억" }];
  env.start();
  const card = env.cards()[0], more = card.querySelector("details");
  assert.match(text(card), /이미 있는 기억과 비슷해요: 비슷한 옛 기억/); assert.match(text(card), /AI 의견: 버리기 추천/);
  assert.doesNotMatch(text(card), /한 번뿐인 일이에요/);
  more.open = true; dom.fire(more, "toggle");
  for (const re of [/한 번뿐인 일이에요/, /원문에 없는 말을 더했어요/, /두 번 말했어요/, /일어난 때/]) assert.match(text(more), re);
  await env.press("원문 보기", more);
  assert.match(text(more), /원문 줄/);
  await env.press("AI에게 다시 보게 하기", more);
  assert.ok(env.sent.some(([p]) => p === "/v1/memory_candidates/a/reclassify"));
  const day = more.querySelector("input[type=date]"); day.value = ""; dom.fire(day, "change"); more.querySelectorAll("input[type=date]")[1].value = ""; dom.fire(more.querySelectorAll("input[type=date]")[1], "change");
  await env.press("저장", card);
  assert.deepEqual(reviews(env)[0][1].occurred, {}, "an emptied date is sent as empty");
});

test("AI 도움 recommends, can be cancelled and tells the server whether it was followed (#466)", async () => {
  const env = await setup({ items: [cand("a"), cand("b")] });
  let answer; window.ArkismAIChat = { field: () => {}, kit: { assist: (_k, _p, o) => new Promise((ok, no) => { answer = ok; o.signal.addEventListener("abort", () => no(Object.assign(new Error("x"), { code: "cancelled" }))); }), assistError: () => "x", parseJSON: JSON.parse } };
  try {
    env.start();
    const card = env.cards()[0], more = card.querySelector("details"); more.open = true; dom.fire(more, "toggle");
    await env.press("AI 도움", more); await env.press("취소", more);
    assert.match(text(more), /AI 도움을 취소했어요/);
    await env.press("다시 시도", more); answer({ status: "done", output: '{"pick":"reject","reason":"한 번뿐이에요"}' }); await dom.flush();
    assert.match(text(more), /AI 추천: 버리기 한 번뿐이에요/);
    assert.equal(reviews(env).length, 0, "advice decides nothing");
    await env.press("저장", card);
    assert.deepEqual(env.sent.find(([p]) => p === "/v1/decisions")[1].kind, "ai_help_discarded");
  } finally { delete window.ArkismAIChat; }
});

test("another entrance opens the list with that memory first, even past the loaded page; a conflict goes to its own tab", async () => {
  const env = await setup({ items: [cand("a")] });
  env.start();
  env.review.open(cand("far", { text: "멀리 있는 기억" }));
  assert.deepEqual(env.gone.at(-1), ["memories", "candidate"]);
  assert.deepEqual(env.cards().map((n) => n.dataset.id), ["far", "a"]);
  assert.equal(env.document.activeElement, env.cards()[0]);
  const search = Object.assign(env.h.el("input"), { id: "search", value: "기억 a" }); env.document.body.append(search);
  env.memory.query = "기억 a";
  env.review.open(cand("other"));
  assert.deepEqual([env.memory.query, search.value, env.cards()[0].dataset.id], ["", "", "other"], "an old search does not hide it");
  env.items = []; env.deps.overview = { review: () => ({ conflictPanel: (c, into) => into.append(env.h.el("p", "", `두 기억 ${c.id}`)) }) };
  env.review.open(cand("x", { conflict_id: "k", status: "conflicted" }));
  assert.deepEqual(env.gone.at(-1), ["memories", "conflicted"]);
  assert.match(text(env.table), /두 기억 x/);
});

test("정리 제안 draws each proposal in the same list and drops it once decided", async () => {
  const items = [{ id: "p1", text: "하나로 합치기", dream: { revision: 1 } }, { id: "p2", text: "비우기", dream: { revision: 1 } }]; let done;
  const env = await setup({ tab: "proposals", parts: { dreamItems: () => items, dreamDecision: (c, d) => { done ||= d; const p = document.createElement("p"); p.textContent = c.text; return [p]; } } });
  env.start();
  assert.deepEqual(env.cards().map(text), ["하나로 합치기", "비우기"]);
  done(); await dom.flush();
  assert.deepEqual(env.cards().map(text), ["비우기"]);
});

test("a new connection forgets ticks and typed text", async () => {
  const env = await setup({ items: [cand("a")] });
  env.start(); await env.press("고치기", env.cards()[0]); dom.input(env.cards()[0].querySelector("textarea"), "이전 서버의 글");
  env.deps.generation = 2; env.review.draw();
  assert.equal(env.cards()[0].querySelector("textarea"), null);
});
