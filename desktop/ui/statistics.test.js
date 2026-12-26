// 설정 › 통계 (statistics.js) and the counts it shares with 사용량 › 결정 (decision-counts.js), drawn into a DOM stand-in.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("fs");
const path = require("path");
const fake = require("./testdata/fake-dom.cjs");
const { document } = fake.install();
const dom = fake.helpers(document), { flush } = fake, text = (n) => n.textContent;
require("./keep.js");
require("./failure.js");
require("./memory-management.js");
require("./delete-reason.js");
require("./decision-counts.js");
require("./statistics.js");
const counts = globalThis.ArkismDecisionCounts;
const r = (kind, reason_code, count, period = "2026-10-10") => ({ period, kind, reason_code, count });
const reply = (rows, over = {}) => ({ authority: "data_only_untrusted", period: "day", from: "2026-09-13", detailed_since: "2026-09-01", first_day: "2026-09-13", rows, ...over });
const stats = { memories: { total: 400, by_status: { active: 1356 } }, pending_candidates: 31 };
const settle = async () => { for (let i = 0; i < 6; i++) await flush(); };

// app.js segment(): a tablist of buttons
function segment(tabs, current, onPick) {
  const s = dom.el("div", "segment"); s.setAttribute("role", "tablist");
  for (const [key, label] of tabs) { const b = dom.button(label, "tab", null, () => onPick(key)); b.setAttribute("role", "tab"); b.setAttribute("aria-selected", String(key === current)); s.append(b); }
  return s;
}
function mk(answer) {
  const state = { server: "s", scope: { project_id: "p" } }, calls = [];
  const v = { answer, stats };
  const page = globalThis.ArkismStatistics({ state, el: dom.el, button: dom.button, segment, query: (o) => new URLSearchParams(o || {}).toString(),
    request: async (path) => { calls.push(path); const a = path.startsWith("/v1/stats") ? v.stats : typeof v.answer === "function" ? v.answer(path) : v.answer; if (a instanceof Error) throw a; return a; } });
  const draw = () => { v.root = dom.el("div"); v.root.append(...page.tab()); return v.root; };
  const asked = () => calls.filter((c) => c.startsWith("/v1/decisions"));
  return Object.assign(v, { page, state, calls, draw, asked, pick: async (label) => { v.root.querySelectorAll("button").find((b) => text(b) === label).click(); await settle(); },
    rows: () => v.root.querySelectorAll(".st-row").map((n) => [text(n.querySelector(".st-name").children[0]), text(n.querySelector(".st-num")), text(n.querySelector(".st-auto"))].join("|")) });
}

test("each kind lands in one row, what happened by itself apart, and one act is not shown twice", async () => {
  const v = mk(reply([r("candidate_approve", "", 5), r("candidate_approve", "", 2, "2026-10-11"), r("candidate_approve", "automatic", 31), r("candidate_approve", "ordered", 4), r("candidate_approve", "by_hand", 3),
    r("candidate_approve", "proposal", 9), r("candidate_reject", "proposal", 9), r("merge_accept", "same_meaning", 2), r("dreaming_accept", "automatic", 6), r("candidate_edit_approve", "", 1), r("candidate_edit_approve", "automatic", 2), r("candidate_reject", "automatic", 8),
    r("memory_edited", "text", 3), r("memory_edited", "tags", 1), r("memory_deleted", "wrong", 1234), r("dreaming_undone", "approve", 1), r("memory_restored", "", 1), r("dreaming_undone", "promote_skill", 1),
    r("memory_archived", "automatic", 2), r("memory_expired", "automatic", 6), r("candidate_expired", "", 1), r("dreaming_forget_both", "stale", 1), r("skill_trashed", "", 1), r("skill_restored", "", 1), r("skill_routed", "rules", 50), r("some_new_kind", "", 8)]));
  v.draw(); await settle();
  assert.deepEqual(v.rows(), ["검토에서 저장한 것|7|", "자동으로 저장한 것|33|", "고쳐서 저장한 것|1|", "바로 저장한 것|4|", "직접 적은 것|3|", "버린 것|0|", "자동으로 버린 것|8|", "수정한 것|4|", "지운 것|1,234|", "되돌린 것|2|", "기한이 지난 것|7|", "보관한 것|2|",
    "받아들인 것|2|자동 6건", "지우기로 한 것|1|", "휴지통에 넣은 것|1|", "휴지통에서 되돌린 것|2|"]);
  assert.deepEqual(v.root.querySelectorAll("h2").map(text), ["기억", "정리 제안", "스킬"]);
  assert.match(text(v.root), /자동은 Arkism이 스스로 한 일이에요/);
  assert.match(text(v.root), /지금 저장된 기억1,356검토를 기다리는 기억31/);
  assert.doesNotMatch(text(v.root), /부터 셌어요|업데이트한 뒤/, "counted in full over the whole period");
});

