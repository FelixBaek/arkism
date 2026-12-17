// time-machine.js: 타임머신 — the day slider over the space's range and the 바뀐 순서 strip, alone and inside
// 기억 › 지난 기억 › 그 시각 상태 (memory-time.js).
// Run: node --test desktop/ui/time-machine.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
require("./keep.js");
const dom = require("./testdata/fake-dom.cjs");
const { document } = dom.install();
const h = dom.helpers(document);
dom.Element.prototype.setCustomValidity = function (m) { this.validity = m; };
for (const f of ["time-machine.js", "memory-time.js"]) require(`./${f}`);
const TM = window.ArkismTimeMachine;
const DAY = 86400000;
const deps = { el: h.el, day: (t) => new Date(t).toISOString().slice(0, 10) };

test("the slider range runs from the oldest memory to now, 30 days when none is known", () => {
  const now = Date.parse("2026-12-17T12:00:00Z");
  const r = TM.rangeOf([{ created_at: "2026-12-07T12:00:00Z" }, { effective_at: "2026-12-01T12:00:00Z" }, { created_at: "bad" }], now);
  assert.equal(r.days, 16);
  assert.equal(r.to, now);
  assert.equal(r.from, now - 16 * DAY);
  assert.equal(TM.rangeOf([], now).days, 30);
  assert.equal(TM.rangeOf([{ created_at: "1990-01-01T00:00:00Z" }], now).days, 3660, "about ten years at most");
  assert.equal(TM.atStep(r, r.days), TM.atStep(r, 999), "the last step is now");
  assert.match(TM.atStep(r, 3), /T23:59$/, "a past step is the end of that day");
  assert.equal(TM.stepOf(r, TM.atStep(r, 3)), 3);
  assert.equal(TM.stepOf(r, "nonsense"), r.days);
});

test("the chain orders versions, closes each at the next one and finds the one valid at a time", () => {
  const rows = TM.chainOf({ id: "b", text: "v2", effective_at: "2026-02-01T00:00:00Z" },
    [{ id: "c", text: "v3", created_at: "2026-03-01T00:00:00Z" }, { id: "a", text: "v1", created_at: "2026-01-01T00:00:00Z" }, { id: "b", text: "dup" }]);
  assert.deepEqual(rows.map((r) => r.id), ["a", "b", "c"]);
  assert.equal(rows[0].to, Date.parse("2026-02-01T00:00:00Z"));
  assert.equal(rows[2].to, 0, "the newest holds until now");
  assert.equal(rows[1].current, true);
  assert.equal(TM.validAt(rows, Date.parse("2026-02-15T00:00:00Z")), 1);
  assert.equal(TM.validAt(rows, Date.parse("2027-01-01T00:00:00Z")), 2);
  assert.equal(TM.validAt(rows, Date.parse("2025-01-01T00:00:00Z")), -1);
});

test("walk follows superseded_by and supersedes a bounded number of hops and skips other links", async () => {
  const graph = { b: [["supersedes", "a"], ["superseded_by", "c"], ["proposal", "p"]], a: [["superseded_by", "b"]], c: [["supersedes", "b"]] };
  const asked = [];
  const records = await TM.walk("b", async (id) => { asked.push(id); return { links: (graph[id] || []).map(([relation, rid]) => ({ relation, record: { id: rid, text: rid } })) }; });
  assert.deepEqual(records.map((r) => r.id).sort(), ["a", "c"]);
  assert.deepEqual(asked, ["b", "a", "c"]);
  let n = 0; // an endless chain stops
  await TM.walk("x0", async () => { n++; return { links: [{ relation: "superseded_by", record: { id: `x${n}` } }] }; });
  assert.ok(n <= 12);
  await assert.rejects(TM.walk("z", async () => { throw new Error("HTTP 404"); }), /404/);
  assert.deepEqual(await TM.walk("b", async (id) => { if (id !== "b") throw new Error("gone"); return { links: [{ relation: "supersedes", record: { id: "a" } }] }; }).then((r) => r.map((x) => x.id)), ["a"]);
});

