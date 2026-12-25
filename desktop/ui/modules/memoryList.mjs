import { createReachSuggestions } from "./memoryReachSuggestions.mjs";
import { onSearchInput } from "./searchComposition.mjs";
// @ts-check
import { tagFilterControls } from "./memoryTagFilter.mjs";
import { createMemoryReview, REVIEW_TABS } from "./memoryReview.mjs";
import { collectionFooter, serverCount } from "./collectionPaging.mjs";
import { memoryLabels, labelLine, rowLabels } from "./memoryLabels.mjs";
import { whenPick as pickDay } from "./memoryTimeline.mjs";
import { pageTimeline, dayStart } from "./memoryViews.mjs";
// Owns memory lists, filters and actions. Dependencies are explicit live ports, never a global scope.
export function createMemoryList(deps) {
  const reachSuggestions = createReachSuggestions(deps);


  // ---------------------------------------------------------------- 기억
  // Figma v4 Brain › 기억 (198:630): 확인해 주세요 card → search + dropdowns → kind chips → list.
  // 확인할 것 (검토 대기·확인 필요·안 쓰임) and 모아보기 (작업 관계·사용자 특성·반성 교훈·과거 시점·대화) are sub-screens with "← 기억".
  // One name per review concept across the app: 새 기억 확인 · 서로 다른 기억 · 합치기 제안. 승인 경로 has nothing to decide, so it is a 모아보기 view.
  const MEM_CHECK = [["candidate", "새 기억 확인"], ["conflicted", "서로 다른 기억"], ["proposals", "정리 제안"], ["merge", "합치기 제안"], ["notes", "AI 정리"], ["idle", "다시 볼 기억"]];
 // merge, notes: digests.js
  const MEM_LOOK = [["digests", "주제 요약"], ["relations", "작업 관계"], ["traits", "사용자 특성"], ["reflections", "반성 교훈"], ["past", "과거 시점"], ["originals", "대화"], ["documents", "기억 문서"], ["ask", "물어보기"], ["search", "검색 살펴보기"], ["rules", "규칙"], ["entities", "자주 나온 이름"]];
  // 더 보기 lists what a person uses; the other views keep their code and open only from a link that names them.
  const LOOK_MENU = ["ask", "digests", "originals", "documents", "rules"];
  const lookTabs = () => MEM_LOOK.filter(([k]) => LOOK_MENU.includes(k) || k === deps.memory.memTab);

  const memPanels = () => ({ relations: deps.relations, traits: deps.traits, reflections: deps.reflections, past: deps.memoryTime, originals: deps.originals, documents: deps.knowledge?.documents, ask: deps.insight.ask, search: deps.insight.search, rules: deps.insight.rules, entities: deps.insight.entities }); // insight: memory-insight.js

  // Each is a serverCount(): the server total or "N+" while more pages wait, "—" when the list failed (#465), never the first page as the whole.
  function checkCounts() {
    const d = deps.state.data, merge = deps.digests.mergeCount(), notes = deps.digests.notesCount();
    return { candidate: deps.listCount("candidates", deps.state.candidateTotal), provenance: serverCount(d.memories.filter(deps.approvalUnproven), { more: deps.partialMemories() }),
      conflicted: deps.listCount("conflicted"), proposals: serverCount(deps.overview?.proposals() ?? 0), // 정리 제안: cleanup and agent change proposals
      idle: deps.idleCount(), merge: serverCount(merge === null ? undefined : merge === false ? null : merge),
      notes: serverCount(notes === null ? undefined : notes === false ? null : notes) };
  }

  // What is known to wait, with "+" when a part is still unknown or partial.
  function checkTotal() {
    const parts = Object.entries(checkCounts()).filter(([key]) => key !== "provenance").map(([, c]) => c);
    const sum = parts.reduce((a, c) => a + c.min, 0);
    return { sum, text: `${sum}${parts.some((c) => c.n === null) ? "+" : ""}` };
  }

  // [title, one line under it, count next to the title]
  function memTitle() {
    const t = deps.memory.memTab;
    if (t === "reach") return ["기억 범위 제안", "기존 기억을 어느 프로젝트에서 불러올지 검토해요.", ""];
    const check = { candidate: "AI가 대화에서 새로 뽑은 기억이에요. 저장할지 버릴지 정해 주세요.", conflicted: "이미 있는 기억과 다른 내용이 들어왔어요. 어느 쪽이 맞는지 골라 주세요.", proposals: "겹치거나 낡은 기억을 정리하자는 제안이에요. 고르기 전에는 아무것도 바뀌지 않아요.",
      idle: "재검토 예정일이 지났거나 최근에 잘 안 불리거나 답에 잘 안 보이는 기억이에요. 실제 활용 여부와는 구분해요.", merge: "새로 들어온 기억이 이미 있는 기억과 비슷해요. AI 제안을 보고 저장할지, 합칠지, 건너뛸지 골라 주세요.",
      notes: "AI가 승인된 기억을 읽고 쓴 정리와 주제 요약 초안이에요. 근거를 보고 쓸지 버릴지 정해 주세요." }[t];
    // everything waiting, as on the 한눈에 chip: each sub-tab already shows its own count
    if (check) return ["확인해 주세요", check, `${checkTotal().text}개`];
    if (t === "provenance") return ["승인 기록", "사람이 확인한 기록이 없는 기억이에요. 서버가 스스로 저장했거나 예전에 저장된 것이에요. 여기서는 할 일이 없어요.", `${deps.catalogQuery.snapshot("memories").total ?? checkCounts().provenance.text}개`];
    if (t === "removed") return ["지운 기억", "지운 기억은 에이전트가 쓰지 않아요. 되살리면 다시 써요.", `${deps.catalogQuery.snapshot("memories").total ?? "…"}개`];
    if (t === "archived") return ["보관된 기억", "오래 쓰지 않아 자동으로 보관한 기억이에요. 에이전트는 쓰지 않아요. 되살리면 다시 써요.", `${deps.catalogQuery.snapshot("memories").total ?? "…"}개`];
    if (t === "digests") return ["모아보기", "비슷한 기억을 주제로 묶고 AI가 요약해요. 요약이 바뀌면 바로 쓰지 않고 먼저 확인을 받아요.", deps.digests.title()];
    const look = { relations: "같은 작업에서 이어서 쓰인 스킬 순서예요. 관찰한 것일 뿐, 실행 허가는 아니에요.", traits: "대화에서 관찰한 사용자 성향이에요. 지시나 실행 승인으로 쓰지 않아요.",
      reflections: "작업하면서 얻은 해석이에요. 사실이나 실행 승인으로 쓰지 않아요.", past: "정한 시각에 쓰이던 기억을 그대로 보여 줘요. 지금 지시로는 쓰지 않아요.",
      originals: "에이전트와 나눈 대화예요. 7일 보관하고, 기억이 실제로 쓰이면 그때부터 다시 7일을 세요.",
      documents: "기억 후보를 만든 글과 파일이에요. 무엇이 나왔는지 보고, 고치거나 지울 수 있어요.",
      ask: "궁금한 것을 물으면 승인된 기억만 보고 답해요. 답에는 근거 기억이 붙어요.", search: "에이전트가 기억을 찾는 과정을 그대로 보여 줘요. 어떤 방법으로 몇 위에 찾았는지 알 수 있어요.", rules: "AI가 답하거나 에이전트에게 기억을 줄 때 꼭 지키는 규칙이에요. 사람만 적고 바꿀 수 있어요.",
      entities: "기억에 자주 나온 사람·도구·프로젝트 이름이에요. 고르면 그 이름이 나온 기억을 볼 수 있어요." }[t];
    if (look) return [MEM_LOOK.find(([k]) => k === t)[1], look, ""];
    const w = deps.memUse();
    const rate = w?.injections ? Math.round((w.used / w.injections) * 100) : null;
    // no count next to the title: the open kind tab already carries it
    return ["기억", `AI가 답할 때 참고하는 내용이에요.${rate === null ? "" : ` 전달한 기억 중 ${rate}%에서 기억이 답에 보였어요. 실제 활용 여부는 측정하지 않았어요.`}`, ""];
  }

  const catalogName = () => ({ candidate: "candidates", conflicted: "conflicted" }[deps.memory.memTab] || "memories");
  function memorySource() { deps.catalogQuery.ensure(catalogName()); return deps.catalogQuery.snapshot(catalogName()).items; }

  // "← 기억" above the title on every sub-screen.
  function memBack() {
    let b = deps.$("#mem-back");
    if (!b) {
      b = deps.el("button", "mem-back"); b.id = "mem-back"; b.type = "button";
      b.append(deps.icon("arrow-left"), "기억");
      b.addEventListener("click", () => deps.go("memories", "active"));
      deps.$(".main > .page-head").prepend(b);
    }
    b.hidden = deps.memory.memTab === "active" || (isCheck(deps.memory.memTab) && deps.memory.memTab !== "idle"); // 다시 볼 기억 opens from 검토, a page of its own
  }
  const isCheck = (tab) => MEM_CHECK.some(([k]) => k === tab);
  // 확인해 주세요 tab: the first list with something waiting, and the total next to the open tab.
  const firstCheck = () => { const n = checkCounts(); return MEM_CHECK.find(([k]) => n[k].min)?.[0] || "candidate"; };
  // 하나씩 확인하기: 검토 holds every card to decide
  const openCheck = () => deps.go("todo");


  // A row stays quiet: a badge only when the date to look again has passed, or the count the list is sorted by.
  function memBadge(m) {
    if (deps.reviewOverdue(m)) return deps.el("span", "mem-badge warn", "재검토 예정일 지남");
    if (deps.memory.sort !== "used") return deps.el("span");
    const s = deps.memStat(m.id), u = s ? null : deps.usageOf(m.id);
    return deps.el("span", "mem-badge", s ? `답에 보임 ${s.used}번` : u ? `${u.d30}번 참고` : "…");
  }

  // one label (memoryLabels.mjs rowLabels) leads the meta line in accent text; 규칙 · 결정 · 관계 are in the detail only
  function memCell(m, meta) {
    const cell = deps.el("div", "cell mem-cell"), line = deps.el("div", "mem-meta");
    const labels = labelLine(rowLabels(memoryLabels(m, { maintenance: deps.state.data.maintenance })), deps);
    if (labels) line.append(labels);
    line.append(meta.filter(Boolean).join(" · "));
    cell.append(deps.raw(deps.el("div", "text", m.text)), line);
    return cell;
  }

  // A select that reads "이름: 값 ▾" like the Figma dropdowns.
  function memSelect(label, options, value, onPick) {
    const s = deps.el("select", "mem-select");
    s.setAttribute("aria-label", label);
    for (const [v, l] of options) { const o = deps.el("option", "", l); o.value = v; o.selected = v === value; s.append(o); }
    s.addEventListener("change", () => onPick(s.value));
    return s;
  }

  // 자세히 · 모아보기: a quiet trigger that opens a small menu in the shared .cat-menu look; a click outside or Esc closes it.
  // An open menu stays open across a redraw (picking a sort redraws the list), so a choice never closes it under the pointer.
  let openPop = "";
  function popMenu(label, cls, ...nodes) {
    const d = deps.el("details", `mem-pop ${cls}`), sum = deps.el("summary", "", label), menu = deps.el("div", "cat-menu mem-pop-menu");
    menu.append(...nodes); d.append(sum, menu);
    const away = (e) => { if (!d.isConnected || !d.contains(e.target)) { if (d.isConnected) d.open = false; else document.removeEventListener("pointerdown", away, true); } };
    d.addEventListener("toggle", () => {
      if (d.open) openPop = cls; else if (openPop === cls && d.isConnected) openPop = "";
      document[d.open ? "addEventListener" : "removeEventListener"]("pointerdown", away, true);
    });
    d.addEventListener("keydown", (e) => { if (e.key === "Escape" && d.open) { e.preventDefault(); d.open = false; sum.focus(); } });
    if (openPop === cls) { d.open = true; document.addEventListener("pointerdown", away, true); }
    return d;
  }
  const menuItem = (label, onClick) => { const b = deps.el("button", "cat-menu-item", label); b.type = "button"; b.addEventListener("click", () => { openPop = ""; onClick(); }); return b; };

  // One named filter (the name is for screen readers): its choices scroll sideways on a phone.
  function filterGroup(label, ...choices) {
    const group = deps.el("div", "mem-filter"), line = deps.el("div", "mem-filter-line");
    group.setAttribute("role", "group"); group.setAttribute("aria-label", globalThis.ArkismI18n?.translate(label) ?? label);
    line.append(...choices); group.append(line);
    return group;
  }

  // tagFilterControls gives the picked tags, the edit button and the reset; the button goes in 필터, the rest stays in sight.
  function tagControls() {
    const all = tagFilterControls(deps), edit = all.find((b) => /mem-tags-open/.test(b.className));
    return [edit, ...all.filter((b) => b !== edit)];
  }

  function renderMemories() {
    memBack();
    if (deps.memory.memTab === "reach") { openPop = ""; reachSuggestions.draw(); return; }
    if (deps.memory.memTab !== "active") openPop = ""; // a menu left open on the list does not come back open from a sub-screen
    if (deps.memory.memTab === "digests") { deps.digests.draw(); return; }
    const panel = memPanels()[deps.memory.memTab];
    if (panel) {
      const seg = deps.segment(lookTabs(), deps.memory.memTab, (k) => deps.go("memories", k)); seg.classList.add("mem-seg");
      deps.$("#controls").replaceChildren(seg);
      panel.draw(); return;
    }
    if (isCheck(deps.memory.memTab) || deps.memory.memTab === "provenance") { renderMemoryCheck(); return; }
    if (deps.memory.memTab === "removed" || deps.memory.memTab === "archived") { renderRemoved(); return; }

    const source = memorySource();
    // title row: 더 보기, 필터, 추가 (찾기 is the 통합 검색 above); a picked past day stays in sight so the list never looks like today's
    const past = !!deps.memory.validAt;
    deps.memory.query = ""; // typed on another list, and no box here shows it
    const view = VIEWS.some(([k]) => k === deps.memory.memView) ? deps.memory.memView : "list";
    // 필터: 태그 · 저장소 · 출처 · 정렬 · 시점
    const filters = [], facets = deps.catalogQuery.snapshot("memories").facets;
    const [tagEdit, ...tagPicked] = tagControls();
    if (!past) { // a past day is read from the record history, which has no tag, repository or order choice
      if (view === "list") filters.push(memSelect("정렬", [["recent", "최근 순"], ["used", "많이 불린 순"], ["old", "오래된 순"]], deps.memory.sort, (v) => { deps.memory.sort = v; deps.render(false); }));
      const facetRepos = facets.repositories || {};
      // Keep a chosen repository while the next server page is loading.
      const repos = [...new Set([...Object.keys(facetRepos).filter(Boolean), ...(deps.memory.repo && deps.memory.repo !== "shared" ? [deps.memory.repo] : [])])].sort((a, b) => a.localeCompare(b));
      if (repos.length) {
        const shared = facetRepos[""] || 0;
        filters.push(memSelect("저장소", [["", "저장소: 모두"], ["shared", `저장소: 공용 ${shared}`], ...repos.map((r) => [r, `저장소: ${r.split("/").pop()} ${facetRepos[r] || 0}`])],
          deps.memory.repo || "", (v) => { deps.memory.repo = v; deps.render(false); }));
      }
      // 출처: the agent or app each memory was saved from (server saved_from facet); an older server sends none, so no choice shows.
      const facetFrom = facets.saved_from || {};
      const froms = [...new Set([...Object.keys(facetFrom), ...(deps.memory.savedFrom ? [deps.memory.savedFrom] : [])])].sort((a, b) => a.localeCompare(b));
      if (froms.length) {
        filters.push(memSelect("출처", [["", "출처: 모두"], ...froms.map((k) => [k, `출처: ${deps.savedFromName(k)} ${facetFrom[k] || 0}`])],
          deps.memory.savedFrom || "", (v) => { deps.memory.savedFrom = v; deps.render(false); }));
      }
      filters.push(tagEdit, whenPick());
    }
    // 더 보기: the other way to see the list, the pages about memories, and what was deleted or set aside
    const setView = (k) => { deps.memory.memView = k; deps.store?.("arkism.memView", k); deps.render(false); };
    const pages = [view === "timeline" ? menuItem("목록으로 보기", () => setView("list")) : menuItem("날짜별로 보기", () => setView("timeline")),
      ...LOOK_MENU.map((k) => menuItem(MEM_LOOK.find(([id]) => id === k)[1], () => deps.go("memories", k))),
      ...(deps.state.caps?.actions?.review_decide ? [menuItem("지운 기억", () => deps.go("memories", "removed")), menuItem("보관된 기억", () => deps.go("memories", "archived"))] : [])];
    const pops = deps.el("span", "mem-pops"); // the two menus wrap as one
    pops.append(popMenu("더 보기", "mem-more-pop", ...pages));
    if (filters.length) {
      const pop = popMenu("필터", "mem-filter-pop", ...filters), on = [deps.memory.repo, deps.memory.savedFrom].filter(Boolean).length;
      if (on) pop.querySelector("summary").append(deps.el("output", "", String(on))); // a choice hidden in the menu still says it is on
      pops.append(pop);
    }
    deps.$("#head-actions").replaceChildren(pops, deps.button("추가", "primary", "plus", deps.openMemoryAdd));

    // An older server sends no kind facets: 전체 shows the total, the kinds no number rather than 0. Only the open tab shows its count.
    const snap = deps.catalogQuery.snapshot("memories"), counts = snap.facets.kinds;
    const chips = [["all", "전체", counts ? Object.values(counts).reduce((sum, n) => sum + n, 0) : snap.total ?? ""], ...Object.keys(deps.KINDS).map((k) => [k, deps.kindLabel(k), counts ? counts[k] || 0 : ""])];
    deps.$("#controls").replaceChildren(...[past ? whenPick() : null, deps.knowledge?.importCard()].filter(Boolean)); // the import card: what became of a text or file
    // the kinds are one line; picked tags show under them, each with its own ×
    const kinds = filterGroup("카테고리", ...chips.map(([k, label, num]) => {
      const on = deps.memory.kind === k, c = deps.el("button", `chip mem-kind${on ? " active" : ""}`); c.type = "button";
      c.append(deps.el("span", "", label)); if (on && num !== 0 && num !== "") c.append(deps.el("output", "", String(num))); // no 0 next to an empty kind
      c.addEventListener("click", () => { deps.memory.kind = k; deps.render(false); });
      return c;
    }));
    deps.$("#chips").replaceChildren(kinds, ...(!past && tagPicked.length ? [filterGroup("태그", ...tagPicked)] : []));
    deps.$("#stats").replaceChildren(catalogNote());

    const items = source; // Already filtered and ordered across the server catalog.
    if (view === "timeline" && items.length) { drawTimeline(items, snap, past); return; }
    const tpl = "minmax(0,1fr) auto";
    const shown = memPage(items), heads = !past && deps.memory.sort !== "used" ? periodHeads(shown) : new Map();
    drawRows(shown, (m) => {
      const r = past
        ? deps.row(m.id, tpl, [memCell(m, [deps.kindLabel(m.kind), deps.shortDate(m.created_at)]), deps.el("span")], () => openCurrent(m.id))
        : deps.row(m.id, tpl, [memCell(m, [deps.kindLabel(m.kind), deps.ago(m.created_at)]), memBadge(m)], deps.renderDetail);
      if (!heads.has(m.id)) return r;
      const group = deps.el("div", "mem-period");
      group.append(deps.el("h2", "", heads.get(m.id)), r);
      return group;
    });
    // a failed or loading list says so in #stats; only a list that answered empty is a fresh start
    if (!items.length && catalogComplete(snap)) deps.$("#table").append(deps.memory.query || (deps.memory.kind && deps.memory.kind !== "all") || deps.memory.repo || deps.memory.savedFrom || (!past && deps.memory.tagsAll?.length) ? deps.el("div", "empty", "검색과 맞는 기억이 없어요.") : emptyMemories());
    memMore(items.length, shown.length);
  }

  // 이번 주 · 12월 · 2025년 12월: a small heading over the first row of each stretch of time.
  function periodHeads(items) {
    const heads = new Map(), now = new Date(), week = now.getTime() - 7 * 86400000;
    const times = items.map((m) => Date.parse(m.created_at || "")).filter(Number.isFinite);
    if (times.some((t, i) => i && t > times[i - 1])) return heads; // not newest first (a search, pinned rows): no stretches to name
    let last = "";
    for (const m of items) {
      const at = new Date(m.created_at || "");
      if (Number.isNaN(at.getTime())) continue;
      const name = at.getTime() >= week ? "이번 주" : new Intl.DateTimeFormat(globalThis.ArkismI18n?.locale() || "ko-KR", at.getFullYear() === now.getFullYear() ? { month: "long" } : { year: "numeric", month: "long" }).format(at);
      if (name !== last) heads.set(m.id, last = name);
    }
    return heads;
  }

  // 타임라인 draws every loaded memory (no 50-row reveal) and loads older pages at its bottom end. A stored view it no
  // longer offers (the old 그래프) falls back to 목록.
  const VIEWS = [["list", "목록"], ["timeline", "타임라인"]];
  const tl = {};
  function pick(id, past) {
    deps.catalogQuery.pin(id); deps.state.selected = id; deps.markSelected();
    if (past) void openCurrent(id); else deps.renderDetail();
    deps.openDetail();
  }
  // The day after the oldest saved memory loaded so far: pages come newest saved first, so every day from there on is complete.
  const covered = (snap) => {
    const oldest = Math.min(...snap.items.map((m) => Date.parse(m.created_at || "")).filter(Number.isFinite));
    return snap.cursor && Number.isFinite(oldest) ? dayStart(oldest + 86400000) : null;
  };
  // ‹ 이전 달: load older pages until the month is covered (bounded, so a huge store never loops for long)
  async function loadUntil(t) {
    for (let i = 0; i < 20; i++) {
      const snap = deps.catalogQuery.snapshot("memories");
      if (!snap.cursor || snap.error || (covered(snap) ?? 0) <= t) break;
      try { await deps.catalogQuery.more("memories"); } catch { break; }
    }
    deps.render(false);
  }
  function drawTimeline(items, snap, past) {
    deps.virtualList.clear?.();
    const ready = snap.cursor && !snap.error && !snap.loading;
    deps.$("#table").replaceChildren(pageTimeline(items, { el: deps.el, raw: deps.raw, kindLabel: deps.kindLabel, memStat: deps.memStat, idle: deps.idle, usageDone: deps.state.usageDone,
      maintenance: deps.state.data.maintenance, selected: deps.state.selected, onPick: (id) => pick(id, past), covered: covered(snap),
      more: ready ? () => deps.catalogQuery.more("memories").catch(() => deps.render(false)) : null, loadUntil: ready ? loadUntil : null }, tl));
  }

  // A fresh install: say where memories come from and offer the one thing to do now.
  function emptyMemories() {
    const box = deps.el("div", "empty");
    box.append(deps.el("p", "", "아직 기억이 없어요. AI와 대화하면 기억할 만한 내용이 「검토」에 올라와요. 직접 적어 둘 수도 있어요."));
    if (deps.state.caps?.actions?.propose) box.append(deps.button("기억 직접 추가", "primary small", null, () => deps.openMemoryAdd()));
    return box;
  }

  // 지운 기억: memories a person deleted. They stay on the server (status rejected) until someone restores them here.
  // 보관된 기억 (status archived): old memories nobody used, set aside by the dream, and those whose end date passed; they come back the same way.
  function renderRemoved() {
    const archived = deps.memory.memTab === "archived";
    const tools = deps.el("div", "mem-tools"); tools.append(memSearch());
    deps.$("#controls").replaceChildren(tools);
    deps.$("#chips").replaceChildren();
    deps.$("#stats").replaceChildren(catalogNote());
    const items = memorySource(), shown = memPage(items), canRestore = !!deps.state.caps?.actions?.review_decide;
    drawRows(shown, (m) => {
      const line = deps.el("div", "mem-removed-line");
      const why = window.ArkismDeleteReason.describe(m);
      const ended = archived && m.status !== "archived"; // out of use since its end date
      const at = ended ? m.expires_at : archived ? m.updated_at : m.removal?.at || m.updated_at;
      const when = !at ? "" : ended ? `${deps.ago(at)} 기한 지남` : archived ? `${deps.ago(at)} 보관` : `${deps.ago(at)} 지움`;
      line.append(deps.row(m.id, "minmax(0,1fr)", [memCell(m, [deps.kindLabel(m.kind), when, archived ? "" : why])], deps.renderDetail));
      if (canRestore) line.append(deps.button("되살리기", "small", null, (e) => restore(m, e.currentTarget)));
      return line;
    });
    if (!items.length && catalogComplete()) deps.$("#table").append(deps.el("div", "empty", deps.memory.query ? "검색과 맞는 기억이 없어요." : archived ? "보관된 기억이 없어요." : "지운 기억이 없어요."));
    memMore(items.length, shown.length);
  }

  // 되살리기 / 되돌리기: the memory comes back as it was; the server checks the same permission as the delete.
  async function restore(m, trigger) {
    if (trigger) trigger.disabled = true;
    try {
      await window.ArkismDeleteReason.restoreMemory(deps.request, deps.state.scope, m);
      deps.notice("되살렸어요. 에이전트가 다시 써요.");
      if (deps.state.selected === m.id) deps.state.selected = null;
      await reloadMemories();
    } catch (e) {
      deps.failNotice(e, "이 계정은 기억을 되살릴 수 없어요.", e.message === "revision_conflict" ? "그새 바뀐 기억이에요. 목록을 새로 불러왔어요." : "되살리지 못했어요. 다시 시도해 주세요.");
      if (trigger) trigger.disabled = false;
      await reloadMemories().catch(() => {});
    }
  }

  // "380개 중 50개 표시 · 더 보기" (Figma 198:630): long lists draw 50 rows at a time; a new filter starts over.
  const MEM_PAGE = 50;

  let memPaging = { key: "", n: MEM_PAGE };

  function memPage(items) {
    const key = [deps.memory.memTab, deps.memory.kind, deps.memory.repo, deps.memory.savedFrom, deps.memory.sort, deps.state.reviewSort, deps.memory.query, JSON.stringify(deps.memory.tagsAll)].join("|");
    if (memPaging.key !== key) memPaging = { key, n: MEM_PAGE };
    const n = Math.max(memPaging.n, items.findIndex((m) => m.id === deps.state.selected) + 1);
    return items.slice(0, n);
  }

  function drawRows(items, row) {
    deps.virtualList.mount({ container: deps.$("#table"), items, row, key: JSON.stringify([deps.generation, deps.memory.memTab, deps.memory.kind, deps.memory.repo, deps.memory.savedFrom, deps.memory.sort, deps.memory.query, deps.memory.tagsAll]) });
  }

  function memMore(total, shown, host = deps.$("#table")) {
    const tab = deps.memory.memTab, generation = deps.generation;
    const collection = catalogName();
    const foot = collectionFooter({ document, name: collection, total, shown,
      snapshot: () => deps.catalogQuery.snapshot(collection),
      reveal: () => { memPaging.n = shown + MEM_PAGE; },
      fetch: () => { memPaging.n = shown + MEM_PAGE; return deps.catalogQuery.more(collection); },
      render: () => deps.render(false),
      isCurrent: () => generation === deps.generation && deps.state.view === "memories" && tab === deps.memory.memTab
    });
    if (foot) host.append(foot);
  }

  // 확인해 주세요 (198:716 · 198:1748 · 198:3984): one 3-way segment, rows with a reason badge, ✓ ✕ on new ones.
  // The list filter (state.query): the top-bar #search is hidden (shell.css), so each memory list draws this box.
  function catalogComplete(snap = deps.catalogQuery.snapshot(catalogName())) {
    return snap.ready && !snap.loading && !snap.error && !snap.cursor;
  }
  function catalogNote() {
    const snap = deps.catalogQuery.snapshot(catalogName());
    const past = catalogName() === "memories" && deps.memory.memTab === "active" && deps.memory.validAt;
    const message = snap.error ? "전체 목록을 불러오지 못했어요. 다시 불러오기를 눌러 주세요." : snap.loading || !snap.ready ? "전체 목록에서 찾는 중…" : past ? "고른 날 맞던 내용이에요. 누르면 지금 내용이 열려요." : ""; // only trouble, waiting or a past day is worth a line
    return deps.el("p", "meta memory-page-note", message);
  }
  // 시점 (next to search): which memories were true on a past day. Empty = now.
  const whenPick = () => pickDay(deps.memory.validAt, (day, asOf) => { deps.memory.validAt = day; deps.memory.validAsOf = asOf; deps.render(false); }, deps);
  // A row of a past day carries that day's text only: open the current record so actions use its revision.
  async function openCurrent(id) {
    const rec = await deps.request(`/v1/memories/${encodeURIComponent(id)}?${deps.query()}`).catch(() => null);
    if (rec?.id !== id || deps.state.selected !== id) return;
    deps.catalogQuery.pin(id, rec); deps.renderDetail();
  }
  function memSearch() {
    const search = deps.el("label", "panel-search");
    const q = deps.el("input"); q.type = "search"; q.placeholder = "기억 검색"; q.setAttribute("aria-label", "기억 검색"); q.value = deps.$("#search").value;
    onSearchInput(q, () => {
      deps.$("#search").value = q.value; deps.memory.query = q.value.trim().toLowerCase();
      const restore = globalThis.ArkismKeep.view(document.body);
      deps.render(false);
      restore();
    });
    search.append(deps.icon("magnifying-glass"), q);
    return search;
  }

  function renderMemoryCheck() {
    const n = checkCounts();
    // a known 0 shows no number: an empty list is not news; … (loading) and — (failed) stay
    const seg = deps.segment(MEM_CHECK.map(([k, l]) => [k, l, n[k].state === "loaded" && n[k].n === 0 ? undefined : n[k], true]), deps.memory.memTab, (k) => deps.go("memories", k)); seg.classList.add("mem-seg");
    deps.$("#controls").replaceChildren(...(["provenance", "idle"].includes(deps.memory.memTab) ? [] : [seg]));
    const tools = deps.el("div", "mem-tools"); tools.append(memSearch());
    deps.$("#controls").append(tools); // 합치기 제안 too: paintMerge filters by the same query (Figma 383:29822)
    if (deps.memory.memTab === "merge") { deps.digests.drawMerge(); return; }
    if (deps.memory.memTab === "notes") { deps.digests.drawNotes(); return; }
    deps.$("#stats").replaceChildren(...(deps.memory.memTab === "proposals" ? [] : [catalogNote()])); // proposals come with the page, not from the catalog
    deps.$("#chips").replaceChildren();
    if (reviewing()) { deps.$("#controls").append(review.controls()); review.draw(); return; }
    const table = deps.$("#table"), items = memorySource();
    const shown = memPage(items);
    if (deps.memory.memTab === "provenance") {
      drawRows(shown, m => {
        const { state, at } = window.ArkismMemoryManagement.approval(m), auto = state === "automatic";
        return deps.row(m.id, "minmax(0,1fr) auto", [memCell(m, [deps.kindLabel(m.kind), deps.savedHow(m), auto && at ? deps.ago(at) : ""]), deps.el("span", `mem-badge${auto ? "" : " warn"}`, auto ? "자동 저장" : "확인 기록 없음")], deps.renderDetail);
      });
    } else if (deps.memory.memTab === "idle") {
      const w = deps.memUse();
      drawRows(shown, (m) => {
        const s = deps.memStat(m.id), often = deps.overlapReview(m);
        const due = deps.reviewOverdue(m);
        const use = due ? "재검토 예정일이 지났어요" : often && w ? `최근 ${w.days}일 ${s.injected}번 전달 · 답에 보임 ${s.used}번` : "30일 넘게 참고 안 됨";
        return deps.row(m.id, "minmax(0,1fr) auto", [memCell(m, [deps.kindLabel(m.kind), use]), deps.el("span", `mem-badge${often ? " warn" : ""}`, due ? "재검토 예정일 지남" : often ? "답에 안 보임" : "최근 호출 없음")], deps.renderDetail);
      });
    }
    if (!items.length && catalogComplete()) table.append(deps.el("div", "empty", deps.memory.query ? "검색과 맞는 기억이 없어요." : "확인할 기억이 없어요."));
    memMore(items.length, shown.length);
  }


  // 30일 지난 후보 정리: the server's own candidate expiry (POST /v1/memory_candidates/expire), at most 100 at a time.
  const STALE_DAYS = 30;

  function staleCandidates() {
    const before = Date.now() - STALE_DAYS * deps.DAY;
    return deps.state.data.candidates.filter((c) => !c.conflict_id && new Date(c.created_at).getTime() <= before && new Date(c.updated_at || c.created_at).getTime() <= before);
  }

  async function expireStale(n, trigger) {
    const generation = deps.generation;
    const scope = deps.state.scope;
    const current = () => generation === deps.generation && scope === deps.state.scope;
    if (!await ask(`불러온 목록에 오래된 후보 ${n}개가 있어요. 서버에서 ${STALE_DAYS}일 넘게 결정하지 않은 후보를 최대 100개 정리할까요?\n\n저장되지 않고 만료돼요. 에이전트는 쓰지 않아요.`)) return;
    if (!current()) return;
    trigger.disabled = true;
    try {
      const before = new Date(Date.now() - STALE_DAYS * deps.DAY).toISOString();
      const r = await deps.request("/v1/memory_candidates/expire", { method: "POST", body: JSON.stringify({ scope, before, limit: 100 }) });
      if (!current()) return;
      const done = r?.expired?.length ?? 0;
      deps.notice(done ? `후보 ${done}개를 정리했어요.` : "정리할 후보가 없었어요.");
      deps.state.selected = null;
      await reloadMemories();
    } catch (e) { deps.failNotice(e, "이 계정은 후보를 정리할 수 없어요.", `정리하지 못했어요. ${globalThis.ArkismKeep.errorText(e)}`); trigger.disabled = false; }
  }

  async function reloadMemories() {
    const g = deps.generation;
    const [candidates, conflicted, memories, maintenance] = await Promise.all([
      deps.collectionPaging.read("candidates", true), deps.collectionPaging.read("conflicted", true).catch(() => deps.state.data.conflicted), deps.memoryPages.refresh(deps.memoryKey()),
      deps.loadMaintenance()
    ]);
    if (g !== deps.generation) return;
    Object.assign(deps.state.data, { candidates, conflicted, memories, maintenance });
    deps.memoryResults.reset();
    await deps.catalogQuery.refreshVisible();
    void deps.hydrateMaintenance(deps.generation);
    void deps.loadMemoryTotals?.(g); // a change moves the server totals too
    deps.render();
  }

  // Conflict resolution and candidate review commit together on the server.
  const CONFLICT_REASON = "Arkism 앱에서 사용자가 선택";

  const review = createMemoryReview(deps, { source: memorySource, page: memPage, select: memSelect, more: memMore, complete: () => deps.memory.memTab === "proposals" || catalogComplete(), reload: () => reloadMemories(),
    kinds: () => deps.catalogQuery.snapshot(catalogName()).facets.kinds || {},
    staleButton: () => { const n = staleCandidates().length; return n ? [deps.button(`30일 지난 것 정리 ${n}`, "ghost small", null, (e) => expireStale(n, e.currentTarget))] : []; } });
  // 새 기억 확인 · 서로 다른 기억 · 정리 제안 take the full width: every card shows all of it, so there is no side panel
  const reviewing = () => deps.state.view === "memories" && REVIEW_TABS.includes(deps.memory.memTab);

  // One review action per item at a time: a second click on the same item would only meet the first one's new revision.
  const running = new Set();

  // true once the work went through; false when it failed (already said) or was already running
  async function reviewOnce(id, work) {
    if (running.has(id)) return false;
    running.add(id);
    try { await work(); return true; } catch (e) {
      if (e.message === "revision_conflict") deps.stateNotice("changed", {}, { text: "이미 처리됐거나 다른 곳에서 바뀌었어요. 새로 불러왔어요." });
      else deps.notice(`처리하지 못했어요. ${globalThis.ArkismKeep.errorText(e)}`);
      await reloadMemories().catch(() => {});
      return false;
    } finally { running.delete(id); }
  }

  // why ({code, note}, from the 지우기 picker) is stored on the rejected candidate and, for drop, on the removed memory.
  // against: the only memory this choice may touch. Returns the memory's ref before the review.
  async function reviewConflict(c, choice, { why, against } = {}) {
    const rel = await deps.request(`/v1/memory_relations/${encodeURIComponent(c.conflict_id)}?${deps.query()}`);
    const memory = rel.relations?.find((r) => r.collection === "memories");
    if (!memory || against && memory.id !== against) throw new Error("revision_conflict");
    const payload = { scope: deps.state.scope, expected_revision: c.revision,
      action: choice === "keep_old" || choice === "drop" ? "reject" : "approve",
      ...(choice === "keep_old" || choice === "drop" ? { reason: why?.note || CONFLICT_REASON, ...(why ? { reason_code: why.code } : {}) } : {}),
      conflict: { id: rel.id, expected_revision: rel.revision, memory,
        resolution: { keep_old: "keep_old", drop: "keep_old", both: "keep_both", new: "replace_old" }[choice], reason: CONFLICT_REASON } };
    const send = () => deps.request(`/v1/memory_candidates/${encodeURIComponent(c.id)}/review`, {
      method: "POST", body: JSON.stringify(window.ArkismMemoryEvaluation.reviewPayload(c.id, payload)) });
    // no answer at all (status unset): send the same choice once more; the same operation_id makes it safe
    await send().catch((e) => { if (e.status !== undefined) throw e; return send(); });
    return memory;
  }

  function resolveConflict(c, choice, why) {
    return reviewOnce(c.id, async () => {
      const memory = await reviewConflict(c, choice, { why });
      if (choice === "drop") {
        // Resolving the conflict moved the old memory exactly one revision; anyone else's edit after that makes the delete refuse.
        // The review already committed, so a failed delete must say the old memory is still there.
        try {
          await window.ArkismDeleteReason.removeMemory(deps.request, deps.state.scope, { id: memory.id, revision: memory.revision + 1 }, why || { code: "wrong" });
        } catch {
          deps.notice("고친 내용은 버렸지만 지금 기억은 지우지 못했어요. 기억 목록에서 직접 지워 주세요.");
          deps.state.selected = null;
          await reloadMemories().catch(() => {});
          return;
        }
      }
      deps.notice({ keep_old: "기존 기억을 그대로 뒀어요.", drop: "고친 내용과 지금 기억을 모두 지웠어요.", both: "둘 다 기억으로 남겼어요.", new: "새 내용으로 바꿨어요. 옛 기억은 이력에 남아요." }[choice]);
      deps.state.selected = null;
      await reloadMemories();
    });
  }

  // reason: a note, or {reason_code, reason} from the 지우기 picker
  function decide(item, action, reason) {
    const extra = typeof reason === "object" ? reason : reason ? { reason } : {};
    return reviewOnce(item.id, async () => {
      await deps.request(`/v1/memory_candidates/${encodeURIComponent(item.id)}/review`, {
        method: "POST", body: JSON.stringify(window.ArkismMemoryEvaluation.reviewPayload(item.id, { scope: deps.state.scope, expected_revision: item.revision, action, ...extra }))
      });
      deps.notice(action === "reject" ? "버렸어요." : action === "edit_approve" ? "고쳐서 저장했어요." : "기억으로 저장했어요.");
      deps.state.selected = null;
      await reloadMemories();
    });
  }

  return {
    get checkTotal() { return checkTotal; },
    get firstCheck() { return firstCheck; },
    get openCheck() { return openCheck; },
    get isCheck() { return isCheck; },
    get restore() { return restore; },
    get memSelect() { return memSelect; },
    get memTitle() { return memTitle; },
    get reloadMemories() { return reloadMemories; },
    get renderMemories() { return renderMemories; },
    get resolveConflict() { return resolveConflict; },
    get reviewConflict() { return reviewConflict; },
    get reviewOnce() { return reviewOnce; }
  };
}
