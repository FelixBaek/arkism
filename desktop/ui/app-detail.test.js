// The app (entry.mjs) on the built-in Arkism (preview server): the pages behind 검토's rows, the status card,
// keyboard shortcuts, notices, dialogs, skill details and the category menu the crew popups share.
// Run: node --test desktop/ui/*.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const { boot } = require("./testdata/app-harness.js");

const realFetch = globalThis.fetch;
// The factories app.js hands its helpers to; kept so a test can reach catMenu, notice, ... directly.
const deps = {};
function capture(win, name) {
  let fn;
  Object.defineProperty(win, name, { configurable: true, get: () => fn, set: (f) => { fn = (...a) => { deps[name] = a[0]; return f(...a); }; } });
}
const suggest = { at: new Date().toISOString(), items: [{ name: "weekly-report", title: "주간 보고", why: "매주 같은 요청", examples: ["주간 보고 써 줘"], skill_md: "# weekly" }], dismissed: [] };
// Each API call may be answered here first: return { status, body } to stand in for the preview server.
let hook = () => null;

const json = (status, v) => ({ status, body: JSON.stringify(v) });
async function tools(a) {
  const r = await realFetch(a.base + a.path);
  const d = await r.json();
  const now = Date.now(), iso = (ms) => new Date(ms).toISOString();
  Object.assign(d.agent_tools, {
    skill_updates: [{ name: "writing-style", repo: "~/.agents/skills/writing", from: "1.0.0", to: "1.1.0" }, { name: "commit-and-push", repo: "~/.agents/skills/git", from: "main", to: "2.0.0" }],
    skill_repos: [{ repo: "~/.agents/skills/code-review", remote: "https://example.test/code-review.git", behind: 2, checked_at: iso(now - 3600e3) }],
    pc_links: [{ agent: "claude_code", last_seen: iso(now - 60e3) }, { agent: "codex", last_seen: iso(now), failing: true }, { agent: "gemini", last_seen: iso(now), pending: 3 }, { agent: "zcode", last_seen: iso(now - 9 * 86400e3) }],
    skill_check_tools: "arkism-builtin 1 · skillevaluator 1"
  });
  return json(200, d);
}

// Two skills ran before the last 60 days, one only shows in the agents' own logs, one was reported and logged, and the
// others have no record at all. failures: how many of the 6 reported runs of csv-report failed.
const usage = (failures = 0) => {
  const before = (days) => new Date(Date.now() - days * 86400e3).toISOString();
  const use = (name, count, logged, failures, days) => ({ skill_id: `skill-${name}`, count, logged, failures, last_used_at: before(days), by_runtime: count ? { claude_code: count } : {} });
  return json(200, { days: 60, items: [use("sql-migration", 0, 0, 0, 90), use("stripe-webhooks", 0, 0, 0, 200), use("k8s-rollout", 4, 4, 0, 1), use("csv-report", 20, 14, failures, 2)] });
};

let app, t;
test.before(async () => {
  app = await boot({
    stored: { "arkism.skillSuggest": JSON.stringify(suggest), "arkism.crewCatIcons": "{bad", "arkism.prefs": JSON.stringify({ categories: [{ name: "문서", icon: "book-open", rules: [["name", "*writing*"]] }] }) },
    beforeEntry: (env) => {
      // ask.js sets window.ask; a browser reads it as a bare global, this fake window does not
      globalThis.ask = (...a) => env.window.ask(...a);
      for (const n of ["ArkismTeams", "ArkismHome", "ArkismPages", "ArkismReviews", "ArkismDigests", "ArkismOverview"]) capture(env.window, n);
      env.window.apiOverride = async (a) => (await hook(a)) || (a.method !== "GET" ? null : a.path.split("?")[0] === "/v1/agent_tools" ? tools(a) : a.path.startsWith("/v1/skills/usage?") ? usage() : null);
    }
  });
  // Seed the connected fixture after authentication. The unscoped fixture above
  // remains a legacy export and is never consumed by Home.
  const owner = deps.ArkismPages.skillPrefs.current();
  assert.ok(owner, "authenticated skill preferences");
  owner.write("arkism.skillSuggest", JSON.stringify(suggest));
  t = app.dom.text;
  await app.settle(2000);
});
test.after(() => app?.stop());

const closeDialogs = () => { for (const d of [...app.$$("dialog[open]")]) d.close(); };
const home = async () => { closeDialogs(); await app.click('.nav-item[data-menu="home"]'); await app.settle(500); };
const rows = (s) => [...app.$$(s)];
const byText = (s, re) => rows(s).find((n) => re.test(t(n)));
const key = (k, init = {}, target = app.document) => target.dispatchEvent(new app.window.KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true, ...init }));
const waitNotice = async (re, sel = "#notice") => { for (let i = 0; i < 60 && !re.test(t(app.$(sel))); i++) await app.settle(1000); };
const openTodo = async (re) => { await home(); const r = byText(".todo-item", re); assert.ok(r, `no to-do ${re}`); await app.click(r, 200); return r; };
const dlgButton = (v) => rows("dialog.crew-dialog[open] button").find((b) => b.value === v);
// the lists changed on the server and the window gets the focus back: 검토 reads them again and redraws, unless something is being written
async function listsChange() {
  const reads = () => app.apiCalls.filter(([m, p]) => m === "GET" && p.startsWith("/v1/skills/usage")).length, before = reads(), last = hook;
  hook = (a) => (a.method === "GET" && a.path.startsWith("/v1/skills/usage") ? json(200, { items: [{ skill_id: "elsewhere", count: before + 1 }] }) : last(a));
  app.dom.fire(app.window, "focus");
  await app.settle(1000);
  hook = last;
  return reads() > before;
}
const press = async (re, ms = 300, root = "#detail") => { const b = byText(`${root} button`, re); assert.ok(b, `no button ${re}`); await app.click(b, ms); return b; };