test("every kind the page names in a group has words on 사용량 too", () => {
  for (const kind of ["memory_deleted", "memory_edited", "memory_restored", "memory_erased", "memory_expired", "memory_archived", "dreaming_undone", "skill_version_approved", "skill_improvement_approved"]) {
    assert.ok(counts.KINDS[kind], kind); assert.ok(counts.rowOf(kind, ""), kind);
  }
  // the codes the server gives with them: how it came about, what changed, why it went (removal.go), what a dream step did (dream*.go)
  for (const code of ["automatic", "ordered", "by_hand", "imported", "proposal", "text", "replaced", "tags", "reach", "expiry", "review_due", "erased", "cleared", "expired",
    "stale", "changed", "unused", "wrong", "duplicate",
    "approve", "edit_approve", "reject", "supersede", "expire", "archive", "resolve", "merge", "insight", "relate", "promote_skill", "demote_skill", "instant"]) {
    assert.match(counts.REASONS[code] || code, /[가-힣]/, code);
  }
});

// The codes come from the server's own lists, so a new one without words fails here.
test("why a suggestion was made and how a pair was settled have words, and both orders of a pair are one", () => {
  const go = (file) => fs.readFileSync(path.join(__dirname, "../../internal/memory", file), "utf8");
  const names = (file, from, each) => { const at = go(file).split(from)[1]; assert.ok(at, `${file}: ${from}`); return [...at.split(/\n\}|\}\n/)[0].matchAll(each)].map((m) => m[1]); };
  const codes = { merge: names("merge_proposals.go", "mergeReasonCodes = []string{", /"(\w+)"/g), tidy: names("maintenance.go", "maintenanceReasons = []string{", /"(\w+)"/g), doubt: names("maintenance.go", "invalidationReasons  = []string{", /"(\w+)"/g),
    change: names("maintenance_change.go", "var changeActions = map[string]changeSpec{", /^\t"(\w+)":/gm), pair: names("conflict.go", "var resolutionWinner = map[string]int{", /"(\w+)":/g), signal: ["low_pass_rate"] };
  assert.deepEqual(Object.values(codes).map((list) => list.length > 0), [true, true, true, true, true, true]);
  for (const [from, list] of Object.entries(codes)) for (const code of list) {
    const [{ reason }] = counts.sums([r("conflict_resolved", code, 1)]);
    assert.match(counts.REASONS[reason] || code, /[가-힣]/, `${from}: ${code}`);
  }
  assert.deepEqual(counts.sums([r("conflict_resolved", "first_supersedes_second", 2), r("conflict_resolved", "second_supersedes_first", 3)]).map((x) => x.count), [5]);
});

