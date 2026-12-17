// 타임머신: two helpers for 기억 › 지난 기억 › 그 시각 상태 (memory-time.js). A day slider over the space's range sets the
// as-of time and runs POST /v1/memories/at for that day, and a chosen memory shows its 바뀐 순서 (supersedes / superseded_by
// from GET /v1/memories/{id}/lineage, followed a few hops each way) as a small horizontal timeline that marks the version
// valid at the chosen time. Only reads. Memory text is the person's data and is never translated.
window.ArkismTimeMachine = (() => {
  "use strict";
  const DAY = 86400000, MAX_DAYS = 3660, HOPS = 6;
  const ms = (v) => { const t = Date.parse(v || ""); return Number.isFinite(t) ? t : NaN; };
  const pad = (n) => String(n).padStart(2, "0");
  // a datetime-local value ("YYYY-MM-DDTHH:mm") in the viewer's zone
  const local = (t) => { const d = new Date(t); return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`; };

  // The slider's days: from the oldest known memory (created_at, else effective_at) to now; 30 days when nothing is known,
  // at most about ten years.
  function rangeOf(memories, now = Date.now()) {
    let first = now;
    for (const m of Array.isArray(memories) ? memories : []) { const t = ms(m?.created_at) || ms(m?.effective_at); if (t < first) first = t; }
    const days = Math.min(MAX_DAYS, Math.max(1, Math.ceil((now - first) / DAY) || 30));
    return { from: now - days * DAY, to: now, days };
  }
  // the moment a slider step stands for: the end of that day, or now for the last step
  function atStep(range, i) {
    const n = Math.max(0, Math.min(range.days, Math.round(Number(i) || 0)));
    if (n >= range.days) return local(range.to);
    const d = new Date(range.from + n * DAY); d.setHours(23, 59, 0, 0);
    return local(Math.min(d.getTime(), range.to));
  }
  function stepOf(range, value) {
    const t = ms(value);
    if (!Number.isFinite(t)) return range.days;
    return Math.max(0, Math.min(range.days, Math.floor((t - range.from) / DAY)));
  }

  // A version's validity: from effective_at (else created_at) to expires_at, else to the next version's start.
  const startOf = (r) => ms(r?.effective_at) || ms(r?.created_at) || 0;
  function chainOf(current, records) {
    const byId = new Map();
    for (const r of [current, ...(records || [])]) if (r?.id && !byId.has(r.id)) byId.set(r.id, r);
    const rows = [...byId.values()].map((r) => ({ id: r.id, text: r.text || r.summary || "", from: startOf(r), to: ms(r.expires_at) || 0, status: r.status || "", current: r.id === current?.id }));
    rows.sort((a, b) => a.from - b.from);
    rows.forEach((r, i) => { if (!r.to && i < rows.length - 1) r.to = rows[i + 1].from; });
    return rows;
  }
  // which row was valid at t: the last one that started by t and had not ended
  function validAt(rows, t) {
    let hit = -1;
    rows.forEach((r, i) => { if (r.from <= t && (!r.to || t < r.to)) hit = i; });
    return hit;
  }

  // Follow superseded_by forward and supersedes back from one memory, at most HOPS lineage reads each way.
  async function walk(id, lineageOf) {
    const seen = new Map(), queue = [[id, 0]];
    let reads = 0;
    while (queue.length && reads < HOPS * 2) {
      const [at, depth] = queue.shift();
      let lin;
      try { lin = await lineageOf(at); reads++; } catch (e) { if (at === id) throw e; continue; }
      for (const l of Array.isArray(lin?.links) ? lin.links : []) {
        if (!["supersedes", "superseded_by"].includes(l?.relation) || !l.record?.id || seen.has(l.record.id) || l.record.id === id) continue;
        seen.set(l.record.id, l.record);
        if (depth + 1 < HOPS) queue.push([l.record.id, depth + 1]);
      }
    }
    return [...seen.values()];
  }

  // deps: { el, day(t) → text }
  function slider(range, value, deps, onPick) {
    const box = deps.el("div", "tm-slider"), input = deps.el("input"), label = deps.el("span", "tm-slider-day");
    input.type = "range"; input.min = "0"; input.max = String(range.days); input.step = "1"; input.value = String(stepOf(range, value));
    input.setAttribute("aria-label", "날짜 고르기");
    const show = () => { label.textContent = deps.day(ms(atStep(range, input.value))); };
    show();
    input.addEventListener("input", show);
    input.addEventListener("change", () => onPick(atStep(range, input.value)));
    box.append(deps.el("small", "", deps.day(range.from)), input, deps.el("small", "", "지금"), label);
    return box;
  }

  // the 바뀐 순서 strip: one stop per version, oldest first; the one valid at asOf is marked
  function chainView(rows, asOf, deps, open) {
    const box = deps.el("section", "section tm-chain");
    box.append(deps.el("h3", "", "바뀐 순서"));
    if (rows.length < 2) { box.append(deps.el("p", "meta", "이 기억은 다른 판으로 바뀐 적이 없어요.")); return box; }
    const strip = deps.el("ol", "tm-chain-list"), at = validAt(rows, ms(asOf));
    rows.forEach((r, i) => {
      const stop = deps.el("li", `tm-stop${i === at ? " at" : ""}${r.current ? " current" : ""}`);
      const b = deps.el("button", "tm-stop-btn"); b.type = "button";
      const t = deps.el("span", "tm-stop-text", r.text || r.id); t.setAttribute("data-no-i18n", "");
      b.append(deps.el("small", "", r.from ? deps.day(r.from) : "—"), t);
      if (i === at) b.append(deps.el("span", "tm-stop-tag", "그 시각"));
      else if (r.current) b.append(deps.el("span", "tm-stop-tag", "고른 기억"));
      b.setAttribute("aria-current", String(i === at));
      if (open) b.addEventListener("click", () => open(r.id));
      stop.append(b); strip.append(stop);
    });
    box.append(strip);
    return box;
  }

  return { rangeOf, atStep, stepOf, chainOf, validAt, walk, slider, chainView };
})();