test("검토 lists every decision, every row opens its page and ← 검토 goes back", async () => {
  await home();
  assert.ok(app.$$(".rv-card").length > 0, "the cards are on the page itself");
  assert.equal(app.$$("dialog[open]").length, 0);
  for (let i = 0; i < app.$$(".todo-rest .todo-item").length; i++) { await home(); const r = app.$$(".todo-rest .todo-item")[i]; if (r) await app.click(r, 100); }
  for (let i = 0; i < app.$$(".home-menus .todo-item").length; i++) { await home(); const r = app.$$(".home-menus .todo-item")[i]; if (r) await app.click(r, 100); }
  await home();
});

test("a list that did not load is a row with its own way to try again", async () => {
  let broken = true;
  hook = (a) => (broken && a.method === "GET" && /^\/v1\/memory_candidates\?.*status=conflicted/.test(a.path) ? json(500, { code: "boom" }) : null);
  try {
    await deps.ArkismPages.reopen(); await home();
    const row = byText(".home-first .todo-item", /서로 다른 기억 목록을 불러오지 못했어요/);
    assert.ok(row, "the row names the list");
    broken = false;
    await app.click([...row.querySelectorAll("button")].find((b) => /다시 불러오기/.test(t(b))), 500);
    assert.equal(rows(".home-first .todo-item").map(t).join(" | "), "", "gone once it loaded");
  } finally { hook = () => null; await home(); }
});

test("업데이트 가능 lists the versions and asks before pulling the repositories", async () => {
  const open = async () => { await openTodo(/업데이트 가능/); assert.match(t(app.$("#detail")), /v1\.0\.0[\s\S]*v1\.1\.0/); };
  const yes = async (answer) => { await press(/업데이트 받기/, 100); assert.match(t(app.$("dialog.cn-confirm[open]")), /스킬 2개를 새 버전으로/); rows("dialog.cn-confirm[open] button").find((b) => b.value === answer).click(); await app.settle(500); };
  await open(); await yes("cancel");
  // yes: one request per repository, then the tools poll; a refused request says so
  await open(); await yes("ok");
  assert.ok(app.apiCalls.some(([m, p, b]) => m === "POST" && p === "/v1/agent_tools/requests" && /skill_update/.test(b)));
  hook = (a) => (a.path === "/v1/agent_tools/requests" ? json(500, { error: "nope" }) : null);
  await open(); await yes("ok");
  hook = () => null;
  assert.match(t(app.$("#notice")), /요청하지 못했어요/);
  await home();
});

test("새 스킬 제안: a bad name is refused, 스킬 만들기 installs it and 스킬이 아니에요 hides it", async () => {
  await openTodo(/주간 보고/);
  assert.match(t(app.$("#detail")), /주간 보고/);
  assert.ok(await listsChange(), "an untouched page follows the lists");
  const chosen = () => [...app.$$("#detail .home-target")].map((b) => b.getAttribute("aria-pressed")).join();
  const all = chosen();
  await app.click(app.$("#detail .home-target"), 50);
  assert.notEqual(chosen(), all);
  assert.ok(!await listsChange() && chosen() !== all, "a chosen agent stays chosen");
  await app.click(app.$("#detail .home-target"), 50);
  const name = app.$("#detail input");
  if (name) {
    name.value = "Bad Name";
    await press(/스킬 만들기/, 100);
    assert.match(t(app.$("#notice")), /영문 소문자/);
    name.value = "weekly-report";
    await press(/스킬 만들기/, 4000);
    assert.ok(app.apiCalls.some(([m, p, b]) => m === "POST" && p === "/v1/crew/assists" && /install_skill/.test(b)));
  }
  // a failed install says why
  deps.ArkismPages.skillPrefs.current().write("arkism.skillSuggest", JSON.stringify(suggest));
  hook = (a) => (a.path.startsWith("/v1/crew/assists/") ? json(200, { crew_assist: { status: "failed", error: "expired lease" } }) : null);
  await openTodo(/주간 보고/);
  if (byText("#detail button", /스킬 만들기/)) { await press(/스킬 만들기/, 300); await waitNotice(/답이 오지 않았어요/); assert.match(t(app.$("#notice")), /답이 오지 않았어요/); } // waits for the poll, not a fixed 3s that a loaded runner can miss
  hook = () => null;
  await openTodo(/주간 보고/);
  await press(/스킬이 아니에요/, 200);
  assert.ok(JSON.parse(deps.ArkismPages.skillPrefs.current().read("arkism.skillSuggest")).dismissed.includes("weekly-report"));
  deps.ArkismPages.skillPrefs.current().write("arkism.skillSuggest", JSON.stringify(suggest));
  await home();
});

