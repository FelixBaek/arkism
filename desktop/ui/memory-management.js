// @ts-check
/* Review presentation never changes a proposal, its trust, or its approval. */
(function (root) {
  "use strict";
  function approval(record) {
    const review = record?.review;
    if (review?.receipt_id && review.actor_role && review.by === record.approved_by && ["approve", "edit_approve"].includes(review.action)) {
      if (review.actor_role === "human" && review.channel === "explicit_review_api") return { state: "review_recorded", at: review.at, label: "사람이 확인하고 저장했어요", detail: "누가 언제 확인했는지 기록이 남아 있어요." };
      if (review.actor_role !== "human") return { state: "automatic", at: review.at, label: "서버가 스스로 저장했어요", detail: "사람이 보기 전에 저장했어요. 틀렸으면 고치거나 지워 주세요." };
    }
    if (["candidate", "conflicted"].includes(record?.status)) return { state: "pending", label: "검토 대기", detail: "사람이 저장 여부를 결정해 주세요." };
    if (record?.approved_by || review?.by || record?.trust_level === "user_verified") {
      return { state: "legacy_unknown", label: "예전 방식으로 저장됨", detail: "예전에 저장돼 사람이 직접 확인했다는 기록이 없어요. 쓰는 데는 문제없어요." };
    }
    return { state: "unknown", label: "확인 기록 없음 (예전 방식)", detail: "누가 확인했는지 기록이 남지 않았어요. 쓰는 데는 문제없어요." };
  }
  function deletionStatus(job) {
    const d = job?.privacy_deletion || {}, r = d.report || {};
    const labels = { requested: "지우기 요청을 받았어요", authorized: "곧 지우기 시작해요", quarantined: "아무도 볼 수 없게 막았고 곧 지워요", discovering_impact: "함께 지울 것을 찾고 있어요", purging_runtime: "실행 기록을 지우고 있어요", purging_derived: "원본과 여기서 나온 기억을 지우고 있어요", waiting_for_retention_or_backup: "서버에서 지웠고 예전 백업이 사라지기를 기다려요", verifying: "다 지워졌는지 확인하고 있어요", completed: "서버에서 다 지웠어요", partial: "아직 남은 것이 있어 다시 지우고 있어요", failed: "끝까지 지우지 못했어요", held: "보관해야 하는 자료라 지우기를 멈췄어요", cancelled: "지우기를 취소했어요" };
    return { label: labels[d.state] || "상태를 알 수 없어요", accessRemoved: r.live_access_removed === true, erased: ["completed", "waiting_for_retention_or_backup"].includes(d.state),
      runtimePurged: r.runtime_purged === true, derivedPurged: r.derived_purged === true, artifactsPurged: r.artifacts_purged === true,
      backup: r.backup_expiry_pending ? "지우기 전에 만든 백업에 아직 남아 있을 수 있어요" : r.backup_oldest_retained_at ? "지우기 전에 만든 백업은 이제 없어요" : "아직 확인하지 않았어요",
      externalVerification: "내려받은 파일이나 따로 만든 사본은 여기서 지워지지 않아요." };
  }
  // 기억 관리 › 태그 (GET /v1/tags): "session:" tags record where a memory came from; the server refuses edits to them.
  const SYSTEM_TAG = "session:";
  function tagRows(list) {
    return (list?.items || []).filter(t => t && typeof t.tag === "string" && t.tag).map(t => ({ tag: t.tag, count: Number(t.count) || 0, system: t.tag.startsWith(SYSTEM_TAG) }));
  }
  // Renaming onto a tag that already exists merges the two; anything else is a plain rename. null = not allowed.
  function tagChange(rows, from, to) {
    const name = String(to || "").trim().replace(/\s+/gu, " ");
    if (!name || name === from || from.startsWith(SYSTEM_TAG) || name.startsWith(SYSTEM_TAG) || name.includes(",") || name.length > 64) return null;
    const into = rows.find(r => r.tag === name);
    return { from, to: name, merge: !!into, moving: rows.find(r => r.tag === from)?.count || 0, into: into?.count || 0 };
  }
  // GET /v1/stats in plain numbers; a missing field stays unknown (null), never 0.
  function statTiles(stats) {
    const n = v => (typeof v === "number" ? v : null);
    const byStatus = stats?.memories?.by_status; // the server leaves out statuses with no memories: present map, missing key = 0
    return { active: byStatus && typeof byStatus === "object" ? n(byStatus.active ?? 0) : null, total: n(stats?.memories?.total), pending: n(stats?.pending_candidates), sources: n(stats?.sources?.total),
      kinds: Object.entries(stats?.memories?.by_kind || {}).filter(([, c]) => typeof c === "number" && c > 0).sort((a, b) => b[1] - a[1]),
      links: Object.entries(stats?.links || {}).filter(([, c]) => typeof c === "number" && c > 0).sort((a, b) => b[1] - a[1]) }; // live links between memories by type
  }
  // 기억 관리 › 활동 기록 (GET /v1/audit-events): "verb:collection[:detail]" in plain words; anything unknown keeps its code.
  const VERB = { write: "바꿈", create: "만듦", update: "고침", delete: "지움", review: "검토함", read: "읽음", start: "시작함", decide: "결정함", expire: "기한 지나 정리됨", cancel: "취소함", erase: "지움", finish: "끝냄", confirm: "확인함" };
  const THING = { memories: "기억", memory_candidates: "기억 후보", sources: "자료", space_configs: "공간 설정", directives: "규칙", entities: "이름", observations: "관찰",
    mental_models: "주제 요약", wiki_pages: "위키", webhooks: "웹훅", jobs: "작업", tags: "태그", session_archives: "대화 원문", memory_relations: "기억 연결", crew: "워크플로우", crew_runs: "워크플로우 실행", providers: "모델 연결", skills: "스킬", llm_requests: "모델 호출 기록", audit_events: "활동 기록" };
  function auditLine(e) {
    const [verb, thing = "", ...rest] = String(e?.action || "").split(":");
    const known = VERB[verb] && (!thing || THING[thing]);
    const blocked = rest.includes("defense_blocked") || e?.decision === "deny" || e?.decision === "denied";
    const what = known ? `${THING[thing] || "항목"} ${VERB[verb]}` : "";
    return { what, code: e?.action || "", blocked, person: e?.actor_type === "human", known: !!known };
  }
  // 기억 관리 › 모델 호출 (GET /v1/llm-requests): what each server-side call was for
  const OPERATION = { embed: "검색용 색인 만들기", embedding_query: "검색어 색인 만들기", embedding_document: "검색용 색인 만들기", embedding_review: "검토용 색인 만들기", embedding_knowledge: "자료 색인 만들기",
    rerank: "검색 결과 다시 고르기", recall_rerank: "검색 결과 다시 고르기", reflect: "질문에 답하기", wiki_memory_extract: "파일에서 기억 뽑기", wiki_entities: "이름 찾기",
    wiki_analyse: "위키 내용 살피기", wiki_write: "위키 쓰기", wiki_observation: "관찰 정리 제안", wiki_causal: "원인과 결과 제안", wiki_mental_model: "주제 요약 만들기",
    wiki_file_vision: "그림 읽기", wiki_file_transcribe: "소리 받아쓰기", skill_routing: "스킬 고르기", model_routing: "모델 고르기", skill_draft: "스킬 초안 쓰기", skill_analysis: "스킬 살피기" };
  const opLabel = (op) => OPERATION[op] || "";
  // a call's kind from its operation, for the 하는 일 list and traces filed before the server stored call_kind (llmCallKind in llm_requests.go)
  const callKind = (op) => (/^embed/.test(op || "") ? "embedding" : /(^|_)rerank$/.test(op || "") ? "rerank" : "llm");
  // loaded calls (GET /v1/llm-requests items) per model: [model, calls, tokens], busiest first; runs come counted from the stats route
  function callGroups(items) {
    const m = new Map();
    for (const it of items || []) {
      const q = it?.request || {}, key = q.generator?.model || q.provider || "";
      if (!key) continue;
      const g = m.get(key) || [key, 0, 0]; g[1] += 1; g[2] += Number(q.total_tokens) || 0; m.set(key, g);
    }
    return [...m.values()].sort((a, b) => b[1] - a[1]);
  }
  // GET /v1/llm-requests/stats rows (day × operation) folded into days, oldest first, and operations, busiest first
  function modelStats(stats) {
    const days = new Map(), ops = new Map();
    for (const r of stats?.items || []) {
      const d = days.get(r.day) || { day: r.day, calls: 0, errors: 0, tokens: 0 };
      d.calls += r.calls || 0; d.errors += r.errors || 0; d.tokens += r.total_tokens || 0; days.set(r.day, d);
      const o = ops.get(r.operation) || { operation: r.operation, calls: 0, errors: 0, tokens: 0 };
      o.calls += r.calls || 0; o.errors += r.errors || 0; o.tokens += r.total_tokens || 0; ops.set(r.operation, o);
    }
    const all = [...days.values()];
    return { days: all.sort((a, b) => String(a.day).localeCompare(String(b.day))), ops: [...ops.values()].sort((a, b) => b.calls - a.calls),
      calls: all.reduce((n, d) => n + d.calls, 0), errors: all.reduce((n, d) => n + d.errors, 0), tokens: all.reduce((n, d) => n + d.tokens, 0) };
  }
  // GET /v1/stats/timeseries points (bucket × key) as one total per bucket, oldest first, and one per key, biggest first
  function series(doc) {
    const buckets = new Map(), keys = new Map();
    for (const p of doc?.points || []) {
      buckets.set(p.bucket, (buckets.get(p.bucket) || 0) + (p.count || 0));
      keys.set(p.key || "", (keys.get(p.key || "") || 0) + (p.count || 0));
    }
    return { buckets: [...buckets].sort((a, b) => String(a[0]).localeCompare(String(b[0]))), keys: [...keys].sort((a, b) => b[1] - a[1]), total: [...keys.values()].reduce((n, c) => n + c, 0) };
  }
  // 기억 관리 › 정리 이력 (GET /v1/dream_runs): a report holds codes and record ids only (internal/memory/dream*.go); these say them in words.
  const DREAM_TRIGGER = { idle: "자동으로 실행", schedule: "자동으로 실행", manual: "직접 실행", sync: "새 기억을 받을 때 실행", instant: "새 기억을 받을 때 실행" };
  const LIMIT = "한 번에 할 수 있는 만큼 했어요. 나머지는 다음에 해요.", DENIED = "작업 계정에 권한이 없어 멈췄어요.";
  const DREAM_OUTCOME = { running: "도는 중이에요.", ok: "끝까지 마쳤어요.", item_limit: LIMIT, time_limit: LIMIT, model_limit: LIMIT, denied: DENIED };
  const DREAM_OP = { approve: "기억으로 저장했어요", edit_approve: "문장을 고쳐 저장했어요", reject: "저장하지 않았어요", supersede: "새 기억으로 바꿨어요", expire: "기한이 지나 그만 써요", archive: "오래 안 써서 보관했어요",
    resolve: "서로 다른 기억을 정리했어요", merge: "비슷한 기억을 하나로 합쳤어요", insight: "여러 기억에서 새 기억을 만들었어요", relate: "이름 사이 관계를 적었어요", promote_skill: "교훈으로 스킬을 고쳤어요", demote_skill: "예전 스킬로 되돌렸어요" };
  const RELATION = "이름 사이 관계", DREAM_STAGE = { archive: "오래된 기억 보관", consolidate: "비슷한 기억 합치기", insight: "새 기억 만들기", insights: "새 기억 만들기", skills: "교훈으로 스킬 만들기", triples: RELATION };
  const MOVED = "그사이 기억이 바뀌었거나 없어졌어요.", UNSURE = "확신이 부족해 그대로 뒀어요.", PERSON = "사람이 정해야 해요.", UNJUDGED = "AI가 아직 판단하지 못했어요.", BAD_ANSWER = "모델의 답을 쓸 수 없었어요.",
    STATED = "사용자가 직접 한 말이거나 확실한 내용이에요.", WRITTEN = "승인된 기억에 적힌 관계예요.", LEARNED = "이미 스킬에 담은 교훈이에요.", DRAFT = "스킬 초안은 사람이 확인해야 해요.";
  const DREAM_REASON = { reworded: "AI가 문장을 다듬었어요.", not_worth_keeping: "AI가 남길 만하지 않다고 봤어요.", triple_rule: WRITTEN, triple_model: WRITTEN, triple_causal: WRITTEN, "instant (undo window)": STATED,
    low_confidence: UNSURE, triple_needs_review: UNSURE, awaiting_review: UNJUDGED, not_classified: UNJUDGED, no_verdict: UNJUDGED, needs_person: PERSON, would_retire_user_statement: "사용자가 직접 한 말을 바꾸게 돼서 사람이 정해야 해요.",
    memory_missing: MOVED, member_missing: MOVED, contradicted_memory_gone: MOVED, replaced_memory_gone: MOVED, merge_refused: MOVED, insight_refused: MOVED, supersede_refused: MOVED, changed: MOVED, memory_changed: MOVED,
    review_refused: "저장할 수 없는 내용이거나 그사이 바뀌었어요.", contradiction_undecidable: "어느 쪽이 맞는지 알 수 없어 사람이 골라야 해요.", contradicted_memory_in_conflict: "비교할 기억이 다른 기억과 맞지 않아, 그것부터 골라야 해요.", usage_unavailable: "사용 기록을 읽지 못했어요.",
    model_answer_unusable: BAD_ANSWER, merge_invalid: BAD_ANSWER, insight_invalid: BAD_ANSWER, transfer_denied: "이 기억은 모델에 보낼 수 없어요.", candidate_daily_limit: "오늘 새로 올릴 수 있는 수를 다 썼어요.",
    merge_mixed: "종류가 달라 합치지 않았어요.", merge_distinct_facts: "숫자나 이름이 달라 합치지 않았어요.", merge_unfaithful: "합치면 뜻이 달라져 합치지 않았어요.", insight_thin: "근거가 되는 기억이 모자라요.", insight_known: "이미 아는 내용이에요.",
    skill_already_promoted: LEARNED, lessons_already_promoted: LEARNED, lesson_external_source: "밖에서 가져온 내용이라 스킬로 만들지 않았어요.", skill_owned_by_person: "사람이 관리하는 스킬이라 고치지 않았어요." };
  const DREAM_PAIR = { same_meaning: "두 기억이 같은 말을 해요.", more_specific: "남긴 기억이 더 자세해요.", newer_replaces_older: "더 새로운 쪽을 남겼어요.", newer: "더 새로운 쪽을 남겼어요.", user_stated: "사용자가 직접 한 말을 남겼어요." };
  const KEPT = "남긴 기억", OLDER = "예전 기억", BASIS = "바탕이 된 기억";
  // [pattern, sentence from its groups, what the ids in the last group are]
  /** @type {[RegExp, (m: RegExpExecArray) => string, string?][]} */
  const DREAM_CODES = [
    [/^auto_promoted /, () => STATED], [/^classified /, () => "AI가 남길 만하다고 봤어요."],
    [/^(?:reconcile )?duplicate of (.+)$/, () => "이미 같은 뜻의 기억이 있어요.", KEPT], [/^(?:newer version|reconcile \w+) of (.+)$/, () => "예전 기억의 내용이 바뀌었어요.", OLDER],
    [/^(?:duplicate|contradiction):(\w+) kept (.+)$/, (m) => DREAM_PAIR[m[1]] || "", KEPT], [/^contradiction:(\w+) replaces (.+)$/, (m) => DREAM_PAIR[m[1]] || "", OLDER],
    [/^paraphrases (.+)$/, () => "같은 뜻으로 적힌 기억들이에요.", BASIS], [/^(?:preference|pattern|lesson) from (.+)$/, () => "여러 기억을 함께 보고 썼어요.", BASIS],
    [/^expired /, () => "정해 둔 기한이 지났어요."], [/^unused (\d+)d/, (m) => `${m[1]}일 동안 쓰지 않았어요.`], [/^lesson repeated in (\d+) runs/, (m) => `같은 교훈이 작업 ${m[1]}번에서 나왔어요.`],
    [/^failed in (\d+) of (\d+) runs/, (m) => `${m[2]}번 중 ${m[1]}번 실패했어요.`], [/^needs_person:/, () => PERSON], [/^denied:/, () => DENIED], [/^skill_/, () => DRAFT]
  ];
  // { text, label, ids }: the sentence, and the other memories a reason names with what they are; text "" for a code this app does not know
  function dreamReason(code) {
    const c = String(code || "");
    if (Object.hasOwn(DREAM_REASON, c)) return { text: DREAM_REASON[c], label: "", ids: [] };
    for (const [re, say, label] of DREAM_CODES) { const m = re.exec(c); if (m) return { text: say(m), label: label || "", ids: label ? m.at(-1).split(",").filter(Boolean) : [] }; }
    return { text: "", label: "", ids: [] };
  }
  // what a report's target is: { ids, collection }, { conflict }, { proposal }, { skill } or { name } for what is no record (a stage, an answer thrown away,
  // a line between two names); { raw } for a form this app does not know
  function dreamTarget(target, op) {
    const [head, ...rest] = String(target || "").split("/"), id = rest.join("/");
    if (head === "stage") return { name: DREAM_STAGE[id] || "정리" };
    if (head === "skills") return { skill: id.replace(/#[0-9a-f]+$/, "") };
    if (head === "memory_relations") return { conflict: id };
    if (head === "maintenance_proposals") return { proposal: id };
    if (head === "insight" || id.startsWith("model-group-")) return { name: head === "insight" ? DREAM_STAGE.insight : DREAM_STAGE.consolidate };
    if (head === "memories" || head === "memory_candidates") return { collection: head, ids: id.split("+") };
    return op === "relate" || head === "triple" ? { name: RELATION } : { raw: String(target || "") };
  }
  const dreamOutcome = (code) => DREAM_OUTCOME[String(code || "").split(":")[0]] || "";

  // 기억 관리 › 한눈에 › 정리 상태: background consolidation (GET /v1/operations?kind=auto_derive|derive_schedule items and the tidy-up runs,
  // GET /v1/dream_runs items) and topic summaries (GET /v1/mental-models items) as { waiting, failed, last } each; last is the newest finished pass or null
  function syncStatus(jobs, models, runs) {
    const newest = (xs) => xs.filter(Boolean).sort().at(-1) || null;
    // a run at capture (instant, sync) settles one new memory; it is not the tidy-up
    const dreams = (runs || []).map((r) => r.run || {}).filter((r) => r.finished_at && !["instant", "sync"].includes(r.trigger)).map((r) => ({ last_run: r.finished_at, outcome: /^denied/.test(r.outcome || "") ? "denied" : "ok" }));
    dreams.sort((a, b) => String(b.last_run).localeCompare(String(a.last_run)));
    const js = [...(jobs || []), ...dreams.slice(0, 1)], ms = (models || []).filter((m) => m.status !== "proposed");
    return {
      consolidation: { waiting: js.filter((j) => ["pending", "retry", "running"].includes(j.status)).length,
        failed: js.filter((j) => j.status === "failed" || (j.outcome && j.outcome !== "ok")).length, last: newest(js.map((j) => j.last_run)),
        reason: js.filter((j) => j.outcome && j.outcome !== "ok").sort((a, b) => String(a.last_run).localeCompare(String(b.last_run))).at(-1)?.outcome || "" },
      topics: { waiting: ms.filter((m) => m.stale).length, failed: ms.filter((m) => /^refresh_failed/.test(m.last_outcome?.code || "")).length, last: newest(ms.map((m) => m.last_refresh_at)) },
    };
  }
  const api = { approval, deletionStatus, tagRows, tagChange, statTiles, auditLine, opLabel, callKind, callGroups, modelStats, series, syncStatus, dreamReason, dreamTarget, dreamOutcome, DREAM_OP, DREAM_TRIGGER };
  root.ArkismMemoryManagement = api;
  if (typeof window === "undefined" && typeof module !== "undefined" && module.exports) module.exports = api;
})(typeof window !== "undefined" ? window : globalThis);
