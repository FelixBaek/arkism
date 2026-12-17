// graph-viewer.js: 관계 그래프 — entity relations (auto vs human edges) and the skill requires tree.
// Run: node --test desktop/ui/graph-viewer.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const dom = require("./testdata/fake-dom.cjs");
const { document } = dom.install();
const h = dom.helpers(document);
require("./graph-viewer.js");
const G = window.ArkismGraphViewer;
const deps = (over = {}) => ({ el: h.el, button: h.button, query: (x = {}) => new URLSearchParams({ project_id: "p", ...x }).toString(), scope: () => ({ project_id: "p" }),
  failText: (e) => `fail:${e.message}`, openSkill: () => {}, bubbles: () => ({ el: h.el("div", "fake-map"), setItems() {}, setEdges() {}, destroy() {} }), ...over });
const E = (id) => ({ kind: "named_entity", id });
const rel = (a, b, relation, provenance, weight) => ({ source: E(a), target: E(b), relation, provenance, weight });

test("bubbles from an expand answer: hop distance, entity colours, auto and human edges", () => {
  const names = new Map([["a", { id: "a", name: "Alice", type: "person" }], ["b", { id: "b", name: "Arkism", type: "project" }]]);
  const g = G.graphOf([rel("a", "b", "works_on", "", 0), rel("b", "c", "uses", "auto", 0.8), rel("c", "d", "part_of", "auto", 0.5), { source: E("x") }], E("a"), names);
  assert.deepEqual(g.nodes.map((n) => [n.id, n.depth, n.name]), [["named_entity:a", 0, "Alice"], ["named_entity:b", 1, "Arkism"], ["named_entity:c", 2, "c"], ["named_entity:d", 3, "d"]]);
  assert.equal(g.nodes[0].start, true);
  assert.equal(g.nodes[1].color, "#f0a35e");
  assert.equal(g.nodes[2].kind, "named_entity", "an unknown name keeps its node kind");
  assert.deepEqual(g.edges.map((e) => e.t), ["kg_human", "kg_auto", "kg_auto"]);
  assert.equal(g.auto, 2); assert.equal(g.human, 1);
  assert.equal(g.nodes[1].v, 3, "size grows with relations");
  assert.equal(G.graphOf([], E("z")).nodes.length, 1);
});

test("the canvas draws auto relations dashed and a person's solid", () => {
  const B = (() => { const s = { window: {}, document }; require("vm").runInNewContext(require("fs").readFileSync(require("path").join(__dirname, "memory-bubbles.js"), "utf8"), s); return s.window.ArkismMemoryBubbles; })();
  assert.deepEqual([...B.edgeStyle("kg_human").dash], []);
  assert.ok(B.edgeStyle("kg_auto").dash.length > 0);
  assert.notEqual(B.edgeStyle("kg_auto").n, B.edgeStyle("kg_human").n);
});

test("relation rows say who made each relation; an isolated name says so", () => {
  const g = G.graphOf([rel("a", "b", "works_on", ""), rel("b", "c", "uses", "auto", 0.8)], E("a"), new Map([["a", { name: "Alice" }]]));
  const rows = G.relationRows(g, deps());
  assert.equal(rows.length, 2);
  assert.match(rows[0].textContent, /Alice works_on b.*사람이 단 관계/);
  assert.match(rows[1].textContent, /자동 · 확신 80%/);
  assert.ok(rows[1].classList.contains("auto"));
  assert.equal(rows[0].querySelector(".kg-rel-label").getAttribute("data-no-i18n"), "");
  assert.match(G.relationRows(G.graphOf([], E("a")), deps())[0].textContent, /이어진 관계가 없어요/);
});

test("the requires tree lists requires before recommended, flags missing, cycles and depth", () => {
  const skills = [
    { id: "s1", name: "deploy", dependencies: [{ skill_id: "s3", relation: "recommended" }, { skill_id: "s2", relation: "requires" }] },
    { id: "s2", name: "build", dependencies: [{ skill_id: "s1", relation: "requires" }, { skill_id: "gone", relation: "requires" }] },
    { id: "s3", name: "notify" },
  ];
  const t = G.treeOf("s1", skills);
  assert.deepEqual(t.children.map((c) => [c.id, c.relation]), [["s2", "requires"], ["s3", "recommended"]]);
  assert.equal(t.children[0].children[0].cycle, true);
  assert.equal(t.children[0].children[1].missing, true);
  const chain = Array.from({ length: 9 }, (_, i) => ({ id: `c${i}`, name: `c${i}`, dependencies: i < 8 ? [{ skill_id: `c${i + 1}`, relation: "requires" }] : [] }));
  let n = G.treeOf("c0", chain), depth = 0;
  while (n.children.length) { n = n.children[0]; depth++; }
  assert.equal(depth, 6); assert.equal(n.cut, true);
});