test("the period is picked without losing the buttons, and 전체 falls back to a year on an older server", async () => {
  const v = mk(reply([]));
  v.draw(); await settle();
  assert.deepEqual(v.asked(), ["/v1/decisions/summary?period=day&days=30"]);
  const buttons = v.root.querySelectorAll("button");
  assert.deepEqual(buttons.map((b) => [text(b), b.getAttribute("aria-selected")]), [["7일", "false"], ["30일", "true"], ["90일", "false"], ["전체", "false"]]);
  await v.pick("7일");
  assert.equal(v.asked().at(-1), "/v1/decisions/summary?period=day&days=7");
  assert.ok(v.root.querySelectorAll("button")[0] === buttons[0], "the same button keeps the focus");
  assert.equal(buttons[0].getAttribute("aria-selected"), "true"); assert.equal(buttons[1].getAttribute("aria-selected"), "false");
  await v.pick("7일");
  assert.equal(v.asked().length, 2, "the period already shown is not asked for again");
  v.answer = (path) => (path.endsWith("days=3660") ? new Error("invalid_request") : reply([r("candidate_approve", "", 4)], { detailed_since: undefined }));
  await v.pick("전체");
  assert.deepEqual(v.asked().slice(-2), ["/v1/decisions/summary?period=month&days=3660", "/v1/decisions/summary?period=month&days=366"]);
  assert.equal(v.rows()[0], "검토에서 저장한 것|4|");
  assert.match(text(v.root), /수정, 지움, 되돌림, 스킬 승인은 서버를 업데이트한 뒤부터 세요.*그 전에는 자동으로 저장하거나 버린 것/);
});

test("a period that began before deletes were counted says since when", async () => {
  const v = mk(reply([r("candidate_approve", "", 4, "2026-10-01"), r("memory_deleted", "", 1)], { detailed_since: "2026-10-09", first_day: "2026-10-01" }));
  v.draw(); await settle();
  assert.match(text(v.root), /수정, 지움, 되돌림, 스킬 승인은 2026년 10월 9일부터 셌어요\.그 전에는 자동으로 저장하거나 버린 것, 말하거나 직접 적어 저장한 것도 ‘검토에서 저장한 것’과 ‘버린 것’에 함께 들어 있어요/);
  // A new install: nothing was counted before, though the month a row belongs to began earlier.
  v.answer = reply([r("candidate_approve", "", 4, "2026-10-01")], { detailed_since: "2026-10-09", first_day: "2026-10-09" });
  await v.pick("전체");
  assert.doesNotMatch(text(v.root), /부터 셌어요|그 전에는/);
  // Only a server that does not send the day is an old one.
  v.answer = reply([r("skill_routed", "rules", 4)], { detailed_since: "" });
  await v.pick("7일");
  assert.doesNotMatch(text(v.root), /부터 셌어요|업데이트한 뒤|그 전에는/);
});

test("when nothing is told apart as automatic, no note explains 자동", async () => {
  const v = mk(reply([r("memory_expired", "automatic", 6), r("candidate_expired", "automatic", 24), r("candidate_approve", "", 3), r("candidate_approve", "automatic", 5), r("candidate_reject", "automatic", 2)]));
  v.draw(); await settle();
  assert.ok(v.rows().includes("기한이 지난 것|30|"), v.rows().join());
  assert.deepEqual(v.rows().slice(0, 4), ["검토에서 저장한 것|3|", "자동으로 저장한 것|5|", "버린 것|0|", "자동으로 버린 것|2|"]);
  assert.doesNotMatch(text(v.root), /자동은|자동 \d/);
  assert.equal(v.root.querySelectorAll(".st-bar .auto").length, 0);
  v.answer = reply([r("dreaming_accept", "same_meaning", 2), r("dreaming_accept", "automatic", 6)]); // a row that holds both
  await v.pick("7일");
  assert.ok(v.rows().includes("받아들인 것|2|자동 6건")); assert.match(text(v.root), /자동은 Arkism이 스스로 한 일이에요/);
  assert.ok(!v.rows().some((n) => /^자동으로/.test(n)), "a row of nothing stays away");
});

