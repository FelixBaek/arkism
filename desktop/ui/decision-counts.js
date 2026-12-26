// @ts-check
// The decision counts (GET /v1/decisions/summary) as 설정 › 통계 and 사용량 › 결정 read them: the words for each kind,
// one request, and the sums per kind and reason. The server counts per day, so the counts outlive the records they come from.
import { PROPOSAL_REASON } from "./modules/changeProposals.mjs";

(() => {
  "use strict";
  /** @typedef {{ period: string, kind: string, reason_code: string, count: number }} Row */
  /** @type {Record<string, string>} */
  const KINDS = {
    skill_trashed: "스킬을 휴지통으로", skill_restored: "스킬을 되돌림", skill_rolled_back: "스킬 이전 버전으로 복귀",
    skill_version_approved: "스킬 버전 승인", skill_improvement_approved: "AI 스킬 개선 승인",
    skill_version_rejected: "스킬 후보 제외", skill_improvement_rejected: "AI 스킬 개선 제외",
    candidate_approve: "후보 승인", candidate_edit_approve: "고쳐서 승인", candidate_reject: "후보 버림", candidate_expired: "후보 기한 지남",
    memory_deleted: "기억 지움", memory_edited: "기억 수정", memory_restored: "기억 되돌림", memory_erased: "기억 완전히 지움",
    memory_expired: "기억 기한 지남", memory_archived: "기억 보관", dreaming_undone: "정리한 것을 되돌림",
    dreaming_accept: "정리 제안 받아들임", dreaming_swap: "정리 제안 반대로", dreaming_dismiss: "정리 제안 둘 다 둠", dreaming_forget_both: "정리 제안 둘 다 잊음",
    merge_accept: "합치기 제안 받아들임", merge_dismiss: "합치기 제안 넘김", conflict_resolved: "서로 다른 기억 정리",
    wiki_approve: "위키 초안 승인", wiki_reject: "위키 초안 거절", flow_approved: "흐름 승인", flow_rejected: "흐름 거절", flow_cancelled: "흐름 중단",
    skill_routed: "스킬 골라 줌", skill_route_loaded: "고른 스킬을 불러옴", role_model_changed: "역할별 모델 바꿈",
    agent_tool_on: "도구 켜기·설치", agent_tool_off: "도구 끄기·제거", ai_help_accepted: "AI 도움대로 함", ai_help_discarded: "AI 도움과 다르게 함"
  };
  // Why something was discarded, deleted or proposed, and what a dream step did, are said as on the screens where they are picked and listed.
  const { ArkismDeleteReason: removal, ArkismMemoryManagement: memory } = /** @type {any} */ (window);
  /** @type {Record<string, string>} */
  const REASONS = { ...PROPOSAL_REASON, ...Object.fromEntries(removal.REASONS), ...memory.DREAM_OP, "": "이유 없음", automatic: "자동으로", ordered: "기억하라고 말함", by_hand: "직접 적음", imported: "가져온 파일", proposal: "합치기 제안에서",
    text: "내용", replaced: "다른 기억으로", tags: "태그", reach: "쓰는 곳", expiry: "만료일", review_due: "다시 볼 날", erased: "완전히 지움", cleared: "모두 지우기", expired: "기한 지남", instant: "바로 저장한 것",
    pick: "라우터가 고른 것", suggested: "후보", other: "다른 후보", rules: "규칙", judge: "판정 모델" };
  // Which of a pair stayed: the order the server got them in says nothing to a person.
  /** @type {Record<string, string>} */
  const SAME = { keep_second: "keep_first", first_supersedes_second: "keep_first", second_supersedes_first: "keep_first" };
  const ALL_DAYS = 3660, OLD_ALL_DAYS = 366; // the longest range; a server from before 통계 takes a year at most

  /** @param {any} e */
  const unsupported = (e) => /HTTP 404|not_found|HTTP 501|not_implemented/.test(e?.message || "");
  /**
   * @param {{ request: (path: string) => Promise<any>, query: (o: object) => string }} ctx
   * @param {"day" | "week" | "month"} period
   * @param {number} days
   * @returns {Promise<{ from: string, first_day?: string, detailed_since?: string, rows: Row[] }>}
   */
  async function load(ctx, period, days) {
    const read = (/** @type {number} */ n) => ctx.request(`/v1/decisions/summary?${ctx.query({ period, days: n })}`);
    const doc = await read(days).catch((e) => { if (days > OLD_ALL_DAYS && e?.message === "invalid_request") return read(OLD_ALL_DAYS); throw e; });
    if (doc?.authority !== "data_only_untrusted" || !Array.isArray(doc.rows)) throw new Error("invalid_response");
    return doc;
  }
  // One entry per kind and reason, summed over the periods.
  /** @param {Row[]} rows */
  function sums(rows) {
    /** @type {Map<string, { kind: string, reason: string, count: number }>} */
    const by = new Map();
    for (const r of rows) {
      const reason = SAME[r.reason_code] || r.reason_code, key = `${r.kind}\u0000${reason}`;
      by.set(key, { kind: r.kind, reason, count: (by.get(key)?.count || 0) + r.count });
    }
    return [...by.values()];
  }

  // ---------------------------------------------------------------- 통계: the kinds a person asks about, in groups of plain rows.
  // [row, label, small words, always shown]
  /** @type {[string, [string, string, string?, boolean?][]][]} */
  const GROUPS = [
    ["기억", [["save", "검토에서 저장한 것", "", true], ["autosave", "자동으로 저장한 것"], ["fixsave", "고쳐서 저장한 것"], ["order", "바로 저장한 것", "“기억해”라고 말한 것"], ["own", "직접 적은 것"], ["import", "가져온 것"], ["drop", "버린 것", "", true], ["autodrop", "자동으로 버린 것"],
      ["edit", "수정한 것", "", true], ["delete", "지운 것", "", true], ["erase", "완전히 지운 것"], ["back", "되돌린 것"], ["end", "기한이 지난 것"], ["archive", "보관한 것", "오래 쓰지 않은 것"]]],
    ["정리 제안", [["accept", "받아들인 것"], ["keep", "그대로 둔 것"], ["forget", "지우기로 한 것"], ["choose", "서로 달라서 고른 것"]]],
    ["스킬", [["skillok", "승인한 것"], ["skillno", "제외한 것"], ["skilltrash", "휴지통에 넣은 것"], ["skillback", "휴지통에서 되돌린 것"], ["skillold", "이전 버전으로 바꾼 것"]]]
  ];
  const BY_ITSELF = new Set(["autosave", "autodrop", "end", "archive"]); // rows of what comes about by itself: the number is all of them
  /** @type {Record<string, string>} */
  const SAVED_BY = { automatic: "autosave", ordered: "order", by_hand: "own", imported: "import" };
  /** @type {Record<string, string>} */
  const ROW_OF = { candidate_edit_approve: "fixsave", candidate_reject: "drop", memory_edited: "edit", memory_deleted: "delete", memory_erased: "erase", memory_restored: "back",
    candidate_expired: "end", memory_expired: "end", memory_archived: "archive", dreaming_accept: "accept", dreaming_swap: "accept", merge_accept: "accept", dreaming_dismiss: "keep", merge_dismiss: "keep", conflict_resolved: "choose",
    skill_version_approved: "skillok", skill_improvement_approved: "skillok", skill_version_rejected: "skillno", skill_improvement_rejected: "skillno", skill_trashed: "skilltrash", skill_restored: "skillback", skill_rolled_back: "skillold" };
  // The row a count belongs to; "" when 통계 does not show it (models, tools, wiki) or another kind already counts the same act.
  /** @param {string} kind @param {string} reason */
  function rowOf(kind, reason) {
    if (reason === "proposal") return ""; // merge_accept or merge_dismiss counts it
    if (kind === "candidate_edit_approve" && reason === "automatic") return "autosave"; // a dream run put it in better words
    if (kind === "candidate_reject" && reason === "automatic") return "autodrop";
    if (kind === "candidate_approve") return SAVED_BY[reason] || "save";
    if (kind === "dreaming_undone") return /skill/.test(reason) ? "skillback" : "back";
    if (kind.startsWith("dreaming_forget")) return "forget";
    return ROW_OF[kind] || "";
  }
  // The rows of 통계 with what a person did (count) apart from what happened by itself (auto); a row nobody used is left out.
  /** @param {Row[]} rows */
  function groups(rows) {
    /** @type {Map<string, { count: number, auto: number }>} */
    const by = new Map();
    for (const { kind, reason, count } of sums(rows)) {
      const key = rowOf(kind, reason);
      if (!key) continue;
      const at = by.get(key) || { count: 0, auto: 0 };
      if (reason === "automatic" && !BY_ITSELF.has(key)) at.auto += count; else at.count += count;
      by.set(key, at);
    }
    return GROUPS.map(([title, list]) => ({ title, rows: list.map(([key, label, hint, always]) => ({ key, label, hint: hint || "", always: !!always, ...(by.get(key) || { count: 0, auto: 0 }) })).filter((r) => r.always || r.count || r.auto) }))
      .filter((g) => g.rows.length);
  }
  Object.assign(globalThis, { ArkismDecisionCounts: { KINDS, REASONS, ALL_DAYS, unsupported, load, sums, rowOf, groups } });
})();
