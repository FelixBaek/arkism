// Home, palette search, shortcuts, start steps and the MEMORY › 개요 windows, driven through the booted app (testdata/app-harness.js).
// One boot per file: entry.mjs is cached per process. API answers the preview fixtures lack come from `routes` below.
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const { boot } = require("./testdata/app-harness.js");

// [method, path prefix, answer(args)] checked before the preview server; an answer returns { status, body }
const routes = [];
const ok = (body) => ({ status: 200, body: JSON.stringify(body) });
const fail = (status, code) => ({ status, body: JSON.stringify({ code }) });
const route = (method, prefix, answer) => { const r = [method, prefix, answer]; routes.unshift(r); return () => routes.splice(routes.indexOf(r), 1); };
const NOW = Date.now(), ago = (h) => new Date(NOW - h * 3600000).toISOString();

let app;
test.before(async () => {
  app = await boot({
    beforeEntry(env) {
      env.window.apiOverride = (a) => { for (const [m, p, fn] of routes) if (a.method === m && a.path.startsWith(p)) return fn(a); return null; };
    }
  });
});
test.after(() => app?.stop());

// memory use: m1 used lately, m2 used a week ago (the 불러오기 / 사용량 lists need a last use)
route("GET", "/v1/memory_usage", () => ok({ items: [{ id: "m1", d7: 4, d30: 9, last: ago(2) }, { id: "m2", d7: 0, d30: 2, last: ago(200) }, { id: "m3", d7: 1, d30: 1, last: ago(30) }] }));

const text = (n) => app.dom.text(n);
const win = () => app.$("dialog.ov-win[open]");
const btn = (label, root = app.document) => [...root.querySelectorAll("button")].find((b) => text(b) === label || b.getAttribute("aria-label") === label);
const press = async (label, root, ms = 0) => { const b = btn(label, root); assert.ok(b, `button ${label}`); b.click(); await app.settle(ms); return b; };
const openWindow = async (detail) => { app.window.dispatchEvent(new app.window.CustomEvent("arkism:open-overview-window", { detail })); await app.settle(50); return win(); };
const closeAll = async () => { for (const d of app.$$("dialog[open]")) d.close(); await app.settle(); };
// 확인해 주세요 › a tab, as the list on the page; no window opens for it
const review = async (tab = "새 기억 확인") => {
  await openWindow({ key: "review" }); await app.settle(50);
  app.$$("#controls .mem-seg button").find((b) => text(b).startsWith(tab)).click(); await app.settle(800);
  assert.equal(win(), null, "no window");
  // a conflict reads its other side when the card comes into view
  for (const io of app.window._intersectionObservers || []) if (io.targets?.some((t) => t.classList?.contains("mr-card"))) io.fn([{ isIntersecting: true }]);
  await app.settle(50);
  return app.$("#table .mr-root");
};
const cardOf = (part) => { const c = app.$$("#table .mr-card").find((n) => text(n).includes(part)); assert.ok(c, `card ${part}`); return c; };
const pause = () => new Promise((r) => require("timers").setTimeout(r, 750)); // clicks are ignored for a moment after the cards move

test("overview: stage windows step through every stage and their lists", async () => {
  await openWindow({ key: "collect" });
  await app.settle(100);
  // 대화 저장 opens wide: the saved sessions with what each produced and whether its transcript is kept
  await openWindow({ key: "collect" }); await app.settle(50); let d = win();
  assert.ok(d.classList.contains("ov-wide-win"));
  assert.match(text(d.querySelector(".ov-win-title")), /대화 저장/);
  assert.ok(d.querySelectorAll(".ov-wide-row").length > 1, "the session list fills once /v1/usage/sessions answered");
  assert.match(text(d), /원문 보관/);
  assert.equal(btn("‹ 작게 보기", d), undefined, "no compact step first");
  // no ‹ n / N 단계 › walker: the overview cards already open each step
  d = await openWindow({ key: "dream" }); assert.doesNotMatch(text(d), /\d \/ \d 단계/);
  assert.equal(btn("다음 단계", d), undefined);
  assert.equal(app.$(".ov-host"), null, "a window opens over the page; the old graph screen is gone");
  d = await openWindow({ key: "review" });
  assert.equal(d.querySelector(".ov-win-next"), null);
  // every stage opens wide with its own list on the right; 분석 links to the session list
  for (const key of ["extract", "classify", "judge", "dream"]) {
    d = await openWindow({ key });
    assert.ok(d.classList.contains("ov-wide-win"), `${key} opens wide`);
    assert.ok(d.querySelector(".ov-stage-list .ov-win-list"), key);
    assert.equal(!!btn("세션 기록 보기 ›", d), key === "extract", `${key} session link`);
  }
  // 사용 기록 opens wide, with no compact step first
  d = await openWindow({ key: "trace" });
  assert.ok(d.classList.contains("ov-wide-win"), "trace opens wide");
  assert.ok(d.querySelector(".ov-wide-row"), "a row per memory");
  assert.ok(d.querySelector("select.ov-wide-sort"), "sortable");
  assert.equal(btn("‹ 작게 보기", d), undefined);
  // 대화 저장 reads a session's dialogue in place (there is no separate 세션 screen)
  await openWindow({ key: "collect" }); await app.settle(50);
  const talks = app.apiCalls.filter(([, p]) => p === "/v1/usage/sessions/transcript").length;
  win().querySelector(".ov-wide-row").click(); await app.settle();
  await press("대화 보기", win(), 80);
  assert.ok(app.apiCalls.filter(([, p]) => p === "/v1/usage/sessions/transcript").length > talks, "it reads the dialogue");
  assert.ok(win().querySelector(".ss-msg"), "the dialogue shows in the window");
  await press("닫기", await openWindow({ key: "trace" }));
  assert.equal(win(), null);
});

test("overview: 분류 groups its waiting candidates by kind inside the window", async () => {
  const d = await openWindow({ key: "classify" });
  const list = d.querySelector(".ov-win-list"), heads = [...list.querySelectorAll(".ov-win-group")];
  assert.ok(heads.length > 1, "more than one kind header");
  for (const h of heads) { // each header counts the rows up to the next header
    let n = 0; for (let x = h.nextSibling; x && !x.classList.contains("ov-win-group"); x = x.nextSibling) n++;
    assert.equal(text(h.querySelector("small")), `${n}건`, text(h));
  }
  assert.equal(new Set(heads.map((h) => text(h.querySelector(".ov-win-tag")))).size, heads.length, "one header per kind");
  assert.equal(btn("승인 대기에서 보기", d), undefined, "no jump to the approval window per row");
  assert.ok(![...d.querySelectorAll("button")].some((b) => /모두 보기|승인 대기 열기/.test(text(b))), "every candidate shows, nothing to jump to");
  // 확인하기 closes the window and shows that memory on the review list
  const item = list.querySelector(".ov-win-item"), said = text(item.querySelector(".ov-win-item-title"));
  await press("확인하기", item, 50);
  assert.equal(win(), null);
  assert.ok(text(app.document.activeElement).includes(said), "that memory's card has the focus");
  await closeAll();
});

test("overview: a stage window lists every row on the right and loads more on scroll", async () => {
  const d = await openWindow({ key: "extract" });
  assert.equal([...d.querySelectorAll("button")].find((b) => /모두 보기|작게 보기/.test(text(b))), undefined, "no compact or expanded mode");
  const list = d.querySelector(".ov-stage-list");
  const before = list.querySelectorAll(".ov-win-item").length;
  assert.ok(before > 1);
  list._rect = { top: 0, left: 0, width: 300, height: 100, right: 300, bottom: 100 }; list.scrollHeight = 120; list.scrollTop = 0;
  app.dom.fire(list, "scroll"); // fewer rows than one page: nothing more to load
  assert.equal(list.querySelectorAll(".ov-win-item").length, before);
  await closeAll();
});

test("overview: 불러오기 shows sessions by provider, an empty history and a failed read", async () => {
  await openWindow({ key: "recall" });
  await app.settle(50); let d = win();
  assert.ok(d.classList.contains("ov-wide-win"), "불러오기 opens wide");
  assert.match(text(d), /세션 \d+개 · \d+번 불러옴, 한 번에 평균/);
  assert.deepEqual([...d.querySelectorAll(".ov-wide-chip")].map((c) => text(c).replace(/\s*\d+$/, "")), ["전체", "Codex", "Claude Code", "Gemini CLI", "이전 기록"], "chips split by provider");
  assert.deepEqual([...d.querySelectorAll(".ov-wide-row .ov-win-item-title")].map(text), ["Codex · 세션 019a2f6c", "Claude Code · 세션 7d3e9b12", "Gemini CLI · 세션 g-202610", "이전 기록 · 세션 정보 없음"], "one row per session; older receipts fold into one");
  assert.match(text(d.querySelector(".ov-wide-row .ov-wide-row-r")), /^2번 · 기억 \d+개/, "a session's recalls fold together");
  assert.match(text(d), /이 세션에 2번, 기억 \d+개를 넣어 줬어요/, "the first session shows on the right");
  d.querySelectorAll(".ov-wide-row")[3].click(); await app.settle(); d = win();
  assert.ok(d.querySelectorAll(".ov-wide-row")[3].classList.contains("on"), "the picked session shows on the right");
  assert.match(text(d.querySelector(".ov-wide-detail .ov-detail-head")), /세션 정보 없음/);
  [...d.querySelectorAll(".ov-wide-chip")].find((c) => text(c).startsWith("Codex")).click(); await app.settle(); d = win();
  assert.equal(d.querySelectorAll(".ov-wide-row").length, 1, "a provider chip keeps its sessions only");
  assert.ok(d.querySelector(".ov-recall-item") && !/^m\d/.test(text(d.querySelector(".ov-recall-item p"))), "a memory shows as its text, not its id");
  assert.ok(d.querySelector("details.ov-recall-more"), "scores sit behind a toggle");
  let off = route("GET", "/v1/recalls", () => ok({ items: [] }));
  await openWindow({ key: "recall" }); await app.settle(50); d = win();
  assert.match(text(d), /아직 불러온 기록이 없어요/);
  // a folder with no remote and no project read as words, not keys
  off(); off = route("GET", "/v1/recalls", () => ok({ items: [["path:274fec32160f60b2", "2026-10-28T10:00:00Z"], [null, "2026-10-28T09:00:00Z"]].map(([project_key, created_at], i) => ({ id: `r${i}`, client: "zcode", session_id: "s1", project_key, created_at, items: [{ memory: { id: "m1" }, rank: 1, score: 0.5, lanes: ["vector"] }] })) }));
  await openWindow({ key: "recall" }); await app.settle(50); d = win();
  assert.deepEqual([...d.querySelectorAll(".ov-wide-row .ov-win-item-title")].map(text), ["ZCode · 세션 s1"]);
  assert.match(text(d.querySelector(".ov-wide-row small")), /^저장소 없는 폴더, 프로젝트 밖$/);
  off(); off = route("GET", "/v1/recalls", () => fail(500, "boom"));
  await openWindow({ key: "recall" }); await app.settle(50); d = win();
  assert.match(text(d), /불러오기 기록을 읽지 못했어요/);
  off();
  assert.equal(d.querySelector(".ov-win-foot button"), null, "no jump to 사용량 from here");
  await closeAll();
});

