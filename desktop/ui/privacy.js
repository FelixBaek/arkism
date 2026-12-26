// @ts-check
// 개인정보 지우기와 기억 만료일. app.js passes the shared helpers in once.
// Erasure goes through the server's privacy deletion saga (POST /v1/privacy/deletions,
// target_type "source_event"): the source records and everything derived from them
// (memories, candidates, traces) leave every list, search and recall at once, and the
// server finishes the purge in the background. A memory with no source is deleted directly.
window.ArkismPrivacy = (ctx) => {
  "use strict";
  const { state, el, button, request, query, notice, section, afterChange, recordScope = (own) => own } = ctx;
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
  // Keep only bodyless request ids, scoped to the current server and owner. No token is stored.
  const receiptKey = () => `arkism.privacyReceipts:${JSON.stringify([state.server, state.scope])}`;
  const receipts = () => { try { const rows = JSON.parse(localStorage.getItem(receiptKey()) || "[]"); return Array.isArray(rows) ? rows.filter(r => typeof r.id === "string" && /^[A-Za-z0-9_.:-]{1,256}$/.test(r.id) && Number.isFinite(Date.parse(r.at)) && Date.now() - Date.parse(r.at) < 7 * 86400000).slice(-32) : []; } catch (_) { return []; } };
  // A request is kept at the level its records had. One without a level is of the app's own scope.
  const levelOf = (at) => ({ user_id: at.user_id || "", agent_id: at.agent_id || "" });
  const receiptLevel = (r) => ([r.user_id, r.agent_id].every((id) => typeof id === "string") ? levelOf(r) : {});
  function rememberReceipt(job, level) {
    if (!job?.id) return;
    try { localStorage.setItem(receiptKey(), JSON.stringify([...receipts().filter(r => r.id !== job.id), { id: job.id, at: new Date().toISOString(), ...level }].slice(-32))); } catch (_) { /* status can still be read from the server */ }
  }
  function deletionHistory() {
    const box = el("details", "d-history"); box.append(el("summary", "", "삭제 처리 내역"));
    const content = el("div", ""); box.append(content);
    let loading = false;
    box.addEventListener("toggle", async () => {
      if (!box.open || loading) return;
      loading = true; const owner = identity(); content.replaceChildren(el("p", "meta", "서버 처리 기록을 확인하는 중…"));
      const nodes = [];
      for (const receipt of receipts().slice(-12).reverse()) {
        if (!box.open || owner !== identity()) break;
        const card = el("div", "quote");
        try {
          const job = await request(`/v1/privacy/deletions/${encodeURIComponent(receipt.id)}?${query(receiptLevel(receipt))}`);
          const status = window.ArkismMemoryManagement.deletionStatus(job);
          card.append(el("strong", "", status.label));
          for (const [label, done] of [["목록과 검색에서 빼기", status.accessRemoved], ["실행 기록 지우기", status.runtimePurged], ["여기서 나온 기억 지우기", status.derivedPurged], ["첨부 파일 지우기", status.artifactsPurged]]) card.append(el("p", "meta", `${label}: ${done ? "끝났어요" : "아직이에요"}`));
          card.append(el("p", "meta", `백업: ${status.backup}`), el("p", "meta", status.externalVerification));
        } catch (_) { card.append(el("p", "meta", "상태를 읽지 못했어요. 다 지워졌는지는 아직 알 수 없어요.")); }
        nodes.push(card);
      }
      if (owner === identity() && box.isConnected) content.replaceChildren(...(nodes.length ? nodes : [el("p", "meta", "이 앱에서 접수한 삭제 요청 기록이 없어요.")]));
      loading = false;
    });
    return box;
  }
  // Ask the server to erase these source records (and what came from them), 64 at a time, at the level they are kept at.
  async function eraseSources(ids, scope = state.scope) {
    const list = [...ids].sort((a, b) => String(a).localeCompare(String(b)));
    const done = [];
    for (let i = 0; i < list.length; i += BATCH) {
      const r = await request("/v1/privacy/deletions", { method: "POST", body: JSON.stringify({ scope, idempotency_key: idempotency(), target_type: "source_event", target_ids: list.slice(i, i + BATCH), reason: REASON }) });
      rememberReceipt(r, scope === state.scope ? {} : levelOf(scope));
      done.push(r);
    }
    return done;
  }
  async function deleteMemory(m) {
    await request(`/v1/memories/${encodeURIComponent(m.id)}`, { method: "DELETE", body: JSON.stringify({ scope: state.scope, expected_revision: m.revision }) });
  }

  // ---------------------------------------------------------------- one memory (detail panel)
  async function eraseMemory(m, trigger) {
    const ids = sourceIds(m);
    trigger.disabled = true;
    try {
      const siblings = new Set();
      for (const id of ids) {
        const r = await request(`/v1/sources/${encodeURIComponent(id)}/derived?${query({ collection: "memories", limit: 100 })}`).catch(() => null);
        for (const item of r?.items || []) if (item.id !== m.id) siblings.add(item.id);
      }
      const others = siblings.size;
      // What goes with it, said on both steps; the last button names the act (영구 삭제), never a plain 확인.
      const withIt = !ids.size ? "" : others ? `원본 대화 기록 ${ids.size}개와 같은 원본에서 나온 다른 기억 ${others}개도 함께 지워져요.` : `원본 대화 기록 ${ids.size}개도 함께 지워져요.`;
      const first = `이 기억을 영구 삭제할까요?\n\n“${m.text}”${withIt ? `\n\n${withIt}` : ""}\n\n「지우기」와 달리 「지운 기억」에서도 되살릴 수 없어요.`;
      if (!await ask(first, "계속")) return;
      if (!await ask(`정말 영구 삭제할까요?\n${withIt ? `${withIt} ` : ""}모든 에이전트가 더 이상 쓰지 못하고 되돌릴 수 없어요.`, "영구 삭제")) return;
      if (ids.size) await eraseSources(ids, recordScope(state.scope, m));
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
      await request(`/v1/memories/${encodeURIComponent(m.id)}/expiry`, { method: "POST", body: JSON.stringify({ scope: state.scope, expected_revision: m.revision, expires_at: at ? at.toISOString() : null }) });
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
    ["에이전트 작업", ["crew", "crew_runs", "crew_versions", "crew_assists", "crew_meetings", "consultations", "agent_handoffs", "agent_tools", "prompts", "design_systems", "discord_bots", "session_messages"]],
    ["설정", ["space_configs", "providers", "webhooks", "connectors"]]
  ];
  const RECORDS = "처리 기록";
  const WHOLE = new Set(["memories", "memory_candidates", "sources", "jobs", "usage_sessions", "session_archives"]); // more than the record goes
  const rowOf = (store, rows) => rows.find(([, stores]) => stores.includes(store))?.[0] || RECORDS;

  // The search on screen survives a redrawn settings page: { owner, scope, phrase, phase, text, found, own, off, others }.
  // found: the server's answer; own: what the app itself found on an older server.
  let job = null;
  let paint = () => {}; // draws job into the settings page on screen
  const current = (j) => job === j && j.owner === identity();
  const say = (j, text) => { j.text = text; if (job === j) paint(); };
  const ofOthers = (item) => Boolean(item.user_id) && item.user_id !== state.scope.user_id;
  // An approved memory and its candidate have one id and are one thing to a person: both are erased, one is counted.
  const thing = (item) => JSON.stringify([item.user_id || "", item.agent_id || "", item.collection === "memory_candidates" ? "memories" : item.collection, item.id]);
  const counted = (items) => new Set(items.map(thing)).size;
  const picked = (j) => j.found.items.filter((item) => item.erasable && !j.off.has(rowOf(item.collection, KINDS)) && (j.others || !ofOthers(item)));

  async function searchServer(j) {
    const found = { items: [], denied: [], covers: "", erasing: 0, unreadable: 0 };
    for (let cursor = ""; ;) {
      const page = await request("/v1/privacy/search", { method: "POST", body: JSON.stringify({ scope: j.scope, q: j.phrase, ...(cursor ? { cursor } : {}) }) });
      if (!current(j)) return;
      found.items.push(...page.items); found.denied.push(...page.denied);
      found.erasing += page.erasing; found.unreadable += page.unreadable; found.covers = page.covers;
      if (!page.next_cursor) break;
      if (page.next_cursor === cursor) throw new Error("bad_cursor");
      cursor = page.next_cursor;
      say(j, `찾는 중… ${rowOf(page.store, [...KINDS, ...ELSEWHERE])} 확인 중 · 지금까지 ${counted(found.items)}개`);
    }
    j.found = found; j.phase = "found";
    say(j, found.items.length ? `“${j.phrase}”가 들어간 기록 ${counted(found.items)}개를 찾았어요.` : `“${j.phrase}”가 들어간 기록을 찾지 못했어요.`);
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
  async function look(phrase) {
    const j = job = { owner: identity(), scope: state.scope, phrase, phase: "search", text: "찾는 중…", found: null, own: null, off: new Set(), others: true };
    paint();
    try { await (wholeSearch() ? searchServer(j) : searchOwn(j)); } catch (e) {
      j.phase = "end";
      say(j, e.message === "access_denied" ? "이 계정은 개인정보를 찾아 지울 수 없어요." : "찾지 못했어요. 연결을 확인하고 다시 시도하세요.");
    } finally { if (j.phase === "search") Object.assign(j, { phase: "end", text: "" }); } // the space or the account changed meanwhile
  }

  // How many records the button erases, and what the question before it says.
  const amount = (j) => (j.found ? counted(picked(j)) : j.own.memories.length + j.own.ids.size);
  function question(j) {
    const lines = [`“${j.phrase}”가 들어간 기록 ${amount(j)}개를 영구히 지울까요?`, ""];
    const list = j.found ? picked(j) : [], others = counted(list.filter(ofOthers));
    if (others) lines.push(`다른 사람의 기록 ${others}개도 들어 있어요.`);
    if (!j.found || list.some((item) => WHOLE.has(item.collection))) lines.push("기억은 바탕이 된 원본과 거기서 나온 다른 기억까지, 대화와 문서는 전체가 지워져요.");
    return lines.join("\n").trim();
  }
  // Both return why something is left: a code for every record.
  async function eraseFound(j) {
    const row = (item) => KINDS.findIndex(([, stores]) => stores.includes(item.collection));
    const level = (item) => JSON.stringify([item.user_id || "", item.agent_id || ""]);
    // Level by level and what goes together side by side: the server ends each such group with one deletion.
    const list = picked(j).sort((a, b) => level(a).localeCompare(level(b)) || row(a) - row(b)), left = new Map();
    for (let i = 0; i < list.length; i += ERASE) {
      if (list.length > ERASE) say(j, `지우는 중… ${i}/${list.length}`);
      const items = list.slice(i, i + ERASE).map(({ collection, id, user_id, agent_id }) => ({ collection, id, user_id, agent_id }));
      const answer = await request("/v1/privacy/erase", { method: "POST", body: JSON.stringify({ scope: j.scope, q: j.phrase, items }) });
      for (const d of answer.deletions) rememberReceipt(d, levelOf(d));
      for (const f of answer.failed) left.set(thing(f), f.code);
      if (!current(j)) throw new Error("changed"); // never go on in another space
    }
    return [...left.values()];
  }
  async function eraseOwn(j) {
    const { ids, memories } = j.own, left = [];
    if (ids.size) await eraseSources(ids, j.scope);
    // A memory without a source record is not covered by the source erasure.
    for (const m of memories.filter((x) => !sourceIds(x).size)) await deleteMemory(m).catch((e) => left.push(e.message));
    return left;
  }
  const WHY = { access_denied: "이 계정에 지울 권한이 없어요.", revision_conflict: "그새 바뀌었거나, 아직 쓰는 중이거나, 보존해야 하는 기록이에요." };
  async function erase(j) {
    if (!current(j) || !amount(j)) return;
    if (!await ask(question(j), "영구 삭제")) return;
    const typed = await askText(`정말 지우려면 “${j.phrase}”를 그대로 입력하세요. 되돌릴 수 없어요.`, "", { okLabel: "영구 삭제" });
    if (typed === null) return;
    if (typed.trim() !== j.phrase) { notice("입력한 말이 달라 지우지 않았어요."); return; }
    if (!current(j)) return;
    j.phase = "erase"; say(j, "지우는 중…");
    try {
      const wanted = amount(j), left = await (j.found ? eraseFound(j) : eraseOwn(j)), done = wanted - left.length;
      const lines = [...new Set(left)].map((code) => `${left.filter((x) => x === code).length}개는 지우지 못했어요. ${WHY[code] || `오류 (${code})`}`);
      if (done > 0) lines.unshift(`기록 ${done}개를 지웠어요. 정리와 백업 처리 상태는 삭제 처리 내역에서 확인해 주세요.`);
      j.phase = "end"; say(j, lines.join("\n"));
      notice(left.length ? `기록 ${left.length}개는 지우지 못했어요.` : "개인정보를 지웠어요.");
      await afterChange().catch(() => {});
    } catch (e) { j.phase = "end"; say(j, [fail(e), "일부는 이미 지워졌을 수 있어요. 다시 찾아 확인해 주세요."].join("\n")); }
  }

  // The rows of the server's answer. picks() is called when the choice changes.
  function rows(j, picks) {
    const list = el("div", "privacy-kinds"); list.setAttribute("role", "group"); list.setAttribute("aria-label", "지울 기록");
    const { items, denied } = j.found;
    const row = (label, note, on, change) => {
      const line = el("label", change ? "" : "off"), box = el("input"); box.type = "checkbox"; box.checked = on; box.disabled = !change;
      if (change) box.addEventListener("change", () => { change(box.checked); picks(); });
      line.append(box, el("span", "", label), el("small", "", note));
      list.append(line);
    };
    const count = (of) => counted(items.filter(of));
    for (const [label, stores] of KINDS) {
      const n = count((item) => item.erasable && stores.includes(item.collection));
      if (n) row(label, `${n}개`, !j.off.has(label), (on) => { if (on) j.off.delete(label); else j.off.add(label); });
    }
    const others = count((item) => item.erasable && ofOthers(item));
    if (others) row("다른 사람의 기록도 지우기", `${others}개`, j.others, (on) => { j.others = on; });
    for (const label of [...ELSEWHERE.map(([name]) => name), RECORDS]) {
      const n = count((item) => !item.erasable && rowOf(item.collection, ELSEWHERE) === label);
      if (n) row(label, `${n}개 · 여기서 지울 수 없어요`, false, null);
    }
    for (const label of new Set(denied.map((store) => rowOf(store, [...KINDS, ...ELSEWHERE])))) row(label, "볼 권한이 없어 찾지 못했어요", false, null);
    return list;
  }
  function remarks(j) {
    const { covers, erasing, unreadable } = j.found;
    return [
      ...(erasing ? [`이미 지우고 있는 기록 ${erasing}개는 뺐어요.`] : []),
      ...(unreadable ? [`열 수 없는 기록 ${unreadable}개는 안을 확인하지 못했어요.`] : []),
      ...(covers === "everyone" ? [] : ["다른 사람의 기록은 관리자만 찾을 수 있어요."]),
      "첨부 파일 원본, 코드 구조, 계정과 접속 키, 서버 백업, 각 컴퓨터에 남은 대화 파일은 찾지 않아요."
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
    const stop = button("그만 찾기", "ghost", null, () => { if (job?.phase === "search") { job = { ...job, phase: "end", text: "" }; paint(); } });
    form.append(label, actions);
    actions.append(find, stop);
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
    paint = () => {
      const j = job?.owner === identity() ? job : null, busy = j?.phase === "search" || j?.phase === "erase";
      status.textContent = j?.text || ""; status.setAttribute("aria-busy", String(busy));
      find.disabled = busy; stop.hidden = j?.phase !== "search";
      if (j?.phase !== "found") { result.replaceChildren(); return; }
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
