import { timelineEntries, timelineView } from "./memoryTimeline.mjs";
import { memoryLabels, labelLine } from "./memoryLabels.mjs";
import { memoryEditSections } from "./memoryEdits.mjs";
// Owns memory details and capture. Dependencies are explicit live ports, never a global scope.
export function createMemoryDetail(deps) {

  async function memoryDetail(m) {
    const body = deps.detailShell("기억");
    const u = deps.usageOf(m.id), s = deps.memStat(m.id);
    deps.detailHead(body, deps.kindLabel(m.kind), m.text, `${deps.originOf(m)} · ${deps.shortDate(m.created_at)} 저장 · ${deps.memRepo(m) ? `${deps.memRepo(m).split("/").pop()} 저장소에서만` : "모든 에이전트"}`);
    const fix = () => deps.button("고치기", "small", null, () => openMemoryFix(m));
    const ended = m.status === "expired" || m.status === "active" && Date.parse(m.expires_at || "") <= Date.now();
    if (m.status === "rejected" || m.status === "archived" || ended) {
      body.append(deps.actionCard(ended ? "정해 둔 기한이 지난 기억이에요. 에이전트는 쓰지 않아요. 되살리면 기한 없이 다시 써요."
        : m.status === "archived" ? "오래 쓰지 않아 자동으로 보관한 기억이에요. 에이전트는 쓰지 않아요. 되살리면 다시 써요." : "지운 기억이에요. 에이전트는 쓰지 않아요. 되살리면 지우기 전처럼 다시 써요.",
        ...(deps.state.caps?.actions?.review_decide ? [deps.button("되살리기", "primary small", null, (e) => deps.restore(m, e.currentTarget))] : [])));
    } else if (deps.overlapReview(m)) {
      body.append(deps.actionCard(`최근 ${deps.memUse().days}일 동안 에이전트에게 ${s.injected}번 건넸는데 답변에 이 문구가 보인 적이 없어요. 말없이 따른 경우는 셀 수 없어서 실제로 쓰였는지는 몰라요. 아직 맞는 내용인가요?`,
        deps.button("맞아요, 유지", "primary small", null, () => {
          try { localStorage.setItem(deps.KEEP_KEY, JSON.stringify([...deps.keptMemories(), m.id])); } catch (_) { /* private window */ }
          deps.notice("유지할게요. 이 기억은 다시 묻지 않아요.");
          deps.render(false);
          deps.renderDetail();
        }), fix(), deps.button("잊기", "ghost small", null, (e) => forgetMemory(m, e?.currentTarget?.parentElement || body, { title: "왜 잊나요?", confirmLabel: "잊기", reason: "unused" }))));
    } else if (deps.reviewOverdue(m)) body.append(deps.actionCard("재검토 예정일이 지났어요. 내용이 아직 맞는지 직접 확인해 주세요."));
    else if (deps.idle(m)) body.append(deps.actionCard("최근 30일 동안 검색으로 전달된 기록이 없어요. 실제 활용 여부와 내용의 필요성은 따로 확인해 주세요.", ...(deps.state.caps?.actions?.propose ? [fix()] : []), deps.button("잊기", "ghost small", null, (e) => forgetMemory(m, e?.currentTarget?.parentElement || body, { title: "왜 잊나요?", confirmLabel: "잊기", reason: "unused" }))));
    else if (m.status === "active" && (deps.state.caps?.actions?.propose || deps.state.caps?.actions?.review_decide)) {
      // 고치기 · 지우기 sit at the top; dates, checks and scores are under 자세히.
      const top = deps.el("div", ""), acts = deps.el("div", "d-buttons");
      if (deps.state.caps?.actions?.propose) acts.append(deps.button("고치기", "small", "pencil-simple", () => openMemoryFix(m)));
      if (deps.state.caps?.actions?.review_decide && !m.conflict_id) acts.append(deps.button("지우기", "ghost small danger", null, () => forgetMemory(m, top)));
      top.append(acts); body.append(top);
    }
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
    const labels = labelLine(memoryLabels(m, { maintenance: deps.state.data?.maintenance }), deps);
    if (labels) rest.append(labels);
    const use = deps.section("언제 쓰이나요", u?.last ? `마지막 ${deps.ago(u.last)}` : "");
    const uses = deps.standing(m) ? "대화를 시작할 때마다 들어가서 따로 세지 않아요"
      : s && deps.memUse() ? `${s.injected}번 전달 · 답에 보임 ${s.used}번` : u ? `${u.label7}번 참고 · 30일 ${u.d30}번` : "불러오는 중…";
    use.append(deps.facts([
      ["들어가는 때", deps.standing(m) ? "대화를 시작할 때마다" : "질문과 관련 있을 때만"],
      ["쓰는 곳", m.scope?.agent_id ? `에이전트 ${m.scope.agent_id}` : "모든 에이전트 · 내 기억"],
      [deps.standing(m) ? "횟수" : `최근 ${deps.memUse()?.days || 7}일`, uses],
      ["저장 방식", deps.savedHow(m)],
      ...(deps.savedFromDetail?.(m) ? [["저장한 곳", deps.savedFromDetail(m)]] : []) // the agent or app it came from (server saved_from)
    ]));
    if (!deps.standing(m) && u) use.append(deps.el("p", "meta", "질문에 자료로 들어간 횟수예요. 최근 30일만 세요."));
    rest.append(use, ...memoryEditSections(m, deps)); // 쓰는 범위 · 태그: a person's own edits, next to where it is used
    const management = deps.section("기억 관리");
    const approval = window.ArkismMemoryManagement.approval(m);
    const removed = window.ArkismDeleteReason.describe(m);
    if (removed) management.append(deps.el("p", "warn-text", `${removed} · ${deps.shortDate(m.removal.at)}`));
    const more = management;
    more.append(deps.facts([["확인 기록", [approval.label, approval.at && deps.shortDate(approval.at)].filter(Boolean).join(" · ")]]), deps.el("p", "meta", approval.detail));
    more.append(deps.facts([["다음 재검토", m.review_due_at ? deps.shortDate(m.review_due_at) : "예정일 없음"], ["사용 종료", m.expires_at ? deps.shortDate(m.expires_at) : "만료일 없음"]]));
    more.append(deps.el("p", "meta", "재검토 예정일은 삭제·자동 승인·보관 연장과 별개예요."));
    const originalStatus = deps.el("p", "meta", "원본 보관 상태는 별도로 확인할 수 있어요.");
    more.append(originalStatus, deps.button("원본 보관 확인", "ghost small", null, async event => {
      const trigger = event.currentTarget; trigger.disabled = true;
      try {
        const result = await deps.request(`/v1/memories/${encodeURIComponent(m.id)}/management-status?${deps.query()}`);
        originalStatus.textContent = `원본 보관 중 ${result.originals_available}개 · 만료 ${result.originals_expired}개 · 확인 불가 ${result.originals_unknown}개${result.complete ? "" : " · 일부만 확인"}. 원본 만료와 장기 기억의 유효성은 별개예요.`;
      } catch (_) { originalStatus.textContent = "원본 상태를 확인하지 못했어요. 보관 중이라고 간주하지 않아요."; }
      finally { trigger.disabled = false; }
    }));
    if (deps.state.caps?.actions?.review_decide && !m.conflict_id) {
      const field = deps.el("label", "field", "재검토 예정일");
      const date = deps.el("input"); date.type = "date"; date.setAttribute("aria-label", "재검토 예정일");
      date.addEventListener("input", () => date.setCustomValidity(""));
      if (m.review_due_at) date.value = m.review_due_at.slice(0, 10);
      field.append(date); more.append(field);
      const saveDue = value => deps.reviewOnce(`due:${m.id}`, async () => {
        try {
          await deps.request(`/v1/memories/${encodeURIComponent(m.id)}/review-due`, { method: "POST", body: JSON.stringify({ scope: deps.state.scope, expected_revision: m.revision, review_due_at: value }) });
          deps.notice("재검토 예정일을 변경했어요."); await deps.reloadMemories();
        } catch (error) { deps.notice(`변경하지 못했어요 (${error.message}).`); }
      });
      more.append(deps.button("예정일 저장", "small", null, () => {
        const when = new Date(`${date.value}T23:59:59`);
        if (!date.value || !Number.isFinite(when.getTime()) || when.getTime() <= Date.now()) { date.setCustomValidity("앞으로의 날짜를 선택해 주세요."); date.reportValidity(); return; }
        date.setCustomValidity(""); void saveDue(when.toISOString());
      }));
      if (m.review_due_at) more.append(deps.button("예정일 해제", "ghost small", null, () => saveDue(null)));
    }
    more.append(...deps.privacy.memorySections(m)); // 만료일 · 개인정보 지우기
    rest.append(management);
    window.ArkismMemoryEvaluation.mount({ container: rest, record: m, scope: { ...deps.state.scope },
      onFix: m.status === "active" && deps.state.caps?.actions?.propose ? () => openMemoryFix(m) : undefined,
      request: deps.request, el: deps.el, section: deps.section, facts: deps.facts });
    // 변경 이력 (design 198:630): a vertical date briefing (memoryTimeline.mjs) the lineage walk fills once it answers;
    // a memory that never changed has none. A correction waiting on this memory sits on top.
    const pending = m.conflict_id ? [...(deps.state.data?.conflicted || []), ...(deps.state.data?.candidates || [])].find((c) => c.conflict_id === m.conflict_id) || null : null;
    const histRow = deps.el("div", "d-history-row");
    // 이전으로 되돌리기 saves an opened older version's sentence again the same way 고치기 does
    const revert = m.status === "active" && deps.state.caps?.actions?.propose ? (r, b) => revertMemory(m, r.text, b) : null;
    const drawHistory = (lineage) => {
      const rows = timelineEntries(m, lineage, pending);
      histRow.replaceChildren(...(rows.filter((r) => r.kind !== "conflict").length > 1 ? [deps.section("변경 이력"), timelineView(rows, deps, { revert })] : []));
    };
    drawHistory(null);
    rest.append(histRow, ...[deps.renderMemoryContext(m), deps.renderModelGeneration(m)].filter(Boolean));
    const g = deps.generation;
    const [sources, lineage] = await Promise.all([
      deps.request(`/v1/memories/${encodeURIComponent(m.id)}/sources?${deps.query()}`).catch(() => null),
      deps.request(`/v1/memories/${encodeURIComponent(m.id)}/lineage?${deps.query()}`).catch(() => null)
    ]);
    if (g !== deps.generation || deps.state.selected !== m.id) return;
    deps.originals.sourceDetails(quoteBox, m, sources);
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
      const c = await deps.request(`/v1/memory_candidates/${id}?${deps.query()}`);
      if (item.status === "merged" && !["candidate", "conflicted"].includes(c.status)) return item;
      if (c.conflict_id && !replaced) return item; // it differs from another memory: that choice is still open
      if (c.conflict_id) await deps.reviewConflict(c, "new", { against: replaced.id });
      else await deps.request(`/v1/memory_candidates/${id}/review`, { method: "POST", body: JSON.stringify({ scope: deps.state.scope, expected_revision: c.revision, action: "approve" }) });
      return { ...item, status: "approved", memory_id: item.candidate_id };
    } catch (error) { return { ...item, status: "candidate", error }; }
  }

  async function finishMemoryCapture(captured, replaced, savedMessage, pendingMessage) {
    const item = await approveOwnCandidate(captured, replaced);
    if (["accepted", "approved"].includes(item.status) || item.memory_id) {
      deps.notice(savedMessage);
    } else if (item.status === "merged") {
      deps.notice("이미 수집한 내용이에요. 기억 목록에서 상태를 확인하세요.");
    } else if (item.error && item.error.message !== "access_denied") {
      deps.notice(`바로 저장하지 못했어요 (${item.error.message}). 쓴 글은 기억 › 확인해 주세요에 있어요. 거기서 저장해 주세요.`);
    } else {
      deps.notice(pendingMessage);
    }
    deps.state.selected = null;
    await deps.reloadMemories();
  }

  // The server takes no second correction while one waits on the memory, so the waiting choice comes first.
  function waitingFirst(m) {
    if (!m?.conflict_id) return false;
    document.querySelectorAll("dialog[open]").forEach((d) => d.close()); // 기억 지도 opens 고치기 over itself
    deps.go("memories", "conflicted");
    const waiting = deps.state.data.conflicted.find((c) => c.conflict_id === m.conflict_id);
    if (waiting) { deps.state.selected = waiting.id; deps.render(); deps.openDetail(); }
    deps.notice("이 기억에는 먼저 정할 내용이 있어요. 어느 쪽이 맞는지 고른 뒤에 고칠 수 있어요.");
    return true;
  }

  async function revertMemory(m, text, trigger) {
    if (waitingFirst(m)) return;
    if (!await ask(`이전 내용으로 되돌릴까요?\n\n지금: “${m.text}”\n이전: “${text}”\n\n지금 내용은 변경 이력에 남아요.`)) return;
    trigger.disabled = true;
    try {
      const item = await captureMemory(text, m.kind, m, "Arkism 앱에서 사용자가 이전 내용으로 되돌림");
      await finishMemoryCapture(item, m, "이전 내용으로 되돌렸어요.", "검토 대기에 들어갔어요. 기억 › 확인해 주세요에서 저장하면 되돌려져요.");
    } catch (e) { deps.notice(captureFailure(e, `되돌리지 못했어요 (${e.message}).`)); trigger.disabled = false; }
  }

  // 잊기 / 지우기: the reason picker opens inside host; the memory leaves recall and stays in history with the reason.
  // The reason is optional here; 되돌리기 on the notice and 기억 › 지운 기억 bring it back.
  function forgetMemory(m, host, opts = {}) {
    if (host.querySelector?.(".del-reason")) return;
    host.append(window.ArkismDeleteReason.picker({ optional: true, ...opts, onConfirm: async (why) => {
      try {
        const gone = await window.ArkismDeleteReason.removeMemory(deps.request, deps.state.scope, m, why);
        deps.notice("지웠어요. 「지운 기억」에서 언제든 되살릴 수 있어요.", ["되돌리기", () => deps.restore({ ...m, revision: gone?.revision ?? m.revision + 1 })]);
        deps.state.selected = null;
        await deps.reloadMemories();
      } catch (e) { deps.failNotice(e, "이 계정은 기억을 지울 수 없어요.", `지우지 못했어요 (${e.message}).`); return { error: `지우지 못했어요: ${e.message}` }; }
    } }));
  }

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
    const r = await deps.request("/v1/capture", { method: "POST", body: JSON.stringify({ scope: deps.state.scope, generator: { model: "user", prompt_version: "desktop-v1", pipeline_version: "arkism-desktop" }, claims: [claim], event: ev }) });
    const item = (r.items || [])[0] || {};
    if (item.status === "rejected") throw new Error(REFUSED[item.reason] || item.detail || item.reason || "저장 거절");
    return item;
  }

  function openMemoryAdd() { openMemoryFix(null); }

  // 고쳐서 저장: the corrected sentence is saved as the user's own, and the candidate is set aside with that reason.
  async function openCandidateFix(c, typed) {
    const text = typed ?? await askText("고친 문장을 쓰세요. 내가 직접 말한 기억으로 저장돼요.", c.text);
    if (!text?.trim() || text.trim() === c.text) return;
    void (async () => {
      try {  // edit_approve keeps the candidate's sources and kind
        await deps.request(`/v1/memory_candidates/${encodeURIComponent(c.id)}/review`, {
          method: "POST", body: JSON.stringify({ scope: deps.state.scope, expected_revision: c.revision, action: "edit_approve", content: text.trim() })
        });
        deps.notice("고쳐서 저장했어요.");
        deps.state.selected = null;
        await deps.reloadMemories();
      } catch (e) { deps.notice(`저장하지 못했어요 (${e.message}).`); }
    })();
  }

  // 고치기 (m) or 직접 추가 (no m). saved: after it was saved and the lists are read again.
  function openMemoryFix(m, saved) {
    if (waitingFirst(m)) return;
    const dlg = deps.el("dialog", "crew-dialog");
    const form = deps.el("form");
    form.method = "dialog";
    const head = deps.el("div", "dialog-head");
    const t = deps.el("div", "");
    t.append(deps.el("h2", "", m ? "기억 고치기" : "기억 직접 추가"), deps.el("p", "", m ? "고친 문장이 바로 새 기억이 돼요. 옛 기억은 바뀐 이력에 남아요." : "바로 저장돼요. 모든 에이전트가 자료로 써요."));
    head.append(t);
    const ta = deps.el("textarea");
    ta.rows = 4;
    ta.value = m?.text || "";
    ta.placeholder = "보고는 결론부터 짧게 쓴다.";
    const f = deps.el("label", "field", "기억");
    f.append(ta);
    const kind = deps.el("select");
    for (const [k, l] of [["user", "선호"], ["procedural", "작업 규칙"], ["decision", "결정"], ["lesson", "교훈"]]) { const o = deps.el("option", "", l); o.value = k; o.selected = k === (m?.kind || "procedural"); kind.append(o); }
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
      if (e.submitter?.value !== "ok" || !ta.value.trim() || ta.value.trim() === m?.text) return;
      e.preventDefault();
      ok.disabled = true;
      try {
        const item = await captureMemory(ta.value.trim(), m?.kind || kind.value, m);
        dlg.close();
        await finishMemoryCapture(item, m, m ? "고쳤어요. 옛 기억은 바뀐 이력에 남아요." : "저장했어요.",
          "검토 대기에 들어갔어요. 기억 › 확인해 주세요에서 승인하면 저장돼요.");
        saved?.();
      } catch (error_) { deps.notice(captureFailure(error_, `저장하지 못했어요 (${error_.message}).`)); ok.disabled = false; }
    });
    dlg.append(form);
    dlg.addEventListener("close", () => dlg.remove());
    document.body.append(dlg);
    dlg.showModal();
  }

  // Figma 198:716 (새 후보) · 198:1748 (헷갈림): kind · title · meta → action card → 어디서 왔나요 → 자동 저장 규칙.
  async function candidateDetail(c) {
    const body = deps.detailShell("새 기억 확인");
    const contextPanel = deps.renderMemoryContext(c);
    if (contextPanel) body.append(contextPanel);
    const modelPanel = deps.renderModelGeneration(c);
    if (modelPanel) body.append(modelPanel);
    const [why] = deps.waitReason(c);
    const originalEvidence = deps.section("원문 확인");
    originalEvidence.append(deps.el("p", "meta", "AI가 쓴 이유와 실제 대화는 다를 수 있어요. 저장하기 전에 원문을 확인해 보세요."));
    const sourceBox = deps.el("div", ""); originalEvidence.append(sourceBox);
    const readSources = deps.button("원문 보기", "small d-wide", null, async event => {
      const trigger = event.currentTarget; trigger.disabled = true;
      try {
        const response = await deps.request(`/v1/memory_candidates/${encodeURIComponent(c.id)}/sources?${deps.query()}`);
        if (sourceBox.isConnected && deps.state.selected === c.id) deps.originals.sourceDetails(sourceBox, c, response);
      } catch (_) { sourceBox.replaceChildren(deps.el("p", "meta", "원문 근거를 확인하지 못했어요. 확인된 내용으로 간주하지 않아요.")); }
      finally { trigger.disabled = false; }
    });
    originalEvidence.append(readSources); // placed under the decision, never above the title
    const rules = deps.el("details", "d-rules");
    rules.append(deps.el("summary", "", "기억 검토 규칙 보기"), deps.facts([["검토 대기", "새로 수집한 모든 기억"], ["AI 역할", "위험도 분류와 근거 정리"], ["사람 결정", "승인·고쳐서 승인·거절"]]));
    const reasonSection = () => {
      if (!c.summary) return null;
      const s = deps.section("AI가 제안한 이유");
      const q = deps.el("div", "quote");
      q.append(deps.raw(deps.el("div", "", c.summary)), deps.el("footer", "", deps.withAgent(c)));
      s.append(q);
      return s;
    };
    const keywords = (c.keywords || []).filter((term, index) => !(index === 0 && term === "memory" && c.tags?.includes("capture")));
    const searchTerms = keywords.length ? deps.el("p", "meta", `검색어 · ${keywords.join(" · ")}`) : null;
    const instructionLike = (c.tags || []).includes("review:instruction_like");
    const canDecide = !!deps.state.caps?.actions?.review_decide;
    if (c.conflict_id) {
      // 헷갈림: 지금 기억 → 새로 들어온 내용 → 이유 → 고르기.
      const correction = deps.isCorrection(c);
      if (correction) deps.detailHead(body, `${deps.kindLabel(c.kind)} · 정정 대기`, deps.tr("기존 기억을 고친 내용이 들어왔어요"), "고를 때까지 에이전트는 지금 기억을 그대로 써요.");
      else deps.detailHead(body, `${deps.kindLabel(c.kind)} · 내용이 달라요`, deps.tr("기존 기억과 내용이 달라요"), "어느 쪽이 맞나요?");
      if (instructionLike) body.append(deps.actionCard("AI에게 명령하는 문장처럼 보여요. 붙여 넣은 글이나 웹 문서에서 섞여 들어온 문장일 수 있어요."));
      const cmp = deps.section("지금 기억");
      const oldBox = deps.el("div", correction ? "quote diff-del" : "quote");
      oldBox.append(deps.el("div", "meta", "불러오는 중…"));
      cmp.append(oldBox);
      const fresh = deps.section(correction ? "고친 내용" : "새로 들어온 내용");
      const newBox = deps.el("div", correction ? "quote diff-add" : "quote");
      const foot = deps.el("footer", "");
      foot.append(`${deps.ago(c.created_at)} · ${deps.withAgent(c)}`);
      newBox.append(deps.raw(deps.el("div", "", `“${c.text}”`)), foot);
      fresh.append(newBox);
      const parts = [cmp, fresh];
      if (searchTerms) parts.push(searchTerms);
      if (c.summary) parts.push(deps.raw(deps.el("p", "meta", c.summary)));
      if (canDecide) {
        const act = deps.el("div", "d-choices");
        // each choice says what happens to the two memories, right under it
        const choice = (btn, result) => { const w = deps.el("div", "d-choice"); w.append(btn, deps.el("small", "meta", result)); return w; };
        act.append(choice(deps.button("새 내용으로 바꾸기", "primary small", null, () => deps.resolveConflict(c, "new")), "지금 기억은 이력으로 가요"),
          choice(deps.button("지금 기억 유지", "small", null, () => deps.resolveConflict(c, "keep_old")), "새로 들어온 내용은 버려요"),
          correction ? choice(deps.button("둘 다 지우기", "ghost small", null, () => { if (!act.querySelector?.(".del-reason")) act.append(window.ArkismDeleteReason.picker({ title: "고친 내용과 지금 기억을 왜 지우나요?",
            onConfirm: async (why) => (await deps.resolveConflict(c, "drop", why) ? undefined : { error: "지우지 못했어요." }) })); }), "둘 다 기억하지 않아요")
            : choice(deps.button("둘 다 맞아요", "ghost small", null, () => deps.resolveConflict(c, "both")), "둘 다 기억으로 써요"));
        parts.push(act);
      }
      body.append(...parts, originalEvidence, rules);
      deps.request(`/v1/memory_relations/${encodeURIComponent(c.conflict_id)}?${deps.query()}`)
        .then((rel) => deps.request(`/v1/memories/${encodeURIComponent(rel.relations.find((r) => r.collection === "memories").id)}?${deps.query()}`))
        .then((old) => { const f = deps.el("footer", "", `${deps.shortDate(old.created_at)} 저장 · ${deps.withAgent(old)}`); oldBox.replaceChildren(deps.raw(deps.el("div", "", `“${old.text}”`)), f); })
        .catch(() => oldBox.replaceChildren(deps.el("div", "meta", "기존 기억을 불러오지 못했어요.")));
      return;
    }
    deps.detailHead(body, `${deps.kindLabel(c.kind)} · 새 기억`, c.text, `${deps.withAgent(c)}에서 뽑음 · ${deps.ago(c.created_at)}`);
    const labels = labelLine(memoryLabels(c), deps);
    if (labels) body.append(labels);
    if (searchTerms) body.append(searchTerms);
    const text = instructionLike ? "AI에게 명령하는 문장처럼 보여요. 저장하면 다른 에이전트가 이 말을 따를 수 있어요."
      : `${why ? why + ". " : ""}저장하면 이 기억을 읽을 권한이 있는 에이전트가 참고할 수 있어요.`;
    if (canDecide) {
      const ok = deps.button("그대로 저장", instructionLike ? "ghost small" : "primary small", null, () => { ok.disabled = no.disabled = true; void deps.decide(c, "approve", ""); });
      // one box (10-18): 고쳐서 저장 saves what is typed here, 버리기 keeps it as the note
      const box = deps.el("textarea", "d-review-box"); box.rows = 3; box.placeholder = "고칠 내용이나 버리는 이유를 쓰세요"; box.setAttribute("aria-label", "고쳐서 저장할 내용 또는 버리는 이유");
      const typed = () => box.value.trim();
      const fix = deps.button("고쳐서 저장", "small", null, () => { if (typed()) void openCandidateFix(c, typed()); else box.focus?.(); });
      const DR = window.ArkismDeleteReason;
      const no = deps.button("버리기", instructionLike ? "primary small" : "ghost small", null, async () => {
        if (typed()) { ok.disabled = no.disabled = true; if (!await deps.decide(c, "reject", { reason: typed() })) ok.disabled = no.disabled = false; return; }
        if (card.querySelector?.(".del-reason")) return;
        card.append(DR.picker({ title: "왜 버리나요?", confirmLabel: "버리기", onConfirm: async (why) => {
          ok.disabled = no.disabled = true;
          if (!await deps.decide(c, "reject", DR.rejectFields(why))) { ok.disabled = no.disabled = false; return { error: "버리지 못했어요." }; }
        } }));
      });
      const card = deps.actionCard(text, ...(instructionLike ? [no, fix, ok] : [ok, fix, no]));
      card.insertBefore(box, card.lastChild); // the box sits between the note and the buttons
      if (DR.maybeStale(c, [deps.state.data?.memories?.find((m) => m.id === c.classification?.dup_hint)])) card.append(DR.staleHint());
      if (instructionLike) card.setAttribute("role", "note");
      body.append(card);
    } else body.append(deps.actionCard(text));
    const r = reasonSection();
    if (r) body.append(r);
    body.append(originalEvidence, rules);
  }

  return {
    openMemoryFix, revertMemory,
    get candidateDetail() { return candidateDetail; },
    get memoryDetail() { return memoryDetail; },
    get openMemoryAdd() { return openMemoryAdd; }
  };
}