test("the slider shows the picked day and reports the moment when let go", () => {
  const now = Date.parse("2026-12-17T12:00:00Z"), r = TM.rangeOf([{ created_at: "2026-12-07T12:00:00Z" }], now);
  let picked = "";
  const box = TM.slider(r, TM.atStep(r, 2), deps, (v) => { picked = v; });
  const input = box.querySelector("input");
  assert.equal(input.type, "range");
  assert.equal(input.max, "10");
  assert.equal(input.value, "2");
  input.value = "5"; dom.fire(input, "input");
  assert.equal(box.querySelector(".tm-slider-day").textContent, deps.day(Date.parse(TM.atStep(r, 5))));
  dom.fire(input, "change");
  assert.equal(picked, TM.atStep(r, 5));
});

test("the chain strip marks the version valid at the time; a single version says it never changed", () => {
  const rows = TM.chainOf({ id: "b", text: "v2", created_at: "2026-02-01T00:00:00Z" }, [{ id: "a", text: "v1", created_at: "2026-01-01T00:00:00Z" }]);
  const opened = [];
  const v = TM.chainView(rows, "2026-01-15T00:00:00Z", deps, (id) => opened.push(id));
  const stops = v.querySelectorAll(".tm-stop");
  assert.equal(stops.length, 2);
  assert.ok(stops[0].classList.contains("at"));
  assert.ok(stops[1].classList.contains("current"));
  assert.match(stops[0].textContent, /그 시각/);
  assert.match(stops[1].textContent, /고른 기억/);
  assert.equal(v.querySelector(".tm-stop-text").getAttribute("data-no-i18n"), "");
  stops[0].querySelector("button").click();
  assert.deepEqual(opened, ["a"]);
  assert.match(TM.chainView(rows.slice(0, 1), "", deps).textContent, /바뀐 적이 없어요/);
});

test("inside 그 시각 상태: the slider runs the as-of read and a picked memory shows its chain", async () => {
  document.body.replaceChildren();
  for (const id of ["chips", "stats", "table", "detail"]) { const n = h.el("div"); n.id = id; document.body.append(n); }
  const detailShell = (label) => { const body = h.el("div", "detail-body"); h.$("#detail").replaceChildren(h.el("span", "", label), body); return body; };
  const calls = [];
  const request = async (path, opts) => {
    calls.push(path);
    if (path === "/v1/memories/at") { const b = JSON.parse(opts.body); return { authority: "data_only_untrusted", as_of: b.as_of, items: [{ id: "b", text: "v2", historical_revision: 2, current_revision: 2, effective_at: "2026-02-01T00:00:00Z" }], unknown: [], next_cursor: "" }; }
    if (path.startsWith("/v1/memories/b/lineage")) return { links: [{ relation: "supersedes", record: { id: "a", text: "v1", created_at: "2026-01-01T00:00:00Z" } }] };
    if (path.startsWith("/v1/memories/a/lineage")) return { links: [] };
    throw new Error("unexpected " + path);
  };
  const state = { server: "s", token: "t", scope: { project_id: "p" }, view: "memories", memTab: "past", data: { memories: [{ created_at: new Date(Date.now() - 19.5 * DAY).toISOString() }] } };
  const view = window.ArkismMemoryTime({ state, $: h.$, el: h.el, icon: h.icon, button: h.button, request, detailShell, openDetail: () => {}, query: () => "project_id=p" });
  view.draw();
  dom.buttons(h.$("#chips"), "그 시각 상태")[0].click();
  const slider = h.$("#chips .tm-slider input");
  assert.ok(slider, "the slider sits beside the form");
  assert.equal(slider.max, "20");
  slider.value = "3"; dom.fire(slider, "change");
  await dom.flush();
  assert.equal(calls[0], "/v1/memories/at");
  assert.match(h.$("#table").textContent, /1개 항목/);
  h.$("#table").querySelectorAll(".original-row")[0].click();
  assert.match(h.$("#detail").textContent, /바뀐 순서를 불러오는 중/);
  await dom.flush(); await dom.flush();
  assert.equal(h.$("#detail").querySelectorAll(".tm-stop").length, 2);
  assert.ok(calls.some((p) => p.startsWith("/v1/memories/b/lineage?project_id=p")));
});