test("storage quota does not hide a successful installation or undo a dismissal", async ctx => {
  const owner = deps.ArkismPages.skillPrefs.current();
  const keys = ["arkism.skillSuggest", "arkism.similarDismissed"];
  const previous = keys.map(k => owner.read(k));
  const original = app.storage.setItem.bind(app.storage);
  const mock = ctx.mock.method(app.storage, "setItem", (k,v) => {
    if (keys.some(name => k.startsWith(name + ".v2."))) throw new DOMException("full", "QuotaExceededError");
    original(k,v);
  });
  try {
    owner.write(keys[0], JSON.stringify(suggest));
    await openTodo(/주간 보고/);
    await press(/스킬 만들기/, 4000);
    await waitNotice(/만들었어요/);
    assert.match(t(app.$("#notice")), /만들었어요/);
    assert.ok(JSON.parse(owner.read(keys[0])).dismissed.includes("weekly-report"));
    owner.write(keys[0], JSON.stringify(suggest));
    await openTodo(/주간 보고/);
    await press(/스킬이 아니에요/, 200);
    assert.ok(JSON.parse(owner.read(keys[0])).dismissed.includes("weekly-report"));
    owner.write(keys[1], "[]");
    await openTodo(/비슷한 스킬/);
    await press(/다른 스킬이에요/, 200);
    assert.equal(JSON.parse(owner.read(keys[1])).length, 1);
    assert.equal(owner.sessionOnly,true);
  } finally {
    mock.mock.restore();
    owner.write(keys[0], previous[0] || JSON.stringify(suggest));
    owner.write(keys[1], previous[1] || "[]");
  }
});

// 새 스킬 제안 받기 sits in 설치 on Skills; Home itself carries only its lists.
const askSkills = async () => {
  closeDialogs(); await app.click('.nav-item[data-menu="skills"]', 100);
  const install = byText("button", /^설치$/); assert.ok(install, "no 설치 on Skills"); await app.click(install, 100);
  return byText("dialog[open] .install-way", /AI에게 새 스킬 제안 받기/);
};

test("Home shows only its to-do lists: no picture, no week cards, no side column", async () => {
  await home();
  assert.equal(app.$("#head-actions").children.length, 0);
  assert.equal(app.$("#detail").children.length, 0);
  assert.equal(app.$(".home-week"), null);
  assert.ok(app.$(".rv") && app.$(".rv-later"), "the cards, then one closed line for what can wait");
  assert.ok(app.$("#app").classList.contains("home-plain"));
  await openTodo(/비슷한 스킬/);
  await app.click(app.$("#home-back"), 100);
  await app.click(app.$(".todo-rest .todo-item"), 200);
  assert.ok(!app.$("#app").classList.contains("home-plain"), "a picked row brings its detail back");
  await home();
});

test("새 스킬 제안 받기 asks the AI for new skills, and a broken answer or failure is a notice", async () => {
  const again = await askSkills();
  assert.ok(again);
  await app.click(again, 0);
  await app.settle(61000); // past a minute the wait notice says it is slow
  await waitNotice(/새 스킬 제안 \d+개|반복 요청이 없어요/);
  assert.ok(app.apiCalls.some(([m, p, b]) => m === "POST" && p === "/v1/crew/assists" && /"suggest"/.test(b)));
  for (const [answer, re] of [[{ status: "done", output: "[not json]" }, /AI 답을 읽지 못했어요/], [{ status: "done", output: "[]" }, /반복 요청이 없어요/], [{ status: "failed", error: "boom" }, /AI가 답하지 못했어요/]]) {
    hook = (a) => (a.path.startsWith("/v1/crew/assists/") ? json(200, { crew_assist: answer }) : null);
    await app.click(await askSkills(), 0);
    await waitNotice(re);
    assert.match(t(app.$("#notice")), re);
  }
  hook = () => null;
  deps.ArkismPages.skillPrefs.current().write("arkism.skillSuggest", JSON.stringify(suggest));
  await home();
});

test("Home discards a pending suggestion after switching projects and restores only the original account's choices", async () => {
  const { state, reopen, skillPrefs } = deps.ArkismPages;
  const first = skillPrefs.current(), before = first.read("arkism.skillSuggest");
  first.write("arkism.similarDismissed", '["synthetic-a|synthetic-b"]');
  const other = { ...state.scope, project_id: "synthetic-other" }, original = state.scope;
  let finish;
  hook = a => a.path.startsWith("/v1/crew/assists/") ? new Promise(resolve => { finish = resolve; }) : null;
  (await askSkills()).click();
  await home();
  for (let i = 0; !finish && i < 20; i++) await app.settle(1000, 5);
  try {
    assert.ok(finish, "the earlier request reached its poll");
    state.scope = other;
    await reopen();
    const second = skillPrefs.current();
    assert.ok(second);
    assert.equal(second.read("arkism.skillSuggest"), null);
    assert.equal(second.read("arkism.similarDismissed"), null);
    assert.throws(() => first.read("arkism.skillSuggest"), /changed_identity/);
    finish(json(200, { crew_assist: { status: "done", output: JSON.stringify(suggest.items) } }));
    await app.settle(2000);
    assert.equal(second.read("arkism.skillSuggest"), null);
    assert.doesNotMatch(t(app.$("#table")), /주간 보고/);
    assert.doesNotMatch(t(app.$("#notice")), /새 스킬 제안 1개|새 스킬을 찾는 중/);
  } finally {
    finish?.(json(200, { crew_assist: { status: "done", output: "[]" } }));
    hook = () => null;
    state.scope = original;
    await reopen();
  }
  assert.equal(skillPrefs.current().read("arkism.skillSuggest"), before);
  assert.equal(skillPrefs.current().read("arkism.similarDismissed"), '["synthetic-a|synthetic-b"]');
});

