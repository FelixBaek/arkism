// @ts-check
// 개인정보 지우기와 기억 만료일. app.js passes the shared helpers in once.
// Erasure goes through the server's privacy deletion saga (POST /v1/privacy/deletions,
// target_type "source_event"): the source records and everything derived from them
// (memories, candidates, traces) leave every list, search and recall at once, and the
// server finishes the purge in the background. A memory with no source is deleted directly.
window.ArkismPrivacy = (ctx) => {
  "use strict";
  const { state, el, button, request, query, notice, section, afterChange, recordScope = (own) => own, wait = (ms) => new Promise((done) => setTimeout(done, ms)) } = ctx;
  const REASON = "user_erasure_request:arkism_desktop";
  const BATCH = 64; // the server's target_ids limit per request
  const SCAN_CAP = 1000;
  const identity = () => JSON.stringify([state.server, state.token, state.scope]);
  const idempotency = () => `desktop:${Date.now().toString(36)}:${crypto.randomUUID()}`;
  const fail = (e) => ({ access_denied: "이 계정은 개인정보를 지울 수 없어요.", revision_conflict: "다른 지우기 요청이 진행 중이거나 그새 바뀌었어요. 잠시 뒤 다시 시도하세요.", not_found: "이미 지워졌거나 찾을 수 없어요." })[e?.message] || `지우지 못했어요 (${globalThis.ArkismFailure.words(e)}).`;

  function sourceIds(m) {
    const ids = new Set((m.sources || []).map((s) => s.source_id).filter(Boolean));
    if (m.source_event_id) ids.add(m.source_event_id);
    return ids;
  }
  async function scan(path, extra) {
    const items = [];
    let cursor = "";
    do {
      const page = await request(`${path}?${query({ ...extra, limit: 100, ...(cursor ? { cursor } : {}) })}`);
      items.push(...(page.items || []));
      cursor = page.next_cursor || "";
    } while (cursor && items.length < SCAN_CAP);
    return { items, more: Boolean(cursor) };
  }
  // Keep only bodyless request ids, scoped to the current server and owner. No token is stored. One erasure may ask the
  // server for many deletions: they share a run and are told as one.
  const KEEP = 500, RUNS = 12;
  const receiptKey = () => `arkism.privacyReceipts:${JSON.stringify([state.server, state.scope])}`;
  const receipts = () => { try { const rows = JSON.parse(localStorage.getItem(receiptKey()) || "[]"); return Array.isArray(rows) ? rows.filter(r => typeof r.id === "string" && /^[A-Za-z0-9_.:-]{1,256}$/.test(r.id) && Number.isFinite(Date.parse(r.at)) && Date.now() - Date.parse(r.at) < 7 * 86400000).slice(-KEEP) : []; } catch (_) { return []; } };
  // A request is kept at the level its records had. One without a level is of the app's own scope.
  /** @param {any} at */
  const levelOf = (at) => ({ user_id: at.user_id || "", agent_id: at.agent_id || "" });
  const receiptLevel = (r) => ([r.user_id, r.agent_id].every((id) => typeof id === "string") ? levelOf(r) : {});
  function rememberReceipt(job, level, run) {
    if (!job?.id) return;
    try { localStorage.setItem(receiptKey(), JSON.stringify([...receipts().filter(r => r.id !== job.id), { id: job.id, at: new Date().toISOString(), run, ...level }].slice(-KEEP))); } catch (_) { /* status can still be read from the server */ }
  }
  // How far one deletion is; null when the server does not say.
  async function deletionOf(receipt) {
    try { return window.ArkismMemoryManagement.deletionStatus(await request(`/v1/privacy/deletions/${encodeURIComponent(receipt.id)}?${query(receiptLevel(receipt))}`)); } catch (_) { return null; }
  }
  function deletionCard(states) {
    const card = el("div", "quote"), known = states.filter(Boolean), unread = states.length - known.length;
    if (states.length === 1 && known.length) {
      const [status] = known;
      card.append(el("strong", "", status.label));
      for (const [label, done] of [["목록과 검색에서 빼기", status.accessRemoved], ["실행 기록 지우기", status.runtimePurged], ["여기서 나온 기억 지우기", status.derivedPurged], ["첨부 파일 지우기", status.artifactsPurged]]) card.append(el("p", "meta", `${label}: ${done ? "끝났어요" : "아직이에요"}`));
      card.append(el("p", "meta", `백업: ${status.backup}`), el("p", "meta", status.externalVerification));
      return card;
    }
    if (states.length > 1) {
      card.append(el("strong", "", `한 번에 접수한 삭제 요청 ${states.length}건 중 ${known.filter((status) => status.erased).length}건이 서버에서 끝났어요`));
      const line = (text, n) => { const p = el("p", "meta", text); p.append(" · ", el("span", "", `${n}건`)); card.append(p); };
      for (const [label, of] of grouped(known, (status) => status.label)) line(label, of.length);
      for (const [backup, of] of grouped(known.filter((status) => status.erased), (status) => status.backup)) line(`백업: ${backup}`, of.length);
      if (known.length) card.append(el("p", "meta", known[0].externalVerification));
    }
    if (unread) card.append(el("p", "meta", states.length === 1 ? "상태를 읽지 못했어요. 다 지워졌는지는 아직 알 수 없어요." : `${unread}건은 상태를 읽지 못했어요. 다 지워졌는지는 아직 알 수 없어요.`));
    return card;
  }
  function deletionHistory() {
    const box = el("details", "d-history"); box.append(el("summary", "", "삭제 처리 내역"));
    const content = el("div", ""); box.append(content);
    let loading = false;
    const load = async (runs, from) => {
      loading = true; const owner = identity(), here = () => box.open && owner === identity() && box.isConnected;
      const busy = el("p", "meta", "서버 처리 기록을 확인하는 중…"); content.append(busy);
      for (const run of runs.slice(from, from + RUNS)) {
        const states = [];
        for (let i = 0; i < run.length && here(); i += 8) states.push(...await Promise.all(run.slice(i, i + 8).map(deletionOf)));
        if (!here()) break;
        busy.before(deletionCard(states));
      }
      busy.remove(); loading = false;
      if (!here()) { content.replaceChildren(); return; }
      const rest = runs.length - from - RUNS;
      if (rest > 0) { const more = button(`이전 내역 ${rest}개 더 보기`, "ghost small", null, () => { if (!loading) { more.remove(); void load(runs, from + RUNS); } }); content.append(more); } else content.append(el("p", "meta", `이 앱에서 지난 7일 동안 접수한 요청만, 최근 ${KEEP}건까지 보여 드려요.`));
    };
    box.addEventListener("toggle", () => {
      if (!box.open || loading) return;
      const runs = [...grouped(receipts(), (receipt) => receipt.run || receipt.id).values()].reverse();
      content.replaceChildren();
      if (runs.length) void load(runs, 0); else content.append(el("p", "meta", "이 앱에서 접수한 삭제 요청 기록이 없어요."));
    });
    return box;
  }
  // Ask the server to erase these source records (and what came from them), 64 at a time, at the level they are kept at.
  async function eraseSources(ids, scope = state.scope) {
    const list = [...ids].sort((a, b) => String(a).localeCompare(String(b)));
    const done = [], run = crypto.randomUUID();
    for (let i = 0; i < list.length; i += BATCH) {
      const r = await request("/v1/privacy/deletions", { method: "POST", body: JSON.stringify({ scope, idempotency_key: idempotency(), target_type: "source_event", target_ids: list.slice(i, i + BATCH), reason: REASON }) });
      rememberReceipt(r, scope === state.scope ? {} : levelOf(scope), run);
      done.push(r);
    }
    return done;
  }
  async function deleteMemory(m) {
    await request(`/v1/memories/${encodeURIComponent(m.id)}`, { method: "DELETE", body: JSON.stringify({ scope: recordScope(state.scope, m), expected_revision: m.revision }) });
  }

  // ---------------------------------------------------------------- one memory (detail panel)
  async function eraseMemory(m, trigger) {
    const ids = sourceIds(m), scope = recordScope(state.scope, m);
    trigger.disabled = true;
    try {
      const siblings = new Set();
      let sure = true;
      for (const id of ids) {
        // asked at the level the memory is erased at; a count that failed is not zero
        const r = await scan(`/v1/sources/${encodeURIComponent(id)}/derived`, { ...levelOf(scope), collection: "memories" }).catch(() => null);
        if (!r || r.more) sure = false;
        for (const item of r?.items || []) if (item.id !== m.id) siblings.add(item.id);
      }
      const others = siblings.size;
      // What goes with it, said on both steps; the last button names the act (영구 삭제), never a plain 확인.
      const withIt = !ids.size ? "" : !sure ? `원본 대화 기록 ${ids.size}개와 같은 원본에서 나온 다른 기억도 함께 지워져요. 다른 기억이 몇 개인지는 확인하지 못했어요.` : others ? `원본 대화 기록 ${ids.size}개와 같은 원본에서 나온 다른 기억 ${others}개도 함께 지워져요.` : `원본 대화 기록 ${ids.size}개도 함께 지워져요.`;
      const first = `이 기억을 영구 삭제할까요?\n\n“${m.text}”${withIt ? `\n\n${withIt}` : ""}\n\n「지우기」와 달리 「지운 기억」에서도 되살릴 수 없어요.`;
      if (!await ask(first, "계속")) return;
      if (!await ask(`정말 영구 삭제할까요?\n${withIt ? `${withIt} ` : ""}모든 에이전트가 더 이상 쓰지 못하고 되돌릴 수 없어요.`, "영구 삭제")) return;
      if (ids.size) await eraseSources(ids, scope);
      else await deleteMemory(m);
      notice("삭제 요청을 접수했어요. 정리·백업 처리 상태는 설정의 삭제 처리 내역에서 확인해 주세요.");
      state.selected = null;
      await afterChange();
    } catch (e) { notice(fail(e)); } finally { trigger.disabled = false; }
  }

  // ---------------------------------------------------------------- expiry (detail panel)
  const DAY = 86400000;
  const later = (months, days = 0) => { const d = new Date(); d.setMonth(d.getMonth() + months); return new Date(d.getTime() + days * DAY); };
  const fmt = (v) => new Intl.DateTimeFormat(globalThis.ArkismI18n?.locale() || "ko-KR", { year: "numeric", month: "long", day: "numeric", hour: "numeric", minute: "2-digit" }).format(new Date(v));
  const dateValue = (d) => new Date(d.getTime() - d.getTimezoneOffset() * 60000).toISOString().slice(0, 10);
  async function setExpiry(m, at, box) {
    for (const b of box.querySelectorAll("button, input")) b.disabled = true;
    try {
      await request(`/v1/memories/${encodeURIComponent(m.id)}/expiry`, { method: "POST", body: JSON.stringify({ scope: recordScope(state.scope, m), expected_revision: m.revision, expires_at: at ? at.toISOString() : null }) });
      notice(at ? `${fmt(at)}까지만 써요.` : "만료일을 지웠어요. 계속 써요.");
      await afterChange();
    } catch (e) {
      notice(e.message === "revision_conflict" ? "그새 바뀐 기억이에요. 다시 선택해 주세요." : e.message === "access_denied" ? "이 계정은 만료일을 바꿀 수 없어요." : `만료일을 바꾸지 못했어요 (${globalThis.ArkismFailure.words(e)}).`);
      for (const b of box.querySelectorAll("button, input")) b.disabled = false;
    }
  }
  function expirySection(m) {
    const s = section("만료일", m.expires_at ? fmt(m.expires_at) : "없음");
    s.append(el("p", "meta", m.expires_at ? "이 시각이 지나면 불러오지도, 검색되지도 않아요." : "정해 두면 그 뒤로는 에이전트가 이 기억을 쓰지 않아요."));
    const box = el("div", "callout-actions expiry-picks");
    const pick = (label, at) => button(label, "small", null, () => setExpiry(m, at(), box));
    box.append(pick("1주", () => later(0, 7)), pick("1개월", () => later(1)), pick("3개월", () => later(3)));
    const date = el("input"); date.type = "date"; date.min = dateValue(new Date(Date.now() + DAY));
    date.setAttribute("aria-label", "만료 날짜");
    const byDate = button("날짜로 정하기", "small", null, () => {
      const at = date.value ? new Date(`${date.value}T00:00`) : null;
      if (!at || !(at > new Date())) { date.setCustomValidity("오늘 이후 날짜를 고르세요."); date.reportValidity(); return; }
      void setExpiry(m, at, box);
    });
    date.addEventListener("input", () => date.setCustomValidity(""));
    box.append(date, byDate);
    if (m.expires_at) box.append(button("만료일 지우기", "ghost small", null, () => setExpiry(m, null, box)));
    s.append(box);
    return s;
  }

  function memorySections(m) {
    const out = [];
    if (m.status === "active") out.push(expirySection(m));
    const danger = section("개인정보 지우기");
    danger.append(el("p", "meta", "이 기억과 근거가 된 원본 기록을 영구히 지워요. 같은 원본에서 나온 다른 기억도 함께 지워져요."));
    const erase = button("영구 삭제", "danger small", "trash", () => eraseMemory(m, erase));
    danger.append(erase);
    out.push(danger);
    return out;
  }

  // ---------------------------------------------------------------- erase by phrase (설정 › 데이터와 개인정보)
  // The server looks for the phrase in everything it keeps words in, one bounded part per answer, and erases what the
  // person picks of it (/v1/privacy/search and /erase). An older server has no such search: there the app looks through
  // the person's own memories and originals only, and says so.
  const wholeSearch = () => Boolean(state.caps?.privacy_search);
  const ERASE = 50; // records per request, so that one answer never takes long
  // Rows of the result, and the stores behind each. Kinds that go together on the server are one row.
  const KINDS = [
    ["기억과 원본 기록", ["memories", "memory_candidates", "sources", "memory_relations", "merge_proposals"]],
    ["올린 문서 기록", ["jobs"]],
    ["규칙", ["directives"]],
    ["주제 요약", ["topic_digests", "user_digests", "mental_models"]],
    ["정리된 관찰", ["observations"]],
    ["반성 교훈", ["reflections"]],
    ["위키", ["wiki_pages"]],
    ["대화 기록", ["usage_sessions", "session_archives"]],
    ["저장한 작업", ["work_checkpoints"]],
    ["에이전트 실행 기록", ["agent_runs", "tool_calls"]],
    ["자주 나온 이름", ["entities"]],
    ["검색 기록", ["retrieval_traces"]]
  ];
  // What this screen cannot erase, by where a person finds it.
  const ELSEWHERE = [
    ["스킬", ["skills", "skill_versions", "skill_trials", "sources"]],
    ["지식", ["knowledge_sources", "knowledge_documents", "knowledge_chunks", "knowledge_bindings"]],
    ["위키", ["wiki_pages", "wiki_links"]],
    ["이름 사이 관계", ["relations"]],
    ["에이전트 작업", ["crew", "crew_runs", "crew_versions", "crew_assists", "crew_meetings", "consultations", "agent_handoffs", "agent_tools", "prompts", "design_systems", "discord_bots", "session_messages"]],
    ["설정", ["space_configs", "providers", "webhooks", "connectors"]]
  ];
  const RECORDS = "처리 기록";
  const WHOLE = new Set(["sources", "jobs", "usage_sessions", "session_archives"]); // more goes than the place that says the words
  const EVERYWHERE = [...KINDS, ...ELSEWHERE];
  const rowOf = (store, rows) => rows.find(([, stores]) => stores.includes(store))?.[0] || RECORDS;

  // The search on screen survives a redrawn settings page: { owner, scope, phrase, phase, text, found, own, on, open }.
  // found: the server's answer, with the cursor it goes on from when it broke off or was stopped; own: what the app itself found on an
  // older server. on: the picked records; open: the rows that show their records, and how many.
  let job = null;
  let paint = () => {}; // draws job into the settings page on screen
  const current = (j) => job === j && j.owner === identity();
  const say = (j, text) => { j.text = text; if (job === j) paint(); };
  const ofOthers = (item) => Boolean(item.user_id) && item.user_id !== state.scope.user_id;
  const ofAll = (item) => !item.user_id;
  // An approved memory and its candidate have one id and are one thing to a person: both are erased, one is counted.
  const thing = (item) => JSON.stringify([item.user_id || "", item.agent_id || "", item.collection === "memory_candidates" ? "memories" : item.collection, item.id]);
  const grouped = (items, key) => {
    const groups = new Map();
    for (const item of items) { const k = key(item); if (!groups.has(k)) groups.set(k, []); groups.get(k).push(item); }
    return groups;
  };
  const counted = (items) => new Set(items.map(thing)).size;
  const picked = (j) => j.found.items.filter((item) => item.erasable && j.on.has(thing(item)));

  // One part of the search. A server in trouble is asked again before the search breaks off.
  async function searchPage(j) {
    for (let tries = 1; ; tries++) {
      try { return await request("/v1/privacy/search", { method: "POST", body: JSON.stringify({ scope: j.scope, q: j.phrase, ...(j.found.cursor ? { cursor: j.found.cursor } : {}) }) }); } catch (e) {
        if (tries === 3 || !globalThis.ArkismFailure.load(e).retry || !current(j)) throw e;
        await wait(tries * 1000);
        if (!current(j)) throw e;
      }
    }
  }
  async function searchServer(j) {
    const found = j.found ||= { items: [], denied: [], covers: "", erasing: 0, held: 0, unreadable: 0, cursor: "", stopped: "" };
    for (found.stopped = ""; ;) {
      let page;
      try { page = await searchPage(j); } catch (e) {
        if (!current(j)) return;
        if (!found.cursor) { j.found = null; throw e; }
        found.stopped = globalThis.ArkismFailure.words(e);
        break;
      }
      if (!current(j)) return;
      found.items.push(...page.items); found.denied.push(...page.denied);
      found.erasing += page.erasing; found.held += page.held; found.unreadable += page.unreadable; found.covers = page.covers;
      // Ticked from the start: what surely names the person and is not of other people. The rest is theirs to pick.
      for (const item of page.items) if (item.erasable && !item.partial && !ofOthers(item)) j.on.add(thing(item));
      if (page.next_cursor && page.next_cursor === found.cursor) throw new Error("bad_cursor");
      found.cursor = page.next_cursor || "";
      if (!found.cursor) break;
      say(j, `찾는 중… ${rowOf(page.store, EVERYWHERE)} 확인 중 · 지금까지 ${counted(found.items)}개`);
    }
    j.phase = "found";
    const n = counted(found.items);
    say(j, found.stopped ? `찾다가 멈췄어요 (${found.stopped}). 지금까지 ${n}개를 찾았고, 아직 찾아보지 않은 곳이 있어요.`
      : n ? `“${j.phrase}”가 들어간 기록 ${n}개를 찾았어요.` : `“${j.phrase}”가 들어간 기록을 찾지 못했어요.`);
  }
  async function searchOwn(j) {
    const [mem, src] = await Promise.all([scan("/v1/memories", { q: j.phrase, include_inactive: "true" }), scan("/v1/sources", { q: j.phrase })]);
    if (!current(j)) return;
    const ids = new Set(src.items.map((s) => s.id));
    for (const m of mem.items) for (const id of sourceIds(m)) ids.add(id);
    j.own = { memories: mem.items, ids }; j.phase = "found";
    say(j, !mem.items.length && !ids.size ? `“${j.phrase}”가 들어간 내 기억이나 원본 기록이 없어요.`
      : `“${j.phrase}”가 들어간 내 기억 ${mem.items.length}개와 원본 기록 ${ids.size}개를 찾았어요.${mem.more || src.more ? " 너무 많아 일부만 셌어요. 지운 뒤 다시 찾아보세요." : ""}`);
  }
  // before: the search that broke off and goes on.
  async function look(phrase, before = {}) {
    const j = job = { owner: identity(), scope: state.scope, phrase, found: null, own: null, on: new Set(), open: new Map(), ...before, phase: "search", text: "찾는 중…" };
    paint();
    try { await (wholeSearch() ? searchServer(j) : searchOwn(j)); } catch (e) {
      j.phase = "end";
      say(j, e.message === "access_denied" ? "이 계정은 개인정보를 찾아 지울 수 없어요." : "찾지 못했어요. 연결을 확인하고 다시 시도하세요.");
    } finally { if (j.phase === "search") Object.assign(j, { phase: "end", text: "" }); } // the space or the account changed meanwhile
  }

  // How many records the button erases, and what the question before it says.
  const amount = (j) => (j.found ? counted(picked(j)) : j.own.memories.length + j.own.ids.size);
  function question(j, preview) {
    const list = j.found ? picked(j) : [], others = counted(list.filter(ofOthers)), shared = counted(list.filter(ofAll));
    const lines = [`“${j.phrase}”가 들어간 기록 ${amount(j) - preview.left.size}개를 영구히 지울까요?`, ""];
    if (others) lines.push(`다른 사람의 기록 ${others}개도 들어 있어요.`);
    if (shared) lines.push(`모두가 함께 쓰는 기록 ${shared}개도 들어 있어요.`);
    if (!j.found) lines.push("기억은 바탕이 된 원본과 거기서 나온 다른 기억까지, 대화와 문서는 전체가 지워져요.");
    else if (list.some((item) => WHOLE.has(item.collection))) lines.push("대화와 문서는 전체가 지워져요.");
    // What rests on the same originals or was written from a picked memory goes too, also of kinds this screen has no
    // box for, and of everyone: a rule made from an own memory is shared.
    const chosen = new Set(list.map(thing)), along = preview.takes.filter((item) => !chosen.has(thing(item))), kinds = grouped(along, (item) => rowOf(item.collection, EVERYWHERE));
    if (kinds.size) lines.push(`함께 지워지는 기록: ${[...kinds].map(([label, items]) => `${label} (${counted(items)})`).join(" · ")}`);
    if (along.some(ofAll)) lines.push(`함께 지워지는 기록 가운데 ${counted(along.filter(ofAll))}개는 모두가 함께 쓰는 것이에요.`);
    return [...lines, ...reasons(preview.left, true)].join("\n").trim();
  }
  // Every picked record goes to the server, first only to ask what would go with it (dry), then to be erased.
  // Returns why something is left, a code for every record, and what else goes.
  async function send(j, dry) {
    const row = (item) => KINDS.findIndex(([, stores]) => stores.includes(item.collection));
    const level = (item) => JSON.stringify([item.user_id || "", item.agent_id || ""]);
    // Level by level and what goes together side by side: the server ends each such group with one deletion.
    const list = picked(j).sort((a, b) => level(a).localeCompare(level(b)) || row(a) - row(b)), left = new Map(), takes = [], run = crypto.randomUUID();
    for (let i = 0; i < list.length; i += ERASE) {
      if (list.length > ERASE) say(j, dry ? `함께 지워질 기록을 확인하는 중… ${i}/${list.length}` : `지우는 중… ${i}/${list.length}`);
      const items = list.slice(i, i + ERASE).map(({ collection, id, user_id, agent_id }) => ({ collection, id, user_id, agent_id }));
      const answer = await request("/v1/privacy/erase", { method: "POST", body: JSON.stringify({ scope: j.scope, q: j.phrase, items, ...(dry ? { dry_run: true } : {}) }) });
      for (const d of answer.deletions) rememberReceipt(d, levelOf(d), run);
      for (const f of answer.failed) left.set(thing(f), f.code);
      takes.push(...(answer.takes || []));
      if (!current(j)) throw new Error("changed"); // never go on in another space
    }
    return { left, takes };
  }
  async function eraseOwn(j) {
    const { ids, memories } = j.own, left = new Map();
    if (ids.size) await eraseSources(ids, j.scope);
    // A memory without a source record is not covered by the source erasure.
    for (const m of memories.filter((x) => !sourceIds(x).size)) await deleteMemory(m).catch((e) => left.set(m.id, e.message));
    return { left };
  }
  const WHY = { access_denied: "이 계정에 지울 권한이 없어요.", revision_conflict: "그새 바뀌었거나, 아직 쓰는 중이거나, 보존해야 하는 기록이에요.",
    legal_hold: "법적 보존 중인 기록이에요.", deletion_failed: "지우다가 멈춘 기록이에요. 서버 관리자에게 알려 주세요.", dependency_unavailable: "서버가 바빠요. 잠시 뒤 다시 시도하세요." };
  const reasons = (left, before = false) => [...grouped(left.values(), (code) => code)].map(([code, { length }]) => {
    const why = WHY[code] || `오류 (${code})`;
    return before ? `${length}개는 지울 수 없어요. ${why}` : `${length}개는 지우지 못했어요. ${why}`;
  });
  // Asks what would go, shows it and has the phrase typed again. Only a yes to all of it answers true.
  async function agreed(j) {
    const found = j.text;
    let preview = { left: new Map(), takes: [] };
    if (j.found) {
      j.phase = "check"; say(j, "함께 지워질 기록을 확인하는 중…");
      try { preview = await send(j, true); } catch (e) { say(j, `함께 지워질 기록을 확인하지 못해 아무것도 지우지 않았어요 (${globalThis.ArkismFailure.words(e)}).`); return false; } finally { j.phase = "found"; }
      say(j, found);
      if (amount(j) === preview.left.size) { say(j, reasons(preview.left, true).join("\n")); return false; }
    }
    if (!await ask(question(j, preview), "영구 삭제")) return false;
    const typed = await askText(`정말 지우려면 “${j.phrase}”를 그대로 입력하세요. 되돌릴 수 없어요.`, "", { okLabel: "영구 삭제" });
    if (typed === null) return false;
    if (typed.trim() !== j.phrase) { notice("입력한 말이 달라 지우지 않았어요."); return false; }
    return current(j);
  }
  async function erase(j) {
    if (!current(j) || j.phase !== "found" || !amount(j) || !await agreed(j)) return;
    j.phase = "erase"; say(j, "지우는 중…");
    try {
      const wanted = amount(j), { left } = await (j.found ? send(j, false) : eraseOwn(j)), done = wanted - left.size;
      const lines = reasons(left);
      if (done > 0) lines.unshift(`기록 ${done}개를 지웠어요. 정리와 백업 처리 상태는 삭제 처리 내역에서 확인해 주세요.`);
      if (j.found?.stopped) lines.push("아직 찾아보지 않은 곳이 있어요. 다시 찾아 주세요.");
      j.phase = "end"; say(j, lines.join("\n"));
      notice(left.size ? `기록 ${left.size}개는 지우지 못했어요.` : "개인정보를 지웠어요.");
      await afterChange().catch(() => {});
    } catch (e) { j.phase = "end"; say(j, [fail(e), "일부는 이미 지워졌을 수 있어요. 다시 찾아 확인해 주세요."].join("\n")); }
  }

  let serial = 0;
  const SHOWN = 50; // records a row shows at a time
  // The records of one row, each with the words around the phrase. marks: their boxes, by record.
  function records(j, label, of, marks, change) {
    const list = el("ul", "privacy-records"), shown = [...new Map(of.map((item) => [thing(item), item])).values()];
    for (const item of shown.slice(0, j.open.get(label))) {
      const line = el("li", ""), body = el(change ? "label" : "div", "");
      if (change) {
        const box = el("input"); box.type = "checkbox"; box.checked = j.on.has(thing(item));
        box.addEventListener("change", () => change([thing(item)], box.checked));
        marks.set(thing(item), box); body.append(box);
      }
      const words = el("span", "", item.passage || "내용을 여기서 보여 줄 수 없는 기록이에요."), kind = rowOf(item.collection, item.erasable ? KINDS : ELSEWHERE);
      if (item.passage) words.dataset.noI18n = "";
      body.append(words);
      if (kind !== label) body.append(el("small", "", kind));
      line.append(body); list.append(line);
    }
    return { list, more: shown.length > j.open.get(label) };
  }
  // One row: a box for all of it, how many there are, and the records behind 보기. Nothing is drawn again when the
  // choice changes, so the keyboard stays where it is.
  function rowView(j, label, of, change) {
    const things = [...new Set(of.map(thing))], marks = new Map(), n = things.length;
    const row = el("div", "privacy-row"), head = el(change ? "label" : "div", change ? "" : "off"), note = el("small", ""), rest = el("div", "privacy-more");
    const box = change ? el("input") : null;
    if (box) { box.type = "checkbox"; box.addEventListener("change", () => change(things, box.checked)); head.append(box); }
    const name = el("span", "", label); name.id = `privacy-row-${++serial}`;
    head.append(name, note);
    const refresh = () => {
      if (!box) { note.textContent = `${n}개 · 여기서 지울 수 없어요`; return; }
      const on = things.filter((t) => j.on.has(t)).length;
      box.checked = on === n; box.indeterminate = on > 0 && on < n;
      note.textContent = on > 0 && on < n ? `${n}개 중 ${on}개` : `${n}개`;
      for (const [t, mark] of marks) mark.checked = j.on.has(t);
    };
    const draw = () => {
      const open = j.open.has(label);
      view.textContent = open ? "접기" : "보기"; view.setAttribute("aria-expanded", String(open));
      marks.clear();
      if (!open) { rest.replaceChildren(); return; }
      const { list, more } = records(j, label, of, marks, change);
      list.setAttribute("aria-label", label);
      rest.replaceChildren(list, ...(more ? [button("더 보기", "ghost small", null, () => { const from = j.open.get(label); j.open.set(label, from + SHOWN); draw(); rest.querySelectorAll("li")[from]?.querySelector("input")?.focus(); })] : []));
    };
    const view = button("보기", "ghost small", null, () => { if (!j.open.delete(label)) j.open.set(label, SHOWN); draw(); });
    view.id = `${name.id}-view`; view.setAttribute("aria-labelledby", `${name.id} ${view.id}`);
    row.append(head, view); refresh(); draw();
    return { nodes: [row, rest], refresh };
  }
  // The rows of the server's answer; every record is in one of them. picks() is called when the choice changes.
  function rows(j, picks) {
    const list = el("div", "privacy-kinds"); list.setAttribute("role", "group"); list.setAttribute("aria-label", "지울 기록");
    const views = [], change = (things, on) => {
      for (const t of things) if (on) j.on.add(t); else j.on.delete(t);
      for (const view of views) view.refresh();
      picks();
    };
    // Records of other people, of everyone, and with the phrase only inside a longer word stand apart: they need a second look.
    const group = (item) => (!item.erasable ? rowOf(item.collection, ELSEWHERE) : item.partial ? "다른 낱말의 일부로 들어간 기록" : ofOthers(item) ? "다른 사람의 기록" : ofAll(item) ? "모두가 함께 쓰는 기록" : rowOf(item.collection, KINDS));
    const groups = grouped(j.found.items, (item) => JSON.stringify([item.erasable, group(item)]));
    const add = (label, erasable) => {
      const of = groups.get(JSON.stringify([erasable, label]));
      if (!of) return;
      const view = rowView(j, label, of, erasable ? change : null);
      views.push(view); list.append(...view.nodes);
    };
    for (const label of [...KINDS.map(([name]) => name), "모두가 함께 쓰는 기록", "다른 사람의 기록", "다른 낱말의 일부로 들어간 기록"]) add(label, true);
    for (const label of [...ELSEWHERE.map(([name]) => name), RECORDS]) add(label, false);
    for (const label of new Set(j.found.denied.map((store) => rowOf(store, EVERYWHERE)))) {
      const row = el("div", "privacy-row"), head = el("div", "off");
      head.append(el("span", "", label), el("small", "", "볼 권한이 없어 찾지 못했어요"));
      row.append(head); list.append(row);
    }
    return list;
  }
  function remarks(j) {
    const { covers, erasing, held, unreadable } = j.found;
    return [
      ...(/^[\x20-\x7e]{1,4}$/.test(j.phrase) ? ["짧은 영어 낱말이나 숫자는 따로 떨어져 있을 때만 찾아요. 긴 이름이나 전체 번호로도 찾아보세요."] : []),
      ...(erasing ? [`이미 지우고 있는 기록 ${erasing}개는 뺐어요.`] : []),
      ...(held ? [`법적 보존 중인 기록 ${held}개는 지울 수 없어요.`] : []),
      ...(unreadable ? [`열 수 없는 기록 ${unreadable}개는 안을 확인하지 못했어요.`] : []),
      ...(covers === "everyone" ? [] : ["다른 사람의 기록은 관리자만 찾을 수 있어요."]),
      "활동 기록에 남은 이유와 요청 내용, 첨부 파일 원본, 코드 구조, 계정과 접속 키, 서버 백업, 각 컴퓨터에 남은 대화 파일은 찾지 않아요."
    ].map((text) => el("p", "pg-hint", text));
  }
  function settingsGroup() {
    const g = el("section", "pg-group");
    g.append(el("h2", "", "개인정보 지우기"), el("p", "pg-hint", !state.caps || wholeSearch() ? "이름이나 메일 주소를 넣으면 그 말이 들어간 기록을 종류별로 찾아 보여 드려요. 지울 것을 고른 뒤에 지워요."
      : "이름이나 메일 주소를 넣으면 그 말이 들어간 내 기억과 원본 기록을 찾아 드려요. 규칙이나 대화 같은 다른 기록까지 찾으려면 서버를 업데이트하세요."));
    const form = el("form", "privacy-phrase");
    const label = el("label", "field wide", "지울 말 (이름·메일 주소 등)");
    const input = el("input"); input.type = "search"; input.maxLength = 256; input.required = true; input.placeholder = "예: 홍길동, name@example.com";
    if (job?.owner === identity()) input.value = job.phrase;
    label.append(input);
    const find = button("찾아보기", "", null, null); find.type = "submit";
    const status = el("p", "pg-hint privacy-status"); status.setAttribute("role", "status");
    const result = el("div", "privacy-result"), actions = el("div", "pg-actions");
    const stop = button("그만 찾기", "ghost", null, () => {
      if (job?.phase !== "search") return;
      // A new job, so that the answer still under way is not taken. What was found so far stays, like in a search that broke off.
      const { found, phrase } = job;
      job = !found?.cursor ? { ...job, phase: "end", text: "" } : { ...job, phase: "found", found: { ...found, stopped: "stopped" },
        text: `“${phrase}” 찾기를 멈췄어요. 지금까지 ${counted(found.items)}개를 찾았고, 아직 찾아보지 않은 곳이 있어요.` };
      paint();
      if (!further.hidden) further.focus();
    });
    const further = button("이어서 찾기", "", null, () => { if (job?.found?.stopped && current(job)) void look(job.phrase, job); });
    form.append(label, actions);
    actions.append(find, further, stop);
    g.append(form, status, result, deletionHistory());
    const auditResult = el("p", "pg-hint", "보관 기간이 지난 대화 원문의 조각이 서버에 남았는지 찾아봐요. 지우지는 않아요. 따로 만든 백업과 내려받은 파일은 확인하지 못해요.");
    const audit = el("details", "key-adv"); audit.append(el("summary", "", "자세히 · 남은 대화 원문 찾기"));
    g.append(audit);
    audit.append(button("남은 조각 찾아보기", "ghost small", null, async event => {
      const trigger = event.currentTarget; trigger.disabled = true;
      try {
        const result = await request(`/v1/session-archives/storage-audit?${query()}`);
        const n = result.orphan_candidates;
        auditResult.textContent = result.state === "checked_scope" ? (n ? `남은 조각이 ${n}개 있어요. 보관 기간이 지난 대화를 정리할 때 함께 지워져요.` : "남은 조각이 없어요. 따로 만든 백업과 내려받은 파일은 확인하지 못해요.")
          : result.state === "partial" ? `남은 조각이 ${n}개 이상 있어요. 보관 기간이 지난 대화를 정리할 때 함께 지워져요.` : "끝까지 찾아보지 못했어요. 남은 조각이 없다는 뜻은 아니에요. 잠시 뒤 다시 해 주세요.";
      } catch (e) { auditResult.textContent = `찾아보지 못했어요 (${globalThis.ArkismFailure.words(e)}). 남은 조각이 없다는 뜻은 아니에요.`; }
      finally { trigger.disabled = false; }
    }), auditResult);
    let drawn = null; // the search whose rows are on this page
    paint = () => {
      const j = job?.owner === identity() ? job : null, busy = ["search", "check", "erase"].includes(j?.phase);
      status.textContent = j?.text || ""; status.setAttribute("aria-busy", String(busy));
      find.disabled = busy; stop.hidden = j?.phase !== "search"; further.hidden = j?.phase !== "found" || !j.found?.stopped;
      const shown = j?.phase === "found" || j?.phase === "check" ? j : null;
      if (shown && shown === drawn) return; // the choice stays as it is while the server is asked what goes with it
      drawn = shown;
      if (!shown) { result.replaceChildren(); return; }
      const end = el("div", "pg-actions"), picks = () => {
        const go = button(`고른 ${amount(j)}개 영구 삭제`, "danger", "trash", () => erase(j));
        go.disabled = !amount(j); end.replaceChildren(go);
      };
      const some = j.found ? j.found.items.some((item) => item.erasable) : amount(j) > 0;
      if (some) picks();
      result.replaceChildren(...(j.found?.items.length || j.found?.denied.length ? [rows(j, picks)] : []), ...(some ? [end] : []), ...(j.found ? remarks(j) : []));
    };
    const refuse = (text) => { input.setCustomValidity(text); input.reportValidity(); };
    input.addEventListener("input", () => input.setCustomValidity(""));
    form.addEventListener("submit", (event) => {
      event.preventDefault();
      const phrase = input.value.trim();
      if (!phrase) input.reportValidity();
      else if (new TextEncoder().encode(phrase).length > 256) refuse("조금 짧게 입력하세요.");
      else if ([...phrase].length < 2) refuse("두 글자 이상 입력하세요.");
      else void look(phrase);
    });
    paint();
    return g;
  }

  return { memorySections, settingsGroup };
};