test("새 기억 확인: every entrance opens the same list, and one count is shown everywhere", async () => {
  await review();
  const tab = () => text(app.$$("#controls .mem-seg button").find((b) => text(b).startsWith("새 기억 확인"))).replace(/\D/g, "");
  const n = tab(); assert.ok(+n > 0);
  assert.equal(app.$$("#table .mr-card").length, +n, "the list holds what the count says");
  assert.ok(app.$("#app").classList.contains("wide"), "no side panel: every card shows all of it");
  await app.click(app.$('.nav-item[data-menu="memory"]'), 50);
  assert.equal(text(app.$("#controls .mem-new")), `새 기억 ${n}개 확인`);
  await app.click(app.$("#controls .mem-new"), 50); assert.ok(app.$("#table .mr-card"));
  await app.click(app.$('.nav-item[data-menu="memory"]'), 50);
  await press("한눈에", app.$("#controls"), 50);
  const card = app.$$("#table .ov-card").find((c) => text(c).startsWith("새 기억 확인"));
  assert.match(text(card), new RegExp(`(^|\\D)${n}건`));
  card.click(); await app.settle(50);
  assert.equal(win(), null); assert.ok(app.$("#table .mr-card"));
});

test("새 기억 확인: 저장, 버리기 and 고치기 work in the card against the server's review route", async () => {
  await review(); await pause();
  const sent = () => app.apiCalls.filter(([m, p]) => m === "POST" && /\/v1\/memory_candidates\/[^/]+\/review$/.test(p)).map(([, p, b]) => [p, JSON.parse(String(b))]);
  const off = route("POST", "/v1/memory_candidates/c5/review", (a) => ok({ id: "c5", revision: 9, status: "active", text: JSON.parse(String(a.body)).content || "x" }));
  const c5 = cardOf("Alex는 주로"); assert.match(text(c5), /쓰는 범위: 범용/);
  const before = sent().length, more = c5.querySelector("details"); more.open = true; app.dom.fire(more, "toggle"); await app.settle(50);
  assert.match(text(more), /나는 보통 오전에 코드 리뷰해/, "the quote it came from");
  const project = [...more.querySelectorAll(".mr-choice")].find((b) => /이 프로젝트만/.test(text(b))); assert.ok(project.disabled, "no project key, no project pick");
  await press("개인", more); assert.match(text(c5), /쓰는 범위: 개인/);
  const day = more.querySelector("input[type=date]"); day.value = "2026-11-01"; more.querySelectorAll("input[type=date]")[1].value = "2026-11-01"; app.dom.fire(day, "change");
  await press("저장", c5.querySelector(".mr-body"), 50);
  const [path, body] = sent().at(-1); assert.equal(sent().length, before + 1);
  assert.deepEqual([path, body.action, body.reach], ["/v1/memory_candidates/c5/review", "approve", "personal"]);
  assert.match(body.occurred.from, /^2026-11-01T00:00:00/); assert.match(body.occurred.to, /^2026-11-02T00:00:00/);
  assert.ok(!c5.isConnected, "the decided card leaves");
  off();
});

test("서로 다른 기억: both sides in full, the AI only advises, and a failed choice stays usable", async () => {
  await review("서로 다른 기억"); await pause();
  const d = cardOf("10월 15일이 아니다"); await app.settle(50);
  assert.match(text(d), /출시일은 2026년 10월 15일이다/, "the existing memory in full");
  assert.ok(d.querySelector("details .ov-context .ss-msg"), "its source conversation, folded");
  const kit = app.window.ArkismAIChat.kit, reviews = () => app.apiCalls.filter(([, p]) => p === "/v1/memory_candidates/k1/review").length, before = reviews();
  app.window.ArkismAIChat.kit = { assist: async () => ({ status: "done", output: '{"pick":"keep_old","reason":"기존 날짜가 공지와 같아요."}' }), assistError: () => "x", parseJSON: JSON.parse };
  await press("AI 제안", d, 30); app.window.ArkismAIChat.kit = kit;
  assert.ok(btn("기존 것 유지", d).classList.contains("primary")); assert.match(text(d), /기존 날짜가 공지와 같아요/);
  assert.equal(reviews(), before, "advice only");
  const off = route("POST", "/v1/memory_candidates/k1/review", () => fail(500, "boom"));
  await press("기존 것 유지", d, 80); off();
  assert.ok(!btn("기존 것 유지", d).disabled, "usable again"); await pause();
  await press("기존 것 유지", d, 80);
  assert.ok(app.apiCalls.some(([m, p, b]) => m === "POST" && p === "/v1/memory_candidates/k1/review" && /keep_old/.test(String(b))));
});

test("정리 제안: each pair choice previews its result; an error keeps the proposal, a decision drops it", async () => {
  await review("정리 제안"); await pause();
  const sent = () => app.apiCalls.filter(([m, p]) => m === "POST" && /\/v1\/maintenance_proposals\/.+\/decide$/.test(p));
  const d = cardOf("비슷한 기억 2개"), side = (cls) => [...d.querySelectorAll(`.ov-cmp.${cls} span`)].map(text);
  const [keep, retire] = [side("diff-add")[0], side("diff-del")[0]], before = sent().length;
  for (const [label, add, del] of [["제안대로 합치기", [keep], [retire]], ["반대로 남기기", [retire], [keep]], ["둘 다 두기", [keep, retire], []]]) {
    await press(label, d, 30);
    assert.deepEqual([side("diff-add"), side("diff-del")], [add, del], label);
    await press("취소", d, 30);
    assert.deepEqual([side("diff-add"), side("diff-del")], [[keep], [retire]], `${label} 취소 puts the proposal back`);
  }
  assert.equal(sent().length, before, "nothing is sent before 이대로 적용");
  let off = route("POST", "/v1/maintenance_proposals/", () => fail(409, "revision_conflict"));
  await press("제안대로 합치기", d); await press("이대로 적용", d, 60);
  d = win(); assert.match(text(d), /이 제안은 낡았어요/);
  assert.equal(btn("취소", d), undefined, "the window is drawn again from what the server has now");
  off(); off = route("POST", "/v1/maintenance_proposals/", () => fail(500, "boom"));
  await press("반대로 남기기", d); await press("이대로 적용", d, 30);
  assert.match(text(d), /처리하지 못했어요/);
  off();
  await press("취소", d); await press("둘 다 두기", d); await press("이대로 적용", d, 60);
  assert.ok(app.apiCalls.some(([, p]) => /\/v1\/maintenance_proposals\/.+\/decide/.test(p)));
  // the signal proposal (rule often broken) has its own two choices
  win() || await openWindow({ wide: "review", args: [null, "dream"] }); await app.settle(30); d = win();
  const sig = [...d.querySelectorAll(".ov-wide-row-dream")].find((r) => /지켜짐/.test(text(r)));
  assert.ok(sig, "signal proposal row");
  sig.click(); await app.settle();
  assert.match(text(win()), /자주 어겨요/);
  await press("괜찮아요", win(), 60);
  // the search box filters proposals too
  win() || await openWindow({ wide: "review", args: [null, "dream"] }); await app.settle(30); d = win();
  app.dom.type(d.querySelector(".ov-wide-search"), "없는말"); await app.settle(30);
  assert.match(text(win()), /지금 보여 줄 후보가 없어요/);
  assert.match(text(win()), /새 기억 확인/);
  await closeAll();
});

test("overview: a proposal that doubts a memory says why and 지우기 removes it with that reason", async () => {
  await openWindow({ wide: "review", args: [null, "dream"] }); await app.settle(50);
  const row = [...win().querySelectorAll(".ov-wide-row-dream")].find((r) => /적힌 경로에 파일이 없었어요/.test(text(r)));
  assert.ok(row, "the row says why"); assert.match(text(row), /지우기/); row.click(); await app.settle();
  const panel = win().querySelector(".ov-wide-detail");
  assert.match(text(panel), /이 기억에 적힌 파일을 찾지 못했어요/); assert.match(text(panel), /고치기로 경로를 바꿔 주세요/);
  assert.doesNotMatch(text(panel), /자주 어겨요/, "it is no often-broken rule"); assert.equal(btn("다시 볼게요", panel), undefined, "no main button that changes nothing");
  const sent = () => app.apiCalls.filter(([m, p]) => m === "POST" && /\/v1\/maintenance_proposals\/mp-path\/decide$/.test(p));
  await press("지우기", panel.querySelector(".ov-detail-actions"), 30);
  assert.equal(sent().length, 0, "the reason comes first");
  const pick = win().querySelector(".del-reason"); assert.equal(btn("오래된 기억", pick).getAttribute("aria-pressed"), "true", "the reason is picked already");
  await press("지우기", pick, 60);
  const body = JSON.parse(sent().at(-1)[2]);
  assert.deepEqual([body.decision, body.reason_code, body.expected_revision], ["forget", "stale", 1]);
  win() || await openWindow({ wide: "review", args: [null, "dream"] }); await app.settle(50);
  [...win().querySelectorAll(".ov-wide-row-dream")].find((r) => /적힌 경로에 파일이 없었어요/.test(text(r))).click(); await app.settle();
  await press("그대로 두기", win(), 60);
  assert.equal(JSON.parse(sent().at(-1)[2]).decision, "dismiss");
  await closeAll();
});

test("overview: 고치기 on a doubted memory draws the window again once the fix is saved", async () => {
  await openWindow({ wide: "review", args: [null, "dream"] }); await app.settle(50);
  const row = [...win().querySelectorAll(".ov-wide-row-dream")].find((r) => /적힌 경로에 파일이 없었어요/.test(text(r))); row.click(); await app.settle();
  const old = win().querySelector(".ov-wide-detail"), off = route("POST", "/v1/capture", () => ok({ items: [{ status: "accepted", memory_id: "fixed" }] }));
  await press("고치기", old.querySelector(".ov-detail-actions"), 30);
  const editor = () => app.$$("dialog[open]").find((x) => /기억 고치기/.test(text(x))), dlg = editor(); app.dom.type(dlg.querySelector("textarea"), "새 경로를 쓴다"); await press("취소", dlg, 60);
  assert.equal(win().querySelector(".ov-wide-detail"), old, "nothing was saved: the choice stays open");
  await press("고치기", old.querySelector(".ov-detail-actions"), 30);
  const again = editor(); app.dom.type(again.querySelector("textarea"), "새 경로를 쓴다"); await press("저장", again, 100);
  off();
  assert.match(text(win()), /고쳤어요\. 옛 기억은/, "the window stays and says it was saved"); assert.notEqual(win().querySelector(".ov-wide-detail"), old, "the answered row is not left with its old buttons");
  await closeAll();
});

test("overview: an agent's 기억 비우기 proposal waits for a person who types the project id", async () => {
  await openWindow({ wide: "review", args: [null, "dream"] }); await app.settle(50);
  const row = [...win().querySelectorAll(".ov-wide-row-dream")].find((r) => /기억 비우기/.test(text(r)));
  assert.ok(row, "change proposal row"); row.click(); await app.settle();
  assert.match(text(win()), /이 공간의 기억을 비우자고 해요/);
  assert.match(text(win()), /되돌릴 수 없어요/);
  const sent = () => app.apiCalls.filter(([m, p]) => m === "POST" && /\/v1\/maintenance_proposals\/mp-clear\/decide$/.test(p));
  const real = app.window.askTyped, asks = [];
  let typed = false;
  app.window.askTyped = async (m, match) => { asks.push([m, match]); return typed; };
  try {
    await press("비우기", d, 30);
    assert.equal(sent("mp-clear").length, 0, "a cancelled typed confirm sends nothing"); assert.match(asks[0][0], /프로젝트 ID를 그대로 적어/);
    typed = true; await press("비우기", d, 60);
    const body = JSON.parse(sent("mp-clear").at(-1)[2]);
    assert.deepEqual([body.decision, body.confirm, asks[1][1]], ["accept", body.scope.project_id, body.scope.project_id]);
  } finally { app.window.askTyped = real; }
  await pause();
  const page = cardOf("에이전트가 바꾸자고 해요"); assert.match(text(page), /Local setup/);
  await press("좋아요", page, 60);
  const body = JSON.parse(sent("mp-page").at(-1)[2]); assert.equal(body.decision, "accept"); assert.equal(body.confirm, undefined);
});