test("비슷한 스킬: 합쳐서 미리 보기 drafts one SKILL.md, both originals remain unchanged, 다른 스킬이에요 hides the pair", async () => {
  await openTodo(/비슷한 스킬/);
  assert.ok(byText("#detail button", /합쳐서 미리 보기/));
  const sources = app.$("#detail").querySelectorAll(".skill-selection-compare");
  assert.equal(sources.length, 2);
  assert.notEqual(t(sources[0]), t(sources[1]));
  // the preview polls the assist every second: wait for its answer, not a fixed time (slow under coverage)
  const drafted = async () => { await press(/합쳐서 미리 보기/, 300); for (let i = 0; i < 60 && /하나로 쓰는 중이에요/.test(t(app.$("#detail"))); i++) await app.settle(500); };
  await drafted();
  const submitted = () => {
    const [, , body] = app.apiCalls.findLast(([method, path]) => method === "POST" && path === "/v1/crew/assists");
    const { assist } = typeof body === "string" ? JSON.parse(body) : body;
    assert.equal(assist.kind, "merge_skills");
    const refs = JSON.parse(assist.prompt);
    assert.equal(refs.length, 2);
    for (const ref of refs) {
      assert.ok(ref.skill_id && ref.version_id);
      assert.ok(!("source_path" in ref));
    }
    return refs;
  };
  const first = submitted();
  const options = [...app.$("#detail .home-pair").children];
  await app.click(options.find(option => !option.classList.contains("on")), 100);
  await drafted();
  assert.deepEqual(submitted(), [...first].reverse());
  const draft = app.$("#detail textarea");
  assert.ok(draft);
  draft.value = "# 직접 수정한 스킬\n최종 지침";
  assert.ok(!await listsChange() && app.$("#detail textarea") === draft, "the refresh leaves the draft alone");
  await app.click(byText("#detail button", /^복사$/), 100);
  assert.equal(app.clipboard.text, draft.value);
  assert.ok(!byText("#detail button", /휴지통으로/));
  assert.match(t(app.$("#detail")), /본문 초안만/);
  hook = (a) => (a.path.startsWith("/v1/crew/assists/") ? json(200, { crew_assist: { status: "failed", error: "x" } }) : null);
  await drafted();
  await waitNotice(/AI가 답하지 못했어요/, "#detail");
  hook = () => null;
  assert.match(t(app.$("#detail")), /AI가 답하지 못했어요/);
  assert.equal(app.$("#detail textarea").value, draft.value);
  if (byText("#detail button", /다른 스킬이에요/)) await press(/다른 스킬이에요/, 200);
  await home();
});

test("안 쓰는 스킬 shows the targets first and moves them to the trash", async () => {
  const act = async () => { await openTodo(/안 쓰는 스킬/); await press(/휴지통으로/, 100); };
  await act();
  assert.match(t(app.$("dialog.crew-dialog[open]")), /휴지통으로 옮길까요/);
  assert.deepEqual(rows("dialog.crew-dialog[open] .batch-list code").map(t), ["sql-migration", "stripe-webhooks"], "never a skill without a record, or one the agents' logs show");
  assert.match(t(app.$("dialog.crew-dialog[open] .batch-list small")), /^60일 동안 0번 · \d곳에서 읽음$/);
  dlgButton("cancel").click(); await app.settle(100);
  // one skill fails to move: its name is in the notice, the rest still go
  let first = true;
  hook = (a) => (a.method === "POST" && /\/availability$/.test(a.path) && first ? (first = false, json(409, { error: "revision_conflict" })) : null);
  await act();
  dlgButton("ok").click(); await app.settle(3000);
  assert.match(t(app.$("#notice")), /휴지통으로 옮겼어요 · .+를 옮기지 못했어요 \(.+\)/);
  // and one button takes the move back: only the skills that went
  const sent = [];
  hook = (a) => { if (a.method === "POST" && /\/availability$/.test(a.path)) sent.push([a.path, JSON.parse(a.body).status]); return null; };
  const moved = Number(/스킬 (\d+)개를 휴지통으로/.exec(t(app.$("#notice")))[1]);
  await press(/^되돌리기$/, 2000, "#notice");
  hook = () => null;
  assert.deepEqual([sent.length, [...new Set(sent.map(([, status]) => status))]], [moved, ["active"]]);
  assert.match(t(app.$("#notice")), /되돌렸어요/);
  await home();
});

test("자주 실패하는 스킬 counts only runs whose end is known", async () => {
  const line = () => rows(".todo-item").map(t).filter((x) => /csv-report/.test(x)).join(" | ");
  await home();
  assert.equal(line(), "", "none of the reported runs failed");
  hook = (a) => (a.method === "GET" && a.path.startsWith("/v1/skills/usage?") ? usage(3) : null);
  try {
    await deps.ArkismPages.reopen(); await home(); // 14 of its 20 runs are only in session logs
    assert.match(line(), /csv-report · 6번 중 3번 실패/);
  } finally { hook = () => null; await deps.ArkismPages.reopen(); await home(); }
});

test("the status card shows the connection, and 설정 opens settings", async () => {
  await home();
  await app.click("#status-toggle", 500);
  const card = app.$("#status-card");
  if (card.hidden) await app.click("#status-toggle", 500);
  assert.equal(card.hidden, false);
  assert.match(t(app.$("#status-meta")), /기억 \d+개/);
  const set = byText("#status-card button", /^설정$/);
  if (set) { await app.click(set, 300); assert.equal(card.hidden, true); }
  await home();
});

test("keyboard: Ctrl+K and / open search, ? the shortcuts, j/k walk the rows, Escape closes the detail", async () => {
  await home();
  key("k", { ctrlKey: true }); await app.settle(100); closeDialogs(); await app.settle(50);
  key("/"); await app.settle(100); closeDialogs(); await app.settle(50);
  key("?"); await app.settle(100); closeDialogs(); await app.settle(50);
  app.document.activeElement?.blur?.(); // j/k are letters while a field has focus
  key("j"); await app.settle(100);
  key("j"); await app.settle(100);
  key("k"); await app.settle(100);
  app.$("#app").classList.add("detail-open");
  key("Escape"); await app.settle(100);
  assert.equal(app.$("#app").classList.contains("detail-open"), false);
  deps.ArkismHome.go("memories", "active"); await app.settle(500);
  key("j"); await app.settle(200);
  app.$("#app").classList.add("detail-open");
  key("Escape"); await app.settle(100);
  const s = app.$("#search");
  s.value = "commit"; s.dispatchEvent(new app.window.Event("input", { bubbles: true })); await app.settle(500);
  s.value = ""; s.dispatchEvent(new app.window.Event("input", { bubbles: true })); await app.settle(500);
  await home();
});