test("the tree view opens and closes nodes, opens a skill on click, and cannot open a missing one", () => {
  const opened = [];
  const skills = [{ id: "s1", name: "deploy", dependencies: [{ skill_id: "s2", relation: "requires" }, { skill_id: "gone", relation: "recommended" }] }, { id: "s2", name: "build" }];
  const v = G.treeView(G.treeOf("s1", skills), deps(), (id) => opened.push(id));
  assert.equal(v.getAttribute("role"), "tree");
  const names = v.querySelectorAll(".sk-name");
  assert.deepEqual(names.map((b) => b.textContent), ["deploy", "build", "gone"]);
  names[1].click();
  assert.deepEqual(opened, ["s2"]);
  assert.equal(names[2].disabled, true);
  assert.match(v.textContent, /설치 안 됨/);
  assert.match(v.textContent, /권장/);
  const toggle = v.querySelector(".sk-toggle"), kids = v.querySelector(".sk-tree-kids");
  toggle.click();
  assert.equal(toggle.getAttribute("aria-expanded"), "false");
  assert.equal(kids.hidden, true);
  toggle.click();
  assert.equal(kids.hidden, false);
});

test("mount: names load, picking one expands at the chosen depth, errors offer retry, skills tab draws the tree", async () => {
  const calls = [];
  let fail = true, drawn = null;
  const host = h.el("div");
  const view = G.mount(host, deps({
    bubbles: (o) => ({ el: h.el("div", "fake-map"), setItems(n) { drawn = { o, n }; }, setEdges(e) { drawn.e = e; }, destroy() {} }),
    request: async (path, init) => {
      calls.push([path, init && JSON.parse(init.body)]);
      if (path.startsWith("/v1/entities")) return { items: [{ id: "a", name: "Alice", type: "person", mentions: 3 }] };
      if (path === "/v1/knowledge-graph/expand") { if (fail) throw new Error("HTTP 500"); return { items: [rel("a", "b", "knows", "auto", 0.9)], truncated: true }; }
      if (path.startsWith("/v1/skills")) return { items: [{ id: "s1", name: "deploy", dependencies: [{ skill_id: "s2", relation: "requires" }] }, { id: "s2", name: "build" }] };
      throw new Error("unexpected " + path);
    } }));
  await view.done;
  assert.match(calls[0][0], /^\/v1\/entities\?project_id=p&q=&limit=30$/);
  const pick = host.querySelector(".kg-pick");
  assert.match(pick.textContent, /Alice.*기억 3개/);
  pick.querySelector("button").click();
  await dom.flush();
  assert.match(host.querySelector(".kg-canvas").textContent, /fail:HTTP 500/);
  fail = false;
  host.querySelector("select").value = "3";
  await view.expand();
  const body = calls.filter(([p]) => p === "/v1/knowledge-graph/expand").pop()[1];
  assert.deepEqual(body, { scope: { project_id: "p" }, start: { kind: "named_entity", id: "a" }, max_depth: 3, limit: 50 });
  assert.equal(drawn.n.length, 2);
  assert.equal(drawn.e[0].t, "kg_auto");
  assert.deepEqual(drawn.o.tabs.map((t) => t[0]), ["depth", "type"]);
  assert.match(host.querySelector(".kg-canvas").textContent, /50개까지만/);
  assert.match(host.querySelector(".kg-rels").textContent, /자동 · 확신 90%/);
  dom.buttons(host, "스킬 의존")[0].click();
  await dom.flush();
  assert.ok(calls.some(([p]) => p.startsWith("/v1/skills?project_id=p&limit=500")));
  assert.deepEqual(host.querySelectorAll(".sk-name").map((b) => b.textContent), ["deploy", "build"]);
  assert.match(host.querySelector(".sk-tree-box").textContent, /스킬 1개에 기대요/);
  view.destroy();
});

test("mount: no names and no skills with dependencies show their empty states", async () => {
  const host = h.el("div");
  const view = G.mount(host, deps({ request: async (path) => ({ items: path.startsWith("/v1/skills") ? [{ id: "s", name: "x" }] : [] }) }));
  await view.done;
  assert.match(host.querySelector(".kg-pick").textContent, /아직 모아 둔 이름이 없어요/);
  await view.loadSkills();
  assert.match(host.querySelector(".sk-tree-box").textContent, /다른 스킬을 필요로 하는 스킬이 없어요/);
});
