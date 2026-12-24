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

test("MEMORY and one-page menus draw no tab line; 한눈에 chips lead to 확인해 주세요", async () => {
  for (const menu of ["home", "memory", "skills"]) {
    await app.click(app.$(`.nav-item[data-menu="${menu}"]`), 50);
    assert.equal(app.$$("#area-tabs .area-tab").length, 0, `${menu}: no tab line`);
    assert.equal(app.$("#area-tabs").parentElement.hidden, true, `${menu}: the empty tab line is hidden`);
  }
  await app.click(app.$('.nav-item[data-menu="memory"]'), 50);
  assert.equal(app.dom.text(app.$("#controls .mem-view-seg .tab.active")), "목록");
  await app.click(app.$$("#controls button").find((b) => app.dom.text(b) === "한눈에"), 50);
  assert.ok(app.$("#table .ov-chips"));
  const waiting = app.$('.nav-item[data-menu="home"] .nav-count');
  assert.ok(waiting && !waiting.hidden && /^[1-9]\d*\+?$/.test(app.dom.text(waiting)), "the rail shows what waits beside 검토");
  // the memory list opens with 확인해 주세요 on top, on phones too; the side panel does not repeat it
  await app.click(app.$$("#table .ov-chip").find((c) => /확인해 주세요/.test(app.dom.text(c))), 50);
  await app.click(app.$("#mem-back"), 50); // ← 기억: the main list, nothing selected
  const todo = app.$("#controls .v4s-attn");
  assert.ok(todo && /새 기억 확인/.test(app.dom.text(todo)), "확인해 주세요 lists what waits");
  assert.equal(app.$$("section.section").some((x) => app.dom.text(x.querySelector("h3")) === "확인할 것"), false);
  await app.click([...todo.querySelectorAll("button")].find((b) => app.dom.text(b) === "하나씩 확인하기"), 50);
  assert.equal(app.$(".nav-item.active").dataset.menu, "memory");
  await app.click(app.$('.nav-item[data-menu="memory"]'), 50);
  await app.click(app.$$("#controls button").find((b) => app.dom.text(b) === "한눈에"), 50);
  const chip = app.$$("#table .ov-chip").find((c) => /확인해 주세요/.test(app.dom.text(c)));
  assert.ok(chip, "the 확인해 주세요 chip");
  await app.click(chip, 50);
  assert.ok(!app.$("#table .ov-chips"), "the chip left 한눈에 for the review list");
  assert.equal(app.$(".nav-item.active").dataset.menu, "memory");
});

test("검토 opens each list with its first item picked, so its choices are in sight at once", async () => {
  for (const [name, choice] of [["서로 다른 기억", "지금 기억 유지"], ["합치기 제안", "무시"], ["AI 정리", "버리기"]]) {
    await app.click(app.$('.nav-item[data-menu="home"]'), 50);
    const item = app.$$(".home-first .todo-item").find((x) => app.dom.text(x).includes(name));
    assert.ok(item, `${name} waits on 검토`);
    await app.click(item.querySelector("button"), 120);
    assert.equal(app.$$("#table .row.selected").length, 1, `${name}: one row is picked`);
    assert.ok(app.$$("#detail button").some((b) => app.dom.text(b) === choice), `${name}: ${choice} is in sight`);
  }
  await app.click(app.$("#detail .detail-close"), 50);
  assert.equal(app.$$("#table .row.selected").length, 0, "closing the detail leaves the list alone");
});

test("사용량 is off the menu but still opens and lights Skills", async () => {
  await app.click(app.$('.nav-item[data-menu="skills"]'), 50);
  // 지식·관리·사용량 left the menu but keep their screens. 관리 opens from 설정 › 역할별 모델, which this preview server does not draw.
  await app.click(app.$('.nav-item[data-menu="memory"]'), 50);
  await app.click(app.$$("#controls button").find((b) => app.dom.text(b) === "한눈에"), 50);
  await app.click(app.$$("#table .ov-chip").find((c) => /사용량/.test(app.dom.text(c))), 50);
  await app.click(app.$$("dialog[open] button").find((b) => app.dom.text(b) === "사용량 화면으로"), 60);
  assert.equal(app.$(".nav-item.active").dataset.menu, "skills", "사용량 lights Skills, its menu before the split");
  assert.equal(app.$$("#area-tabs .area-tab").length, 0, "no tab line on 사용량");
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
      // the tab names the screen: no repeated title or "15개" line under it, and a count only on the open tab
      const name = app.$("#area-tabs").dataset.active;
      assert.ok(!app.$$("#area-tabs .area-tab:not(.active) output").length, `${name}: a closed tab shows a count`);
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
  assert.ok(tabs.includes("agents") && tabs.includes("roles"));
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
  assert.equal(app.$("#location-bar").textContent, "Skills", "a one-page menu names only the menu");
  await app.click(app.$('.nav-item[data-menu="plugin"]'), 50);
  assert.equal(app.$("#location-bar").textContent, "Plugins›플러그인");
  assert.equal(app.$("#app").ownerDocument.defaultView.localStorage.getItem("arkism.rail.folded"), "1");
  await app.click(fold, 20);
  assert.equal(root.classList.contains("rail-collapsed"), false);
});

test("a 모아보기 page keeps ← 기억 but no title repeating its open tab", async () => {
  await app.click(app.$('.nav-item[data-menu="memory"]'), 50);
  const past = app.$$("#controls .mem-look button.cat-menu-item").find((c) => app.dom.text(c) === "과거 시점");
  assert.ok(past, "the 과거 시점 item in 모아보기");
  await app.click(past, 50);
  assert.equal(app.dom.text(app.$("#controls .mem-seg .tab.active")), "과거 시점");
  assert.equal(app.$("#title").textContent, "과거 시점", "screen readers keep the heading");
  assert.ok(app.$("#title").classList.contains("sr-only"), "the title does not repeat the open tab");
  assert.equal(app.$("#mem-back").hidden, false);
});