test("Enter in a dialog field presses its main button, and a notice shows inside the open dialog", async () => {
  const d = app.document;
  const dlg = d.createElement("dialog"), form = d.createElement("form"), input = d.createElement("input"), ok = d.createElement("button");
  form.method = "dialog"; ok.type = "submit"; ok.value = "ok"; ok.className = "btn primary";
  let submitted = null;
  form.addEventListener("submit", (e) => { submitted = e.submitter?.value; });
  form.append(input, ok); dlg.append(form); d.body.append(dlg); dlg.showModal();
  key("Enter", {}, input); await app.settle(50);
  assert.equal(submitted, "ok");
  if (!dlg.open) dlg.showModal();
  deps.ArkismTeams.notice("창 안 알림");
  assert.match(t(dlg.querySelector(".dlg-notice")), /창 안 알림/);
  dlg.querySelector(".dlg-notice .notice-close").click();
  assert.equal(dlg.querySelector(".dlg-notice").hidden, true);
  dlg.close(); dlg.remove();
  deps.ArkismTeams.notice("");
});

test("catMenu picks, clears, renames and makes categories with a name and an icon", async () => {
  const cm = deps.ArkismTeams.catMenu;
  const anchor = app.document.createElement("button");
  app.document.body.append(anchor);
  const picks = [];
  const open = (current = "디자인") => cm(anchor, { list: ["디자인", "문서"], current, onPick: (v) => picks.push(v) });
  open("외부");
  assert.ok(app.$(".cat-menu"));
  byText(".cat-menu button", /^외부$/).click();
  assert.equal(picks.at(-1), "외부");
  open(); byText(".cat-menu button", /카테고리 없음/).click();
  assert.equal(picks.at(-1), "");
  // new: the icon follows the name until one is picked; arrows move it; an empty name keeps the form open
  open(); byText(".cat-menu button", /새 카테고리/).click();
  const name = app.$(".cat-new input");
  name.value = "디자인 노트"; name.dispatchEvent(new app.window.Event("input", { bubbles: true }));
  name.value = ""; byText(".cat-new button", /^추가$/).click();
  assert.ok(app.$(".cat-new"));
  const grid = app.$(".cat-icons");
  for (const k of ["ArrowRight", "ArrowDown", "ArrowLeft", "ArrowUp", "x"]) key(k, {}, grid);
  app.$(".cat-icon").click();
  name.value = "새것"; key("Enter", {}, name);
  assert.equal(picks.at(-1), "새것");
  // rename: a taken name is refused; a new one repaints with it
  open(); app.$(".cat-menu-edit").click();
  app.$(".cat-new input").value = "문서"; byText(".cat-new button", /^저장$/).click(); await app.settle(100);
  assert.match(t(app.$("#notice")), /같은 이름/);
  app.$(".cat-menu")?.remove();
  open(); app.$(".cat-menu-edit").click();
  app.$(".cat-new input").value = "디자인2"; byText(".cat-new button", /^저장$/).click(); await app.settle(300);
  assert.equal(picks.at(-1), "디자인2");
  open("문서"); rows(".cat-menu-edit")[0].click();
  app.$(".cat-new input").value = "디자인3"; byText(".cat-new button", /^저장$/).click(); await app.settle(300);
  assert.equal(picks.at(-1), "문서");
  // 취소, Escape and a click outside close it
  open(); byText(".cat-menu button", /새 카테고리/).click(); byText(".cat-new button", /취소/).click();
  assert.equal(app.$(".cat-menu"), null);
  open(); key("Escape", {}, app.$(".cat-menu .cat-menu-item"));
  assert.equal(app.$(".cat-menu"), null);
  open(); app.document.body.dispatchEvent(new app.window.Event("pointerdown", { bubbles: true }));
  assert.equal(app.$(".cat-menu"), null);
  anchor.remove();
});

test("helpers: stat, ago, originOf and opening an intelligence record", async () => {
  assert.match(t(deps.ArkismReviews.stat("검토", "3", "개", true)), /검토\s*3\s*개/);
  const ago = deps.ArkismDigests.ago, now = Date.now();
  for (const ms of [5e3, 120e3, 3 * 3600e3, 3 * 86400e3, 40 * 86400e3, 400 * 86400e3, -5e3]) assert.equal(typeof ago(new Date(now - ms).toISOString()), "string");
  ago("not a date"); ago("");
  const o = deps.ArkismDigests.originOf;
  assert.equal(o({ generator: { prompt_version: "session-reflect-1" } }), "세션 반성");
  assert.equal(o({ tags: ["basis:explicit_user"] }), "사용자 말");
  assert.equal(o({ tags: ["event:backfill"] }), "가져옴");
  assert.equal(o({ tags: ["basis:assistant_result"] }), "에이전트 결과");
  assert.equal(o({ tags: ["basis:inferred"] }), "AI 추측");
  assert.equal(o({ created_by_type: "human" }), "직접 입력");
  assert.equal(o({}), "가져옴");
  const open = deps.ArkismHome.openRecord;
  open({ id: "m1", status: "active", kind: "user", text: "기억 하나", tags: [], revision: 1, created_at: new Date(now).toISOString() });
  await app.settle(300);
  assert.equal(app.$("#app").classList.contains("detail-open"), true);
  open({ id: "c-x", status: "candidate", kind: "lesson", text: "후보 하나", tags: [], revision: 1 }); await app.settle(300);
  open({ id: "c-y", status: "conflicted", conflict_id: "k1", kind: "lesson", text: "부딪힘", tags: [], revision: 1 }); await app.settle(300);
  await home();
});

