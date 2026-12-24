// 검토: what waits for a person, as cards on one page. A card shows the whole memory and its choices; nothing opens a
// window or a side panel. New memories, conflicts, tidy-up proposals and AI notes each have a chip.
const PAGE = 20;
const DROPPED = "Arkism 앱 검토에서 버림";

export function createReviewInbox(deps) {
  const { el, raw, button } = deps;
  const KINDS = [["new", "새 기억"], ["conflict", "서로 다른 기억"], ["tidy", "정리 제안"], ["note", "AI 정리"]];
  let picked = "", shown = PAGE;
  const editing = new Map(); // id → the text being typed, kept over redraws
  const gone = new Set();    // decided here, still in the loaded list until the reload lands
  const old = new Map();     // conflict id → the memory it disagrees with (undefined: loading, null: failed)

  const canDecide = () => !!deps.state.caps?.actions?.review_decide;
  const redraw = () => { if (deps.state.view === "todo" && !deps.state.selected) deps.render(false); };

  // One card's work: the buttons rest while it runs, and the card leaves at once when it went through.
  async function run(id, card, work) {
    card.querySelectorAll("button").forEach((b) => { b.disabled = true; });
    gone.add(id);
    const ok = await Promise.resolve().then(work).catch(() => false);
    if (ok === false) gone.delete(id); else editing.delete(id);
    redraw();
  }

  function shell(id, kind, meta, warn) {
    const card = el("article", "rv-card"); card.dataset.id = id;
    const top = el("p", "rv-meta"); top.append(el("strong", "", kind), ...meta.filter(Boolean).map((m) => el("span", "", m)));
    card.append(top);
    if (warn) card.append(el("p", "rv-warn", warn));
    return card;
  }
  const quote = (label, text, on) => {
    const q = el("div", `rv-quote${on ? " on" : ""}`);
    q.append(el("small", "", label), text ? raw(el("p", "", text)) : el("p", "rv-wait", text === null ? "내용을 불러오지 못했어요." : "불러오는 중…"));
    return q;
  };
  const act = (...nodes) => { const a = el("div", "rv-act"); a.append(...nodes.filter(Boolean)); return a; };
  const meta = (m) => [deps.shortDate(m.created_at), deps.agentOf(m) && `${deps.agentOf(m)} 대화`];

  // 고치기: the text itself becomes the box, with its own two buttons
  function editor(id, card, text, label, save) {
    const box = el("textarea", "rv-edit"); box.value = editing.get(id) ?? text; box.rows = 4;
    box.setAttribute("aria-label", `고칠 내용 ${id}`);
    box.addEventListener("input", () => editing.set(id, box.value));
    card.append(box, act(button(label, "primary", null, () => { const t = box.value.trim(); if (!t) { box.focus(); return; } void run(id, card, () => save(t)); }),
      button("취소", "ghost", null, () => { editing.delete(id); redraw(); })));
  }
  const edit = (id, text) => button("고치기", "", null, () => { editing.set(id, text); redraw(); [...document.querySelectorAll(".rv-card")].find((c) => c.dataset.id === id)?.querySelector("textarea")?.focus(); });

  function newCard(c) {
    const tags = c.tags || [], like = tags.includes("review:instruction_like");
    const merge = deps.digests.mergeFor(c.id); // {action, target, ready, accept(text)} when the AI saw a memory like this one
    const warn = like ? "AI에게 시키는 말처럼 보여요. 붙여 넣은 글에서 섞였을 수 있어요."
      : deps.isRule(c) ? "저장하면 AI가 매번 지키는 규칙이 돼요." : tags.includes("temporary") ? "이번만 쓰는 내용이에요. 저장해도 7일 뒤에 사라져요." : "";
    const card = shell(c.id, "새 기억", meta(c), warn);
    const together = merge?.action === "merge" && merge.ready;
    if (editing.has(c.id)) {
      editor(c.id, card, c.text, "고쳐서 저장", (text) => deps.decide(c, "edit_approve", { content: text }));
      return card;
    }
    card.append(raw(el("p", "rv-text", c.text)));
    if (merge?.target && merge.action !== "store") card.append(quote(merge.action === "skip" ? "이미 있는 같은 기억" : "이미 있는 비슷한 기억", merge.target.text));
    if (!canDecide()) return card;
    const drop = like || merge?.action === "skip";
    card.append(act(together && button("하나로 합치기", "primary", null, () => run(c.id, card, () => merge.accept())),
      button(together ? "따로 저장" : "저장", together || drop ? "" : "primary", null, () => run(c.id, card, () => deps.decide(c, "approve", ""))),
      edit(c.id, c.text), button("버리기", drop ? "primary" : "ghost", null, () => run(c.id, card, () => deps.decide(c, "reject", DROPPED)))));
    return card;
  }

  async function readOld(id) {
    let text = null;
    try {
      const rel = await deps.request(`/v1/memory_relations/${encodeURIComponent(id)}?${deps.query()}`);
      text = (await deps.request(`/v1/memories/${encodeURIComponent(rel.relations.find((r) => r.collection === "memories").id)}?${deps.query()}`)).text;
    } catch (_) { /* the card says it could not be read */ }
    old.set(id, text); redraw();
  }
  function conflictCard(c) {
    const card = shell(c.id, "서로 다른 기억", meta(c), "");
    if (!old.has(c.conflict_id)) {
      old.set(c.conflict_id, undefined);
      void readOld(c.conflict_id);
    }
    card.append(el("p", "rv-ask", "어느 쪽이 맞나요?"), quote("지금 기억", old.get(c.conflict_id)), quote("새로 들어온 내용", c.text, true));
    const pick = (label, cls, choice) => button(label, cls, null, () => run(c.id, card, () => deps.resolveConflict(c, choice)));
    if (canDecide()) card.append(act(pick("새 내용이 맞아요", "primary", "new"), pick("지금 기억이 맞아요", "", "keep_old"), pick("둘 다 맞아요", "ghost", "both")));
    return card;
  }

  function tidyCard(t) {
    const change = t.type === "contradiction", card = shell(t.p.id, "정리 제안", [deps.shortDate(t.p.created_at)], "");
    card.append(el("p", "rv-ask", change ? "두 기억이 서로 달라요. 위쪽만 남길까요?" : "두 기억이 같은 말이에요. 위쪽만 남길까요?"), quote("남길 기억", t.keep.text, true), quote("뺄 기억", t.retire.text));
    const pick = (label, cls, decision, done) => button(label, cls, null, () => run(t.p.id, card, () => deps.decideTidy(t, decision, done)));
    if (canDecide()) card.append(act(pick("위쪽만 남기기", "primary", "accept", "위쪽 기억만 남겼어요. 뺀 기억은 이력에 있어요."), pick("아래쪽만 남기기", "", "swap", "아래쪽 기억만 남겼어요. 뺀 기억은 이력에 있어요."),
      pick("둘 다 두기", "ghost", "dismiss", "둘 다 그대로 뒀어요.")));
    return card;
  }

  function noteCard(n) {
    const card = shell(n.id, "AI 정리", [n.label], n.usable ? "" : "바탕이 된 기억이 바뀌어서 쓸 수 없어요. 버려 주세요.");
    if (n.effect) card.append(el("p", "rv-ask", "앞의 일 때문에 뒤의 일이 생긴 게 맞나요?"), quote("앞의 일", n.title), quote("뒤의 일", n.effect, true));
    else {
      card.append(raw(el("p", "rv-text", n.title)));
      if (n.body) card.append(raw(el("p", "rv-body", n.body)));
    }
    if (n.send) card.append(act(n.usable && button(n.effect ? "맞아요" : "저장", "primary", null, () => run(n.id, card, () => n.send("approve"))),
      button(n.effect ? "아니에요" : "버리기", n.usable ? "ghost" : "primary", null, () => run(n.id, card, () => n.send("reject")))));
    return card;
  }

  function lists() {
    const d = deps.state.data, left = (items, id = (x) => x.id) => (items || []).filter((x) => !gone.has(id(x)));
    return { new: left(d.candidates), conflict: left(d.conflicted), tidy: left(deps.tidy(), (t) => t.p.id), note: left(deps.digests.noteItems()) };
  }
  // What is still in the loaded lists stays hidden; once the server dropped it the mark goes too.
  function sweep() {
    const d = deps.state.data, live = new Set([...d.candidates, ...d.conflicted, ...deps.tidy().map((t) => t.p), ...deps.digests.noteItems()].map((x) => x.id));
    for (const id of gone) if (!live.has(id)) gone.delete(id);
  }

  // The part of 검토 a person decides; null when nothing waits.
  function draw() {
    sweep();
    const all = lists(), count = deps.counts();
    const open = KINDS.filter(([k]) => all[k].length);
    if (!open.length) return null;
    const now = open.some(([k]) => k === picked) ? picked : open[0][0];
    const box = el("section", "rv"), chips = el("div", "rv-chips");
    chips.setAttribute("role", "group"); chips.setAttribute("aria-label", "검토할 것");
    for (const [k, label] of open) {
      const b = el("button", `rv-chip${k === now ? " on" : ""}`); b.type = "button"; b.setAttribute("aria-pressed", String(k === now));
      b.append(el("span", "", label), el("output", "", count[k] ?? String(all[k].length)));
      b.addEventListener("click", () => { picked = k; shown = PAGE; redraw(); });
      chips.append(b);
    }
    const draws = { new: newCard, conflict: conflictCard, tidy: tidyCard, note: noteCard };
    box.append(chips, ...all[now].slice(0, shown).map((x) => draws[now](x)));
    if (all[now].length > shown) box.append(button("더 보기", "rv-more", null, () => { shown += PAGE; redraw(); }));
    else if (parseInt(count[now], 10) > all[now].length + gone.size) box.append(el("p", "meta", "정하면 다음 것이 이어서 나와요.")); // the server holds more than one page
    return box;
  }
  return { draw };
}
