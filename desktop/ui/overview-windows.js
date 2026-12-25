// MEMORY › 개요 windows (Figma 573:40303 … 573:50266 stage windows, 580:* wide windows, 592/764 improvements).
// open(key): the stage window drawn over the overview; wide(kind): the large window (review · active · sessions · usage · map).
// 세션 기록 is only this window now (the separate 세션 screen is gone): its detail reads the archived dialogue itself.
// Everything shown comes from data the app already loaded or a documented read API; a field the server does not have is left out.
window.ArkismOverviewWindows = (ctx, env) => {
  "use strict";
  const { state, el, button, request, query, ago, go, render, saveFile } = ctx;
  const HOUR = 3600000;
  const num = (n) => Number(n || 0).toLocaleString("ko-KR");
  const loc = () => globalThis.ArkismI18n?.locale() || "ko-KR"; // dates follow the screen language
  const time = (v) => { const t = new Date(v || 0).getTime(); return Number.isNaN(t) ? 0 : t; };
  const KIND = { user: "선호", decision: "결정", lesson: "교훈", procedural: "작업 규칙", episodic: "기록", semantic: "사실" }; // the words of KINDS in app.js
  const kind = (k) => KIND[k] || k || "기억";
  // one colour per kind (tags here and the 종류별 map); the label decides, so a row helper given only text still colours it
  const KIND_COLOR = window.ArkismMemoryBubbles.KIND_COLOR; // shared with the 기억 page's 그래프 view
  const KIND_BY_LABEL = Object.fromEntries(Object.entries(KIND).map(([k, l]) => [l, k]));
  const DREAM_TAGS = new Set(["합치기", "고치기", "정리"]);
  function tagEl(text, cls = "") {
    const t = el("span", `ov-win-tag ${cls}`.trim(), text), k = KIND_BY_LABEL[text];
    if (k) { t.classList.add("ov-tag-k"); t.style.setProperty("--tag", KIND_COLOR[k]); } else if (!cls && DREAM_TAGS.has(text)) t.classList.add("ov-tag-p");
    return t;
  }
  const openSession = (ev, quote) => wide("sessions", ev.split(":")[1], quote); // the 세션 기록 window, that session's dialogue open
  const D = () => state.data;
  const DR = () => window.ArkismDeleteReason;
  // 정정 검토 중 · 이번만 · 규칙 · 결정 · 관계 · 파일 경로 없음 as accent text (modules/memoryLabels.mjs via app.js); a list row shows only its one rowLabels label
  const labels0 = (c, row) => {
    const L = window.ArkismMemoryLabels; if (!L) return null;
    const all = L.memoryLabels(c, { maintenance: state.data?.maintenance });
    return L.labelLine(row ? L.rowLabels(all) : all, { el });
  };
  const tr = (x) => window.ArkismI18n?.translate(x) || x;
  const usage = (id) => state.usage?.get(id);
  // read: memories outside the loaded first page (most-used ones are often older), fetched once each; false = gone or unreadable
  const read = new Map();
  let redraw = null, batch = [], readGen = state.connection.generation;
  const memOf = (id) => {
    if (readGen !== state.connection.generation) { read.clear(); readGen = state.connection.generation; } // names from another server or scope, and reads it dropped, start over
    return D().memories.find((m) => m.id === id) || ctx.maintenanceRecords?.get(id) || read.get(id) || undefined; // proposals point past the loaded first page too
  };
  // one POST /v1/memories/query {ids} per drawing pass (100 ids a call); a server without ids answers 400, so those fall back to one GET each
  function readMemory(id) {
    read.set(id, null); batch.push(id);
    if (batch.length > 1) return;
    queueMicrotask(() => { // one redraw per drawing pass, after every name it asked for has come back
      const g = state.connection.generation, ids = batch; batch = [];
      const keep = (i, v) => { if (g === state.connection.generation) read.set(i, v); };
      const one = (i) => request(`/v1/memories/${encodeURIComponent(i)}?${query()}`).then((r) => keep(i, r?.text && (r.status ?? "active") === "active" ? r : false), () => keep(i, false));
      const part = (ps) => request("/v1/memories/query", { method: "POST", body: JSON.stringify({ scope: state.scope, ids: ps, limit: 100 }) }).then((r) => {
        const got = new Map((r?.items || []).filter((m) => m?.text).map((m) => [m.id, m]));
        for (const i of ps) keep(i, got.get(i) || false);
      }, () => Promise.allSettled(ps.map(one)));
      const parts = []; for (let k = 0; k < ids.length; k += 100) parts.push(part(ids.slice(k, k + 100)));
      void Promise.allSettled(parts).then(() => { if (dlg?.isConnected) redraw?.(); else if (state.view === "memories") render(false); }); // whichever window is open now, or the review page: a redraw while waiting asks for no new reads
    });
  }
  const memText = (id) => {
    const m = memOf(id); if (m) return m.text;
    if (id && !read.has(id)) readMemory(id);
    return read.get(id) === null ? "불러오는 중…" : "(지워졌거나 아직 못 읽은 기억)";
  };
  const tag = (m, p) => (m.tags || []).find((t) => t.startsWith(p))?.slice(p.length) || "";
  const clip = (t, n = 80) => (t.length > n ? `${t.slice(0, n)}…` : t);
  const waitFor = (v) => { const h = (Date.now() - time(v)) / HOUR, m = Math.floor(h * 60); return h >= 24 ? `${Math.floor(h / 24)}일 대기` : h >= 1 ? `${Math.floor(h)}시간 대기` : m >= 1 ? `${m}분 대기` : ago(v); }; // whole texts, so each has a translation
  const REACH_WHERE = { personal: "나만 (개인)", general: "모든 프로젝트 (범용)", project: "이 프로젝트만" };
  // 승인 대기 list kinds (Figma 592:51366): a candidate that repeats or contradicts an existing memory is 헷갈림
  const confusing = (c, merges) => !!(c.conflict_id || c.status === "conflicted" || merges?.has(c.id) || c.classification?.dup_hint);
  const VERDICT = { keep: "그대로 저장 추천", fix: "고쳐서 저장 추천", merge: "기존 기억에 합치기 추천", discard: "버리기 추천" };
  const SEMANTIC = { same_meaning: ["뜻이 원문과 같아요", "뜻이 원문과 달라요"], missing_content: ["빠진 내용이 없어요", "빠진 내용이 있어요"], no_additions: ["원문에 없는 말을 더하지 않았어요", "원문에 없는 말을 더했어요"] };

  // Share the app's loaded-window refresh; review must not walk every memory.
  async function reload() {
    try { await ctx.reloadMemories(); }
    catch { /* preserve the visible lists and let the next refresh retry */ }
    render(false);
  }

  let dlg = null;
  // a list drawn again after a key press on one of its rows: the picked row takes the focus back, or Tab starts over
  const rowFocused = () => !!document.activeElement?.matches?.(".ov-wide-row") && !!dlg?.contains(document.activeElement);
  const focusRow = () => dlg?.querySelector(".ov-wide-row.on")?.focus({ preventScroll: true });
  // beside: a non-modal window over the content area only, so the left menu stays usable (a menu click closes it)
  function modal(cls, beside = false) {
    // the same window drawn again (a row click): keep where each list was scrolled, or it jumps to the top
    const same = !!dlg && !!cls && cls.split(" ").every((c) => dlg.classList.contains(c));
    const kept = same ? [...dlg.querySelectorAll("*")].filter((e) => e.scrollTop > 0 && typeof e.className === "string" && e.className).map((e) => [e.className, [...dlg.getElementsByClassName(e.className.split(" ")[0])].indexOf(e), e.scrollTop]) : [];
    const pageY = window.scrollY, onRow = same && rowFocused();
    dlg?.close();
    if (onRow) requestAnimationFrame(focusRow);
    if (kept.length || pageY) requestAnimationFrame(() => {
      if (pageY && window.scrollY !== pageY) window.scrollTo(0, pageY);
      for (const [name, i, top] of kept) { const e = dlg?.getElementsByClassName(name.split(" ")[0])[i]; if (e) e.scrollTop = top; }
    });
    const d = el("dialog", `crew-dialog ov-win ${cls || ""}`), rail = document.querySelector(".sidebar"), shut = () => d.close();
    d.addEventListener("close", () => { d.remove(); rail?.removeEventListener("click", shut); if (dlg === d) dlg = null; });
    document.body.append(d); dlg = d; redraw = null;
    if (!beside) { d.showModal(); return d; }
    d.show(); rail?.addEventListener("click", shut);
    d.addEventListener("keydown", (ev) => { if (ev.key === "Escape" && !ev.defaultPrevented) { ev.preventDefault(); d.close(); } });
    return d;
  }
  // how a separate window reopens this one when it is dragged out of the app (popup-drag.js; overview.js listens)
  const recipe = (d, detail) => { if (d) { Object.assign(d.dataset, { popout: JSON.stringify({ event: "arkism:open-overview-window", detail }), popoutTitle: tr("기억 처리") }); } };
  const row = (tagText, title, meta, right, btns = []) => {
    const r = el("div", "ov-win-item"), t = el("div", "ov-win-item-t"), left = el("div", "ov-win-item-l");
    if (tagText) t.append(tagEl(tagText));
    t.append(el("span", "ov-win-item-title", title)); left.append(t);
    if (meta) left.append(el("small", "", meta));
    const side = el("div", "ov-win-item-r");
    if (right) side.append(el("span", "", right));
    side.append(...btns); r.append(left, side);
    return r;
  };

  // Each wide window owns its query/cursor. Closing it or changing connection
  // invalidates publication; "more" is the only operation that opens another page.
  function pagedWindow(d, path, filters, paint, sessions = false) { // path: a string, or a function of the request body
    const generation = state.connection.generation;
    const pages = ctx.remoteCollection((body, page) => sessions
      ? request(`${path}?${query({ ...body, limit: page.limit, ...(page.cursor ? { cursor: page.cursor } : {}) })}`)
      : request(typeof path === "function" ? path(body) : path, { method: "POST", body: JSON.stringify({ scope: state.scope, ...body, limit: page.limit, ...(page.cursor ? { cursor: page.cursor } : {}) }) })
        .then((r) => body.valid_at ? window.ArkismMemoryTimeline.validPage(r) : r)); // a past day (POST /v1/memories/at) answers hits without a total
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
      if (!snap.loading || snap.items.length) host.append(el("p", "ov-wide-foot-note", snap.loading ? "불러오는 중…" : snap.error ? `불러오지 못했어요. ${globalThis.ArkismKeep.errorText(snap.error)}` : snap.total == null ? `${num(snap.items.length)}개` : `${num(snap.items.length)} / ${num(snap.total)} · 전체에서 검색·정렬`));
      if (snap.cursor || snap.error) { const b = button(snap.error ? "다시 시도" : "더 보기", "small", null, () => load(true)); b.disabled = snap.loading; host.append(b); }
    }
    d.addEventListener("close", () => { loads.cancel(); pages.reset(); });
    return { snapshot, footer };
  }

  // ------------------------------------------------------------ where a memory came from: its quote and the lines around it
  // one message of an archived dialogue; mark: words to underline (returns the line and the underline, if any)
  // one message: the person on the right, the agent (by its name when known) on the left, anything else muted; its own time when recorded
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
  // the source session's dialogue, read the way 세션 기록 reads it (row id from the session list, then the transcript pages), once per session and quote
  const talks = new Map();
  function sourceTalk(sid, mark) {
    const key = `${state.connection.generation}|${sid}|${mark}`;
    if (!talks.has(key)) talks.set(key, (async () => {
      const own = (x) => x.session_id === sid || x.id === sid;
      const ses = env.sessions().find(own) || (await request(`/v1/usage/sessions?${query({ range: "all", sort: "recent", q: sid, limit: 20 })}`))?.items?.find(own);
      if (!ses) return { items: [], state: "missing" };
      let items = [], next = "", archive = "", st = "";
      // shortcut: looks at most 10 pages (300 messages) for the quoted words, as 세션 기록 does
      for (let page = 0; page < 10; page++) {
        const r = await request("/v1/usage/sessions/transcript", { method: "POST", body: JSON.stringify({ scope: state.scope, id: ses.id, limit: 30, ...(next ? { archive_id: archive, after: next } : {}) }) });
        if (r?.authority !== "data_only_untrusted" || !Array.isArray(r.items)) throw new Error("invalid_response");
        items = [...items, ...r.items]; st = r.state; archive = r.archive_id || ""; next = r.next_cursor || "";
        if (!next || !mark || items.some((x) => x.text.includes(mark))) break;
      }
      return { items, state: st };
    })().catch((e) => { talks.delete(key); throw e; }));
    return talks.get(key);
  }
  // the quote, then two messages before and after it in the source session, with 세션 보기 › opening the dialogue at that spot
  function contextBox(item, quote = "", talk = true) { // talk false: the source line and 세션 보기 only (확인해 주세요)
    const ev = tag(item, "event_id:"); if (!ev && !quote) return null;
    const box = el("div", "ov-context");
    if (quote) box.append(el("blockquote", "ov-detail-quote", `“${clip(quote, 240)}”`));
    if (!ev) return box;
    const [agent, sid] = ev.split(":"), ses = env.sessions().find((x) => x.session_id === sid), from = el("div", "ov-detail-from"), msgs = el("div", "ss-msgs");
    const see = button("세션 보기 ›", "ghost small", null, () => openSession(ev, quote));
    from.append(el("span", "", ses ? `${SL.label(agent)} · ${ses.title || ses.project || ""}` : SL.label(agent)), see);
    box.append(from); if (!talk) return box;
    msgs.append(el("p", "ov-win-empty", "대화를 불러오는 중…")); box.append(msgs);
    const mark = quote.trim();
    sourceTalk(sid, mark).then(({ items, state: st }) => {
      if (!items.length && st === "missing") see.remove(); // nothing to open
      if (!items.length) { msgs.replaceChildren(el("p", "ov-win-empty", st === "missing" ? "이 세션을 찾지 못했어요. 지워졌거나 보관 기간이 지났을 수 있어요." : { none: "이 세션은 보관된 대화가 없어요. 대화 원문은 수집된 뒤 7일 동안만 보관돼요.", expired: "보관된 대화가 만료됐거나 지워졌어요.", unsupported: "이 형식의 대화는 아직 볼 수 없어요." }[st] || "보여 줄 대화가 없어요.")); return; }
      const at = mark ? items.findIndex((x) => x.text.includes(mark)) : -1, from2 = at >= 0 ? Math.max(0, at - 2) : 0;
      msgs.replaceChildren(...items.slice(from2, at >= 0 ? at + 3 : 4).map((m, i, all) => msgLine(m, mark, agent, all[i - 1])[0]));
    }, (e) => msgs.replaceChildren(el("p", "ov-win-empty", /HTTP 404|not_found/.test(e?.message || "") ? "이 서버는 아직 대화 보기를 지원하지 않아요." : `대화를 불러오지 못했어요. ${globalThis.ArkismKeep.errorText(e)}`)));
    return box;
  }

  // ------------------------------------------------------------ what waits for a person
  // 새 기억 확인 has one place, the memory page (modules/memoryReview.mjs): this window closes and that card is shown
  function openReview(record) { dlg?.close(); ctx.openReview(record); }
  const waiting = () => [...D().candidates, ...(D().conflicted || [])].sort((a, b) => time(a.created_at) - time(b.created_at));

  // ------------------------------------------------------------ stage window
  const SPEC = {
    collect: ["에이전트 대화를 세션 단위로 모아 저장해요", "Claude Code · Codex · BULTUK 등", "대화가 끝날 때마다", "자동 (수집 훅)"],
    extract: ["저장된 대화에서 교훈·결정 후보를 뽑아요", "대화 저장", "대화가 끝난 뒤", ""], // who: the extractor's CLI (wideStage)
    classify: ["후보에 위험도와 중복 힌트를 붙여요", "분석", "후보가 생기면 바로", "AI (분류만, 승인 안 함)"],
    recall: ["질문과 관련 있는 기억을 찾아 답에 넣어요", "쓰는 중인 기억", "에이전트가 질문할 때마다", "자동 (검색)"],
    trace: ["어떤 기억이 어느 세션에 들어갔는지 남겨요", "불러오기", "불러올 때마다", "자동"],
    judge: ["에이전트에게 건넨 기억이 실제 답에 쓰였는지 확인해요", "사용 기록", "세션이 끝난 뒤", "자동 집계 + 사람 확인"],
    dream: ["겹치거나 낡은 기억을 찾아 정리하고, 애매하면 제안으로 남겨요", "쓰는 중인 기억 · 잘 쓰이나 확인 결과", "주기적으로", "자동 + 애매하면 사람 확인"],
    active: ["승인된 기억이에요. 불러오기가 여기서 찾아요", "승인 대기", "승인되면 바로 추가", "사람이 승인한 것만"]
  };
  const LIST_TITLE = { extract: "최근 추출된 후보·기억", classify: "분류 기다리는 후보", judge: "확인 기다리는 기억", dream: "정리 제안" };

  // a row built for one item stays the same node while the window is open, so loading more keeps its AI advice and open panel;
  // keyed by the item object, so a reload that brings new objects builds fresh rows
  let shown = new WeakMap();
  const keepRow = (o, make) => { if (!shown.has(o)) shown.set(o, make()); return shown.get(o); };
  function stageRows(key, cap) {
    const w = D().tools?.memory_use;
    const rows = {
      extract: () => [...waiting(), ...D().memories].sort((a, b) => time(b.created_at) - time(a.created_at)).slice(0, cap).map((m) => row(kind(m.kind), m.text, `${D().memories.includes(m) ? "승인됨" : "승인 대기"} · ${tag(m, "event_id:") ? "대화에서 · " : ""}${ago(m.created_at)}`, "")),
      classify: () => byKind(waiting().filter((m) => !m.classification).slice(0, cap)),
      judge: () => toCheck().slice(0, cap).map(([m, u]) => keepRow(m, () => {
        const r = row("안 쓰임", m.text, u.unused ? `쓰였다는 보고 없이 ${num(u.unreceipted)}번 건넸어요` : `${w.days}일 동안 ${num(u.injected)}번 건넸는데 답에 쓰였다는 표시가 없어요`, ""), err = el("small", "ov-win-err", "");
        r.lastChild.append(button("맞아요, 유지", "small", null, () => { ctx.keepMemory?.(m.id); r.remove(); }),
          button("고치기", "small", null, () => editMemory(m, m.id)), button("잊기", "small", null, () => DR().openAfter(err, { title: "왜 잊나요?", confirmLabel: "잊기", reason: "unused", onConfirm: async (why) => {
            await removeMemory(m, why); r.remove(); await reload();
          } }))); r.firstChild.append(err);
        return r;
      })),
      dream: () => dreamItems().slice(0, cap).map((c) => keepRow(c.dream, () => {
        const t = c.dream.maintenance || {}, ev = t.evidence, wrap = el("div", "ov-win-proposal"), panel = el("div", "ov-win-proposal-panel"); panel.hidden = true;
        const meta = t.change ? (CHANGES[t.change.action]?.ask ? "되돌릴 수 없는 일이라 사람이 정해요" : "에이전트가 묻는 거라 사람이 정해요") : doubtOf(t) ? doubtOf(t)[1] : !t.memory ? `→ ${clip(memText(t.retire?.id), 40)}` : ev ? (t.type === "lesson_often_failing" ? `자주 어기는 교훈 · ${num(ev.samples)}번 중 ${num(ev.passed)}번만 지켜졌어요` : `자주 어기는 규칙 · 통과율 ${Math.round((ev.pass_rate || 0) * 100)}% (${num(ev.passed)}/${num(ev.samples)})`) : t.type === "lesson_often_failing" ? "실패가 잦은 교훈" : "자주 어기는 규칙";
        const toggle = button("결정하기 ⌄", "small", null, () => { panel.hidden = !panel.hidden; toggle.textContent = panel.hidden ? "결정하기 ⌄" : "접기 ⌃"; if (!panel.hidden && !panel.childElementCount) panel.append(...dreamDecision(c, () => redraw?.())); });
        wrap.append(row(c.label, c.text, meta, "", [toggle]), panel);
        return wrap;
      }))
    };
    return rows[key]?.() || [];
  }
  // 분류: the candidates under one header per kind, in the KIND order, each header with its count
  function byKind(list) {
    const groups = new Map(Object.keys(KIND).map((k) => [k, []]));
    for (const m of list) { if (!groups.has(m.kind)) groups.set(m.kind, []); groups.get(m.kind).push(m); }
    return [...groups].filter(([, ms]) => ms.length).flatMap(([k, ms]) => {
      const h = el("div", "ov-win-group"); h.append(tagEl(kind(k)), el("small", "", `${num(ms.length)}건`));
      return [h, ...ms.map((m) => keepRow(m, () => reviewRow(m)))];
    });
  }
  const itemCount = (rows) => rows.filter((r) => !r.classList.contains("ov-win-group")).length;
  // 분류 row: the whole candidate and the way to decide it
  function reviewRow(c) {
    const dupText = c.classification?.dup_hint && D().memories.find((m) => m.id === c.classification.dup_hint)?.text;
    return row(kind(c.kind), c.text, [dupText ? `“${clip(dupText, 40)}”와 같은 뜻` : c.conflict_id ? "충돌 중" : c.classification?.risk_reasons?.[0] || "", c.summary ? `요약: ${c.summary}` : "", ago(c.created_at)].filter(Boolean).join(" · "), "",
      [button("확인하기", "small", null, () => openReview(c))]);
  }

  // 불러오기 (592:53571): the newest context receipts from GET /v1/recalls. A receipt keeps what was handed out with its score and
  // lanes, not the question, what fell below the cut or how long it took, so those parts of the design are not drawn.
  const LANE = { exact: "이름으로 바로 찾았어요", keyword: "같은 낱말이 있어요", vector: "뜻이 비슷해요", relation: "이어진 기억이에요" };
  const LANE_SHORT = { exact: "이름", keyword: "낱말", vector: "뜻", relation: "연결" };
  // why one memory was handed out, in words: a pinned one has no score; otherwise the lanes that found it
  const recallWhy = (it) => (it.score == null ? "늘 넣는 기억이에요 (고정)" : (it.lanes || []).map((l) => LANE[l] || l).join(" · ") || "검색으로 찾았어요");
  // where a recall went: owner/name for a repository, a folder with no remote ("path:" + hash) or no project at all
  const recallWhere = (x) => (!x.project_key ? "프로젝트 밖" : x.project_key.startsWith("path:") ? "저장소 없는 폴더" : x.project_key);
  // which coding agent asked (X-Arkism-Client); receipts from before the server kept it have none
  const CLIENT = { claude_code: "Claude Code", "claude-code": "Claude Code", codex: "Codex", zcode: "ZCode", gemini: "Gemini CLI", grok: "Grok", deepseek: "DeepSeek", opencode: "OpenCode", cursor: "Cursor", hermes: "Hermes Agent" };
  const clientName = (c) => (c ? CLIENT[c] || c : "이전 기록");
  let recalls = null, redrawing = false; // one GET /v1/recalls per opened window; a redraw after the names arrive reuses it
  // 불러오기 opens wide: one row per session (its recalls folded together), the picked session's recalls on the right.
  // Receipts with no session (older ones) fold into one "세션 정보 없음" row per client.
  let recallWin = null;
  function wideRecall(sel = null, who = "all") {
    const d = shell("불러오기", "", "에이전트가 세션에서 넣어 준 기억이에요. 한 줄이 세션 하나예요", "recall");
    recipe(d, { wide: "recall", args: [sel, who] });
    recallWin = d; redraw = () => wideRecall(sel, who);
    const list = el("div", "ov-wide-list"), detail = el("div", "ov-wide-detail"), chipHost = el("div"), top = el("div", "ov-wide-sum");
    const g = state.connection.generation;
    if (recalls?.g !== g) { // one GET /v1/recalls per open (open() drops it); chips and picks reuse it
      const rc = recalls = { g };
      rc.p = request(`/v1/recalls?${query({})}`).then((r) => { rc.v = r; }, (e) => { rc.err = e; }).then(() => { if (dlg && dlg === recallWin) redraw?.(); });
    }
    twoPane(d, filterBar([], el("span"), chipHost), list, detail); list.before(top);
    if (recalls.err) { list.append(el("p", "ov-win-empty", "불러오기 기록을 읽지 못했어요.")); return; }
    if (!recalls.v) { list.append(el("p", "ov-win-empty", "불러오는 중…")); return; }
    const all = (recalls.v.items || []).filter((x) => x.items?.length);
    if (!all.length) { list.append(el("p", "ov-win-empty", "아직 불러온 기록이 없어요.")); return; }
    // sessions, newest first (receipts come newest first)
    const groups = new Map();
    for (const x of all) {
      const key = `${x.client || ""}\n${x.session_id || ""}`;
      if (!groups.has(key)) groups.set(key, { key, client: x.client || "", session: x.session_id || "", recalls: [] });
      groups.get(key).recalls.push(x);
    }
    const sessions = [...groups.values()], clients = [...new Set(sessions.map((s) => clientName(s.client)))];
    chipHost.append(chipBar([["all", "전체", sessions.length], ...clients.map((c) => [c, c, sessions.filter((s) => clientName(s.client) === c).length])], who, (k) => wideRecall(null, k)));
    const shown = sessions.filter((s) => who === "all" || clientName(s.client) === who), receipts = shown.flatMap((s) => s.recalls);
    // what one recall hands out on average, by kind
    const count = {}; for (const x of receipts) for (const it of x.items) { const m = memOf(it.memory.id); if (m) count[m.kind] = (count[m.kind] || 0) + 1; }
    const kinds = el("div", "ov-kinds"); kinds.append(el("span", "", `세션 ${num(shown.length)}개 · ${num(receipts.length)}번 불러옴, 한 번에 평균`));
    for (const [k2, n] of Object.entries(count)) { const t = tagEl(kind(k2)); t.textContent += ` ${num(Math.round(n / receipts.length * 10) / 10)}개`; kinds.append(t); }
    top.append(kinds);
    if (!shown.length) { list.append(el("p", "ov-win-empty", "이 제공자의 기록이 없어요.")); return; }
    const title = (s) => `${clientName(s.client)} · ${s.session ? `세션 ${s.session.slice(0, 8)}` : "세션 정보 없음"}`;
    const memCount = (s) => new Set(s.recalls.flatMap((x) => x.items.map((it) => it.memory.id))).size;
    const cur = shown.find((s) => s.key === sel) || shown[0];
    for (const s of shown) {
      const r = el("div", `ov-wide-row${s === cur ? " on" : ""}`), t = el("div", "ov-wide-row-t"), l1 = el("div", "ov-win-item-t");
      r.tabIndex = 0; r.setAttribute("role", "button"); r.setAttribute("aria-pressed", String(s === cur));
      l1.append(el("span", "ov-win-item-title", title(s))); t.append(l1);
      t.append(el("small", "", [...new Set(s.recalls.map(recallWhere))].join(", ")));
      const right = el("div", "ov-wide-row-r"); right.append(el("span", "", `${num(s.recalls.length)}번 · 기억 ${num(memCount(s))}개`), el("span", "", ago(s.recalls[0].created_at)));
      r.append(t, right);
      const pick = () => wideRecall(s.key, who);
      r.addEventListener("click", pick); r.addEventListener("keydown", (e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); pick(); } });
      list.append(r);
    }
    const when = (v) => new Date(v).toLocaleString(loc(), { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });
    const h = el("div", "ov-detail-head"); h.append(el("span", "ov-win-tag", clientName(cur.client)), el("small", "", cur.session || "세션 정보 없음"));
    detail.append(h, el("h3", "", `이 세션에 ${num(cur.recalls.length)}번, 기억 ${num(memCount(cur))}개를 넣어 줬어요`));
    // each recall of the session, newest first, with what it handed out
    for (const x of cur.recalls) {
      const items = el("div", "ov-detail-list");
      for (const it of x.items) {
        const m = memOf(it.memory.id), b = el("div", "ov-recall-item");
        b.append(el("b", "", `${num(it.rank || 0)}위`), ...(m ? [tagEl(kind(m.kind))] : []), el("p", "", clip(memText(it.memory.id).split("\n")[0], 160)), el("small", "", recallWhy(it)));
        if (m) { b.classList.add("ov-win-click"); b.tabIndex = 0; b.setAttribute("role", "button"); b.title = "기억 열기"; b.addEventListener("click", () => editMemory(m, m.id)); }
        items.append(b);
      }
      const sec = el("div", "ov-detail-sec"); sec.append(el("small", "", `${when(x.created_at)} · ${recallWhere(x)} · 기억 ${num(x.items.length)}개`), items); detail.append(sec);
    }
    // the raw numbers stay one click away: score 0–1 (higher = closer to the question) and the search lanes
    const more = el("details", "ov-recall-more ov-score"), sum = el("summary", "", "점수 보기");
    more.append(sum, el("p", "", "점수는 0~1이에요. 1에 가까울수록 질문과 가깝다고 봤어요."), ...cur.recalls.flatMap((x) => x.items).map((it) => el("p", "", `${num(it.rank || 0)}위 · ${it.score == null ? "고정 (점수 없음)" : `점수 ${it.score.toFixed(2)}`} · ${(it.lanes || []).map((l) => LANE_SHORT[l] || l).join(", ") || "—"}`)));
    detail.append(more);
  }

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
    : /_private_/.test(code) ? "비공개 내용이 있어 분석하지 않았어요" : "분석하지 못했어요. 계속되면 설정 › 정보 › 문제 해결에서 점검해 주세요");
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
    const why = stopped && note("r", `${stopped}이에요`, auth ? "서버가 분석 요청을 거부했어요. 에이전트 로그인을 확인해 주세요." : stale ? (state.mode === "local" ? "최근 2시간 동안 분석이 돌지 않았어요. Arkism 앱이 켜져 있는 동안에만 분석해요. 설정 › 정보 › 문제 해결에서 점검해 주세요." : "최근 2시간 동안 서버의 분석이 돌지 않았어요. 서버에서 아래 명령으로 이유를 확인하고, 예약 작업(arkism capture drain)이 켜져 있는지 봐 주세요.") : "분석은 돌고 있지만 대화가 끝나지 않았거나 기다리는 중이에요.");
    if (auth) box.append(button("에이전트 설정 열기", "ghost small", null, (e) => { e.target.closest("dialog")?.close(); state.settingsTab = "agents"; go("settings"); }));
    else if (stopped && stale && state.mode !== "local") { const r = el("div", "ov-sum-cmd"); r.append(el("code", "", RUN_CMD), copy()); box.append(r); }
    return why ? [why, box] : [box];
  }
  // the 7-day total from the server, not the 50 rows one page holds (owner: exact counts)
  // messages and tokens over every 7-day session when the server sums them (an older server: the loaded rows)
  const msgSum = (ses) => env.sessionsSums?.()?.messages ?? ses.reduce((a, x) => a + (x.messages || 0), 0);
  const tokSum = (ses) => env.sessionsSums?.()?.tokens ?? ses.reduce((a, x) => a + (x.tokens || 0), 0);
  const seenLine = (ses) => { const t = env.sessionsTotal?.() || 0; return t <= ses.length ? `최근 대화 ${num(ses.length)}개` : env.sessionsSums?.() ? `최근 7일 대화 ${num(t)}개` : `최근 7일 대화 ${num(t)}개 중 최근 ${num(ses.length)}개`; };
  // the bars sort the loaded rows by state; say so when the sentence above counts more
  const barsNote = (ses) => ((env.sessionsTotal?.() || 0) > ses.length && env.sessionsSums?.() ? [el("p", "ov-win-empty", `막대는 최근 대화 ${num(ses.length)}개 기준이에요.`)] : []);
  // 분석: what went in (the 7-day sessions and their messages) and what came out (candidates by kind, and how each ended)
  function analysisBox() {
    const ses = env.sessions(), st = ses.map(sessionState), wk = Date.now() - 7 * 24 * HOUR;
    const n = { ok: st.filter((x) => x.tone === "ok").length, wait: st.filter((x) => x.tone === "wait").length };
    const inBox = block("분석한 대화", el("p", "ov-sum-line", `${seenLine(ses)}, 메시지 ${num(msgSum(ses))}개를 봤어요.`),
      barList([["후보가 나온 대화", n.ok], ...(n.wait ? [["분석 기다리는 대화", n.wait]] : []), ["후보가 안 나온 대화", ses.length - n.ok - n.wait]], Math.max(1, ses.length)), ...barsNote(ses));
    const rej = readOnce("rejected", () => request(`/v1/memory_candidates?${query({ status: "rejected", created_from: new Date(wk).toISOString(), limit: 100 })}`));
    const rejected = rej.v?.items || [], pending = waiting(), approved = D().memories.filter((m) => tag(m, "event_id:") && time(m.created_at) >= wk);
    const kinds = {}; for (const m of [...pending, ...approved, ...rejected]) kinds[m.kind] = (kinds[m.kind] || 0) + 1;
    const out = [...pending, ...approved, ...rejected].length, dup = pending.filter((c) => c.classification?.dup_hint).length, clash = pending.filter((c) => c.conflict_id || c.status === "conflicted").length;
    const outBox = block("나온 것", ...(out ? [barList(Object.entries(kinds).sort((a, b) => b[1] - a[1]).map(([k, c]) => [kind(k), c, k]))] : [el("p", "ov-win-empty", "아직 나온 후보가 없어요.")]),
      cellRow([["승인 대기", `${num(pending.length)}건`], ["승인됨 (7일)", `${num(approved.length)}건`], ["중복 의심", `${num(dup)}건`], ["서로 다름", `${num(clash)}건`], ["버림 (7일)", rej.v ? `${num(rejected.length)}건` : rej.err ? "—" : "…"]]));
    const why = {}; for (const c of rejected) { const r = (c.review?.reason || "이유 없음").trim(); why[r] = (why[r] || 0) + 1; }
    const top = Object.entries(why).sort((a, b) => b[1] - a[1]).slice(0, 3);
    if (top.length) { const l = el("div", "ov-sum-why"); l.append(el("small", "", "버린 이유")); for (const [r, c] of top) { const p = el("p", ""); p.append(el("span", "", clip(r, 60)), el("strong", "", `${num(c)}건`)); l.append(p); } outBox.append(l); }
    const box = el("div", "ov-sum-grid"); box.append(inBox, outBox);
    return box;
  }
  // one POST /v1/usage/sessions/archives per set of shown sessions (≤50); archiveOf reads the last answer back by row id
  let lastArc = null;
  function archives(ids) {
    ids = ids.filter(Boolean);
    lastArc = ids.length ? readOnce(`archives|${ids.join(",")}`, () => request("/v1/usage/sessions/archives", { method: "POST", body: JSON.stringify({ scope: state.scope, ids }) })) : { v: { items: [] } };
    return lastArc;
  }
  const day = (v) => new Date(v).toLocaleDateString(loc(), { month: "numeric", day: "numeric" });
  const ARC = { expired: ["원문 만료", "만료됐어요"], unsupported: ["원문 못 읽음", "이 형식은 아직 볼 수 없어요"], none: ["원문 없음", "보관된 원문이 없어요"] };
  function archiveOf(id) {
    const x = lastArc?.v?.items?.find((y) => y.id === id);
    if (!x) return lastArc?.v?.missing?.includes(id) ? { short: ARC.none[0], long: ARC.none[1] } : null;
    const exp = x.archives?.find((a) => a.state === "active")?.expires_at, left = exp ? Math.max(0, Math.ceil((time(exp) - Date.now()) / (24 * HOUR))) : null;
    if (x.state === "active") return { short: left == null ? "원문 보관 중" : `원문 D-${left}`, long: exp ? `${day(exp)}까지 (${num(left)}일 남음)` : "보관 중" };
    const [short, long] = ARC[x.state] || ARC.none; return { short, long };
  }
  // 대화 저장: how many dialogues came in, how many led to memories, and whether their text is still kept (POST /v1/usage/sessions/archives).
  // Shown above the session list when 대화 저장 opens (wideSessions with stage).
  function collectBox() {
    const ses = env.sessions(), st = ses.map(sessionState), arc = archives(ses.slice(0, 50).map((x) => x.id));
    const states = {}; for (const x of arc.v?.items || []) states[x.state] = (states[x.state] || 0) + 1;
    const soon = (arc.v?.items || []).flatMap((x) => x.archives || []).map((a) => time(a.expires_at)).filter(Boolean).sort((a, b) => a - b)[0];
    const left = soon ? Math.max(0, Math.ceil((soon - Date.now()) / (24 * HOUR))) : null;
    const savedBox = block("저장한 대화", el("p", "ov-sum-line", `${seenLine(ses)}, 메시지 ${num(msgSum(ses))}개, 토큰 ${num(tokSum(ses))}개를 저장했어요.`),
      barList([["기억·후보가 나온 대화", st.filter((x) => x.tone === "ok").length], ["아직 안 나온 대화", st.filter((x) => x.tone !== "ok").length]], Math.max(1, ses.length)), ...barsNote(ses));
    const keptBox = block("원문 보관", ...(arc.err ? [el("p", "ov-win-empty", /HTTP 4(00|04)|not_found|invalid/.test(arc.err.message || "") ? "이 서버는 원문 보관 상태를 아직 알려 주지 않아요." : `보관 상태를 읽지 못했어요. ${globalThis.ArkismKeep.errorText(arc.err)}`)]
      : !arc.v ? [el("p", "ov-win-empty", "불러오는 중…")]
      : [cellRow([["보관 중", `${num(states.active || 0)}개`], ["만료됨", `${num(states.expired || 0)}개`], ["원문 없음", `${num((states.none || 0) + (states.unsupported || 0) + (arc.v.missing?.length || 0))}개`]]),
        el("p", "ov-sum-line", `원문은 저장 뒤 7일 동안만 보관돼요.${left == null ? "" : left ? ` 가장 먼저 지워지는 원문은 ${num(left)}일 남았어요.` : " 오늘 지워지는 원문이 있어요."}`)]));
    const box = el("div", "ov-sum-grid"); box.append(savedBox, keptBox);
    return box;
  }

  // every stage opens a wide window (2026-10-28: the small stage window is gone); extract · classify · judge · dream share wideStage
  const WIDE_STAGE = { collect: () => wideSessions("", "", true), extract: () => wideStage("extract"), classify: () => wideStage("classify"), review: () => openReview(),
    recall: () => wideRecall(), trace: () => wideTrace(), judge: () => wideStage("judge"), dream: () => wideStage("dream"), active: () => wideActive() };
  function open(key) {
    if (!redrawing) { recalls = null; once.clear(); } // a fresh open reads again; a redraw after names arrive reuses what it read
    redrawing = false;
    (WIDE_STAGE[key] || WIDE_STAGE.active)();
  }
  // left: what the stage does and its numbers; right: the stage's list, every row in full, 60 more each time it scrolls to the end
  function wideStage(key) {
    const s = env.stages().find((x) => x.key === key) || { label: key, tiles: [] }, spec = [...SPEC[key]];
    if (key === "extract") spec[3] = `AI (${window.ArkismHomeStart?.extractorName(D().tools) || "확인 중"})`; // the CLI that runs it, named as 홈 names it
    const d = shell(s.label, s.badge?.[0] ?? null, null, key, s.badge?.[1]);
    d.classList.add(`ov-win-${key}`); recipe(d, { key }); shown = new WeakMap();
    redraw = () => { redrawing = true; open(key); };
    const body = el("div", "ov-wide-body"), left = el("div", "ov-wide-left"), right = el("div", "ov-wide-right ov-stage-list");
    const tiles = el("div", "ov-win-tiles");
    for (const [v, l] of s.tiles || []) { const t = el("div", "ov-win-tile"); t.append(el("strong", "", v), el("span", "", l)); tiles.append(t); }
    left.append(tiles, el("p", "ov-stage-what", `${tr(spec[0])}. ${tr(spec[2])}, ${tr(spec[3])}.`));
    if (s.counts) {
      const chart = el("div", "ov-win-chart"), max = Math.max(1, ...s.counts), bars = el("div", "ov-win-bars");
      chart.append(el("div", "ov-win-chart-title", "최근 24시간"));
      s.counts.forEach((n, k) => { const b = el("i", n ? (s.row?.[k] === "r" ? "r" : s.row?.[k] === "a" ? "a" : "") : "none"); b.style.height = `${6 + (n / max) * 54}px`; b.title = `${n}`; bars.append(b); });
      chart.append(bars, el("div", "ov-win-axis", "24시간 전 ··· 지금")); left.append(chart);
    }
    if (key === "extract") left.append(...runBox(s.badge?.[1] === "r" ? s.badge[0] : ""), analysisBox());
    if (key === "classify") left.append(note("n", "확인하기를 누르면 그 기억으로 가요", "글을 다 읽고 저장하거나 버려요. 고르는 건 사람이에요."));
    if (key === "judge") left.append(note("a", "건넸는데 답에 안 쓰인 기억이에요", "아직 맞으면 유지, 틀렸으면 고치기, 필요 없으면 잊기를 눌러 주세요."));
    if (key === "dream") left.append(note("n", "골라야 바뀌어요", "지운 기억도 이력에 남아요."));
    const total = expandTotal(key), head = el("div", "ov-win-list-title", LIST_TITLE[key]), ul = el("div", "ov-win-list"), foot = el("p", "ov-wide-foot-note", "");
    let cap = 60;
    const fill = () => { const rows = stageRows(key, cap), n = itemCount(rows); ul.replaceChildren(...(rows.length ? rows : [el("p", "ov-win-empty", "지금 보여 줄 항목이 없어요.")])); foot.textContent = total > n ? `${num(total)}건 중 ${num(n)}건 · 내리면 더 나와요` : ""; if (n < cap) cap = Infinity; };
    right.addEventListener("scroll", () => { if (cap === Infinity || right.scrollTop + right.clientHeight < right.scrollHeight - 40) return; cap += 60; fill(); });
    fill();
    if (key === "extract") head.append(button("세션 기록 보기 ›", "ghost small", null, () => wide("sessions")));
    right.append(head, ul, foot); body.append(left, right); d.append(body);
  }
  function expandTotal(key) {
    // the server's totals when known: the loaded rows stop at a page
    const wt = state.waitingTotals, mt = state.memoryTotals;
    return { extract: (wt?.total ?? waiting().length) + (mt?.active ?? D().memories.length), classify: wt?.unclassified ?? waiting().filter((m) => !m.classification).length,
      judge: Math.max(toCheck().length, mt?.idle ?? 0), dream: dreamItems().length }[key] || 0;
  }
  // 안 쓰임: returned unused_after times since its last record_memory_usage receipt (host memory_use), or injected 3+ times
  // with neither a receipt nor an answer restating it (the estimate). A person decides; nothing is demoted on its own.
  const idle = (u) => !!u && (u.unused || (u.injected >= 3 && !u.used && !u.estimated));
  // 쓰임 확인's list: idle memories the person has not already kept (맞아요, 유지)
  const toCheck = () => { const w = D().tools?.memory_use, kept = ctx.kept?.() || []; return D().memories.map((m) => [m, w?.items?.find((x) => x.id === m.id)]).filter(([m, u]) => idle(u) && !kept.includes(m.id)); };
  const note = (tone, a, b, c) => { const n = el("div", `ov-win-note ov-win-note-${tone}`); n.append(el("strong", "", a), el("span", "", b)); if (c) n.append(el("small", "", c)); return n; };

  // ------------------------------------------------------------ wide windows
  // stage is accepted for callers that still pass it; the overview cards open each step, so there is no walker
  function shell(titleText, badgeText, hint, stage, tone) {
    const d = modal("ov-wide-win");
    const head = el("div", "ov-win-head"), t = el("div", "ov-win-title");
    // the dot and badge take the stage's colour on the overview (its health): green, amber or red
    const h = env.stages?.().find((x) => x.key === stage)?.health, tn = ["a", "r", "g"].includes(tone) ? tone : { g: "g", y: "a", o: "a", r: "r" }[h] || "";
    if (tn) d.style.setProperty("--tone", { g: "var(--ov-green)", a: "var(--ov-amber)", r: "var(--ov-red)" }[tn]);
    t.append(el("i", "ov-dot"), el("h2", "", titleText));
    const bt = tone === "a" || tn !== "a" ? tn : ""; // an amber badge means a failure; a merely stale stage tints only the dot
    if (badgeText != null) t.append(el("span", `ov-win-badge${bt ? ` ${bt}` : ""}`, badgeText)); // "" waits for a server total (hidden while empty)
    const r = el("div", "ov-win-step"); if (hint) r.append(el("span", "", hint));
    // no ‹ n / N 단계 › walker: the overview cards already open each step
    const x = button("✕", "ghost small ov-wide-x", null, () => d.close()); x.setAttribute("aria-label", "닫기"); r.append(x);
    head.append(t, r); d.append(head);
    return d;
  }
  const chipBar = (items, cur, set) => { const bar = el("div", "ov-wide-chips"); for (const [k, l, n] of items) { const b = el("button", `ov-wide-chip${k === cur ? " on" : ""}`); b.type = "button"; b.append(document.createTextNode(l), ...(n == null ? [] : [el("small", "", ` ${num(n)}`)])); b.addEventListener("click", () => set(k)); bar.append(b); } requestAnimationFrame(() => bar.querySelector(".on")?.scrollIntoView({ block: "nearest", inline: "nearest" })); return bar; }; // the picked chip stays in view when the row scrolls
  function twoPane(d, bar, listBox, detail) {
    const body = el("div", "ov-wide-body"), left = el("div", "ov-wide-left"), right = el("div", "ov-wide-right");
    left.append(bar, listBox); right.append(detail); body.append(left, right); d.append(body);
  }

  function wide(kindKey, ...args) {
    ({ active: wideActive, sessions: wideSessions, leases: wideLeases, inspect: wideInspect, graph: wideGraph, queue: wideQueue, usage: wideUsage, map: wideMap, trace: wideTrace, recall: wideRecall, ops: wideOps }[kindKey])(...args); // each sets its own recipe, so a redraw can still pop out
  }
  // Search on its own line; under it the sort control at the far left, a divider, then the filter chips on one line that scrolls sideways (never wraps).
  // wide windows: sort first, then the search, then the kind chips on their own line (they wrap, never scroll sideways)
  function filterBar(first, sorter, chipHost) {
    const bar = el("div", "ov-wide-bar"); chipHost.className = "ov-wide-filter";
    bar.append(sorter, ...first, chipHost);
    return bar;
  }
  // A real list of sort orders ([key, label]); onPick gets the key.
  function sortSelect(orders, cur, onPick) {
    const s = el("select", "ov-wide-sort"); s.setAttribute("aria-label", "정렬");
    for (const [k, label] of orders) { const o = el("option", "", label); o.value = k; o.selected = k === cur; s.append(o); }
    s.addEventListener("change", () => onPick(s.value));
    return s;
  }

  // One memory an agent or the tidy-up doubts (maintenance.go invalidationReasons): [title, why, reason code for 지우기, what to check first]
  const DOUBT = {
    outdated: ["이 기억은 이제 맞지 않을 수 있어요. 지울까요?", "지금은 달라진 내용이라고 봤어요.", "stale"],
    incorrect: ["이 기억은 사실과 다를 수 있어요. 지울까요?", "적힌 내용이 사실과 다르다고 봤어요.", "wrong"],
    path_missing: ["이 기억에 적힌 파일을 찾지 못했어요. 지울까요?", "적힌 경로에 파일이 없었어요.", "stale", "파일을 옮겼거나 다른 컴퓨터에만 있을 수도 있어요. 옮겼다면 고치기로 경로를 바꿔 주세요."]
  };
  const doubtOf = (x) => (x.type === "invalidation" ? DOUBT[x.reason] || [DOUBT.outdated[0], "", ""] : null);
  // A dreaming proposal: what stays, what goes to history, and the person's choices (nothing is hard-deleted); 승인 대기 and the 드리밍 window share it
  function dreamDecision(c, done) { // done: after a decision, once the data is reloaded
    const p = c.dream, x = p.maintenance || {}, doubt = doubtOf(x), signal = !!x.memory, merge = x.type !== "contradiction", chg = x.change && CHANGES[x.change.action];
    const h = el("div", "ov-detail-head"); h.append(tagEl("정리"), tagEl(c.label), el("small", "", `정리 제안${c.created_at ? ` · ${ago(c.created_at)}` : ""}`));
    const head = el("div", "ov-detail-group"); head.append(h, el("h3", "", chg ? chg.title : doubt ? doubt[0] : signal ? (x.type === "lesson_often_failing" ? "이 교훈이 자주 실패해요. 다시 볼까요?" : "이 규칙을 자주 어겨요. 다시 볼까요?") : merge ? "비슷한 기억 2개, 하나로 합칠까요?" : "서로 다른 말을 하는 기억, 새 것으로 바꿀까요?"));
    const g = el("div", "ov-detail-group"), cmp = el("div", "ov-detail-list");
    const card = (cls, label, id) => { const b = el("div", `ov-cmp ${cls}`); b.append(el("small", "", label), el("span", "", memText(id))); cmp.append(b); };
    if (signal) { card("", "대상 기억", x.memory.id); const ev = x.evidence; if (ev) cmp.append(el("p", "", `최근 ${num(ev.samples)}번 중 ${num(ev.passed)}번만 지켜졌어요.`)); }
    // the pair as it would end up: + stays, − goes to history; the proposal itself and each preview draw through it
    const pair = (stay, gone) => { cmp.replaceChildren(); stay.forEach((r) => card("diff-add", "남길 기억", r?.id)); gone.forEach((r) => card("diff-del", "이력으로 넘길 기억", r?.id)); };
    if (chg) { cmp.append(el("p", "", chg.what)); const on = changeOn(x.change); if (on) { const o = el("p", "mono", on); o.dataset.noI18n = ""; cmp.append(o); } }
    else if (!signal) pair([x.keep], [x.retire]);
    const why = [{ same_meaning: "두 기억이 같은 말을 해요.", more_specific: "남길 기억이 더 자세해요. 다른 하나의 내용이 거기에 들어 있다고 봤어요.", newer_replaces_older: "새 기억이 예전 기억과 반대예요. 지금 생각은 새 기억이라고 봤어요." }[x.reason], doubt?.[1], doubt?.[3]].filter(Boolean);
    const st = el("p", "ov-win-err", ""), act = el("div", "ov-detail-actions");
    // done with the message above the window kept: it hangs on the window that done draws anew
    const redone = () => { const said = dlg?.querySelector(":scope > .dlg-notice"); done(); if (said && dlg && !said.isConnected) dlg.append(said); };
    // invalid_request here means an older server without this decision (forget_both)
    const go2 = async (decision, extra = {}) => { act.querySelectorAll("button").forEach((b) => (b.disabled = true));
      try { await request(`/v1/maintenance_proposals/${encodeURIComponent(p.id)}/decide`, { method: "POST", body: JSON.stringify({ scope: state.scope, expected_revision: p.revision, decision, ...extra }) }); await reload(); done(); }
      catch (er) {
        if (er.message === "revision_conflict") { ctx.notice?.("기억이 바뀌어 이 제안은 낡았어요."); await reload(); redone(); return; } // nothing left to decide: the row goes
        const error = er.message === "invalid_request" ? "서버가 아직 이 선택을 몰라요. 서버를 최신 판으로 올린 뒤 다시 해 주세요." : `처리하지 못했어요: ${er.message}`; st.textContent = error; act.querySelectorAll("button").forEach((b) => (b.disabled = false)); return { error }; } };
    // 지우기: either memory or both, with a reason; each removed memory keeps it in its history
    // an older server answers forget_both with invalid_request, so 둘 다 is left out there (the banner asks for an update)
    const pairTargets = [["forget_retire", "넘길 기억"], ["forget_keep", "남길 기억"], ["forget_both", "둘 다"]].filter(([v]) => v !== "forget_both" || !state.serverLacks?.has("forget_both"));
    const forget = button("지우기", "small danger", null, () => DR().openAfter(act, { targets: signal ? null : pairTargets, reason: doubt?.[2],
      target: signal ? "forget" : "forget_retire", onConfirm: ({ code, note, target }) => go2(target, DR().rejectFields({ code, note })) }));
    const stale = DR().maybeStale(p, proposalRefs(x).map((ref) => memOf(ref.id))) ? [DR().staleHint()] : [];
    if (chg) {
      // an agent only asks; a person accepts after typing the project id, which the server checks again before it deletes
      const id = state.scope?.project_id || "";
      // the other changes: accept only records that a person agrees; they then make the change on its own screen
      if (state.caps?.actions?.review_decide !== false && (!chg.cap || state.caps?.actions?.[chg.cap] !== false))
        act.append(chg.ask ? button(chg.ok, "small danger", null, async () => { if (await window.askTyped(chg.ask(id), id, chg.ok)) void go2("accept", { confirm: id }); })
          : button("좋아요", "small primary", null, () => go2("accept")), button("그대로 두기", "small", null, () => go2("dismiss")));
      else act.append(el("small", "ov-detail-hint", "이 제안은 사람만 정할 수 있어요."));
    } else if (doubt) act.append(forget, button("고치기", "small", null, () => editMemory(memOf(x.memory.id), x.memory.id, redone)), button("그대로 두기", "small", null, () => go2("dismiss")), ...stale);
    else if (signal) act.append(button("다시 볼게요", "small primary", null, () => go2("accept")), button("괜찮아요", "small", null, () => go2("dismiss")), forget, ...stale);
    else {
      // a choice first shows its result in place; only 이대로 적용 sends it, 취소 puts the proposal back
      const RESULT = { accept: [[x.keep], [x.retire], "남길 기억은 계속 쓰고, 넘길 기억은 기억 이력에 남아요."], swap: [[x.retire], [x.keep], "남길 기억은 계속 쓰고, 넘길 기억은 기억 이력에 남아요."],
        dismiss: [[x.keep, x.retire], [], "두 기억을 다 그대로 써요. 같은 제안은 다시 하지 않아요."] };
      const choices = [button(merge ? "제안대로 합치기" : "제안대로 바꾸기", "small primary", null, () => preview("accept")), button("반대로 남기기", "small", null, () => preview("swap")), button("둘 다 두기", "small", null, () => preview("dismiss")), forget, ...stale];
      const back = () => { pair([x.keep], [x.retire]); act.replaceChildren(...choices); st.textContent = ""; };
      const preview = (decision) => { const [stay, gone, note] = RESULT[decision]; pair(stay, gone); cmp.prepend(el("p", "", "적용하면 이렇게 돼요. 아직 바뀌지 않았어요."), el("p", "", note));
        act.replaceChildren(button("이대로 적용", "small primary", null, () => go2(decision)), button("취소", "small", null, back)); };
      act.append(...choices);
    }
    g.append(cmp, ...why.map((w) => el("p", "ov-detail-why", w)), act, el("small", "ov-detail-hint", chg ? (chg.ask ? "그대로 두기를 누르면 아무것도 지워지지 않아요." : "그대로 두기를 누르면 아무것도 바뀌지 않아요.") : doubt ? "그대로 두기를 누르면 계속 써요. 지운 기억은 지운 이유와 함께 기억 이력에 남아요." : signal ? "다시 볼게요·괜찮아요는 기억을 바꾸지 않아요. 지운 기억은 지운 이유와 함께 기억 이력에 남아요." : "아주 지우지는 않아요. 넘기거나 지운 기억은 기억 이력에 남아요."), st);
    return [head, g];
  }
  const proposalRefs = (x) => (x.change ? [] : x.memory ? [x.memory] : [x.keep, x.retire]).filter(Boolean);
  // change proposals an agent may raise but never carry out (maintenance_change.go changeActions). Deleting this space or
  // emptying its memories run on accept after a typed project id (spaces.js asks the same way); the rest only record a yes.
  const agree = (label) => ({ label, title: "에이전트가 바꾸자고 해요", what: "좋아요를 누르면 동의했다고만 남아요. 바꾸는 건 사람이 직접 해요." });
  // what the change is about, as the agent named it: a title, folder, space id or the target record
  const changeOn = (c) => { const v = c.params && typeof c.params === "object" ? c.params : {}; return [v.title, v.path, v.project_id, c.target].find((t) => typeof t === "string" && t) || ""; };
  const CHANGES = {
    knowledge_folder_create: agree("위키 폴더 만들기"), knowledge_page_create: agree("위키 페이지 만들기"), knowledge_page_edit: agree("위키 페이지 고치기"), knowledge_node_delete: agree("위키 페이지 지우기"),
    document_delete: agree("문서 지우기"), mental_model_refresh: agree("주제 요약 새로 쓰기"), mental_model_clear: agree("주제 요약 비우기"), mental_model_delete: agree("주제 지우기"),
    directive_delete: agree("규칙 지우기"), space_config_change: agree("공간 설정 바꾸기"), space_create: agree("새 공간 만들기"),
    space_delete: { label: "공간 지우기", ok: "지우기", cap: "delete_spaces", title: "에이전트가 이 공간을 지우자고 해요", what: "이 공간의 기억·자료·첨부 파일·설정이 모두 지워지고 되돌릴 수 없어요.",
      ask: (id) => `‘${id}’ 공간을 지울까요?\n이 공간의 기억·자료·첨부 파일·설정이 모두 지워지고 되돌릴 수 없어요. 지우려면 프로젝트 ID를 그대로 적어 주세요.` },
    memories_clear: { label: "기억 비우기", ok: "비우기", cap: "delete_memories", title: "에이전트가 이 공간의 기억을 비우자고 해요", what: "기억·후보·관찰이 모두 지워지고 되돌릴 수 없어요. 설정·문서·위키·첨부 파일은 그대로 남아요.",
      ask: (id) => `‘${id}’ 공간의 기억만 비울까요?\n기억·후보·관찰이 모두 지워지고 되돌릴 수 없어요. 설정·문서·위키·첨부 파일은 그대로 남아요. 비우려면 프로젝트 ID를 그대로 적어 주세요.` }
  };
  // 승인 대기 (580:49518 + improvements 592:51366 / 764:61615)
  // 드리밍 정리 제안 (maintenance proposals) wait here too, as [정리] rows with their own decide
  const DREAM_LABEL = { duplicate: "합치기", contradiction: "고치기" };
  const known = (ref) => { const m = ref && memOf(ref.id); return !!m && (ref.revision == null || m.revision === ref.revision); };
  // a proposal whose memory is gone or changed since is hidden, as on the 기억 screen: deciding it would only go stale
  const dreamItems = () => (D().maintenance || []).filter((p) => { const t = p.maintenance || {}; return t.change ? !!CHANGES[t.change.action] : t.memory ? known(t.memory) : known(t.keep) && known(t.retire); }).map((p) => { const t = p.maintenance || {}, chg = t.change && CHANGES[t.change.action];
    return { dream: p, id: p.id, created_at: p.created_at, text: chg ? (!chg.ask && changeOn(t.change)) || chg.title : memText(t.memory?.id || t.keep?.id), label: chg ? chg.label : doubtOf(t) ? "지우기" : t.memory ? "고치기" : DREAM_LABEL[t.type] || "정리" }; });
  // 충돌: the existing memory beside the new candidate, resolved here with the 기억 screen's resolveConflict (its notices and guards);
  // AI 제안 only lights one button and says why, the person still clicks
  const CONFLICT_PICK = { new: "새 내용으로 바꾸기", both: "둘 다 남기기", keep_old: "기존 것 유지" };
  function conflictPanel(c, into, act, st, sec, done) { // done: after a choice, once resolveConflict has reloaded
    // 지우기 in a conflict: the new candidate alone (the old memory stays) or both, with a reason
    const cmp = el("div", "ov-detail-list"), oldCard = el("div", "ov-cmp diff-del"), newCard = el("div", "ov-cmp diff-add"), oldFrom = el("details", "mr-more"); oldFrom.hidden = true;
    oldCard.append(el("small", "", "기존 기억"), el("span", "", "불러오는 중…"));
    const agentOf = (m) => { const a = tag(m, "event_id:").split(":")[0]; return a && SL.label(a); };
    newCard.append(el("small", "", ["새 후보", ago(c.created_at), agentOf(c)].filter(Boolean).join(" · ")), el("span", "", c.text));
    cmp.append(oldCard, newCard); sec(into, "충돌하는 두 기억", cmp, oldFrom);
    let old = null;
    request(`/v1/memory_relations/${encodeURIComponent(c.conflict_id)}?${query()}`)
      .then((rel) => { const id = rel?.relations?.find((r) => r.collection === "memories")?.id; return memOf(id) || request(`/v1/memories/${encodeURIComponent(id)}?${query()}`); })
      .then((m) => {
        old = m; const u = usage(m.id), n = u ? u.d30 || u.d7 || 0 : 0;
        oldCard.replaceChildren(el("small", "", ["기존 기억", `${new Date(m.created_at).toLocaleDateString(loc(), { month: "numeric", day: "numeric" })} 저장`, agentOf(m), n ? `${num(n)}번 쓰임` : "아직 안 쓰임"].filter(Boolean).join(" · ")), el("span", "", m.text));
        const box = contextBox(m); if (box) { oldFrom.append(el("summary", "", "기존 기억은 어디서 왔나요"), box); oldFrom.hidden = false; }
      }, () => oldCard.replaceChildren(el("small", "", "기존 기억"), el("span", "", "기존 기억을 불러오지 못했어요.")));
    if (!state.caps?.actions?.review_decide) return; // the same guard as the 기억 screen: no buttons without the right to decide
    const advice = el("div", "ov-verdict"); advice.hidden = true;
    const picks = Object.entries(CONFLICT_PICK).map(([choice, label]) => { const b = button(label, "small", null, async () => {
      act.querySelectorAll("button").forEach((x) => (x.disabled = true));
      // it reports success or failure itself and reloads the memories; on a failure the notice stays and the buttons come back
      if (await ctx.resolveConflict(c, choice)) done();
      else act.querySelectorAll("button").forEach((x) => (x.disabled = false));
    }); b.dataset.choice = choice; return b; });
    // While AI reads, this button cancels; after a failure or a cancel it says 다시 시도.
    let running = null;
    const ai = button("AI 제안", "small", null, async () => {
      if (running) { running.abort(); return; }
      if (!old) { st.textContent = "기존 기억을 불러온 뒤에 AI 제안을 받을 수 있어요."; return; }
      const kit = window.ArkismAIChat?.kit; if (!kit) { st.textContent = "AI 도움을 쓸 수 없어요."; return; }
      const mine = running = new AbortController(); let failed = true;
      ai.textContent = tr("취소"); st.textContent = "AI가 읽는 중… 최대 11분 걸려요.";
      try {
        const prompt = `Two memories an AI agent is given conflict. Decide which the person should keep.\nExisting memory: ${old.text}\nNew candidate: ${c.text}\nAnswer with ONE JSON object: {"pick": "new" | "both" | "keep_old", "reason": "one short Korean sentence"}.`;
        const a = await kit.assist("json", prompt, { persona: { crew: { instructions: "You advise on one memory conflict. Reply with the JSON object only." } }, signal: mine.signal });
        if (a.status !== "done") throw new Error(kit.assistError(a));
        const j = kit.parseJSON(a.output || ""); if (!CONFLICT_PICK[j?.pick]) throw new Error(tr("AI가 고르지 못했어요."));
        for (const b of picks) b.classList.toggle("primary", b.dataset.choice === j.pick);
        advice.replaceChildren(el("strong", "", `AI 제안 · ${tr(CONFLICT_PICK[j.pick])}`), ...(j.reason ? [el("p", "", String(j.reason).slice(0, 200))] : [])); advice.hidden = false;
        st.textContent = ""; failed = false;
      } catch (e) { st.textContent = e.code === "cancelled" ? "AI 제안을 취소했어요. 기억은 그대로예요." : `AI 제안을 받지 못했어요. ${globalThis.ArkismKeep.errorText(e)}`; }
      finally { running = null; ai.textContent = tr(failed ? "다시 시도" : "AI 제안"); }
    });
    const drop = button("지우기", "small danger", null, () => DR().openAfter(act, { targets: [["keep_old", "새 후보"], ["drop", "둘 다"]], target: "keep_old",
      onConfirm: async ({ code, note, target }) => (await ctx.resolveConflict(c, target, { code, note }) ? done() : { error: "지우지 못했어요. 위 알림을 확인해 주세요." }) }));
    // each choice says what happens to the two memories, right under it
    const result = { new: "기존 기억은 이력으로 가요", both: "둘 다 기억으로 써요", keep_old: "새 후보는 버려요" };
    const choices = el("div", "d-choices"); for (const b of picks) { const w = el("div", "d-choice"); w.append(b, el("small", "meta", result[b.dataset.choice])); choices.append(w); }
    into.append(advice); act.append(choices, ai, drop);
  }
  function wideReview(focusId, startKind) {
    const all = waiting(), dreams = dreamItems(), d = shell("새 기억 확인", `${num(all.length + dreams.length)}건`, "위험하지 않은 것은 서버가 스스로 저장해요. 여기 남은 것은 내가 정해요.", "review");
    recipe(d, { wide: "review", args: [focusId, startKind] });
    let q = "", kindF = startKind || "new", picked = false, typeF = "", sel = focusId || (startKind === "dream" ? dreams[0]?.id : all[0]?.id), order = "old"; const checked = new Set();
    const list = el("div", "ov-wide-list"), detail = el("div", "ov-wide-detail"), more = el("div", "ov-wide-foot-note");
    const merges = new Map();
    // the text a person is shaping per candidate, and its AI sparkle state: paint() rebuilds the detail, these outlive it
    const drafts = new Map();
    request(`/v1/merge_proposals?${query({ status: "open" })}`).then((r) => { for (const x of r?.items || []) { const pr = x.merge?.proposal; if (pr?.action === "merge" && pr.candidate?.id) merges.set(pr.candidate.id, x); } if (merges.size && d.isConnected) paint(); }, () => {});
    const chipHost = el("div");
    const search = el("input", "ov-wide-search"); search.placeholder = "후보 찾기"; search.setAttribute("aria-label", "후보 찾기");
    const batch = button("선택 0개 승인", "small", null, async () => { const items = remote.snapshot().items.filter((c) => checked.has(c.id)); if (!items.length) return; batch.disabled = true; let fail = 0; for (const c of items) { const r = await decide(c, "approve", {}, true); if (r?.error) fail++; else checked.delete(c.id); } await reload(); wideReview(null, kindF); if (fail) dlg.querySelector(".ov-wide-foot-note").textContent = `${fail}건은 처리하지 못했어요.`; });
    batch.disabled = true;
    // 정렬 (764:61615): oldest first by default, so nothing waits forever
    const ORDERS = [["old", "오래된 순"], ["new", "최신 순"], ["risk", "위험도 높은 순"]];
    const sorter = sortSelect(ORDERS, order, (k) => { order = k; paint(); });
    // 필터: the kinds sit in a small bubble under this button, not a second chip row; it closes on a click outside or Esc
    const filt = el("div", "ov-filter"), pop = el("div", "ov-filter-pop"), filtBtn = button("필터 ⌄", "ghost small", null, (e) => { e.stopPropagation(); pop.hidden = !pop.hidden; filtBtn.setAttribute("aria-expanded", String(!pop.hidden)); });
    pop.hidden = true; filtBtn.setAttribute("aria-expanded", "false"); filt.append(filtBtn, pop);
    const shut = () => { if (pop.hidden) return false; pop.hidden = true; filtBtn.setAttribute("aria-expanded", "false"); return true; };
    pop.addEventListener("click", (e) => e.stopPropagation()); d.addEventListener("click", shut);
    d.addEventListener("keydown", (e) => { if (e.key === "Escape" && shut()) { e.preventDefault(); filtBtn.focus(); } });
    const bar = filterBar([filt, search, batch], sorter, chipHost);
    const RISK_RANK = { high: 0, medium: 1, low: 2 }, rank = (c) => c.dream ? 2 : RISK_RANK[c.classification?.risk] ?? (confusing(c, merges) ? 1 : 3); // no AI risk yet: 헷갈림 counts as medium
    const byOrder = (a, b) => order === "new" ? time(b.created_at) - time(a.created_at)
      : order === "risk" ? rank(a) - rank(b) || time(a.created_at) - time(b.created_at)
      : time(a.created_at) - time(b.created_at);
    const remote = pagedWindow(d, "/v1/memory_candidates/query", () => ({ q, state: "all", category: ["new", "confusing"].includes(kindF) ? kindF : "", kind: typeF, sort: order === "new" ? "recent" : order }), paint);
    // 자세히 on a card opens that candidate even when it is not on the loaded page (the list pages 50 oldest first)
    const focus = focusId && all.find((c) => c.id === focusId);
    const pinned = (items) => (focus && kindF !== "dream" && !q && !typeF && !items.some((c) => c.id === focusId) ? [focus, ...items] : items);
    const filtered = () => [...(kindF === "dream" ? [] : pinned(remote.snapshot().items)), ...(kindF === "dream" ? dreamItems().filter(c => !q || c.text.toLowerCase().includes(q.toLowerCase())).sort(byOrder) : [])];
    const drawChips = () => { const snap = remote.snapshot(), counts = snap.facets.states || {}, sum = Object.values(counts).reduce((a, b) => a + b, 0);
      const every = (Object.keys(counts).length ? sum : snap.total ?? 0) + dreamItems().length; // the title counts every waiting item and the proposals
      // one kind at a time (never a mixed list); the first open lands on the first kind that has something
      const tabs = [["new", "새 기억 확인", counts.new || 0], ["confusing", "서로 다른 기억", counts.confusing || 0], ["dream", "정리 제안", dreamItems().length]];
      if (!picked && !snap.loading && Object.keys(counts).length && !tabs.find(([k]) => k === kindF)[2]) { const first = tabs.find(([, , n]) => n); if (first) { picked = true; kindF = first[0]; } } // facets count every state, so the switch is safe; the rest of paint loads the new kind
      chipHost.replaceChildren(chipBar(tabs.filter(([k, , n]) => n || k === kindF), kindF, (k) => { picked = true; kindF = k; if (k === "dream") typeF = ""; paint(); }));
      // 종류 in the 필터 bubble: a kind with nothing in it is not offered; the picked one again clears it
      const kinds = Object.entries(snap.facets.kinds || {}).filter(([k, n]) => n || k === typeF);
      pop.replaceChildren(el("small", "ov-filter-label", "종류"), chipBar(kinds.map(([k, n]) => [k, kind(k), n]), typeF, (k) => { typeF = k === typeF ? "" : k; paint(); }));
      filtBtn.textContent = typeF ? "필터 1 ⌄" : "필터 ⌄"; filtBtn.classList.toggle("on", !!typeF);
      filt.hidden = kindF === "dream" || (kinds.length < 2 && !typeF);
      if (!snap.loading) badge.textContent = `${num(every)}건`; }; // the title counts every waiting item, not only the loaded page
    const badge = d.querySelector(".ov-win-badge");
    function paint() {
      drawChips(); const items = filtered(); list.replaceChildren();
      if (!items.length) list.append(el("p", "ov-win-empty", remote.snapshot().loading ? "불러오는 중…" : "지금 보여 줄 후보가 없어요."));
      for (const c of items) {
        if (c.dream) { list.append(dreamRow(c)); continue; }
        const r = el("div", `ov-wide-row${c.id === sel ? " on" : ""}`), cb = el("input"); cb.type = "checkbox"; cb.checked = checked.has(c.id); cb.setAttribute("aria-label", "선택");
        cb.addEventListener("click", (e) => e.stopPropagation()); cb.addEventListener("change", () => { cb.checked ? checked.add(c.id) : checked.delete(c.id); batch.textContent = `선택 ${checked.size}개 승인`; batch.disabled = !checked.size; });
        const t = el("div", "ov-wide-row-t"), l1 = el("div", "ov-win-item-t"), conf = confusing(c, merges); l1.append(...(conf ? [tagEl("서로 다름", "ov-tag-r")] : []), tagEl(kind(c.kind)), el("span", "ov-win-item-title", clip(c.text, 70)));
        const dupText = c.classification?.dup_hint && D().memories.find((m) => m.id === c.classification.dup_hint)?.text;
        t.append(l1, el("small", "", [dupText ? `“${clip(dupText, 24)}”와 같은 뜻` : c.conflict_id ? "충돌 중" : c.classification?.risk_reasons?.[0] || "", ago(c.created_at)].filter(Boolean).join(" · ")));
        const labels = labels0(c, true); if (labels) t.append(labels);
        r.append(cb, t, el("span", `ov-wide-row-r ${time(c.created_at) < Date.now() - 24 * HOUR ? "ov-r-a" : ""}`, waitFor(c.created_at))); r.addEventListener("click", () => { sel = c.id; paint(); }); list.append(r);
      }
      more.replaceChildren(); remote.footer(more);
      const cur = items.find((c) => c.id === sel) || items[0]; sel = cur?.id; list.querySelectorAll(".ov-wide-row").forEach((rw, k) => rw.classList.toggle("on", items[k]?.id === sel)); detailFor(cur);
    }
    search.addEventListener("input", () => { q = search.value.trim(); paint(); });
    // reading order (2026-10-21): what it says → AI 판단 → final text + buttons; then 판단 근거; then 어디서 왔나요·승인하면 as compact meta
    function dreamRow(c) {
      const r = el("div", `ov-wide-row ov-wide-row-dream${c.id === sel ? " on" : ""}`), t = el("div", "ov-wide-row-t"), l1 = el("div", "ov-win-item-t"), x = c.dream.maintenance || {};
      l1.append(tagEl("정리"), tagEl(c.label), el("span", "ov-win-item-title", clip(c.text, 70)));
      t.append(l1, el("small", "", [x.change ? (CHANGES[x.change.action]?.ask ? "되돌릴 수 없어요" : "에이전트 제안") : doubtOf(x) ? doubtOf(x)[1] : x.retire?.id ? `→ ${clip(memText(x.retire.id), 30)}` : x.evidence ? `${num(x.evidence.samples)}번 중 ${num(x.evidence.passed)}번 지켜짐` : "", "정리 제안"].filter(Boolean).join(" · ")));
      r.append(el("span", "ov-wide-row-cb"), t, el("span", "ov-wide-row-r", c.created_at ? waitFor(c.created_at) : "")); r.addEventListener("click", () => { sel = c.id; paint(); });
      return r;
    }
    function dreamDetail(c) { detail.append(...dreamDecision(c, () => { sel = null; wideReview(null, kindF); })); }
    function detailFor(c) {
      detail.replaceChildren();
      if (!c) { detail.append(el("p", "ov-win-empty", "고를 후보가 없어요.")); return; }
      if (c.dream) { dreamDetail(c); return; }
      const k = c.classification, conf = confusing(c, merges), mp = merges.get(c.id), v = k?.verdict;
      const h = el("div", "ov-detail-head"); h.append(...(conf ? [tagEl("서로 다름", "ov-tag-r")] : []), tagEl(kind(c.kind)), el("small", "", `${k?.by ? "AI 분류 · " : ""}${ago(k?.at || c.created_at)}`));
      const labels = labels0(c); if (labels) h.append(labels);
      if (!drafts.has(c.id)) drafts.set(c.id, { text: null, talk: {} });
      // the AI's words go straight into the box: the fixed sentence, or why to drop it
      const dr = drafts.get(c.id), fixText = v?.action === "fix" && v.text ? v.text : "", dropWhy = v?.action === "discard" && v.reason ? v.reason : "";
      // one box (10-18): 고쳐서 저장 saves what is typed here, 버리기 keeps it as the note
      const edit = el("textarea", "ov-detail-edit"); edit.value = dr.text ?? (fixText || dropWhy); edit.rows = 3; edit.placeholder = tr("고칠 내용이나 버리는 이유를 쓰세요"); edit.setAttribute("aria-label", "고쳐서 저장할 내용 또는 버리는 이유");
      // the heading shows what 승인 would save once the person (or the AI sparkle's 저장, which types into the box) changed it
      const title = el("h3", "", dr.text ?? c.text), head = el("div", "ov-detail-group"); head.append(h, title); detail.append(head);
      edit.addEventListener("input", () => { dr.text = edit.value; title.textContent = edit.value.trim() ? edit.value : c.text; });
      const decide1 = el("div", "ov-detail-group"), basisG = el("div", "ov-detail-group ov-detail-group-sub"), metaG = el("div", "ov-detail-group ov-detail-group-sub");
      basisG.append(el("h4", "ov-detail-group-t", "판단 근거")); metaG.append(el("h4", "ov-detail-group-t", "자세한 정보"));
      const sec = (into, title, ...nodes) => { const s2 = el("div", "ov-detail-sec"); s2.append(el("small", "", title), ...nodes); into.append(s2); return s2; };
      // AI 판단 (764:61615): advice only, the buttons below stay the person's
      if (v && VERDICT[v.action]) {
        // one line (10-31): AI 판단 · date · the verdict · 다시 보기; the reason only when the box does not already hold it, kept short
        const box = el("div", "ov-verdict"); if (v.reason && !dropWhy) box.append(el("p", "", clip(v.reason, 140)));
        // 다시 보기: a person asks for a fresh judgement; the hourly AI review writes it, the old one stays until then
        const again = button("", "small ghost icon-btn ov-verdict-again", null, async () => {
          again.disabled = true;
          try { const r = await request(`/v1/memory_candidates/${encodeURIComponent(c.id)}/reclassify`, { method: "POST", body: JSON.stringify({ scope: state.scope, expected_revision: c.revision }) }); Object.assign(c, r || {}); if (c.classification) c.classification.by = ""; detailFor(c); }
          catch (_) { again.disabled = false; again.title = tr("다시 보게 하지 못했어요. 한 번 더 눌러 보세요."); }
        });
        again.append(icon("sparkle")); again.title = tr("AI에게 다시 보게 하기"); again.setAttribute("aria-label", again.title);
        // AI 의미 검사 (592:51366) belongs to this judgement: marks only, a person decides; the note indented under its item
        const checks = el("ul", "ov-checks"); // passed checks are noise: only what failed
        for (const x of k?.semantic || []) { const lab = SEMANTIC[x.check]; if (!lab || x.ok) continue; const li = el("li", `ov-check ${x.ok ? "ok" : "no"}`); const ic = el("span", "ov-check-i", x.ok ? "✓" : "!"); ic.setAttribute("aria-hidden", "true"); li.append(ic, el("span", "", lab[x.ok ? 0 : 1])); if (!x.ok && x.note) li.append(el("small", "ov-check-note", clip(x.note, 120))); checks.append(li); }
        if (checks.children.length) box.append(checks);
        if (!k.by) { again.disabled = true; box.append(el("small", "ov-verdict-wait", "다시 보는 중이에요. 다음 AI 검토(매시 정각)에 바뀌어요.")); }
        const line = el("div", "ov-verdict-line"); line.append(el("small", "", `AI 판단${k.at ? ` · ${new Date(k.at).toLocaleDateString(loc(), { month: "numeric", day: "numeric" })}` : ""}`), el("strong", `ov-verdict-${v.action}`, VERDICT[v.action]), again);
        const s3 = el("div", "ov-detail-sec ov-detail-sec-verdict"); s3.append(line, ...(box.children.length ? [box] : [])); decide1.append(s3);
      }
      // 쓰는 범위 (#524): the AI suggestion is the default pick; the person's pick goes with 승인 and 고쳐서 저장
      const rs = c.reach_suggestion, kindReach = c.reach || (c.kind === "user" ? "personal" : "general"), reachBtns = [];
      // a keyless project suggestion cannot be sent: nothing is picked, and approve sends no reach until a click
      if (rs && dr.reach === undefined) dr.reach = rs.reach !== "project" || rs.reach_project ? rs.reach : null;
      const reachExtra = () => (rs && dr.reach ? { reach: dr.reach, ...(dr.reach === "project" ? { reach_project: rs.reach_project } : {}) } : {});
      const whereNow = el("strong", "", REACH_WHERE[(rs && dr.reach) || kindReach] || REACH_WHERE.general);
      if (rs) {
        const chips = el("div", "ov-wide-chips"); chips.setAttribute("role", "group"); chips.setAttribute("aria-label", tr("쓰는 범위"));
        for (const [val, l] of [["personal", "개인"], ["general", "범용"], ["project", "이 프로젝트만"]]) {
          const b = el("button", "ov-wide-chip", val === rs.reach ? `${l} · AI 추천` : l); b.type = "button";
          if (val === "project" && !rs.reach_project) { b.disabled = true; b.title = tr("어느 프로젝트인지 몰라 고를 수 없어요"); }
          b.addEventListener("click", () => { dr.reach = val; paintReach(); }); reachBtns.push([val, b]); chips.append(b);
        }
        sec(decide1, "쓰는 범위 · AI 추천이 기본, 정하는 건 사람이에요", chips, ...(rs.reason ? [el("p", "", rs.reason)] : []));
      }
      function paintReach() { for (const [val, b] of reachBtns) { b.classList.toggle("on", val === dr.reach); b.setAttribute("aria-pressed", String(val === dr.reach)); } whereNow.textContent = REACH_WHERE[dr.reach || kindReach] || REACH_WHERE.general; }
      if (rs) paintReach();
      // 일어난 때 (#3): the event days the server read from the content; the person fixes or empties them, and they go with 승인 / 고쳐서 저장
      // the days as the server cut them ([from, to), in the bounds' own offset); a person's pick goes back at their own midnights
      const { boundDay, dayStart } = window.ArkismMemoryTime;
      const oc = c.occurred, ocFrom = el("input"), ocTo = el("input");
      ocFrom.type = ocTo.type = "date"; ocFrom.setAttribute("aria-label", "일어난 첫날"); ocTo.setAttribute("aria-label", "일어난 마지막 날");
      if (oc?.from) { ocFrom.value = boundDay(oc.from, undefined, 0, true); ocTo.value = boundDay(oc.to, undefined, -1, true) || ocFrom.value; }
      const ocWas = `${ocFrom.value}~${ocTo.value}`;
      const occurredExtra = () => { // unchanged sends nothing; emptied sends {} (clear); one day filled means that day
        if (`${ocFrom.value}~${ocTo.value}` === ocWas) return {};
        const a = ocFrom.value || ocTo.value, b = ocTo.value || ocFrom.value;
        if (!a) return { occurred: {} };
        return { occurred: { from: dayStart(a), to: dayStart(b, 1) } };
      };
      const ocRow = el("div", "ov-wide-chips"); ocRow.append(ocFrom, el("span", "", "~"), ocTo);
      sec(decide1, oc?.phrase ? `일어난 때 · 글의 "${oc.phrase}"를 보고 정했어요` : "일어난 때", ocRow, el("p", "", oc?.from ? "틀렸으면 고치거나 지우세요. 승인할 때 같이 저장돼요." : "날짜가 있는 일이면 적어 두세요. 비워 둬도 돼요."));
      const oldId = mp?.merge?.proposal?.targets?.[0]?.id || k?.dup_hint, oldMem = oldId && D().memories.find((m) => m.id === oldId);
      if (oldMem) {
        const cmp = el("div", "ov-detail-list"), nw = el("div", "ov-cmp diff-add"), od = el("div", "ov-cmp diff-del"), u = usage(oldId), n = u ? u.d30 || u.d7 || 0 : 0;
        nw.append(el("small", "", "새 후보"), el("span", "", c.text)); od.append(el("small", "", n ? `기존 기억 · ${num(n)}번 쓰임` : "기존 기억"), el("span", "", oldMem.text)); cmp.append(od, nw); sec(decide1, "비교", cmp);
      }
      const st = el("p", "ov-win-err", ""), act = el("div", "ov-detail-actions");
      const go1 = async (action, extra) => { act.querySelectorAll("button").forEach((b) => (b.disabled = true)); const r = await decide(c, action, extra); if (r?.error) { st.textContent = r.error; act.querySelectorAll("button").forEach((b) => (b.disabled = false)); } else { sel = null; wideReview(null, kindF); } };
      if (c.conflict_id || c.status === "conflicted") conflictPanel(c, decide1, act, st, sec, () => { sel = null; wideReview(null, kindF); });
      else {
        const pick = v?.action === "fix" ? "fix" : v?.action === "merge" && mp ? "merge" : v?.action === "discard" ? "reject" : "approve"; // the AI's pick only takes the accent; nothing runs on its own
        const mk = (key, label, fn) => button(label, `small${pick === key ? " primary" : ""}`, null, fn);
        if (mp) act.append(mk("merge", "기존 기억에 합치기", async (e) => {
          const mb = e.currentTarget; act.querySelectorAll("button").forEach((b) => (b.disabled = true));
          try { await request(`/v1/merge_proposals/${encodeURIComponent(mp.id)}/decide`, { method: "POST", body: JSON.stringify({ scope: state.scope, expected_revision: mp.revision, decision: "accept" }) }); merges.delete(c.id); sel = null; await reload(); wideReview(null, kindF); }
          catch (er) { st.textContent = er.message === "revision_conflict" ? "후보나 대상 기억이 바뀌어 이 제안은 낡았어요." : `합치지 못했어요: ${er.message}`; act.querySelectorAll("button").forEach((b) => (b.disabled = false)); mb.focus(); }
        }));
        const typed = () => edit.value.trim();
        act.append(mk("approve", mp || oldMem ? "새 기억으로 승인" : "그대로 승인", () => go1("approve", { ...reachExtra(), ...occurredExtra() })),
          mk("fix", "고쳐서 저장", () => { if (!typed() || typed() === c.text || (dropWhy && typed() === dropWhy)) { st.textContent = tr("위 칸에 고친 내용을 쓰세요."); edit.focus(); return; } go1("edit_approve", { content: typed(), ...reachExtra(), ...occurredExtra() }).catch(() => {}); }),
          // a typed note goes with the reject as is; an empty box still asks why (the server needs a reason)
          mk("reject", "버리기", () => (typed() ? go1("reject", { reason: typed() }) : DR().openAfter(act, { title: "왜 버리나요?", confirmLabel: "버리기", onConfirm: (why) => go1("reject", DR().rejectFields(why)) }))),
          ...(DR().maybeStale(c, [oldMem]) ? [DR().staleHint()] : []));
      }
      if (!c.conflict_id && c.status !== "conflicted") sec(decide1, "고칠 내용 · 버리는 이유", edit); // a conflict has its own choices
      window.ArkismAIChat?.field(edit, { state: dr.talk, title: "기억 다듬기", preset: "You polish one memory an AI agent will be given later: one clear Korean statement of the rule, decision or fact, keeping its meaning and its applicability conditions, nothing added that the text does not say. At most 1000 characters.", context: () => JSON.stringify({ kind: c.kind, original: c.text, summary: c.summary || "" }) });
      decide1.append(act, ...(mp || oldMem ? [el("small", "ov-detail-hint", "합치기는 위 기존 기억에 이 내용을 더해 하나로 만들어요. 새 기억으로 승인하면 둘 다 따로 남아요.")] : []), st); detail.append(decide1);
      // 판단 근거: why it was flagged, the source quote, the meaning checks
      if (conf && (c.summary || k?.risk_reasons?.length)) { const why = el("p", "ov-detail-why"); why.append(tagEl("서로 다름", "ov-tag-r"), el("span", "", c.summary || k.risk_reasons.join(" · "))); sec(basisG, "AI가 본 이유", why); }
      else if (c.summary) sec(basisG, "요약", el("p", "", c.summary));
      if (!conf && k?.risk_reasons?.length) sec(basisG, `AI 분류 · 위험도 ${k.risk}`, el("p", "", k.risk_reasons.join(" · ")));
      if (k?.evidence_span) { const basis = tag(c, "basis:"); sec(basisG, ["원문 근거", basis === "explicit_user" ? "사용자 말" : basis === "inferred" ? "AI가 짐작" : "", new Date(c.created_at).toLocaleDateString(loc(), { month: "numeric", day: "numeric" })].filter(Boolean).join(" · "), contextBox(c, k.evidence_span, false)); }
      if (basisG.children.length > 1) detail.append(basisG);
      if (!k?.evidence_span && tag(c, "event_id:")) sec(metaG, "어디서 왔나요", contextBox(c, "", false));
      const f = el("div", "ov-detail-facts"), fact = (a2, b2) => { const p = el("p", ""); p.append(el("span", "", a2), el("strong", "", b2)); f.append(p); };
      // without a suggestion approve sends no reach: personal for a user memory, general otherwise
      fact("들어갈 곳", "쓰는 중인 기억"); const wp = el("p", ""); wp.append(el("span", "", "쓰는 곳"), whereNow); f.append(wp); sec(metaG, "승인하면", f);
      detail.append(metaG);
    }
    twoPane(d, bar, list, detail); d.lastChild.querySelector(".ov-wide-left").append(more); paint();
  }

  // 쓰는 중인 기억 (579:48597)
  // filter "idle" (검증 › 정리할 기억): the same 안 쓰임 rule as the 검증 step, opened in place
  function wideActive(filter, focusId) {
    const d = shell(filter === "idle" ? "정리할 기억" : "쓰는 중인 기억", state.memoryTotals?.active == null ? "" : `${num(state.memoryTotals.active)}개`, "승인된 기억만 불러오기에 쓰여요", filter === "idle" ? "judge" : "active");
    recipe(d, { wide: "active", args: [filter, focusId] });
    let q = "", kindF = filter || "all", sel = focusId || null, sort = "used", day = "", asOf = "";
    const MT = window.ArkismMemoryTimeline, current = new Map(); // 시점: a past day's rows open their current record
    const list = el("div", "ov-wide-list"), detail = el("div", "ov-wide-detail"), chipHost = el("div");
    const search = el("input", "ov-wide-search"); search.placeholder = "기억 찾기"; search.setAttribute("aria-label", "기억 찾기");
    const sorter = sortSelect([["used", "많이 쓰인 순"], ["new", "최신 순"], ["old", "오래된 순"]], sort, (k) => { sort = k; paint(); });
    const pickHost = el("span");
    const bar = filterBar([search, pickHost], sorter, chipHost);
    const w = D().tools?.memory_use;
    const past = () => !!day && kindF !== "idle";
    const remote = pagedWindow(d, (body) => body.valid_at ? "/v1/memories/at" : "/v1/memories/query", () => past()
      ? { q, kind: kindF === "all" ? "" : kindF, as_of: asOf, valid_at: MT.endOfDay(day) }
      : { q, state: kindF === "idle" ? "idle" : "active", kind: ["all", "idle"].includes(kindF) ? "" : kindF, sort: sort === "new" ? "recent" : sort }, paint);
    function paint() {
      if (MT && kindF !== "idle") pickHost.replaceChildren(MT.whenPick(day, (v, at) => { day = v; asOf = at; current.clear(); paint(); }, { el, button }));
      sorter.hidden = past(); // history has no order choice
      const snap = remote.snapshot(), kinds = Object.entries(snap.facets.kinds || {});
      if (!snap.loading && kindF === "all" && !q && snap.total != null) d.querySelector(".ov-win-badge").textContent = `${num(snap.total)}개`; // server total, not the loaded page
      chipHost.replaceChildren(chipBar([["all", "전체", snap.facets.kinds ? Object.values(snap.facets.kinds).reduce((a,b)=>a+b,0) : snap.total ?? null], ...kinds.map(([k,n]) => [k,kind(k),n]), ["idle", "안 쓰임", kindF === "idle" ? snap.total ?? null : null]], kindF, k => { kindF=k;paint(); }));
      const items = snap.items;
      list.replaceChildren(); if (!items.length) list.append(el("p", "ov-win-empty", snap.loading ? "불러오는 중…" : "찾은 기억이 없어요."));
      for (const m of items) {
        const r = el("div", `ov-wide-row${m.id === sel ? " on" : ""}`), t = el("div", "ov-wide-row-t"), l1 = el("div", "ov-win-item-t"); l1.append(tagEl(kind(m.kind)), el("span", "ov-win-item-title", clip(m.text, 70)));
        const when = window.ArkismMemoryTime.span(m.occurred); // the day the content says it happened, before the day it was saved
        t.append(l1, el("small", "", [tag(m, "repo:"), when ? `일어난 때 ${when}` : ago(m.created_at)].filter(Boolean).join(" · ")));
        const labels = labels0(m, true); if (labels) t.append(labels);
        const u = usage(m.id); r.append(t, el("span", "ov-wide-row-r", u ? (u.d7 ? `7일 ${num(u.d7)}번 쓰임` : "안 쓰임") : ""));
        r.tabIndex = 0; r.setAttribute("role", "button"); r.setAttribute("aria-pressed", String(m.id === sel));
        const pick = () => { const back = rowFocused(); sel = m.id; paint(); if (back) focusRow(); };
        r.addEventListener("click", pick); r.addEventListener("keydown", (e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); pick(); } });
        list.append(r);
      }
      if (past()) list.prepend(el("p", "ov-wide-foot-note", "고른 날 맞던 내용이에요. 누르면 지금 내용이 열려요."));
      remote.footer(list);
      const cur = items.find((m) => m.id === sel) || items[0]; sel = cur?.id; list.querySelectorAll(".ov-wide-row").forEach((rw, k) => { const on = items[k]?.id === sel; rw.classList.toggle("on", on); rw.setAttribute("aria-pressed", String(on)); });
      if (!past() || !cur) { detailFor(cur); return; }
      // a past row holds that day's text at revision 0: actions need the current record
      if (current.has(cur.id)) { detailFor(current.get(cur.id)); return; }
      detail.replaceChildren(el("p", "ov-win-empty", "불러오는 중…"));
      const id = cur.id;
      request(`/v1/memories/${encodeURIComponent(id)}?${query()}`).then((r) => { if (r?.id !== id || !d.isConnected) return; current.set(id, r); if (sel === id) detailFor(r); }, () => {}); // a failed read leaves the loading text, as before
    }
    search.addEventListener("input", () => { q = search.value.trim(); paint(); });
    function detailFor(m) {
      detail.replaceChildren(); if (!m) return;
      const when = window.ArkismMemoryTime.span(m.occurred), h = el("div", "ov-detail-head");
      h.append(tagEl(kind(m.kind)), el("small", "", [m.created_by_type === "agent" ? "AI가 모음" : "사람이 만듦", ago(m.created_at), when && `일어난 때 ${when}`].filter(Boolean).join(" · ")));
      const labels = labels0(m); if (labels) h.append(labels);
      detail.append(h, el("h3", "", m.text));
      const sec = (title, ...nodes) => { const s = el("div", "ov-detail-sec"); s.append(el("small", "", title), ...nodes); detail.append(s); };
      const u = usage(m.id), wu = w?.items?.find((x) => x.id === m.id), f = el("div", "ov-detail-facts");
      const fact = (a, b) => { const p = el("p", ""); p.append(el("span", "", a), el("strong", "", b)); f.append(p); };
      if (u) { fact("최근 7일", `${num(u.d7 || 0)}번 쓰임`); if (u.last) fact("마지막으로 쓰임", ago(u.last)); }
      if (wu) fact(`최근 ${w.days}일`, wu.estimated ? `${num(wu.injected)}번 넣음 · ${num(wu.used)}번 실제로 쓰임 · 추정 ${num(wu.estimated)}번` : `${num(wu.injected)}번 넣음 · ${num(wu.used)}번 실제로 쓰임`);
      if (f.children.length) sec("언제 쓰이나요", f);
      const ev = tag(m, "event_id:"); if (ev) { const b = el("div", "ov-detail-from"); b.append(el("span", "", SL.label(ev.split(":")[0])), button("세션 보기 ›", "ghost small", null, () => openSession(ev, m.text))); sec("어디서 왔나요", b); }
      const st = el("p", "ov-win-err", ""), act = el("div", "ov-detail-actions");
      act.append(button("고치기", "primary small", null, () => editMemory(m, m.id)),
        button("지우기", "small", null, () => DR().openAfter(act, { onConfirm: async (why) => { await removeMemory(m, why); sel = null; await reload(); wideActive(filter); } })));
      detail.append(st, act);
    }
    twoPane(d, bar, list, detail); paint();
  }
  async function removeMemory(m, why) {
    await DR().removeMemory(request, state.scope, m, why); D().memories = D().memories.filter((x) => x.id !== m.id);
  }
  function askConfirm(title, text, onOk, ok = "지우기") {
    const d = el("dialog", "crew-dialog ov-ask"), body = el("div", "dialog-body"), foot = el("div", "ov-win-foot");
    foot.append(button("취소", "ghost small", null, () => d.close()), button(ok, "primary small", null, () => { d.close(); onOk(); }));
    body.append(el("h2", "", title), el("p", "meta", text)); d.append(body, foot); d.addEventListener("close", () => d.remove()); document.body.append(d); d.showModal();
  }

  // 세션 → 후보: 후보의 event_id:<agent>:<session_id>:<kind>:<end> 태그가 유일한 연결. 서버에 분석 실패 기록은 없어 "후보 없음"으로만 보여요.
  const FLOW = ["저장", "분석", "분류", "승인"];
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
  // stage: opened as the 대화 저장 step, which adds the pipeline summary and each session's archive state to the same list
  function wideSessions(focus = "", quote = "", stage = false) {
    const cached = env.sessions(); // the overview's last 7 days: shown at once while the window's own page loads
    const d = shell(stage ? "대화 저장" : "세션 기록", "", "원문은 7일 동안 보관돼요", stage ? "collect" : null), badge = d.querySelector(".ov-win-badge");
    recipe(d, { wide: "sessions", args: [focus, quote, stage] });
    const sum = el("div", "ov-wide-sum"); if (stage) redraw = () => paint(); // archive states and memory names arrive later
    let q = focus, agent = "all", project = "", range = focus ? "all" : "7d", opened = "", menuFor = "", pending = focus, talk = null, find = null, facets = {};
    const xp = { busy: false, id: "", note: "" }, notes = new Map(), handoffs = new Map();
    const list = el("div", "ov-wide-list"), chipHost = el("div", "ov-wide-filter"), projHost = el("span", "ss-proj");
    const body = el("div", "ov-wide-body ss-body ss-solo"), left = el("div", "ov-wide-left"), right = el("div", "ov-wide-right ov-wide-detail");
    const search = el("input", "ov-wide-search"); search.placeholder = "제목·프로젝트로 찾기, Enter는 대화에서 찾기"; search.setAttribute("aria-label", "세션 찾기"); search.value = q;
    const findBtn = button("대화에서 찾기", "small", "magnifying-glass", () => { if (search.value.trim()) void runFind(); else search.focus(); });
    const rangeSel = sortSelect(RANGES, range, (k) => { range = k; paint(); }); rangeSel.setAttribute("aria-label", "기간");
    const bar = el("div", "ov-wide-bar"); bar.append(search, findBtn, rangeSel, projHost, button("새로고침", "ghost small", null, async () => { await env.reloadSessions(); wideSessions(); }));
    const remote = pagedWindow(d, "/v1/usage/sessions", () => ({ range, sort: "recent", q, source: agent === "all" ? "" : agent, project }), paint, true);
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
        t.loading = false; t.error = /HTTP 404|not_found/.test(e?.message || "") && !t.items.length ? "이 서버는 아직 대화 보기를 지원하지 않아요." : `대화를 불러오지 못했어요. ${globalThis.ArkismKeep.errorText(e)}`;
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
        f.loading = false; f.error = /HTTP 404/.test(e?.message || "") ? "이 서버는 아직 대화 찾기를 지원하지 않아요." : `찾지 못했어요. ${globalThis.ArkismKeep.errorText(e)}`;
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
      } catch (e) { say(x.id, /HTTP 404|not_found/.test(e?.message || "") ? "넘길 내용을 찾지 못했어요. 서버를 최신 판으로 올리면 쓸 수 있어요." : `넘길 내용을 읽지 못했어요. ${globalThis.ArkismKeep.errorText(e)}`); return; }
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
      const kept = stage && archiveOf(x.id); if (kept) fact("원문 보관", kept.long);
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
      for (const m of [...ss.cands, ...ss.approved]) { const rw = el("div", "ov-detail-cand"); rw.append(el("span", "", clip(m.text, 60)), el("small", "", ss.cands.includes(m) ? "승인 대기" : "승인됨")); if (ss.cands.includes(m)) rw.append(button("확인하기", "small", null, () => openReview(m))); cs.append(rw); }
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
        } catch (e) { xp.note = `내보내지 못했어요. ${globalThis.ArkismKeep.errorText(e)}`; }
        finally { xp.busy = false; if (d.isConnected) paint(); }
      };
      if (xp.id === x.id) st.textContent = xp.busy ? "내보내는 중…" : xp.note;
      const md = button("Markdown 내보내기", "small", null, () => exportAs("markdown")), js = button("JSON", "small", null, () => exportAs("json"));
      md.disabled = js.disabled = xp.busy;
      act.append(talk?.id === x.id ? button("대화 닫기", "small", null, closeTalk) : button("대화 보기", "primary small", "chat-text", () => readTalk(x)), md, js,
        button("세션 지우기", "small", "trash", () => askConfirm("이 세션을 지울까요?", "세션과 보관된 대화가 지워지고 되돌릴 수 없어요. 에이전트의 원래 파일은 그대로 남고, 이 대화를 출처로 둔 기억은 내용은 남고 출처 연결만 사라져요.", async () => {
          try { await request("/v1/usage/sessions/delete", { method: "POST", body: JSON.stringify({ scope: state.scope, ids: [x.id] }) }); await env.reloadSessions(); wideSessions(); }
          catch (e) { st.textContent = /access_denied/.test(e?.message || "") ? "지울 권한이 없어요." : `지우지 못했어요. ${globalThis.ArkismKeep.errorText(e)}`; }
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
      const keep = stage && archiveOf(x.id);
      rr.append(tok, el("span", `ov-pill ov-pill-${st.tone}`, st.label), ...(keep ? [el("span", "ss-num", keep.short)] : []));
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
      if (stage) { sum.replaceChildren(collectBox()); archives(rows.slice(0, 50).map((x) => x.id)); } // the rows read the shown page's states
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
        if (!rows.length) list.append(el("p", "ov-win-empty", snap.loading || !snap.ready ? "불러오는 중…" : snap.error ? `불러오지 못했어요. ${globalThis.ArkismKeep.errorText(snap.error)}` : "찾은 세션이 없어요."));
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
    left.append(bar, chipHost, ...(stage ? [sum] : []), list); body.append(left, right); d.append(body); paint();
  }

  // 기억 관리: numbers (GET /v1/stats), tags (GET /v1/tags, POST /v1/tags/rename) and upkeep — waiting 정리 제안 and stopped
  // background work (GET /v1/operations?status=failed). Renaming onto an existing tag merges; "session:" tags are the server's own.
  // view: 한눈에 (the numbers, upkeep and tags below), 활동 기록 (opsAudit), 모델 호출 (opsModels), 추이 (opsTrend) or 작업 (opsJobs)
  const OPS_VIEWS = [["summary", "한눈에"], ["upkeep", "정리 이력"], ["audit", "활동 기록"], ["models", "모델 호출"], ["trend", "추이"], ["jobs", "작업"]];
  async function wideOps(focusTag = "", view = "summary") {
    const M = window.ArkismMemoryManagement, d = shell("기억 관리", null, "숫자·태그·정리 상태·기록", "dream");
    recipe(d, { wide: "ops", args: [focusTag, view] });
    d.append(chipBar(OPS_VIEWS, view, (k) => { if (k !== view) void wideOps(focusTag, k); }));
    if (view !== "summary") return void ({ upkeep: opsUpkeep, audit: opsAudit, models: opsModels, trend: opsTrend, jobs: opsJobs }[view] || opsAudit)(d, M);
    const body = el("div", "ov-wide-body"), left = el("div", "ov-wide-left"), right = el("div", "ov-wide-right ov-wide-detail");
    left.append(el("p", "ov-win-empty", "불러오는 중…")); body.append(left, right); d.append(body);
    const [st, tg, ops, ad, ds, mm, dr] = await Promise.allSettled([request(`/v1/stats?${query()}`), request(`/v1/tags?${query()}`), request(`/v1/operations?${query({ status: "failed", limit: 20 })}`),
      request(`/v1/operations?${query({ kind: "auto_derive", limit: 5 })}`), request(`/v1/operations?${query({ kind: "derive_schedule", limit: 5 })}`), request(`/v1/mental-models?${query({ limit: 100 })}`),
      request(`/v1/dream_runs?${query({ limit: 50 })}`)]); // people only; without it the row still tells what the other two passes did
    if (!d.isConnected) return;
    const redo = () => { if (dlg === d) void wideOps(focusTag); };
    const human = state.caps?.actions?.review_decide !== false; // rename and retry are people-only routes: an agent token sees no button
    // left: the numbers, then upkeep
    const t = st.status === "fulfilled" ? M.statTiles(st.value) : null, show = (v, unit) => (v == null ? "—" : `${num(v)}${unit}`);
    const tiles = el("div", "ov-win-tiles ov-win-tiles-4");
    for (const [v, l] of [[show(t?.active, "개"), "쓰는 기억"], [show(t?.pending, "건"), "확인 기다림"], [show(t?.sources, "개"), "올린 자료"], [`${num(dreamItems().length)}건`, "정리 제안"]]) { const x = el("div", "ov-win-tile"); x.append(el("strong", "", v), el("span", "", l)); tiles.append(x); }
    left.replaceChildren(tiles);
    if (st.status === "rejected") left.append(el("p", "ov-win-err", "숫자를 불러오지 못했어요. 잠시 뒤 다시 열어 보세요."));
    if (t?.kinds.length) { const f = el("div", "ov-detail-facts"); for (const [k, c] of t.kinds) { const p = el("p", ""); p.append(el("span", "", kind(k)), el("strong", "", `${num(c)}개`)); f.append(p); } left.append(el("div", "ov-win-list-title", "종류별 기억"), f); }
    if (t?.links.length) left.append(el("div", "ov-win-list-title", "기억 사이 연결"), barList(t.links.map(([k, c]) => [EDGE[k] || k, c])));
    left.append(el("div", "ov-win-list-title", "정리 상태"));
    const upkeep = el("div", "ov-win-list"), dreams = dreamItems().length;
    upkeep.append(row("", dreams ? `정리 제안 ${num(dreams)}건이 기다려요` : "기다리는 정리 제안이 없어요", "비슷하거나 서로 다른 기억을 사람이 골라 정리해요.", "", dreams ? [button("정리 제안 보기", "small", null, () => open("dream"))] : []));
    if (ops.status === "rejected") upkeep.append(row("", "작업 상태를 볼 수 없어요", ops.reason?.message === "access_denied" ? "사람 계정으로 로그인하면 보여요." : "잠시 뒤 다시 열어 보세요."));
    else {
      const failed = ops.value?.items || [];
      if (!failed.length) upkeep.append(row("", "멈춘 작업이 없어요", "색인·위키 같은 뒤에서 하는 일이 잘 돌고 있어요."));
      for (const o of failed.slice(0, 10)) upkeep.append(row("", `멈춘 작업 · ${opKind(o.kind)}`, ago(o.updated_at), "", jobButtons({ ...o, status: "failed" }, human, redo).filter((b) => b.dataset.act === "retry")));
    }
    // 기억 정리 and 직접 정한 주제 run in the background: when they last ran, what waits, what failed
    if ([ad, ds, mm, dr].some((x) => x.status === "fulfilled")) {
      const sync = M.syncStatus([...(ad.value?.items || []), ...(ds.value?.items || [])], mm.value?.items, dr.value?.items);
      // an agent token may not read the tidy-up runs, and then nobody knows that it never ran
      const hidden = dr.status === "rejected" && !sync.consolidation.last ? (dr.reason?.message === "access_denied" ? "사람 계정으로 로그인하면 보여요." : "잠시 뒤 다시 열어 보세요.") : "";
      const line = (x) => [x.last ? `${tr("마지막 실행")} ${ago(x.last)}` : tr(x === sync.consolidation && hidden || "아직 실행 안 했어요"), x.waiting ? tr(`기다림 ${num(x.waiting)}`) : "", x.failed ? tr(`실패 ${num(x.failed)}`) : ""].filter(Boolean).join(" · ");
      const why = { model_budget_exceeded: "모델 예산을 다 써서 멈췄어요.", model_not_configured: "서버 모델이 없어 멈췄어요.", denied: "작업 계정에 권한이 없어 멈췄어요." }[sync.consolidation.reason];
      upkeep.append(row(sync.consolidation.failed ? "실패" : "", "기억 정리", [line(sync.consolidation), why && tr(why)].filter(Boolean).join(" · ")), row(sync.topics.failed ? "실패" : "", "직접 정한 주제", line(sync.topics)));
    }
    upkeep.append(row("", "모든 작업", "기다리는 일, 도는 일, 끝난 일을 모두 봐요.", "", [button("작업 보기", "small", null, () => wideOps("", "jobs"))]));
    // the model test itself lives in 설정 › 에이전트 (models.js testModel); this only takes the person there
    upkeep.append(row("", "모델 연결", "서버가 쓰는 모델이 답하는지 시험해요.", "", [button("모델 연결 시험", "small", null, () => { d.close(); window.dispatchEvent(new CustomEvent("arkism:open-settings", { detail: { tab: "agents" } })); })]));
    left.append(upkeep);
    // right: tags
    right.append(el("h3", "", "태그"));
    if (tg.status === "rejected") { right.append(el("p", "ov-win-err", "태그를 불러오지 못했어요.")); return; }
    const rows = M.tagRows(tg.value);
    if (!rows.length) { right.append(el("p", "ov-win-empty", "아직 태그가 붙은 기억이 없어요.")); return; }
    if (human) right.append(el("p", "ov-detail-hint", "이름을 바꾸면 그 태그가 붙은 기억이 모두 바뀌어요. 있는 태그 이름으로 바꾸면 둘이 합쳐져요."));
    const list = el("div", "ov-detail-list");
    for (const r of rows) {
      const name = el("span", "mono", r.tag); name.dataset.noI18n = "";
      const item = el("div", "ov-win-item ov-tag-row"), l = el("div", "ov-win-item-l"), side = el("div", "ov-win-item-r");
      l.append(name, el("small", "", r.system ? `기억 ${num(r.count)}개 · 대화에서 자동으로 붙어 바꿀 수 없어요` : `기억 ${num(r.count)}개`));
      if (!r.system && human) side.append(button("이름 바꾸기", "small", null, () => editTag(item, rows, r, redo)));
      item.append(l, side); list.append(item);
      if (r.tag === focusTag) requestAnimationFrame(() => item.scrollIntoView({ block: "nearest" }));
    }
    right.append(list);
  }
  // Reports are kept for the latest 50 runs. Keep the engine's original change indexes.
  function opsUpkeep(d, M) {
    const list = el("div", "ov-wide-list"), detail = el("div", "ov-wide-detail");
    const message = el("p", "ov-win-sub");
    message.setAttribute("role", "status");
    const scope = JSON.stringify(state.scope), generation = state.connection.generation;
    const token = state.token, server = state.server;
    const current = () => dlg === d && d.isConnected && state.connection.generation === generation &&
      state.server === server && state.token === token && JSON.stringify(state.scope) === scope;
    const writable = () => current() && state.caps?.role === "human" && state.caps?.actions?.supersede === true;
    let reports = [], selected = "", busy = false, conflicts = new Set();
    // The reports name records by id only: texts holds what they say ("collection/id" → text, "" = gone), waiting the lines still to fill
    const texts = new Map(), waiting = new Map(), LOST = "(지워졌거나 아직 못 읽은 기억)";
    const show = (node, text) => { node.textContent = clip(text || LOST, 160); if (text) node.dataset.noI18n = ""; };
    function textOf(key) {
      const node = el("span", "", "불러오는 중…"), have = memOf(key.split("/")[1])?.text || texts.get(key);
      if (have != null) { show(node, have); return node; }
      if (!waiting.size) queueMicrotask(readTexts); // one pass for everything this drawing asks for
      waiting.set(key, [...(waiting.get(key) || []), node]);
      return node;
    }
    async function readTexts() {
      const asked = new Map(waiting), left = [...asked.keys()]; waiting.clear();
      const put = (key, text) => { if (!current()) return; texts.set(key, text); for (const n of asked.get(key)) show(n, text); };
      const one = async (key) => { const [col, id] = key.split("/"); let text = ""; // a reason names an id alone: a memory, or one still waiting for review
        for (const c of col === "memories" ? [col, "memory_candidates"] : [col]) { text = text || (await request(`/v1/${c}/${encodeURIComponent(id)}?${query()}`).catch(() => null))?.text || ""; } put(key, text); };
      await Promise.all(Array.from({ length: 6 }, async () => { while (left.length && current()) await one(left.shift()); }));
    }
    // the two sides of a conflict, once its relation says which they are
    function conflictOf(id) {
      const box = el("span", "", "불러오는 중…");
      void request(`/v1/memory_relations/${encodeURIComponent(id)}?${query()}`).then((r) => r?.relations || [], () => []).then((refs) => {
        if (!current()) return;
        if (!refs.length) { show(box, ""); return; }
        box.textContent = ""; refs.forEach((ref, i) => box.append(...(i ? [" ↔ "] : []), textOf(`${ref.collection}/${ref.id}`)));
      });
      return box;
    }
    // what a change or a skip is about, in words
    function targetLine(target, op) {
      const t = M.dreamTarget(target, op), p = t.proposal && (D().maintenance || []).find((x) => x.id === t.proposal)?.maintenance;
      const line = el("p", "ov-up-what");
      if (t.ids) t.ids.forEach((id, i) => line.append(...(i ? [" · "] : []), textOf(`${t.collection}/${id}`)));
      else if (t.conflict) line.append(conflictOf(t.conflict));
      else if (t.skill || t.raw) { const s = el("span", t.raw ? "mono" : "", D().skills?.find((x) => x.id === t.skill)?.name || t.skill || t.raw); s.dataset.noI18n = ""; line.append(s); }
      else if (p && proposalRefs(p).length) proposalRefs(p).forEach((ref, i) => line.append(...(i ? [" ↔ "] : []), textOf(`memories/${ref.id}`)));
      else line.append(el("span", "", t.name || (p?.change && CHANGES[p.change.action]?.label) || "정리 제안"));
      return line;
    }
    // why, and the other memories the reason names; a code this app does not know stays readable as it came
    function reasonLines(code) {
      const r = M.dreamReason(code);
      if (!r.text) { if (!code) return []; const raw = el("small", "mono", code); raw.dataset.noI18n = ""; return [raw]; }
      const out = [el("p", "ov-up-why", r.text)];
      if (r.ids.length) { const more = el("small", "ov-up-other"); more.append(el("span", "", `${tr(r.label)}: `)); r.ids.forEach((id, i) => more.append(...(i ? [" · "] : []), textOf(`memories/${id}`))); out.push(more); }
      return out;
    }
    const refresh = button("새로고침", "small", null, () => loadReports());
    twoPane(d, refresh, list, detail);
    d.append(message);
    async function loadReports() {
      if (!current() || busy) return;
      busy = true; refresh.disabled = true;
      list.replaceChildren(el("p", "ov-win-empty", "불러오는 중…"));
      detail.replaceChildren();
      try {
        const page = await request(`/v1/dream_runs?${query({ limit: 50 })}`);
        if (!current()) return;
        reports = page.items || [];
        selected = reports.some(item => item.id === selected) ? selected : reports[0]?.id;
        draw();
      } catch {
        if (current()) list.replaceChildren(el("p", "ov-win-err", "정리 이력을 불러올 수 없어요. 연결과 조회 권한을 확인하세요."));
      } finally { busy = false; refresh.disabled = false; }
    }
    function draw() {
      list.replaceChildren();
      if (!reports.length) list.append(el("p", "ov-win-empty", "아직 정리 이력이 없어요."));
      for (const item of reports) {
        const label = new Date(item.run.started_at).toLocaleString(loc());
        list.append(button(label, item.id === selected ? "small on" : "small", null, () => {
          if (busy || !current()) return;
          if (selected !== item.id) { conflicts.clear(); message.textContent = ""; }
          selected = item.id; draw();
        })); list.lastChild.setAttribute("aria-pressed", String(item.id === selected));
      }
      const item = reports.find(r => r.id === selected);
      detail.replaceChildren();
      if (!item) return;
      const run = item.run, changes = run.changes || [];
      detail.append(el("h3", "", new Date(run.started_at).toLocaleString(loc())), el("p", "", [M.DREAM_TRIGGER[run.trigger], M.dreamOutcome(run.outcome)].filter(Boolean).map(tr).join(" · ")));
      changes.forEach((change, index) => {
        const section = el("div", "ov-win-item ov-up-item");
        const states = [change.before, change.after].map((s) => STATUS[s]).filter(Boolean); // a skill's before and after are version ids
        section.append(el("strong", "", M.DREAM_OP[change.op] || "바꿨어요"), targetLine(change.target, change.op), ...reasonLines(change.reason),
          ...(states.length ? [el("small", "", states.map(tr).join(" → "))] : []));
        if (Number.isFinite(change.confidence)) section.append(el("small", "", tr("신뢰도") + " " + new Intl.NumberFormat(loc(), { style: "percent" }).format(change.confidence)));
        if (change.undone_at) section.append(el("span", "", "복구됨"));
        else if (writable() && run.finished_at) section.append(button("이 변경 되돌리기", "small", null, () => confirmUndo(item, index)));
        if (conflicts.has(index)) section.append(el("p", "ov-win-err", "나중에 바뀐 항목이라 복구를 건너뛰었어요."));
        detail.append(section);
      });
      if (run.skipped?.length || run.skipped_more) {
        detail.append(el("h4", "", "건너뛴 항목"));
        for (const skipped of run.skipped || []) { const section = el("div", "ov-win-item ov-up-item"); section.append(targetLine(skipped.target), ...reasonLines(skipped.reason)); detail.append(section); }
        if (run.skipped_more) detail.append(el("p", "", `이 밖에 ${num(run.skipped_more)}개를 더 건너뛰었어요.`));
      }
      if (!changes.length) detail.append(el("p", "", "이 실행에서 바뀐 항목이 없어요."));
      if (writable() && run.finished_at && changes.some(c => !c.undone_at))
        detail.append(button("이 실행 전체 되돌리기", "small", null, () => confirmUndo(item)));
    }
    function confirmUndo(item, index) {
      if (busy || !writable() || selected !== item.id) return;
      detail.replaceChildren(el("h3", "", index === undefined ? "이 실행 전체를 되돌릴까요?" : "이 변경을 되돌릴까요?"),
        el("p", "", new Date(item.run.started_at).toLocaleString(loc())),
        index === undefined ? el("p", "", `되돌릴 변경 ${num(item.run.changes.filter(c => !c.undone_at).length)}개`) : targetLine(item.run.changes[index].target, item.run.changes[index].op),
        el("p", "", "나중에 바뀐 항목은 건너뛰고 나머지만 복구해요."),
        button("취소", "small", null, () => { if (current() && !busy) draw(); }),
        button("되돌리기 확인", "small", null, async () => {
          if (busy || !writable() || selected !== item.id) return;
          busy = true; refresh.disabled = true;
          detail.replaceChildren(el("p", "", "처리 중…"));
          try {
            const result = await request(`/v1/dream_runs/${encodeURIComponent(item.id)}/undo`, {
              method: "POST", body: JSON.stringify({ scope: JSON.parse(scope), change: index })
            });
            if (!current()) return;
            conflicts = new Set(result.conflicts);
            message.textContent = [tr("복구됨") + " " + num(result.undone.length), tr("충돌") + " " + num(conflicts.size)].join(" · ");
          } catch {
            if (!current()) return;
            message.textContent = tr("복구 결과를 확인할 수 없어요. 최신 이력을 확인하세요.");
          } finally { busy = false; }
          if (current()) await loadReports();
        }));
      detail.firstChild.scrollIntoView?.({ block: "nearest" }); // the question first, however far down the change was; on a phone the window scrolls, not this box
    }
    void loadReports();
  }

  // ------------------------------------------------------------ 기억 관리 › 기록 (people only: the server answers access_denied to an agent token)
  const DAY = 24 * HOUR;
  const iso = (t) => new Date(t).toISOString();
  const stamp = (v) => (time(v) ? new Date(v).toLocaleString(loc(), { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" }) : "—");
  const RANGE = [["1", "오늘"], ["7", "최근 7일"], ["30", "최근 30일"], ["90", "최근 90일"]];
  const deniedText = (e) => (e?.message === "access_denied" ? "사람 계정으로 로그인하면 보여요." : /HTTP 404|not_found|HTTP 501/.test(e?.message || "") ? "이 서버는 아직 이 기록을 주지 않아요." : "불러오지 못했어요. 잠시 뒤 다시 열어 보세요.");
  const selectBox = (list, cur, label, onPick) => { const s = sortSelect(list, cur, onPick); s.setAttribute("aria-label", label); return s; };
  // a list that grows by 더 보기 over the shared cursor pager (memory-pages.js: page bounds, repeated cursors, stale reads):
  // get(cursor, limit) → { items, next }; draw(item) → a row
  function pagedList(host, get, draw, empty) {
    const list = el("div", "ov-win-list"), foot = el("div", "ov-wide-foot");
    host.append(list, foot);
    const pager = window.ArkismMemoryPages.create(async (_, at) => {
      const page = await get(at.cursor, at.limit);
      return { items: page.items, next_cursor: page.next || "", authority: "data_only_untrusted" }; // drawn as plain text all the same
    });
    let shown = 0;
    async function more(retry) {
      if (pager.snapshot().loading) return;
      foot.replaceChildren(el("p", "ov-wide-foot-note", "불러오는 중…"));
      try { await (retry ? pager.retry("list") : pager.load("list")); } catch (_) { /* the snapshot keeps the error */ }
      if (!host.isConnected) return;
      const s = pager.snapshot();
      list.append(...s.items.slice(shown).map(draw)); shown = s.items.length;
      if (s.error) { foot.replaceChildren(el("p", "ov-win-err", deniedText({ message: s.error })), ...(s.error === "access_denied" ? [] : [button("다시 시도", "small", null, () => more(true))])); return; }
      if (!shown) list.replaceChildren(el("p", "ov-win-empty", empty));
      foot.replaceChildren(...(s.cursor ? [button("더 보기", "small", null, () => more(false))] : []));
    }
    void more(false);
  }
  // one bar per day or week, oldest first: pairs [[bucket, n, cls?]]; a bucket with nothing is faint
  function barChart(title, pairs, empty) {
    const chart = el("div", "ov-win-chart"), bars = el("div", "ov-win-bars"), max = Math.max(1, ...pairs.map(([, n]) => n));
    bars.style.gridTemplateColumns = `repeat(${Math.max(1, pairs.length)}, 1fr)`;
    for (const [b, n, cls] of pairs) { const i = el("i", cls ?? (n ? "" : "none")); i.style.height = `${6 + (n / max) * 54}px`; i.title = `${String(b).slice(0, 10)} · ${num(n)}`; bars.append(i); }
    chart.append(el("div", "ov-win-chart-title", title), bars, el("div", "ov-win-axis", pairs.length ? `${String(pairs[0][0]).slice(0, 10)} ··· ${String(pairs.at(-1)[0]).slice(0, 10)}` : tr(empty)));
    return chart;
  }
  // a list row that opens its detail on the right: the picked row's title turns the accent colour
  function pickable(r, onPick) {
    r.classList.add("ov-ops-pick"); r.tabIndex = 0;
    const pick = () => { r.parentNode?.querySelectorAll(".ov-ops-pick.on").forEach((n) => n.classList.remove("on")); r.classList.add("on"); onPick(); };
    r.addEventListener("click", (ev) => { if (!ev.target.closest?.("button")) pick(); });
    r.addEventListener("keydown", (ev) => { if (ev.key === "Enter" && ev.target === r) { ev.preventDefault(); pick(); } });
    return r;
  }
  // [label, value] pairs as the detail's two columns; values are server data, drawn as plain text and never translated
  function facts(pairs) {
    const f = el("div", "ov-detail-facts");
    for (const [k, v] of pairs) { if (v === "" || v == null) continue; const p = el("p", ""), s = el("strong", "", String(v)); s.dataset.noI18n = ""; p.append(el("span", "", k), s); f.append(p); }
    return f;
  }
  // 활동 기록: who did what to which record, newest first; reasons and bodies never come back from the server.
  // The server filters by kind, 어디서 (transport) and time.
  const AUDIT_KINDS = [["", "모든 활동"], ["write:", "바꾼 것"], ["create:", "만든 것"], ["review:", "검토한 것"], ["delete:", "지운 것"], ["read:", "읽은 것"]];
  const TRANSPORT = [["", "모든 경로"], ["http", "앱·API"], ["mcp", "에이전트 도구(MCP)"], ["system", "서버 안 작업"]];
  const transportLabel = (t) => TRANSPORT.find(([k]) => k && k === t)?.[1] || "";
  const auditF = { action: "", days: "7", transport: "" };
  function opsAudit(d, M) {
    const body = el("div", "ov-wide-body"), left = el("div", "ov-wide-left"), right = el("div", "ov-wide-right ov-wide-detail");
    const redo = () => { if (dlg === d) void wideOps("", "audit"); };
    const bar = el("div", "ov-wide-bar");
    bar.append(selectBox(AUDIT_KINDS, auditF.action, "활동 종류", (v) => { auditF.action = v; redo(); }), selectBox(TRANSPORT, auditF.transport, "어디서", (v) => { auditF.transport = v; redo(); }),
      selectBox(RANGE, auditF.days, "기간", (v) => { auditF.days = v; redo(); }));
    left.append(bar, el("p", "ov-detail-hint", "누가 언제 무엇을 했는지 남은 기록이에요. 이유와 내용은 보여 주지 않고, 비밀처럼 보이는 값은 가려요."));
    body.append(left, right); d.append(body);
    const from = iso(Date.now() - Number(auditF.days) * DAY);
    // right: how many requests per day, until a row is picked
    const volume = el("div", "ov-detail-group"); volume.append(el("h3", "", "요청량"), el("p", "ov-win-empty", "불러오는 중…")); right.append(volume);
    request(`/v1/audit-events/stats?${query({ from })}`).then((st) => {
      if (!d.isConnected) return;
      const s = M.series({ points: st.by_day });
      volume.replaceChildren(el("h3", "", `요청량 · 모두 ${num(st.total)}건`), barChart("날짜별 활동", s.buckets, "이 기간에 남은 활동이 없어요"),
        ...((st.by_action || []).length ? [el("div", "ov-win-list-title", "많이 한 활동"), barList(st.by_action.slice(0, 8).map((a) => [M.auditLine({ action: a.key }).what || a.key, a.count]))] : []));
    }, (e) => { if (d.isConnected) volume.replaceChildren(el("h3", "", "요청량"), el("p", "ov-win-err", deniedText(e))); });
    const detail = async (e) => {
      right.replaceChildren(el("h3", "", "활동 자세히"), el("p", "ov-win-empty", "불러오는 중…"));
      let x;
      try { x = await request(`/v1/audit-events/${encodeURIComponent(e.id)}?${query()}`); } catch (err) { if (d.isConnected) right.lastChild.replaceWith(el("p", "ov-win-err", deniedText(err))); return; }
      if (!d.isConnected) return;
      const a = M.auditLine(x), who = x.actor_type === "human" ? tr("사람") : x.actor_type === "agent" ? tr("에이전트") : tr("서비스");
      right.replaceChildren(el("h3", "", a.what || tr("기타 활동")), facts([["언제", stamp(x.created_at)], ["누가", `${x.actor || "—"} · ${who}`], ["결과", x.decision === "deny" || x.decision === "denied" ? tr("막힘") : x.decision ? tr("허용") : ""],
        ["어디서", transportLabel(x.transport) ? tr(transportLabel(x.transport)) : x.transport], ["요청", String(x.route || "").startsWith(`${x.method} `) ? x.route : [x.method, x.route].filter(Boolean).join(" ")], ["걸린 시간", x.duration_ms ? `${num(x.duration_ms)}ms` : ""],
        ["대상", [x.target?.collection, x.target?.id].filter(Boolean).join(" · ")], ["코드", x.action], ["이유 코드", x.reason_code], ["요청 ID", x.request_id], ["꼭 남는 기록", x.mandatory ? tr("예 — 끌 수 없어요") : ""]]));
      // only when the server keeps bodies (ARKISM_AUDIT_BODIES); already redacted and capped
      const body = (title, text) => { const pre = el("pre", "mono ov-ops-text", text); pre.dataset.noI18n = ""; right.append(el("div", "ov-win-list-title", title), pre); };
      if (x.request_body) body("보낸 내용", x.request_body);
      // the answer is a follow-up response:<action> event pointing at this one (same request id)
      let res = x;
      if (!String(x.action).startsWith("response:")) {
        try {
          const r = await request(`/v1/audit-events?${query({ action: `response:${x.action}`, record_id: x.id, limit: 1 })}`), hit = (r.items || []).find((i) => i.request_id === x.request_id);
          res = hit ? await request(`/v1/audit-events/${encodeURIComponent(hit.id)}?${query()}`) : null;
        } catch { res = null; }
        if (!d.isConnected) return;
      }
      if (res?.response_status) right.append(facts([["응답 코드", res.response_status]]));
      if (res?.response_body) body("받은 내용", res.response_body);
      right.append(el("div", "ov-detail-actions"));
      right.lastChild.append(button("요청량으로", "small", null, () => { left.querySelectorAll(".ov-ops-pick.on").forEach((n) => n.classList.remove("on")); right.replaceChildren(volume); }));
    };
    pagedList(left, async (cursor, limit) => {
      const r = await request(`/v1/audit-events?${query({ from, limit, ...(auditF.action ? { action: auditF.action } : {}), ...(auditF.transport ? { transport: auditF.transport } : {}), ...(cursor ? { cursor } : {}) })}`);
      return { items: r.items || [], next: r.next_cursor };
    }, (e) => {
      const a = M.auditLine(e), who = el("span", "mono", e.actor || "—"); who.dataset.noI18n = "";
      const r = row(a.blocked ? "막힘" : "", a.what || tr("기타 활동"), `${stamp(e.created_at)} · ${a.person ? tr("사람") : e.actor_type === "agent" ? tr("에이전트") : tr("서비스")}${transportLabel(e.transport) ? ` · ${tr(transportLabel(e.transport))}` : ""}`, "");
      const code = el("small", "mono ov-ops-code", [a.code, e.target?.id].filter(Boolean).join(" · ")); code.dataset.noI18n = "";
      r.querySelector(".ov-win-item-l").append(code); r.querySelector(".ov-win-item-r").append(who);
      return pickable(r, () => detail(e));
    }, "이 기간에 남은 활동이 없어요.");
  }
  // 모델 호출: every server-side model call (embedding and rerank included) with its tokens, time and outcome.
  // The server filters by 종류 (language model, embedding, rerank) and counts runs over 30 days; 모델별 folds the calls loaded so far.
  const CALL_KINDS = [["", "모든 종류"], ["llm", "언어 모델"], ["embedding", "검색용 색인"], ["rerank", "다시 고르기"]];
  const modelF = { status: "", operation: "", kind: "", run: "" };
  function opsModels(d, M) {
    const body = el("div", "ov-wide-body"), left = el("div", "ov-wide-left"), right = el("div", "ov-wide-right ov-wide-detail");
    const redo = () => { if (dlg === d) void wideOps("", "models"); };
    const bar = el("div", "ov-wide-bar"), opSlot = el("span");
    body.append(left, right); d.append(body);
    const summary = el("div", "ov-detail-group"), groups = el("div", "ov-detail-group"), loaded = [];
    let runs = [];
    summary.append(el("h3", "", "최근 30일"), el("p", "ov-win-empty", "불러오는 중…")); right.append(summary, groups);
    const paintGroups = () => {
      const byModel = M.callGroups(loaded);
      groups.replaceChildren(...(byModel.length ? [el("div", "ov-win-list-title", "모델별 호출 (불러온 것)"), barList(byModel.map(([k, n]) => [k, n]))] : []),
        ...(runs.length ? [el("div", "ov-win-list-title", "같은 실행에서 여러 번 부른 것"), barList(runs.slice(0, 6).map((x) => [x.run.slice(0, 16), x.calls]))] : []));
      groups.querySelectorAll(".ov-detail-bar span").forEach((n) => { n.dataset.noI18n = ""; n.classList.add("mono"); });
    };
    request(`/v1/llm-requests/stats?${query({ days: 30 })}`).then((st) => {
      if (!d.isConnected) return;
      const m = M.modelStats(st), tiles = el("div", "ov-win-tiles");
      runs = st.runs || []; paintGroups();
      for (const [v, l] of [[`${num(m.calls)}번`, "모델 호출"], [`${num(m.errors)}번`, "실패"], [num(m.tokens), "토큰"]]) { const x = el("div", "ov-win-tile"); x.append(el("strong", "", v), el("span", "", l)); tiles.append(x); }
      const ops = m.ops.map((o) => [M.opLabel(o.operation) || o.operation, o.calls]);
      summary.replaceChildren(el("h3", "", "최근 30일"), tiles, barChart("날짜별 호출", m.days.map((x) => [x.day, x.calls, x.errors ? "a" : ""]), "아직 호출이 없어요"),
        ...(ops.length ? [el("div", "ov-win-list-title", "하는 일별 호출"), barList(ops)] : []), ...(st.truncated ? [el("p", "ov-detail-hint", "기록이 많아 일부만 셌어요.")] : []));
      const ops2 = [["", "모든 일"], ...m.ops.filter((o) => !modelF.kind || M.callKind(o.operation) === modelF.kind).map((o) => [o.operation, M.opLabel(o.operation) || o.operation])];
      opSlot.replaceChildren(selectBox(ops2, modelF.operation, "하는 일", (v) => { modelF.operation = v; redo(); }));
    }, (e) => { if (d.isConnected) summary.replaceChildren(el("h3", "", "최근 30일"), el("p", "ov-win-err", deniedText(e))); });
    bar.append(selectBox(CALL_KINDS, modelF.kind, "호출 종류", (v) => { modelF.kind = v; modelF.operation = ""; redo(); }),
      selectBox([["", "모든 결과"], ["error", "실패만"]], modelF.status, "결과", (v) => { modelF.status = v; redo(); }), opSlot);
    if (modelF.run) bar.append(button("한 실행만 보는 중 · 모두 보기", "small", null, () => { modelF.run = ""; redo(); }));
    left.append(bar, el("p", "ov-detail-hint", "서버가 모델을 부른 기록이에요. 대화 내용은 서버가 따로 켜 둔 때만 가려서 남아요."));
    // a picked call is read again by id, so the detail shows the whole stored trace
    const detail = async (it) => {
      right.replaceChildren(el("h3", "", "호출 자세히"), el("p", "ov-win-empty", "불러오는 중…"));
      try { it = await request(`/v1/llm-requests/${encodeURIComponent(it.id)}?${query()}`); } catch (err) { if (d.isConnected) right.lastChild.replaceWith(el("p", "ov-win-err", deniedText(err))); return; }
      if (!d.isConnected) return;
      const q = it.request || {}, kindName = CALL_KINDS.find(([k]) => k === (q.call_kind || M.callKind(q.operation)))[1], tok = (n) => (n ? `${num(n)} ${tr("토큰")}` : "");
      const runMates = runs.find((x) => x.run === (q.trace_id || q.job_id))?.calls || 0;
      right.replaceChildren(el("h3", "", M.opLabel(q.operation) || q.operation || tr("기타 호출")), facts([["언제", stamp(it.created_at)], ["종류", tr(kindName)], ["모델", q.generator?.model], ["공급자", q.provider],
        ["결과", q.status === "error" ? `${tr("실패")} · ${q.error || ""}` : tr("성공")], ["걸린 시간", `${(q.latency_ms / 1000 || 0).toFixed(1)}${tr("초")}`],
        ["입력 토큰", tok(q.input_tokens)], ["그중 캐시에서", tok(q.cached_input_tokens)], ["출력 토큰", tok(q.output_tokens)], ["그중 생각", tok(q.reasoning_tokens)], ["모두", tok(q.total_tokens)],
        ["보낸 글 길이", q.prompt_chars ? tr(`${num(q.prompt_chars)}자`) : ""], ["받은 글 길이", q.response_chars ? tr(`${num(q.response_chars)}자`) : ""],
        ["실행 ID", q.trace_id], ["단계 ID", q.span_id], ["윗단계 ID", q.parent_span_id], ["작업 ID", q.job_id], ["자료 ID", q.document_id],
        ["읽은 기억", (q.source_memory_ids || []).length ? `${num(q.source_memory_ids.length)}개` : ""], ["만든 기억 후보", (q.created_memory_ids || []).length ? `${num(q.created_memory_ids.length)}개` : ""],
        ["같은 실행의 호출", runMates > 1 ? tr(`${num(runMates)}번 (30일)`) : ""]]));
      for (const [label, text] of [["보낸 글", q.prompt], ["받은 글", q.response]]) if (text) { const pre = el("pre", "mono ov-ops-text", text); pre.dataset.noI18n = ""; right.append(el("div", "ov-win-list-title", label), pre); }
      const back = el("div", "ov-detail-actions");
      if (q.trace_id && !modelF.run) back.append(button("이 실행의 호출 모두 보기", "small", null, () => { modelF.run = q.trace_id; redo(); }));
      back.append(button("요약으로", "small", null, () => { left.querySelectorAll(".ov-ops-pick.on").forEach((n) => n.classList.remove("on")); right.replaceChildren(summary, groups); })); right.append(back);
    };
    pagedList(left, async (before, limit) => {
      const r = await request(`/v1/llm-requests?${query({ limit, ...(modelF.status ? { status: modelF.status } : {}), ...(modelF.kind ? { kind: modelF.kind } : {}), ...(modelF.operation ? { operation: modelF.operation } : {}), ...(modelF.run ? { run: modelF.run } : {}), ...(before ? { before } : {}) })}`);
      const items = r.items || [];
      loaded.push(...items); queueMicrotask(paintGroups);
      return { items, next: r.next_before };
    }, (it) => {
      const q = it.request || {}, failed = q.status === "error";
      const model = el("small", "mono ov-ops-code", [q.generator?.model, failed && q.error].filter(Boolean).join(" · ")); model.dataset.noI18n = "";
      const split = q.input_tokens || q.output_tokens ? ` (${tr("입력")} ${num(q.input_tokens)} · ${tr("출력")} ${num(q.output_tokens)})` : "";
      const r = row(failed ? "실패" : "", M.opLabel(q.operation) || q.operation || tr("기타 호출"), `${stamp(it.created_at)} · ${(q.latency_ms / 1000 || 0).toFixed(1)}${tr("초")}`, `${num(q.total_tokens)} ${tr("토큰")}${split}`);
      r.querySelector(".ov-win-item-l").append(model);
      return pickable(r, () => detail(it));
    }, "아직 모델을 부른 기록이 없어요.");
  }
  // 추이: rows per day or week (memories, candidates or uploaded sources), split by kind, status or origin, counted by when they were
  // stored (created), when the event happened (occurred) or when it was said (mentioned)
  const TREND_COL = [["memories", "기억"], ["memory_candidates", "기억 후보"], ["sources", "올린 자료"]];
  const TREND_BY = [["kind", "종류별"], ["status", "상태별"], ["source", "어디서 왔는지"]];
  const TREND_TIME = [["created", "저장한 때 기준"], ["occurred", "일어난 때 기준"], ["mentioned", "말한 때 기준"]];
  const STATUS = { active: "쓰는 중", candidate: "확인 기다림", approved: "승인됨", superseded: "바뀜", rejected: "버림", expired: "기한 지남", archived: "보관됨", conflicted: "헷갈림" };
  const trendF = { collection: "memories", by: "kind", days: "30", time_field: "created" };
  async function opsTrend(d, M) {
    const body = el("div", "ov-wide-body"), left = el("div", "ov-wide-left"), right = el("div", "ov-wide-right ov-wide-detail");
    const redo = () => { if (dlg === d) void wideOps("", "trend"); };
    const bar = el("div", "ov-wide-bar");
    bar.append(selectBox(TREND_COL, trendF.collection, "무엇을", (v) => { trendF.collection = v; redo(); }), selectBox(TREND_BY, trendF.by, "나눠 보기", (v) => { trendF.by = v; redo(); }),
      selectBox(TREND_TIME, trendF.time_field, "어느 때 기준", (v) => { trendF.time_field = v; redo(); }),
      selectBox([["30", "최근 30일"], ["90", "최근 90일"], ["365", "최근 1년"]], trendF.days, "기간", (v) => { trendF.days = v; redo(); }));
    left.append(bar, el("p", "ov-win-empty", "불러오는 중…")); body.append(left, right); d.append(body);
    const week = Number(trendF.days) > 90;
    let doc;
    try { doc = await request(`/v1/stats/timeseries?${query({ collection: trendF.collection, by: trendF.by, bucket: week ? "week" : "day", time_field: trendF.time_field, from: iso(Date.now() - Number(trendF.days) * DAY) })}`); }
    catch (e) { if (d.isConnected) left.lastChild.replaceWith(el("p", "ov-win-err", deniedText(e))); return; }
    if (!d.isConnected) return;
    const s = M.series(doc), label = TREND_COL.find(([k]) => k === trendF.collection)[1];
    left.lastChild.replaceWith(barChart(week ? `주별로 새로 생긴 ${tr(label)}` : `날짜별로 새로 생긴 ${tr(label)}`, s.buckets, "이 기간에 새로 생긴 것이 없어요"));
    if (trendF.time_field !== "created") left.append(el("p", "ov-detail-hint", "일어난 때나 말한 때가 적히지 않은 것은 저장한 때로 셌어요."));
    const name = (k) => (trendF.by === "kind" ? kind(k) : trendF.by === "status" ? STATUS[k] || k : k || tr("알 수 없음"));
    right.append(el("h3", "", `모두 ${num(s.total)}개`), ...(s.keys.length ? [barList(s.keys.map(([k, n]) => [name(k), n, trendF.by === "kind" ? k : ""]))] : [el("p", "ov-win-empty", "보여 줄 것이 없어요.")]));
  }
  // 작업: every background job of the space (GET /v1/operations), newest first. Only index, wiki and file-extraction jobs can be
  // changed (operable); cancel stops waiting or running work, retry requeues a failed one, delete removes a finished one.
  const OP_KIND = { embedding: "벡터 색인", wiki_build: "위키 만들기", file_memory_extract: "파일에서 기억 후보 만들기", webhook_delivery: "웹훅 알림" };
  const opKind = (k) => OP_KIND[k] || tr("기타 작업");
  const JOB_STATUS = [["", "모든 상태"], ["pending", "기다림"], ["running", "도는 중"], ["retry", "다시 할 차례"], ["failed", "멈춤"], ["done", "끝남"], ["cancelled", "취소됨"]];
  const jobStatus = (s) => JOB_STATUS.find(([k]) => k && k === s)?.[1] || s || "—";
  const jobF = { status: "", kind: "" };
  const opChange = (o, verb, method = "POST") => request(`/v1/operations/${encodeURIComponent(o.id)}${verb ? `/${verb}` : ""}`, { method, body: JSON.stringify({ scope: state.scope, expected_revision: o.revision }) });
  const opErr = (e) => tr(e.message === "revision_conflict" ? "그새 바뀌었어요. 다시 열어 주세요." : e.message === "access_denied" ? "사람 계정으로 로그인하면 바꿀 수 있어요." : "바꾸지 못했어요. 잠시 뒤 다시 해 보세요.");
  // the buttons one job allows (data-act names each); a file extraction resumes only under its uploader's token (자료 › 이어서 하기)
  function jobButtons(o, human, done) {
    const run = (verb, method) => async (ev) => { const b = ev.currentTarget; b.disabled = true; try { await opChange(o, verb, method); done(); } catch (e) { b.disabled = false; b.title = opErr(e); } };
    const out = [], add = (act, b) => { b.dataset.act = act; out.push(b); };
    if (!o.operable) return out;
    if (["pending", "retry", "running"].includes(o.status)) add("cancel", button("멈추기", "small", null, run("cancel")));
    if (o.status === "failed" && human && o.kind !== "file_memory_extract") add("retry", button("다시 시도", "small", null, run("retry")));
    if (["done", "failed", "cancelled"].includes(o.status) && human) add("delete", button("지우기", "ghost small", null, () => askConfirm("이 작업 기록을 지울까요?", "끝난 작업의 기록만 지워요. 만든 결과(색인·위키·기억 후보)는 그대로 있어요.", () => opChange(o, "", "DELETE").then(done, (e) => notice(opErr(e))))));
    return out;
  }
  const notice = (m) => ctx.notice?.(m); // app.js passes its toast
  function opsJobs(d) {
    const body = el("div", "ov-wide-body"), left = el("div", "ov-wide-left"), right = el("div", "ov-wide-right ov-wide-detail");
    const redo = () => { if (dlg === d) void wideOps("", "jobs"); };
    const human = state.caps?.actions?.review_decide !== false;
    const bar = el("div", "ov-wide-bar");
    bar.append(selectBox(JOB_STATUS, jobF.status, "상태", (v) => { jobF.status = v; redo(); }),
      selectBox([["", "모든 작업"], ["embedding", "벡터 색인"], ["wiki_build", "위키 만들기"], ["file_memory_extract", "파일에서 기억 후보 만들기"], ["webhook_delivery", "웹훅 알림"]], jobF.kind, "작업 종류", (v) => { jobF.kind = v; redo(); }));
    if (human) bar.append(button("멈춘 작업 모두 다시 시도", "small", null, (ev) => retryAll(ev.currentTarget, redo)));
    left.append(bar, el("p", "ov-detail-hint", "색인·위키·파일 읽기처럼 서버가 뒤에서 하는 일이에요. 멈추기·다시 시도·지우기는 이 세 가지 작업에만 돼요."));
    right.append(el("h3", "", "작업 자세히"), el("p", "ov-win-empty", "왼쪽에서 작업을 고르면 시도 횟수와 오류를 보여 줘요."));
    body.append(left, right); d.append(body);
    const detail = async (o) => {
      right.replaceChildren(el("h3", "", opKind(o.kind)), el("p", "ov-win-empty", "불러오는 중…"));
      let x = o;
      try { x = await request(`/v1/operations/${encodeURIComponent(o.id)}?${query()}`); } catch (_) { /* the list row still says enough */ }
      if (!d.isConnected) return;
      const act = el("div", "ov-detail-actions"); act.append(...jobButtons(x, human, redo));
      right.replaceChildren(el("h3", "", opKind(x.kind)), facts([["상태", tr(jobStatus(x.status))], ["종류 코드", x.kind], ["시도", tr(`${num(x.attempts)}번`)], ["손으로 다시 시도", x.manual_retries ? tr(`${num(x.manual_retries)}번`) : ""],
        ["오류", x.error], ["다음 실행", x.run_at ? stamp(x.run_at) : ""], ["잡고 있는 시간", x.lease_until ? tr(`${stamp(x.lease_until)}까지`) : ""], ["대상", [x.target?.collection, x.target?.id].filter(Boolean).join(" · ")],
        ["만든 이", x.created_by], ["만든 때", stamp(x.created_at)], ["바뀐 때", stamp(x.updated_at)], ["작업 ID", x.id]]), act);
    };
    pagedList(left, async (cursor, limit) => {
      const r = await request(`/v1/operations?${query({ limit, ...(jobF.status ? { status: jobF.status } : {}), ...(jobF.kind ? { kind: jobF.kind } : {}), ...(cursor ? { cursor } : {}) })}`);
      return { items: r.items || [], next: r.next_cursor };
    }, (o) => {
      const r = row(o.status === "failed" ? "멈춤" : "", opKind(o.kind), o.status === "failed" ? ago(o.updated_at) : `${tr(jobStatus(o.status))} · ${ago(o.updated_at)}`, "", jobButtons(o, human, redo));
      const code = el("small", "mono ov-ops-code", [o.kind, o.error].filter(Boolean).join(" · ")); code.dataset.noI18n = "";
      r.querySelector(".ov-win-item-l").append(code);
      return pickable(r, () => detail(o));
    }, jobF.status || jobF.kind ? "이 조건의 작업이 없어요." : "아직 작업이 없어요.");
  }
  // 멈춘 작업 모두 다시 시도: up to 100 failed jobs, one retry each; jobs the route refuses are counted, not hidden
  async function retryAll(b, done) {
    b.disabled = true;
    let ok = 0, skipped = 0;
    try {
      const r = await request(`/v1/operations?${query({ status: "failed", limit: 100 })}`);
      for (const o of r.items || []) {
        if (!o.operable || o.kind === "file_memory_extract") { skipped++; continue; }
        try { await opChange(o, "retry"); ok++; } catch (_) { skipped++; }
      }
      notice(skipped ? tr(`${ok}개를 다시 시도했어요. ${skipped}개는 여기서 다시 할 수 없어요.`) : tr(`${ok}개를 다시 시도했어요.`));
      done();
    } catch (e) { b.disabled = false; b.title = opErr(e); }
  }
  // inline rename: one input; a merge or a rename confirms with the count it moves, then repeats while the server says more
  function editTag(item, rows, r, done) {
    const box = el("div", "ov-tag-edit"), input = el("input"), st = el("p", "ov-win-err", "");
    input.value = r.tag; input.setAttribute("aria-label", "새 태그 이름"); input.dataset.noI18n = "";
    const go2 = async () => {
      const c = window.ArkismMemoryManagement.tagChange(rows, r.tag, input.value);
      if (!c) { st.textContent = tr("다른 이름을 넣어 주세요. 쉼표와 'session:'은 쓸 수 없어요."); return; }
      const title = c.merge ? `'${c.from}' 태그를 '${c.to}'에 합칠까요?` : `'${c.from}' 태그 이름을 '${c.to}'(으)로 바꿀까요?`;
      askConfirm(title, c.merge ? `기억 ${num(c.moving)}개가 '${c.to}' 태그로 바뀌어요.` : `기억 ${num(c.moving)}개가 바뀌어요.`, async () => {
        box.querySelectorAll("button,input").forEach((b) => (b.disabled = true)); st.textContent = tr("바꾸는 중…");
        try { for (let i = 0; i < 100; i++) { const res = await request("/v1/tags/rename", { method: "POST", body: JSON.stringify({ scope: state.scope, from: c.from, to: c.to }) }); if (!res?.more) break; } done(); }
        catch (e) { st.textContent = tr(e.message === "invalid_request" ? "이 이름은 쓸 수 없어요." : e.message === "access_denied" ? "태그는 사람 계정만 바꿀 수 있어요." : "바꾸지 못했어요. 다시 시도해 주세요."); box.querySelectorAll("button,input").forEach((b) => (b.disabled = false)); }
      }, c.merge ? "합치기" : "바꾸기");
    };
    input.addEventListener("keydown", (ev) => { if (ev.key === "Enter") { ev.preventDefault(); void go2(); } });
    const act = el("div", "ov-detail-actions"); act.append(button("바꾸기", "small primary", null, go2), button("취소", "small", null, done));
    box.append(input, act, st); item.replaceChildren(box); input.focus();
  }

  // 사용량 (580:54204)
  let usageWin = null; // redrawn when GET /v1/memory_usage settles while it is open (usageChanged)
  function wideUsage() {
    const items = env.sessions(), w = D().tools?.memory_use, recalls = [...(state.usage?.entries() || [])];
    const known = (v) => (state.usageDone ? v : "—"); // an unread /v1/memory_usage is not 0 recalls (A2)
    const d = usageWin = shell("사용량", known(`7일 ${num(recalls.reduce((a, [, u]) => a + (u.d7 || 0), 0))}회`), "어떤 기억이 어디에 쓰였는지 보여요", "recall");
    recipe(d, { wide: "usage", args: [] });
    redraw = wideUsage;
    const body = el("div", "ov-wide-body"), left = el("div", "ov-wide-left"), right = el("div", "ov-wide-right ov-wide-detail");
    const tiles = el("div", "ov-win-tiles ov-win-tiles-4"); const rate = w?.injections ? Math.round((w.used / w.injections) * 100) : null;
    for (const [v, l] of [[known(`${num(recalls.reduce((a, [, u]) => a + (u.d7 || 0), 0))}회`), "7일 불러온 횟수"], [rate === null ? "—" : `${rate}%`, "실제로 쓰임"], [`${num(items.length)}건`, "7일 세션"], [known(`${num(recalls.filter(([, u]) => u.d7 > 0).length)}개`), "불러온 기억"]]) { const t = el("div", "ov-win-tile"); t.append(el("strong", "", v), el("span", "", l)); tiles.append(t); }
    const hours = new Array(24).fill(0), now = new Date().setMinutes(0, 0, 0);
    for (const x of items) { const t = time(x.ended_at || x.started_at), dd = Math.ceil((now - t) / HOUR); if (t && dd >= 0 && dd < 24) hours[23 - dd]++; else if (t >= now && t <= Date.now()) hours[23]++; }
    const chart = el("div", "ov-win-chart"), bars = el("div", "ov-win-bars"), max = Math.max(1, ...hours); chart.append(el("div", "ov-win-chart-title", "시간대별 세션 (최근 24시간)"));
    hours.forEach((n) => { const b = el("i", n ? "" : "none"); b.style.height = `${6 + (n / max) * 54}px`; b.title = `${n}`; bars.append(b); }); chart.append(bars, el("div", "ov-win-axis", "24시간 전 ··· 지금"));
    left.append(tiles, chart, el("div", "ov-win-list-title", "최근 사용 기록"));
    const ul = el("div", "ov-win-list"); ul.append(...recalls.filter(([, u]) => u.last).sort((a, b) => time(b[1].last) - time(a[1].last)).slice(0, 30).map(([id, u]) => row("", clip(memText(id)), ago(u.last), `7일 ${num(u.d7 || 0)}회`))); if (!ul.children.length) ul.append(el("p", "ov-win-empty", state.usageFailed ? "서버가 불러오기 집계를 주지 못했어요. 잠시 뒤 다시 열어 보세요." : state.usageDone ? "지금 보여 줄 항목이 없어요." : "불러오는 중…")); left.append(ul);
    const sec = (title, ...nodes) => { const s = el("div", "ov-detail-sec"); s.append(el("small", "", title), ...nodes); right.append(s); };
    right.append(el("h3", "", "한눈에"));
    { const f = el("div", "ov-detail-facts"); for (const [a, b] of [["불러온 횟수", known(`${num(recalls.reduce((n, [, u]) => n + (u.d30 || 0), 0))}회`)], ["불러온 기억", known(`${num(recalls.filter(([, u]) => u.d30 > 0).length)}개`)]]) { const p = el("p", ""); p.append(el("span", "", a), el("strong", "", b)); f.append(p); } sec("최근 30일", f); }
    const byAgent = {}; items.forEach((x) => { byAgent[x.agent || "기타"] = (byAgent[x.agent || "기타"] || 0) + 1; });
    const agentBox = el("div", "ov-detail-bars"); for (const [a, n] of Object.entries(byAgent).sort((x, y) => y[1] - x[1])) { const p = el("div", "ov-detail-bar"), pct = Math.round((n / Math.max(1, items.length)) * 100); const track = el("i"); const fill = el("b"); fill.style.width = `${pct}%`; if (AGENT_COLOR[a]) fill.style.background = AGENT_COLOR[a]; track.append(fill); const line = el("p", ""); line.append(el("span", "", a), el("strong", "", `${pct}%`)); p.append(line, track); agentBox.append(p); }
    if (items.length) sec("에이전트별 (7일 세션)", agentBox);
    const top = recalls.filter(([, u]) => u.d7 > 0).sort((a, b) => b[1].d7 - a[1].d7).slice(0, 3); if (top.length) { const b = el("div", "ov-detail-list"); top.forEach(([id, u]) => b.append(row("", clip(memText(id), 40), "", `${num(u.d7)}번`))); sec("많이 쓰인 기억", b); }
    const idles = (w?.items || []).filter(idle).slice(0, 3); if (idles.length) { const b = el("div", "ov-detail-list"); idles.forEach((u) => b.append(row("", clip(memText(u.id), 40), "", `${num(u.injected)}번 중 ${num(u.used)}번`))); sec("넣었는데 안 쓰인 기억", b); }
    const act = el("div", "ov-detail-actions"); act.append(button("잘 쓰이나 확인 보기", "primary small", null, () => open("judge")), button("사용량 화면으로", "small", null, () => { dlg.close(); go("usage"); })); right.append(act);
    body.append(left, right); d.append(body);
  }

  // 지금 잡혀 있는 작업 (task-leases.js): who holds which task now and for how long. A list only: release is the holder's own call.
  function wideLeases() {
    const d = shell("지금 잡혀 있는 작업", null, "에이전트가 서로 겹치지 않게 잡아 둔 작업이에요");
    recipe(d, { wide: "leases", args: [] });
    const body = el("div", "ov-wide-body ov-lease-body"), left = el("div", "ov-wide-left"), bar = el("div", "ov-wide-bar");
    left.append(bar); body.append(left); d.append(body);
    const view = window.ArkismTaskLeases.mount(left, { el, button, request, query, ago, failText: deniedText });
    bar.append(button("새로고침", "ghost small", null, () => void view.reload()));
    d.addEventListener("close", view.stop);
  }

  // 디버깅 창 (9-2): search-inspector.js · graph-viewer.js · canary-queue.js, each a read view with its own loading, empty and error states
  const scopeOf = () => state.scope;
  const openSkillPage = (d) => (id) => { d.close(); go("skills"); state.selected = `skill:${id}`; render(); };
  function debugShell(kind, title, hint, cls) {
    const d = shell(title, null, hint);
    recipe(d, { wide: kind, args: [] });
    const body = el("div", `ov-wide-body ov-lease-body ${cls}`), left = el("div", "ov-wide-left"), bar = el("div", "ov-wide-bar");
    left.append(bar); body.append(left); d.append(body);
    return { d, left, bar };
  }
  // 검색 점수: why a result ranked where it did (lane parts of the fused score, then rerank, recency and outcome) and recent searches
  function wideInspect() {
    const { d, left, bar } = debugShell("inspect", "검색 점수", "결과마다 점수가 어느 찾기 방법에서 왔는지 보여 줘요", "dbg-body");
    const view = window.ArkismSearchInspector.mount(left, { el, button, request, query, scope: scopeOf, ago, failText: deniedText, memText });
    bar.append(button("최근 검색 새로고침", "ghost small", null, () => void view.reload()));
    void d;
  }
  // 관계 그래프: relations around a name (auto dashed, a person's solid) and a skill's requires tree
  function wideGraph() {
    const { d, left } = debugShell("graph", "관계 그래프", "이름 사이 관계와 스킬이 기대는 스킬을 그려요", "dbg-body");
    const view = window.ArkismGraphViewer.mount(left, { el, button, request, query, scope: scopeOf, failText: deniedText, bubbles: (o) => window.ArkismMemoryBubbles.create(o), openSkill: openSkillPage(d) });
    d.addEventListener("close", view.destroy);
  }
  // 카나리·초안: drafts waiting for review, live canaries (dry run, then apply after a confirm) and secret redaction counts
  function wideQueue() {
    const { d, left, bar } = debugShell("queue", "카나리·초안", "사람이 결정할 스킬 초안과 카나리, 가린 비밀값 수", "dbg-body");
    const view = window.ArkismCanaryQueue.mount(left, { el, button, request, query, scope: scopeOf, ago, failText: deniedText, confirm: (t) => window.ask(t, "적용"), openSkill: openSkillPage(d) });
    bar.append(button("새로고침", "ghost small", null, () => void view.reload()));
  }

  const AGENT_COLOR = { claude_code: "var(--ov-green)", codex: "var(--ov-blue)", zcode: "#c58cff" };
  // 사용 기록 (SCREEN-008: 기억이 실제로 도움이 됐는지 본다). One row per memory: 넣음·쓰임 from the host's memory_use report
  // (its days window), 불러옴 and the last use from GET /v1/memory_usage (7·30 days). Nothing here writes.
  const TRACE_SORT = [["used", "답에 쓰인 순"], ["injected", "넣은 순"], ["last", "최근 불러온 순"], ["trend", "요즘 늘어난 순"]];
  // 추세: this week's recalls against the weekly average of the 23 days before it; null while /v1/memory_usage has no row
  function traceTrend(r) {
    if (r.d30 == null) return null;
    const before = Math.max(0, r.d30 - r.d7) * 7 / 23, delta = r.d7 - before;
    const label = !r.d30 ? "안 불러옴" : !before ? (r.d7 ? "새로 쓰임" : "안 불러옴") : r.d7 >= before * 1.5 ? "늘었어요 ↑" : r.d7 <= before * 0.5 ? "줄었어요 ↓" : "비슷해요";
    return { before, delta, label };
  }
  function traceRows() {
    const by = new Map(), blank = (id) => ({ id, injected: 0, used: 0, estimated: 0, host: null });
    for (const u of D().tools?.memory_use?.items || []) by.set(u.id, { ...blank(u.id), injected: u.injected || 0, used: u.used || 0, estimated: u.estimated || 0, host: u });
    for (const [id, u] of state.usage || []) by.set(id, { ...(by.get(id) || blank(id)), d7: u.d7 || 0, d30: u.d30 || 0, last: u.last || "" });
    return [...by.values()].map((r) => ({ ...r, trend: traceTrend(r) }));
  }
  const TRACE_ORDER = { used: (a, b) => b.used - a.used || b.injected - a.injected, injected: (a, b) => b.injected - a.injected || b.used - a.used,
    last: (a, b) => time(b.last) - time(a.last), trend: (a, b) => (b.trend?.delta ?? -1e9) - (a.trend?.delta ?? -1e9) };
  let traceWin = null;
  function wideTrace(filter = "all", focusId = null, sort = "used") {
    const w = D().tools?.memory_use, all = traceRows(), days = w?.days || 30;
    const d = traceWin = shell("사용 기록", w ? `${num(days)}일 · 넣음 ${num(w.injections || 0)}번` : "", "기억이 답에 도움이 됐는지 봐요", "trace");
    recipe(d, { wide: "trace", args: [filter, focusId, sort] });
    redraw = () => wideTrace(filter, sel, sort);
    let sel = focusId;
    const list = el("div", "ov-wide-list"), detail = el("div", "ov-wide-detail"), chipHost = el("div");
    const keep = (r) => filter === "all" || (filter === "used" ? r.used > 0 : idle(r.host));
    const chips = [["all", "전체", all.length], ["used", "답에 쓰임", all.filter((r) => r.used > 0).length], ["idle", "안 쓰임", all.filter((r) => idle(r.host)).length]];
    chipHost.append(chipBar(chips, filter, (k) => wideTrace(k, null, sort)));
    const bar = filterBar([], sortSelect(TRACE_SORT, sort, (k) => wideTrace(filter, sel, k)), chipHost); bar.classList.add("ov-bar-chips");
    // 종류별: how much each kind was used in answers (or handed out, before any use is reported), as one stacked bar and a legend
    const share = {}, by = all.some((r) => r.used) ? "used" : "injected";
    for (const r of all) { if (!r[by]) continue; const k = memOf(r.id)?.kind; if (k) share[k] = (share[k] || 0) + r[by]; else memText(r.id); } // a filtered-out row is not drawn, so ask for its kind here
    const sum = Object.values(share).reduce((a, b) => a + b, 0), kinds = el("div", "ov-kind-share");
    if (sum) {
      const strip = el("div", "ov-kind-strip"), legend = el("div", "ov-kind-legend");
      for (const [k, n] of Object.entries(share).sort((a, b) => b[1] - a[1])) {
        const pct = Math.round((n / sum) * 100), seg = el("i"); seg.style.flex = String(n); seg.style.background = KIND_COLOR[k] || "var(--nc-quiet)"; seg.title = `${kind(k)} ${pct}%`; strip.append(seg);
        const li = el("span", ""), dot = el("i"); dot.style.background = KIND_COLOR[k] || "var(--nc-quiet)"; li.append(dot, el("b", "", kind(k)), document.createTextNode(` ${pct}% · ${num(n)}번`)); legend.append(li);
      }
      kinds.append(el("small", "", by === "used" ? "종류별 답에 쓰인 횟수" : "종류별 넣은 횟수 (쓰인 기록은 아직 없어요)"), strip, legend);
    }
    const rows = all.filter(keep).sort(TRACE_ORDER[sort] || TRACE_ORDER.used);
    if (!rows.some((r) => r.id === sel)) sel = rows[0]?.id || null;
    for (const r of rows) {
      const m = memOf(r.id), x = el("div", `ov-wide-row${r.id === sel ? " on" : ""}`), t = el("div", "ov-wide-row-t"), l1 = el("div", "ov-win-item-t");
      x.tabIndex = 0; x.setAttribute("role", "button"); x.setAttribute("aria-pressed", String(r.id === sel));
      if (m) l1.append(tagEl(kind(m.kind)));
      l1.append(el("span", "ov-win-item-title", clip(memText(r.id).split("\n")[0], 70))); t.append(l1);
      t.append(el("small", "", [r.last ? `마지막 불러옴 ${ago(r.last)}` : "", r.trend?.label].filter(Boolean).join(" · ")));
      const right = el("div", "ov-wide-row-r"); right.append(el("span", "", `넣음 ${num(r.injected)}`), el("span", r.used ? "" : "ov-r-a", `쓰임 ${num(r.used)}`));
      x.append(t, right);
      const pick = () => wideTrace(filter, r.id, sort);
      x.addEventListener("click", pick); x.addEventListener("keydown", (e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); pick(); } });
      list.append(x);
    }
    if (!rows.length) list.append(el("p", "ov-win-empty", state.usageDone || w ? "이 조건에 맞는 기억이 없어요." : "불러오는 중…"));
    const r = rows.find((y) => y.id === sel);
    if (r) {
      const m = memOf(r.id), h = el("div", "ov-detail-head");
      if (m) h.append(tagEl(kind(m.kind)));
      h.append(el("small", "", r.last ? `마지막 불러옴 ${ago(r.last)}` : "최근 불러온 기록 없음"));
      const sec = (title, ...nodes) => { const s2 = el("div", "ov-detail-sec"); s2.append(el("small", "", title), ...nodes); detail.append(s2); };
      detail.append(h, el("h3", "", memText(r.id)));
      const facts = el("div", "ov-detail-facts"), fact = (a, b) => { const p = el("p", ""); p.append(el("span", "", a), el("strong", "", b)); facts.append(p); };
      fact("답에 넣은 횟수", `${num(r.injected)}번`); fact("답에 쓰였다고 남긴 횟수", `${num(r.used)}번`);
      if (r.estimated) fact("답에 보임 (추정)", `${num(r.estimated)}번`);
      fact("쓰인 비율", r.injected ? `${Math.round((r.used / r.injected) * 100)}%` : "—");
      sec(`최근 ${num(days)}일`, facts);
      if (r.trend) {
        const bars = el("div", "ov-detail-list");
        for (const [a, n] of [["이번 주", r.d7], ["그전 주 평균", Math.round(r.trend.before * 10) / 10]]) { const p = el("p", "ov-fill-row"); p.append(el("span", "", a), el("strong", "", `${num(n)}번`)); bars.append(p); }
        sec(`불러온 횟수 · ${r.trend.label}`, bars);
      }
      if (idle(r.host)) detail.append(note("a", "넣었는데 답에 안 쓰였어요", "내용이 낡았거나 너무 넓을 수 있어요. 고치거나 「잘 쓰이나 확인」에서 정리해 보세요."));
      const act = el("div", "ov-detail-actions"); act.append(button("고치기", "primary small", null, () => editMemory(m, r.id)), button("잘 쓰이나 확인 보기", "small", null, () => open("judge"))); detail.append(act);
    } else detail.append(el("p", "ov-win-empty", "왼쪽에서 기억을 고르면 자세히 보여요."));
    twoPane(d, bar, list, detail); if (sum) list.before(kinds);
  }

  // 기억 지도 (611:54134 · 611:56374): GET /v1/memory-graph?mode=all, grouped by 칸 (reach), curved lines between memories.
  // The map has no AI-suggestion write API (POST /v1/knowledge-graph/relations writes a separate store the map never reads), so 연결/아니요 are not drawn.
  const REACH = { personal: ["개인", 0], general: ["범용", 1], project: ["프로젝트", 2] };
  const EDGE = { supports: "지지", supersedes: "대체", conflicts: "서로 다름", conflicts_with: "서로 다름", human_link: "직접 연결", same_session: "관련", similar: "비슷함", mentions: "이름 언급", derived_from: "정리 바탕", causes: "원인→결과", together: "같이 나온 이름" };
  const REACH_COLOR = { personal: "#7fc79c", general: "#6aa3ff", project: "#f5b955" }; // same colours as the 칸 chips (v4-overview.css .ov-map-personal …)
  // names (GET /v1/entities/graph) and approved observations (GET /v1/observations) join the map as their own areas; their lines are 이름 언급 and 정리 바탕
  const NAMED = { key: "_named", name: "이름", ord: 997, color: "#e0a3c8" }, OBSERVED = { key: "_observed", name: "정리된 관찰", ord: 998, color: "#9fb4c8" };
  const ETYPE = { person: "사람", project: "프로젝트", repo: "저장소", tool: "도구", product: "제품", file: "파일", service: "서비스", place: "장소", organization: "단체", concept: "개념" };
  const NAMES_STEP = 20, NAMES_MAX = 100;
  // 고치기: the edit popup over this window (it stays open), reading the memory first when the map has only its label
  async function editMemory(m, id, saved) {
    m = m || await request(`/v1/memories/${encodeURIComponent(id)}?${query()}`).catch(() => null);
    if (m && (m.status ?? "active") === "active" && ctx.fixMemory) { ctx.fixMemory(m, saved); return; }
    dlg?.close(); go("memories", "active");
  }
  async function wideMap() {
    const d = modal("ov-wide-win ov-map-win", true);
    recipe(d, { wide: "map", args: [] });
    const head = el("div", "ov-win-head ov-map-head"), ttl = el("div", "ov-win-title");
    ttl.append(button("‹ 개요", "ghost small", null, () => d.close()), el("i", "ov-dot"), el("h2", "", "기억 지도"));
    const x = button("✕", "ghost small", null, () => d.close()); x.setAttribute("aria-label", "닫기"); head.append(ttl, x); d.append(head);
    const body = el("div", "ov-map-body"), left = el("div", "ov-map-main"), right = el("div", "ov-map-side ov-wide-detail");
    // loading: a spinner in the middle of the canvas area and a skeleton summary on the right
    const status = el("div", "ov-map-loading"), msg = el("p", "", "지도를 불러오는 중…"); status.append(el("i", "ov-map-spin"), msg); left.append(status);
    const sk = el("div", "ov-map-sidehead"); sk.append(el("h4", "", "지도 요약")); right.append(sk, ...Array.from({ length: 4 }, () => el("div", "skeleton ov-map-sk")));
    body.append(left, right); d.append(body);
    let graph, topics;
    try { [graph, topics] = await Promise.all([request(`/v1/memory-graph?${query({ mode: "all" })}`), request(`/v1/digests?${query({ kind: "topic", status: "active" })}`).then((r) => r.items || [], (e) => (e?.status === 404 ? [] : null))]); } // null: topics failed (an older server without topics is [])
    catch (e) { if (!d.isConnected) return; status.classList.add("off"); msg.textContent = /access_denied/.test(e?.message || "") ? "지도를 볼 권한이 없어요." : "지도를 불러오지 못했어요. 잠시 뒤 다시 시도해 주세요."; status.append(button("다시 시도", "small", null, () => { d.close(); void wideMap(); })); right.replaceChildren(); return; }
    if (!d.isConnected) return;
    const topicsFailed = topics === null; topics ||= []; // the map still draws; it says the topic view is missing instead of hiding it (#465)
    const nodes = graph.nodes || [], edges = graph.edges || [];
    if (!nodes.length) { status.classList.add("off"); msg.textContent = "지도에 그릴 기억이 아직 없어요."; right.replaceChildren(); return; }
    status.remove();
    let mode = "all", sel = null, lastSel = null, q = "", reachF = new Set(Object.keys(REACH)), topicF = null, allEdges = false, moreOpen = false;
    let topicSet = null; // members of the picked topic
    const inTopic = (id) => !topicF || topicSet.has(id);
    const byId = new Map(nodes.map((n) => [n.id, n])), reachOf = (n) => n?.reach || "general";
    // extra nodes: "ent:<id>" names and "obs:<id>" observations; read after the memories so the map draws first
    const extra = new Map(); let extraEdges = [], namesLimit = NAMES_STEP, namesMore = false, namesBusy = false;
    const entInfo = new Map(); // entity id → its page (memories, related), null while it loads, false when it failed
    // 자세히 · 이름 거르기: names only from memories with these tags (any of them), name-to-name lines only when together this often
    const nameF = { tags: "", min: "" };
    async function loadExtra() {
      namesBusy = true;
      const tags = globalThis.ArkismKeep.listOf(nameF.tags).join(","), min = Number(nameF.min) > 1 ? String(Math.min(1000, Math.floor(Number(nameF.min)))) : "";
      const [g, obs] = await Promise.all([request(`/v1/entities/graph?${query({ limit: namesLimit, ...(tags ? { tags } : {}), ...(min ? { min_count: min } : {}) })}`).catch(() => null), request(`/v1/observations?${query({ status: "active", limit: 100 })}`).then((r) => r.items || [], () => [])]); // an older server or no read:entities / read:observations: no extra areas
      if (!d.isConnected) return;
      const ents = Array.isArray(g?.nodes) ? g.nodes.filter((e) => typeof e?.id === "string") : [];
      namesMore = ents.length >= namesLimit && namesLimit < NAMES_MAX;
      // shortcut: no bulk mentions route yet (GET /v1/entities/graph has entity-to-entity edges only), so one page per new name, 4 at a time; switch to a bulk route when the server has one
      await globalThis.ArkismKeep.each(ents.filter((e) => !entInfo.has(e.id)), 4, async (e) => entInfo.set(e.id, await request(`/v1/entities/${encodeURIComponent(e.id)}?${query()}`).then((r) => r || false, () => false)), () => d.isConnected);
      if (!d.isConnected) return;
      extra.clear(); const lines = [];
      for (const e of ents) {
        extra.set(`ent:${e.id}`, { id: `ent:${e.id}`, kind: "entity", label: e.name || "이름", uses: e.mentions || 0, ent: e, group: NAMED });
        for (const m of entInfo.get(e.id)?.memories || []) if (byId.has(m.id)) lines.push({ from: `ent:${e.id}`, to: m.id, type: "mentions" });
      }
      for (const e of Array.isArray(g?.edges) ? g.edges : []) if (extra.has(`ent:${e?.source}`) && extra.has(`ent:${e?.target}`)) lines.push({ from: `ent:${e.source}`, to: `ent:${e.target}`, type: "together" });
      for (const o of obs) {
        if (typeof o?.id !== "string") continue;
        extra.set(`obs:${o.id}`, { id: `obs:${o.id}`, kind: "observation", label: o.content || "", uses: (o.source_memory_ids || []).length, obs: o, group: OBSERVED });
        for (const mid of o.source_memory_ids || []) if (byId.has(mid)) lines.push({ from: `obs:${o.id}`, to: mid, type: "derived_from" });
      }
      extraEdges = lines; namesBusy = false; relink(); paint();
    }
    const bar = el("div", "ov-map-bar"), seg = el("div", "ov-wide-seg ov-map-seg"), searchBox = el("label", "ov-map-search"), search = el("input", "ov-wide-search"); search.placeholder = "기억·주제 찾기"; search.setAttribute("aria-label", "기억·주제 찾기"); searchBox.append(search);
    const chipHost = el("div", "ov-map-reach");
    const saveSvg = button("SVG로 저장", "ghost small", null, () => saveFile(`arkism-memory-map-${state.scope?.project_id || "default"}.svg`, bubbles.svg(), "image/svg+xml"));
    // names filter under 자세히: tags (comma separated) and how often two names must appear together for a line
    const opts = el("details", "ov-map-opts"), tagIn = el("input"), minIn = el("input");
    tagIn.placeholder = "예: orbit, 배포"; tagIn.setAttribute("aria-label", "이 태그가 붙은 기억의 이름만"); minIn.type = "number"; minIn.min = "1"; minIn.max = "1000"; minIn.placeholder = "1"; minIn.setAttribute("aria-label", "같이 나온 횟수가 이만큼 넘는 이름만 잇기");
    const optRow = (label, input) => { const l = el("label", "ov-map-opt"); l.append(el("span", "", label), input); return l; };
    const applyF = button("적용", "small", null, () => { nameF.tags = tagIn.value; nameF.min = minIn.value; void loadExtra(); });
    opts.append(el("summary", "", "자세히"), optRow("이 태그가 붙은 기억의 이름만", tagIn), optRow("같이 나온 횟수가 이만큼 넘는 이름만 잇기", minIn), applyF);
    bar.append(seg, searchBox, el("small", "", "쓰는 범위"), chipHost, saveSvg, opts);
    const canvas = el("div", "ov-map-canvas");
    const groups = {}; nodes.forEach((n) => { (groups[reachOf(n)] ||= []).push(n); });
    const proj = state.scope?.project_id && state.scope.project_id !== "default" ? state.scope.project_id : "";
    // node labels come with the map (first 40 characters); the full record is read when a memory is picked
    const fetched = new Map(), memRec = (id) => fetched.get(id) || memOf(id);
    const label = (id) => clip(extra.get(id)?.label || byId.get(id)?.label || memRec(id)?.text || kind(byId.get(id)?.kind), 22);
    const readMemory = (id) => { if (extra.has(id) || fetched.has(id) || memOf(id)) return; fetched.set(id, null); const got = (r) => { fetched.set(id, r); if (d.isConnected && sel === id) drawSide(); }; request(`/v1/memories/${encodeURIComponent(id)}?${query()}`).then(got, () => got(false)); };
    const rel = (id) => [...edges, ...extraEdges].filter((e) => e.type !== "similar" && (e.from === id || e.to === id));
    const fmt = (v) => new Date(v).toLocaleDateString(loc(), { year: "numeric", month: "numeric", day: "numeric" });
    // Figma 611:54134: one area per topic digest; memories in no topic sit in a grey "분류 대기" area
    const TOPIC_COLORS = ["#7c9cff", "#5fc6a8", "#e8a65d", "#c48ef0", "#e57b8f", "#6cc3e0", "#b9c56b", "#d98b5f"];
    const topicOf = new Map(); topics.forEach((t, i) => (t.members || []).forEach((r) => { if (!topicOf.has(r.id)) topicOf.set(r.id, { key: t.id, name: t.title || "주제", ord: i, color: TOPIC_COLORS[i % TOPIC_COLORS.length] }); }));
    const UNSORTED = { key: "_unsorted", name: "분류 대기", ord: 999, color: "#8a8f98" };
    const bubbles = window.ArkismMemoryBubbles.create({
      tabs: [...(topics.length ? [["topic", "주제별"]] : []), ["reach", "범위별"], ["kind", "종류별"]],
      groupOf: (m, p) => extra.get(p.id)?.group || (m === "reach" ? { key: p.reach, name: REACH[p.reach][0] + (p.reach === "project" && proj ? ` · ${proj}` : ""), ord: REACH[p.reach][1], color: REACH_COLOR[p.reach] } : m === "kind" ? { key: p.kind, name: kind(p.kind), color: KIND_COLOR[p.kind] } : topicOf.get(p.id) || UNSORTED),
      tip: (id) => { const x = extra.get(id); if (x) return { text: label(id), meta: x.ent ? [ETYPE[x.ent.type] || "이름", `기억 ${num(x.uses)}개에 나옴`].join(" · ") : `바탕 기억 ${num(x.uses)}개` }; const n = byId.get(id); return n ? { text: label(id), meta: [kind(n.kind), n.uses ? `쓰임 ${num(n.uses)}회` : ""].filter(Boolean).join(" · ") } : null; },
      card: (id) => { const x = extra.get(id); if (x) return { title: label(id), place: x.group.name, meta: x.ent ? ETYPE[x.ent.type] || "" : "" }; const n = byId.get(id); return n ? { title: label(id), place: (REACH[reachOf(n)] || REACH.general)[0], meta: [kind(n.kind), n.uses ? `쓰임 ${num(n.uses)}회` : ""].filter(Boolean).join(" · ") } : null; },
      onSelect: (id) => { sel = lastSel = id; mode = "sel"; moreOpen = false; paint(); },
      onClear: () => { sel = lastSel = null; mode = "all"; paint(); },
      onZoom: (z) => { zoomLab.textContent = `${Math.round(z * 100)}%`; },
    });
    canvas.append(bubbles.el); d.addEventListener("close", () => bubbles.destroy());
    let mapEdges = []; // one array: the map skips relinking while it is the same
    const relink = () => { mapEdges = [...edges, ...extraEdges].filter((e) => e.type !== "similar").map((e) => ({ from: e.from, to: e.to, t: e.type === "human_link" ? "supports" : e.type })); };
    relink();
    // a cut map says so on the canvas; older servers send only truncated
    const cut = "nodes_truncated" in graph ? [graph.nodes_truncated && `기억이 많아 ${num(nodes.length)}개까지만 그렸어요`, graph.edges_truncated && "선이 많아 일부 선은 빠졌어요"].filter(Boolean).join(" · ") : graph.truncated ? "기억이 많아 일부만 그렸어요." : "";
    const note = [cut, topicsFailed && tr("주제를 불러오지 못해 주제별 보기가 빠졌어요. 지도를 다시 열면 다시 불러와요.")].filter(Boolean).join(" · ");
    if (note) canvas.append(el("p", "ov-map-cut", note));
    function drawMap() {
      const qq = q.toLowerCase(), topicHit = new Set(qq ? topics.filter((t) => (t.title || "").toLowerCase().includes(qq)).flatMap((t) => (t.members || []).map((r) => r.id)) : []);
      const vis = (n) => n && reachF.has(reachOf(n)) && inTopic(n.id) && (!qq || (n.label || label(n.id)).toLowerCase().includes(qq) || topicHit.has(n.id));
      const shown = [...nodes.filter(vis), ...(topicF || q ? [...extra.values()].filter((x) => !topicF && x.label.toLowerCase().includes(qq)) : [...extra.values()])];
      if (sel && !shown.some((n) => n.id === sel)) { sel = lastSel = null; mode = "all"; moreOpen = false; }
      empty.hidden = shown.length > 0;
      bubbles.setItems(shown.map((n) => ({ id: n.id, v: n.uses || 1, color: extra.get(n.id)?.group.color || REACH_COLOR[reachOf(n)] || REACH_COLOR.general, reach: reachOf(n) in REACH ? reachOf(n) : "general", kind: n.kind || "" })));
      bubbles.setEdges(mapEdges);
      bubbles.setEdgeAll(mode === "all" || allEdges); bubbles.setSelected(sel);
    }
    // floating bar: 4 line styles · 전체 관계/선택한 연결 · zoom
    const legend = el("div", "ov-map-legend"), zoomLab = el("span", "ov-map-zoom", "100%");
    const zb = (txt, label, fn) => { const b = el("button", "ov-map-zbtn", txt); b.type = "button"; b.setAttribute("aria-label", label); b.addEventListener("click", fn); return b; };
    function drawLegend() {
      const items = el("div", "ov-map-lg-items"); for (const t of ["supports", "same_session", "conflicts", "supersedes", ...["causes", "mentions", "derived_from", "together"].filter((t) => [...edges, ...extraEdges].some((e) => e.type === t))]) { const i = el("span", ""); i.append(el("i", `ov-map-e-${t}`), document.createTextNode(EDGE[t] || t)); items.append(i); }
      // the note takes its own top line, and the zoom buttons wrap as one group, so ⤢ never drops alone (#181)
      const note = bubbles.groupLinesOnly() ? [el("span", "ov-map-lg-note", "점이 많아 무리 사이 선만 그려요")] : [], zoom = el("span", "ov-map-lg-zoom");
      const tog = el("div", "ov-map-lg-tog"); for (const [v, l] of [[true, "전체 관계"], [false, "선택한 연결"]]) { const on = mode === "all" ? v : v === allEdges, b = el("button", on ? "on" : "", l); b.type = "button"; b.disabled = mode === "all"; b.setAttribute("aria-pressed", String(on)); b.addEventListener("click", () => { allEdges = v; drawMap(); drawLegend(); }); tog.append(b); }
      zoom.append(zb("−", "축소", () => bubbles.zoomBy(0.8)), zoomLab, zb("+", "확대", () => bubbles.zoomBy(1.25)), zb("⤢", "화면에 맞추기", () => bubbles.fitView()));
      legend.replaceChildren(...note, items, el("em", ""), tog, el("em", ""), zoom);
    }
    function paint() {
      drawMap(); // first: it drops a selection the filters now hide
      seg.replaceChildren(...[["all", "전체 지도"], ["sel", "선택한 기억"]].map(([k, l]) => { const b = el("button", `ov-map-tab${mode === k ? " on" : ""}`, l); b.type = "button"; b.disabled = k === "sel" && !lastSel; b.setAttribute("aria-pressed", String(mode === k)); b.addEventListener("click", () => { mode = k; sel = k === "sel" ? lastSel : null; moreOpen = false; paint(); }); return b; }));
      chipHost.replaceChildren(...Object.entries(REACH).map(([k, [l]]) => { const b = el("button", `ov-map-chip ov-map-${k}${reachF.has(k) ? " on" : ""}`); b.type = "button"; b.setAttribute("aria-pressed", String(reachF.has(k))); b.append(el("i", ""), document.createTextNode(l)); b.addEventListener("click", () => { reachF.has(k) ? reachF.delete(k) : reachF.add(k); paint(); }); return b; }));
      drawLegend(); drawSide();
    }
    function drawSide() {
      right.replaceChildren(); const sec = (title, ...kids) => { const s = el("div", "ov-detail-sec"); s.append(el("small", "", title), ...kids); right.append(s); return s; };
      const top = el("div", "ov-map-sidehead"); top.append(el("h4", "", sel ? "기억 상세" : "지도 요약")); if (sel) { const c = el("button", "ov-map-x", "✕"); c.type = "button"; c.setAttribute("aria-label", "닫기"); c.addEventListener("click", () => { sel = lastSel = null; mode = "all"; paint(); }); top.append(c); } right.append(top);
      if (!sel) {
        const f = el("div", "ov-detail-facts");
        for (const [a, b] of [["전체 기억", `${num(nodes.length)}${("nodes_truncated" in graph ? graph.nodes_truncated : graph.truncated) ? "+" : ""}`], ["이어진 선", num(edges.filter((e) => e.type !== "similar").length)]]) { const p = el("p", ""); p.append(el("span", "", a), el("strong", "", b)); f.append(p); } sec("", f);
        const list = el("div", "ov-detail-list"); for (const [r, [l]] of Object.entries(REACH)) if (groups[r]) list.append(row("", l, "", num(groups[r].length))); sec("쓰는 범위", list);
        const kinds = {}; nodes.forEach((n) => { kinds[n.kind] = (kinds[n.kind] || 0) + 1; }); const kl = el("div", "ov-detail-list"); Object.entries(kinds).sort((a, b) => b[1] - a[1]).forEach(([k, n]) => kl.append(row("", kind(k), "", num(n)))); sec("종류", kl);
        if (topics.length) { const tl = el("div", "ov-detail-list"); topics.forEach((t) => { const r = row("", t.title || "주제", "", num((t.members || []).filter((m) => byId.has(m.id)).length)); r.classList.add("ov-win-click"); r.tabIndex = 0; r.setAttribute("role", "button"); r.setAttribute("aria-pressed", String(topicF === t.id));
          const pick = () => { topicF = topicF === t.id ? null : t.id; topicSet = new Set(topicF ? (t.members || []).map((m) => m.id) : []); paint(); }; r.addEventListener("click", pick); r.addEventListener("keydown", (ev) => { if (ev.key === "Enter" || ev.key === " ") { ev.preventDefault(); pick(); } }); if (topicF === t.id) r.classList.add("on"); tl.append(r); }); sec("주제", tl); }
        const names = [...extra.values()].filter((x) => x.ent);
        if (names.length || namesMore) {
          const nl = el("div", "ov-detail-list"); names.slice(0, 5).forEach((x) => { const r = row("", x.label, "", num(x.uses)); r.classList.add("ov-win-click"); r.tabIndex = 0; r.setAttribute("role", "button"); const pick = () => { sel = lastSel = x.id; mode = "sel"; moreOpen = false; paint(); }; r.addEventListener("click", pick); r.addEventListener("keydown", (ev) => { if (ev.key === "Enter" || ev.key === " ") { ev.preventDefault(); pick(); } }); nl.append(r); });
          const s = sec("자주 나온 이름", nl);
          if (namesMore) { const mb = el("button", "ov-map-more", namesBusy ? "불러오는 중…" : "이름 더 보기"); mb.type = "button"; mb.disabled = namesBusy; mb.addEventListener("click", () => { namesLimit = Math.min(NAMES_MAX, namesLimit + NAMES_STEP); void loadExtra(); drawSide(); }); s.append(mb); }
        }
        right.append(el("p", "ov-win-empty", "점을 누르면 그 기억과 이어진 기억이 보여요."));
        return;
      }
      if (extra.has(sel)) { drawExtra(extra.get(sel), sec); return; }
      readMemory(sel);
      const m = memRec(sel) || null, n = byId.get(sel), ev = m && tag(m, "event_id:"), basis = m && tag(m, "basis:"), wait = fetched.get(sel) === null;
      const chips = el("div", "ov-map-tags"), rc = el("span", `ov-map-chip on ov-map-${reachOf(n)}`); rc.append(el("i", ""), document.createTextNode(REACH[reachOf(n)]?.[0] || "범용")); chips.append(rc, tagEl(kind(n.kind))); right.append(chips);
      right.append(el("h3", "ov-map-title", m ? clip(m.text, 60) : n.label || (wait ? "기억을 불러오는 중…" : "이 기억은 읽을 수 없어요")));
      if (n.status === "superseded") right.append(el("small", "ov-detail-basis", "● 새 기억으로 대체됨"));
      if (basis) right.append(el("small", "ov-detail-basis", basis === "explicit_user" ? "● 직접 말한 기억" : basis === "inferred" ? "● AI가 짐작한 기억" : "● 대화 원문 기반"));
      if (m) right.append((() => { const s = el("div", "ov-detail-sec"); s.append(el("small", "", "기억 내용"), el("p", "ov-map-body-text", m.text)); return s; })());
      const u = usage(sel), used = n.uses || u?.d7;
      if (used || u?.last) { const p = el("p", "ov-map-use"); p.append(el("span", "", `${num(used || 0)}회 쓰임`), ...(u?.last ? [el("span", "", ` · ${ago(u.last)}`)] : [])); right.append(p); }
      if (ev) { const b = el("div", "ov-map-quote"), [agent, sid] = ev.split(":"), ses = env.sessions().find((x) => x.session_id === sid);
        b.append(el("small", "", `대화 · ${ses ? ses.title || ses.project || agent : agent} · ${fmt(m.created_at)}`), button("원문 대화 보기 ›", "ghost small", null, () => openSession(ev, ""))); sec("출처", b); }
      const real = rel(sel), shown = moreOpen ? real : real.slice(0, 3), ul = el("div", "ov-map-rels");
      for (const e of shown) { const other = e.from === sel ? e.to : e.from, o = byId.get(other), r = el("button", "ov-map-rel"); r.type = "button"; const tx = el("span", "ov-map-rel-t"), pr = el("span", extra.has(other) ? "ov-map-chip on" : `ov-map-chip on ov-map-${reachOf(o)}`); pr.append(el("i", ""), document.createTextNode(extra.get(other)?.group.name || REACH[reachOf(o)]?.[0] || "")); tx.append(el("b", "", label(other)), pr); r.append(el("span", `ov-map-tagpill ov-map-e-${e.type === "human_link" ? "supports" : e.type}`, e.type === "causes" ? (e.from === sel ? "결과" : "원인") : EDGE[e.type] || e.type), tx, el("span", "ov-map-chev", "›")); r.addEventListener("click", () => { sel = lastSel = other; moreOpen = false; paint(); }); ul.append(r); }
      const lh = el("div", "ov-map-relhead"); lh.append(el("small", "", "연결된 기억"), el("small", "", num(real.length))); right.append(lh);
      if (real.length) { right.append(ul); if (real.length > 3) { const mb = el("button", "ov-map-more", moreOpen ? "접기" : `나머지 ${real.length - 3}개 펼치기`); mb.type = "button"; mb.addEventListener("click", () => { moreOpen = !moreOpen; drawSide(); }); right.append(mb); } } else right.append(el("p", "ov-win-empty", "이어진 기억이 없어요."));
      const sim = edges.find((e) => e.type === "similar" && (e.from === sel || e.to === sel));
      if (sim) { const other = sim.from === sel ? sim.to : sim.from, box = el("div", "ov-map-suggest"); box.append(el("small", "", "AI 관계 제안"), el("p", "", `“${label(other)}”와 비슷한 기억이에요. 같은 뜻이면 기억 화면에서 합치거나 연결해 주세요.`)); right.append(box); }
      const act = el("div", "ov-map-foot"); if (m?.updated_at) act.append(el("small", "", `수정 ${fmt(m.updated_at)}`)); act.append(button("기억 수정", "small", null, () => editMemory(m, sel))); right.append(act);
    }
    // a name or an observation: what it is, then the memories it links to (each opens on the map)
    function drawExtra(x, sec) {
      const chips = el("div", "ov-map-tags"); chips.append(tagEl(x.group.name), ...(x.ent?.type ? [tagEl(ETYPE[x.ent.type] || x.ent.type)] : [])); right.append(chips);
      const title = el("h3", "ov-map-title", x.ent ? x.label : clip(x.label, 60)); title.setAttribute("data-no-i18n", ""); right.append(title);
      if (x.ent) {
        const info = entInfo.get(x.ent.id), f = el("div", "ov-detail-facts");
        const facts = [["나온 기억", num(x.ent.mentions || 0)], ...(info?.first_seen ? [["처음", fmt(info.first_seen)]] : []), ...(info?.last_seen ? [["마지막", fmt(info.last_seen)]] : [])];
        for (const [a, b] of facts) { const p = el("p", ""); p.append(el("span", "", a), el("strong", "", b)); f.append(p); } sec("", f);
        if (info === false) right.append(el("p", "ov-win-empty", "이 이름의 자세한 내용을 불러오지 못했어요."));
        if (info?.aliases?.length) { const al = el("p", "ov-map-body-text", info.aliases.join(", ")); al.setAttribute("data-no-i18n", ""); sec("다른 이름", al); }
      } else {
        const body = el("p", "ov-map-body-text", x.label); body.setAttribute("data-no-i18n", ""); sec("정리한 내용", body);
        right.append(el("small", "ov-detail-basis", "● 사람이 승인한 관찰이에요"));
      }
      const real = rel(sel), shown = moreOpen ? real : real.slice(0, 5), ul = el("div", "ov-map-rels");
      for (const e of shown) { const other = e.from === sel ? e.to : e.from, r = el("button", "ov-map-rel"); r.type = "button"; const tx = el("span", "ov-map-rel-t"); tx.append(el("b", "", label(other))); r.append(el("span", `ov-map-tagpill ov-map-e-${e.type}`, EDGE[e.type] || e.type), tx, el("span", "ov-map-chev", "›")); r.addEventListener("click", () => { sel = lastSel = other; moreOpen = false; paint(); }); ul.append(r); }
      const lh = el("div", "ov-map-relhead"); lh.append(el("small", "", "이어진 기억"), el("small", "", num(real.length))); right.append(lh);
      if (real.length) { right.append(ul); if (real.length > 5) { const mb = el("button", "ov-map-more", moreOpen ? "접기" : `나머지 ${real.length - 5}개 펼치기`); mb.type = "button"; mb.addEventListener("click", () => { moreOpen = !moreOpen; drawSide(); }); right.append(mb); } } else right.append(el("p", "ov-win-empty", "지도에 있는 기억과 이어지지 않았어요."));
    }
    let typing; search.addEventListener("input", () => { clearTimeout(typing); typing = setTimeout(() => { q = search.value.trim(); paint(); }, 150); });
    const empty = el("div", "ov-map-loading off"); empty.hidden = true; empty.append(el("p", "", "조건에 맞는 기억이 없어요."), button("조건 지우기", "small", null, () => { q = search.value = ""; topicF = null; reachF = new Set(Object.keys(REACH)); paint(); }));
    left.append(bar, canvas); canvas.append(legend, empty); paint(); void loadExtra();
  }

  // proposals: what the review window lists under 정리 제안 (the rail count and 확인할 것 include it)
  // what the memory page's review draws from here: proposals, conflicts and the source line
  const dreamKey = (c) => proposalRefs(c.dream.maintenance || {}).map((ref) => memText(ref.id)).join("|"); // its text once the names have arrived
  const review = { dreamItems, dreamDecision, dreamKey, conflictPanel, contextBox };
  return { open, wide, review, proposals: () => dreamItems().length, reset() { dlg?.close(); read.clear(); recalls = null; once.clear(); }, usageChanged() { if (usageWin && usageWin === dlg) wideUsage(); if (traceWin && traceWin === dlg) wideTrace(); } };
};