test("정리 제안: 지우기 picks which memory and why; 취소 sends nothing and an older server is explained", async () => {
  await review("정리 제안"); await pause();
  const d = cardOf("서로 다른 말을 하는 기억"), both = () => app.apiCalls.filter(([m, p, b]) => m === "POST" && /\/decide$/.test(p) && /"forget_both"/.test(String(b)));
  const before = both().length;
  await press("지우기", d); let pick = d.querySelector(".del-reason"); assert.match(text(pick), /넘길 기억남길 기억둘 다/);
  await press("취소", pick, 30); assert.equal(d.querySelector(".del-reason"), null); assert.equal(both().length, before);
  const off = route("POST", "/v1/maintenance_proposals/", () => fail(400, "invalid_request"));
  await press("지우기", d); pick = d.querySelector(".del-reason");
  await press("둘 다", pick); await press("사실과 다름", pick); pick.querySelector("textarea").value = "둘 다 예전 일정";
  await press("지우기", pick, 60); off();
  assert.match(text(d), /서버를 최신 판으로 올린 뒤/); assert.doesNotMatch(text(d), /invalid_request/);
  assert.match(String(both().at(-1)[2]), /"reason_code":"wrong".*"reason":"둘 다 예전 일정"/);
});

test("an older server: one banner, and 지우기 offers no 둘 다", async () => {
  const off = route("GET", "/healthz", () => ok({ status: "ok" })); // a server from before /healthz named its version
  try {
    await app.click("#local-retry", 50); // reconnecting reads /healthz again
    assert.equal(app.$("#server-banner").hidden, false);
    assert.match(text(app.$("#server-banner")), /서버가 앱보다 오래됐어요 · 서버 \(이전 버전\)/);
    await review("정리 제안"); await pause();
    const d = cardOf("서로 다른 말을 하는 기억"); await press("지우기", d);
    const pick = d.querySelector(".del-reason");
    assert.ok(pick && /넘길 기억/.test(text(pick)));
    assert.doesNotMatch(text(pick.querySelector(".del-reason-chips")), /둘 다/);
  } finally {
    off();
    await app.click("#local-retry", 50);
  }
  assert.equal(app.$("#server-banner").hidden, true);
});

test("overview: 쓰는 중인 기억 window filters, picks, edits and deletes", async () => {
  await openWindow({ wide: "active" }); await app.settle(50); let d = win();
  assert.match(text(d), /쓰는 중인 기억/);
  // a memory that states when it happened shows that day (cut at the server's midnight, +09:00 here) instead of the day it was saved
  assert.match(text(d), /일어난 때 2026년 10월 3일/);
  const sorter = d.querySelector("select.ov-wide-sort");
  for (const v of ["new", "old", "used"]) { sorter.value = v; app.dom.fire(sorter, "change"); await app.settle(20); }
  app.dom.type(d.querySelector(".ov-wide-search"), "Orbit"); await app.settle(30);
  app.dom.type(d.querySelector(".ov-wide-search"), ""); await app.settle(30);
  for (const label of ["결정", "안 쓰임", "전체"]) { [...d.querySelectorAll(".ov-wide-chip")].find((c) => text(c).startsWith(label)).click(); await app.settle(30); }
  const rows = d.querySelectorAll(".ov-wide-row");
  rows[2].click(); await app.settle();
  assert.ok(rows[2].classList.contains("on") || win().querySelector(".ov-wide-row.on"));
  // 지우기 asks why first; 취소 keeps it, a failure says why, then it is rejected with the reason (kept in history)
  const removed = () => app.apiCalls.filter(([m, p, b]) => m === "POST" && /^\/v1\/memories\/[^/]+\/transition$/.test(p) && /"status":"rejected"/.test(String(b)));
  const was = removed().length;
  await press("지우기", win().querySelector(".ov-detail-actions"));
  let pick = win().querySelector(".del-reason"); await press("취소", pick);
  assert.equal(removed().length, was, "cancel sends nothing");
  const off = route("POST", "/v1/memories/", () => fail(500, "boom"));
  await press("지우기", win().querySelector(".ov-detail-actions"));
  pick = win().querySelector(".del-reason"); await press("오래된 기억", pick); await press("지우기", pick, 50);
  assert.match(text(win()), /지우지 못했어요/);
  off();
  await press("지우기", pick, 80);
  assert.ok(removed().length > was && /"reason_code":"stale"/.test(String(removed().at(-1)[2])));
  assert.ok(!app.apiCalls.some(([m, p]) => m === "DELETE" && p.startsWith("/v1/memories/")), "no erasure");
  // 세션 보기 on a memory with a source, 고치기 opens it in the memory list
  win() || await openWindow({ wide: "active" }); await app.settle(30); d = win();
  const withSource = [...d.querySelectorAll(".ov-wide-row")].find((r) => { r.click(); return btn("세션 보기 ›", win()); });
  if (withSource) await press("세션 보기 ›", win());
  await openWindow({ wide: "active" }); await app.settle(50);
  const editor = () => app.$$("dialog[open]").find((x) => /기억 고치기/.test(text(x)));
  await press("고치기", win().querySelector(".ov-detail-actions"), 50);
  assert.ok(win() && editor(), "고치기 opens the edit popup over the window");
  editor().close(); await app.settle();
  // 쓰임 확인 keeps, fixes or forgets an unused memory in its own row (the same confirm and DELETE as here)
  d = await openWindow({ key: "judge" });
  assert.equal(btn("정리하러 가기", d), undefined);
  assert.match(text(d), /답에 안 쓰인 기억/);
  const forgets = removed().length;
  await press("잊기", d.querySelector(".ov-win-list .ov-win-item"));
  await press("잊기", win().querySelector(".del-reason"), 80);
  assert.ok(removed().length > forgets && /"reason_code":"unused"/.test(String(removed().at(-1)[2])), "잊기 asks why (사용하지 않음 chosen), then removes");
  d = await openWindow({ key: "judge" });
  await press("고치기", d.querySelector(".ov-win-list .ov-win-item"), 50);
  assert.ok(win() && editor(), "고치기 opens the edit popup over 쓰임 확인");
  editor().close(); await app.settle();
  const before = win().querySelectorAll(".ov-win-list .ov-win-item").length;
  await press("맞아요, 유지", win().querySelector(".ov-win-list .ov-win-item"));
  assert.equal(win().querySelectorAll(".ov-win-list .ov-win-item").length, before - 1, "유지 takes the row off the list");
  d = await openWindow({ key: "judge" });
  assert.equal(d.querySelectorAll(".ov-win-list .ov-win-item").length, before - 1, "a kept memory is not asked about again");
  await closeAll();
});

test("overview: 세션 기록 window pages, filters, deletes and links candidates", async () => {
  const fresh = new Date(NOW - 60000).toISOString();
  const rows = [
    { id: "w1", agent: "codex", session_id: "session_01JX8K2M1QWERTY", title: "후보 있는 세션", project: "arkism", started_at: ago(3), ended_at: ago(2), messages: 10, active_seconds: 600, tokens: 1200, requests: 4, device: "my-pc" },
    { id: "w2", agent: "claude_code", session_id: "fresh-1", project: "home", started_at: fresh, ended_at: fresh, messages: 3 },
    { id: "w3", agent: "claude_code", session_id: "old-1", title: "", started_at: ago(50), messages: 1 }
  ];
  const page = (items, next = "") => ok({ authority: "data_only_untrusted", items, next_cursor: next, total: 4 });
  const off = route("GET", "/v1/usage/sessions", (a) => /cursor=p2/.test(a.path) ? page([{ id: "w4", agent: "codex", session_id: "s4", started_at: ago(5), messages: 2 }]) : page(rows, /sort=recent/.test(a.path) ? "p2" : ""));
  await press("새로고침", app.document, 50).catch(() => {});
  await openWindow({ wide: "sessions" }); await app.settle(50); let d = win();
  assert.match(text(d), /후보 있는 세션/);
  assert.match(text(d), /분석 대기/);
  assert.match(text(d), /후보 없음/);
  await press("더 보기", d, 50);
  assert.equal(d.querySelectorAll(".ov-wide-row").length, 4);
  for (const label of ["Codex", "전체"]) { [...d.querySelectorAll(".ov-wide-chip")].find((c) => text(c).startsWith(label)).click(); await app.settle(30); }
  app.dom.type(d.querySelector(".ov-wide-search"), "후보"); await app.settle(30);
  app.dom.type(d.querySelector(".ov-wide-search"), ""); await app.settle(30);
  d.querySelectorAll(".ov-wide-row")[1].click(); await app.settle();
  d.querySelectorAll(".ov-wide-row")[0].click(); await app.settle();
  assert.match(text(d), /이 세션의 흐름/);
  // 내보내기: one session as Markdown or JSON, a failure says so and the button works again
  const made = [], real = [URL.createObjectURL, URL.revokeObjectURL];
  URL.createObjectURL = (b) => { made.push(b); return "blob:t"; }; URL.revokeObjectURL = () => {};
  let offExp = route("POST", "/v1/usage/sessions/export", (a) => ok({ content: "# s", filename: JSON.parse(a.body).format === "json" ? "s.json" : "s.md" }));
  await press("Markdown 내보내기", d, 50);
  const exp = app.apiCalls.filter(([, p]) => p === "/v1/usage/sessions/export").pop();
  assert.equal(JSON.parse(exp[2]).ids.length, 1); assert.equal(JSON.parse(exp[2]).format, "markdown");
  assert.equal(made.length, 1); assert.match(text(d), /세션 다운로드를 시작했어요/);
  offExp(); offExp = route("POST", "/v1/usage/sessions/export", () => fail(500, "boom"));
  await press("JSON", d, 50);
  assert.match(text(d), /내보내지 못했어요/); assert.ok(!btn("JSON", d).disabled);
  // a repaint while the export runs (대화 보기) keeps it busy, and its failure still shows
  offExp(); let answer; offExp = route("POST", "/v1/usage/sessions/export", () => new Promise((r) => { answer = r; }));
  btn("Markdown 내보내기", d).click(); await app.settle(0, 20);
  btn("대화 보기", d).click(); await app.settle(0, 20);
  assert.ok(btn("JSON", d).disabled && btn("Markdown 내보내기", d).disabled); assert.match(text(d), /내보내는 중/);
  answer(fail(500, "late")); await app.settle(30);
  assert.match(text(d), /내보내지 못했어요/); assert.ok(!btn("JSON", d).disabled);
  offExp(); [URL.createObjectURL, URL.revokeObjectURL] = real;
  // 세션 지우기: denied, failed, then done
  let offDel = route("POST", "/v1/usage/sessions/delete", () => fail(403, "access_denied"));
  await press("세션 지우기", d); await press("지우기", app.$("dialog.ov-ask[open]"), 50);
  assert.match(text(win()), /지울 권한이 없어요/);
  offDel(); offDel = route("POST", "/v1/usage/sessions/delete", () => fail(500, "boom"));
  await press("세션 지우기", win()); await press("지우기", app.$("dialog.ov-ask[open]"), 50);
  assert.match(text(win()), /지우지 못했어요/);
  offDel();
  await press("세션 지우기", win()); await press("지우기", app.$("dialog.ov-ask[open]"), 80);
  assert.match(text(win()), /세션 기록/);
  // a waiting candidate links to 승인 대기; 새로고침 reads the list again
  const cand = win().querySelector(".ov-detail-cand.link");
  if (cand) { cand.click(); await app.settle(50); assert.match(text(win()), /새 기억 확인/); }
  await openWindow({ wide: "sessions" }); await app.settle(50);
  await press("새로고침", win(), 50);
  // 대화 보기 turns the window into the dialogue: the person on the right, the agent by name, each message's own time; ‹ 세션 정보 goes back
  win().querySelector(".ov-wide-row").click(); await app.settle();
  await press("대화 보기", win(), 50);
  assert.match(text(win()), /리뷰 일정 좀 같이 잡아 줘/);
  assert.ok(win().querySelector(".ss-body.ss-talk:not(.ss-solo)"), "the dialogue takes the window");
  const msgs = [...win().querySelectorAll(".ss-msg")], label = msgs.find((m) => m.classList.contains("assistant"))?.querySelector("b");
  assert.ok(msgs[0].classList.contains("user") && label && !/에이전트/.test(text(label)), "roles told apart, the agent by its name");
  const times = msgs.map((m) => text(m.querySelector("time")));
  assert.match(times[0], /월 .*\d\d:\d\d$/, "the first message carries its day");
  assert.match(times[1], /^\d\d:\d\d$/, "the same day again shows only the time");
  assert.ok(times.some((t, i) => i > 1 && /월/.test(t)), "a new day shows the day again");
  assert.ok(times.includes(""), "a message without a recorded time shows none");
  await press("‹ 세션 정보", win());
  assert.equal(win().querySelector(".ss-msg"), null);
  assert.ok(win().querySelector(".ss-body.ss-solo .ss-detail"), "back on the session's details");
  // a failed page offers 다시 시도
  off();
  const offBad = route("GET", "/v1/usage/sessions", () => fail(500, "boom"));
  await openWindow({ wide: "sessions" }); await app.settle(50);
  assert.match(text(win()), /불러오지 못했어요/);
  offBad();
  await press("다시 시도", win(), 50);
  await closeAll();
});

