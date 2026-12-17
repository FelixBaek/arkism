// canary-queue.js: 카나리·초안 관리 — drafts, canary arms with dry run then apply, and redaction stats.
// Run: node --test desktop/ui/canary-queue.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("fs");
const path = require("path");
const vm = require("vm");

const sandbox = { window: {} };
vm.runInNewContext(fs.readFileSync(path.join(__dirname, "canary-queue.js"), "utf8"), sandbox);
const Q = sandbox.window.ArkismCanaryQueue;

function node(tag, cls = "", text = "") {
  return { tag, className: cls, textContent: text, children: [], attrs: {}, style: {}, title: "", disabled: false,
    append(...c) { this.children.push(...c); }, replaceChildren(...c) { this.children = c; }, setAttribute(k, v) { this.attrs[k] = v; } };
}
const text = (n) => (typeof n === "string" ? n : n.textContent + n.children.map(text).join(""));
const all = (n, pred, out = []) => { if (typeof n !== "string") { if (pred(n)) out.push(n); n.children.forEach((c) => all(c, pred, out)); } return out; };
const byClass = (cls) => (n) => n.className.split(" ").includes(cls);
const buttons = (n) => all(n, (x) => x.tag === "button");
const deps = (over = {}) => ({ el: node, ago: (v) => `ago(${v})`, button: (label, cls, icon, on) => ({ ...node("button", cls, label), on }),
  query: (x) => new URLSearchParams({ workspace_id: "w", project_id: "p", ...x }).toString(), scope: () => ({ workspace_id: "w", project_id: "p" }),
  failText: (e) => `fail:${e.message}`, confirm: async () => true, openSkill: () => {}, ...over });

test("draft rows name the skill, who made it, and open its review; none shows the empty state", () => {
  const opened = [];
  const rows = Q.draftRows([{ id: "v1", skill_id: "s1", created_by_type: "service", created_at: "t" }, { id: "v2", skill_id: "s2", created_by_type: "human", created_at: "u" }],
    new Map([["s1", "deploy-check"]]), deps(), (id) => opened.push(id));
  assert.equal(rows.length, 2);
  assert.match(text(rows[0]), /deploy-check.*자동 · ago\(t\)/);
  assert.match(text(rows[1]), /s2.*사람/);
  assert.ok("data-no-i18n" in all(rows[0], byClass("ov-win-item-title"))[0].attrs);
  buttons(rows[1])[0].on();
  assert.deepEqual(opened, ["s2"]);
  assert.equal(text(Q.draftRows([], new Map(), deps(), () => {})[0]), "검토를 기다리는 초안이 없어요.");
});

test("a canary card compares the arms and enables apply only for a decision to act on", () => {
  const c = { skill_id: "s1", traffic_weight: 20, runtime: "codex", started_at: "t" };
  const ev = { value: { decision: "promote", applied: false, stable: { success_rate: 0.8, runs: 40, injected_tokens: 900 }, canary: { success_rate: 0.9, runs: 35, injected_tokens: 800 } } };
  const card = Q.canaryCard(c, ev, new Map(), deps(), { evaluate() {}, apply() {} });
  assert.match(text(card), /20% 세션 · codex/);
  assert.match(text(card), /성공률 80% · 실행 40회 · 토큰 900/);
  assert.match(text(card), /성공률 90% · 실행 35회 · 토큰 800/);
  assert.match(text(card), /승격 기준을 넘었어요/);
  assert.equal(all(card, byClass("dbg-seg"))[1].style.width, "90%");
  const [, apply] = buttons(card);
  assert.equal(apply.disabled, false);
  const short = Q.canaryCard(c, { value: { ...ev.value, decision: "insufficient_samples" } }, new Map(), deps(), {});
  assert.equal(buttons(short)[1].disabled, true, "nothing to apply while samples are short");
  assert.match(text(Q.canaryCard(c, null, new Map(), deps(), {})), /비교하는 중…/);
  assert.match(text(Q.canaryCard(c, { error: new Error("HTTP 409") }, new Map(), deps(), {})), /fail:HTTP 409/);
});

