// Home, palette search, shortcuts, start steps and the 분석 and 세션 기록 windows, driven through the booted app (testdata/app-harness.js).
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

const text = (n) => app.dom.text(n);
const win = () => app.$("dialog.ov-win[open]");
const btn = (label, root = app.document) => [...root.querySelectorAll("button")].find((b) => text(b) === label || b.getAttribute("aria-label") === label);
const press = async (label, root, ms = 0) => { const b = btn(label, root); assert.ok(b, `button ${label}`); b.click(); await app.settle(ms); return b; };
const openWindow = async (detail) => { app.window.dispatchEvent(new app.window.CustomEvent("arkism:open-overview-window", { detail })); await app.settle(50); return win(); };
const closeAll = async () => { for (const d of app.$$("dialog[open]")) d.close(); await app.settle(); };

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
  // a new memory that waits opens as the first card of 검토
  const cand = d.querySelector(".ov-detail-cand.link"), said = text(cand.querySelector("span")).slice(0, 20);
  assert.equal(text(cand.querySelector("small")), "검토 대기");
  cand.click(); await app.settle(50);
  assert.ok(!win(), "the window makes way for the card");
  assert.ok(text(app.$(".rv-card .rv-text")).startsWith(said), said);
  await openWindow({ wide: "sessions" }); await app.settle(50); d = win();
  d.querySelectorAll(".ov-wide-row")[0].click(); await app.settle();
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
  await press("새로고침", win(), 50); // reads the list again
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
  // nor is an answer about something else opened, or kept among the memories
  const offOther = route("GET", "/v1/memories/x9", () => ok({ items: [] }));
  await home(); app.dom.type(search(), "orbit"); await app.settle(300);
  assert.doesNotMatch(text(app.document.body), /이 기억을 열지 못했어요/, "the first notice is gone");
  [...gs().querySelectorAll(".gs-row")].find((r) => /서버에서만/.test(text(r))).click(); await app.settle(50);
  assert.match(text(app.document.body), /이 기억을 열지 못했어요/);
  await home();
  assert.ok(app.$(".rv-card"), "검토 still draws its cards");
  offOther();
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

