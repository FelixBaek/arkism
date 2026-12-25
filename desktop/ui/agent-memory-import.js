// @ts-check
// Settings › Advanced › 에이전트 기억 가져오기: a dry run, a confirm, then the real import. A missing reply is a failure, not a crash.
(function (root) {
  "use strict";
  const reply = value => { if (!value || typeof value !== "object") throw new Error("import_reply_invalid"); return value; };
  // A place is "file:line". Three are enough to go and look; after a fix the next import names the rest.
  const places = at => at.length > 3 ? `${at.slice(0, 3).join(", ")} 외 ${at.length - 3}개` : at.join(", ");
  // One sentence for each reason in failed_by_reason (internal/host/capture/import_agents.go).
  function why(reason, at) {
    const n = at.length;
    switch (reason) {
      case "secret_detected": return `${n}개는 키나 비밀번호처럼 보이는 값이 있어 저장하지 않았어요: ${places(at)}`;
      case "private_content": return `${n}개는 <private> 표시가 있어 저장하지 않았어요: ${places(at)}`;
      case "defense_blocked": return `${n}개는 '막을 내용' 규칙에 걸려 저장하지 않았어요: ${places(at)}`;
      case "candidate_daily_limit": return `${n}개는 오늘 올릴 수 있는 수를 넘었어요. 내일 다시 가져오면 이어서 올려요.`;
      case "no_answer": return `${n}개는 서버 답을 받지 못했어요. 잠시 뒤 다시 가져오면 이어서 올려요.`;
      default: return `${n}개는 저장하지 못했어요 (${reason}): ${places(at)}`;
    }
  }
  async function run({ invoke, ask, notice }) {
    let plan;
    try { plan = reply(await invoke("import_agent_memories", { dryRun: true })); } catch (_) { notice("기억 파일을 읽지 못했어요."); return; }
    const n = plan.statements || 0;
    if (!n) { notice("새로 가져올 기억이 없어요."); return; }
    if (!await ask(`기억 ${n}개를 파일 ${plan.files || 0}개에서 찾았어요. 검토 대기로 가져올까요?`)) return;
    notice("가져오는 중이에요.");
    try {
      const r = reply(await invoke("import_agent_memories", { dryRun: false }));
      const added = r.candidates ?? r.sent ?? 0;
      notice([`검토 대기에 ${added}개를 올렸어요.`, ...Object.entries(r.failed_by_reason || {}).map(([reason, at]) => why(reason, at))].join("\n"));
    } catch (_) { notice("가져오지 못했어요. 잠시 뒤 다시 시도해 주세요."); }
  }
  if (typeof window === "undefined" && typeof module === "object" && module.exports) module.exports = { run };
  else root.ArkismAgentMemoryImport = { run };
})(typeof window === "object" ? window : globalThis);
