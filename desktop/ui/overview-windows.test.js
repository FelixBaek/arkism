// Run with: node --test desktop/ui/*.test.js
// The 분석 window on a small DOM stand-in; 세션 기록 is driven through the booted app (app-home.test.js).
const test = require("node:test");
const assert = require("node:assert/strict");
require("./keep.js"); // the shared stale-reply and redraw guards the screens use
const dom = require("./testdata/fake-dom.cjs");
const { document } = dom.install();
const h = dom.helpers(document);
require("./session-list.js");
require("./memory-bubbles.js"); // the shared kind colours
require("./overview-windows.js");
require("./home-start.js"); // 분석's extractor failure words

// 분석 as overview.js counts it: badge [words, tone], tiles [value, label], what each of the last 24 hours found
const analysis = (badge = ["정상", ""]) => () => ({ badge, tiles: [["3건", "오늘 추출"]], counts: new Array(24).fill(0), row: new Array(24).fill("") });

test("분석 summarizes what went in and what came out, read once per open", async () => {
  const now = new Date().toISOString(), old = new Date(Date.now() - 3 * 86400000).toISOString();
  const state = { data: { memories: [{ id: "m1", kind: "decision", text: "Kept", tags: ["event_id:codex:s2:x"], created_at: now }], candidates: [
    { id: "c1", kind: "lesson", text: "A", tags: ["event_id:codex:s1:x"], classification: { dup_hint: "m1" }, created_at: now }], conflicted: [] }, scope: {}, connection: { generation: 1 } };
  const calls = [];
  const request = async (path) => {
    calls.push(path);
    if (path.startsWith("/v1/memory_candidates?")) return { items: [{ id: "r1", kind: "semantic", review: { reason: "작업과 관계없음" } }, { id: "r2", kind: "semantic", review: { reason: "작업과 관계없음" } }] };
    return {};
  };
  const ctx = { state, ...h, query: (o = {}) => h.query(o), request, ago: () => "방금", go() {}, render() {},
    remoteCollection: () => ({ load: async () => {}, reset() {}, snapshot: () => ({ items: sessions, total: sessions.length, loading: false }) }) };
  const sessions = [{ id: "ss-1", session_id: "s1", messages: 10, tokens: 100, ended_at: now }, { id: "ss-2", session_id: "s2", messages: 5, tokens: 50, ended_at: old }, { id: "ss-3", session_id: "s3", messages: 1, tokens: 0, ended_at: old }];
  const env = { analysis: analysis(), sessions: () => sessions };
  const win = window.ArkismOverviewWindows(ctx, env), body = () => document.body.textContent;
  win.open();
  assert.ok(body().includes("최근 대화 3개, 메시지 16개를 봤어요."));
  await dom.flush(); await dom.flush();
  assert.ok(body().includes("버린 이유") && body().includes("작업과 관계없음"), "rejections grouped by reason");
  assert.ok(/중복 의심1건/.test(body()) && /버림 \(7일\)2건/.test(body()) && /검토 대기1건/.test(body()) && /저장됨 \(7일\)1건/.test(body()));
  assert.equal(calls.filter((c) => c.startsWith("/v1/memory_candidates?")).length, 1, "the redraw reuses the read");
  // more sessions than the loaded page: the server's sums count all of them, and the bars say whose they are
  Object.assign(env, { sessionsTotal: () => 120, sessionsSums: () => ({ messages: 900, tokens: 5000, today: 4 }) });
  win.open();
  assert.ok(body().includes("최근 7일 대화 120개, 메시지 900개를 봤어요."));
  assert.ok(body().includes("막대는 최근 대화 3개 기준이에요."));
  win.reset();
});

test("분석 explains an extractor failure in plain words with one fix, the code only under 자세히", () => {
  const cases = [["extractor_exit_1", "로그인하기", "agents"], ["extractor_no_json", "다른 모델 고르기", "roles"], ["TimeoutExpired", "다시 시도", null], ["review_api_http_401", "다시 시도", null]];
  for (const [code, label, tab] of cases) {
    const state = { data: { memories: [], candidates: [], conflicted: [], tools: { extractor: { cli: "codex", state: "ready" }, analysis_run: { at: new Date().toISOString(), jobs: 1, failed: 1, error: code } } }, scope: {}, connection: { generation: 1 } };
    let went = null, reloaded = 0;
    const ctx = { state, ...h, query: (o = {}) => h.query(o), request: async () => ({ items: [] }), ago: () => "방금", go(v) { went = v; }, render() {}, reload: async () => { reloaded++; },
      remoteCollection: () => ({ load: async () => {}, reset() {}, snapshot: () => ({ items: [], total: 0, loading: false }) }) };
    const win = window.ArkismOverviewWindows(ctx, { analysis: analysis(["응답 없음", "a"]), sessions: () => [] });
    win.open();
    assert.ok(document.querySelector("dialog.ov-win-extract .ov-win-badge.a"), "the failed run's warning tone");
    assert.match(document.querySelector("dialog.ov-win-extract .ov-stage-what").textContent, /쓰는 AI: Codex/, "the extractor that runs, not a fixed name");
    const why = document.querySelector(".ov-sum-why");
    assert.doesNotMatch(why.textContent, /extractor_|review_api_|TimeoutExpired/, "no raw code as the main text");
    const { title, text } = window.ArkismHomeStart.extractorIssue(state.data.tools);
    assert.deepEqual([...why.querySelectorAll("span")].map((x) => x.textContent), [title, text], "apart, or no dictionary entry matches them");
    const more = document.querySelector("details.ov-recall-more");
    assert.match(more.textContent, /자세히/); assert.ok(more.textContent.includes(code));
    const b = document.querySelectorAll("button").find((x) => x.textContent === label);
    assert.ok(b, label);
    b.click();
    if (tab) { assert.equal(went, "settings"); assert.equal(state.settingsTab, tab); } else assert.equal(reloaded, 1);
    win.reset();
  }
});

