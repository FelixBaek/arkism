// 검토: what waits for a person, as cards on one page. A card shows what it asks, the whole text and its choices; how risky
// it is, why it came up and where it was said open under 자세히 in the card itself. Nothing opens a window or a side panel.
import { aboutMemory, CHANGES, changeName, proposedText } from "./changeProposals.mjs";
import { levelText } from "./memoryLabels.mjs";
import { recordLevel } from "./recordLevels.mjs";

const PAGE = 20;
const HOLD = 700; // ms: a click right after cards moved or buttons changed is dropped, so a double click never decides what nobody has read
const UNDO = 6000; // ms: 되돌리기 of 버리기
const DROPPED = "Arkism 앱 검토에서 버림";
const KINDS = [["new", "새 기억"], ["conflict", "서로 다른 기억"], ["tidy", "정리 제안"], ["change", "변경 제안"], ["note", "AI 정리"]];
const ADVICE = { keep: "그대로 저장 추천", fix: "고쳐서 저장 추천", merge: "기존 기억에 합치기 추천", discard: "버리기 추천" };
const UNSURE = { same_meaning: "뜻이 원문과 달라요", missing_content: "빠진 내용이 있어요", no_additions: "원문에 없는 말을 더했어요" };
const SUSPECT = "AI에게 시키는 말처럼 보여요. 붙여 넣은 글에서 섞였을 수 있고, 저장하면 다른 에이전트가 이 말을 따를 수 있어요.";
const REACH = { personal: "나만 (개인)", general: "모든 프로젝트 (범용)", project: "이 프로젝트만" };
const reachOf = (c) => c.reach || (c.kind === "user" ? "personal" : "general"); // where it is used when nobody picks (memoryReach)
const kindOf = (c) => (c.p || c.conflict_id || c.status === "conflicted" ? "conflict" : "new"); // p: two saved memories (app.js loadPairs)
const idOf = (x) => x.p?.id || x.id;

