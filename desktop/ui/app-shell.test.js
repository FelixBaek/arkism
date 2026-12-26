// The whole app (entry.mjs) boots on the built-in Arkism (the preview server) and walks every menu and tab.
// Run: node --test desktop/ui/*.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const { boot } = require("./testdata/app-harness.js");

let app;
test.before(async () => { app = await boot(); });
test.after(() => app?.stop());

test("boots unlocked on the built-in Arkism and fills home", async () => {
  assert.equal(app.$("#app").inert, false);
  assert.ok(app.calls.some(([c]) => c === "local_start"));
  assert.ok(app.apiCalls.some(([, p]) => p.startsWith("/v1/capabilities")));
});

test("the rail holds only Home, Memory, Skills and Plugins (plus Settings)", () => {
  const menus = app.$$(".nav-item[data-menu]").filter((b) => !b.hidden).map((b) => b.dataset.menu);
  assert.deepEqual(menus, ["home", "memory", "skills", "plugin", "settings"]);
  assert.equal(app.$('.nav-item[data-menu="agent"]').hidden, true, "Flow left the menu (its screens stay)");
  assert.equal(app.$('.nav-item[data-menu="connect"]'), null, "Tools split into Skills and Plugins");
});

test("MEMORY and one-page menus draw no tab line, and the memory list has no way to the old overview", async () => {
  for (const menu of ["home", "memory", "skills"]) {
    await app.click(app.$(`.nav-item[data-menu="${menu}"]`), 50);
    assert.equal(app.$$("#area-tabs .area-tab").length, 0, `${menu}: no tab line`);
    assert.equal(app.$("#area-tabs").parentElement.hidden, true, `${menu}: the empty tab line is hidden`);
  }
  const waiting = app.$('.nav-item[data-menu="home"] .nav-count');
  assert.ok(waiting && !waiting.hidden && /^[1-9]\d*\+?$/.test(app.dom.text(waiting)), "the rail shows what waits beside 검토");
  await app.click(app.$('.nav-item[data-menu="memory"]'), 50);
  assert.equal(app.$("#controls .v4s-attn"), null, "one place to decide: 검토");
  assert.ok(!app.$$("#controls button").some((b) => app.dom.text(b) === "한눈에"));
  // the list has the whole width until a memory is picked
  assert.ok(app.$("#app").classList.contains("wide"));
  await app.click("#table .row", 80);
  assert.ok(!app.$("#app").classList.contains("wide"));
  assert.equal(app.$("#detail .d-fold").open, false, "everything besides the memory and its source starts folded");
  await app.click("#detail .detail-close", 50);
  assert.ok(app.$("#app").classList.contains("wide"), "닫기 gives the width back");
});

test("검토 shows each memory with its choices on the page: no window, no side panel", async () => {
  await app.click(app.$('.nav-item[data-menu="home"]'), 80);
  const chip = (name) => app.$$(".rv-chip").find((x) => app.dom.text(x).startsWith(name));
  const labels = () => [...app.$(".rv-card").querySelectorAll(".rv-act button")].map((b) => app.dom.text(b));
  for (const [name, want] of [["새 기억", ["버리기", "고치기", "저장"]], ["서로 다른 기억", ["새 내용이 맞아요", "지금 기억이 맞아요", "둘 다 맞아요"]],
    ["정리 제안", ["위쪽만 남기기", "아래쪽만 남기기", "둘 다 두기"]], ["변경 제안", ["그대로 두기", "고치기", "지우기"]], ["AI 정리", ["버리기", "저장"]]]) {
    assert.ok(chip(name), name);
    await app.click(chip(name), 120);
    assert.deepEqual(labels(), want, name);
    assert.equal(app.$$("dialog[open]").length, 0);
    assert.ok(app.$("#app").classList.contains("home-plain"), "no side panel");
  }
  await app.click(chip("새 기억"), 80);
  const first = app.$(".rv-card").dataset.id, clock = Date.now;
  let ahead = 0; Date.now = () => clock() + ahead; // a click right after the buttons changed is dropped (reviewInbox.mjs)
  const press = async (label, ms) => { ahead += 800; await app.click([...app.$(".rv-card").querySelectorAll("button")].find((b) => app.dom.text(b) === label), ms); };
  await press("고치기", 50);
  assert.ok(app.$(".rv-card .rv-edit").value, "the memory itself becomes the box");
  await press("취소", 50);
  assert.equal(app.$(".rv-card .rv-edit"), null);
  await press("버리기", 300);
  Date.now = clock;
  assert.notEqual(app.$(".rv-card")?.dataset.id, first, "the next memory takes its place");
});

test("every menu and area tab draws", async () => {
  const errors = [], shown = [];
  process.on("unhandledRejection", (e) => errors.push(e));
  for (const nav of app.$$(".nav-item[data-menu]")) {
    await app.click(nav, 50);
    const tabs = app.$$("#area-tabs .area-tab");
    for (let i = 0; i < tabs.length; i++) {
      const t = app.$$("#area-tabs .area-tab")[i];
      if (t) await app.click(t, 50);
      // the tab names the screen: no repeated title or "15개" line under it, and no zero count
      const name = app.$("#area-tabs").dataset.active;
      const n = app.$("#area-tabs .area-tab.active output")?.textContent;
      assert.notEqual(n, "0", `${name}: a zero count on the tab`);
      if (n) shown.push(name);
      if (app.$("#title").textContent === name) assert.equal(app.$("#title-count").textContent, "", `${name}: count line under the tabs`);
    }
  }
  assert.deepEqual(errors, []);
  assert.ok(shown.length >= 3, `non-zero counts still show: ${shown}`);
});

