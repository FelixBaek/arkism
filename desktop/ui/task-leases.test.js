// task-leases.js: 지금 잡혀 있는 작업 — the rows, the empty state and the time left.
// Run: node --test desktop/ui/task-leases.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("fs");
const path = require("path");
const vm = require("vm");

const sandbox = { window: {}, setInterval, clearInterval };
vm.runInNewContext(fs.readFileSync(path.join(__dirname, "task-leases.js"), "utf8"), sandbox);
const L = sandbox.window.ArkismTaskLeases;

// a small element stand-in: class, text, attributes and children are all the rows use
function node(tag, cls = "", text = "") {
  const n = { tag, className: cls, textContent: text, children: [], attrs: {}, title: "", isConnected: true,
    append(...c) { this.children.push(...c); }, replaceChildren(...c) { this.children = c; },
    setAttribute(k, v) { this.attrs[k] = v; } };
  return n;
}
const deps = (over = {}) => ({ el: node, ago: (v) => `ago(${v})`, button: (label, cls, icon, on) => ({ ...node("button", cls, label), on }),
  query: (x) => new URLSearchParams({ workspace_id: "w", project_id: "p", ...x }).toString(), failText: (e) => `fail:${e.message}`, ...over });
const text = (n) => (typeof n === "string" ? n : n.textContent + n.children.map(text).join(""));
const find = (n, cls) => (n.className.split(" ").includes(cls) ? n : n.children.map((c) => find(c, cls)).find(Boolean));

const NOW = Date.parse("2026-12-17T10:00:00Z");
const iso = (ms) => new Date(NOW + ms).toISOString();

test("time left counts whole minutes, says when under a minute and when it has ended", () => {
  assert.equal(L.leftText(iso(4 * 60000 + 59000), NOW), "4분 남음");
  assert.equal(L.leftText(iso(60 * 60000), NOW), "60분 남음");
  assert.equal(L.leftText(iso(30000), NOW), "1분 안에 끝나요");
  assert.equal(L.leftText(iso(0), NOW), "끝남");
  assert.equal(L.leftText(iso(-5000), NOW), "끝남");
  assert.equal(L.leftText("", NOW), "");
  assert.equal(L.leftText("not a time", NOW), "");
});

test("the holder shows the agent (else the principal) and a short session", () => {
  assert.equal(L.holderShort("user%3Aa|codex|abcdef0123456789"), "codex · abcdef01");
  assert.equal(L.holderShort("svc+one||"), "svc one");
  assert.equal(L.holderShort(""), "알 수 없음");
  assert.equal(L.holderShort(`|${"x".repeat(30)}|`), `${"x".repeat(24)}…`);
});

test("rows list unexpired leases soonest first with key, holder, acquired and time left", () => {
  const items = [
    { resource_key: "task:migration-005", holder: "u|claude_code|s1", acquired_at: iso(-60000), expires_at: iso(10 * 60000) },
    { resource_key: "file:internal/mcp/server.go", holder: "u|codex|s2", acquired_at: iso(-120000), expires_at: iso(4 * 60000 + 1000) },
    { resource_key: "file:gone.go", holder: "u|codex|s3", acquired_at: iso(-600000), expires_at: iso(-1000) },
  ];
  const rows = L.rows(items, deps(), NOW);
  assert.equal(rows.length, 2, "the ended lease is hidden");
  assert.equal(text(find(rows[0], "ov-win-item-title")), "file:internal/mcp/server.go");
  assert.equal(text(find(rows[0], "ov-lease-holder")), "codex · s2");
  assert.equal(find(rows[0], "ov-lease-holder").title, "u|codex|s2");
  assert.match(text(find(rows[0], "ov-lease-meta")), new RegExp(`ago\\(${iso(-120000).replace(/[.]/g, "\\.")}\\)`));
  assert.equal(text(find(rows[0], "ov-lease-left")), "4분 남음");
  assert.equal(text(find(rows[1], "ov-win-item-title")), "task:migration-005");
  assert.ok("data-no-i18n" in find(rows[0], "ov-win-item-title").attrs, "server keys are not translated");
  assert.ok(!text(rows[0]).includes("해제"), "no release control");
});

test("nothing held shows the empty state", () => {
  for (const items of [[], null, [{ resource_key: "file:a", expires_at: iso(-1) }]]) {
    const rows = L.rows(items, deps(), NOW);
    assert.equal(rows.length, 1);
    assert.equal(rows[0].className, "ov-win-empty");
    assert.equal(text(rows[0]), "지금 잡혀 있는 작업이 없어요.");
  }
});

test("mount reads the space's leases, shows loading, then the list; a failure offers retry", async () => {
  const asked = [];
  let fail = true;
  const host = node("div");
  const view = L.mount(host, deps({ request: async (p) => { asked.push(p); if (fail) throw new Error("HTTP 503"); return { items: [{ resource_key: "file:x", holder: "u|codex|s", acquired_at: new Date().toISOString(), expires_at: new Date(Date.now() + 300000).toISOString() }] }; } }));
  const [list, foot] = host.children;
  assert.equal(text(list), "불러오는 중…");
  await view.done;
  assert.match(asked[0], /^\/v1\/task-leases\?workspace_id=w&project_id=p&limit=200$/);
  assert.equal(text(list), "fail:HTTP 503");
  assert.equal(foot.children[0].textContent, "다시 시도");
  fail = false;
  foot.children[0].on();
  await new Promise((r) => setImmediate(r));
  assert.equal(list.children.length, 1);
  assert.equal(text(find(list.children[0], "ov-win-item-title")), "file:x");
  assert.match(text(find(list.children[0], "ov-lease-left")), /^[45]분 남음$/);
  assert.equal(foot.children.length, 0);
  view.stop();
});

test("a denied read offers no retry", async () => {
  const host = node("div");
  const view = L.mount(host, deps({ request: async () => { throw new Error("access_denied"); } }));
  await view.done;
  assert.equal(text(host.children[0]), "fail:access_denied");
  assert.equal(host.children[1].children.length, 0);
  view.stop();
});