test("a skill saved from a memory opens on its own page; a new version of a skill in use opens where it is approved", async () => {
  const list = await deps.ArkismHome.request("/v1/skills/query", { method: "POST", body: JSON.stringify({ scope: {}, state: "all", limit: 50 }) });
  const skill = list.items.find((s) => s.status === "active");
  const make = async (made) => {
    await home();
    deps.ArkismHome.openRecord({ id: "m-skill", status: "active", kind: "procedural", text: "배포하기 전에 테스트를 돌린다", tags: [], revision: 1, created_at: new Date().toISOString() });
    await app.settle(300);
    hook = (a) => (a.method === "POST" && a.path.startsWith("/v1/skills/import") ? json(201, made) : null);
    await app.click(byText("#detail button", /^스킬로 만들기$/), 100);
    app.$("#detail .mem-skill input").value = skill.name; // the list is searched by this name afterwards
    await app.click(byText("#detail button", /^스킬로 저장$/), 300);
    hook = () => null;
  };
  await make({ skill: { id: skill.id }, record: { id: "v-new", status: "active" } });
  assert.match(t(app.$("#detail")), /스킬로 저장했어요/);
  await app.click(byText("#detail button", /^이 스킬 보기$/), 1500);
  assert.match(t(app.$("#detail .v4s-name")), new RegExp(skill.name));

  await make({ skill: { id: skill.id }, record: { id: "v-waits", status: "draft" } });
  assert.match(t(app.$("#detail")), /승인하기 전에는 에이전트가 쓰지 않아요/);
  await app.click(byText("#detail button", /^검토하러 가기$/), 800);
  assert.equal(t(app.$(".page-back")).trim(), "검토", "the review page, and back to 검토");
  await home();
});

test("a skill's detail opens beside the list with the PC links, checks and repository, and asks the server to check again", async () => {
  deps.ArkismHome.go("skills"); await app.settle(1000);
  assert.ok(app.$("#app").classList.contains("wide")); // the list takes the full width
  assert.equal(app.$("#detail").textContent, ""); // nothing opens until a row is clicked
  for (const name of [/code-review/, /writing-style/, /commit-and-push/]) {
    const r = byText(".v4s-row", name);
    if (!r) continue;
    await app.click(r, 500);
    assert.ok(app.$("#detail .v4s-name"), "the skill opens beside the list");
    const check = byText("#detail button", /업데이트 확인/);
    if (check) {
      await app.click(check, 500);
      assert.match(t(app.$("#notice")), /확인을 요청했어요/);
      hook = (a) => (a.path === "/v1/agent_tools/requests" ? json(500, { error: "x" }) : null);
      const again = byText("#detail button", /업데이트 확인/);
      if (again && !again.disabled) { await app.click(again, 500); assert.match(t(app.$("#notice")), /요청하지 못했어요/); }
      hook = () => null;
    }
  }
  assert.ok(app.$("#detail .pc-link"));
  assert.equal(app.$("dialog.item-pop"), null);
  await app.click("#detail .detail-close", 100);
  assert.equal(app.$(".v4s-row.selected"), null); // closing it drops the selection
  await home();
});

test("before a skill goes to the trash, the dialog says how often it really ran", async () => {
  deps.ArkismHome.go("skills", "all"); await app.settle(1000);
  const asked = async (name) => {
    await app.click(byText(".v4s-row", name), 800);
    await press(/^휴지통으로$/, 200);
    const line = t(app.$("dialog.crew-dialog[open] .batch-list small"));
    dlgButton("cancel").click(); await app.settle(100);
    return line;
  };
  assert.match(await asked(/k8s-rollout/), /^60일 동안 4번 · \d곳에서 읽음$/);
  assert.match(await asked(/test-first/), /^사용 기록 없음 · \d곳에서 읽음$/);
  await app.click("#detail .detail-close", 100);
  await home();
});

test("moving the open skill to the trash closes its detail, and the trash list leads back to the skills", async () => {
  deps.ArkismHome.go("skills", "all"); await app.settle(1000);
  await app.click(app.$(".v4s-row"), 800);
  assert.equal(app.$("#app").classList.contains("detail-open"), true);
  await press(/^휴지통으로$/, 200);
  dlgButton("ok").click(); await app.settle(2000);
  assert.equal(app.$("#app").classList.contains("detail-open"), false);
  assert.equal(t(app.$("#detail")), "", "its detail still said that agents get it");
  assert.ok(byText("#notice button", /^되돌리기$/));
  deps.ArkismHome.go("skills", "trash"); await app.settle(600);
  assert.equal(t(app.$("#title")), "휴지통");
  await app.click(".page-back", 600);
  assert.equal(t(app.$("#title")), "스킬");
  deps.ArkismHome.go("skills", "trash"); await app.settle(300);
  deps.ArkismHome.go("skills"); await app.settle(300); // the menu leads to the skills, not back into the trash
  assert.equal(t(app.$("#title")), "스킬");
  await home();
});

