import { timelineEntries, timelineView } from "./memoryTimeline.mjs";
import { memoryLabels, labelLine, levelText } from "./memoryLabels.mjs";
import { recordLevel, recordScope } from "./recordLevels.mjs";
import { memoryEditSections } from "./memoryEdits.mjs";
import { memorySkill } from "./memorySkill.mjs";
// Owns memory details and capture. Dependencies are explicit live ports, never a global scope.
export function createMemoryDetail(deps) {

  const HALF_YEAR = 182 * 864e5, DUE_SAVED = "재검토 예정일을 변경했어요.";
  const localDay = (at) => { const d = new Date(at); return new Date(d.getTime() - d.getTimezoneOffset() * 60000).toISOString().slice(0, 10); }; // what a date field holds
  // 맞아요 and the review date: until that day the memory is not asked about again. The server answers with the memory
  // as it is now, so the open detail goes on from there.
  const saveDue = (m, value, done) => deps.reviewOnce(`due:${m.id}`, async () => {
    const saved = await deps.request(`/v1/memories/${encodeURIComponent(m.id)}/review-due`, { method: "POST", body: JSON.stringify({ scope: deps.state.scope, expected_revision: m.revision, review_due_at: value }) });
    if (deps.state.selected === m.id) deps.pin(m.id, saved);
    deps.notice(done);
    await deps.reloadMemories();
  });

  async function memoryDetail(m) {
    const body = deps.detailShell("기억");
    const u = deps.usageOf(m.id), s = deps.memStat(m.id);
    const level = recordLevel(deps.state.scope, m), whose = level && levelText(level, m), repo = deps.memRepo(m);
    deps.detailHead(body, deps.kindLabel(m.kind), m.text, [deps.originOf(m), `${deps.shortDate(m.created_at)} 저장`, whose, repo ? `${repo.split("/").pop()} 저장소에서만` : !whose && "모든 에이전트"].filter(Boolean).join(" · "));
    if (level === "shared") body.append(deps.el("p", "meta", "내 에이전트는 이 기억을 찾지 않아요."));
    const can = deps.state.caps?.actions || {}, free = can.review_decide && !m.conflict_id;
    // A memory that asks to be looked at again: delete it, fix it, or say it still holds.
    const lookAgain = (text, reason) => {
      const card = deps.actionCard(text, ...[free && deps.button("지우기", "ghost small", null, () => forgetMemory(m, card, { reason })),
        can.propose && deps.button("고치기", "small", null, () => openMemoryFix(m)),
        free && deps.button("맞아요", "primary small", null, () => saveDue(m, new Date(Date.now() + HALF_YEAR).toISOString(), "그대로 둘게요. 반년 뒤에 다시 물어볼게요."))].filter(Boolean));
      return card;
    };
    const ended = m.status === "expired" || m.status === "active" && Date.parse(m.expires_at || "") <= Date.now();
    const skill = ended ? null : memorySkill(m, deps); // 스킬로 만들기, for a memory in use
    if (m.status === "rejected" || m.status === "archived" || ended) {
      body.append(deps.actionCard(ended ? "정해 둔 기한이 지난 기억이에요. 에이전트는 쓰지 않아요. 되살리면 기한 없이 다시 써요."
        : m.status === "archived" ? "오래 쓰지 않아 자동으로 보관한 기억이에요. 에이전트는 쓰지 않아요. 되살리면 다시 써요." : "지운 기억이에요. 에이전트는 쓰지 않아요. 되살리면 지우기 전처럼 다시 써요.",
        ...(can.review_decide ? [deps.button("되살리기", "primary small", null, (e) => deps.restore(m, e.currentTarget))] : [])));
    } else if (deps.overlapReview(m)) body.append(lookAgain(`최근 ${deps.memUse().days}일 동안 에이전트에게 ${s.injected}번 건넸는데 답변에 이 문구가 보인 적이 없어요. 말없이 따른 경우는 셀 수 없어서 실제로 쓰였는지는 몰라요. 아직 맞는 내용인가요?`, "unused"));
    else if (deps.reviewOverdue(m)) body.append(lookAgain("재검토 예정일이 지났어요. 아직 맞는 내용인가요?"));
    else if (deps.idle(m)) body.append(lookAgain("최근 30일 동안 검색으로 전달된 기록이 없어요. 아직 필요한 내용인가요?", "unused"));
    else if (m.status === "active" && (can.propose || can.review_decide)) {
      // 고치기 · 지우기 sit at the top; dates, checks and scores are under 자세히.
      const top = deps.el("div", ""), acts = deps.el("div", "d-buttons");
      if (can.propose) acts.append(deps.button("고치기", "small", "pencil-simple", () => openMemoryFix(m)));
      if (skill) acts.append(skill.open);
      if (free) acts.append(deps.button("지우기", "ghost small danger", null, () => forgetMemory(m, top)));
      top.append(acts); body.append(top);
    }
    if (skill && !skill.open.parentNode) { const acts = deps.el("div", "d-buttons"); acts.append(skill.open); body.append(acts); } // a question about the memory keeps its own buttons
    if (skill) body.append(skill.box);
    if (m.conflict_id) body.append(deps.el("p", "warn-text", "정정 또는 충돌 검토가 대기 중이에요. 기존 기억이 계속 전달될 수 있으니 먼저 확인해 주세요."));
    const why = deps.section("어디서 왔나요");
    const quoteBox = deps.el("div", "quote");
    quoteBox.append(deps.el("div", "", "근거를 불러오는 중…"));
    why.append(quoteBox);
    body.append(why);
    // 자세히: when it is used, where it applies, its dates, scores and past versions. Folded, so the memory itself reads first.
    const rest = deps.el("details", "d-fold");
    rest.append(deps.el("summary", "", "자세히"));
    body.append(rest);
    const labels = labelLine(memoryLabels(m, { maintenance: deps.state.data?.maintenance, scope: deps.state.scope }), deps);
    if (labels) rest.append(labels);
    const use = deps.section("언제 쓰이나요", u?.last ? `마지막 ${deps.ago(u.last)}` : "");
    const uses = s && deps.memUse() ? `${s.injected}번 전달 · 답에 보임 ${s.used}번` : u ? `${u.label7}번 참고 · 30일 ${u.d30}번` : "불러오는 중…";
    use.append(deps.facts([
      // Preferences and work rules open a conversation, but only as many as there is room for (inject.js shows which).
      ["들어가는 때", deps.standing(m) ? "대화를 시작할 때. 자리가 모자라면 질문과 관련 있을 때" : "질문과 관련 있을 때만"],
      ["쓰는 곳", whose || "모든 에이전트 · 내 기억"],
      [`최근 ${deps.memUse()?.days || 7}일`, uses],
      ["저장 방식", deps.savedHow(m)],
      ...(deps.savedFromDetail?.(m) ? [["저장한 곳", deps.savedFromDetail(m)]] : []) // the agent or app it came from (server saved_from)
    ]));
    if (u) use.append(deps.el("p", "meta", deps.standing(m) ? "질문에 자료로 들어간 횟수예요. 대화를 시작할 때 들어간 것은 세지 않아요." : "질문에 자료로 들어간 횟수예요. 최근 30일만 세요."));
    rest.append(use, ...memoryEditSections(m, deps)); // 쓰는 범위 · 태그: a person's own edits, next to where it is used
    const management = deps.section("기억 관리");
    const approval = window.ArkismMemoryManagement.approval(m);
    const removed = window.ArkismDeleteReason.describe(m);
    if (removed) management.append(deps.el("p", "warn-text", `${removed} · ${deps.shortDate(m.removal.at)}`));
    const more = management;
    more.append(deps.facts([["확인 기록", [approval.label, approval.at && deps.shortDate(approval.at)].filter(Boolean).join(" · ")]]), deps.el("p", "meta", approval.detail));
    more.append(deps.facts([["다음 재검토", m.review_due_at ? deps.shortDate(m.review_due_at) : "예정일 없음"], ["사용 종료", m.expires_at ? deps.shortDate(m.expires_at) : "만료일 없음"]]));
    more.append(deps.el("p", "meta", "재검토 예정일을 정하면 그날까지는 다시 묻지 않고, 자동으로 보관하지도 않아요."));
    const originalStatus = deps.el("p", "meta", "원본 보관 상태는 별도로 확인할 수 있어요.");
    more.append(originalStatus, deps.button("원본 보관 확인", "ghost small", null, async event => {
      const trigger = event.currentTarget; trigger.disabled = true;
      try {
        const result = await deps.request(`/v1/memories/${encodeURIComponent(m.id)}/management-status?${deps.query()}`);
        originalStatus.textContent = `원본 보관 중 ${result.originals_available}개 · 만료 ${result.originals_expired}개 · 확인 불가 ${result.originals_unknown}개${result.complete ? "" : " · 일부만 확인"}. 원본 만료와 장기 기억의 유효성은 별개예요.`;
      } catch (_) { originalStatus.textContent = "원본 상태를 확인하지 못했어요. 보관 중이라고 간주하지 않아요."; }
      finally { trigger.disabled = false; }
    }));
    if (free) {
      const field = deps.el("label", "field", "재검토 예정일");
      const date = deps.el("input"); date.type = "date"; date.setAttribute("aria-label", "재검토 예정일");
      date.addEventListener("input", () => date.setCustomValidity(""));
      if (m.review_due_at) date.value = localDay(m.review_due_at);
      field.append(date); more.append(field);
      more.append(deps.button("예정일 저장", "small", null, () => {
        const when = new Date(`${date.value}T23:59:59`);
        if (!date.value || !Number.isFinite(when.getTime()) || when.getTime() <= Date.now()) { date.setCustomValidity("앞으로의 날짜를 선택해 주세요."); date.reportValidity(); return; }
        date.setCustomValidity(""); void saveDue(m, when.toISOString(), DUE_SAVED);
      }));
      if (m.review_due_at) more.append(deps.button("예정일 해제", "ghost small", null, () => saveDue(m, null, DUE_SAVED)));
    }
    more.append(...deps.privacy.memorySections(m)); // 만료일 · 개인정보 지우기
    rest.append(management);
    window.ArkismMemoryEvaluation.mount({ container: rest, record: m, scope: { ...recordScope(deps.state.scope, m) },
      onFix: m.status === "active" && can.propose ? () => openMemoryFix(m) : undefined,
      request: deps.request, el: deps.el, section: deps.section, facts: deps.facts });
    // 변경 이력 (design 198:630): a vertical date briefing (memoryTimeline.mjs) the lineage walk fills once it answers;
    // a memory that never changed has none. A correction waiting on this memory sits on top.
    const pending = m.conflict_id ? [...(deps.state.data?.conflicted || []), ...(deps.state.data?.candidates || [])].find((c) => c.conflict_id === m.conflict_id) || null : null;
    const histRow = deps.el("div", "d-history-row");
    // 이전으로 되돌리기 saves an opened older version's sentence again the same way 고치기 does
    const revert = m.status === "active" && can.propose ? (r, b) => revertMemory(m, r.text, b) : null;
    const drawHistory = (lineage) => {
      const rows = timelineEntries(m, lineage, pending);
      histRow.replaceChildren(...(rows.filter((r) => r.kind !== "conflict").length > 1 ? [deps.section("변경 이력"), timelineView(rows, deps, { revert })] : []));
    };
    drawHistory(null);
    rest.append(histRow, ...[deps.renderMemoryContext(m), deps.renderModelGeneration(m)].filter(Boolean));
    const g = deps.generation;
    const [sources, lineage, told] = await Promise.all([
      deps.request(`/v1/memories/${encodeURIComponent(m.id)}/sources?${deps.query()}`).catch(() => null),
      deps.request(`/v1/memories/${encodeURIComponent(m.id)}/lineage?${deps.query()}`).catch(() => null),
      deps.conversations?.read(m.id)
    ]);
    if (g !== deps.generation || deps.state.selected !== m.id) return;
    const kept = told ? deps.el("div", "cv-kept") : quoteBox;
    if (told) quoteBox.replaceChildren(deps.conversations.lines(told, { page: body, back: "돌아가기" }), kept);
    deps.originals.sourceDetails(kept, m, sources, undefined, !!told);
    // 원인과 결과: approved causal links (a server without them simply sends none).
    const CAUSE = { caused_by: "이 기억의 원인", causes: "이 기억 때문에 생긴 일" };
    const causal = (lineage?.links || []).filter((l) => CAUSE[l.relation] && l.record?.text);
    if (causal.length) {
      const sec = deps.section("원인과 결과", `${causal.length}개`), ul = deps.el("ul", "plain history");
      for (const l of causal) { const li = deps.el("li"); li.append(deps.el("strong", "", CAUSE[l.relation]), " ", deps.raw(deps.el("span", "", `“${l.record.text}”`))); ul.append(li); }
      sec.append(ul); rest.insertBefore(sec, histRow);
    }
    drawHistory(lineage);
  }

  // What a person writes or fixes here is their own decision: the candidate it became, or the waiting one that
  // already said the same, is approved at once as the same person, so it never waits in a review list. A correction
  // is held against the memory it corrects, so its approval must also replace that memory. A refused approval leaves it waiting.
  async function approveOwnCandidate(item, replaced) {
    if (!["candidate", "merged"].includes(item.status) || !item.candidate_id) return item;
    try {
      const id = encodeURIComponent(item.candidate_id);
      const c = await deps.request(`/v1/memory_candidates/${id}?${deps.query(recordScope(deps.state.scope, replaced))}`); // a correction waits where its memory is
      if (item.status === "merged" && !["candidate", "conflicted"].includes(c.status)) return item;
      if (c.conflict_id && !replaced) return item; // it differs from another memory: that choice is still open
      if (c.conflict_id) await deps.reviewConflict(c, "new", { against: replaced.id });
      else await deps.request(`/v1/memory_candidates/${id}/review`, { method: "POST", body: JSON.stringify({ scope: deps.state.scope, expected_revision: c.revision, action: "approve" }) });
      return { ...item, status: "approved", memory_id: item.candidate_id };
    } catch (error) { return { ...item, status: "candidate", error }; }
  }

  async function finishMemoryCapture(captured, replaced, savedMessage) {
    const item = await approveOwnCandidate(captured, replaced);
    if (["accepted", "approved"].includes(item.status) || item.memory_id) {
      deps.notice(savedMessage);
    } else if (item.status === "merged") {
      deps.notice("이미 수집한 내용이에요. 기억 목록에서 상태를 확인하세요.");
    } else if (item.error && item.error.message !== "access_denied") {
      deps.notice(`바로 저장하지 못했어요 (${item.error.message}). 쓴 글은 검토에 있어요. 거기서 저장해 주세요.`);
    } else {
      deps.notice("검토에 올렸어요. 거기서 저장해야 반영돼요.");
    }
    deps.state.selected = null;
    await deps.reloadMemories();
  }

  // The server takes no second correction while one waits on the memory, so the waiting choice comes first.
  function waitingFirst(m) {
    if (!m?.conflict_id) return false;
    document.querySelectorAll("dialog[open]").forEach((d) => d.close()); // 기억 지도 opens 고치기 over itself
    const { conflicted, candidates, pairs } = deps.state.data;
    deps.go("todo", "conflict", [...conflicted, ...candidates].find((c) => c.conflict_id === m.conflict_id) || pairs.find((t) => t.p.id === m.conflict_id)?.p.id);
    deps.notice("이 기억에는 먼저 정할 내용이 있어요. 어느 쪽이 맞는지 고른 뒤에 고칠 수 있어요.");
    return true;
  }

  async function revertMemory(m, text, trigger) {
    if (waitingFirst(m)) return;
    if (!await ask(`이전 내용으로 되돌릴까요?\n\n지금: “${m.text}”\n이전: “${text}”\n\n지금 내용은 변경 이력에 남아요.`)) return;
    trigger.disabled = true;
    try {
      const item = await captureMemory(text, m.kind, m, "Arkism 앱에서 사용자가 이전 내용으로 되돌림");
      await finishMemoryCapture(item, m, "이전 내용으로 되돌렸어요.");
    } catch (e) { deps.notice(captureFailure(e, `되돌리지 못했어요 (${e.message}).`)); trigger.disabled = false; }
  }

  // 고치기 on a review card: true once the new sentence is saved, or waits for a person.
  async function fixMemory(m, text) {
    if (text === m.text) { deps.notice("바뀐 내용이 없었어요"); return false; }
    if (waitingFirst(m)) return false;
    try { await finishMemoryCapture(await captureMemory(text, m.kind, m), m, FIXED); return true; }
    catch (e) { deps.notice(captureFailure(e, `저장하지 못했어요 (${e.message}).`)); return false; }
  }

  // 지우기: the reason picker opens inside host; the memory leaves recall and stays in history with the reason.
  // The reason is optional here; 되돌리기 on the notice and 기억 › 지운 기억 bring it back.
  function forgetMemory(m, host, opts = {}) {
    if (host.querySelector?.(".del-reason")) return;
    host.append(window.ArkismDeleteReason.picker({ optional: true, ...opts, onConfirm: async (why) => {
      try {
        const gone = await window.ArkismDeleteReason.removeMemory(deps.request, deps.state.scope, m, why);
        deps.notice("지웠어요. 「지운 기억」에서 언제든 되살릴 수 있어요.", ["되돌리기", () => deps.restore({ ...m, revision: gone?.revision ?? m.revision + 1 })]);
        deps.state.selected = null;
        await deps.reloadMemories();
      } catch (e) { deps.failNotice(e, "이 계정은 기억을 지울 수 없어요.", `지우지 못했어요 (${e.message}).`); return { error: `지우지 못했어요 (${globalThis.ArkismFailure.words(e)}).` }; }
    } }));
  }

  const FIXED = "고쳤어요. 옛 기억은 바뀐 이력에 남아요.";
  const KINDS = ["user", "procedural", "decision", "lesson", "semantic", "episodic"]; // what a person can save (capture.go captureKinds)
  const TEXT_MAX = 4000; // characters of one captured memory (capture.go maxClaimText)
  // Why the server did not take a memory, for the reasons a person can act on.
  const REFUSED = { secret_detected: "비밀값이 들어 있어요", private_content: "<private> 표시가 들어 있어요" };
  // Two refusals a person can do something about get their own sentence.
  function captureFailure(e, other) {
    if (e.message === "text_too_long") return `글이 너무 길어요. 지금 ${e.length.toLocaleString()}자인데 ${TEXT_MAX.toLocaleString()}자까지 저장할 수 있어요.`;
    if (e.message !== "candidate_daily_limit") return other;
    const reset = new Date(Math.ceil(Date.now() / 864e5) * 864e5); // the count starts again at 00:00 UTC
    return `오늘 받을 수 있는 새 기억 수를 다 썼어요. ${reset.toLocaleTimeString(globalThis.ArkismI18n?.locale() || "ko-KR", { hour: "numeric", minute: "2-digit" })}부터 다시 저장할 수 있어요.`;
  }

  // 직접 추가·고치기 go through the same path as a sentence the user said in a chat (explicit_remember):
  // the server applies its own rules, and a fix names the memory it replaces.
  async function captureMemory(text, kind, replaces, why) {
    const length = [...text].length;
    if (length > TEXT_MAX) throw Object.assign(new Error("text_too_long"), { length });
    const claim = { subject: "general", text, kind, basis: "explicit_user", reason: why || (replaces ? "Arkism 앱에서 사용자가 고침" : "Arkism 앱에서 사용자가 직접 추가") };
    if (replaces) claim.supersedes = { collection: "memories", id: replaces.id, revision: replaces.revision };
    const ev = { id: `desktop:${Date.now().toString(36)}:${crypto.randomUUID().slice(0, 8)}`, type: replaces ? "user_corrected_fact" : "explicit_remember",
      origin_product: "arkism_desktop", occurred_at: new Date().toISOString() };
    const r = await deps.request("/v1/capture", { method: "POST", body: JSON.stringify({ scope: recordScope(deps.state.scope, replaces), generator: { model: "user", prompt_version: "desktop-v1", pipeline_version: "arkism-desktop" }, claims: [claim], event: ev }) });
    const item = (r.items || [])[0] || {};
    if (item.status === "rejected") throw new Error(REFUSED[item.reason] || item.detail || item.reason || "저장 거절");
    return item;
  }

  function openMemoryAdd() { openMemoryFix(null); }

  // 고치기 (m) or 직접 추가 (no m). saved: after it was saved and the lists are read again.
  function openMemoryFix(m, saved) {
    if (waitingFirst(m)) return;
    const dlg = deps.el("dialog", "crew-dialog");
    const form = deps.el("form");
    form.method = "dialog";
    const head = deps.el("div", "dialog-head");
    const t = deps.el("div", "");
    t.append(deps.el("h2", "", m ? "기억 고치기" : "기억 직접 추가"), deps.el("p", "", !deps.state.caps?.actions?.review_decide ? "검토에 올라가요. 사람이 저장해야 기억이 돼요."
      : m ? "고친 문장이 바로 새 기억이 돼요. 옛 기억은 바뀐 이력에 남아요." : "바로 저장돼요. 모든 에이전트가 자료로 써요."));
    head.append(t);
    const ta = deps.el("textarea");
    ta.rows = 4;
    ta.value = m?.text || "";
    ta.placeholder = "보고는 결론부터 짧게 쓴다.";
    ta.addEventListener("input", () => ta.setCustomValidity(""));
    const f = deps.el("label", "field", "기억");
    f.append(ta);
    const kind = deps.el("select");
    for (const k of new Set([...KINDS, m?.kind || "procedural"])) { const o = deps.el("option", "", deps.kindLabel(k)); o.value = k; o.selected = k === (m?.kind || "procedural"); kind.append(o); }
    kind.disabled = !!m;
    const kf = deps.el("label", "field", "종류");
    kf.append(kind);
    const body = deps.el("div", "dialog-body");
    body.append(f, kf);
    const foot = deps.el("div", "dialog-foot");
    const cancel = deps.button("취소", "ghost");
    cancel.type = "submit";
    cancel.value = "cancel";
    const ok = deps.button("저장", "primary");
    ok.type = "submit";
    ok.value = "ok";
    if (!m && deps.openImport) body.append(deps.button("글·파일 가져오기", "ghost small", null, () => { dlg.close(); deps.openImport(); })); // a long text or a file makes candidates instead
    foot.append(cancel, ok);
    form.append(head, body, foot);
    form.addEventListener("submit", async (e) => {
      const text = ta.value.trim();
      if (e.submitter?.value !== "ok" || text && text === m?.text) return; // closes: 취소, or nothing was changed
      e.preventDefault();
      if (!text) { ta.setCustomValidity("기억할 내용을 적어 주세요."); ta.reportValidity(); return; }
      ok.disabled = true;
      try {
        const item = await captureMemory(text, m?.kind || kind.value, m);
        dlg.close();
        await finishMemoryCapture(item, m, m ? FIXED : "저장했어요.");
        saved?.();
      } catch (error_) { deps.notice(captureFailure(error_, `저장하지 못했어요 (${error_.message}).`)); ok.disabled = false; }
    });
    dlg.append(form);
    // Esc and a click outside keep what was typed until the person says to drop it
    dlg.addEventListener("cancel", (e) => {
      if (!ta.value.trim() || ta.value.trim() === m?.text) return;
      e.preventDefault();
      void ask("저장하지 않은 변경이 있어요. 버리고 닫을까요?").then((yes) => { if (yes) dlg.close(); });
    });
    dlg.addEventListener("close", () => dlg.remove());
    document.body.append(dlg);
    dlg.showModal();
  }

  return {
    openMemoryFix, revertMemory, fixMemory,
    get memoryDetail() { return memoryDetail; },
    get openMemoryAdd() { return openMemoryAdd; }
  };
}