test("a refusal replaces the numbers, and signing out forgets them", async () => {
  const v = mk(reply([r("memory_deleted", "", 9)]));
  v.draw(); await settle();
  const real = Date.now;
  try {
    for (const [code, status] of [["access_denied", 403], ["HTTP 401", 401]]) {
      v.answer = Object.assign(new Error(code), { status });
      Date.now = () => real() + 60000;
      v.draw(); await settle();
      assert.ok(!v.rows().length, "another account's numbers stay"); assert.match(text(v.root), /통계를 불러오지 못했어요/);
      v.answer = reply([r("memory_deleted", "", 9)]); Date.now = real;
      v.page.reset(); v.draw(); await settle();
      assert.ok(v.rows().includes("지운 것|9|"));
    }
  } finally { Date.now = real; }
  let late; v.answer = () => new Promise((done) => { late = done; });
  v.page.reset();
  assert.ok(!v.rows().length); assert.ok(v.root.querySelector(".st-nows").hidden);
  v.draw(); await settle();
  assert.match(text(v.root), /불러오는 중/);
  v.page.reset(); // signed out while the answer is on its way
  late(reply([r("memory_deleted", "", 99)])); await settle();
  assert.ok(!v.rows().length);
});

test("loading, nothing yet, an old server and a failure each say so", async () => {
  const v = mk(reply([]));
  v.draw();
  assert.match(text(v.root), /불러오는 중/); assert.equal(v.root.querySelector(".st-body").getAttribute("aria-busy"), "true");
  await settle();
  assert.deepEqual(v.rows(), ["검토에서 저장한 것|0|", "버린 것|0|", "수정한 것|0|", "지운 것|0|"]);
  assert.match(text(v.root), /이 기간에는 아직 없어요/); assert.equal(v.root.querySelector(".st-body").getAttribute("aria-busy"), "false");

  v.answer = new Error("HTTP 404"); v.stats = new Error("HTTP 404");
  await v.pick("90일");
  assert.match(text(v.root), /이 서버는 아직 통계를 세지 않아요/); assert.ok(v.root.querySelector(".st-nows").hidden);

  v.answer = new Error("server_unreachable");
  await v.pick("7일");
  assert.match(text(v.root), /통계를 불러오지 못했어요 \(서버에 닿지 못했어요\)/);
  v.answer = reply([r("memory_deleted", "", 2)]); v.stats = stats;
  await v.pick("다시 시도");
  assert.ok(v.rows().includes("지운 것|2|"));

  v.answer = { rows: [] };
  await v.pick("30일");
  assert.match(text(v.root), /서버 답을 읽지 못했어요/);
  assert.ok(!v.root.querySelectorAll("button").some((b) => text(b) === "다시 시도"), "asking again would not help");
});

test("a redraw keeps the numbers; another space or a late answer never shows the old ones", async () => {
  const v = mk(reply([r("memory_deleted", "", 2)]));
  v.draw(); await settle();
  const n = v.calls.length;
  v.draw();
  assert.equal(v.calls.length, n); assert.ok(v.rows().includes("지운 것|2|"));
  const real = Date.now;
  try {
    Date.now = () => real() + 60000;
    v.answer = new Error("server_unreachable");
    v.draw(); await settle();
    assert.ok(v.calls.length > n, "an old page reads again"); assert.ok(v.rows().includes("지운 것|2|"), "and keeps its numbers when that fails");
  } finally { Date.now = real; }
  let late; v.answer = () => new Promise((done) => { late = done; });
  v.state.scope = { project_id: "q" };
  v.draw(); await settle();
  assert.match(text(v.root), /불러오는 중/);
  v.answer = reply([r("memory_deleted", "", 7)]);
  await v.pick("7일");
  late(reply([r("memory_deleted", "", 99)])); await settle();
  assert.ok(v.rows().includes("지운 것|7|"));
});