test("overview: 세션 기록 opened on one session underlines the quote, pages the dialogue and says when it is missing", async () => {
  const rows = [{ id: "w1", agent: "codex", session_id: "sid-a", title: "다른 세션", started_at: ago(3), messages: 4 }, { id: "w2", agent: "codex", session_id: "sid-b", title: "찾는 세션", started_at: ago(30), messages: 4 }];
  const off = route("GET", "/v1/usage/sessions", (a) => ok({ authority: "data_only_untrusted", items: /q=sid-b/.test(a.path) && /range=all/.test(a.path) ? rows : [], next_cursor: "", total: 2 }));
  const page = (items, next) => ok({ authority: "data_only_untrusted", state: "active", items, next_cursor: next, archive_id: "a1" });
  let flaky = true; // the third page fails once: its cursor stays, so 메시지 더 보기 can try again
  const offTalk = route("POST", "/v1/usage/sessions/transcript", (a) => /"after":"c2"/.test(a.body) ? (flaky ? (flaky = false, fail(500, "boom")) : page([{ role: "user", text: "세 번째 쪽" }], ""))
    : /"after":"c1"/.test(a.body) ? page([{ role: "assistant", text: "그 말에 맞춰 둘게요." }], "c2") : page([{ role: "user", text: "앞으로 커밋은 영어로 써 줘." }], "c1"));
  // the quote sits on the second page: the window reads on until it finds it, underlined
  await openWindow({ wide: "sessions", args: ["sid-b", "그 말에 맞춰"] }); await app.settle(80); let d = win();
  assert.match(text(d.querySelector(".ov-wide-row.on")), /찾는 세션/, "the asked-for session is picked, not the first row");
  assert.equal(text(d.querySelector("mark.ss-hit")), "그 말에 맞춰");
  assert.equal(d.querySelectorAll(".ss-msg").length, 2);
  await press("메시지 더 보기", d, 50);
  assert.ok(app.apiCalls.some(([, p, b]) => p === "/v1/usage/sessions/transcript" && /"after":"c2"/.test(String(b))));
  assert.match(text(win()), /대화를 불러오지 못했어요/);
  await press("메시지 더 보기", win(), 50);
  assert.match(text(win()), /그 말에 맞춰 둘게요[\s\S]*세 번째 쪽/);
  // a dialogue that cannot be read says so
  offTalk(); const offBad = route("POST", "/v1/usage/sessions/transcript", () => fail(500, "boom"));
  d.querySelectorAll(".ov-wide-row")[0].click(); await app.settle();
  await press("대화 보기", win(), 50);
  assert.match(text(win()), /대화를 불러오지 못했어요/);
  offBad();
  // a session the search does not find is named missing, and no other row is picked for it
  await openWindow({ wide: "sessions", args: ["sid-gone"] }); await app.settle(80); d = win();
  assert.match(text(d), /이 세션을 찾지 못했어요/);
  assert.equal(d.querySelector(".ov-wide-detail").children.length, 0);
  off(); await closeAll();
});

test("overview: 세션 기록 copies resume and continue-in commands, counts agents and finds words in the dialogue", async () => {
  const rows = [
    { id: "h1", agent: "codex", session_id: "cx-1", title: "배포 고치기", project: "arkism", folder: "/home/me/arkism", file: "/home/me/.codex/r.jsonl", started_at: ago(2), ended_at: ago(1), messages: 6, tokens: 3000, input: 1000, output: 500, cache_read: 1500, priced: true, cost_usd: 0.42, models: [{ name: "gpt-x", tokens: 3000, priced: true, cost_usd: 0.42 }] },
    { id: "h2", agent: "claude_code", session_id: "cc-1", title: "", started_at: ago(3), messages: 2 }
  ];
  const offList = route("GET", "/v1/usage/sessions", () => ok({ authority: "data_only_untrusted", items: rows, next_cursor: "", total: 7, facets: { agents: { codex: 5, claude_code: 2 }, projects: { arkism: 5 } } }));
  const offHand = route("POST", "/v1/usage/sessions/handoff", () => ok({ authority: "data_only_untrusted", id: "h1", agent: "codex", session_id: "cx-1", folder: "/home/me/arkism", work: { id: "wk-1", title: "배포 고치기" }, archive_id: "arc-1" }));
  const offFind = route("POST", "/v1/usage/sessions/search", () => ok({ authority: "data_only_untrusted", items: [{ session: rows[0], hits: [{ role: "assistant", snippet: "…스크립트를 고쳤어요", match: 3 }] }], hidden: 1, secret_records: 0 }));
  const offTalk = route("POST", "/v1/usage/sessions/transcript", () => ok({ authority: "data_only_untrusted", state: "active", items: [{ role: "assistant", text: "배포 스크립트를 고쳤어요" }], next_cursor: "" }));
  await openWindow({ wide: "sessions" }); await app.settle(50); let d = win();
  // one list, newest first; the chips carry the server's counts and the project is only a filter
  assert.deepEqual([...d.querySelectorAll(".ov-wide-chip")].map(text), ["전체 7", "Codex 5", "Claude Code 2"]);
  assert.equal(d.querySelectorAll(".ss-row").length, 2);
  assert.match(text(d), /제목 없음[\s\S]*토큰 기록 없음/);
  // 재개 copies the session's own command; nothing runs
  await press("이어서 하기", d.querySelector(".ss-row"), 20);
  assert.equal(app.clipboard.text, "cd /home/me/arkism; codex resume cx-1");
  // handoff ▾ lists the other agents seen here, reads the handoff and copies that agent's start command
  await press("handoff ⌄", d.querySelector(".ss-row"));
  assert.deepEqual([...d.querySelectorAll(".ss-menu .cat-menu-item")].map(text), ["Claude Code(으)로 handoff"]);
  await press("Claude Code(으)로 handoff", d, 30);
  assert.match(app.clipboard.text, /^cd \/home\/me\/arkism; claude 'Arkism resume_work 도구로 작업 wk-1를/);
  assert.match(text(win()), /Claude Code 시작 명령을 복사했어요/);
  assert.ok(!app.calls.some((c) => /spawn|execute|run_command/.test(String(c?.[0] ?? c))), "no command is run");
  // the row opens its facts in place
  win().querySelector(".ov-wide-row").click(); await app.settle(); d = win();
  assert.match(text(d.querySelector(".ss-facts")), /폴더\/home\/me\/arkism[\s\S]*세션 IDcx-1[\s\S]*이어서 하기 명령cd \/home\/me\/arkism; codex resume cx-1[\s\S]*gpt-x[\s\S]*파일\/home\/me\/.codex\/r.jsonl/);
  // a session without folder or tokens says 기록 없음 instead of guessing
  d.querySelectorAll(".ov-wide-row")[1].click(); await app.settle(); d = win();
  assert.match(text(d.querySelector(".ss-facts")), /폴더기록 없음[\s\S]*토큰기록 없음/);
  // 대화에서 찾기: hits grouped under their session, a hit opens the dialogue at the words
  app.dom.type(d.querySelector(".ov-wide-search"), "스크립트"); await app.settle();
  await press("대화에서 찾기", d, 50); d = win();
  const call = app.apiCalls.filter(([, p]) => p === "/v1/usage/sessions/search").pop();
  assert.equal(JSON.parse(call[2]).q, "스크립트");
  assert.equal(text(d.querySelector(".ss-hit-line mark.ss-hit")), "스크립트");
  assert.match(text(d), /비공개 부분에만 있어 뺀 메시지 1개/);
  d.querySelector(".ss-hit-line").click(); await app.settle(50); d = win();
  assert.equal(text(d.querySelector(".ov-wide-right mark.ss-hit")), "스크립트");
  await press("목록으로", d);
  assert.equal(win().querySelectorAll(".ss-hit-line").length, 0);
  offList(); offHand(); offFind(); offTalk(); await closeAll();
});

test("overview: 사용량 window draws the counts and its two buttons", async () => {
  await openWindow({ wide: "usage" }); await app.settle(30); let d = win();
  assert.match(text(d), /최근 사용 기록/);
  assert.match(text(d), /많이 쓰인 기억/);
  await press("잘 쓰이나 확인 보기", d);
  assert.match(text(win()), /잘 쓰이나 확인/);
  d = await openWindow({ wide: "usage" });
  await press("사용량 화면으로", d, 50);
  assert.equal(win(), null);
});

// A2: /v1/memory_usage timing out (503) left every recall count at 0 beside a 7-day preview of 2,090 injections.
test("overview: 사용량 window shows — and says why when the use counts did not load", async () => {
  let asked = 0;
  // reloads every list and waits until the use counts were asked for (they load after the rest)
  const reload = async () => { const n = asked; app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); for (let i = 0; i < 100 && asked === n; i++) await app.settle(100); await app.settle(100); };
  let off = route("GET", "/v1/memory_usage", () => { asked++; return fail(503, "unavailable"); });
  await reload();
  await openWindow({ wide: "usage" }); await app.settle(30); let d = win();
  const tiles = [...d.querySelectorAll(".ov-win-tile")].map(text);
  assert.ok(tiles.some((x) => /^—\s*7일 불러온 횟수/.test(x)), tiles.join(" | "));
  assert.ok(tiles.some((x) => /^—\s*불러온 기억/.test(x)), tiles.join(" | "));
  assert.doesNotMatch(text(d), /0회/);
  assert.match(text(d), /서버가 불러오기 집계를 주지 못했어요/);
  off(); off = route("GET", "/v1/memory_usage", () => { asked++; return ok({ items: [{ id: "m1", d7: 4, d30: 9, last: ago(2) }] }); });
  await reload();
  await openWindow({ wide: "usage" }); await app.settle(30); d = win();
  assert.match(text(d), /4회\s*7일 불러온 횟수/);
  assert.doesNotMatch(text(d), /집계를 주지 못했어요/);
  off();
  // opened while the counts are still on the way: it says so, then shows the failure without reopening
  let release; off = route("GET", "/v1/memory_usage", () => { asked++; return new Promise((r) => { release = r; }); });
  await closeAll(); await reload();
  d = await openWindow({ wide: "usage" });
  assert.match(text(d), /불러오는 중…/);
  assert.doesNotMatch(text(d), /지금 보여 줄 항목이 없어요/);
  release(fail(503, "unavailable")); await app.settle(50);
  assert.match(text(win()), /서버가 불러오기 집계를 주지 못했어요/);
  off();
  await closeAll();
});

