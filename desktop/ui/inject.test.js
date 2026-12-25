// The preview must build the same text as the hooks in internal/host/capture.
// Run: node --test desktop/ui/*.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
require("./failure.js");
const core = require("./inject.js");

test("indexLine matches the hook's pointer line", () => {
  assert.equal(core.indexLine({ id: "a", kind: "user", text: "  보고는\n짧게   하기 " }), "- [user] 보고는 짧게 하기");
  const long = "가".repeat(119) + " 나다";
  assert.equal(core.indexLine({ id: "b", kind: "procedural", text: long }), `- [procedural] ${"가".repeat(119)}… (id: b)`);
  assert.equal(core.indexLine({ id: "c", kind: "user", text: "x", conflict_pending: true, supersedes: [{ id: "z" }] }), "- [user, 충돌 검토 중, 이전 기억 대체] x (id: c)");
  assert.equal(core.indexLine({ id: "d", kind: "user", text: "", summary: "요약", superseded_by: {}, supersedes: [] }), "- [user] 요약");
  assert.equal(core.indexLine({ id: "scoped-rule", kind: "procedural", text: "짧게 작성해요", memory_context: { applicability: "업무 발표 때만" } }),
    "- [procedural, 적용 맥락 확인] 짧게 작성해요… (id: scoped-rule)");
});

test("forRepo keeps shared memories and the chosen repository's", () => {
  const items = [{ id: "s", tags: ["x"] }, { id: "a", tags: ["repo:o/a"] }, { id: "b", tags: ["repo:o/b"] }];
  assert.deepEqual(core.forRepo(items, "o/a").map((i) => i.id), ["s", "a"]);
  assert.deepEqual(core.forRepo(items, "").map((i) => i.id), ["s"]);
});

const golden = (file) => JSON.parse(require("fs").readFileSync(require("path").join(__dirname, "testdata", file), "utf8")).cases;
const user = (id, more = {}) => ({ id, kind: "user", text: `${id}의 내용`, ...more });
const ids = (list) => list.map((i) => i.id);

// internal/host/capture/inject_stats_test.go checks the same files against the real hook.
test("a new conversation's text is the one the hook builds", () => {
  for (const c of golden("inject-start.json")) {
    const p = core.startPreview({ standing: [...(c.user || []), ...(c.procedural || [])], repo: c.repo, rules: c.rules, digest: c.digest, skills: c.skills });
    assert.equal(p.text, c.want, c.name);
    assert.deepEqual(ids(p.included), c.included || [], c.name);
    assert.equal(p.chars, [...p.text].length);
  }
});

test("a question's text is the one the hook builds", () => {
  for (const c of golden("inject-prompt.json")) {
    const p = core.promptPreview({ items: c.items, degraded: c.degraded }, c.repo);
    assert.equal(p.text, c.want, c.name);
    assert.deepEqual(ids(p.included), c.included || [], c.name);
  }
});

test("the preview counts what goes in and names what has no room", () => {
  const [full, , , project, outside] = golden("inject-start.json"), of = (c) => core.startPreview({ standing: [...c.user, ...c.procedural], ...c });
  const p = of(full);
  assert.deepEqual([p.rules, ids(p.rulesCut), p.digest, p.digestCut, p.included.length, p.cut.length], [2, ["d3"], true, true, core.INDEX_LINES, 23]);
  assert.ok(p.skills > 0 && p.skills < 22, "the skill list has its own share of the room");
  assert.equal(of(project).elsewhere, 1); // another repository's
  assert.equal(of(outside).elsewhere, 3); // outside a project the ones for a single project stay out too
  assert.deepEqual([of(project).digest, of(project).digestCut], [true, false]);
  const long = core.startPreview({ digest: "틀이 없는 글 ".repeat(400) });
  assert.deepEqual([long.digest, long.digestCut, long.text], [false, true, ""]);
});

test("a memory the start already gave does not come again with a question", () => {
  const page = { items: [user("a"), user("b")] };
  const p = core.promptPreview(page, "", new Set(["a"]));
  assert.deepEqual([ids(p.included), p.again], [["b"], 1]);
  assert.equal(core.promptPreview({}, "").text, "");
});

test("tokens are guessed like the hook does: a letter outside ASCII is one, four inside it are one", () => {
  assert.deepEqual(["", "\n", "abc", "abcd", "abcde", "가나", "가 나", "a\tb\n가"].map(core.tokens), [0, 2, 1, 1, 2, 2, 3, 3]);
});

test("effect hides what cannot be computed", () => {
  assert.equal(core.effect(null), null);
  const e = core.effect({ days: 7, sessions: 2, injections: 0, used: 0, items: [] });
  assert.equal(e.rate, null);
  assert.equal(e.avgChars, null);
  const f = core.effect({ days: 30, sessions: 3, injections: 10, used: 3, inject_sessions: 4, inject_chars: 1001, items: [
    { id: "a", injected: 5, used: 2 }, { id: "b", injected: 2, used: 0 }, { id: "c", injected: 3, used: 1 }, { id: "d", injected: 4, used: 0 }] });
  assert.equal(f.rate, 30);
  assert.equal(f.measurementBasis, "usage_receipt");
  assert.equal(f.actualUseStatus, "receipts_only");
  assert.equal(f.actualUsed, 3);
  assert.equal(f.estimated, 0);
  assert.equal(f.unreadSessionPairs, null);
  assert.equal(f.avgChars, 250);
  assert.deepEqual(f.topUsed.map((x) => x.id), ["a", "c"]);
  assert.deepEqual(f.topUnused.map((x) => x.id), ["d", "b"]);
});

test("the index orders the newest touch first, below a millisecond like Go", () => {
  const items = [
    { id: "a", kind: "user", text: "늦은 규칙", created_at: "2026-10-01T00:00:00.000200Z", tags: [] },
    { id: "z", kind: "user", text: "이른 규칙", created_at: "2026-10-01T00:00:00.0001Z", tags: [] },
  ];
  assert.deepEqual(ids(core.startPreview({ standing: items }).included), ["a", "z"]);
});

test("the index keeps an edited or confirmed rule ahead of an old one, then proof_count, then id", () => {
  const items = [
    { id: "old", kind: "user", text: "옛 선호", created_at: "2026-09-01T00:00:00Z" },
    { id: "edited", kind: "user", text: "고친 선호", created_at: "2026-08-01T00:00:00Z", updated_at: "2026-10-16T00:00:00Z" },
    { id: "conf", kind: "user", text: "확인된 선호", created_at: "2026-08-01T00:00:00Z", last_confirmed_at: "2026-10-14T00:00:00Z" },
    { id: "p2", kind: "user", text: "더 확인", created_at: "2026-09-01T00:00:00Z", proof_count: 2 },
    { id: "none", kind: "user", text: "시각 없음" },
  ];
  assert.deepEqual(ids(core.startPreview({ standing: items }).included), ["edited", "conf", "p2", "old", "none"]);
});