test("the model router is absent and 지식·관리·사용량 draw no tabs of their own", async () => {
  assert.equal(app.$('.nav-item[data-menu="router"]'), null);
  for (const menu of ["skills", "plugin"]) {
    await app.click(`.nav-item[data-menu="${menu}"]`, 60);
    for (const tab of ["knowledge", "manage", "usage"]) assert.equal(app.$(`#area-tabs [data-tab="${tab}"]`), null, `${menu}: no ${tab} tab`);
  }
});

test("Plugins opens the plugin list and holds the MCP servers as its second tab", async () => {
  await app.click('.nav-item[data-menu="plugin"]', 60);
  assert.deepEqual(app.$$("#area-tabs .area-tab").map((b) => b.dataset.tab), ["plugin", "mcp"]);
  assert.equal(app.$("#area-tabs .active").dataset.tab, "plugin");
  await app.click('#area-tabs [data-tab="mcp"]', 60);
  assert.equal(app.$("#area-tabs .active").dataset.tab, "mcp");
  assert.equal(app.$(".nav-item.active").dataset.menu, "plugin");
});

test("Settings has no messenger or persona page", async () => {
  await app.click('.nav-item[data-menu="settings"]', 60);
  const tabs = app.$$("#area-tabs .area-tab").map((b) => b.dataset.tab);
  assert.deepEqual(tabs, ["general", "agents", "connect", "more"]);
  for (const gone of ["messenger", "workflow"]) assert.ok(!tabs.includes(gone), gone);
});

test("the rail folds to icons, says where you are, and stays folded after a reload of the setting", async () => {
  const root = app.$("#app").ownerDocument.documentElement, fold = app.$("#rail-toggle");
  await app.click(app.$('.nav-item[data-menu="skills"]'), 50);
  assert.equal(root.classList.contains("rail-collapsed"), false);
  assert.equal(fold.getAttribute("aria-label"), "메뉴 접기");
  await app.click(fold, 20);
  assert.ok(root.classList.contains("rail-collapsed"));
  assert.equal(fold.getAttribute("aria-expanded"), "false");
  assert.equal(fold.getAttribute("aria-label"), "메뉴 펼치기");
  assert.equal(app.$("#location-bar").textContent, "스킬", "a one-page menu names only the menu");
  await app.click(app.$('.nav-item[data-menu="plugin"]'), 50);
  assert.equal(app.$("#location-bar").textContent, "플러그인", "the first tab has the menu's own name");
  assert.equal(app.$("#app").ownerDocument.defaultView.localStorage.getItem("arkism.rail.folded"), "1");
  await app.click(fold, 20);
  assert.equal(root.classList.contains("rail-collapsed"), false);
});

test("a page zoomed until its room is a narrow window's folds the rail, and opens it again", () => {
  const { window } = app, root = window.document.documentElement, fold = app.$("#rail-toggle");
  app.media["(max-width: 1600px)"] = true; // the window is 1440px wide: room for 900px at 160%
  try {
    window.ArkismLook.set({ zoom: 1.6 });
    assert.ok(root.classList.contains("rail-collapsed"));
    assert.equal(fold.hidden, true, "no button: a narrow window always has the folded rail");
  } finally { window.ArkismLook.set({ zoom: 1 }); }
  assert.equal(root.classList.contains("rail-collapsed"), false);
  assert.equal(fold.hidden, false);
  app.media["(max-width: 1000px)"] = true; window.dispatchEvent(new window.Event("resize"));
  assert.ok(root.classList.contains("rail-collapsed"), "a window made narrow");
  app.media["(max-width: 1000px)"] = false; window.dispatchEvent(new window.Event("resize"));
  assert.equal(root.classList.contains("rail-collapsed"), false);
});

test("a 더 보기 page keeps ← 기억 and is titled by its open tab", async () => {
  await app.click(app.$('.nav-item[data-menu="memory"]'), 50);
  const past = app.$$("#head-actions .mem-more-pop button.cat-menu-item").find((c) => app.dom.text(c) === "대화");
  assert.ok(past, "the 대화 item in 더 보기");
  await app.click(past, 50);
  assert.equal(app.dom.text(app.$("#controls .mem-seg .tab.active")), "대화");
  assert.equal(app.$("#title").textContent, "대화");
  assert.ok(!app.$("#title").classList.contains("sr-only"), "every page shows its title");
  assert.equal(app.$("#mem-back").hidden, false);
});

test("Memory has the way in for texts and files, and the documents made from them", async () => {
  await app.click(app.$('.nav-item[data-menu="memory"]'), 50);
  await app.click(app.$$("#head-actions button").find((b) => app.dom.text(b) === "추가"), 50);
  const imp = app.$$("dialog.crew-dialog button").find((b) => app.dom.text(b) === "글·파일 가져오기");
  assert.ok(imp, "글·파일 가져오기 sits in the add window");
  await app.click(imp, 50);
  const dlg = app.$("dialog.v4k-add"); assert.ok(dlg, "the import window opens");
  assert.equal(app.$$("dialog[open]").length, 1, "one window at a time");
  dlg.close();
  await app.click(app.$$("#head-actions .mem-more-pop button.cat-menu-item").find((c) => app.dom.text(c) === "기억 문서"), 100);
  assert.equal(app.dom.text(app.$("#controls .mem-seg .tab.active")), "기억 문서");
  assert.equal(app.$("#title").textContent, "기억 문서");
  assert.ok(app.$("#table .v4s-search"), "the documents draw in the Memory view");
  assert.ok(app.$$("#head-actions button").some((b) => app.dom.text(b) === "글·파일 가져오기"));
});

test("a server that does not offer the levels of a list is never asked for them", () => {
  assert.ok(app.apiCalls.length > 50 && !app.apiCalls.some(([, path, body]) => `${path}${body || ""}`.includes("levels")));
});