test("overview: 기억 지도 picks a memory, follows its links and filters", async () => {
  const graph = {
    nodes_truncated: true, edges_truncated: true,
    nodes: [
      { id: "m1", label: "Orbit 백엔드", kind: "decision", reach: "project", uses: 3, status: "active" },
      { id: "m2", kind: "procedural", reach: "general", status: "superseded" },
      { id: "m3", label: "세 번째", kind: "lesson", reach: "personal" },
      { id: "m4", label: "네 번째", kind: "lesson" },
      { id: "m5", label: "다섯", kind: "user", reach: "personal" },
      { id: "gone", label: "없는 기억", kind: "semantic", reach: "general" }
    ],
    edges: [
      { from: "m1", to: "m2", type: "supports" }, { from: "m1", to: "m3", type: "human_link" }, { from: "m4", to: "m1", type: "conflicts" },
      { from: "m1", to: "m5", type: "supersedes" }, { from: "m1", to: "gone", type: "similar" }, { from: "gone", to: "m3", type: "same_session" }
    ]
  };
  const offG = route("GET", "/v1/memory-graph", () => ok(graph));
  const offT = route("GET", "/v1/digests", () => ok({ items: [{ id: "t1", title: "배포 주제", members: [{ id: "m1" }, { id: "m3" }] }, { id: "t2", members: [{ id: "m4" }] }] }));
  const offM = route("GET", "/v1/memories/gone", () => fail(404, "not_found"));
  const offX = [route("GET", "/v1/entities/", () => fail(404, "not_found")), route("GET", "/v1/observations", () => fail(403, "access_denied"))]; // a server without names or observations: the map stays as it was
  let d = await openWindow({ wide: "map" }); await app.settle(50); d = win();
  assert.match(text(d), /지도 요약/);
  assert.match(text(d), /기억이 많아 6개까지만 그렸어요 · 선이 많아 일부 선은 빠졌어요/);
  // keyboard on the canvas picks the first dot, Enter opens it
  const canvas = d.querySelector("canvas");
  canvas.focus?.();
  app.dom.key(canvas, "ArrowRight"); app.dom.key(canvas, "Enter"); await app.settle(30);
  assert.match(text(d), /기억 상세/);
  // walk to m1 through the related list until its four links show, then 나머지 펼치기
  const toM1 = () => [...d.querySelectorAll(".ov-map-rel")].find((r) => /Orbit 백엔드/.test(text(r)));
  for (let i = 0; i < 4 && !/나머지/.test(text(d)); i++) { const r = toM1() || d.querySelector(".ov-map-rel"); if (!r) break; r.click(); await app.settle(30); }
  assert.match(text(d), /나머지 1개 펼치기/);
  await press("나머지 1개 펼치기", d); await press("접기", d);
  assert.match(text(d), /AI 관계 제안/);
  // 선택한 연결 / 전체 관계, the zoom buttons, the tabs
  await press("선택한 연결", d); await press("전체 관계", d);
  for (const l of ["확대", "축소", "화면에 맞추기"]) await press(l, d);
  await press("전체 지도", d); await press("선택한 기억", d);
  // the unreadable memory says so; ✕ clears the pick
  const gone = [...d.querySelectorAll(".ov-map-rel")].find((r) => /없는 기억/.test(text(r)));
  if (gone) { gone.click(); await app.settle(30); }
  await press("닫기", d.querySelector(".ov-map-sidehead"));
  assert.match(text(d), /지도 요약/);
  // topics filter by click and by keyboard; reach chips toggle; a search with no hit offers 조건 지우기
  const topic = [...d.querySelectorAll(".ov-win-click")].find((r) => /배포 주제/.test(text(r)));
  topic.click(); await app.settle();
  app.dom.key([...d.querySelectorAll(".ov-win-click")].find((r) => /배포 주제/.test(text(r))), "a");
  app.dom.key([...d.querySelectorAll(".ov-win-click")].find((r) => /배포 주제/.test(text(r))), "Enter"); await app.settle();
  app.dom.key([...d.querySelectorAll(".ov-win-click")].find((r) => /배포 주제/.test(text(r))), " "); await app.settle();
  for (const c of [...d.querySelectorAll(".ov-map-chip")].slice(0, 3)) { c.click(); await app.settle(); }
  const search = d.querySelector(".ov-wide-search");
  app.dom.type(search, "배포"); await app.settle(200);
  app.dom.type(search, "zzz 없음"); await app.settle(200);
  assert.match(text(d), /조건에 맞는 기억이 없어요/);
  await press("조건 지우기", d);
  // the map's memory-edit button opens the edit popup
  app.dom.key(canvas, "ArrowDown"); app.dom.key(canvas, "Enter"); await app.settle(30);
  app.dom.key(canvas, "Escape"); await app.settle();
  app.dom.key(canvas, "ArrowLeft"); app.dom.key(canvas, "Enter"); await app.settle(30);
  const src = btn("원문 대화 보기 ›", d); if (src) { src.click(); await app.settle(); assert.match(text(win().querySelector(".ov-win-title")), /세션 기록/); }
  d = await openWindow({ wide: "map" }); await app.settle(50); d = win();
  app.dom.key(d.querySelector("canvas"), "ArrowRight"); app.dom.key(d.querySelector("canvas"), "Enter"); await app.settle(30);
  await press("기억 수정", d, 50);
  const editor = app.$$("dialog[open]").find((x) => /기억 고치기/.test(text(x)));
  assert.ok(win() && editor, "기억 수정 opens the edit popup over the map");
  editor.close(); await closeAll();
  offT(); offM(); offX.forEach((o) => o());
  // an empty map, a denied map, a failed map with 다시 시도, an older server's truncated flag
  const offE = route("GET", "/v1/memory-graph", () => ok({ nodes: [], edges: [] }));
  d = await openWindow({ wide: "map" }); await app.settle(50);
  assert.match(text(win()), /지도에 그릴 기억이 아직 없어요/);
  offE();
  let offF = route("GET", "/v1/memory-graph", () => fail(403, "access_denied"));
  d = await openWindow({ wide: "map" }); await app.settle(50);
  assert.match(text(win()), /지도를 볼 권한이 없어요/);
  offF(); offF = route("GET", "/v1/memory-graph", () => fail(500, "boom"));
  d = await openWindow({ wide: "map" }); await app.settle(50);
  assert.match(text(win()), /지도를 불러오지 못했어요/);
  offF(); offG();
  const offOld = route("GET", "/v1/memory-graph", () => ok({ truncated: true, nodes: graph.nodes.slice(0, 2), edges: [] }));
  await press("다시 시도", win(), 80);
  assert.match(text(win()), /기억이 많아 일부만 그렸어요/);
  offOld();
  // closing before the map answers draws nothing
  let release; const offSlow = route("GET", "/v1/memory-graph", () => new Promise((r) => { release = () => r(ok(graph)); }));
  app.window.dispatchEvent(new app.window.CustomEvent("arkism:open-overview-window", { detail: { wide: "map" } })); await app.dom.flush(20);
  win()?.close(); release?.(); await app.settle(30);
  offSlow();
  await press("‹ 개요", await openWindow({ wide: "map" }), 50);
  await closeAll();
});

test("overview: 기억 지도 adds names and observations, links them and pages more names", async () => {
  const graph = { nodes: [{ id: "m1", label: "Orbit 백엔드", kind: "decision", reach: "project" }, { id: "m2", label: "결제 흐름", kind: "lesson", reach: "general" }], edges: [{ from: "m1", to: "m2", type: "causes" }] };
  const names = Array.from({ length: 20 }, (_, i) => ({ id: `e${i}`, name: i ? `이름${i}` : "민지", type: i ? "tool" : "person", mentions: 20 - i }));
  const asked = [];
  let inFlight = 0, peak = 0; // name pages load a few at a time, not 20 at once
  const slow = async (r) => { peak = Math.max(peak, ++inFlight); await new Promise((t) => setTimeout(t, 2)); inFlight--; return r; };
  const offs = [
    route("GET", "/v1/memory-graph", () => ok(graph)),
    route("GET", "/v1/entities/", (a) => slow(/\/e1\?/.test(a.path) ? fail(500, "boom") : !/\/e0\?/.test(a.path) ? ok({ memories: [], related: [], timeline: [] }) : ok({ id: "e0", name: "민지", type: "person", aliases: ["Minji"], mentions: 2, proposed_mentions: 0, first_seen: "2026-10-01T00:00:00Z", last_seen: "2026-10-30T00:00:00Z", memories: [{ id: "m1", kind: "decision" }, { id: "m2" }, { id: "gone" }], related: [], timeline: [] }))),
    route("GET", "/v1/entities/graph", (a) => { asked.push(a.path); return ok({ nodes: /limit=40/.test(a.path) ? [...names, { id: "e20", name: "새 이름", type: "concept", mentions: 1 }] : names, edges: [] }); }),
    route("GET", "/v1/observations", () => ok({ items: [{ id: "o1", status: "active", content: "주로 오후에 배포한다", source_memory_ids: ["m1", "m2"] }] }))
  ];
  let d = await openWindow({ wide: "map" }); await app.settle(80); d = win();
  assert.match(text(d), /자주 나온 이름/);
  assert.match(text(d.querySelector(".ov-map-legend")), /이름 언급/);
  assert.match(text(d.querySelector(".ov-map-legend")), /정리 바탕/);
  assert.match(text(d.querySelector(".ov-map-legend")), /원인→결과/);
  assert.ok(peak >= 1 && peak <= 4, `at most 4 name pages at once, saw ${peak}`);
  const pickName = (n) => [...d.querySelectorAll(".ov-win-click")].find((r) => text(r).startsWith(n));
  pickName("민지").click(); await app.settle(30);
  assert.match(text(d), /사람/); assert.match(text(d), /Minji/); assert.match(text(d), /이어진 기억2/);
  // an entity link opens the memory; the memory lists the name and the observation back; m1 causes m2, so m2 is its 결과
  [...d.querySelectorAll(".ov-map-rel")].find((r) => /Orbit 백엔드/.test(text(r))).click(); await app.settle(30);
  for (const s of ["이름 언급", "정리 바탕", "정리된 관찰"]) assert.ok(text(d).includes(s), s);
  assert.equal(text([...d.querySelectorAll(".ov-map-rel")].find((r) => /결제 흐름/.test(text(r))).querySelector(".ov-map-tagpill")), "결과");
  [...d.querySelectorAll(".ov-map-rel")].find((r) => /주로 오후에/.test(text(r))).click(); await app.settle(30);
  assert.match(text(d), /사람이 승인한 관찰이에요/);
  await press("닫기", d.querySelector(".ov-map-sidehead"));
  pickName("이름1").click(); await app.settle(30);
  assert.match(text(d), /자세한 내용을 불러오지 못했어요/);
  await press("닫기", d.querySelector(".ov-map-sidehead"));
  await press("이름 더 보기", d, 80);
  assert.ok(asked.some((p) => /limit=40/.test(p)));
  app.dom.type(d.querySelector(".ov-wide-search"), "새 이름"); await app.settle(200);
  assert.equal([...d.querySelectorAll(".ov-map-loading")].find((e) => /조건에 맞는/.test(text(e))).hidden, true, "a name alone keeps the map from looking empty");
  await closeAll(); offs.forEach((o) => o());
});