test("검토: a skill version that waits for a person is a row that opens the page where it is approved", async () => {
  const draft = (id, more = {}) => ({ id, skill_id: "code-review", name: "code-review", created_at: ago(1), ...more });
  let items = [draft("v3"), draft("v2"), { ...draft("old", { stale: true }), skill_id: "gone" }];
  const off = route("GET", "/v1/skill-drafts", () => ok({ items }));
  const reload = async () => { await home(); app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); await app.settle(100); await home(); };
  await reload();
  const row = () => app.$$("#table .home-first .todo-item").find((r) => r.dataset.id === "todo:drafts");
  assert.match(text(row()), /스킬 새 버전 확인: code-review/); // the newest one of the skill; a stale one is nothing to decide
  btn("검토하기", row()).click(); await app.settle(50);
  assert.match(text(app.$("#title")), /code-review 개선하기/);
  assert.equal(app.$("#table .v4s-steps [aria-current]").textContent.includes("검토·승인"), true);
  app.$(".page-back").click(); await app.settle(50); // ← 검토
  assert.ok(row());
  items = []; await reload();
  assert.ok(!row());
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
  assert.equal(app.$('#status-agents [data-agent="antigravity"]').hidden, true, "an older host does not know it");
  assert.equal(app.$('#status-agents [data-agent="claude_code"]').hidden, false);
  assert.match(text(app.$("#status-list")), /기억 뽑을 모델로그인 필요/);
  assert.equal(text(app.$("#status-badge")), "주의 1", "only the extractor, not the six missing agents");
  await app.window.ArkismI18n.setLang("en");
  try { await app.click("#status-toggle", 100); assert.doesNotMatch(text(app.$("#status-card")), /[가-힣]/, "the values are words too, not only the labels"); }
  finally { await app.window.ArkismI18n.setLang("ko"); await app.click("#status-toggle", 100); }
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
  assert.match(text(d.querySelector(".ov-stage-what")), /쓰는 AI: Codex/); assert.doesNotMatch(text(d), /서버 Claude/);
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
test("검토 and skills: counts are the server totals while more pages wait", async () => {
  let asked = 0;
  const reload = async () => { const n = asked; app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); for (let i = 0; i < 100 && asked === n; i++) await app.settle(100); await app.settle(100); };
  const cand = { id: "cx1", text: "first page", status: "candidate", kind: "user", created_at: ago(1) };
  const page = (total, facets = {}) => ok({ items: [], total, next_cursor: "", authority: "data_only", facets: { kinds: {}, repositories: {}, categories: {}, states: {}, ...facets } });
  const offs = [
    route("GET", "/v1/memory_usage", () => { asked++; return ok({ items: [] }); }),
    route("GET", "/v1/memory_candidates", (a) => ok({ items: /conflicted/.test(a.path) ? [] : [cand], next_cursor: /conflicted/.test(a.path) ? "" : "more", authority: "data_only_untrusted" })),
    route("POST", "/v1/memory_candidates/query", (a) => page(JSON.parse(a.body).state === "all" ? 123 : 120)),
    route("GET", "/v1/skills?", () => ok({ items: [{ id: "s1", name: "one", status: "approved" }], next_cursor: "more", authority: "data_only_untrusted" })),
    route("POST", "/v1/skills/query", () => page(137))
  ];
  await reload();
  await home();
  assert.ok(app.$$(".rv-chip").map(text).includes("새 기억120"), app.$$(".rv-chip").map(text).join(" "));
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

test("검토 names an assistant that waits to be connected, and its row opens the request in 설정 › 연결", async () => {
  const asks = [{ id: "r1", number: "482 913", client_name: "Chat app", redirect_host: "chat.example", redirect_uri: "https://chat.example/cb", access: "write", expires_at: new Date(Date.now() + 600000).toISOString() }], sent = [];
  const off = [route("GET", "/v1/oauth/requests", () => ok({ items: asks })), route("POST", "/v1/oauth/requests/r1/decide", (a) => { sent.push(JSON.parse(a.body)); asks.length = 0; return ok({}); })];
  const again = async () => { const saved = new app.window.Event("storage"); saved.key = "arkism.popout-saved"; app.window.dispatchEvent(saved); await app.settle(1500); };
  await home();
  await again();
  const row = app.$('.todo-item[data-id="todo:connect"]');
  assert.match(text(row), /연결 요청 1개/);
  const count = () => text(app.$('.nav-item[data-menu="home"]')), before = count();
  row.click(); await app.settle(50);
  assert.equal(text(app.$(".cr-number")), "482 913");
  await app.settle(1000);
  await press("거절하기", app.$(".cr-card"), 50);
  assert.deepEqual([sent.length, sent[0].decision], [1, "deny"]);
  assert.ok(!app.$(".cr-card"));
  assert.notEqual(count(), before, "the count goes down without a reload");
  await home();
  await again();
  assert.ok(!app.$('.todo-item[data-id="todo:connect"]'));
  // one that ends between 검토 and the settings: the page says so and the count follows
  asks.push({ id: "r2", number: "111 222", client_name: "Chat app", redirect_host: "chat.example", redirect_uri: "https://chat.example/cb", access: "read", expires_at: new Date(Date.now() + 600000).toISOString() });
  await home();
  await again();
  const waiting = count();
  asks.length = 0;
  app.$('.todo-item[data-id="todo:connect"]').click(); await app.settle(50);
  assert.ok([...app.document.querySelectorAll(".pg-hint")].some((n) => !n.hidden && /기다리던 연결 요청이 끝났어요/.test(text(n))));
  assert.notEqual(count(), waiting);
  off.forEach((f) => f());
});
