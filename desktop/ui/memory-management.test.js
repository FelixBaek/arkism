const test = require("node:test");
const assert = require("node:assert/strict");
const management = require("./memory-management.js");
const candidate = (id, overrides = {}) => ({ id, status: "candidate", kind: "user", text: "응답은 짧게", scope: { workspace_id: "w", project_id: "p", user_id: "u" },
  memory_context: { applicability: "응답", domains: ["personal"], evidence_kind: "user_statement" }, ...overrides });

test("approval labels do not turn user speech, trust or old actor names into a human decision", () => {
  for (const record of [
    { status: "active", tags: ["basis:explicit_user"], trust: 1 },
    { status: "active", trust_level: "user_verified", approved_by: "owner", review: { person: true, by: "owner", action: "approve" } },
    { status: "active", approved_by: "service", review: { by: "service", action: "approve" } }
  ]) assert.notEqual(management.approval(record).state, "review_recorded");
  assert.equal(management.approval(candidate("a")).state, "pending");
  const reviewed = { status: "active", approved_by: "owner", review: { receipt_id: "receipt", actor_role: "human", channel: "explicit_review_api", by: "owner", action: "approve" } };
  assert.equal(management.approval(reviewed).state, "review_recorded");
  assert.notEqual(management.approval({ ...reviewed, approved_by: "different" }).state, "review_recorded");
});

test("deletion completion is a server report with separately unknown external copies", () => {
  const status = management.deletionStatus({ privacy_deletion: { state: "completed", report: { live_access_removed: true, runtime_purged: true, derived_purged: true, artifacts_purged: true, backup_expiry_pending: false } } });
  assert.equal(status.label, "서버 처리 완료");
  assert.equal(status.runtimePurged, true);
  assert.match(status.externalVerification, /별도 확인/);
  assert.match(status.backup, /확인 기록 없음/);
  const missing = management.deletionStatus({ privacy_deletion: { state: "completed" } });
  assert.equal(missing.accessRemoved, false);
  assert.equal(missing.artifactsPurged, false);
  assert.match(management.deletionStatus({ privacy_deletion: { state: "requested" } }).label, /요청 접수/);
});

test("audit lines, model-call names and the two stats folds read in plain words, unknown codes kept", () => {
  assert.deepEqual(management.auditLine({ action: "write:memories", actor: "felix", actor_type: "human" }), { what: "기억 바꿈", code: "write:memories", blocked: false, person: true, known: true });
  assert.equal(management.auditLine({ action: "write:memories:defense_blocked", actor_type: "agent" }).blocked, true);
  assert.equal(management.auditLine({ action: "read:memories", decision: "deny" }).blocked, true);
  assert.deepEqual(management.auditLine({ action: "zap:things" }), { what: "", code: "zap:things", blocked: false, person: false, known: false });
  assert.equal(management.opLabel("embed"), "검색용 색인 만들기"); assert.equal(management.opLabel("rerank"), "검색 결과 다시 고르기"); assert.equal(management.opLabel("new_op"), "");
  const m = management.modelStats({ items: [{ day: "2026-11-02", operation: "embed", calls: 10, errors: 1, total_tokens: 100 }, { day: "2026-11-01", operation: "reflect", calls: 2, errors: 0, total_tokens: 900 }, { day: "2026-11-02", operation: "reflect", calls: 1, errors: 0, total_tokens: 50 }] });
  assert.deepEqual(m.days.map((d) => [d.day, d.calls]), [["2026-11-01", 2], ["2026-11-02", 11]]);
  assert.deepEqual(m.ops.map((o) => [o.operation, o.calls]), [["embed", 10], ["reflect", 3]]);
  assert.deepEqual([m.calls, m.errors, m.tokens], [13, 1, 1050]);
  assert.deepEqual(management.modelStats(null), { days: [], ops: [], calls: 0, errors: 0, tokens: 0 });
  const s = management.series({ points: [{ bucket: "2026-11-02", key: "user", count: 2 }, { bucket: "2026-11-01", key: "user", count: 1 }, { bucket: "2026-11-02", key: "fact", count: 5 }] });
  assert.deepEqual(s, { buckets: [["2026-11-01", 1], ["2026-11-02", 7]], keys: [["fact", 5], ["user", 3]], total: 8 });
});

test("model calls split by kind and fold per model; stats links come out busiest first", () => {
  assert.deepEqual(["embedding_query", "embed", "rerank", "recall_rerank", "reflect", "wiki_write", ""].map(management.callKind), ["embedding", "embedding", "rerank", "rerank", "llm", "llm", "llm"]);
  const items = [{ request: { generator: { model: "large" }, trace_id: "t1", total_tokens: 10 } }, { request: { generator: { model: "large" }, job_id: "j1", total_tokens: 5 } },
    { request: { provider: "embedder", trace_id: "t1", total_tokens: 2 } }, { request: {} }];
  assert.deepEqual(management.callGroups(items), [["large", 2, 15], ["embedder", 1, 2]], "a call with no model is left out");
  assert.deepEqual(management.callGroups(null), []);
  assert.deepEqual(management.statTiles({ links: { supports: 2, causes: 7, empty: 0 } }).links, [["causes", 7], ["supports", 2]]);
  assert.deepEqual(management.statTiles({}).links, []);
});

test("정리 상태 counts waiting and failed consolidation passes and topic summaries, with the newest finished pass", () => {
  const st = management.syncStatus([{ status: "pending", outcome: "ok", last_run: "2026-11-05T01:00:00Z" }, { status: "done", outcome: "model_budget_exceeded", last_run: "2026-11-05T03:00:00Z" }, { status: "failed" }],
    [{ stale: true, last_refresh_at: "2026-11-04T00:00:00Z" }, { last_outcome: { code: "refresh_failed_error" }, last_refresh_at: "2026-11-05T02:00:00Z" }, { status: "proposed", stale: true }]);
  assert.deepEqual(st, { consolidation: { waiting: 1, failed: 2, last: "2026-11-05T03:00:00Z", reason: "model_budget_exceeded" }, topics: { waiting: 1, failed: 1, last: "2026-11-05T02:00:00Z" } });
  assert.deepEqual(management.syncStatus(null, null), { consolidation: { waiting: 0, failed: 0, last: null, reason: "" }, topics: { waiting: 0, failed: 0, last: null } });
});