test("redaction stats show the total, per kind bars, per day columns and process counts", () => {
  const v = Q.redactionView({ total: 5, by_kind: [{ key: "GITHUB_TOKEN", count: 4 }, { key: "JWT", count: 1 }], by_day: [{ bucket: "2026-12-16", count: 2 }, { bucket: "2026-12-17", count: 3 }], process: [{ key: "JWT", count: 7 }] }, deps());
  assert.match(text(v), /5번 가렸어요/);
  const kinds = all(v, byClass("dbg-kind"));
  assert.equal(kinds.length, 2);
  assert.equal(all(kinds[1], byClass("dbg-seg"))[0].style.width, "25%");
  assert.ok("data-no-i18n" in all(kinds[0], byClass("dbg-kind-name"))[0].attrs, "a kind is a rule name");
  assert.equal(all(v, byClass("dbg-days"))[0].children.length, 2);
  assert.match(text(v), /서버가 켜진 뒤 가린 값 7개/);
  assert.match(text(Q.redactionView({ total: 0 }, deps())), /이 기간에 가린 비밀값이 없어요/);
});

test("mount loads the three parts, dry-runs each canary, applies after confirm, and shows errors", async () => {
  const calls = [];
  let confirmText = "";
  const host = node("div");
  const view = Q.mount(host, deps({
    confirm: async (t) => { confirmText = t; return true; },
    request: async (p, init) => {
      const body = init ? JSON.parse(init.body) : null; calls.push([p, body]);
      if (p.startsWith("/v1/skills?")) return { items: [{ id: "s1", name: "deploy-check" }] };
      if (p.startsWith("/v1/skill-drafts")) return { items: [{ id: "v9", skill_id: "s1", created_at: "t" }] };
      if (p.startsWith("/v1/skill-canaries")) return { items: [{ skill_id: "s1", traffic_weight: 10, runtime: "codex" }] };
      if (p.startsWith("/v1/secret-redactions/stats")) throw new Error("HTTP 404");
      if (p.endsWith("/canary/evaluate")) return body.dry_run ? { decision: "rollback", stable: { success_rate: 0.9, runs: 50 }, canary: { success_rate: 0.6, runs: 40 } } : { decision: "rollback", applied: true, stable: {}, canary: {} };
      throw new Error("unexpected " + p);
    } }));
  await view.done;
  const [drafts, canaries, redact] = host.children.map((s) => s.children[1]);
  assert.match(text(drafts), /deploy-check/);
  assert.match(text(canaries), /되돌림 기준이에요/);
  assert.equal(calls.filter(([p, b]) => p.endsWith("/canary/evaluate") && b.dry_run === true).length, 1, "a dry run first");
  assert.match(text(redact), /fail:HTTP 404/);
  assert.ok(buttons(redact).some((b) => b.textContent === "다시 시도"));
  await view.apply({ skill_id: "s1" });
  assert.match(confirmText, /카나리를 멈추고/);
  assert.equal(calls.filter(([p, b]) => p.endsWith("/canary/evaluate") && b.dry_run === false).length, 1);
  assert.match(text(canaries), /적용했어요/);
  assert.equal(buttons(canaries)[1].disabled, true, "applied: nothing more to apply");
});

test("apply does nothing when the person cancels", async () => {
  const calls = [];
  const host = node("div");
  const view = Q.mount(host, deps({ confirm: async () => false, request: async (p, init) => {
    calls.push([p, init && JSON.parse(init.body)]);
    if (p.startsWith("/v1/skill-canaries")) return { items: [{ skill_id: "s1" }] };
    if (p.endsWith("/canary/evaluate")) return { decision: "promote", stable: {}, canary: {} };
    return { items: [] };
  } }));
  await view.done;
  await view.apply({ skill_id: "s1" });
  assert.equal(calls.filter(([p, b]) => p.endsWith("/canary/evaluate") && b?.dry_run === false).length, 0);
});