// Everything else that can stop a run: words for every code, also one this app does not know yet, and the code under 자세히 when it failed.
test("분석 never shows a failure code as the reason", () => {
  const reason = (run) => {
    const state = { data: { memories: [], candidates: [], conflicted: [], tools: { analysis_run: { at: new Date().toISOString(), jobs: 1, ...run } } }, scope: {}, connection: { generation: 1 } };
    const ctx = { state, ...h, query: (o = {}) => h.query(o), request: async () => ({ items: [] }), ago: () => "방금", go() {}, render() {},
      remoteCollection: () => ({ load: async () => {}, reset() {}, snapshot: () => ({ items: [], total: 0, loading: false }) }) };
    const win = window.ArkismOverviewWindows(ctx, { analysis: analysis(["정상", "n"]), sessions: () => [] });
    win.open();
    const found = [document.querySelector(".ov-sum-why span").textContent, document.querySelector("details.ov-recall-more")?.textContent || ""];
    win.reset();
    return found;
  };
  for (const [code, words] of [["archive_evidence_unavailable", /원문을 확인하지 못했어요/], ["archive_prompt_ambiguous", /같은 문장이 여러 번/], ["capture_origin_invalid", /어느 에이전트의 대화인지/],
    ["URLError", /서버에 연결하지 못했어요/], ["503", /서버에 연결하지 못했어요/], ["capture_private_content", /비공개 내용/], ["a_code_from_a_newer_host", /문제 해결에서 점검해/]]) {
    const [text, more] = reason({ failed: 1, reason: code });
    assert.match(text, words); assert.ok(!text.includes(code), code);
    assert.ok(more.includes(code), `${code} is kept for a report`);
  }
  assert.deepEqual(reason({ waiting: 1, reason: "session_batch_wait" }), ["대화가 끝나고 5분 쉬면 분석해요", ""], "an ordinary wait needs no code");
});

// The command to run on the server is offered only when it helps: work waits, nothing ran for hours, and there is a server.
test("분석 offers the server's check command only while its analysis is stopped", () => {
  const shows = (mode, stopped, hoursAgo) => {
    const run = hoursAgo == null ? null : { at: new Date(Date.now() - hoursAgo * 3600000).toISOString(), jobs: 1, done: 1 };
    const state = { mode, data: { memories: [], candidates: [], conflicted: [], tools: { analysis_run: run } }, scope: {}, connection: { generation: 1 } };
    const ctx = { state, ...h, query: (o = {}) => h.query(o), request: async () => ({ items: [] }), ago: () => "방금", go() {}, render() {},
      remoteCollection: () => ({ load: async () => {}, reset() {}, snapshot: () => ({ items: [], total: 0, loading: false }) }) };
    const win = window.ArkismOverviewWindows(ctx, { analysis: analysis([stopped ? "3시간째 멈춤" : "정상", stopped ? "r" : "g"]), sessions: () => [] });
    win.open();
    const cmd = document.querySelector("dialog.ov-win-extract .ov-sum-cmd code"), note = document.querySelector("dialog.ov-win-extract .ov-win-note-r");
    const found = [cmd ? cmd.textContent : "", note ? note.textContent : ""];
    win.reset();
    return found;
  };
  const [cmd, note] = shows("remote", true, 80);
  assert.equal(cmd, "/srv/arkism/bin/arkism doctor");
  assert.match(note, /예약 작업\(arkism capture drain\)/);
  assert.equal(shows("remote", true, null)[0], cmd, "a server that never reported a run");
  assert.equal(shows("remote", false, 80)[0], "", "nothing waits");
  assert.equal(shows("remote", true, 0.1)[0], "", "it is running");
  const local = shows("local", true, 80);
  assert.equal(local[0], ""); assert.match(local[1], /앱이 켜져 있는 동안에만/);
});

test("정리하는 중 leads to 정리 제안, not to 합치기", () => {
  require("./home-checks.js"); require("./overview.js");
  const went = [], state = { data: {}, connection: { generation: 1 } };
  const overview = window.ArkismOverview({ state, ...h, query: () => "", request: async () => ({}), ago: () => "방금", go: (...to) => went.push(to), render() {} });
  overview.stages().find((s) => s.key === "dream").open();
  assert.deepEqual(went, [["memories", "proposals"]]);
});
