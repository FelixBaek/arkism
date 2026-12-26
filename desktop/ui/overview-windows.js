// Two windows over the current page (overview.js opens them): 분석, why new memories arrive or not and its last run, and
// 세션 기록, the conversations the server keeps, whose detail reads the archived dialogue itself.
// Everything shown comes from data the app already loaded or a documented read API; a field the server does not have is left out.
window.ArkismOverviewWindows = (ctx, env) => {
  "use strict";
  const { state, el, button, request, query, ago, go, saveFile } = ctx;
  const HOUR = 3600000;
  const num = (n) => Number(n || 0).toLocaleString("ko-KR");
  const loc = () => globalThis.ArkismI18n?.locale() || "ko-KR"; // dates follow the screen language
  const time = (v) => { const t = new Date(v || 0).getTime(); return Number.isNaN(t) ? 0 : t; };
  const KIND = { user: "선호", decision: "결정", lesson: "교훈", procedural: "작업 규칙", episodic: "기록", semantic: "사실" }; // the words of KINDS in app.js
  const kind = (k) => KIND[k] || k || "기억";
  // a kind's tag in its colour, shared with the 기억 page's 그래프 view
  const { KIND_COLOR } = window.ArkismMemoryBubbles;
  function kindTag(k) {
    const t = el("span", "ov-win-tag", kind(k));
    if (KIND[k]) { t.classList.add("ov-tag-k"); t.style.setProperty("--tag", KIND_COLOR[k]); }
    return t;
  }
  const D = () => state.data;
  const tr = (x) => window.ArkismI18n?.translate(x) || x;
  let redraw = null, redrawing = false; // redraw: draws the open window again once something it asked for has arrived
  const tag = (m, p) => (m.tags || []).find((t) => t.startsWith(p))?.slice(p.length) || "";
  const clip = (t, n = 80) => (t.length > n ? `${t.slice(0, n)}…` : t);

  let dlg = null;
  // a list drawn again after a key press on one of its rows: the picked row takes the focus back, or Tab starts over
  const rowFocused = () => !!document.activeElement?.matches?.(".ov-wide-row") && !!dlg?.contains(document.activeElement);
  const focusRow = () => dlg?.querySelector(".ov-wide-row.on")?.focus({ preventScroll: true });
  function modal(cls) {
    // the same window drawn again (a row click): keep where each list was scrolled, or it jumps to the top
    const same = !!dlg?.classList.contains(cls);
    const kept = same ? [...dlg.querySelectorAll("*")].filter((e) => e.scrollTop > 0 && typeof e.className === "string" && e.className).map((e) => [e.className, [...dlg.getElementsByClassName(e.className.split(" ")[0])].indexOf(e), e.scrollTop]) : [];
    const pageY = window.scrollY, onRow = same && rowFocused();
    dlg?.close();
    if (onRow) requestAnimationFrame(focusRow);
    if (kept.length || pageY) requestAnimationFrame(() => {
      if (pageY && window.scrollY !== pageY) window.scrollTo(0, pageY);
      for (const [name, i, top] of kept) { const e = dlg?.getElementsByClassName(name.split(" ")[0])[i]; if (e) e.scrollTop = top; }
    });
    const d = el("dialog", `crew-dialog ov-win ${cls}`);
    d.addEventListener("close", () => { d.remove(); if (dlg === d) dlg = null; });
    document.body.append(d); dlg = d; redraw = null;
    d.showModal();
    return d;
  }
  // how a separate window reopens this one when it is dragged out of the app (popup-drag.js; overview.js listens)
  const recipe = (d, detail) => { if (d) { Object.assign(d.dataset, { popout: JSON.stringify({ event: "arkism:open-overview-window", detail }), popoutTitle: tr("기억 처리") }); } };
  function row(m, meta) {
    const r = el("div", "ov-win-item"), left = el("div", "ov-win-item-l"), t = el("div", "ov-win-item-t");
    t.append(kindTag(m.kind), el("span", "ov-win-item-title", m.text)); left.append(t, el("small", "", meta)); r.append(left);
    return r;
  }

  // The session list owns its query/cursor. Closing the window or changing connection
  // invalidates publication; "more" is the only operation that opens another page.
  function pagedWindow(d, path, filters, paint) {
    const generation = state.connection.generation;
    const pages = ctx.remoteCollection((body, page) => request(`${path}?${query({ ...body, limit: page.limit, ...(page.cursor ? { cursor: page.cursor } : {}) })}`));
    let active = "";
    const loads = globalThis.ArkismKeep.latest();
    async function load(more = false) {
      const epoch = loads.begin();
      try { await pages.load(filters(), more); } catch { /* snapshot retains the rows and retry state */ }
      if (epoch.live() && d.isConnected && generation === state.connection.generation) paint();
    }
    function snapshot() {
      const body = filters(), key = JSON.stringify(body);
      if (key !== active) { active = key; void load(); }
      return pages.snapshot(body);
    }
    function footer(host) {
      const snap = snapshot();
      // an empty list already says 불러오는 중… itself, so the note would repeat it (#182)
      if (!snap.loading || snap.items.length) host.append(el("p", "ov-wide-foot-note", snap.loading ? "불러오는 중…" : snap.error ? `불러오지 못했어요 (${globalThis.ArkismFailure.words(snap.error)}).` : snap.total == null ? `${num(snap.items.length)}개` : `${num(snap.items.length)} / ${num(snap.total)} · 전체에서 검색·정렬`));
      if (snap.cursor || snap.error) { const b = button(snap.error ? "다시 시도" : "더 보기", "small", null, () => load(true)); b.disabled = snap.loading; host.append(b); }
    }
    d.addEventListener("close", () => { loads.cancel(); pages.reset(); });
    return { snapshot, footer };
  }

  // one message of an archived dialogue; mark: words to underline (returns the line and the underline, if any): the person on the right, the agent (by its name when known) on the left, anything else muted; its own time when recorded
  function msgLine(m, mark, agent = "", prev = null) {
    const kind = m.role === "user" ? "user" : m.role === "assistant" ? "assistant" : "sys";
    const b = el("div", `ss-msg ${kind}`), p = el("p", "", m.text); p.dataset.noI18n = "";
    const at = mark ? m.text.indexOf(mark) : -1; let hit = null;
    if (at >= 0) { hit = el("mark", "ss-hit", mark); hit.dataset.noI18n = ""; p.replaceChildren(m.text.slice(0, at), hit, m.text.slice(at + mark.length)); }
    const who = el("b", "", kind === "user" ? "사용자" : kind === "sys" ? m.role || "기타" : agent ? SL.label(agent) : "에이전트"), stamp = SL.msgTime(m.at, prev?.at, loc());
    if (stamp) { const tm = el("time", "", stamp); tm.dateTime = m.at; tm.dataset.noI18n = ""; who.append(tm); }
    b.append(who, p); if (m.truncated) b.append(el("small", "ss-note", "길어서 앞부분만 보여요."));
    return [b, hit];
  }

  const waiting = () => [...D().candidates, ...(D().conflicted || [])].sort((a, b) => time(a.created_at) - time(b.created_at));

  // ------------------------------------------------------------ 대화 저장 · 분석 summaries (read-only; each read once per connection)
  const once = new Map(); // key → { g, v, err }: a failed read stays failed until the connection or scope changes (no retry loop on redraw)
  function readOnce(k, get) {
    const g = state.connection.generation, hit = once.get(k);
    if (hit?.g === g) return hit;
    const e = { g, v: undefined, err: null }; once.set(k, e);
    e.p = get().then((v) => { e.v = v; }, (er) => { e.err = er; }).then(() => { if (dlg?.isConnected) redraw?.(); });
    return e;
  }
  const barList = (pairs, max = Math.max(1, ...pairs.map(([, n]) => n))) => { const box = el("div", "ov-detail-bars"); for (const [a, n, tagged] of pairs) { const p = el("div", "ov-detail-bar"), track = el("i"), fill = el("b"), line = el("p", ""); fill.style.width = `${Math.round((n / max) * 100)}%`; if (tagged) fill.style.background = KIND_COLOR[tagged] || ""; track.append(fill); line.append(el("span", "", a), el("strong", "", `${num(n)}`)); p.append(line, track); box.append(p); } return box; };
  const block = (title, ...nodes) => { const b = el("div", "ov-win-chart ov-sum"); b.append(el("div", "ov-win-chart-title", title), ...nodes); return b; };
  const cellRow = (pairs) => { const c = el("div", "ov-win-cells ov-sum-cells"); for (const [l, v] of pairs) { const x = el("div", "ov-win-cell"); x.append(el("small", "", l), el("strong", "", v)); c.append(x); } return c; };
  // 마지막 분석: the host's last capture drain that touched a job (agent_tools.analysis_run, #449), its reason in words and what to do
  const RUN_WHY = { session_batch_wait: "대화가 끝나고 5분 쉬면 분석해요", archive_prompt_pending: "대화 원문이 보관되기를 기다려요",
    session_archive_private_skipped: "비공개로 표시한 대화라 건너뛰었어요", capture_policy_pending: "저장 정책 승인을 기다려요",
    session_batch_parent_pending: "같은 대화의 앞 묶음을 기다려요", 429: "모델 사용 한도에 걸려 1시간 뒤 다시 해요",
    401: "서버가 분석 요청을 거부했어요 (로그인 만료)", 403: "서버가 분석 요청을 거부했어요 (권한 없음)",
    session_model_budget_wait: "정해 둔 모델 사용 한도를 다 써서 기다려요", archive_prompt_expired: "대화 원문이 7일 안에 오지 않아 분석하지 못했어요",
    archive_prompt_ambiguous: "한 대화에 같은 문장이 여러 번 있어 어느 것인지 정하지 못했어요", archive_evidence_unavailable: "서버에서 대화 원문을 확인하지 못했어요. 다음 분석 때 다시 해요",
    capture_origin_invalid: "어느 에이전트의 대화인지 알 수 없어요. Arkism을 업데이트해 주세요" };
  const runWhy = (code) => RUN_WHY[code] || (/^(URLError|TimeoutError|unavailable|408|5\d\d)$/.test(code) ? "서버에 연결하지 못했어요. 다음 분석 때 저절로 다시 해요"
    : /_private_/.test(code) ? "비공개 내용이 있어 분석하지 않았어요" : "분석하지 못했어요. 계속되면 설정 › 더 보기 › 정보 › 문제 해결에서 점검해 주세요");
  const RUN_CMD = "/srv/arkism/bin/arkism doctor"; // every server has it, whatever starts its jobs
  // why a run stopped or failed, one line per sentence (each is translated on its own); the code goes only under 자세히
  function whyBox(lines, code) {
    const l = el("div", "ov-sum-why"), more = el("details", "ov-recall-more");
    l.append(el("small", "", "이유"), ...lines.map((x) => { const p = el("p", ""); p.append(el("span", "", x)); return p; }));
    more.append(el("summary", "", "자세히"), el("p", "mono", code));
    return code ? [l, more] : [l];
  }
  // 기억 추출 failures (home-start.js extractorIssue): the sentence and one button
  function extractorWhy(issue) {
    const [l, ...more] = whyBox([issue.title, issue.text], issue.code);
    const to = (tab) => (e) => { e.target.closest("dialog")?.close(); state.settingsTab = tab; go("settings"); };
    const act = issue.action === "login" ? button("로그인하기", "small primary ov-win-act", null, to("agents"))
      : issue.action === "model" ? button("다른 모델 고르기", "small primary ov-win-act", null, to("roles"))
        : button("다시 시도", "small primary ov-win-act", null, () => void ctx.reload?.()); // reads the next run's result
    return [l, act, ...more];
  }
  const note = (a, b) => { const n = el("div", "ov-win-note ov-win-note-r"); n.append(el("strong", "", a), el("span", "", b)); return n; };
  function runBox(stopped) {
    const run = D().tools?.analysis_run, box = block("마지막 분석");
    const copy = () => { const b = button("명령 복사", "ghost small", null, () => Promise.resolve().then(() => b.ownerDocument.defaultView.navigator.clipboard.writeText(RUN_CMD)).then(() => { b.textContent = "복사했어요"; }, () => { b.textContent = "복사하지 못했어요"; })); return b; };
    const stale = !run || Date.now() - time(run.at) > 2 * HOUR; // drain runs every minute; with conversations waiting, two hours means no run
    if (!run) box.append(el("p", "ov-win-empty", "서버가 아직 분석 결과를 보고하지 않았어요."));
    else {
      box.append(cellRow([["마지막 실행", ago(time(run.at))], ["본 대화", `${num(run.jobs)}개`], ["끝남", `${num(run.done)}개`], ["대기", `${num(run.waiting)}개`],
        ["건너뜀·보류·실패", `${num(run.dropped + run.parked + run.failed)}개`], ["새 후보", `${num(run.candidates)}건`]]));
      const code = run.error || run.reason, issue = window.ArkismHomeStart?.extractorIssue(D().tools);
      if (issue) box.append(...extractorWhy(issue));
      else if (code) box.append(...whyBox([runWhy(code)], run.failed || run.error || !RUN_WHY[code] ? code : ""));
      box.append(cellRow([["마지막으로 분석을 끝낸 때", run.last_done_at ? ago(time(run.last_done_at)) : "—"], ["그때 나온 후보", run.last_done_at ? `${num(run.last_done_candidates)}건` : "—"]]));
    }
    const auth = /^40[13]$/.test(run?.error || run?.reason || "");
    const why = stopped && note(`${stopped}이에요`, auth ? "서버가 분석 요청을 거부했어요. 에이전트 로그인을 확인해 주세요." : stale ? (state.mode === "local" ? "최근 2시간 동안 분석이 돌지 않았어요. Arkism 앱이 켜져 있는 동안에만 분석해요. 설정 › 더 보기 › 정보 › 문제 해결에서 점검해 주세요." : "최근 2시간 동안 서버의 분석이 돌지 않았어요. 서버에서 아래 명령으로 이유를 확인하고, 예약 작업(arkism capture drain)이 켜져 있는지 봐 주세요.") : "분석은 돌고 있지만 대화가 끝나지 않았거나 기다리는 중이에요.");
    if (auth) box.append(button("에이전트 설정 열기", "ghost small", null, (e) => { e.target.closest("dialog")?.close(); state.settingsTab = "agents"; go("settings"); }));
    else if (stopped && stale && state.mode !== "local") { const r = el("div", "ov-sum-cmd"); r.append(el("code", "", RUN_CMD), copy()); box.append(r); }
    return why ? [why, box] : [box];
  }
  // the 7-day total from the server, not the 50 rows one page holds (owner: exact counts)
  // messages and tokens over every 7-day session when the server sums them (an older server: the loaded rows)
  const msgSum = (ses) => env.sessionsSums?.()?.messages ?? ses.reduce((a, x) => a + (x.messages || 0), 0);
  const seenLine = (ses) => { const t = env.sessionsTotal?.() || 0; return t <= ses.length ? `최근 대화 ${num(ses.length)}개` : env.sessionsSums?.() ? `최근 7일 대화 ${num(t)}개` : `최근 7일 대화 ${num(t)}개 중 최근 ${num(ses.length)}개`; };
  // the bars sort the loaded rows by state; say so when the sentence above counts more
  const barsNote = (ses) => ((env.sessionsTotal?.() || 0) > ses.length && env.sessionsSums?.() ? [el("p", "ov-win-empty", `막대는 최근 대화 ${num(ses.length)}개 기준이에요.`)] : []);
  // 분석: what went in (the 7-day sessions and their messages) and what came out (candidates by kind, and how each ended)
  function analysisBox() {
    const ses = env.sessions(), st = ses.map(sessionState), wk = Date.now() - 7 * 24 * HOUR;
    const n = { ok: st.filter((x) => x.tone === "ok").length, wait: st.filter((x) => x.tone === "wait").length };
    const inBox = block("분석한 대화", el("p", "ov-sum-line", `${seenLine(ses)}, 메시지 ${num(msgSum(ses))}개를 봤어요.`),
      barList([["후보가 나온 대화", n.ok], ...(n.wait ? [["분석 기다리는 대화", n.wait]] : []), ["후보가 안 나온 대화", ses.length - n.ok - n.wait]], Math.max(1, ses.length)), ...barsNote(ses));
    const rej = readOnce("rejected", () => request(`/v1/memory_candidates?${query({ ...state.around, status: "rejected", created_from: new Date(wk).toISOString(), limit: 100 })}`));
    const rejected = rej.v?.items || [], pending = waiting(), approved = D().memories.filter((m) => tag(m, "event_id:") && time(m.created_at) >= wk);
    const kinds = {}; for (const m of [...pending, ...approved, ...rejected]) kinds[m.kind] = (kinds[m.kind] || 0) + 1;
    const out = [...pending, ...approved, ...rejected].length, dup = pending.filter((c) => c.classification?.dup_hint).length, clash = pending.filter((c) => c.conflict_id || c.status === "conflicted").length;
    const outBox = block("나온 것", ...(out ? [barList(Object.entries(kinds).sort((a, b) => b[1] - a[1]).map(([k, c]) => [kind(k), c, k]))] : [el("p", "ov-win-empty", "아직 나온 후보가 없어요.")]),
      cellRow([["검토 대기", `${num(pending.length)}건`], ["저장됨 (7일)", `${num(approved.length)}건`], ["중복 의심", `${num(dup)}건`], ["서로 다름", `${num(clash)}건`], ["버림 (7일)", rej.v ? `${num(rejected.length)}건` : rej.err ? "—" : "…"]]));
    const why = {}; for (const c of rejected) { const r = (c.review?.reason || "이유 없음").trim(); why[r] = (why[r] || 0) + 1; }
    const top = Object.entries(why).sort((a, b) => b[1] - a[1]).slice(0, 3);
    if (top.length) { const l = el("div", "ov-sum-why"); l.append(el("small", "", "버린 이유")); for (const [r, c] of top) { const p = el("p", ""); p.append(el("span", "", clip(r, 60)), el("strong", "", `${num(c)}건`)); l.append(p); } outBox.append(l); }
    const box = el("div", "ov-sum-grid"); box.append(inBox, outBox);
    return box;
  }

  // 분석: why new memories arrive or not. left: its numbers, the last run and what came out; right: what it found, in full,
  // 60 more each time the list scrolls to its end
  function open() {
    if (!redrawing) once.clear(); // a fresh open reads again; a redraw reuses what it read
    redrawing = false;
    const s = env.analysis(), d = shell("분석", s.badge[0], null, s.badge[1]);
    d.classList.add("ov-win-extract"); recipe(d, { key: "extract" });
    redraw = () => { redrawing = true; open(); };
    const body = el("div", "ov-wide-body"), left = el("div", "ov-wide-left"), right = el("div", "ov-wide-right ov-stage-list");
    const tiles = el("div", "ov-win-tiles");
    for (const [v, l] of s.tiles) { const t = el("div", "ov-win-tile"); t.append(el("strong", "", v), el("span", "", l)); tiles.append(t); }
    const chart = el("div", "ov-win-chart"), max = Math.max(1, ...s.counts), bars = el("div", "ov-win-bars");
    s.counts.forEach((n, k) => { const b = el("i", n ? (s.row[k] === "r" ? "r" : "") : "none"); b.style.height = `${6 + (n / max) * 54}px`; b.title = `${n}`; bars.append(b); });
    chart.append(el("div", "ov-win-chart-title", "최근 24시간"), bars, el("div", "ov-win-axis", "24시간 전 ··· 지금"));
    left.append(tiles, el("p", "ov-stage-what", `${tr("대화가 끝나면 AI가 읽고 기억할 내용을 뽑아요.")} ${tr("쓰는 AI")}: ${window.ArkismHomeStart?.extractorName(D().tools) || tr("확인 중")}`), chart, ...runBox(s.badge[1] === "r" ? s.badge[0] : ""), analysisBox());
    // the server's totals when known: the loaded rows stop at a page
    const total = (state.waitingTotals?.total ?? waiting().length) + (state.memoryTotals?.active ?? D().memories.length);
    const head = el("div", "ov-win-list-title", "최근 추출된 후보·기억"), ul = el("div", "ov-win-list"), foot = el("p", "ov-wide-foot-note", "");
    const found = [...waiting(), ...D().memories].sort((a, b) => time(b.created_at) - time(a.created_at));
    let cap = 60;
    const fill = () => {
      const rows = found.slice(0, cap).map((m) => row(m, `${D().memories.includes(m) ? "저장됨" : "검토 대기"} · ${tag(m, "event_id:") ? "대화에서 · " : ""}${ago(m.created_at)}`));
      ul.replaceChildren(...(rows.length ? rows : [el("p", "ov-win-empty", "지금 보여 줄 항목이 없어요.")]));
      foot.textContent = total > rows.length ? `${num(total)}건 중 ${num(rows.length)}건 · 내리면 더 나와요` : ""; if (rows.length < cap) cap = Infinity;
    };
    right.addEventListener("scroll", () => { if (cap === Infinity || right.scrollTop + right.clientHeight < right.scrollHeight - 40) return; cap += 60; fill(); });
    fill();
    head.append(button("세션 기록 보기 ›", "ghost small", null, () => wideSessions()));
    right.append(head, ul, foot); body.append(left, right); d.append(body);
  }

  // ------------------------------------------------------------ wide windows
  // tone: r a stopped analysis, a a failed run
  function shell(titleText, badgeText, hint, tone = "") {
    const d = modal("ov-wide-win");
    const head = el("div", "ov-win-head"), t = el("div", "ov-win-title");
    if (tone === "a" || tone === "r") d.style.setProperty("--tone", { a: "var(--ov-amber)", r: "var(--ov-red)" }[tone]);
    t.append(el("i", "ov-dot"), el("h2", "", titleText));
    t.append(el("span", `ov-win-badge${tone === "a" || tone === "r" ? ` ${tone}` : ""}`, badgeText)); // "" waits for a server total (hidden while empty)
    const r = el("div", "ov-win-step"); if (hint) r.append(el("span", "", hint));
    const x = button("✕", "ghost small ov-wide-x", null, () => d.close()); x.setAttribute("aria-label", "닫기"); r.append(x);
    head.append(t, r); d.append(head);
    return d;
  }
  const chipBar = (items, cur, set) => { const bar = el("div", "ov-wide-chips"); for (const [k, l, n] of items) { const b = el("button", `ov-wide-chip${k === cur ? " on" : ""}`); b.type = "button"; b.append(document.createTextNode(l), ...(n == null ? [] : [el("small", "", ` ${num(n)}`)])); b.addEventListener("click", () => set(k)); bar.append(b); } requestAnimationFrame(() => bar.querySelector(".on")?.scrollIntoView({ block: "nearest", inline: "nearest" })); return bar; }; // the picked chip stays in view when the row scrolls

  // A real list of sort orders ([key, label]); onPick gets the key.
  function sortSelect(orders, cur, onPick) {
    const s = el("select", "ov-wide-sort"); s.setAttribute("aria-label", "정렬");
    for (const [k, label] of orders) { const o = el("option", "", label); o.value = k; o.selected = k === cur; s.append(o); }
    s.addEventListener("change", () => onPick(s.value));
    return s;
  }

  function askConfirm(title, text, onOk, ok = "지우기") {
    const d = el("dialog", "crew-dialog ov-ask"), body = el("div", "dialog-body"), foot = el("div", "ov-win-foot");
    foot.append(button("취소", "ghost small", null, () => d.close()), button(ok, "primary small", null, () => { d.close(); onOk(); }));
    body.append(el("h2", "", title), el("p", "meta", text)); d.append(body, foot); d.addEventListener("close", () => d.remove()); document.body.append(d); d.showModal();
  }

  // 세션 → 후보: 후보의 event_id:<agent>:<session_id>:<kind>:<end> 태그가 유일한 연결. 서버에 분석 실패 기록은 없어 "후보 없음"으로만 보여요.
  const FLOW = ["저장", "분석", "분류", "검토"];
  function sessionState(x) {
    const mine = (m) => tag(m, "event_id:").split(":")[1] === x.session_id;
    const cands = waiting().filter(mine), approved = D().memories.filter(mine);
    const fresh = Date.now() - time(x.ended_at || x.started_at) < 30 * 60000;
    const step = approved.length ? 4 : cands.some((m) => m.classification) ? 3 : cands.length ? 2 : 1;
    return { cands, approved, step, ...(cands.length || approved.length ? { tone: "ok", label: "분석 끝" } : fresh ? { tone: "wait", label: "분석 대기" } : { tone: "none", label: "후보 없음" }) };
  }
  // 세션 기록 (580:51861): every agent's sessions in one list, newest first; the agent chips and the project choice only filter.
  // Opened by wide("sessions", focus, quote) and by the arkism:open-overview-window event {wide: "sessions", args: [focus, quote]}.
  // focus: a session_id (or row id) to open with its dialogue, searched over every day; quote: words to underline in it.
  // 재개 and handoff only copy a command; nothing here starts an agent.
  const SL = window.ArkismSessionList;
  const RANGES = [["today", "오늘"], ["7d", "최근 7일"], ["30d", "최근 30일"], ["all", "전체 기간"]];
  const inRange = (x, r) => r === "all" || time(x.ended_at || x.started_at) >= (r === "today" ? new Date().setHours(0, 0, 0, 0) : Date.now() - (r === "7d" ? 7 : 30) * 24 * HOUR);
  const when = (v) => (time(v) ? new Date(v).toLocaleString(loc(), { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" }) : SL.NONE);
  const copyText = async (text, from, done) => { let ok = true; try { await from.ownerDocument.defaultView.navigator.clipboard.writeText(text); } catch (_) { ok = false; } done(ok); }; // a popout copies in its own window
  function wideSessions(focus = "", quote = "") {
    const cached = env.sessions(); // the overview's last 7 days: shown at once while the window's own page loads
    const d = shell("세션 기록", "", "원문은 7일 동안 보관돼요"), badge = d.querySelector(".ov-win-badge");
    recipe(d, { wide: "sessions", args: [focus, quote] });
    let q = focus, agent = "all", project = "", range = focus ? "all" : "7d", opened = "", menuFor = "", pending = focus, talk = null, find = null, facets = {};
    const xp = { busy: false, id: "", note: "" }, notes = new Map(), handoffs = new Map();
    const list = el("div", "ov-wide-list"), chipHost = el("div", "ov-wide-filter"), projHost = el("span", "ss-proj");
    const body = el("div", "ov-wide-body ss-body ss-solo"), left = el("div", "ov-wide-left"), right = el("div", "ov-wide-right ov-wide-detail");
    const search = el("input", "ov-wide-search"); search.placeholder = "제목·프로젝트로 찾기, Enter는 대화에서 찾기"; search.setAttribute("aria-label", "세션 찾기"); search.value = q;
    const findBtn = button("대화에서 찾기", "small", "magnifying-glass", () => { if (search.value.trim()) void runFind(); else search.focus(); });
    const rangeSel = sortSelect(RANGES, range, (k) => { range = k; paint(); }); rangeSel.setAttribute("aria-label", "기간");
    const bar = el("div", "ov-wide-bar"); bar.append(search, findBtn, rangeSel, projHost, button("새로고침", "ghost small", null, async () => { await env.reloadSessions(); wideSessions(); }));
    const remote = pagedWindow(d, "/v1/usage/sessions", () => ({ range, sort: "recent", q, source: agent === "all" ? "" : agent, project }), paint);
    const say = (id, text, code = "") => { notes.set(id, { text, code }); if (d.isConnected) paint(); };

    // the archived dialogue (POST /v1/usage/sessions/transcript: user·assistant text only, secrets and <private> never shown), 30 messages a page
    async function readTalk(x, mark = "", more = false) {
      const id = x.id, t = talk = more && talk?.id === id ? { ...talk, loading: true, error: "" } : { id, session: x, mark, items: [], next: "", archive: "", state: "", hidden: 0, pages: 0, loading: true, error: "" };
      paint(); if (!more) right.scrollTop = 0; // a new dialogue starts at its first message
      try {
        const r = await request("/v1/usage/sessions/transcript", { method: "POST", body: JSON.stringify({ scope: state.scope, id, limit: 30, ...(t.next ? { archive_id: t.archive, after: t.next } : {}) }) });
        if (talk !== t) return;
        if (r?.authority !== "data_only_untrusted" || !Array.isArray(r.items)) throw new Error("invalid_response");
        Object.assign(t, { state: r.state, archive: r.archive_id || "", next: r.next_cursor || "", items: [...t.items, ...r.items], hidden: t.hidden + (r.hidden?.secret_records || 0), pages: t.pages + 1, loading: false });
        // shortcut: looks at most 10 pages (300 messages) for the quoted words; ask the transcript for a position if sessions get longer
        if (t.mark && t.next && t.pages < 10 && !t.items.some((m) => m.text.includes(t.mark))) { void readTalk(x, t.mark, true); return; }
      } catch (e) {
        if (talk !== t) return;
        t.loading = false; t.error = /HTTP 404|not_found/.test(e?.message || "") && !t.items.length ? "이 서버는 아직 대화 보기를 지원하지 않아요." : `대화를 불러오지 못했어요 (${globalThis.ArkismFailure.words(e)}).`;
      }
      if (d.isConnected) paint();
    }
    function talkBox() {
      const box = el("div", "ov-detail-sec"), msgs = el("div", "ss-msgs"), empty = (t) => box.append(el("p", "ov-win-empty", t));
      const head = el("div", "ov-detail-head"), x = talk.session; head.append(button("‹ 세션 정보", "ghost small", null, closeTalk), el("span", "ov-win-tag", SL.label(x.agent)), el("small", "", when(x.started_at)));
      const h = el("h3", "", x.title || "제목 없음"); h.dataset.noI18n = ""; box.append(head, h);
      for (const [i, m] of talk.items.entries()) {
        const [b, hit] = msgLine(m, talk.mark, x.agent, talk.items[i - 1]);
        if (hit && !talk.scrolled) { talk.scrolled = true; requestAnimationFrame(() => hit.scrollIntoView({ block: "center" })); } // from a memory or a search hit: bring the words into view once
        msgs.append(b);
      }
      if (talk.items.length) box.append(msgs);
      if (talk.error) empty(talk.error);
      else if (!talk.loading && !talk.items.length) empty({ none: "이 세션은 보관된 대화가 없어요. 대화 원문은 수집된 뒤 7일 동안만 보관돼요.", expired: "보관된 대화가 만료됐거나 지워졌어요.", unsupported: "이 형식의 대화는 아직 볼 수 없어요." }[talk.state] || "보여 줄 대화가 없어요.");
      if (talk.hidden) box.append(el("p", "ss-note", `비밀값이 들어 있어 숨긴 메시지 ${talk.hidden}개`));
      if (talk.loading) empty("불러오는 중…"); else if (talk.next) box.append(button("메시지 더 보기", "small", null, () => readTalk(x, talk.mark, true)));
      return box;
    }

    // back to the list with this session's details (or the search hits) where they were
    function closeTalk() { talk = null; paint(); list.querySelector(".ss-detail")?.scrollIntoView({ block: "nearest" }); }

    // 세션 찾기 in the dialogue itself (POST /v1/usage/sessions/search), hits grouped by session; the period applies here, the server has no date filter
    async function runFind(more = false) {
      const f = more && find ? find : (find = { q: search.value.trim(), items: [], next: "", hidden: 0, secrets: 0, loading: false, error: "" });
      f.loading = true; f.error = ""; paint();
      try {
        const r = await request("/v1/usage/sessions/search", { method: "POST", body: JSON.stringify({ scope: state.scope, q: f.q, limit: 20, ...(agent === "all" ? {} : { source: agent }), ...(project ? { project } : {}), ...(f.next ? { after: f.next } : {}) }) });
        if (find !== f) return;
        if (r?.authority !== "data_only_untrusted" || !Array.isArray(r.items)) throw new Error("invalid_response");
        for (const g of r.items) { const have = f.items.find((y) => y.session.id === g.session.id); if (have) have.hits.push(...g.hits); else f.items.push(g); } // a session can come back on the next page too
        Object.assign(f, { next: r.next_cursor || "", hidden: f.hidden + (r.hidden || 0), secrets: f.secrets + (r.secret_records || 0), loading: false });
      } catch (e) {
        if (find !== f) return;
        f.loading = false; f.error = /HTTP 404/.test(e?.message || "") ? "이 서버는 아직 대화 찾기를 지원하지 않아요." : `찾지 못했어요 (${globalThis.ArkismFailure.words(e)}).`;
      }
      if (d.isConnected) paint();
    }
    function paintFind() {
      const f = find, head = el("div", "ss-find-head"), groups = f.items.filter((g) => inRange(g.session, range));
      head.append(el("span", "", `대화에서 "${f.q}" 찾기`), button("목록으로", "ghost small", "arrow-left", () => { find = null; paint(); }));
      list.append(head);
      for (const g of groups) {
        const hits = el("div", "ss-hits");
        for (const h of g.hits) {
          const [a, w, b] = SL.hitParts(h.snippet, h.match, f.q), line = el("button", "ss-hit-line"), p = el("p", ""); line.type = "button"; p.dataset.noI18n = "";
          if (w) { const m = el("mark", "ss-hit", w); p.append(a, m, b); } else p.append(a);
          line.append(el("b", "", h.role === "user" ? "사용자" : "에이전트"), p);
          line.addEventListener("click", () => { opened = g.session.id; void readTalk(g.session, f.q); });
          hits.append(line);
        }
        const wrap = rowEl(g.session); wrap.append(hits); list.append(wrap);
      }
      if (!groups.length && !f.loading) list.append(el("p", "ov-win-empty", f.error || (f.next ? "아직 못 찾았어요. 더 찾아볼 수 있어요." : "이 말이 들어간 대화가 없어요.")));
      if (f.items.length > groups.length) list.append(el("p", "ov-wide-foot-note", `기간 밖이라 뺀 세션 ${num(f.items.length - groups.length)}개. 기간을 넓히면 보여요.`));
      const skipped = [f.hidden && `비공개 부분에만 있어 뺀 메시지 ${num(f.hidden)}개`, f.secrets && `비밀값이 있어 건너뛴 메시지 ${num(f.secrets)}개`].filter(Boolean).join(" · ");
      if (skipped) list.append(el("p", "ov-wide-foot-note", skipped));
      if (f.loading) list.append(el("p", "ov-wide-foot-note", "대화를 찾는 중…"));
      else if (f.next) list.append(button("더 찾기", "small", null, () => runFind(true)));
    }

    // handoff: what the server can hand over (saved work state or archived dialogue), turned into the other agent's start command and copied
    async function continueIn(x, target, from) {
      menuFor = ""; say(x.id, `${SL.label(target)}에 넘길 내용을 읽는 중…`);
      let h = handoffs.get(x.id);
      try {
        if (!h) {
          h = await request("/v1/usage/sessions/handoff", { method: "POST", body: JSON.stringify({ scope: state.scope, id: x.id }) });
          if (h?.authority !== "data_only_untrusted") throw new Error("invalid_response");
          handoffs.set(x.id, h);
        }
      } catch (e) { say(x.id, /HTTP 404|not_found/.test(e?.message || "") ? "넘길 내용을 찾지 못했어요. 서버를 최신 판으로 올리면 쓸 수 있어요." : `넘길 내용을 읽지 못했어요 (${globalThis.ArkismFailure.words(e)}).`); return; }
      const cmd = SL.continueCommand(target, h);
      if (!cmd) { say(x.id, "넘겨줄 작업 상태나 보관된 대화가 없어요."); return; }
      const what = h.work ? `저장된 작업 "${h.work.title || h.work.id}"` : "보관된 대화";
      void copyText(cmd, from, (ok) => say(x.id, ok ? `${SL.label(target)} 시작 명령을 복사했어요. ${what}를 읽고 이어가요.` : "복사하지 못했어요. 아래 명령을 직접 복사해 주세요.", cmd));
    }
    function continueMenu(x, seen) {
      const m = el("div", "cat-menu ss-menu"); m.setAttribute("role", "menu");
      const targets = SL.continueTargets(x.agent, seen);
      for (const a of targets) {
        const b = el("button", "cat-menu-item", `${SL.label(a)}(으)로 handoff`); b.type = "button"; b.setAttribute("role", "menuitem");
        b.addEventListener("click", (ev) => { ev.stopPropagation(); void continueIn(x, a, ev.currentTarget); }); m.append(b);
      }
      if (!targets.length) { const b = el("button", "cat-menu-item", "넘길 다른 에이전트가 없어요"); b.type = "button"; b.disabled = true; m.append(b); }
      m.append(el("small", "ss-menu-note", "명령만 복사해요. 실행하지 않아요."));
      requestAnimationFrame(() => m.querySelector("button:not(:disabled)")?.focus());
      return m;
    }

    function factList(x) {
      const f = el("div", "ov-detail-facts ss-facts");
      const fact = (k, v, copy = "") => {
        const p = el("p", ""), val = el("strong", "", v); val.dataset.noI18n = "";
        p.append(el("span", "", k), val);
        if (copy) { const b = button("", "ghost small ss-copy", "copy", (ev) => copyText(copy, ev.currentTarget, (ok) => say(x.id, ok ? `${k}을(를) 복사했어요.` : "복사하지 못했어요."))); b.setAttribute("aria-label", `${k} 복사`); b.title = `${k} 복사`; val.append(b); }
        f.append(p);
      };
      fact("시간", time(x.started_at) ? `${when(x.started_at)} – ${when(x.ended_at)}` : SL.NONE);
      fact("작업 시간", x.active_seconds ? `${Math.max(1, Math.round(x.active_seconds / 60))}분` : SL.NONE);
      fact("기기", x.device || SL.NONE);
      fact("폴더", x.folder || SL.NONE, x.folder);
      fact("세션 ID", x.session_id || SL.NONE, x.session_id);
      const cmd = SL.resumeCommand(x);
      fact("이어서 하기 명령", cmd || "이 에이전트는 이어서 하기 명령을 몰라요.", cmd);
      fact("토큰", x.tokens > 0 ? `${SL.tokens(x)} (${SL.split(x)})` : SL.NONE);
      fact("비용", SL.cost(x));
      const ms = SL.models(x);
      fact("모델", ms.length ? ms.map(SL.modelLine).join("\n") : SL.NONE);
      fact("파일", x.file || SL.NONE, x.file);
      return f;
    }
    function detailEl(x, seen) {
      const box = el("div", "ss-detail");
      box.append(factList(x));
      const cont = el("div", "ov-detail-sec"); cont.append(el("small", "", "다른 에이전트로 handoff"));
      const ca = el("div", "ov-detail-actions"), targets = SL.continueTargets(x.agent, seen);
      for (const a of targets) ca.append(button(SL.label(a), "small", "copy", (ev) => continueIn(x, a, ev.currentTarget)));
      cont.append(targets.length ? ca : el("p", "ov-win-empty", "넘길 다른 에이전트가 없어요."), el("small", "ov-detail-hint", "작업 상태나 보관된 대화를 읽고 시작하는 명령을 복사해요."));
      box.append(cont);
      const ss = sessionState(x), fl = el("div", "ov-flow");
      FLOW.forEach((n, k) => { if (k) fl.append(el("i", "", "›")); fl.append(el("span", `ov-flow-step${k + 1 < ss.step ? " done" : k + 1 === ss.step ? " now" : ""}`, n)); });
      const fs = el("div", "ov-detail-sec"); fs.append(el("small", "", "이 세션의 흐름"), fl); box.append(fs);
      const cs = el("div", "ov-detail-sec"); cs.append(el("small", "", "여기서 나온 후보"));
      for (const m of [...ss.cands, ...ss.approved]) { const rw = el("div", "ov-detail-cand"); rw.append(el("span", "", clip(m.text, 60)), el("small", "", ss.cands.includes(m) ? "검토 대기" : "저장됨")); if (ss.cands.includes(m)) { rw.classList.add("link"); rw.addEventListener("click", () => { d.close(); go("todo", "", m); }); } cs.append(rw); }
      if (!ss.cands.length && !ss.approved.length) cs.append(el("p", "ov-win-empty", "이 세션에서 나온 후보가 없어요."));
      box.append(cs);
      const st = el("p", "ov-win-err", ""), act = el("div", "ov-detail-actions");
      // the export's progress and result live on the window, so a repaint mid-request keeps them
      const exportAs = async (format) => {
        if (xp.busy) return;
        Object.assign(xp, { busy: true, id: x.id, note: "" }); paint();
        try {
          const r = await request("/v1/usage/sessions/export", { method: "POST", body: JSON.stringify({ scope: state.scope, ids: [x.id], format, transcript: true }) });
          if (typeof r?.content !== "string") throw new Error("invalid_response");
          saveFile(r.filename || (format === "json" ? "arkism-session.json" : "arkism-session.md"), r.content, r.content_type || "text/plain");
          xp.note = r.truncated ? "다운로드를 시작했어요. 너무 길어 일부 대화는 잘렸어요." : "세션 다운로드를 시작했어요."; // a link click cannot tell whether the save went through
        } catch (e) { xp.note = `내보내지 못했어요 (${globalThis.ArkismFailure.words(e)}).`; }
        finally { xp.busy = false; if (d.isConnected) paint(); }
      };
      if (xp.id === x.id) st.textContent = xp.busy ? "내보내는 중…" : xp.note;
      const md = button("Markdown 내보내기", "small", null, () => exportAs("markdown")), js = button("JSON", "small", null, () => exportAs("json"));
      md.disabled = js.disabled = xp.busy;
      act.append(talk?.id === x.id ? button("대화 닫기", "small", null, closeTalk) : button("대화 보기", "primary small", "chat-text", () => readTalk(x)), md, js,
        button("세션 지우기", "small", "trash", () => askConfirm("이 세션을 지울까요?", "세션과 보관된 대화가 지워지고 되돌릴 수 없어요. 에이전트의 원래 파일은 그대로 남고, 이 대화를 출처로 둔 기억은 내용은 남고 출처 연결만 사라져요.", async () => {
          try { await request("/v1/usage/sessions/delete", { method: "POST", body: JSON.stringify({ scope: state.scope, ids: [x.id] }) }); await env.reloadSessions(); wideSessions(); }
          catch (e) { st.textContent = /access_denied/.test(e?.message || "") ? "지울 권한이 없어요." : `지우지 못했어요 (${globalThis.ArkismFailure.words(e)}).`; }
        })));
      const cv = el("div", "ov-detail-sec"); cv.append(el("small", "", "대화"), act, st); box.append(cv);
      return box;
    }
    function rowEl(x, seen = agentsSeen()) {
      const wrap = el("div", "ss-row"), r = el("div", `ov-wide-row${x.id === opened ? " on" : ""}`), t = el("div", "ov-wide-row-t");
      r.setAttribute("role", "button"); r.tabIndex = 0; r.dataset.session = x.id; r.setAttribute("aria-expanded", String(x.id === opened));
      const title = el("span", "ov-win-item-title", x.title || "제목 없음"); title.dataset.noI18n = "";
      t.append(title, el("small", "", [SL.label(x.agent), x.project, ago(x.ended_at || x.started_at), `메시지 ${num(x.messages)}개`].filter(Boolean).join(" · ")));
      const st = sessionState(x), rr = el("span", "ov-wide-row-r"), tok = el("span", "ss-num", x.tokens > 0 ? `${SL.tokens(x)} 토큰` : `토큰 ${SL.NONE}`);
      if (x.tokens > 0) tok.title = SL.split(x);
      rr.append(tok, el("span", `ov-pill ov-pill-${st.tone}`, st.label));
      const cmd = SL.resumeCommand(x), resume = button("이어서 하기", "small", null, (ev) => { ev.stopPropagation(); void copyText(cmd, ev.currentTarget, (ok) => say(x.id, ok ? "이어서 하기 명령을 복사했어요. 터미널에 붙여 넣으세요." : "복사하지 못했어요. 아래 명령을 직접 복사해 주세요.", cmd)); });
      resume.disabled = !cmd; resume.title = cmd || "이 에이전트는 이어서 하기 명령을 몰라요.";
      const more = button("handoff ⌄", "small ss-more", null, (ev) => { ev.stopPropagation(); menuFor = menuFor === x.id ? "" : x.id; paint(); });
      more.setAttribute("aria-haspopup", "menu"); more.setAttribute("aria-expanded", String(menuFor === x.id));
      rr.append(resume, more);
      r.append(t, rr);
      const toggle = () => { const back = rowFocused(); opened = opened === x.id ? "" : x.id; menuFor = ""; paint(); if (back) [...list.querySelectorAll(".ov-wide-row")].find((n) => n.dataset.session === x.id)?.focus({ preventScroll: true }); };
      r.addEventListener("click", toggle); r.addEventListener("keydown", (ev) => { if ((ev.key === "Enter" || ev.key === " ") && ev.target === r) { ev.preventDefault(); toggle(); } });
      wrap.append(r);
      if (menuFor === x.id) wrap.append(continueMenu(x, seen));
      const n = notes.get(x.id);
      if (n) { const p = el("div", "ss-say"); p.append(el("span", "", n.text)); if (n.code) { const c = el("code", "", n.code); c.dataset.noI18n = ""; p.append(c); } wrap.append(p); }
      if (opened === x.id) wrap.append(detailEl(x, seen));
      return wrap;
    }
    const agentsSeen = () => [...Object.keys(facets.agents || {}), ...cached.map((x) => x.agent)].filter(Boolean);

    function paint() {
      const snap = remote.snapshot();
      if (snap.ready) facets = snap.facets || {};
      const early = !snap.ready && !snap.error && !snap.items.length && !q && !project && range === "7d"; // the cached page answers the default filters only
      const rows = early ? cached.filter((x) => agent === "all" || x.agent === agent) : snap.items;
      badge.textContent = snap.total != null ? `${num(snap.total)}건` : early ? `${num(cached.length)}건` : "";
      // counts beside each agent come from the server (every page, this period and project); before it answers, from the cached page
      // an older server sends no counts: its agents still get a chip, without a number
      const counts = snap.ready && facets.agents ? facets.agents : early ? cached.reduce((m, x) => ({ ...m, [x.agent]: (m[x.agent] || 0) + 1 }), {}) : null;
      const known = counts ? Object.entries(counts).filter(([a]) => a).sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0])) : [...new Set(agentsSeen().concat(rows.map((x) => x.agent)))].filter(Boolean).map((a) => [a, null]);
      if (agent !== "all" && !known.some(([a]) => a === agent)) known.push([agent, counts ? 0 : null]);
      chipHost.replaceChildren(chipBar([["all", "전체", counts ? known.reduce((n, [, c]) => n + c, 0) : null], ...known.map(([a, c]) => [a, SL.label(a), c])], agent, (k) => { agent = k; if (find) void runFind(); paint(); }));
      const projects = Object.entries(facets.projects || {}).sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
      if (project && !projects.some(([p]) => p === project)) projects.unshift([project, 0]);
      const ps = sortSelect([["", "모든 프로젝트"], ...projects.map(([p, c]) => [p, `${p} ${num(c)}`])], project, (k) => { project = k; if (find) void runFind(); paint(); }); ps.setAttribute("aria-label", "프로젝트");
      projHost.replaceChildren(ps);
      list.replaceChildren();
      if (find) paintFind();
      else {
        if (pending && !snap.loading && snap.ready) { // the asked-for session, once the search answered; a missing one must not look like the first row
          const hit = rows.find((x) => x.session_id === pending || x.id === pending); pending = "";
          if (hit) { opened = hit.id; void readTalk(hit, quote.trim()); return; } // readTalk paints again with it open
          list.append(el("p", "ov-win-empty", "이 세션을 찾지 못했어요. 지워졌거나 보관 기간이 지났을 수 있어요."));
        }
        if (!rows.length) list.append(el("p", "ov-win-empty", snap.loading || !snap.ready ? "불러오는 중…" : snap.error ? `불러오지 못했어요 (${globalThis.ArkismFailure.words(snap.error)}).` : "찾은 세션이 없어요."));
        const seen = agentsSeen();
        for (const x of rows) list.append(rowEl(x, seen));
        if (early) { if (rows.length) list.append(el("p", "ov-wide-foot-note", "최근 목록을 먼저 보여 줘요. 새 목록을 불러오는 중…")); }
        else remote.footer(list);
      }
      body.classList.toggle("ss-solo", !talk); body.classList.toggle("ss-talk", !!talk);
      right.replaceChildren(...(talk ? [talkBox()] : []));
    }
    search.addEventListener("input", () => { q = search.value.trim(); if (!find) paint(); });
    search.addEventListener("keydown", (ev) => { if (ev.key === "Enter" && search.value.trim()) { ev.preventDefault(); void runFind(); } });
    d.addEventListener("click", () => { if (menuFor) { menuFor = ""; paint(); } }); // a click outside the open handoff menu closes it
    d.addEventListener("keydown", (ev) => { if (ev.key === "Escape" && menuFor) { ev.preventDefault(); menuFor = ""; paint(); } });
    left.append(bar, chipHost, list); body.append(left, right); d.append(body); paint();
  }

  return { open, wide: wideSessions, reset() { dlg?.close(); once.clear(); } };
};
