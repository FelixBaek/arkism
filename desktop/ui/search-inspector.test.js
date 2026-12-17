// search-inspector.js: 검색 인스펙터 — score parts, the stacked bars, "why first", recent traces and the mount states.
// Run: node --test desktop/ui/search-inspector.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("fs");
const path = require("path");
const vm = require("vm");

const sandbox = { window: { ArkismMemoryTime: { FOUND: { exact: "같은 문구", keyword: "단어", vector: "비슷한 뜻", graph: "이어진 기억" } } } };
vm.runInNewContext(fs.readFileSync(path.join(__dirname, "search-inspector.js"), "utf8"), sandbox);
const S = sandbox.window.ArkismSearchInspector;

function node(tag, cls = "", text = "") {
  const n = { tag, className: cls, textContent: text, children: [], attrs: {}, style: {}, title: "", disabled: false, listeners: {},
    append(...c) { this.children.push(...c); }, replaceChildren(...c) { this.children = c; },
    setAttribute(k, v) { this.attrs[k] = v; }, addEventListener(k, f) { this.listeners[k] = f; } };
  return n;
}
const text = (n) => (typeof n === "string" ? n : n.textContent + n.children.map(text).join(""));
const all = (n, cls, out = []) => { if (typeof n !== "string") { if (n.className.split(" ").includes(cls)) out.push(n); n.children.forEach((c) => all(c, cls, out)); } return out; };
const deps = (over = {}) => ({ el: node, ago: (v) => `ago(${v})`, button: (label, cls, icon, on) => ({ ...node("button", cls, label), on }),
  query: (x) => new URLSearchParams({ workspace_id: "w", project_id: "p", ...x }).toString(), scope: () => ({ workspace_id: "w", project_id: "p" }),
  failText: (e) => `fail:${e.message}`, ...over });

const hit = (id, score, lanes, extra = {}) => ({ id, text: `text ${id}`, score, explain: { lane_scores: lanes, fused_score: Object.values(lanes).reduce((a, v) => a + v, 0), lane_ranks: {}, ...extra } });

test("parts come from explain lane_scores, from trace parts, or are estimated from lane ranks", () => {
  const p = S.partsOf(hit("a", 0.9, { keyword: 0.03, vector: 0.01 }, { recency: 0.95, outcome: 1 }));
  assert.equal(p.estimated, false);
  assert.equal(p.fused, 0.04);
  assert.equal(p.recency, 0.95);
  const t = S.partsOf({ id: "b", score: 0.5, parts: { lanes: { graph: 0.004 }, fused: 0.004, rerank: 0.7 } });
  assert.equal(t.rerank, 0.7);
  assert.equal(t.lanes.graph, 0.004);
  const old = S.partsOf({ id: "c", score: 0.1, explain: { lane_ranks: { keyword: 1 }, fused_score: 0 } });
  assert.equal(old.estimated, true);
  assert.ok(Math.abs(old.lanes.keyword - 1 / 61) < 1e-12);
  assert.equal(S.partsOf({ id: "d" }), null);
});

test("why first names the biggest lane, its share and the lead over the second", () => {
  const items = [hit("a", 0.9, { keyword: 0.03, vector: 0.01 }), hit("b", 0.6, { vector: 0.02 })];
  assert.equal(S.whyFirst(items), "1위는 단어 점수가 가장 컸고 (융합 점수의 75%), 2위보다 0.300 앞섰어요.");
  assert.equal(S.whyFirst(items.slice(0, 1)), "1위는 단어 점수가 가장 컸어요 (융합 점수의 75%).");
  assert.equal(S.whyFirst([]), "");
  assert.equal(S.whyFirst([{ id: "x" }]), "");
});

