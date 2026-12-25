// Two windows of the memory pipeline over the current page (overview-windows.js): 분석, what the last day found and why
// nothing new comes when it stopped, and 세션 기록. No screen of its own.
// Numbers come from data the app already loads (memories, candidates, the host's analysis run) and the session list
// (GET /v1/usage/sessions). A source that did not load leaves them unknown, not zero or stalled (#187).
window.ArkismOverview = (ctx) => {
  "use strict";
  const { state, request, query, ago } = ctx;
  const HOUR = 3600000;
  const num = (n) => Number(n || 0).toLocaleString("ko-KR");
  const time = (v) => { const t = new Date(v || 0).getTime(); return Number.isNaN(t) ? 0 : t; };

  const S = { sessions: null, total: 0, sums: null, at: 0, g: -1, loading: false, failed: false };
  const sessionLoads = globalThis.ArkismKeep.latest();
  async function loadSessions() {
    // the minute cache holds within one load; a reload (new generation) reads again, so a failed read is retried (#187)
    if (S.loading || (S.g === state.connection.generation && Date.now() - S.at < 60000)) return;
    S.loading = true;
    const ticket = sessionLoads.begin(), generation = state.connection.generation;
    let doc = null, failed = false;
    try { doc = await request(`/v1/usage/sessions?${query({ range: "7d", limit: 50 })}`); } catch { failed = true; }
    if (!ticket.live()) return; // reset() cleared S meanwhile
    S.loading = false;
    if (generation !== state.connection.generation) { void loadSessions(); return; } // reloaded meanwhile: read for the new load
    if (failed) { S.sessions = S.sessions || []; S.failed = true; }
    else { S.sessions = Array.isArray(doc?.items) ? doc.items : []; S.total = doc?.total || 0; S.sums = doc?.sums || null; S.failed = false; }
    S.at = Date.now(); S.g = generation;
  }
  // counts[i] = events in the clock hour slot i (0 = 23 hours ago, 23 = this hour so far), matching the HH:00 ticks.
  function slots(times) {
    const c = new Array(24).fill(0), base = new Date().setMinutes(0, 0, 0), now = Date.now();
    for (const t of times) { if (!t || t > now) continue; const d = t >= base ? 0 : Math.ceil((base - t) / HOUR); if (d < 24) c[23 - d]++; }
    return c;
  }
  const latest = (times) => Math.max(0, ...times);

  // 분석 as its window shows it: badge [words, tone], tiles [value, label], what each of the last 24 hours found, and row,
  // "r" for an hour with conversations it did not read.
  function analysis() {
    const failed = state.loadError || S.failed || ["memories", "candidates", "conflicted"].some((name) => state.listErrors?.[name]);
    const d = state.data, now = Date.now();
    const sessions = (S.sessions || []).map((s) => time(s.ended_at || s.started_at)).filter(Boolean);
    const found = [...(d.candidates || []), ...(d.conflicted || []), ...(d.memories || [])].map((m) => time(m.created_at)).filter(Boolean);
    const lastSession = latest(sessions), lastFound = latest(found), counts = slots(found);
    // the stall clock starts at the first session that ended after the last extraction (the oldest session if never extracted);
    // extraction runs on finished sessions, so a session that ended after it is still unprocessed even if it started before
    // a finished analysis run counts as progress even with no candidate: reading every session and keeping nothing is not a stall (#449)
    const mark = Math.max(lastFound, time(d.tools?.analysis_run?.last_done_at));
    const pending = mark ? sessions.filter((t) => t > mark) : sessions;
    const since = pending.length ? Math.min(...pending) : mark;
    // 분석 stops when sessions keep coming but nothing new became a candidate for 6 hours.
    const stalled = sessions.length > 0 && since > 0 && lastSession - since > 6 * HOUR && now - since > 6 * HOUR;
    const words = window.ArkismState.stallFor(Math.floor((now - since) / HOUR));
    const labels = [stalled ? "멈춘 시간" : "오늘 추출", "최근 24시간 추출", "마지막 추출"];
    if (failed) return { badge: ["알 수 없음", ""], tiles: labels.map((label) => ["—", label]), counts: counts.fill(0), row: counts.map(() => "") };
    const today = new Date().setHours(0, 0, 0, 0), row = slots(sessions).map((n, i) => (stalled && n && new Date().setMinutes(0, 0, 0) - (23 - i) * HOUR > since ? "r" : ""));
    // the last run failed (기억 추출 cannot run, or the run stopped on an error): 확인 필요 in plain words, not 정상
    const broken = stalled ? "" : window.ArkismHomeStart?.extractorIssue(d.tools)?.short || (d.tools?.analysis_run?.error ? "분석 실패" : "");
    return { badge: stalled ? [words.stopped, "r"] : broken ? [broken, "a"] : ["정상", ""], counts, row,
      tiles: [[stalled ? words.span : `${num(found.filter((t) => t >= today).length)}건`, labels[0]], [`${num(counts.reduce((a, b) => a + b, 0))}건`, labels[1]], [lastFound ? ago(lastFound) : "—", labels[2]]] };
  }

  let win = null;
  const windows = () => (win = win || window.ArkismOverviewWindows(ctx, { analysis, sessions: () => S.sessions || [], sessionsTotal: () => S.total || 0, sessionsSums: () => S.sums, reloadSessions: () => { S.at = 0; return loadSessions(); } }));
  // A window opens over the screen the person is on; a popped-out window (popup-drag.js) reopens itself the same way.
  window.addEventListener("arkism:open-overview-window", async (e) => {
    const { wide, args = [] } = e.detail || {};
    if (wide) { windows().wide(...args); return; }
    await loadSessions(); // 분석 is counted from the sessions too
    windows().open();
  });

  return {
    reset() { sessionLoads.cancel(); Object.assign(S, { sessions: null, total: 0, sums: null, at: 0, g: -1, loading: false, failed: false }); win?.reset(); },
    analysis
  };
};
