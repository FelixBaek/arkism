// @ts-check
// 확인해 주세요 › 새 기억 확인 · 서로 다른 기억 · 정리 제안: the one place a person decides what becomes a memory.
// One list, every item in full with its buttons under it; a decision takes the card away and the next one moves up.
// Nothing here opens a window. Cards are kept by id and revision, so ticks, typed text and scroll survive a refresh.
import { memoryLabels, labelLine } from "./memoryLabels.mjs";

export const REVIEW_TABS = ["candidate", "conflicted", "proposals"];
const HOLD = 700; // ms: clicks are ignored just after cards moved, so a double click never decides the unread next one
const BATCH = 20; // POST /v1/memory_candidates/review_batch takes 1-20 items
const SORTS = [["risk", "위험도 높은 순"], ["old", "오래된 순"], ["recent", "최근 순"]];
const REACH = [["personal", "개인"], ["general", "범용"], ["project", "이 프로젝트만"]];
const VERDICT = { keep: "그대로 저장 추천", fix: "고쳐서 저장 추천", merge: "기존 기억에 합치기 추천", discard: "버리기 추천" };
const CHANGED = "이미 처리됐거나 다른 곳에서 바뀌었어요. 새로 불러왔어요.";
const FAILED_CHECK = { same_meaning: "뜻이 원문과 달라요", missing_content: "빠진 내용이 있어요", no_additions: "원문에 없는 말을 더했어요" };

export const instructionLike = (c) => (c.tags || []).includes("review:instruction_like");
const ruleLike = (c) => (c.tags || []).some((t) => t === "rule:always" || t === "rule:never");
const conflicting = (c) => !!c.conflict_id || c.status === "conflicted";