test("result rows draw one stacked bar per hit, scaled to the biggest fused score, and the factors", () => {
  const rows = S.resultRows([hit("a", 0.9, { keyword: 0.03, vector: 0.01 }, { recency: 0.9 }), hit("b", 0.6, { entity_graph: 0.02 })], deps());
  assert.equal(rows.length, 2);
  const segs = all(rows[0], "dbg-seg");
  assert.equal(segs.length, 2);
  assert.equal(segs[0].style.width, "75%");
  assert.equal(segs[0].style.background, S.LANE_COLOR.keyword);
  assert.equal(segs[1].style.width, "25%");
  assert.equal(all(rows[1], "dbg-seg")[0].style.width, "50%");
  assert.match(text(rows[0]), /1위/);
  assert.match(text(all(rows[0], "dbg-factors")[0]), /최근성 ×0\.900/);
  assert.ok("data-no-i18n" in all(rows[0], "ov-win-item-title")[0].attrs, "memory text is not translated");
  assert.match(text(S.resultRows([{ id: "z", text: "no explain" }], deps())[0]), /점수 분해가 없어요/);
  assert.equal(text(S.resultRows([], deps())[0]), "찾은 기억이 없어요.");
});

test("trace rows show query, count, latency and tokens; a withheld query says so", () => {
  let picked = null;
  const rows = S.traceRows([{ id: "t1", query: "deploy", results: [{ id: "m" }], latency_ms: 42, estimated_tokens: 300, created_at: "2026-12-17T00:00:00Z" },
    { id: "t2", query: "", query_withheld: true, results: [] }], deps(), (t) => { picked = t; });
  assert.equal(rows.length, 2);
  assert.match(text(rows[0]), /deploy.*결과 1개.*42ms.*토큰 300/);
  assert.match(text(rows[1]), /비밀값이 있어 질문을 남기지 않았어요/);
  assert.ok(!("data-no-i18n" in all(rows[1], "ov-win-item-title")[0].attrs));
  rows[0].listeners.click();
  assert.equal(picked.id, "t1");
  assert.equal(text(S.traceRows([], deps(), () => {})[0]), "아직 남은 검색 기록이 없어요.");
});

test("mount loads recent traces, runs a test search with explain, and shows errors with retry", async () => {
  const asked = [];
  let failTraces = true;
  const host = node("div");
  const view = S.mount(host, deps({ request: async (p, init) => {
    asked.push([p, init && JSON.parse(init.body)]);
    if (p.startsWith("/v1/retrieval-traces")) { if (failTraces) throw new Error("HTTP 503"); return { items: [{ id: "t", query: "q", results: [{ id: "a", score: 1, parts: { lanes: { keyword: 0.01 }, fused: 0.01 } }] }] }; }
    return { items: [hit("a", 0.9, { keyword: 0.03 })] };
  } }));
  const [form, why, , results, , traces] = host.children;
  assert.equal(text(traces), "불러오는 중…");
  await view.done;
  assert.match(text(traces), /fail:HTTP 503/);
  assert.ok(all(traces, "small").length || traces.children.some((c) => c.tag === "button"), "a failure offers retry");
  failTraces = false;
  assert.equal(form.tag, "form");
  await view.search("deploy");
  const body = asked.find(([p]) => p === "/v1/search")[1];
  assert.equal(body.explain, true);
  assert.equal(body.query, "deploy");
  assert.match(why.textContent, /1위는 단어/);
  assert.equal(all(results, "dbg-result").length, 1);
  await view.reload();
  assert.match(asked.filter(([p]) => p.startsWith("/v1/retrieval-traces")).pop()[0], /kind=recall&limit=20/);
  assert.equal(all(traces, "dbg-trace").length, 1);
});

test("a denied search shows the reason and no retry", async () => {
  const host = node("div");
  const view = S.mount(host, deps({ request: async () => { throw new Error("access_denied"); } }));
  await view.done;
  await view.search("x");
  const results = host.children[3];
  assert.equal(text(results), "fail:access_denied");
  assert.equal(results.children.length, 1);
});
