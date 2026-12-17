// 검색 인스펙터: why a memory came first. A test query runs POST /v1/search with explain, and each result shows one
// horizontal stacked bar of its lane parts (explain.lane_scores: each lane's share of the fused score), then the factors the
// score was multiplied by (rerank, recency, outcome). 최근 검색 lists GET /v1/retrieval-traces (recall) with latency and
// tokens; a trace keeps the same parts per result (results[].parts). Only reads: nothing here writes or changes a search.
window.ArkismSearchInspector = (() => {
  "use strict";
  // lane colours, fixed so a lane keeps its colour in every bar and in the legend
  const LANE_COLOR = { exact: "#5b8def", keyword: "#4fb6a8", vector: "#a596f7", relation: "#e0a3c8", temporal: "#f0a35e", graph: "#7fc7a0",
    causal: "#ef5a64", semantic: "#c58cff", entity_graph: "#e6c25a", other: "#9a9a94" };
  const LANE_ORDER = Object.keys(LANE_COLOR);
  const EXTRA = { entity_graph: "이름 관계", other: "기타" };
  const laneName = (l) => EXTRA[l] || window.ArkismMemoryTime?.FOUND?.[l] || l;
  const fixed = (v, d = 3) => (Number.isFinite(v) ? Number(v).toFixed(d) : "—");
  const lanesOf = (parts) => LANE_ORDER.filter((l) => parts.lanes[l] > 0).concat(Object.keys(parts.lanes).filter((l) => !LANE_COLOR[l] && parts.lanes[l] > 0));

  // One result's score parts, from a search hit's explain or a trace result's parts. Older servers send only lane_ranks:
  // their parts are the plain reciprocal-rank credit 1/(60+rank), marked estimated.
  function partsOf(x) {
    const e = x?.explain, p = x?.parts;
    if (p && typeof p === "object") return { lanes: { ...(p.lanes || {}) }, fused: Number(p.fused) || 0, rerank: p.rerank, recency: p.recency, outcome: p.outcome, score: Number(x.score) || 0, estimated: false };
    if (!e) return null;
    let lanes = e.lane_scores, estimated = false;
    if (!lanes || typeof lanes !== "object") { estimated = true; lanes = Object.fromEntries(Object.entries(e.lane_ranks || {}).map(([l, r]) => [l, 1 / (60 + Number(r))])); }
    const fused = Number(e.fused_score) || Object.values(lanes).reduce((a, v) => a + v, 0);
    return { lanes: { ...lanes }, fused, rerank: e.rerank_score, recency: e.recency, outcome: e.outcome, score: Number(x.score) || 0, estimated };
  }

  // the lane that gave the most, and its share of the fused score
  function topLane(parts) {
    const best = lanesOf(parts).sort((a, b) => parts.lanes[b] - parts.lanes[a])[0];
    return best ? { lane: best, share: parts.fused > 0 ? parts.lanes[best] / parts.fused : 0 } : null;
  }

  // 왜 1위인가: the top result's biggest lane, and how far it is ahead of the second
  function whyFirst(results) {
    const a = results[0] && partsOf(results[0]);
    if (!a) return "";
    const lead = topLane(a);
    if (!lead) return "";
    const share = Math.round(lead.share * 100), name = laneName(lead.lane);
    const b = results[1] && partsOf(results[1]);
    if (!b) return `1위는 ${name} 점수가 가장 컸어요 (융합 점수의 ${share}%).`;
    const gap = a.score - b.score;
    return gap > 0 ? `1위는 ${name} 점수가 가장 컸고 (융합 점수의 ${share}%), 2위보다 ${fixed(gap)} 앞섰어요.` : `1위는 ${name} 점수가 가장 컸어요 (융합 점수의 ${share}%).`;
  }

  // one stacked bar: each lane's part as a width share of max (the biggest fused score on screen), so bars compare
  function bar(parts, max, { el }) {
    const track = el("div", "dbg-bar");
    for (const l of lanesOf(parts)) {
      const seg = el("i", "dbg-seg");
      seg.style.width = `${Math.max(0.5, (parts.lanes[l] / Math.max(max, 1e-9)) * 100)}%`;
      seg.style.background = LANE_COLOR[l] || LANE_COLOR.other;
      seg.title = `${laneName(l)} ${fixed(parts.lanes[l], 4)}`;
      track.append(seg);
    }
    return track;
  }

  // the factors after fusion, as small labelled numbers
  function factors(parts, { el }) {
    const row = el("div", "dbg-factors");
    const add = (label, v) => { if (Number.isFinite(v)) { const f = el("span", "dbg-factor"); f.append(el("span", "", label), el("b", "", fixed(v))); row.append(f); } };
    add("융합", parts.fused); add("다시 매김", parts.rerank); add("최근성 ×", parts.recency); add("결과 ×", parts.outcome); add("최종", parts.score);
    if (parts.estimated) row.append(el("small", "", "순위로 추정"));
    return row;
  }

  function legend(list, { el }) {
    const used = new Set(list.flatMap((p) => (p ? lanesOf(p) : [])));
    const box = el("div", "dbg-legend");
    for (const l of [...LANE_ORDER, ...[...used].filter((x) => !LANE_COLOR[x])].filter((x) => used.has(x))) {
      const k = el("span", "dbg-key"), dot = el("i", ""); dot.style.background = LANE_COLOR[l] || LANE_COLOR.other;
      k.append(dot, el("span", "", laneName(l))); box.append(k);
    }
    return box;
  }

  // result rows: rank, the memory's own words (never translated), the stacked bar and the factors
  function resultRows(results, deps, label = (r) => r.text || r.summary || r.id) {
    const parts = results.map(partsOf), max = Math.max(0, ...parts.map((p) => p?.fused || 0));
    if (!results.length) return [deps.el("p", "ov-win-empty", "찾은 기억이 없어요.")];
    return results.map((r, i) => {
      const row = deps.el("div", "ov-win-item dbg-result"), left = deps.el("div", "ov-win-item-l");
      const head = deps.el("div", "ov-win-item-t"), title = deps.el("span", "ov-win-item-title", String(label(r) || "")); title.setAttribute("data-no-i18n", "");
      head.append(deps.el("b", "dbg-rank", `${i + 1}위`), title); left.append(head);
      const p = parts[i];
      if (p) left.append(bar(p, max, deps), factors(p, deps));
      else left.append(deps.el("small", "", "점수 분해가 없어요"));
      row.append(left);
      return row;
    });
  }

  // recent recall traces, newest first: the query (or a note it was withheld), result count, latency and tokens
  function traceRows(items, deps, pick) {
    const list = (Array.isArray(items) ? items : []).filter((t) => t && typeof t.id === "string");
    if (!list.length) return [deps.el("p", "ov-win-empty", "아직 남은 검색 기록이 없어요.")];
    return list.map((t) => {
      const row = deps.el("button", "ov-win-item dbg-trace"); row.type = "button";
      const left = deps.el("div", "ov-win-item-l"), q = deps.el("span", "ov-win-item-title", t.query_withheld ? "비밀값이 있어 질문을 남기지 않았어요" : t.query || "—");
      if (!t.query_withheld) q.setAttribute("data-no-i18n", "");
      left.append(q, deps.el("small", "", deps.ago(t.created_at)));
      const side = deps.el("div", "ov-win-item-r");
      side.append(deps.el("span", "", `결과 ${(t.results || []).length}개`), deps.el("span", "", `${Number(t.latency_ms) || 0}ms`), deps.el("span", "", `토큰 ${Number(t.estimated_tokens) || 0}`));
      row.append(left, side);
      row.addEventListener("click", () => pick(t));
      return row;
    });
  }

  // deps: { el, button, request, query, scope(), ago, failText(error), memText?(id) }
  function mount(host, deps) {
    const { el, button } = deps;
    const form = el("form", "dbg-form"), input = el("input"), go = button("검색해 보기", "primary small");
    input.type = "search"; input.maxLength = 300; input.placeholder = "시험해 볼 질문"; input.setAttribute("aria-label", "시험해 볼 질문"); go.type = "submit";
    form.append(input, go);
    const why = el("p", "dbg-why"), legendBox = el("div"), results = el("div", "ov-win-list dbg-results");
    const traceHead = el("div", "ov-win-list-title", "최근 검색"), traces = el("div", "ov-win-list dbg-traces"), detail = el("div", "ov-win-list dbg-trace-detail");
    results.append(el("p", "ov-win-empty", "질문을 넣으면 결과마다 점수가 어디서 왔는지 보여 줘요."));
    host.append(form, why, legendBox, results, traceHead, traces, detail);
    let searchGen = 0, traceGen = 0;
    const fail = (box, e, again) => { box.replaceChildren(el("p", "ov-win-err", deps.failText(e))); if (again && e?.message !== "access_denied") box.append(button("다시 시도", "small", null, again)); };

    async function search(q) {
      const mine = ++searchGen;
      why.textContent = ""; legendBox.replaceChildren(); results.replaceChildren(el("p", "ov-win-empty", "찾는 중…")); go.disabled = true;
      try {
        const r = await deps.request("/v1/search", { method: "POST", body: JSON.stringify({ scope: deps.scope(), query: q, limit: 10, explain: true }) });
        if (mine !== searchGen) return;
        const items = Array.isArray(r?.items) ? r.items : [];
        results.replaceChildren(...resultRows(items, deps));
        why.textContent = whyFirst(items);
        legendBox.replaceChildren(legend(items.map(partsOf), deps));
        void loadTraces(); // the search just written may now be in the list
      } catch (e) {
        if (mine !== searchGen) return;
        fail(results, e, () => void search(q));
      } finally { if (mine === searchGen) go.disabled = false; }
    }
    form.addEventListener("submit", (ev) => { ev.preventDefault(); const q = input.value.trim(); if (q) void search(q); });

    function showTrace(t) {
      const items = (t.results || []).map((r) => ({ ...r, text: deps.memText?.(r.id) || r.id }));
      detail.replaceChildren(el("div", "ov-win-list-title", "이 검색의 점수"), ...resultRows(items, deps), legend(items.map(partsOf), deps));
    }
    async function loadTraces() {
      const mine = ++traceGen;
      if (!traces.children.length) traces.replaceChildren(el("p", "ov-win-empty", "불러오는 중…"));
      try {
        const r = await deps.request(`/v1/retrieval-traces?${deps.query({ kind: "recall", limit: 20 })}`);
        if (mine !== traceGen) return;
        traces.replaceChildren(...traceRows(r?.items, deps, showTrace));
      } catch (e) {
        if (mine !== traceGen) return;
        fail(traces, e, () => void loadTraces());
      }
    }
    const done = loadTraces();
    return { search, reload: loadTraces, done };
  }

  return { LANE_COLOR, partsOf, topLane, whyFirst, resultRows, traceRows, legend, mount };
})();