// lists: what memoryList.mjs already owns (search box, paging, stale cleanup, reload)
export function createMemoryReview(deps, lists) {
  const cards = new Map(), ticks = new Map(), drafts = new Map(), gone = new Set(), busy = new Set();
  let owner = -1, viewKey = "", until = 0, at = 0, saving = false, pinned = null, wanted = "", reloading = null, again = false, bar = null;
  const root = deps.el("div", "mr-root"), list = deps.el("div", "mr-list"), foot = deps.el("div", "mr-foot");
  root.append(list, foot);
  const { el, button } = deps;
  const DR = () => window.ArkismDeleteReason;
  const parts = () => deps.overview.review(); // overview-windows.js: conflict and proposal bodies, the source quote
  const canDecide = () => !!deps.state.caps?.actions?.review_decide;
  const stamp = (c) => `${c.id}:${c.revision ?? c.dream?.revision ?? 0}`;
  const why = (e) => globalThis.ArkismKeep.errorText(e);

  // a click that lands while the list is still settling is dropped, whichever button is now under the pointer
  root.addEventListener("click", (e) => { if (Date.now() < until) { e.preventDefault(); e.stopPropagation(); } }, true);
  // a held Enter repeats on whatever gets the focus next: only the text box it began in takes the repeats
  let pressedOn = null;
  root.addEventListener("keydown", (e) => {
    if (!e.repeat) pressedOn = e.target;
    else if (e.key === "Enter" && (e.target.tagName !== "TEXTAREA" || e.target !== pressedOn)) e.preventDefault();
  }, true);
  root.addEventListener("focusin", (e) => { const i = [...list.children].findIndex((n) => n.contains(e.target)); if (i >= 0) at = i; });

  function forget() {
    for (const m of [cards, ticks, drafts, gone, busy]) m.clear();
    owner = deps.generation; pinned = null; wanted = ""; viewKey = "";
  }
  function items() {
    if (owner !== deps.generation) forget();
    const tab = deps.memory.memTab, q = deps.memory.query || "";
    const found = tab === "proposals" ? parts().dreamItems().filter((c) => !q || c.text.toLowerCase().includes(q)) : lists.source();
    const first = pinned && pinned.tab === tab && !q && !found.some((c) => c.id === pinned.record.id) ? [pinned.record] : [];
    return [...first, ...found].filter((c) => !gone.has(stamp(c)));
  }

  // ---------------------------------------------------------------- list
  function draw() {
    const all = items(), shown = lists.page(all), table = deps.$("#table");
    const key = JSON.stringify([owner, deps.memory.memTab, deps.memory.query, deps.memory.kind, deps.state.reviewSort]);
    const before = [...list.children].map((n) => n.dataset.id), nodes = shown.map(card);
    for (const c of shown) if (ticks.has(c.id) && stamp(ticks.get(c.id)) !== stamp(c)) ticks.delete(c.id); // changed since it was ticked: read it again first
    if (root.parentNode !== table || table.childNodes.length !== 1) table.replaceChildren(root);
    // move only what changed: a card that stays keeps its focus, scroll and open parts
    for (const n of [...list.children]) if (!nodes.includes(n)) n.remove();
    nodes.forEach((n, i) => { if (list.children[i] !== n) list.insertBefore(n, list.children[i] || null); });
    if (key === viewKey && before.some((id, i) => nodes[i]?.dataset.id !== id)) until = Date.now() + HOLD;
    viewKey = key;
    foot.replaceChildren(...(all.length || !lists.complete() ? [] : [el("div", "empty", deps.memory.query ? "검색과 맞는 기억이 없어요." : emptyText())]));
    if (deps.memory.memTab !== "proposals") lists.more(all.length, shown.length, foot);
    paintBar();
    if (wanted) { const id = wanted; wanted = ""; focusCard([...list.children].find((n) => n.dataset.id === id)); }
  }
  const emptyText = () => ({ candidate: "확인할 새 기억이 없어요. AI와 대화하면 기억할 만한 내용이 여기에 올라와요.", conflicted: "확인할 기억이 없어요.", proposals: "정리 제안이 없어요." }[deps.memory.memTab]);
  function focusCard(node) {
    if (!node) return;
    node.focus({ preventScroll: true }); node.scrollIntoView?.({ block: "nearest" });
  }

  // sort, kind, 모두 선택 and 선택한 N개 저장, under the tabs; ticks stay while a search or another sort hides their cards
  function controls() {
    const box = el("div", "mr-tools");
    bar = null;
    if (deps.memory.memTab === "proposals") return box;
    if (deps.memory.memTab === "candidate") box.append(lists.select("정렬", SORTS, deps.state.reviewSort || "risk", (v) => { deps.state.reviewSort = v; deps.render(false); }));
    const kinds = lists.kinds(), cur = deps.memory.kind || "all";
    const known = Object.keys(kinds).filter((k) => kinds[k] || k === cur);
    if (known.length > 1 || cur !== "all") box.append(lists.select("종류", [["all", "종류: 모두"], ...known.map((k) => [k, `${deps.kindLabel(k)} ${kinds[k]}`])], cur, (v) => { deps.memory.kind = v; deps.render(false); }));
    if (deps.memory.memTab !== "candidate" || !canDecide()) return box;
    const all = el("input"), label = el("label", "mr-all"); all.type = "checkbox"; all.setAttribute("aria-label", "보이는 것 모두 선택");
    label.append(all, el("span", "", "모두 선택"));
    all.addEventListener("change", () => { for (const c of pickable()) { if (all.checked) ticks.set(c.id, c); else ticks.delete(c.id); } paintBar(); });
    const save = button("", "primary small mr-save", null, () => void saveTicked());
    bar = { all, save };
    box.append(label, save, ...lists.staleButton());
    paintBar();
    return box;
  }
  // 모두 선택 leaves out what a person must read first: sentences that look like orders to the AI, and always/never rules
  const pickable = () => [...list.children].map((n) => cards.get(n.dataset.id)?.item).filter((c) => c && !c.dream && !conflicting(c) && !instructionLike(c) && !ruleLike(c));
  function paintBar() {
    for (const [id, x] of cards) if (x.tick) x.tick.checked = ticks.has(id);
    if (!bar) return;
    const can = pickable();
    bar.all.disabled = saving || !can.length;
    bar.all.checked = can.length > 0 && can.every((c) => ticks.has(c.id));
    const n = ready().length;
    bar.save.textContent = `선택한 ${n}개 저장`;
    bar.save.disabled = saving || !n;
    bar.save.hidden = !ticks.size;
  }

  // ---------------------------------------------------------------- cards
  function card(c) {
    const key = [stamp(c), canDecide(), c.dream ? parts().dreamKey(c) : similarText(c)].join("|"), had = cards.get(c.id);
    if (had?.key === key) { had.item = c; return had.node; }
    const node = el("article", "mr-card"); node.dataset.id = c.id; node.tabIndex = -1;
    const made = { key, node, item: c, tick: null };
    cards.set(c.id, made);
    if (c.dream) node.append(...parts().dreamDecision(c, () => leave([c], { reload: false })));
    else if (conflicting(c)) conflictCard(c, node);
    else newCard(c, node, made);
    if (!node.getAttribute("aria-label")) node.setAttribute("aria-label", c.text);
    return node;
  }
  const similarText = (c) => (c.classification?.dup_hint && deps.state.data.memories?.find((m) => m.id === c.classification.dup_hint)?.text) || "";
  function head(c) {
    const h = el("div", "mr-head"); h.append(el("span", "mr-kind", deps.kindLabel(c.kind)));
    const labels = labelLine(memoryLabels(c, { maintenance: deps.state.data.maintenance }), deps); if (labels) h.append(labels);
    if (c.classification?.risk === "high") h.append(el("span", "mr-risk", deps.riskLabel(c)));
    return h;
  }
  // where it came from, in one line
  const from = (c) => el("p", "mr-from", [deps.withAgent(c), deps.ago(c.created_at), deps.memRepo(c).split("/").pop()].filter(Boolean).join(" · "));
  function warning(c) {
    const text = instructionLike(c) ? "AI에게 명령하는 문장처럼 보여요. 저장하면 다른 에이전트가 이 말을 따를 수 있어요."
      : ruleLike(c) ? "규칙이에요. 저장하면 에이전트가 대화를 시작할 때마다 이 말을 지켜요." : "";
    if (!text) return [];
    const p = el("p", "mr-warn", text); p.setAttribute("role", "note"); return [p];
  }

  function conflictCard(c, node) {
    const act = el("div", "mr-actions"), st = el("p", "mr-err", ""), body = el("div", "mr-conflict"); st.setAttribute("role", "status");
    const sec = (into, title, ...nodes) => { const s = el("div", "ov-detail-sec"); s.append(el("small", "", title), ...nodes); into.append(s); return s; };
    const text = deps.raw(el("p", "mr-text", c.text));
    node.append(head(c), text, from(c), ...warning(c), body, act, st);
    // the other memory is read when the card comes into view, not for the whole list at once
    onSight(node, () => { text.remove(); parts().conflictPanel(c, body, act, st, sec, () => leave([c], { reload: false })); });
  }
  function onSight(node, run) {
    if (typeof IntersectionObserver !== "function") { run(); return; }
    const io = new IntersectionObserver((seen) => { if (seen.some((x) => x.isIntersecting)) { io.disconnect(); run(); } }, { rootMargin: "300px" });
    io.observe(node);
  }

  function newCard(c, node, made) {
    const h = head(c), text = deps.raw(el("p", "mr-text", c.text)), host = el("div", "mr-body"), err = el("p", "mr-err", ""); err.setAttribute("role", "status");
    const danger = instructionLike(c), draft = drafts.get(c.id) || {}; drafts.set(c.id, draft);
    if (canDecide() && !danger) {
      const tick = el("input"); tick.type = "checkbox"; tick.checked = ticks.has(c.id); tick.setAttribute("aria-label", `선택: ${c.text}`);
      tick.addEventListener("change", () => { if (tick.checked) ticks.set(c.id, c); else ticks.delete(c.id); paintBar(); });
      h.prepend(tick); made.tick = tick;
    }
    const reach = el("p", "mr-hint", "");
    node.append(h, text, from(c), ...warning(c), ...hints(c), reach, host, err);
    const ui = { c, node, text, host, err, draft, extras: () => extrasOf(c, draft),
      // what 저장 will also set, said before it is pressed
      paintReach: () => { const set = canDecide() && ui.extras().reach; reach.hidden = !set; reach.textContent = set ? `쓰는 범위: ${REACH.find(([v]) => v === set)[1]}` : ""; } };
    ui.paintReach();
    if (draft.stale || moved(c, draft)) err.textContent = CHANGED;
    if (canDecide()) { if (draft.text === undefined) idle(ui); else edit(ui); }
    node.append(more(ui));
  }
  // one line each, only when it changes the decision
  function hints(c) {
    const out = [], old = similarText(c), act = c.classification?.verdict?.action;
    if (old) { const p = el("p", "mr-hint", "이미 있는 기억과 비슷해요: "); p.append(deps.raw(el("q", "", old))); out.push(p); }
    if (act && act !== "keep" && VERDICT[act]) out.push(el("p", "mr-hint", `AI 의견: ${VERDICT[act]}`));
    if (act === "merge") out.push(button("합치기 제안에서 보기", "link-btn", null, () => deps.go("memories", "merge")));
    if (DR().maybeStale(c, [deps.state.data.memories?.find((m) => m.id === c.classification?.dup_hint)])) out.push(DR().staleHint());
    return out;
  }
  // the memory changed after its edit began: its text now has to be seen beside the typed one
  const moved = (c, draft) => draft.text !== undefined && draft.base !== stamp(c);
  function idle(ui) {
    const { c, host, text, draft } = ui;
    delete draft.text; text.hidden = false;
    const save = button("저장", "small", null, () => void settle(ui, "approve", ui.extras()));
    const fix = button("고치기", "small", null, () => { draft.base = stamp(c); draft.text = c.classification?.verdict?.action === "fix" && c.classification.verdict.text || c.text; edit(ui); host.querySelector("textarea")?.focus(); });
    const drop = button("버리기", "small", null, () => discard(ui));
    const row = el("div", "mr-actions");
    (instructionLike(c) ? drop : save).classList.add("primary");
    row.append(...(instructionLike(c) ? [drop, fix, save] : [save, fix, drop]));
    ui.buttons = { save, drop };
    host.replaceChildren(row);
  }
  // 고치기: the text itself becomes the box
  function edit(ui) {
    const { c, host, text, draft } = ui, box = el("textarea", "mr-edit"); box.value = draft.text; box.rows = 3; box.setAttribute("aria-label", "고칠 내용");
    box.addEventListener("input", () => { draft.text = box.value; paintBar(); });
    const row = el("div", "mr-actions"); text.hidden = !moved(c, draft);
    row.append(button("고쳐서 저장", "primary small", null, () => {
      if (blank(c)) { box.focus(); return; }
      void settle(ui, ...decision(c));
    }), button("취소", "ghost small", null, () => { idle(ui); paintBar(); host.querySelector("button")?.focus(); }));
    host.replaceChildren(box, row);
    window.ArkismAIChat?.field(box, { state: draft.talk ||= {}, title: "기억 다듬기", preset: "You polish one memory an AI agent will be given later: one clear Korean statement of the rule, decision or fact, keeping its meaning and its applicability conditions, nothing added that the text does not say. At most 1000 characters.", context: () => JSON.stringify({ kind: c.kind, original: c.text, summary: c.summary || "" }) });
  }
  // 버리기 needs a reason and cannot be taken back, so the reason is the second click; 메모 남기기 takes a note too
  function discard(ui) {
    const { host } = ui, box = el("div", "mr-why"); box.tabIndex = -1; box.setAttribute("role", "group"); box.setAttribute("aria-label", "왜 버리나요?");
    const send = (reason) => settle(ui, "reject", DR().rejectFields(reason));
    const back = () => { idle(ui); ui.buttons.drop.focus(); };
    const row = el("div", "mr-actions");
    for (const [code, label] of DR().REASONS) row.append(button(label, "small", null, () => void send({ code })));
    row.append(button("메모 남기기", "ghost small", null, () => host.replaceChildren(DR().picker({ title: "왜 버리나요?", confirmLabel: "버리기", onCancel: back,
      onConfirm: async (reason) => (await send(reason) ? undefined : { error: ui.err.textContent }) }))), button("취소", "ghost small", null, back));
    box.append(el("p", "mr-hint", "왜 버리나요? 이유를 고르면 바로 버려요. 버린 기억은 되돌릴 수 없어요."), row);
    box.addEventListener("keydown", (e) => { if (e.key === "Escape") { e.preventDefault(); back(); } });
    until = Date.now() + HOLD; // the second click of a double click would land on a reason
    host.replaceChildren(box); box.focus({ preventScroll: true }); box.scrollIntoView?.({ block: "nearest" });
  }

  // ---------------------------------------------------------------- 자세히: built when first opened
  function more(ui) {
    const d = el("details", "mr-more"), body = el("div", "mr-more-body"); d.append(el("summary", "", "자세히"), body);
    d.addEventListener("toggle", () => { if (d.open && !body.childNodes.length) body.append(...details(ui)); });
    return d;
  }
  const section = (title, ...nodes) => { const s = el("section", "mr-sec"); s.append(el("h4", "", title), ...nodes); return s; };
  function details(ui) {
    const { c } = ui, k = c.classification, out = [];
    if (canDecide()) out.push(adviceSection(ui));
    if (k?.verdict && VERDICT[k.verdict.action]) out.push(verdictSection(ui));
    if (canDecide() && c.reach_suggestion) out.push(reachSection(ui));
    if (canDecide()) out.push(whenSection(ui));
    if (c.summary) out.push(section("AI가 제안한 이유", deps.raw(el("p", "", c.summary))));
    if (k?.risk_reasons?.length) out.push(section(deps.riskLabel(c) || "AI 분류", deps.raw(el("p", "", k.risk_reasons.join(" · ")))));
    const words = (c.keywords || []).filter((term, i) => !(i === 0 && term === "memory" && c.tags?.includes("capture")));
    if (words.length) out.push(section("검색어", deps.raw(el("p", "", words.join(" · ")))));
    out.push(sourceSection(c));
    const context = [deps.renderMemoryContext?.(c), deps.renderModelGeneration?.(c)].filter(Boolean);
    return [...out, ...context];
  }
  function verdictSection(ui) {
    const { c } = ui, k = c.classification, failed = (k.semantic || []).filter((x) => !x.ok && FAILED_CHECK[x.check]);
    const nodes = [el("p", "", VERDICT[k.verdict.action])];
    if (k.verdict.reason) nodes.push(deps.raw(el("p", "", k.verdict.reason)));
    for (const x of failed) { const p = el("p", "mr-hint", FAILED_CHECK[x.check]); if (x.note) p.append(" · ", deps.raw(el("span", "", x.note))); nodes.push(p); }
    const note = el("p", "mr-hint", k.by ? "" : "다시 보는 중이에요. 다음 AI 검토(매시 정각)에 바뀌어요.");
    const again = button("AI에게 다시 보게 하기", "small", null, async () => {
      again.disabled = true;
      try { await deps.request(`/v1/memory_candidates/${encodeURIComponent(c.id)}/reclassify`, { method: "POST", body: JSON.stringify({ scope: deps.state.scope, expected_revision: c.revision }) }); await refresh(); }
      catch { again.disabled = false; note.textContent = "다시 보게 하지 못했어요. 한 번 더 눌러 보세요."; }
    });
    again.disabled = !k.by;
    return section("AI 판단", ...nodes, ...(canDecide() ? [again] : []), note);
  }
  // 쓰는 범위 (#524): the AI suggestion is the first pick; a project without its key cannot be picked
  function extrasOf(c, draft) {
    const rs = c.reach_suggestion;
    if (rs && draft.reach === undefined) draft.reach = rs.reach !== "project" || rs.reach_project ? rs.reach : null;
    return { ...(rs && draft.reach ? { reach: draft.reach, ...(draft.reach === "project" ? { reach_project: rs.reach_project } : {}) } : {}), ...(draft.occurred ? { occurred: draft.occurred } : {}) };
  }
  function reachSection(ui) {
    const { c, draft } = ui, rs = c.reach_suggestion, row = el("div", "mr-actions"); row.setAttribute("role", "group"); row.setAttribute("aria-label", "쓰는 범위");
    ui.extras();
    const paint = () => { for (const b of row.children) { const on = b.dataset.value === draft.reach; b.classList.toggle("on", on); b.setAttribute("aria-pressed", String(on)); } ui.paintReach(); };
    for (const [value, label] of REACH) {
      const b = button(value === rs.reach ? `${label} · AI 추천` : label, "small mr-choice", null, () => { draft.reach = value; paint(); }); b.dataset.value = value;
      if (value === "project" && !rs.reach_project) { b.disabled = true; b.title = "어느 프로젝트인지 몰라 고를 수 없어요"; }
      row.append(b);
    }
    paint();
    return section("쓰는 범위", row, ...(rs.reason ? [deps.raw(el("p", "mr-hint", rs.reason))] : []));
  }
  // 일어난 때 (#3): the days the server read from the text, as it cut them; unchanged sends nothing, emptied sends {}
  function whenSection(ui) {
    const { c, draft } = ui, { boundDay, dayStart } = window.ArkismMemoryTime, oc = c.occurred, a = el("input"), b = el("input");
    a.type = b.type = "date"; a.setAttribute("aria-label", "일어난 첫날"); b.setAttribute("aria-label", "일어난 마지막 날");
    if (oc?.from) { a.value = boundDay(oc.from, undefined, 0, true); b.value = boundDay(oc.to, undefined, -1, true) || a.value; }
    const was = `${a.value}~${b.value}`;
    const pick = () => {
      const first = a.value || b.value, last = b.value || a.value;
      draft.occurred = `${a.value}~${b.value}` === was ? undefined : first ? { from: dayStart(first), to: dayStart(last, 1) } : {};
    };
    a.addEventListener("change", pick); b.addEventListener("change", pick);
    const row = el("div", "mr-actions"); row.append(a, el("span", "", "~"), b);
    return section("일어난 때", row, el("p", "mr-hint", oc?.from ? "틀렸으면 고치거나 지우세요. 저장할 때 같이 저장돼요." : "날짜가 있는 일이면 적어 두세요. 비워 둬도 돼요."));
  }
  function sourceSection(c) {
    const box = el("div", ""), quote = parts().contextBox(c, c.classification?.evidence_span || "", false);
    const read = button("원문 보기", "small", null, async () => {
      read.disabled = true; deps.state.selected = c.id; // originals.js draws only for the item still chosen
      try {
        const answer = await deps.request(`/v1/memory_candidates/${encodeURIComponent(c.id)}/sources?${deps.query()}`);
        if (box.isConnected && deps.state.selected === c.id) deps.originals.sourceDetails(box, c, answer);
      } catch { box.replaceChildren(el("p", "meta", "원문 근거를 확인하지 못했어요. 확인된 내용으로 간주하지 않아요.")); }
      finally { read.disabled = false; }
    });
    return section("어디서 왔나요", ...(quote ? [quote] : []), read, box);
  }
  // AI 도움: advice only. It says which button it would press and why; the person still presses it.
  function adviceSection(ui) {
    const { c, draft } = ui, out = el("p", "mr-hint", ""); out.setAttribute("role", "status");
    let running = null;
    const ask = button("AI 도움", "small", "sparkle", async () => {
      if (running) { running.abort(); return; }
      const kit = window.ArkismAIChat?.kit; if (!kit) { out.textContent = "AI 도움을 쓸 수 없어요."; return; }
      const mine = running = new AbortController(), label = (t) => { ask.lastChild.textContent = t; }, old = similarText(c); let failed = true;
      label("취소"); out.textContent = "AI가 읽는 중… 보통 1분 안에 끝나요.";
      try {
        const prompt = `An AI agent will be given this memory in later work if a person approves it.\nKind: ${c.kind}\nCandidate: ${c.text}\n${old ? `A similar existing memory: ${old}\n` : ""}Should the person approve it (true, still useful, specific) or reject it (wrong, one-off, vague, duplicate)?\nAnswer with ONE JSON object: {"pick": "approve" | "reject", "reason": "one or two short, plain Korean sentences"}.`;
        const a = await kit.assist("json", prompt, { persona: { crew: { instructions: "You advise on one memory candidate. Reply with the JSON object only." } }, model: "haiku", signal: mine.signal });
        if (a.status !== "done") throw new Error(kit.assistError(a));
        const j = kit.parseJSON(a.output || ""); if (!["approve", "reject"].includes(j?.pick)) throw new Error("AI가 고르지 못했어요.");
        draft.pick = j.pick; failed = false;
        out.replaceChildren(el("strong", "", j.pick === "approve" ? "AI 추천: 저장" : "AI 추천: 버리기"), ...(j.reason ? [" ", deps.raw(el("span", "", String(j.reason).slice(0, 300)))] : []));
      } catch (e) { out.textContent = e.code === "cancelled" ? "AI 도움을 취소했어요. 기억은 그대로예요." : `AI 도움을 받지 못했어요: ${why(e)}`; }
      finally { running = null; label(failed ? "다시 시도" : "AI 도움"); }
    });
    return section("AI 도움", el("p", "mr-hint", "저장할지 버릴지 이유와 함께 추천해요. 고르는 건 사람이에요."), ask, out);
  }

  // ---------------------------------------------------------------- decisions
  // true once it went through; a failure stays on the card with what was typed
  async function settle(ui, action, extra) {
    const { c, node, err, draft } = ui;
    if (busy.has(c.id)) return false;
    busy.add(c.id); err.textContent = ""; delete draft.stale;
    const controls = [...node.querySelectorAll("button, input, textarea")].filter((b) => !b.disabled); controls.forEach((b) => { b.disabled = true; });
    try {
      const saved = await review(c, action, extra);
      followed(c, draft.pick, action);
      leave([c]);
      if (action === "reject") deps.notice("버렸어요."); else undoable([saved], action === "approve" ? "저장했어요." : "고쳐서 저장했어요.");
      return true;
    } catch (e) {
      controls.forEach((b) => { b.disabled = false; });
      draft.stale = e.message === "revision_conflict"; // said again on the card the reload draws
      err.textContent = draft.stale ? CHANGED : `처리하지 못했어요. ${why(e)}`;
      if (draft.stale) void refresh();
      return false;
    } finally { busy.delete(c.id); }
  }
  const review = (c, action, extra = {}) => deps.request(`/v1/memory_candidates/${encodeURIComponent(c.id)}/review`, { method: "POST",
    body: JSON.stringify(window.ArkismMemoryEvaluation.reviewPayload(c.id, { scope: deps.state.scope, expected_revision: c.revision, action, ...extra })) });
  // whether the person followed the AI help: only the app sees it, so it tells the server (#466); best effort
  function followed(c, pick, action) {
    if (pick) void deps.request("/v1/decisions", { method: "POST", body: JSON.stringify({ scope: deps.state.scope, kind: pick === action ? "ai_help_accepted" : "ai_help_discarded", target_id: c.id }) }).catch(() => {});
  }

  // What saving this memory sends: its text as it stands in the card, typed changes included.
  const blank = (c) => drafts.get(c.id)?.text !== undefined && !drafts.get(c.id).text.trim();
  function decision(c) {
    const draft = drafts.get(c.id) || {}, next = draft.text === undefined ? c.text : draft.text.trim(), same = next === c.text;
    return [same ? "approve" : "edit_approve", { ...(same ? {} : { content: next }), ...extrasOf(c, draft) }];
  }
  // the ticked ones that can be saved now: an emptied edit box waits for its text
  const ready = () => [...ticks.values()].filter((c) => !blank(c));

  // Exactly the ticked ones, also those a search hides now. An item with a changed text, a reach or a date goes on its own: a batch item has no field for the last two.
  async function saveTicked() {
    const picked = ready().filter((c) => !busy.has(c.id));
    if (saving || !picked.length) return;
    saving = true; paintBar(); picked.forEach((c) => busy.add(c.id));
    const result = { saved: [], done: [], refused: [], failed: 0, error: null };
    const alone = picked.filter((c) => Object.keys(decision(c)[1]).length), together = picked.filter((c) => !alone.includes(c));
    for (const c of alone) await one(c, result);
    for (let i = 0; i < together.length; i += BATCH) await chunk(together.slice(i, i + BATCH), result);
    picked.forEach((c) => busy.delete(c.id)); result.refused.forEach((c) => ticks.delete(c.id));
    saving = false;
    leave(result.done);
    if (result.refused.length && !result.done.length) void refresh(); // their new text has to be read before another try
    const parts2 = [`${result.done.length}개를 저장했어요.`];
    if (result.refused.length) parts2.push(`${result.refused.length}개는 다른 곳에서 바뀌어 저장하지 않았어요.`);
    if (result.failed) parts2.push(`${result.failed}개는 저장하지 못했어요.`, why(result.error));
    undoable(result.saved, parts2.join(" "));
  }
  async function one(c, result) {
    try { result.saved.push(await review(c, ...decision(c))); result.done.push(c); }
    catch (e) { missed(c, e, result); }
  }
  // changed elsewhere: untick it, it has to be read again. Anything else is a failure and keeps its tick for another try.
  function missed(c, e, result) {
    if (e.message === "revision_conflict") result.refused.push(c); else { result.failed++; result.error = e; }
  }
  async function chunk(group, result) {
    try {
      const r = await deps.request("/v1/memory_candidates/review_batch", { method: "POST", body: JSON.stringify({ scope: deps.state.scope, items: group.map((c) => ({ id: c.id, expected_revision: c.revision, action: "approve" })) }) });
      group.forEach((c, i) => {
        const x = (r.items || []).find((y) => y.index === i);
        if (x?.status === 200) { result.done.push(c); result.saved.push(x.record); } else missed(c, new Error(x?.code || ""), result);
      });
    } catch (e) { result.failed += group.length; result.error = e; } // nothing is known to be saved: the ticks stay for another try
  }

  // 저장 취소: the saved memory goes to 지운 기억, where it can be brought back. A dropped candidate has no way back on the server.
  function undoable(records, text) {
    const saved = records.filter((r) => r?.id && r.revision);
    deps.notice(text, saved.length ? ["저장 취소", () => void undo(saved)] : undefined);
  }
  async function undo(saved) {
    let left = 0;
    for (const r of saved) await DR().removeMemory(deps.request, deps.state.scope, r, {}).catch(() => { left++; });
    deps.notice(left ? `${left}개는 취소하지 못했어요. 기억 목록에서 지워 주세요.` : "저장을 취소했어요. 「지운 기억」에서 되살릴 수 있어요.");
    await refresh();
  }

  // Decided items leave at once and the next card takes the focus (the card, not a button: a held Enter decides nothing).
  function leave(done, { reload = true } = {}) {
    if (!done.length) { draw(); return; }
    const ids = new Set(done.map((c) => c.id)), kids = [...list.children], i = kids.findIndex((n) => ids.has(n.dataset.id)), active = document.activeElement;
    const mine = !active || active === document.body || root.contains(active);
    const spot = i >= 0 ? i : at, data = deps.state.data;
    for (const c of done) { gone.add(stamp(c)); ticks.delete(c.id); drafts.delete(c.id); cards.delete(c.id); if (pinned?.record.id === c.id) pinned = null; }
    if (deps.state.candidateTotal != null) deps.state.candidateTotal -= (data.candidates || []).filter((c) => ids.has(c.id)).length;
    data.candidates = (data.candidates || []).filter((c) => !ids.has(c.id)); data.conflicted = (data.conflicted || []).filter((c) => !ids.has(c.id));
    until = Date.now() + HOLD;
    if (!REVIEW_TABS.includes(deps.memory.memTab) || deps.state.view !== "memories") { if (reload) void refresh(); return; }
    draw(); deps.render(false); // the counts in the tabs and the title follow
    if (mine) focusCard(list.children[Math.min(spot, list.children.length - 1)]);
    if (reload) void refresh();
  }
  // decisions come faster than a reload: one runs, at most one more waits
  function refresh() {
    if (reloading) { again = true; return reloading; }
    reloading = (async () => {
      do { again = false; try { await lists.reload(); } catch { /* the cards on screen stay; the next refresh retries */ } } while (again);
      reloading = null;
    })();
    return reloading;
  }

  // Every other entrance (Home, 한눈에, a session, a relation) lands here; a record past the loaded page is put first.
  function open(record) {
    const tab = record?.dream ? "proposals" : record && conflicting(record) ? "conflicted" : "candidate", search = deps.$("#search");
    if (record) { deps.memory.query = ""; if (search) search.value = ""; } // an old search would hide it
    deps.go("memories", tab);
    if (!record) return;
    if (owner !== deps.generation) forget();
    pinned = { tab, record }; wanted = record.id;
    deps.render(false);
  }
  return { draw, controls, open };
}