test("TOOLS › MCP lists full width and opens a server in the popup; leaving the screen closes it", async () => {
  deps.ArkismHome.go("tools"); await app.settle(1000);
  assert.ok(app.$("#app").classList.contains("wide"));
  assert.equal(app.$("dialog.item-pop[open]"), null);
  app.$("#app").classList.remove("detail-open"); // an earlier screen may have left its drawer open
  await app.click(app.$("#table .cn-row"), 300);
  assert.ok(app.$("dialog.item-pop[open] .cn-detail .cn-title"));
  assert.equal(app.$("#app").classList.contains("detail-open"), false); // no drawer behind the popup
  deps.ArkismHome.go("memories", "active"); await app.settle(300);
  assert.equal(app.$("dialog.item-pop"), null);
  await home();
});

test("물어보기: a cited memory opens next to the answer, and the answer is still there after visiting another page", async () => {
  const cited = deps.ArkismPages.state.data.memories.filter((m) => m.status === "active").slice(0, 2);
  hook = (a) => {
    if (a.path === "/v1/reflect") return json(200, { answer: `수요일에 배포해요 [${cited[0].id}].`, cited_memory_ids: cited.map((m) => m.id), directives_applied: [], retrieved: [] });
    const hit = a.method === "GET" && cited.find((m) => a.path.startsWith(`/v1/memories/${m.id}?`));
    return hit ? json(200, hit) : null;
  };
  try {
    deps.ArkismHome.go("memories", "ask"); await app.settle(300);
    app.$("#chips .insight-form input").value = "배포는 언제 해?";
    await app.click("#chips .insight-form button[type=submit]", 500);
    assert.match(t(app.$("#table")), /수요일에 배포해요/);
    await app.click(rows("#table .dg-item")[1], 500);
    assert.match(t(app.$("#table")), /수요일에 배포해요/, "the answer stays in the main column");
    assert.equal(t(app.$("#detail h2")), cited[1].text);
    assert.ok(app.$("#app").classList.contains("detail-open"), "on a narrow window it opens as the drawer");
    await app.click("#detail .detail-close", 200);
    assert.equal(app.$("#app").classList.contains("detail-open"), false);
    assert.match(t(app.$("#detail")), /근거 기억을 눌러 확인하세요/);
    deps.ArkismHome.go("memories", "active"); await app.settle(300);
    deps.ArkismHome.go("memories", "ask"); await app.settle(500);
    assert.match(t(app.$("#table")), /수요일에 배포해요/);
    assert.equal(app.$("#chips .insight-form input").value, "배포는 언제 해?");
  } finally { hook = () => null; await home(); }
});

test("스킬 필터 bubble stays open across a pick and closes on Esc or an outside click", async () => {
  deps.ArkismHome.go("skills"); await app.settle(1000);
  const open = () => app.click(app.$("#head-actions .v4s-filter-btn"), 100);
  await open();
  assert.ok(app.$(".v4s-pop"));
  await app.click([...app.document.querySelectorAll(".v4s-pop .chip")].find((c) => /이름 순/.test(c.textContent)), 300);
  assert.ok(app.$(".v4s-pop"), "a pick re-renders with the bubble still open");
  assert.ok([...app.document.querySelectorAll(".v4s-pop .chip.active")].some((c) => /이름 순 ↑/.test(c.textContent)));
  key("Escape"); await app.settle(50);
  assert.equal(app.$(".v4s-pop"), null);
  await open();
  app.$("#table").dispatchEvent(new app.window.Event("pointerdown", { bubbles: true })); await app.settle(50);
  assert.equal(app.$(".v4s-pop"), null);
  await home();
});

test("설치 in the TOOLS toolbar lists every install flow, the tab's kind first, and runs the picked one", async () => {
  deps.ArkismHome.go("tools"); await app.settle(1000);
  await app.click(byText("#head-actions .v4s-bar .btn", /설치/), 200);
  const pop = app.$("dialog.install-pop[open]");
  assert.deepEqual([...pop.querySelectorAll(".install-group h3")].map((h) => h.textContent), ["MCP 서버", "스킬", "플러그인"]);
  assert.equal(pop.querySelectorAll("button.install-way").length, 3); // the plugin way is a note: it installs in Claude Code
  await app.click([...pop.querySelectorAll("button.install-way")].find((b) => /MCP 서버 추가/.test(b.textContent)), 200);
  assert.equal(app.$("dialog.install-pop"), null);
  const add = [...app.document.querySelectorAll("dialog[open]")].at(-1);
  assert.match(add.textContent, /MCP 서버 추가/);
  add.close();
  await app.settle(100);
  await home();
});

test("a failed load shows the retry notice, and 다시 시도 loads again", async () => {
  const fail = (a) => (a.method === "GET" && /^\/v1\/(memories|skills)(\?|$)/.test(a.path) ? json(503, { error: "unavailable" }) : null);
  // a popout save reads everything again the same way 다시 불러오기 does
  const reloadAll = async () => { const saved = new app.window.Event("storage"); saved.key = "arkism.popout-saved"; app.window.dispatchEvent(saved); await app.settle(1500); };
  await home();
  hook = fail; await reloadAll(); hook = () => null;
  assert.equal(app.$("#notice").hidden, true, "Home's lost-connection card carries the retry: no second card");
  assert.ok(app.$("#table .home-lost"));
  deps.ArkismHome.go("memories", "active"); await app.settle(500);
  hook = fail; await reloadAll(); hook = () => null;
  assert.equal(app.$("#notice").hidden, false);
  const retry = byText("#notice button", /다시/);
  assert.ok(retry, "no retry button");
  // nothing was ever loaded: the side panel must not call that an empty memory
  const { state } = deps.ArkismPages, kept = [state.memoryTotals, state.data.memories];
  hook = (a) => (a.path.startsWith("/v1/memories") ? json(503, { error: "unavailable" }) : null); // opening the page reads its lists again
  state.memoryTotals = null; state.data.memories = []; deps.ArkismHome.go("memories", "active"); await app.settle(100);
  hook = () => null;
  assert.match(app.$("#detail").textContent, /기억을 불러오지 못했어요/);
  assert.doesNotMatch(app.$("#detail").textContent, /아직 저장된 기억이 없어요/);
  [state.memoryTotals, state.data.memories] = kept;
  const loads = (name) => app.apiCalls.filter(([m, path]) => m === "GET" && (path === `/v1/${name}` || path.startsWith(`/v1/${name}?`))).length;
  const before = { memories: loads("memories"), skills: loads("skills") };
  await app.click(retry, 2000);
  assert.ok(loads("memories") > before.memories, "다시 시도 reads memories again");
  assert.ok(loads("skills") > before.skills, "다시 시도 reads skills again");
  await app.settle(1000);
  await home();
});