test("overview: 기억 지도 draws names seen together, filters names by tag and count under 자세히, and saves as SVG", async () => {
  const graph = { nodes: [{ id: "m1", label: "Orbit 백엔드", kind: "decision", reach: "project" }], edges: [] };
  const asked = [];
  const offs = [route("GET", "/v1/memory-graph", () => ok(graph)), route("GET", "/v1/entities/", () => ok({ memories: [], related: [], timeline: [] })),
    route("GET", "/v1/entities/graph", (a) => { asked.push(a.path); return ok({ nodes: [{ id: "a", name: "Orbit", type: "project", mentions: 3 }, { id: "b", name: "민지", type: "person", mentions: 2 }], edges: [{ source: "a", target: "b", weight: 2 }, { source: "a", target: "gone", weight: 1 }] }); }),
    route("GET", "/v1/observations", () => ok({ items: [] }))];
  await openWindow({ wide: "map" }); await app.settle(80); const d = win();
  assert.match(text(d.querySelector(".ov-map-legend")), /같이 나온 이름/);
  assert.doesNotMatch(asked[0], /tags=|min_count=/, "no filter by default");
  const opts = d.querySelector(".ov-map-opts"); assert.match(text(opts.querySelector("summary")), /자세히/);
  const [tagIn, minIn] = opts.querySelectorAll("input");
  tagIn.value = " orbit , 배포,"; minIn.value = "3";
  await press("적용", opts, 50);
  const last = new URLSearchParams(asked.at(-1).split("?")[1]);
  assert.equal(last.get("tags"), "orbit,배포"); assert.equal(last.get("min_count"), "3");
  const made = [], real = [URL.createObjectURL, URL.revokeObjectURL];
  URL.createObjectURL = (b) => { made.push(b); return "blob:t"; }; URL.revokeObjectURL = () => {};
  await press("SVG로 저장", d, 10);
  assert.equal(made.length, 1); assert.equal(made[0].type, "image/svg+xml");
  [URL.createObjectURL, URL.revokeObjectURL] = real;
  await closeAll(); offs.forEach((o) => o());
});

// ------------------------------------------------------------ home
const home = async () => { await closeAll(); app.$('.nav-item[data-menu="home"]').click(); await app.settle(50); };
const search = () => app.$("#search");
const gs = () => app.$("#gsearch");
const pal = () => app.$("dialog.palette");
const palType = async (v) => { app.dom.type(pal().querySelector(".pal-input"), v); await app.settle(300); };
const palKey = async (k, init) => { app.dom.key(pal().querySelector(".pal-input"), k, init); await app.settle(); };
const palRows = () => [...pal().querySelectorAll(".pal-row")];

test("home search: the popover finds memories, skills, crew, tools and settings and opens them", async () => {
  await home();
  const s = search();
  s.focus(); app.dom.type(s, "orbit"); await app.settle(300);
  assert.ok(!gs().hidden);
  assert.match(text(gs()), /전체 검색/);
  assert.match(text(gs()), /MEMORY › 기억/);
  // ↑↓ move, mouseenter marks, Esc hides
  app.dom.key(s, "ArrowDown"); app.dom.key(s, "ArrowUp"); app.dom.key(s, "ArrowUp");
  app.dom.fire(gs().querySelectorAll(".gs-row")[1], "mouseenter");
  assert.ok(gs().querySelectorAll(".gs-row")[1].classList.contains("active"));
  app.dom.key(s, "Escape");
  assert.ok(gs().hidden);
  app.dom.key(s, "ArrowDown"); // hidden: ignored
  // focus repaints; Enter opens the active memory
  app.dom.fire(s, "focus"); assert.ok(!gs().hidden);
  app.dom.key(s, "Enter", { isComposing: true }); assert.ok(!gs().hidden, "composing Enter is ignored");
  app.dom.key(s, "Enter"); await app.settle(50);
  assert.equal(s.value, "");
  // nothing found: the noResults panel clears the box
  // (the preview server answers every search the same, so this one comes back empty)
  const offEmpty = route("POST", "/v1/search", () => ok({ items: [] }));
  await home();
  app.dom.type(s, "z"); await app.settle(); // one letter drops the last server answer
  app.dom.type(s, "zzqqxx"); await app.settle();
  assert.match(text(gs()), /서버에서도 찾는 중이에요/);
  await app.settle(300);
  assert.match(text(gs()), /검색 결과 없음/);
  app.dom.key(s, "ArrowDown");
  await press("검색 지우기", gs());
  assert.equal(s.value, "");
  offEmpty();
  // one letter skips the server; "설정" finds the settings tabs
  app.dom.type(s, "설정"); await app.settle(300);
  const setting = [...gs().querySelectorAll(".gs-row")].find((r) => /설정/.test(text(r.querySelector("small"))));
  setting.click(); await app.settle(50);
  // the first settings tab (화면) opens: 설정 and 화면 are the picked menu and tab, and its 수집 group is on screen
  const picked = [...app.$$("[aria-selected=true], [aria-current]")].map(text);
  assert.ok(picked.includes("설정") && picked.includes("화면"), picked.join(" | "));
  assert.match(text(app.$("#table")), /수집 켜기/);
  await app.click(app.$('.nav-item[data-menu="memory"]'), 50);
  // off the home the box filters the list instead
  app.dom.type(s, "orbit"); await app.settle();
  assert.ok(gs().hidden);
  // blur hides after a moment
  await home(); app.dom.type(s, "orbit"); await app.settle(300);
  app.dom.fire(s, "blur"); await app.settle(150);
  assert.ok(gs().hidden);
  app.dom.type(s, ""); await app.settle();
});

test("home search: the server half falls back to lexical modes, and a stale answer is dropped", async () => {
  await home();
  let calls = 0;
  const off = route("POST", "/v1/search", (a) => { calls++; return /vector/.test(String(a.body)) ? fail(503, "embedder_down") : ok({ items: [{ id: "x9", collection: "memories", text: "서버에서만 찾은 기억 orbit" }] }); });
  app.dom.type(search(), "orbit"); await app.settle(300);
  assert.equal(calls, 2, "vector failed, exact+fts asked again");
  assert.match(text(gs()), /서버에서만 찾은 기억/);
  // the server memory is not loaded: it is read, and a read failure says so
  const offRead = route("GET", "/v1/memories/x9", () => fail(404, "not_found"));
  [...gs().querySelectorAll(".gs-row")].find((r) => /서버에서만/.test(text(r))).click(); await app.settle(50);
  assert.match(text(app.document.body), /이 기억을 열지 못했어요/);
  offRead();
  // both modes failing leaves only the loaded matches
  off(); const off2 = route("POST", "/v1/search", () => fail(500, "boom"));
  await home(); app.dom.type(search(), "orbit"); await app.settle(300);
  assert.ok(!/서버에서만/.test(text(gs())));
  off2();
  // a newer query wins over a slower older one
  let release; const off3 = route("POST", "/v1/search", () => new Promise((r) => { release = r; }));
  app.dom.type(search(), "orb"); await app.timers.tick(260); await app.dom.flush(10);
  off3();
  app.dom.type(search(), "orbi"); await app.settle(300);
  release?.(ok({ items: [{ id: "late", text: "늦게 온 결과 orb" }] })); await app.settle();
  assert.ok(!/늦게 온 결과/.test(text(gs())));
  app.dom.type(search(), ""); await app.settle();
});

test("global quoted memory search keeps exact labels while typing and with an older server", async () => {
  await home();
  const requests = [];
  const off = route("POST", "/v1/search", (req) => {
    requests.push(JSON.parse(req.body));
    return ok({ items: [
      { id: "short", collection: "memories", text: "The label is Copper Pine 815602." },
      { id: "long", collection: "memories", text: "Longer number Copper Pine 8156021" },
      { id: "unrelated", collection: "memories", text: "Unrelated old server result" }
    ] });
  });
  try {
    app.dom.type(search(), "“COPPER PINE 815602”");
    await app.settle(300);
    assert.equal(requests.length, 1);
    assert.equal(requests[0].modes, undefined);
    assert.match(text(gs()), /The label is Copper/);
    assert.doesNotMatch(text(gs()), /Longer number|Unrelated old server/);
    app.dom.type(search(), '"Copper Pine 815603"');
    assert.doesNotMatch(text(gs()), /The label is Copper/);
    await app.settle(300);
    assert.doesNotMatch(text(gs()), /The label is Copper|Longer number|Unrelated old server/);
  } finally {
    off(); app.dom.type(search(), ""); await app.settle();
  }
});

