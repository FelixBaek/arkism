// Values the owner asked for, more than once, that later changes kept undoing. Each test names the request.
// Run: node --test desktop/ui/*.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");

const css = (f) => fs.readFileSync(path.join(__dirname, f), "utf8");
const rule = (src, sel) => {
  const i = src.indexOf(sel + " {");
  assert.ok(i >= 0, `missing rule ${sel}`);
  return src.slice(i, src.indexOf("}", i));
};

test("Flow cards are 270 x 154, four across at 1440 (Figma 1478:12809, asked five times)", () => {
  const s = css("v4-agent.css");
  assert.match(rule(s, ".wf-grid"), /grid-template-columns: repeat\(auto-fill, 270px\)/);
  assert.match(rule(s, ".crew-card.wf-card"), /height: 154px/);
});

test("the rail triangle swings past -90 to fold and past 90 to open (Figma 198:7, 10-29 핑퐁)", () => {
  const s = css("shell.css");
  assert.match(rule(s, ".rail-tri"), /transition: transform 700ms linear\(0, \.109,[^)]*1\.341/);
  assert.match(rule(s, ".rail-toggle:is(:hover, :focus-visible) .rail-tri"), /rotate\(-90deg\)/);
  assert.match(rule(s, ":root.rail-collapsed .rail-toggle:is(:hover, :focus-visible) .rail-tri"), /rotate\(90deg\)/);
});

test("dreaming stays purple and diff lines keep their green and red fills (undone once by a Figma pass)", () => {
  assert.match(rule(css("v4-overview.css"), ".ov-group-dream .ov-group-head"), /var\(--ov-p\)/);
  const d = css("v4-digests.css");
  assert.match(rule(d, ".dg-line.add, .dg-line.add .dg-op"), /background: var\(--nc-diff-add-bg\)/);
  assert.match(rule(d, ".dg-line.del, .dg-line.del .dg-op"), /background: var\(--nc-diff-del-bg\)/);
});

test("run graph: running is white, a taken path green, a back edge red (asked on 10-24 and 10-27)", () => {
  assert.match(rule(css("crew.css"), ".g-node.st-running"), /var\(--text-1\)/);
  assert.match(rule(css("crew.css"), ".g-edge.used"), /--g-human/);
  assert.match(rule(css("v4-crew-graph.css"), ".g-edge.back"), /--status-danger/);
  assert.match(rule(css("v4-crew-graph.css"), ".g-edge.used"), /--g-human/);
});

test("every stylesheet is linked, and the settings screens keep theirs (lost with the Router screens on 11-27)", () => {
  const html = fs.readFileSync(path.join(__dirname, "index.html"), "utf8");
  for (const f of fs.readdirSync(__dirname).filter((x) => x.endsWith(".css"))) assert.ok(html.includes(`href="${f}"`), `${f} is not linked`);
  const s = css("v4-settings.css");
  for (const sel of [".v4-side-sec", ".v4-table", ".v4-set > .pg-group", ".ag-row", ".ag-select", ".v4-version", ".mp-card", ".v4-set-space .sp-chip"]) rule(s, sel);
});