export function createReviewInbox(deps) {
  const { el, raw, button } = deps;
  const DR = () => window.ArkismDeleteReason;
  let picked = "", lead = "", shown = PAGE, owner = ""; // lead: the item another screen opened, drawn first
  let until = 0, began = null, order = [], wanted = ""; // clicks rest until then · where the held key went down · the ids drawn last · the card that gets the focus
  const editing = new Map(); // id → {text: what is being typed, was: the memory's text when that began}, kept over redraws
  const gone = new Set();    // decided here, still in the loaded list until the reload lands
  const old = new Map();     // conflict id → the memory it disagrees with (undefined: loading, null: failed)
  const extra = new Map();   // id → a candidate another screen opened that the loaded page does not hold
  const folds = new Map();   // id → 자세히 of its card; the node itself moves into the next drawing, open as it was
  const asking = new Map();  // id → the open 왜 지우나요 box of its card
  const picks = new Map();   // candidate id → where it is used and when it happened, as picked so far
  const named = new Map();   // change proposal id → the record it names, {title, text} (undefined: loading, null: failed)

  let held = null;               // the new memory thrown away last, not sent yet
  const dropping = new Set();    // thrown away here, not yet answered by the server: its own total still counts them
  const missed = new Map();      // id → why its 버리기 did not go through

  const canDecide = () => !!deps.state.caps?.actions?.review_decide;
  const redraw = () => { if (deps.state.view === "todo" && !deps.state.selected) deps.render(false); };
  const drawn = () => [...document.querySelectorAll(".rv-card")];
  const cardOf = (id) => drawn().find((c) => c.dataset.id === id);
  const pause = () => { until = Date.now() + HOLD; };
  const unfocused = () => !document.activeElement || document.activeElement === document.body;
  // The card itself takes the focus, never one of its buttons, and only when nothing else has it by now.
  function focusCard(card, scroll = true) {
    if (card && unfocused()) toCard(card, scroll);
  }
  function toCard(card, scroll = true) {
    card.focus({ preventScroll: true }); if (scroll) card.scrollIntoView?.({ block: "nearest" });
  }
  // The button that opened a box gets the focus back when the box is closed.
  const opens = (what, b) => { b.dataset.opens = what; return b; };
  const back = (id, what) => { const card = cardOf(id); (card?.querySelector(`[data-opens="${what}"]`) || card)?.focus({ preventScroll: true }); };

  // Another account or space: nothing picked, typed or read for the earlier one is kept.
  const who = () => JSON.stringify([deps.state.server, deps.state.scope, deps.state.token]);
  function mine() {
    if (who() === owner) return;
    owner = who(); over(); lead = wanted = ""; order = [];
    for (const kept of [editing, gone, old, extra, folds, asking, picks, named, dropping, missed]) kept.clear();
  }

  // Another screen asks for one item (its id, or the record itself): its tab opens and its card comes first.
  // One the loaded page does not hold is read on its own.
  function open(kind = "", item = "") {
    mine();
    const id = item?.id || item || "", d = deps.state.data;
    picked = kind; lead = wanted = id; shown = PAGE; if (id) pause();
    if (item?.id) extra.set(id, item);
    const here = [...d.candidates, ...d.conflicted, ...d.pairs, ...extra.values()].find((c) => idOf(c) === id);
    if (here) picked = kindOf(here); else if (id && ["", "new", "conflict"].includes(kind)) void readOne(id);
  }
  async function readOne(id) {
    const c = await reread(id);
    if (lead !== id) return;
    if (!extra.has(id)) { deps.notice(c ? "이미 정한 기억이에요." : "기억을 불러오지 못했어요."); return; }
    picked = kindOf(extra.get(id)); redraw();
  }
  // null when it could not be read; one that was decided meanwhile is no longer kept
  async function reread(id) {
    const c = await deps.request(`/v1/memory_candidates/${encodeURIComponent(id)}?${deps.query()}`).catch(() => null);
    if (["candidate", "conflicted"].includes(c?.status)) extra.set(id, c); else if (c) extra.delete(id);
    return c;
  }

  // One card's work: its buttons rest while it runs, and the card leaves once it went through; the one that takes its place
  // gets the focus. A refused one comes back with what was typed. Answers whether it went through.
  async function run(id, work) {
    over(); missed.delete(id);
    const next = nextTo(id), card = cardOf(id);
    card?.querySelectorAll(".rv-act button, .del-reason button").forEach((b) => { b.disabled = true; });
    gone.add(id);
    const ok = (await Promise.resolve().then(work).catch(() => false)) !== false;
    if (ok) forget(id);
    else {
      if (extra.has(id)) await reread(id); // no list reload brings this one up to date
      gone.delete(id); asking.get(id)?.querySelectorAll("button").forEach((b) => { b.disabled = false; });
    }
    redraw(); next();
    return ok;
  }
  const forget = (id) => { for (const kept of [asking, editing, extra]) kept.delete(id); if (lead === id) lead = ""; };
  // Asked before a card is decided: the focus goes to it afterwards, or to the one in its place, when it was there or nowhere.
  function nextTo(id) {
    const card = cardOf(id), at = drawn().indexOf(card), here = unfocused() || !!card?.contains(document.activeElement);
    return () => { if (here) focusCard(cardOf(id) || drawn()[Math.min(at, drawn().length - 1)]); };
  }

  // 버리기 of a new memory: the card leaves at once, and the server is told when its 되돌리기 is gone: after a while, by ×, with the
  // next decision, on another screen, account or server, or when the page is hidden or closes. Sent once; a refused one comes back.
  // It has a line of its own (#undo) above the other messages, so none of them, such as the answer to an earlier card, ends it.
  function discard(c) {
    over(); deps.notice(""); missed.delete(c.id);
    const next = nextTo(c.id), rec = { id: c.id, owner, send: deps.dropper(c, DROPPED), timer: 0 };
    held = rec; gone.add(c.id); dropping.add(c.id);
    redraw();
    undoLine("버렸어요.", ["되돌리기", takeBack], over);
    undoButton().setAttribute("aria-keyshortcuts", "Control+Z Meta+Z");
    wait(rec, UNDO); next();
  }
  const undoLine = (...line) => deps.messageLine(document.querySelector("#undo"), ...line);
  const undoButton = () => document.querySelector("#undo .btn");
  // Someone who has the pointer or the focus on the line is about to press it: it stays until they leave it.
  function wait(rec, ms) {
    rec.timer = setTimeout(() => {
      const n = document.querySelector("#undo");
      if (n.contains(document.activeElement) || n.matches(":hover")) wait(rec, 1000); else over();
    }, ms);
  }
  // Closes the line; answers the memory it was about, if one is still held.
  function letGo() {
    const rec = held;
    if (rec) { held = null; clearTimeout(rec.timer); undoLine(""); }
    return rec;
  }
  function takeBack() {
    const rec = letGo();
    if (!rec) return;
    dropping.delete(rec.id); gone.delete(rec.id);
    picked = "new"; redraw();
    const card = cardOf(rec.id); if (card) toCard(card);
  }
  // Ends the 되돌리기 that is still open, if any.
  function over() { const rec = letGo(); if (rec) void finish(rec); }
  async function finish(rec) {
    const { id } = rec, why = await rec.send(), here = rec.owner === who();
    dropping.delete(id);
    if (why) gone.delete(id); else forget(id);
    if (!here) return; // another account is open by now: this is no news of its own, and the memory still waits where it was
    if (!why) { deps.settled(1); deps.refresh(); return; } // what is on screen already shows it gone
    missed.set(id, why);
    deps.notice(why);
    if (extra.has(id)) await reread(id);
    if (deps.state.view === "todo") { redraw(); await deps.reload(); } else deps.render(false);
  }
  window.addEventListener("pagehide", over);
  document.addEventListener("visibilitychange", () => { if (document.hidden) over(); }); // a phone closes a hidden page without a word
  document.addEventListener("keydown", (e) => {
    if (!held || !(e.ctrlKey || e.metaKey) || e.shiftKey || e.altKey || !(e.key.toLowerCase() === "z" || e.code === "KeyZ")) return;
    if (document.activeElement?.matches("input, textarea, select, [contenteditable=true]") || document.querySelector("dialog[open]")) return;
    e.preventDefault(); undoButton()?.click();
  });
  // The new memories that still wait, for the counts: the loaded rows, and the server's total without those it has not heard about.
  function undecided(rows, total = null) {
    mine();
    return { rows: rows.filter((c) => !gone.has(c.id)), total: total === null ? null : Math.max(0, total - dropping.size) };
  }

  // a value is a text, or [our words, the AI's own words]: only ours are translated
  function say(node, value) {
    const [ours, theirs] = [value].flat();
    if (ours) node.append(el("span", "", ours));
    if (theirs) node.append(ours ? " · " : "", raw(el("span", "", theirs)));
    return node;
  }
  function shell(id, kind, meta, ...warns) {
    const card = el("article", "rv-card"); card.dataset.id = id; card.tabIndex = -1;
    const top = el("p", "rv-meta"); top.append(el("strong", "", kind), ...meta.filter(Boolean).map((m) => el("span", "", m)));
    card.append(top, ...warns.filter(Boolean).map((w) => say(el("p", "rv-warn"), w)));
    return card;
  }
  // A card that has the focus is read by its text or its question.
  function titled(card) {
    const name = card.querySelector(".rv-text, .rv-ask");
    if (name) { name.id = `rv-${card.dataset.id}`; card.setAttribute("aria-labelledby", name.id); }
    return card;
  }
  const quote = (label, text, on, cls = "") => {
    const q = el("div", `rv-quote${on ? " on" : ""}`);
    q.append(el("small", "", label), text ? raw(el("p", cls, text)) : el("p", "rv-wait", text === null ? "내용을 불러오지 못했어요." : "불러오는 중…"));
    return q;
  };
  const act = (...nodes) => { const a = el("div", "rv-act"); a.append(...nodes.filter(Boolean)); return a; };
  const day = (at) => (at ? deps.shortDate(at) : "");
  const levelOf = (m) => recordLevel(deps.state.scope, m);
  const meta = (m) => [day(m.created_at), deps.agentOf(m) && `${deps.agentOf(m)} 대화`, levelOf(m) && levelText(levelOf(m), m)];
  const loading = () => el("p", "meta", "불러오는 중…");
  function facts(rows) {
    const dl = el("dl", "facts"), said = rows.filter(([, v]) => [v].flat().some(Boolean));
    for (const [label, value] of said) dl.append(el("dt", "", label), say(el("dd"), value));
    return said.length ? dl : null;
  }

  // 자세히: about() is drawn on every opening and redraw, load(box) once, when it is first opened (it answers false when it failed).
  function fold(id, rev, about, load) {
    let f = folds.get(id);
    if (!f || f.rev !== rev) {
      const node = el("details", "rv-fold"), now = el("div", "rv-facts"), later = el("div", "rv-facts");
      node.dataset.keep = `rv:${id}`; node.append(el("summary", "", "자세히"), now, later);
      f = { rev, node, now, later, loaded: false };
      node.addEventListener("toggle", () => { if (node.open) void fill(folds.get(id)); });
      folds.set(id, f);
    }
    Object.assign(f, { about, load });
    if (f.node.open && !(document.activeElement?.tagName === "INPUT" && f.now.contains(document.activeElement))) void fill(f);
    return f.node;
  }
  async function fill(f) {
    f.now.replaceChildren(...f.about().filter(Boolean));
    if (!f.load || f.loaded) return;
    f.loaded = true;
    f.loaded = await f.load(f.later);
  }
  // 지우기 with a reason, asked in the card itself; a refused one keeps the reason and the note
  const askWhy = (id, label, opts) => opens("why", button(label, "", null, () => {
    if (asking.delete(id)) { pause(); redraw(); return; }
    const box = DR().picker({ ...opts, onConfirm: async (why) => ((await opts.onConfirm(why)) ? undefined : { error: "지우지 못했어요." }),
      onCancel: () => { asking.delete(id); pause(); redraw(); back(id, "why"); } });
    asking.set(id, box); pause(); redraw();
    box.querySelector(".del-reason-chips button")?.focus?.();
  }));
  // The parts every card ends with: its choices, 자세히, and the reason it is asking for.
  const close = (card, ...nodes) => { const box = asking.get(card.dataset.id); card.append(...[...nodes, box].filter(Boolean)); return card; };

  // 고치기: the text itself becomes the box, with its own two buttons. A memory changed elsewhere since then shows its text of now
  // above the box, so a save never writes over words nobody has seen.
  function editor(id, card, text, save) {
    const typed = editing.get(id), box = el("textarea", "rv-edit"); box.value = typed.text; box.rows = 4;
    box.setAttribute("aria-label", `고칠 내용 ${id}`);
    box.addEventListener("input", () => { typed.text = box.value; });
    if (typed.was !== text) card.append(el("p", "rv-warn", "고치는 사이에 다른 곳에서 바뀌었어요. 지금 내용을 보고 저장해 주세요."), quote("지금 내용", text, true));
    card.append(box, act(button("고쳐서 저장", "primary", null, () => { const t = box.value.trim(); if (!t) { box.focus(); return; } void run(id, () => save(t)); }),
      button("취소", "ghost", null, () => { editing.delete(id); pause(); redraw(); back(id, "edit"); })));
    return card;
  }
  const edit = (id, was, text = was) => opens("edit", button("고치기", "", null, () => { editing.set(id, { text, was }); pause(); redraw(); cardOf(id)?.querySelector("textarea")?.focus(); }));

  // Where a new memory will be used and when it happened: the AI's suggestion and the days the server read, until the person
  // picks others. A suggested project nobody can name cannot be sent, so nothing is picked then.
  function pickOf(c) {
    let p = picks.get(c.id);
    if (!p || p.rev !== c.revision) {
      const s = c.reach_suggestion, o = c.occurred, { boundDay } = window.ArkismMemoryTime;
      const from = o?.from ? boundDay(o.from, undefined, 0, true) : "", to = o?.from ? boundDay(o.to, undefined, -1, true) || from : "";
      p = { rev: c.revision, reach: s && (s.reach !== "project" || s.reach_project) ? s.reach : "", from, to, was: `${from}~${to}` };
      picks.set(c.id, p);
    }
    return p;
  }
  // What goes along with 저장: the reach that was suggested or picked, and the days only when they changed ({} clears them).
  function picksOf(c) {
    const p = pickOf(c), s = c.reach_suggestion, { dayStart } = window.ArkismMemoryTime, out = {};
    if (s && p.reach) Object.assign(out, { reach: p.reach, ...(p.reach === "project" ? { reach_project: s.reach_project } : {}) });
    if (`${p.from}~${p.to}` !== p.was) {
      const [first, last] = [p.from || p.to, p.to || p.from].sort((a, b) => a.localeCompare(b));
      out.occurred = first ? { from: dayStart(first), to: dayStart(last, 1) } : {};
    }
    return out;
  }
  function reachRow(c) {
    const s = c.reach_suggestion, p = pickOf(c), box = el("div", "rv-picks");
    box.setAttribute("role", "group"); box.setAttribute("aria-label", "쓰는 범위");
    for (const [value, label] of Object.entries(REACH)) {
      const b = button(value === s.reach ? `${label} · AI 추천` : label, "small", null, () => { p.reach = value; redraw(); });
      b.setAttribute("aria-pressed", String(p.reach === value));
      if (value === "project" && !s.reach_project) { b.disabled = true; b.title = "어느 프로젝트인지 몰라 고를 수 없어요"; }
      box.append(b);
    }
    return box;
  }
  function dayRow(c) {
    const p = pickOf(c), box = el("div", "rv-picks");
    const pick = (key, label) => { const i = el("input"); i.type = "date"; i.value = p[key]; i.setAttribute("aria-label", label); i.addEventListener("change", () => { p[key] = i.value; }); return i; };
    box.append(pick("from", "일어난 첫날"), el("span", "", "~"), pick("to", "일어난 마지막 날"));
    return box;
  }
  function aboutCandidate(c) {
    const k = c.classification || {}, v = k.verdict || {}, s = c.reach_suggestion, decides = canDecide() && kindOf(c) === "new";
    const words = (c.keywords || []).filter((w, i) => i || w !== "memory" || !c.tags?.includes("capture")); // captured rows start with "memory"
    return [facts([["종류", deps.kindLabel(c.kind)], ["위험도", deps.riskLabel(c).replace("위험도 ", "")], ["AI 판단", ADVICE[v.action]],
      ["AI가 본 이유", ["", [...new Set([v.reason, c.summary, ...(k.risk_reasons || [])].filter(Boolean))].join(" · ")]],
      ...(k.semantic || []).filter((x) => !x.ok && UNSURE[x.check]).map((x) => ["다시 볼 점", [UNSURE[x.check], x.note]]),
      ["검색어", ["", words.join(", ")]], ["쓰는 곳", decides && s ? "" : REACH[reachOf(c)]]]),
    ...(decides && s ? [el("p", "rv-label", "쓰는 곳"), reachRow(c), s.reason && raw(el("p", "meta", s.reason))] : []),
    ...(decides ? [el("p", "rv-label", "일어난 때"), dayRow(c)] : [])];
  }
  // Where it was said: the conversation, else the sentence the AI took it from; then which model wrote it.
  async function source(c, box) {
    box.replaceChildren(loading());
    const [r, told] = await Promise.all([deps.request(`/v1/memory_candidates/${encodeURIComponent(c.id)}/sources?${deps.query()}`).catch(() => null), deps.conversations.read(c.id, "memory_candidates")]);
    const said = c.classification?.evidence_span, from = el("div", "cv-kept");
    box.replaceChildren(...[told && deps.conversations.lines(told, { page: box, hide: box.previousElementSibling, back: "돌아가기" }), from, !r?.sources?.length && said && quote("대화에서 한 말", said), deps.modelRecord(c)].filter(Boolean));
    return deps.originals.sourceDetails(from, c, r, "어디서 왔는지 불러오지 못했어요. 접었다가 다시 펼쳐 주세요.", !!told);
  }
  const more = (c) => fold(c.id, c.revision, () => aboutCandidate(c), (box) => source(c, box));

  function newCard(c) {
    const tags = c.tags || [], k = c.classification || {}, v = k.verdict || {}, like = tags.includes("review:instruction_like"), p = pickOf(c);
    const merge = deps.digests.mergeFor(c.id); // {action, targets, accept()} when the AI compared it with the saved memories
    const near = merge ? (merge.action === "store" ? [] : merge.targets) : deps.state.data.memories.filter((m) => m.id === k.dup_hint);
    const together = merge?.action === "merge" && near.length > 0, drop = like || merge?.action === "skip" || !together && v.action === "discard";
    const fixed = !together && !drop && v.action === "fix" && v.text !== c.text && v.text;
    const warn = like ? SUSPECT
      : deps.isRule(c) ? "저장하면 AI가 매번 지키는 규칙이 돼요." : tags.includes("temporary") ? "이번만 쓰는 내용이에요. 저장해도 7일 뒤에 사라져요." : "";
    const card = shell(c.id, "새 기억", [...meta(c), p.reach && p.reach !== reachOf(c) && REACH[p.reach]], missed.get(c.id), warn,
      !like && k.risk === "high" && [deps.riskLabel(c), k.risk_reasons?.join(" · ")], !like && drop && v.action === "discard" && ["AI는 버리는 게 좋다고 봤어요", v.reason]);
    if (editing.has(c.id)) return editor(c.id, card, c.text, (text) => deps.decide(c, ...(text === c.text ? ["approve", picksOf(c)] : ["edit_approve", { content: text, ...picksOf(c) }])));
    card.append(raw(el("p", "rv-text", c.text)));
    if (levelOf(c) === "shared") card.append(el("p", "meta", "저장해도 내 에이전트는 이 기억을 찾지 않아요."));
    card.append(...near.map((m) => quote(merge?.action === "skip" ? "이미 있는 같은 기억" : "이미 있는 비슷한 기억", m.text)));
    if (fixed) card.append(quote("AI가 고친 문장", fixed, true));
    if (!canDecide()) return close(card, more(c));
    return close(card, act(button("버리기", drop ? "primary" : "ghost", null, () => discard(c)), edit(c.id, c.text, fixed || c.text),
      button(together ? "따로 저장" : fixed ? "그대로 저장" : "저장", together || drop || fixed ? "" : "primary", null, () => run(c.id, () => deps.decide(c, "approve", picksOf(c)))),
      together && button("하나로 합치기", "primary", null, () => run(c.id, () => merge.accept())),
      fixed && button("고친 문장 저장", "primary", null, () => run(c.id, () => deps.decide(c, "edit_approve", { content: fixed, ...picksOf(c) })))), more(c));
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
    const card = shell(c.id, "서로 다른 기억", meta(c), (c.tags || []).includes("review:instruction_like") && SUSPECT);
    if (!old.has(c.conflict_id)) {
      old.set(c.conflict_id, undefined);
      void readOld(c.conflict_id);
    }
    card.append(el("p", "rv-ask", "어느 쪽이 맞나요?"), quote("지금 기억", old.get(c.conflict_id)), quote("새로 들어온 내용", c.text, true));
    if (!canDecide()) return close(card, more(c));
    const pick = (label, cls, choice, why) => button(label, cls, null, () => run(c.id, () => deps.resolveConflict(c, choice, why)));
    const both = askWhy(c.id, "둘 다 지우기", { title: "두 내용을 왜 지우나요?", onConfirm: (why) => run(c.id, () => deps.resolveConflict(c, "drop", why)) });
    return close(card, act(pick("새 내용이 맞아요", "primary", "new"), pick("지금 기억이 맞아요", "", "keep_old"), pick("둘 다 맞아요", "ghost", "both")),
      fold(c.id, c.revision, () => [...aboutCandidate(c), both], (box) => source(c, box)));
  }

  // Two memories side by side: a proposal of the nightly clean-up, or two a person marked as contradicting (held back until this is
  // decided). When one of those was deleted meanwhile, the other still waits.
  function tidyCard(t) {
    const change = t.type === "contradiction", id = t.p.id, marked = t.p.relations, card = shell(id, marked ? "서로 다른 기억" : "정리 제안", [day(t.p.created_at)]);
    if (!t.retire) return leftCard(t, card);
    card.append(el("p", "rv-ask", change ? "두 기억이 서로 달라요. 위쪽만 남길까요?" : "두 기억이 같은 말이에요. 위쪽만 남길까요?"), quote("남길 기억", t.keep.text, true), quote("뺄 기억", t.retire.text));
    if (marked) card.append(el("p", "rv-why", t.p.conflict?.hold === "both" ? "정할 때까지 AI는 두 기억을 모두 쓰지 않아요." : "정할 때까지 AI는 한쪽만 써요."));
    const send = (decision, done, fields) => run(id, () => deps.decideTidy(t, decision, done, fields)), pick = (label, cls, decision, done) => button(label, cls, null, () => send(decision, done));
    const from = (m) => [day(m.effective_at || m.created_at), deps.agentOf(m)].filter(Boolean).join(" · ");
    const both = canDecide() && (marked || !deps.state.serverLacks?.has("forget_both")) && askWhy(id, "둘 다 지우기", { title: "두 기억을 왜 지우나요?",
      onConfirm: (why) => send("forget_both", "둘 다 지웠어요. 「지운 기억」에서 되살릴 수 있어요.", DR().rejectFields(why)) });
    const details = fold(id, t.p.revision, () => [facts([marked ? ["이유", ["", t.p.text]] : ["제안한 이유", deps.tidyReason[t.reason]], ["남길 기억", from(t.keep)], ["뺄 기억", from(t.retire)]]), both]);
    if (!canDecide()) return close(card, details);
    return close(card, act(pick("위쪽만 남기기", "primary", "accept", "위쪽 기억만 남겼어요. 뺀 기억은 이력에 있어요."), pick("아래쪽만 남기기", "", "swap", "아래쪽 기억만 남겼어요. 뺀 기억은 이력에 있어요."),
      pick("둘 다 두기", "ghost", "dismiss", "둘 다 그대로 뒀어요.")), details);
  }

  function leftCard(t, card) {
    const id = t.p.id, send = (decision, done, fields) => run(id, () => deps.decideTidy(t, decision, done, fields));
    card.append(el("p", "rv-ask", "다른 한쪽은 지워졌어요. 남은 기억을 계속 쓸까요?"), quote("지금 기억", t.keep.text, true));
    if (!canDecide()) return card;
    return close(card, act(askWhy(id, "지우기", { onConfirm: (why) => send("forget_both", "지웠어요. 「지운 기억」에서 되살릴 수 있어요.", DR().rejectFields(why)) }),
      button("계속 쓰기", "primary", null, () => send("accept", "이 기억을 계속 써요."))));
  }

  // One memory that may no longer hold, or a rule that is often broken: keep it, fix it or delete it.
  function doubtCard(x) {
    const id = x.p.id, { ask, why, code } = aboutMemory(x), card = shell(id, "변경 제안", [day(x.p.created_at), deps.kindLabel(x.memory.kind)]);
    if (editing.has(id)) return editor(id, card, x.memory.text, (text) => deps.fixMemory(x.memory, text));
    card.append(el("p", "rv-ask", ask), quote("지금 기억", x.memory.text, true), ...why.map((t) => el("p", "rv-why", t)));
    if (!canDecide()) return card;
    const send = (decision, done, fields) => run(id, () => deps.decideTidy(x, decision, done, fields));
    const forget = (reason) => send("forget", "지웠어요. 「지운 기억」에서 되살릴 수 있어요.", DR().rejectFields(reason));
    return close(card, act(button("그대로 두기", code ? "ghost" : "primary", null, () => send("dismiss", "그대로 뒀어요.")), edit(id, x.memory.text),
      code ? button("지우기", "primary", null, () => forget({ code })) : askWhy(id, "지우기", { onConfirm: forget })));
  }
  function targetOf(x, [path, pick]) {
    const { id } = x.p, { target } = x.change;
    if (!named.has(id)) {
      const got = (v) => { named.set(id, v || null); redraw(); };
      named.set(id, undefined);
      deps.request(`${path(encodeURIComponent(target))}?${deps.query()}`).then((r) => got(pick(r, target)), () => got(null));
    }
    return named.get(id);
  }
  // A change an agent asks for. Most only record that a person agrees; the two that delete run at once, after the project id is typed.
  function changeCard(x) {
    if (x.memory) return doubtCard(x);
    const id = x.p.id, chg = CHANGES[x.change.action], now = chg.target && targetOf(x, chg.target), text = proposedText(x.change), name = now?.title || changeName(x.change);
    const card = shell(id, "변경 제안", [day(x.p.created_at)], chg.ask && chg.what);
    card.append(el("p", "rv-ask", chg.title), ...(chg.ask ? [] : [quote(chg.label, name || deps.state.scope.project_id, true)]));
    if (now?.text) card.append(quote("지금 내용", now.text, false, "rv-body"));
    if (text) card.append(quote("바꿀 내용", text, true, "rv-body"));
    if (!chg.ask) card.append(el("p", "rv-why", chg.what));
    if (!canDecide() || deps.state.caps.actions[chg.cap] === false) { card.append(el("p", "rv-why", "이 제안은 사람만 정할 수 있어요.")); return card; }
    const send = (decision, done, fields) => run(id, () => deps.decideTidy(x, decision, done, fields)), space = deps.state.scope.project_id;
    return close(card, act(button("그대로 두기", chg.ask ? "primary" : "ghost", null, () => send("dismiss", "그대로 뒀어요.")),
      chg.ask ? button(chg.ok, "", null, async () => { if (await window.askTyped(chg.ask(space), space, chg.ok)) void send("accept", chg.done, { confirm: space }); })
        : button("좋아요", "primary", null, () => send("accept", "동의했다고 적어 뒀어요."))));
  }

  // What the AI wrote from saved memories (digests.js noteItems).
  function basis({ count, texts, facts: known }) {
    const list = el("ul", "plain rv-basis"), rest = count - texts.length;
    for (const t of texts) list.append(t ? raw(el("li", "", t)) : el("li", "meta", t === null ? "읽을 수 없는 기억이에요 (지워졌거나 바뀜)" : "불러오는 중…"));
    return [...(count ? [el("p", "rv-label", `바탕이 된 기억 ${count}개`), list, rest > 0 && el("p", "meta", `외 ${rest}개`)] : []), facts(known)];
  }
  function noteCard(n) {
    const card = shell(n.id, "AI 정리", [n.label], !n.usable && "바탕이 된 기억이 바뀌어서 쓸 수 없어요. 버려 주세요.", n.suspect && SUSPECT);
    if (n.pair) {
      const [cause, effect] = n.pair();
      card.append(el("p", "rv-ask", "앞의 일 때문에 뒤의 일이 생긴 게 맞나요?"), quote("앞의 일", cause), quote("뒤의 일", effect, true));
    } else {
      if (n.ask) card.append(el("p", "rv-ask", n.ask));
      if (n.title) card.append(raw(el("p", "rv-text", n.title)));
      if (n.body) card.append(raw(el("p", "rv-body", n.body)));
      if (n.lines?.length) card.append(deps.digests.diffBox(n.lines));
    }
    const details = fold(n.id, n.rev, () => basis(n.about()));
    if (!n.decide) return close(card, details);
    return close(card, act(button(n.pair ? "아니에요" : "버리기", n.usable ? "ghost" : "primary", null, () => run(n.id, () => n.decide("reject"))),
      n.usable && button(n.pair ? "맞아요" : "저장", "primary", null, () => run(n.id, () => n.decide("approve")))), details);
  }

  // What waits, by tab: an item another screen opened comes first, one decided here is left out.
  function lists() {
    const d = deps.state.data, from = (kind, loaded) => [...[...extra.values()].filter((c) => kindOf(c) === kind), ...loaded];
    for (const c of [...d.candidates, ...d.conflicted]) extra.delete(c.id); // the loaded list knows it now, and knows when it is gone
    const all = { new: from("new", d.candidates), conflict: from("conflict", [...d.conflicted, ...d.pairs]), tidy: deps.tidy(), change: deps.changes(), note: deps.digests.noteItems() };
    // what is still in the loaded lists stays hidden after a decision; once the server dropped it, nothing of it is kept
    const live = new Set([...Object.values(all).flat().map(idOf), ...dropping]);
    for (const kept of [gone, folds, asking, picks, named, missed]) for (const id of [...kept.keys()]) if (!live.has(id)) kept.delete(id);
    return Object.fromEntries(Object.entries(all).map(([kind, items]) => {
      const left = items.filter((x) => !gone.has(idOf(x)));
      return [kind, [...left.filter((x) => idOf(x) === lead), ...left.filter((x) => idOf(x) !== lead)]];
    }));
  }

  // What a double click or a held Enter would press next is not what the person chose: such a click is dropped, and the
  // repeats of a held Enter go only to the text box it began in.
  function guard(box, chips) {
    box.addEventListener("click", (e) => { if (Date.now() < until && !chips.contains(e.target)) { e.preventDefault(); e.stopPropagation(); } }, true);
    box.addEventListener("keydown", (e) => {
      if (!e.repeat) began = e.target;
      else if (e.key === "Enter" && (e.target.tagName !== "TEXTAREA" || e.target !== began)) e.preventDefault();
    }, true);
  }

  // The part of 검토 a person decides; null when nothing waits.
  function draw() {
    mine();
    const all = lists(), count = deps.counts();
    const waiting = KINDS.filter(([k]) => all[k].length);
    if (!waiting.length) { order = []; return null; }
    const now = waiting.some(([k]) => k === picked) ? picked : waiting[0][0], page = all[now].slice(0, shown), ids = page.map(idOf);
    if (order.some((id, i) => ids[i] !== id)) pause(); // another card lies under the pointer now
    order = ids;
    const box = el("section", "rv"), chips = el("div", "rv-chips");
    guard(box, chips);
    chips.setAttribute("role", "group"); chips.setAttribute("aria-label", "검토할 것");
    for (const [k, label] of waiting) {
      const b = el("button", `rv-chip${k === now ? " on" : ""}`); b.type = "button"; b.setAttribute("aria-pressed", String(k === now)); b.dataset.keep = `rv:${k}`;
      b.append(el("span", "", label), el("output", "", count[k] ?? String(all[k].length)));
      b.addEventListener("click", () => { picked = k; shown = PAGE; order = []; redraw(); });
      chips.append(b);
    }
    const draws = { new: newCard, conflict: (c) => (c.p ? tidyCard(c) : conflictCard(c)), tidy: tidyCard, change: changeCard, note: noteCard };
    box.append(chips, ...page.map((x) => titled(draws[now](x))));
    if (all[now].length > shown) box.append(button("더 보기", "rv-more", null, () => { const at = shown; shown += PAGE; pause(); redraw(); focusCard(drawn()[at], false); }));
    else if (parseInt(count[now], 10) + dropping.size > all[now].length + gone.size) box.append(el("p", "meta", "정하면 다음 것이 이어서 나와요.")); // the server holds more than one page
    const stale = now === "new" && canDecide() ? undecided(deps.staleCandidates()).rows.length : 0;
    if (stale) box.append(button(`30일 지난 것 정리 ${stale}`, "ghost rv-more", null, (e) => { over(); void deps.expireStale(stale, e.currentTarget); }));
    return box;
  }
  // After the page is drawn: the card another screen asked for gets the focus.
  function arrive() {
    const card = wanted && cardOf(wanted);
    if (card) { wanted = ""; focusCard(card); }
  }
  return { draw, open, arrive, over, undecided };
}