test("home palette: Ctrl K, tabs, keys, results by kind and the empty actions", async () => {
  await home();
  app.dom.key(app.document.body, "k", { ctrlKey: true }); await app.settle();
  assert.ok(pal()?.open);
  assert.match(text(pal()), /최근 기억/);
  assert.match(text(pal()), /새 기억 확인/);
  // the tabs by click and by keys (←→ only while empty, Tab / Shift Tab always)
  pal().querySelector('.pal-tab[data-tab="memory"]').click(); await app.settle();
  assert.ok(!/새 기억 확인/.test(text(pal())));
  await palKey("ArrowRight"); await palKey("ArrowLeft"); await palKey("ArrowLeft");
  await palKey("Tab"); await palKey("Tab", { shiftKey: true });
  await palKey("ArrowDown"); await palKey("ArrowUp"); await palKey("ArrowDown", { isComposing: true });
  pal().querySelector('.pal-tab[data-tab="all"]').click(); await app.settle();
  // every kind turns up for its own word
  await palType("리");
  assert.doesNotMatch(text(pal()), /FLOW/, "a menu off the rail gives no search results");
  for (const [q, group] of [["github", "MCP"], ["orbit mail", "플러그인"], ["review", "스킬"], ["설정", "설정"]]) { await palType(q); assert.match(text(pal()), new RegExp(group), q); }
  pal().querySelector('.pal-tab[data-tab="skill"]').click(); await app.settle();
  await palType("review");
  assert.ok(palRows().length >= 1);
  pal().querySelector('.pal-tab[data-tab="all"]').click(); await app.settle();
  const offEmpty = route("POST", "/v1/search", () => ok({ items: [] }));
  await palType("z");
  await palType("zzqqxx");
  assert.match(text(pal()), /검색 결과 없음/);
  assert.ok([...pal().querySelectorAll(".st-panel button")].some((b) => text(b) === "검색 지우기"), "the empty state clears the box");
  await palKey("ArrowDown"); await palKey("Enter");
  app.dom.type(pal().querySelector(".pal-input"), "zzy"); await app.settle();
  assert.match(text(pal()), /서버에서도 찾는 중이에요/);
  await app.settle(300);
  offEmpty();
  // Enter opens the active row (an MCP server opens its tool detail)
  await palType("github");
  app.dom.fire(palRows()[0], "mouseenter");
  await palKey("Enter"); await app.settle(50);
  assert.ok(!pal().open);
  // the plugin, a skill, an expert, a team and a workflow
  const openBy = async (q, pick) => { app.$("#search-toggle").click(); await app.settle(); await palType(q); const r = palRows().find((x) => pick.test(text(x))); assert.ok(r, q); r.click(); await app.settle(50); };
  await openBy("orbit mail", /Orbit Mail/);
  await openBy("review", /code-review/);
  let ev = null; const seen = (e) => { ev = e.type; };
  app.window.addEventListener("arkism:open-expert", seen); app.window.addEventListener("arkism:open-team", seen);
  const flow = app.$('.nav-item[data-menu="agent"]'); flow.hidden = false; // experts, teams and workflows are found only while FLOW is on the rail
  await openBy("디자이너", /^.*디자이너/); assert.equal(ev, "arkism:open-expert");
  await openBy("디자인 리뷰", /디자인 리뷰 팀/); assert.equal(ev, "arkism:open-team");
  app.window.removeEventListener("arkism:open-expert", seen); app.window.removeEventListener("arkism:open-team", seen);
  await openBy("릴리스", /\$릴리스점검/);
  flow.hidden = true;
  // the empty actions: 기억 후보 검토, 연결 상태 보기, 설정 열기; a backdrop click and ✕ close it
  for (const label of ["새 기억 확인", "연결 상태 보기", "설정 열기"]) {
    app.$("#search-toggle").click(); await app.settle();
    palRows().find((r) => text(r) === label).click(); await app.settle(50);
    assert.ok(!pal().open, label);
  }
  app.$("#search-toggle").click(); await app.settle();
  app.dom.fire(pal().querySelector(".pal-body"), "click"); assert.ok(pal().open);
  app.dom.fire(pal(), "click"); assert.ok(!pal().open);
  app.$("#search-toggle").click(); await app.settle();
  app.$("#search-toggle").click(); await app.settle(); // already open: just focuses
  await press("닫기", pal());
  // / opens it too when the screen has no search of its own
  await home();
  app.document.activeElement = app.document.body;
  app.dom.key(app.document.body, "/"); await app.settle();
  assert.ok(pal().open);
  pal().close();
});

test("home: ? opens the shortcuts once", async () => {
  await home();
  app.document.activeElement = app.document.body;
  app.dom.key(app.document.body, "?"); await app.settle();
  const d = app.$("#keys-dialog");
  assert.ok(d?.open);
  assert.match(text(d), /단축키/);
  assert.match(text(d), /한글을 조합하는 동안/);
  d.close();
  app.dom.key(app.document.body, "?"); await app.settle();
  assert.ok(app.$("#keys-dialog").open);
  assert.equal(app.$$("#keys-dialog").length, 1);
  app.$("#keys-dialog").close();
});

test("검토: old skill versions that nobody can approve alone stay off the page", async () => {
  const off = route("GET", "/v1/skill-drafts", () => ok({ items: [{ id: "v2", skill_id: "code-review", created_at: ago(1) }] }));
  await home();
  assert.doesNotMatch(text(app.$("#table")), /스킬 새 버전/);
  off();
});

test("검토: rows count knowledge, not the runs of the hidden FLOW menu; a stalled pipeline warns", async () => {
  const offs = [
    route("GET", "/v1/crew/runs", () => ok({ items: [{ crew_run: { status: "waiting", waiting: { kind: "approval" } }, created_at: ago(1) }, { crew_run: { status: "failed" }, created_at: ago(5) }, { crew_run: { status: "failed" }, created_at: ago(500) }] })),
    route("GET", "/v1/wiki/pages", () => ok({ items: [{ review_state: "draft" }, { review_state: "approved", stale_sources: ["a"] }, { review_state: "deleted" }] })),
    route("GET", "/v1/knowledge/sources", () => ok({ items: [{ lifecycle_status: "draft" }, { lifecycle_status: "ready", trust_level: "reviewed" }, { lifecycle_status: "failed" }] })),
    route("GET", "/v1/usage/sessions", () => ok({ authority: "data_only_untrusted", items: [{ id: "u1", ended_at: ago(70) }, { id: "u2", ended_at: ago(1) }], next_cursor: "" }))
  ];
  await home();
  app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); await app.settle(100); // a new load reads every row again
  await home(); await app.settle(100);
  const body = text(app.$("#table"));
  assert.doesNotMatch(body, /워크플로우|확인 대기 1|실패 1/);
  assert.match(body, /위키 초안 1/);
  assert.match(body, /출처 바뀜 1/);
  assert.match(body, /검토 대기 자료 1/);
  assert.match(body, /자세히 보기/);
  assert.match(body, /기억 추출이 \d+일째 멈췄어요/);
  // the minute timer reads the sessions again while the home is shown
  const before = app.apiCalls.filter(([, p]) => p.startsWith("/v1/usage/sessions")).length;
  await app.settle(61000);
  assert.ok(app.apiCalls.filter(([, p]) => p.startsWith("/v1/usage/sessions")).length > before);
  offs.forEach((off) => off());
  // Failed reads hide the affected rows.
  const offs2 = [route("GET", "/v1/crew/runs", () => fail(500, "boom")), route("GET", "/v1/wiki/pages", () => fail(500, "boom"))];
  app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); await app.settle(100);
  await home(); await app.settle(100);
  assert.ok(!/이번 달 예산/.test(text(app.$("#table"))));
  offs2.forEach((off) => off());
});

test("home: a finished analysis run with no candidate is not a stall, and the 분석 window says why", async () => {
  const run = (at, extra) => route("GET", "/v1/agent_tools", () => ok({ agent_tools: { servers: [], plugins: [], requests: [], analysis_run: { at, jobs: 2, done: 1, candidates: 0, waiting: 1, dropped: 0, parked: 0, failed: 0, reason: "session_batch_wait", error: "", last_done_at: at, last_done_candidates: 0, ...extra } } }));
  const offs = [route("GET", "/v1/usage/sessions", () => ok({ authority: "data_only_untrusted", items: [{ id: "u1", ended_at: ago(70) }, { id: "u2", ended_at: ago(1) }], next_cursor: "" })), run(ago(0.5))];
  app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); await app.settle(100);
  await home(); await app.settle(100);
  assert.ok(!/기억 추출이 .*멈췄어요/.test(text(app.$("#table"))), "the run finished a job after the sessions ended");
  let d = await openWindow({ key: "extract" });
  assert.match(text(d), /마지막 분석/);
  assert.match(text(d), /대화가 끝나고 5분 쉬면 분석해요/);
  assert.ok(!d.querySelector(".ov-win-note-r"), "no stall note");
  await closeAll(); offs.pop()();
  // no run for 80 hours: a real stall; on this PC the app itself runs the analysis, so there is no server command to copy
  offs.push(run(ago(80), { last_done_at: ago(80) }));
  app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); await app.settle(100);
  await home(); await app.settle(100);
  d = await openWindow({ key: "extract" });
  assert.match(text(d.querySelector(".ov-win-note-r")), /앱이 켜져 있는 동안에만 분석해요/);
  assert.equal(d.querySelector(".ov-sum-cmd"), null);
  await closeAll(); offs.pop()();
  // the server refused the run: the action is the agent sign-in
  offs.push(run(ago(0.2), { done: 0, failed: 1, error: "401", last_done_at: ago(80) }));
  app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); await app.settle(100);
  await home(); await app.settle(100);
  d = await openWindow({ key: "extract" });
  assert.match(text(d), /로그인 만료/);
  await press("에이전트 설정 열기", d, 50);
  assert.ok(!app.$("dialog.ov-win-extract[open]"), "the window closes"); assert.match(text(app.$("#table")), /Gemini CLI/, "agent settings are shown");
  await closeAll();
  offs.forEach((off) => off());
});

// A fresh install with only Claude Code: the other agents are grey and out of 주의, and a memory extractor that cannot
// run says so in plain words with the way to fix it, on 홈 and in the status card.
test("home: agents that are not installed stay grey, and a broken memory extractor gets one plain card", async () => {
  const ids = ["claude_code", "codex", "zcode", "gemini", "grok", "opencode", "cursor"];
  const tools = (extractor, run) => route("GET", "/v1/agent_tools", () => ok({ agent_tools: { collected_at: new Date().toISOString(), servers: [], plugins: [], requests: [],
    agents: ids.map((id, i) => ({ id, name: id, found: i === 0, enabled: true })), extractor, analysis_run: run || null } }));
  let off = tools({ model: "haiku", cli: "claude", state: "login_needed", clis: { claude: "login_needed", codex: "missing", gemini: "missing" } });
  app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); await app.settle(150);
  await home(); await app.settle(100);
  assert.match(text(app.$("#table")), /기억을 뽑으려면 로그인이 필요해요/);
  assert.match(text(app.$("#table")), /로그인하기/);
  for (const id of ids.slice(1, 5)) assert.equal(app.$(`#status-agents [data-agent="${id}"]`).hidden, true, id); // the tiles in index.html
  assert.equal(app.$('#status-agents [data-agent="claude_code"]').hidden, false);
  assert.match(text(app.$("#status-list")), /기억 뽑을 모델로그인 필요/);
  assert.equal(text(app.$("#status-badge")), "주의 1", "only the extractor, not the six missing agents");
  // the host picked a model but its last run failed: the code turns into words, never shown as the main text
  off(); off = tools({ model: "codex", cli: "codex", state: "ready" }, { at: ago(0.1), jobs: 1, done: 0, failed: 1, reason: "extractor_no_json", error: "" });
  app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); await app.settle(150);
  await home(); await app.settle(100);
  assert.match(text(app.$("#table")), /기억을 뽑는 모델의 답을 읽지 못했어요/);
  assert.doesNotMatch(text(app.$("#table")), /extractor_no_json/);
  // the 분석 window: its status is the failed run (not 정상), and it names the extractor that runs, Codex, as 홈 does
  let d = await openWindow({ key: "extract" });
  const badge = d.querySelector(".ov-win-badge");
  // a 6-hour stall (the preview's sessions, depending on the clock) outranks it and is red
  if (badge.classList.contains("r")) assert.match(text(badge), /멈춤/);
  else { assert.equal(text(badge), "답을 못 읽음"); assert.ok(badge.classList.contains("a"), "a warning tone"); }
  assert.match(text(d.querySelector(".ov-stage-what")), /AI \(Codex\)/); assert.doesNotMatch(text(d), /서버 Claude/);
  await closeAll();
  // an API model's key was refused: only the server's settings fix that, so the card leads to the run instead of a sign-in or a model list
  off(); off = tools({ model: "openai-compatible:m", cli: "api", state: "ready" }, { at: ago(0.1), jobs: 1, done: 0, failed: 1, reason: "review_api_http_401", error: "" });
  app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); await app.settle(150);
  await home(); await app.settle(100);
  const refused = [...app.$$("#table .todo-item")].find((r) => /API 키를 거부했어요/.test(text(r)));
  assert.ok(refused, "the card"); assert.doesNotMatch(text(refused), /로그인하기|다른 모델 고르기|review_api_/);
  await press("자세히", refused, 100);
  d = app.$("dialog.ov-win-extract[open]");
  assert.ok(d, "the 분석 window opens"); assert.match(text(d.querySelector(".ov-sum-why")), /설정 › 에이전트에 그 주소로 저장한 키/);
  await closeAll();
  // ready and nothing failed: no card, no status row
  off(); off = tools({ model: "codex", cli: "codex", state: "ready" });
  app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); await app.settle(150);
  await home(); await app.settle(100);
  assert.doesNotMatch(text(app.$("#table")), /기억을 뽑/);
  assert.doesNotMatch(text(app.$("#status-list")), /기억 뽑을 모델/);
  d = await openWindow({ key: "extract" });
  assert.ok(!d.querySelector(".ov-win-badge").classList.contains("a"), "no failure once the run is fine");
  await closeAll();
  off();
  app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); await app.settle(150);
});