test("a date box follows the theme of the app: its calendar icon is drawn in the element's color-scheme, so only tokens.css sets that", () => {
  for (const f of fs.readdirSync(__dirname).filter((x) => x.endsWith(".css") && x !== "tokens.css")) assert.doesNotMatch(css(f), /[{;]\s*color-scheme\s*:/, `${f} sets color-scheme`);
});

test("on a phone the space rows of 기억 설정 and the category names keep a readable width, and the 기억 menus open from the right edge", () => {
  const phone = (f) => css(f).split("@media (max-width: 760px) {").slice(1).join("\n");
  const s = phone("v4-settings.css");
  assert.match(rule(s, ".v4-set-space .sp-row"), /flex-wrap: wrap/);
  assert.match(rule(s, ".v4-set-space .setting:has(> :is(select, input:not([type])))"), /flex-direction: column/);
  assert.match(rule(s, ".cat-table .v4-tr"), /minmax\(0, 1\.6fr\) 48px/);
  assert.match(rule(phone("v5.css"), ".mem-pops > .mem-pop"), /position: static/);
});

test("on a phone a menu column is never narrower than its name (Einstellungen and Configurações were cut off at the edge)", () => {
  const phone = css("shell.css").split("@media (max-width: 760px) {").slice(1).join("\n");
  assert.match(rule(phone, ":root.rail-collapsed .app"), /repeat\(2, 1fr\)/);
  assert.match(rule(phone, ":root.rail-collapsed .sidebar .rail-settings"), /min-width: max-content/);
  assert.match(rule(phone, ":root.rail-collapsed .sidebar .nav"), /repeat\(4, 1fr\)/);
});

test("on a phone a connected service keeps its name on one line, and its state is not stretched beside it", () => {
  const phone = css("v4-settings.css").split("@media (max-width: 760px) {").slice(1).join("\n");
  assert.match(rule(phone, ".v4-set-connect .setting .pg-actions"), /align-items: center/);
  assert.match(rule(phone, ".v4-set-connect .setting .pg-actions > strong"), /white-space: nowrap/);
});

test("in a narrow window 설정 scrolls as one column, and still the save bar of 스킬 카테고리 and every message stay in sight", () => {
  assert.match(css("v4-settings.css"), /@media \(max-width: 1180px\) \{\s+\.v4-set-categories \.pg-save \{ position: fixed; z-index: 6/, "above the detail, which has 5");
  assert.match(css("app.css"), /@media \(max-width: 1180px\) \{\s+[^{}]*\.app\.keep-detail:not\(\.home-mode\) \.panel-main > \.notice \{ position: fixed/);
});

test("in the light theme red text reads on white and on its own tint: at least 4.5:1", () => {
  const [all, light] = [css("tokens.css"), css("tokens.css").split("Color · Light")[1]];
  assert.equal(light.match(/--status-danger: var\(--red-600\)/g)?.length, 2, "for the theme picked here and for the system's");
  const hex = (name) => all.match(new RegExp(`--${name}: #([0-9a-f]{6})`))[1];
  const lum = (h) => [0, 2, 4].map((i) => parseInt(h.slice(i, i + 2), 16) / 255).map((v) => (v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4)).reduce((sum, v, i) => sum + v * [0.2126, 0.7152, 0.0722][i], 0);
  for (const ground of ["ffffff", hex("red-100")]) assert.ok((lum(ground) + 0.05) / (lum(hex("red-600")) + 0.05) >= 4.5, ground);
});

test("the way back to 기억 stays on every 모아보기 tab, and no button is left without the app's style", () => {
  assert.match(css("v4-memory.css"), /:has\(#head-actions > \*, \.mem-back:not\(\[hidden\]\)\)/);
  for (const f of fs.readdirSync(path.join(__dirname, "modules"))) assert.doesNotMatch(fs.readFileSync(path.join(__dirname, "modules", f), "utf8"), /el\("button", ?"small"/, `${f}: use "btn small"`);
});

test("the notice bar ends where the list ends, also on a page that takes the whole width", () => {
  assert.match(rule(css("v5.css"), ".panel-main > .notice"), /margin: 0 var\(--gut\) 14px/);
  assert.match(rule(css("v5.css"), ".app.wide .panel-main > .notice"), /width: auto/, "100% and side margins together go past the edge");
});

test("a skill keeps its badge and its use count on a phone", () => {
  const phone = css("v5.css").split("@media (max-width: 760px) {").slice(1).join("");
  assert.match(rule(phone, ".row.v4s-row:not(.v4k-row) > :is(.v4s-badge, .v4s-uses)"), /display: inline-flex/);
});

test("a tool's row on a phone starts at the left and keeps its switch at the right: its icon is not shown", () => {
  assert.match(rule(css("v5.css"), ".cn-row-icon"), /display: none/);
  assert.doesNotMatch(css("v4-connect.css"), /:has\(> \.cn-row-icon\)/, "room for an icon that is not there");
});
