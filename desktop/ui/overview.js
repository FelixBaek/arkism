// The memory pipeline as stages (저장: 대화 저장·분석·분류·승인 대기 / 사용: 불러오기·사용 기록·쓰임 확인 / 드리밍) and the windows
// that show one stage, the sessions or an agent's change proposals. No screen of its own: a window opens over the current page.
// Numbers come from data the app already loads (memories, candidates, maintenance proposals, GET /v1/memory_usage, the
// host's memory_use report) and the session list (GET /v1/usage/sessions). A source that did not load leaves its stage unknown.
window.ArkismOverview = (ctx) => {
  "use strict";
  const { state, request, query, ago, go } = ctx;
  const HOUR = 3600000;
  const num = (n) => Number(n || 0).toLocaleString("ko-KR");
  const time = (v) => { const t = new Date(v || 0).getTime(); return Number.isNaN(t) ? 0 : t; };

  // ---------------------------------------------------------------- data
  const S = { sessions: null, total: 0, sums: null, cursor: "", at: 0, g: -1, loading: false, failed: false };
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
    else { S.sessions = Array.isArray(doc?.items) ? doc.items : []; S.total = doc?.total || 0; S.sums = doc?.sums || null; S.cursor = doc?.next_cursor || ""; S.failed = false; }
    S.at = Date.now(); S.g = generation;
  }
  // counts[i] = events in the clock hour slot i (0 = 23 hours ago, 23 = this hour so far), matching the HH:00 ticks.
  function slots(times) {
    const c = new Array(24).fill(0), base = new Date().setMinutes(0, 0, 0), now = Date.now();
    for (const t of times) { if (!t || t > now) continue; const d = t >= base ? 0 : Math.ceil((base - t) / HOUR); if (d < 24) c[23 - d]++; }
    return c;
  }
  const today = (t) => t >= new Date().setHours(0, 0, 0, 0);
  const latest = (times) => Math.max(0, ...times);
  // What each stage is counted from. A source that did not load leaves the stage unknown, not zero or stalled (#187).
  const NEEDS = { collect: ["sessions"], extract: ["memories", "candidates", "conflicted", "sessions"], classify: ["candidates", "conflicted"], review: ["candidates", "conflicted"],
    recall: ["memories", "usage"], trace: ["memories"], judge: ["memories"], dream: ["memories"] };
  const missing = () => state.loadError ? new Set(["memories", "candidates", "sessions"])
    : new Set([...Object.keys(state.listErrors || {}), ...(S.failed ? ["sessions"] : []), ...(state.usageDone ? [] : ["usage"])]);
  const unknownStage = (s) => ({ ...s, unknown: true, tone: "n", health: "o", note: "", big: "—", bigSub: "알 수 없음", small: "", smallSub: "", step: "알 수 없음",
    row: new Array(24).fill(""), counts: new Array(24).fill(0), tiles: s.tiles.map(([, label]) => ["—", label]), badge: ["알 수 없음", "n"] });

  function stages() {
    const d = state.data, now = Date.now();
    const sessions = (S.sessions || []).map((s) => time(s.ended_at || s.started_at)).filter(Boolean);
    const savedToday = S.sums?.today ?? sessions.filter(today).length; // the server counts every session, not the 50 loaded
    const waiting = [...(d.candidates || []), ...(d.conflicted || [])];
    const extracted = [...waiting, ...(d.memories || [])].map((m) => time(m.created_at)).filter(Boolean);
    const classified = waiting.map((m) => time(m.classification?.at)).filter(Boolean);
    const unclassified = waiting.filter((m) => !m.classification);
    // the server totals when only the first page of candidates is loaded (#188); the loaded rows otherwise
    const wt = state.waitingTotals, paged = wt && wt.total > waiting.length;
    // 새 기억 확인 counts what Home and the memory page count; 서로 다른 기억 has its own tab there
    const fresh = d.candidates || [], counted = ctx.newMemories?.(), nWait = counted?.n ?? fresh.length, waitText = counted?.text ?? num(nWait), nUnclassified = paged && wt.unclassified !== null ? wt.unclassified : unclassified.length;
    const recalls = [...(state.usage?.values?.() || [])];
    const recallTimes = recalls.map((u) => time(u.last)).filter(Boolean);
    const w = d.tools?.memory_use || null, reported = time(d.tools?.collected_at);
    const proposals = (d.maintenance || []).map((p) => time(p.created_at)).filter(Boolean);
    const nProp = (d.maintenance || []).length; // a proposal without created_at still counts
    const lastSession = latest(sessions), lastExtract = latest(extracted);
    // the stall clock starts at the first session that ended after the last extraction (the oldest session if never extracted);
    // extraction runs on finished sessions, so a session that ended after it is still unprocessed even if it started before
    // a finished analysis run counts as progress even with no candidate: reading every session and keeping nothing is not a stall (#449)
    const mark = Math.max(lastExtract, time(d.tools?.analysis_run?.last_done_at));
    const pending = mark ? sessions.filter((t) => t > mark) : sessions;
    const since = pending.length ? Math.min(...pending) : mark;
    // 분석 stops when sessions keep coming but nothing new became a candidate for 6 hours.
    const stalled = sessions.length > 0 && since > 0 && lastSession - since > 6 * HOUR && now - since > 6 * HOUR;
    const stalledHours = Math.floor((now - since) / HOUR);
    const rate = w?.injections ? Math.round((w.used / w.injections) * 100) : null;
    const kept = ctx.kept?.() || [], tidy = (d.memories || []).filter((m) => { const u = w?.items?.find((x) => x.id === m.id); return u && u.injected >= 3 && !u.used && !kept.includes(m.id); }).length;
    const oldest = fresh.length ? Math.min(...fresh.map((m) => time(m.created_at)).filter(Boolean)) : 0;
    const days = oldest ? Math.floor((now - oldest) / 86400000) : 0;

    const row = (times, tone) => slots(times).map((n) => (n ? tone : ""));
    const extractRow = row(extracted, "n");
    if (stalled) slots(sessions).forEach((n, i) => { if (n && new Date().setMinutes(0, 0, 0) - (23 - i) * HOUR > since) extractRow[i] = "r"; });
    const classRow = row(classified, "n"); slots(unclassified.map((m) => time(m.created_at))).forEach((n, i) => { if (n && !classRow[i]) classRow[i] = "d"; });
    const waitRow = row(fresh.map((m) => time(m.created_at)), "a");
    const reportRow = row(reported ? [reported] : [], "n");

    const n24 = (arr) => num(slots(arr).reduce((x, y) => x + y, 0));
    const todayCount = (arr) => arr.map((m) => time(m.created_at)).filter(today).length;
    const stallWords = window.ArkismState.stallFor(stalledHours);
    // the last run failed (기억 추출 cannot run, or the run stopped on an error): 확인 필요 in plain words, not 정상
    const runIssue = window.ArkismHomeStart?.extractorIssue(d.tools), runFailed = stalled ? "" : runIssue?.short || (d.tools?.analysis_run?.error ? "분석 실패" : "");
    const BADGE = { collect: [lastSession ? "정상" : "기록 없음", "n"], extract: stalled ? [stallWords.stopped, "r"] : runFailed ? [runFailed, "a"] : ["정상", "n"],
      classify: [nUnclassified ? `대기 ${num(nUnclassified)}` : "모두 분류됨", "n"], review: [nWait ? `${waitText}건` : "비어 있음", nWait ? "a" : "n"],
      recall: ["정상", "n"], trace: [reported ? "정상" : "보고 없음", "n"], judge: [tidy ? `확인 전 ${tidy}` : "확인 끝", "n"], dream: [nProp ? `제안 ${nProp}` : "제안 없음", "n"] };
    const TILES = {
      collect: [[`${num(savedToday)}건`, "오늘 저장"], [lastSession ? ago(lastSession) : "—", "마지막 저장"], [`${num(S.total)}건`, "최근 7일"]],
      extract: [[stalled ? stallWords.span : `${num(extracted.filter(today).length)}건`, stalled ? "멈춘 시간" : "오늘 추출"], [`${n24(extracted)}건`, "최근 24시간 추출"], [lastExtract ? ago(lastExtract) : "—", "마지막 추출"]],
      classify: [[`${num(nUnclassified)}건`, "대기"], [classified.length ? ago(latest(classified)) : "—", "마지막 처리"], [`${n24(classified)}건`, "최근 24시간 분류"]],
      review: [[`${waitText}건`, "대기"], [oldest ? (days ? `${days}일` : ago(oldest)) : "—", "제일 오래된 것"], [`${num(todayCount(fresh))}건`, "오늘 들어온 것"]],
      recall: [[`${num(recalls.reduce((a, u) => a + (u.d7 || 0), 0))}회`, "최근 7일 불러오기"], [recallTimes.length ? ago(latest(recallTimes)) : "—", "마지막"], [`${num(recalls.filter((u) => u.d7 > 0).length)}개`, "7일 안에 불러온 기억"]],
      trace: [[reported ? ago(reported) : "—", "마지막 기록"], [w ? `${num(w.sessions)}` : "—", w ? `세션 · ${w.days}일` : "보고 없음"], [rate === null ? "—" : `${rate}%`, "쓰인 비율"]],
      judge: [[`${num(tidy)}건`, "확인할 기억"], [rate === null ? "—" : `${rate}%`, "답에 쓰인 비율"], [w ? `${num(w.injections)}회` : "—", "건넨 횟수"]],
      dream: [[`${num(nProp)}건`, "정리 제안"], [nProp ? ago(latest(proposals)) : "—", "마지막 제안"], [`${num((d.maintenance || []).filter((p) => p.maintenance?.type === "contradiction").length)}건`, "충돌 제안"]]
    };
    // dot health — n 아직 시작 전 (grey) · g 정상 · y 곧 확인 · o 확인 필요 · r 멈춤: none yet n, last event <24h g, <3d y, older o (불러오기 <7d y); waiting work: none g, 분류 <6h y else o, 승인 <3d y else o, 쓰임 확인·드리밍 y; 분석 멈춤 r
    const age = (t, yMax = 3 * 24 * HOUR) => !t ? "n" : now - t < 24 * HOUR ? "g" : now - t < yMax ? "y" : "o";
    const oldestUnclassified = unclassified.length ? Math.min(...unclassified.map((m) => time(m.created_at) || now)) : 0;
    const HEALTH = { collect: age(lastSession), extract: stalled ? "r" : runFailed ? "o" : age(lastExtract), classify: !unclassified.length ? "g" : now - oldestUnclassified < 6 * HOUR ? "y" : "o",
      review: !fresh.length ? "g" : now - oldest < 3 * 24 * HOUR ? "y" : "o", recall: age(latest(recallTimes), 7 * 24 * HOUR), trace: age(reported),
      judge: !w ? "n" : tidy ? "y" : "g", dream: nProp ? "y" : "g" };
    const gone = missing();
    const withItems = (list) => list.map((s) => ({ ...s, tiles: TILES[s.key], badge: BADGE[s.key], health: HEALTH[s.key] }))
      .map((s) => (NEEDS[s.key].some((n) => gone.has(n)) ? unknownStage(s) : s));
    return withItems([
      { key: "collect", group: "save", label: "대화 저장", tone: "n", note: ago(lastSession),
        big: `${num(savedToday)}건`, bigSub: "오늘", step: lastSession ? ago(lastSession) : "기록 없음",
        row: row(sessions, "n"), counts: slots(sessions), open: () => windows().wide("sessions") },
      { key: "extract", group: "save", label: "분석", tone: stalled ? "r" : "n",
        big: stalled ? stallWords.span : `${num(extracted.filter(today).length)}건`, bigSub: stalled ? "멈춘 시간" : "오늘 추출",
        small: stalled ? `${num(slots(extracted).reduce((a, b) => a + b, 0))}건` : ago(lastExtract), smallSub: stalled ? "최근 24시간" : "마지막 추출",
        step: stalled ? stallWords.stopped : lastExtract ? ago(lastExtract) : "기록 없음",
        row: extractRow, counts: slots(extracted), open: () => windows().wide("sessions") },
      { key: "classify", group: "save", label: "분류", tone: "n",
        big: `${num(nUnclassified)}건`, bigSub: "대기", small: classified.length ? ago(latest(classified)) : "—", smallSub: "마지막 처리",
        step: nUnclassified ? `대기 ${num(nUnclassified)}` : "모두 분류됨", row: classRow, counts: slots(classified), open: () => go("memories", "candidate") },
      { key: "recall", group: "use", label: "불러오기", tone: "n",
        big: `${num(recalls.reduce((a, u) => a + (u.d7 || 0), 0))}회`, bigSub: "최근 7일", small: recallTimes.length ? ago(latest(recallTimes)) : "—", smallSub: "마지막",
        step: recallTimes.length ? ago(latest(recallTimes)) : "기록 없음", row: row(recallTimes, "n"), counts: slots(recallTimes), open: () => go("usage") },
      { key: "trace", group: "use", label: "사용 기록", tone: "n",
        big: reported ? ago(reported) : "—", bigSub: "마지막 기록", small: w ? `${num(w.sessions)}` : "—", smallSub: w ? `세션 · ${w.days}일` : "보고 없음",
        step: reported ? ago(reported) : "보고 없음", row: reportRow, counts: slots(reported ? [reported] : []), open: () => go("usage") },
      { key: "judge", group: "use", label: "잘 쓰이나 확인", tone: "n",
        big: `${num(tidy)}건`, bigSub: "확인할 기억", small: rate === null ? "—" : `${rate}%`, smallSub: "답에 쓰인 비율",
        step: tidy ? `대기 ${num(tidy)}` : "확인 끝", row: new Array(24).fill(""), counts: new Array(24).fill(0), open: () => go("memories", "idle") },
      { key: "dream", group: "dream", label: "정리하는 중", tone: "n",
        big: `${num(nProp)}건`, bigSub: "정리 제안", small: nProp ? ago(latest(proposals)) : "—", smallSub: "마지막 제안",
        step: nProp ? `제안 ${num(nProp)}` : "제안 없음", row: row(proposals, "n"), counts: slots(proposals), open: () => go("memories", "proposals") },
      { key: "review", group: "approve", label: "새 기억 확인", tone: nWait ? "a" : "n",
        big: `${waitText}건`, bigSub: "대기 중", small: oldest ? (days ? `${days}일` : ago(oldest)) : "—", smallSub: "제일 오래된 것",
        step: `${waitText}건`, row: waitRow, counts: slots(fresh.map((m) => time(m.created_at))), open: () => go("memories", "candidate") }
    ]);
  }

  // ---------------------------------------------------------------- windows
  let win = null;
  const windows = () => (win = win || window.ArkismOverviewWindows(ctx, { stages, sessions: () => S.sessions || [], sessionsTotal: () => S.total || 0, sessionsSums: () => S.sums, reloadSessions: () => { S.at = 0; return loadSessions(); } }));
  // A window opens over the screen the person is on; a popped-out window (popup-drag.js) reopens itself the same way.
  window.addEventListener("arkism:open-overview-window", async (e) => {
    const { key, expanded, wide, args = [] } = e.detail || {};
    if (wide) { windows().wide(wide, ...args); return; }
    await loadSessions(); // a stage is counted from the sessions too
    windows().open(key, expanded);
  });

  return {
    reset() { sessionLoads.cancel(); Object.assign(S, { sessions:null,total:0,sums:null,cursor:"",at:0,g:-1,loading:false,failed:false }); win?.reset(); },
    stages,
    proposals: () => windows().proposals(), // memoryList.checkCounts: 정리 제안 waiting in the review window
    usageChanged: () => win?.usageChanged() // app.js loadUsage: an open 사용량 window shows the result
  };
};