test("home: a prompt turns up in search once the gallery menu shows", async () => {
  const off = route("GET", "/v1/prompts", () => ok({ items: [{ id: "pp1", title: "썸네일 슬라이드", prompt: "표지", kind: "slide", image_prompt: { kind: "slide", title: "썸네일 슬라이드", prompt: "표지 {제목}", engine: "gpt" } }] }));
  app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); await app.settle(1500);
  const gallery = app.$('.nav-item[data-menu="gallery"]');
  gallery.hidden = false;
  await home();
  const s = search();
  s.focus(); app.dom.type(s, "썸네일"); await app.settle(300);
  const row = [...gs().querySelectorAll(".gs-row")].find((r) => /썸네일 슬라이드/.test(text(r)));
  gallery.hidden = true; off();
  assert.ok(row, "prompt row");
  assert.match(text(row), /GALLERY › 슬라이드/);
  row.click(); await app.settle(50);
  assert.ok(gs().hidden);
});

test("home: a manual connection walks the start steps; SSH errors explain themselves", async () => {
  await home();
  const form = app.$("#unlock-form");
  // a connect that works also loads everything, so wait for 연결하기 to come back
  const connect = async () => { form.requestSubmit(app.$("#ssh-button")); await app.settle(100); for (let i = 0; i < 30 && app.$("#ssh-button").disabled; i++) await app.settle(100); };
  // no host yet: the form's own check fails and the side pane says so
  form.requestSubmit(app.$("#ssh-button")); await app.settle(50);
  let pane = app.$("#ssh-error-side");
  assert.ok(pane && !pane.hidden);
  assert.match(text(pane), /연결하지 못했어요/);
  assert.match(text(app.$("#unlock-error")), /서버 주소를 넣어 주세요/);
  const [host, user, port, key] = app.$("#ssh-form").querySelectorAll("input");
  host.value = "my-server"; user.value = "me"; port.value = "2222"; key.value = "~/.ssh/id_ed25519";
  // a refused login names the kind and shows the ssh command to try
  app.fake.ssh_host_key_check = { state: "trusted" };
  app.fake.ssh_connect = new Error("ssh_auth_failed");
  await press("다시 시도", pane, 50);
  pane = app.$("#ssh-error-side");
  assert.match(text(pane), /SSH 로그인이 거부됐어요/);
  assert.match(text(pane), /ssh -p 2222 -i ~\/\.ssh\/id_ed25519 me@my-server/);
  assert.ok([...pane.querySelectorAll(".ssh-err-row")].some((r) => r.classList.contains("on")));
  await press("SSH 테스트", pane, 50);
  app.fake.ssh_connect = new Error("ssh_missing");
  form.requestSubmit(app.$("#ssh-button")); await app.settle(50);
  assert.ok(!/ssh -p/.test(text(app.$("#ssh-error-side"))), "no command when ssh itself is missing");
  app.fake.ssh_connect = { server: app.origin, token: "preview", workspace_id: "default", project_id: "default", ssh_host: "my-server" };
  // connected: 시작 2단계 lists the agents the server found
  await connect();
  assert.ok(app.$("#ssh-error-side").hidden, "a new try puts the usual hint back");
  let t = app.$("#table");
  assert.match(text(t), /이 PC에 표시/);
  assert.match(text(t), /서버 my-server가 찾은 에이전트/);
  // every switch but one off, then the last one refuses
  const flip = async () => { const on = [...app.$$("#table .switch")].filter((s) => s.getAttribute("aria-checked") === "true"); on[0].click(); await app.settle(); return on.length; };
  for (let i = 0; i < 20 && await flip() > 1; i++) { /* turn them off one by one; bounded so a stuck switch fails below */ }
  assert.match(text(app.document.body), /에이전트가 하나는 켜져 있어야 해요/);
  for (const s of app.$$("#table .switch")) if (s.getAttribute("aria-checked") === "false") { s.click(); await app.settle(); }
  // 다음 → 3단계; 이전 goes back; the three buttons there
  await press("다음 · 연결 확인", app.$("#table"));
  t = app.$("#table");
  assert.match(text(t), /SSH로 연결됐어요/);
  assert.match(text(app.document.body), /연결 정보/);
  await press("연결 상태 보기", t);
  await press("이전", app.$("#table"));
  assert.match(text(app.$("#table")), /이 PC에 표시/);
  await press("다음 · 연결 확인", app.$("#table"));
  await press("모델 연결 시험", app.$("#table"), 50);
  await connect();
  await press("에이전트 관리 · 직접 추가 ›", app.$("#table"), 50);
  await connect();
  await press("다음 · 연결 확인", app.$("#table"));
  await press("홈으로 시작하기", app.$("#table"), 50);
  assert.ok(!/SSH로 연결됐어요/.test(text(app.$("#table"))));
  // 2단계's 이전 locks the app again
  await connect();
  await press("이전", app.$("#table"), 50);
  await connect();
  await press("홈으로 시작하기", (await press("다음 · 연결 확인", app.$("#table")), app.$("#table")), 50);
});

test("home: a lost connection shows why, how to retry and the way back to this PC", async () => {
  await home();
  // the server answered with an error: its own words
  let off = route("GET", "/v1/memories?", () => fail(500, "boom"));
  app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); await app.settle(100);
  await home();
  let lost = app.$(".home-lost");
  assert.ok(lost);
  assert.ok(text(lost).length > 0, text(lost));
  assert.ok(btn("이 PC에서 쓰기", lost), "remote with a local Arkism offers it");
  await press("지금 다시 연결", lost, 100);
  await press("연결 설정", app.$(".home-lost") || lost, 50);
  // the server was not reached: where it tried, and the usual reasons beside it
  off(); off = route("GET", "/v1/memories?", () => { throw new Error("offline"); });
  app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); await app.settle(100);
  await home();
  lost = app.$(".home-lost");
  assert.match(text(lost), /me@my-server:2222에 SSH로 연결하지 못했어요/);
  const side = app.$(".home-reasons");
  assert.ok(side);
  assert.match(text(side), /PC가 잠자기에서 깨어났어요/);
  await press("연결 방법 다시 보기 ›", side, 50);
  await home();
  const reloads = app.window._reloaded || 0;
  await press("이 PC에서 쓰기", app.$(".home-lost"), 50);
  assert.equal(app.window._reloaded, reloads + 1);
  off();
  app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); await app.settle(100);
  await home();
  assert.equal(app.$(".home-lost"), null);
});

// 분류 대기·승인 대기 and the skill count showed the first page (50) while 100+ waited on the server: they now show the server totals.
test("overview and skills: counts are the server totals while more pages wait", async () => {
  let asked = 0;
  const reload = async () => { const n = asked; app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); for (let i = 0; i < 100 && asked === n; i++) await app.settle(100); await app.settle(100); };
  const cand = { id: "cx1", text: "first page", status: "candidate", kind: "user", created_at: ago(1) };
  const page = (total, facets = {}) => ok({ items: [], total, next_cursor: "", authority: "data_only", facets: { kinds: {}, repositories: {}, categories: {}, states: {}, ...facets } });
  const offs = [
    route("GET", "/v1/memory_usage", () => { asked++; return ok({ items: [] }); }),
    route("GET", "/v1/memory_candidates", (a) => ok({ items: /conflicted/.test(a.path) ? [] : [cand], next_cursor: /conflicted/.test(a.path) ? "" : "more", authority: "data_only_untrusted" })),
    route("POST", "/v1/memory_candidates/query", (a) => JSON.parse(a.body).state === "all" ? page(123, { unclassified: 77 }) : page(120)),
    route("GET", "/v1/skills?", () => ok({ items: [{ id: "s1", name: "one", status: "approved" }], next_cursor: "more", authority: "data_only_untrusted" })),
    route("POST", "/v1/skills/query", () => page(137))
  ];
  await reload();
  const steps = text(await openWindow({ key: "classify" })); await closeAll();
  assert.match(steps, /대기 77/, steps);
  assert.match(steps, /77건 중 1건/, steps);
  assert.equal(text(app.$("#count-skills")), "137");
  offs.forEach((off) => off());
  await reload();
});

test("cold palette finds and opens a skill beyond every loaded page", async () => {
  await home();
  const skill={id:"codex/humanize-example",name:"humanize-example",description:"Synthetic cold detail",version_id:"cold-version"};
  const other = {...skill,id:"shared/humanize-example",version_id:"other-version",description:"Other detail"};
  let release;
  const off = route("POST", "/v1/skills/query", ({body}) => {
    const q = JSON.parse(body).q;
    if (q === "humanize-exam") return new Promise(resolve => { release = resolve; });
    return q === skill.name ? ok({items:[other,skill,skill],total:3}) : ok({items:[],total:0});
  });
  const offVersion = route("GET", "/v1/skill_versions/cold-version", () => ok({
    id:skill.version_id, skill_id:skill.id, analysis:{external_transfer:true}
  }));
  try {
    app.dom.key(app.document.body,"k",{ctrlKey:true});
    await app.settle();
    app.dom.type(pal().querySelector(".pal-input"),"humanize-exam");
    await app.timers.tick(260); await app.dom.flush(10);
    await palType("humanize-example");
    assert.ok(release);
    release(ok({items:[],total:0})); await app.settle();
    const found=palRows().filter(r=>text(r).includes("humanize-example"));
    assert.equal(found.length,2);
    found.find(r => text(r).includes(skill.id)).click(); await app.settle(100);
    assert.match(text(app.$("#detail")), /Synthetic cold detail/);
    assert.match(text(app.$("#detail")), /보안 주의/);
    app.$("#search-toggle").click(); await app.settle();
    await palType("humanize-example");
    assert.ok(palRows().some(r => text(r).includes(skill.id) && text(r).includes("보안 주의")));
  } finally {offVersion(); off(); if(pal()?.open)pal().close();}
});