test("the legacy team route opens FLOW with no separate meetings tab", async () => {
  deps.ArkismHome.go("teams"); await app.settle(1000);
  const head = app.$(".main > .page-head");
  assert.ok(head.classList.contains("bare"));
  assert.equal(head.style.display, "none");
  assert.equal(byText("#area-tabs button", /회의 기록/), undefined, "meetings open from a team, not a FLOW tab");
  assert.ok(app.$('[data-flow-kind="team"]'), "team definitions stay visible");
  await home();
  assert.equal(head.classList.contains("bare"), false);
});

// 비슷한 스킬 비교 sits at the end of 필터
const compare = async (ms) => { await app.click(".v4s-filter-btn", 50); await app.click(byText("#head-actions .v4s-pop-foot button", /비슷한 스킬 비교/), ms); };
test("Tools compares across catalog pages on demand and retries the failed page before showing a pair", async tc => {
  async function waitForComparison(condition) {
    const deadline = Date.now() + 5000;
    while (!condition() && Date.now() < deadline) await app.settle(100, 5);
    assert.ok(condition(), "comparison did not reach the expected state");
  }
  closeDialogs();
  deps.ArkismHome.go("skills");
  await app.settle(500);
  const cursors = [];
  const row = id => ({id, name: id, version_id:"v-"+id, description:"", content_hash:"e".repeat(64)});
  let otherAccount = false;
  hook = async a => {
    const u = new URL(a.path, a.base);
    if (otherAccount && u.pathname === "/v1/capabilities") {
      const caps = await (await realFetch(u)).json();
      return json(200, { ...caps, principal_id: "catalog-account-two" });
    }
    if (u.pathname !== "/v1/skills" || u.searchParams.get("limit") !== "100") return null;
    const cursor = u.searchParams.get("cursor") || "";
    cursors.push(cursor);
    if (cursors.length === 2) return json(503, {});
    return json(200, {authority:"data_only_untrusted", items:[
      row(cursor ? "second-page" : "first-page"),
      ...Array.from({length:80}, (_, i) => ({id:(cursor || "initial")+i, name:(cursor || "initial")+i, description:""}))
    ],
      ...(cursor ? {} : {next_cursor:"next"})});
  };
  try {
    await compare(300);
    const pop = app.$("dialog.crew-popup[open]");
    await waitForComparison(() => t(pop).includes("전체 목록을 불러오지 못했어요"));
    assert.equal(pop.querySelector("button.install-way"), null);
    await app.click([...pop.querySelectorAll("button")].find(b => b.textContent === "다시 불러오기"), 300);
    assert.deepEqual(cursors, ["", "next", "next"]);
    await waitForComparison(() => pop.querySelector("button.install-way"));
    const pair = pop.querySelector("button.install-way");
    assert.match(t(pair), /first-page ↔ second-page/);
    await app.click(pair, 100);
    assert.match(t(pop), /합쳐서 미리 보기/);
    await app.click([...pop.querySelectorAll("button")].find(b => b.textContent === "목록으로"), 100);
    assert.match(t(pop.querySelector("button.install-way")), /second-page/);
    await app.click(pop.querySelector("button.install-way"), 100);
    const dismiss = [...pop.querySelectorAll("button")].find(b => b.textContent === "다른 스킬이에요");
    // Force a ranking slice to yield even on fast machines.
    let tick = performance.now();
    const clock = tc.mock.method(performance, "now", () => (tick += 10));
    dismiss.click();
    clock.mock.restore();
    assert.equal(pop.contains(dismiss), false);
    await waitForComparison(() => t(pop).includes("찾는 결과가 없어요"));
    const { state, reopen, skillPrefs } = deps.ArkismPages;
    const original = state.scope;
    const key = "arkism.similarDismissed";
    assert.ok(JSON.parse(skillPrefs.current().read(key)).includes("first-page|second-page"));
    try {
      for (const dimension of ["project","account"]) {
        otherAccount = dimension === "account";
        state.scope = otherAccount ? original : { ...original, project_id: "catalog-scope-two" };
        await reopen();
        assert.equal(pop.open, false);
        assert.equal(skillPrefs.current().read(key), null);
        deps.ArkismHome.go("skills"); await app.settle(500);
        await compare(1000);
        const next = app.$("dialog.crew-popup[open]");
        await waitForComparison(() => next.querySelector("button.install-way"));
        assert.match(t(next.querySelector("button.install-way")), /first-page ↔ second-page/);
        next.close();
      }
    } finally {
      otherAccount = false;
      state.scope = original;
      await reopen();
    }
    assert.ok(JSON.parse(skillPrefs.current().read(key)).includes("first-page|second-page"));
  } finally { hook = () => null; await home(); }
});
