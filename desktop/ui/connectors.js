// @ts-check
// 설정 › 연결 › 서비스 연결: the space's connectors (GET /v1/connectors). The space's owner connects one through the provider's
// sign-in page (POST …/authorize opens it in the browser; the server keeps the grant), says what it reads and how often,
// syncs it now, turns the schedule on or off and disconnects it, with or without what it imported. Tokens never reach
// this screen; it shows the state, the account and the last run only.
(function (root) {
  "use strict";
  const NAMES = { gdrive: "Google Drive", notion: "Notion", gmail: "Gmail" };
  const STATE = { connected: ["연결됨", "on"], not_connected: ["연결 안 됨", ""], needs_reauth: ["다시 연결 필요", "warn"], error: ["오류", "warn"] };
  const ERR = {
    connector_not_configured: "서버에 이 서비스의 앱이 설정되지 않았어요. 서버 관리자에게 알려 주세요.",
    connector_not_connected: "먼저 연결해 주세요.", connector_auth: "서비스가 권한을 거절했어요. 다시 연결해 주세요.",
    connector_rate_limited: "서비스가 잠시 쉬라고 했어요. 조금 뒤 다시 해 주세요.", connector_provider_error: "서비스에서 읽지 못했어요. 설정을 확인해 주세요.",
    access_denied: "이 공간의 주인만 연결을 바꿀 수 있어요.", invalid_request: "설정 값을 확인해 주세요.",
    connector_running: "지금 동기화하고 있어요. 끝난 뒤 다시 해 주세요.", dependency_unavailable: "서버나 서비스에 닿지 못했어요. 조금 뒤 다시 해 주세요.",
    candidate_daily_limit: "오늘 만들 수 있는 후보 수가 찼어요. 남은 문서는 내일부터 이어서 가져올 수 있어요.",
    model_budget_exceeded: "오늘 쓸 수 있는 모델 호출을 다 썼어요. 남은 문서는 내일부터 이어서 가져올 수 있어요.",
    model_not_configured: "서버에 기억을 뽑을 모델이 없어요. 서버 설정에서 모델을 연결해 주세요.",
    extraction_disabled: "이 공간은 '자동으로 기억 뽑기'가 꺼져 있어요. 설정에서 켠 뒤 다시 해 주세요.",
  };
  // Why a document was left out. Any other reason passes by itself: a later run reads the document again.
  const SKIP = {
    source_deleted: "여기서 지운 글이라 다시 가져오지 않았어요.", secret_detected: "키나 토큰처럼 보이는 값이 있어 저장하지 않았어요.",
    defense_blocked: "공간의 방어 규칙이 막았어요.", payload_too_large: "너무 크거나 글로 읽을 수 없어요.",
    connector_item_limit: "한 연결로 가져올 수 있는 2,000개가 찼어요.", invalid_request: "저장할 수 없는 글이에요.",
    model_budget_exceeded: "긴 글이라 나눠서 읽어요. 나머지는 다음 실행에서 읽어요.",
  };
  const errText = (code) => ERR[code] || `처리하지 못했어요 (${globalThis.ArkismFailure.words(code)}).`;
  const skipText = (code) => SKIP[code] || `읽지 못했어요. 나중에 다시 읽어요 (${globalThis.ArkismFailure.words(code)}).`;
  const counts = (s) => [["가져옴", s?.imported], ["고침", s?.updated], ["지움", s?.removed], ["건너뜀", s?.skipped]].filter(([, n]) => n > 0).map(([k, n]) => `${k} ${n}`).join(" · ");
  // One line of what the last run did, for the card.
  const statsLine = (s) => counts(s) || "바뀐 것 없음";
  // A sync is at work. The worker syncs in short turns, and between two of them it is still going on.
  const working = (v, scheduled) => !!v.running || !!(scheduled && v.enabled && v.waiting > 0 && !v.last_error && Date.now() - Date.parse(v.last_sync_at) < 60000);
  // What a service imported and still remembers, whether or not it is connected.
  const imported = (v) => Math.max(v.items || 0, v.pending_deletes || 0);
  // Which buttons a card offers. Documents that stayed after a disconnect can still be deleted.
  function actions(v) {
    if (!v.available) return [];
    if (v.state === "not_connected") return imported(v) ? ["connect", "remove"] : ["connect"];
    return v.state === "needs_reauth" ? ["connect", "disconnect"] : ["sync", "disconnect"];
  }

  // ------------------------------------------------------------ what a service reads, and how often
  const listOf = (text) => globalThis.ArkismKeep.listOf(text);
  const EVERY = { 0: "꺼짐", 60: "1시간마다", 360: "6시간마다", 1440: "하루마다", 10080: "일주일마다" };
  const every = (n) => EVERY[n] || `${n}분마다`;
  const folderLink = (id) => `https://drive.google.com/drive/folders/${id}`;
  // A Drive folder's id: from its link, or typed alone ("" for a name or another link; no id is as short as a name).
  const folderId = (s) => (/\/folders\/([\w-]{1,128})(?=[/?#]|$)/.exec(s) || /[?&]id=([\w-]{1,128})(?=[&#]|$)/.exec(s) || /^([\w-]{15,128})$/.exec(s) || [])[1] || "";
  const lines = (text) => [...new Set(String(text || "").split(/[\s,]+/).filter(Boolean))];
  // The saved settings as the fields show them; every: minutes between two automatic syncs, 0 when they are off.
  const saved = (v) => ({ query: v.config?.query || "", labels: (v.config?.labels || []).join(", "), folders: (v.config?.folders || []).map(folderLink).join("\n"), every: v.enabled ? v.interval_minutes || 60 : 0 });
  // The settings a PATCH must carry to store the draft; {} when nothing changed. A filter goes whole: the server replaces it.
  function changes(v, draft) {
    const was = saved(v), d = { ...was, ...draft }, out = {};
    if (d.every !== was.every) Object.assign(out, d.every ? { enabled: true, interval_minutes: d.every } : { enabled: false });
    if (v.provider === "gmail" && (d.query !== was.query || d.labels !== was.labels)) out.config = { query: d.query.trim(), labels: listOf(d.labels) };
    if (v.provider === "gdrive" && d.folders !== was.folders) out.config = { folders: lines(d.folders).map(folderId) };
    return out;
  }
  // It can sync, so it can also do so by itself.
  const syncs = (v) => actions(v).includes("sync");
  // Gmail reads no message until the owner says which.
  const unfiltered = (v) => v.provider === "gmail" && !v.config?.query && !v.config?.labels?.length;
  // The field to fix first and why, as the server would refuse it; null when the draft can be stored. sync: one comes next.
  function refusal(v, draft, sync = false) {
    const { config: c, enabled } = changes(v, draft);
    if (v.provider === "gmail") {
      if (c ? !c.query && !c.labels.length : (sync || enabled) && unfiltered(v)) return ["query", "검색어나 라벨을 하나는 적어 주세요."];
      if (c && new TextEncoder().encode(c.query).length > 500) return ["query", "검색어가 너무 길어요. 줄여 주세요."];
      if (c && c.labels.length > 20) return ["labels", "라벨은 20개까지 적을 수 있어요."];
    }
    if (c?.folders?.includes("")) return ["folders", "Google Drive 폴더 링크를 한 줄에 하나씩 넣어 주세요. 폴더 이름으로는 찾지 못해요."];
    if (c?.folders?.length > 20) return ["folders", "폴더는 20개까지 넣을 수 있어요."];
    return null;
  }
  const lib = { statsLine, working, actions, folderId, changes, refusal, NAMES, STATE };

  function create(ctx) {
    const { state, el, button, notice, request } = ctx;
    // draft: settings typed and not saved, by provider; open: the settings a person opened or closed
    const S = { key: "", loaded: false, loading: false, stale: false, err: "", items: [], scheduled: false, busy: "", doing: "", signIn: "", page: null, started: "", timer: 0, draft: {}, open: {} };
    const scope = () => ({ workspace_id: state.scope?.workspace_id || "", project_id: state.scope?.project_id || "" });
    const scopeKey = () => JSON.stringify([state.server, state.token, scope()]);
    const raw = (n) => { n.setAttribute("data-no-i18n", ""); return n; };
    const nameOf = (v) => NAMES[v.provider] || v.provider;
    // This part of the page is drawn again by itself, so that a sync's progress leaves the forms above it alone.
    let kit = null, box = null, title = null, shape = "", cards = {};
    function redraw() {
      if (!box?.isConnected) return;
      const back = globalThis.ArkismKeep.view(box);
      draw();
      back();
      follow();
    }
    const path = (p, act = "") => `/v1/connectors/${encodeURIComponent(p)}${act ? `/${act}` : ""}`;
    const post = (p, act, extra = {}) => request(path(p, act), { method: "POST", body: JSON.stringify({ scope: scope(), ...extra }) });

    // again: another look at a sync that goes on, which keeps what is shown when the server does not answer
    async function load(again = false) {
      if (S.loading) return;
      const key = scopeKey();
      if (S.key !== key) Object.assign(S, { started: "", draft: {}, open: {} });
      S.loading = true; S.key = key;
      let moved = false;
      try { const r = await request(`/v1/connectors?${new URLSearchParams(scope())}`); S.items = r.items || []; S.scheduled = !!r.scheduled; S.err = ""; }
      catch (e) { moved = e.message === "api_context_changed"; if (!again) { S.err = /HTTP 404|not_found/.test(e.message) ? "unsupported" : e.message; S.items = []; } }
      finally { S.loading = false; }
      // the space or the sign-in changed meanwhile, so this answer is about something else
      if (moved || key !== scopeKey()) { S.loaded = false; return box?.isConnected ? load() : undefined; }
      if (S.stale) { S.stale = false; return load(); }
      S.loaded = true; redraw();
      if (S.items.some((v) => v.provider === S.signIn && v.state === "connected")) { S.signIn = ""; notice(""); }
      const done = S.items.find((v) => v.provider === S.started && !v.running);
      if (done) { S.started = ""; notice(outcome(done, done.last_error, done.waiting > 0)); }
      if (S.started) follow();
    }
    // A long sync goes on after its request. Look again until it is over: while the screen is open, and for the one
    // the person started also when it is not.
    function follow() {
      if (S.timer || !S.items.some((v) => working(v, S.scheduled))) return;
      S.timer = setTimeout(() => { S.timer = 0; if (!S.busy) void load(true); }, 3000);
    }
    const outcome = (v, err, more) => err ? errText(err) : `${nameOf(v)}: ${statsLine(v.stats)}${more ? " · 남은 것은 다음 실행에서 이어요" : ""}`;
    // The sign-in ends in another window: show its result when the person comes back.
    window.addEventListener?.("focus", () => { if (S.signIn) void load(); });
    async function act(p, label, fn) {
      if (S.busy) return;
      S.busy = p; S.doing = label; redraw();
      try { const r = await fn(); if (r) notice(r); } catch (e) { notice(errText(e.message)); } finally { S.busy = ""; }
      S.stale = S.loading; // a look that began before this action ended does not show it
      await load();
    }
    // Shows the field that has to be filled in or changed first; true when there is none.
    function ready(v, sync) {
      const [field, why] = refusal(v, S.draft[v.provider], sync) || [];
      if (!field) return true;
      S.open[v.provider] = true;
      if (cards[v.provider]) cards[v.provider].form.open = true;
      window.ArkismNeed(box?.querySelector(`[name="${v.provider}-${field}"]`), why);
      return false;
    }
    // Stores the draft; what was typed stays when the server refuses it.
    async function store(v) {
      const body = changes(v, S.draft[v.provider]);
      if (Object.keys(body).length) await request(path(v.provider), { method: "PATCH", body: JSON.stringify({ scope: scope(), ...body }) });
      delete S.draft[v.provider];
    }
    const save = (v) => ready(v, false) && act(v.provider, "save", async () => { await store(v); return "저장했어요."; });
    const connect = (v) => ready(v, false) && act(v.provider, "connect", async () => {
      await store(v);
      const r = await post(v.provider, "authorize");
      S.signIn = v.provider; S.page = { url: r.authorization_url, until: Date.now() + 9 * 60000 }; // the server takes it back within ten minutes
      openPage();
      return `${nameOf(v)} 로그인 창을 열었어요. 허용한 뒤 여기로 돌아와 주세요.`;
    });
    // A browser may refuse a window that opens only after the server's answer: the card then offers it again, right from the click.
    const openPage = () => window.open(S.page.url, "_blank", "noreferrer");
    const signing = (v) => S.signIn === v.provider && Date.now() < S.page.until;
    // Settings typed and not saved are stored first: a sync reads what the fields say.
    const sync = (v) => ready(v, true) && act(v.provider, "sync", async () => {
      await store(v);
      const r = await post(v.provider, "sync");
      if (!r.running) return outcome({ ...v, stats: r.stats }, r.error, r.more);
      S.started = v.provider;
      return "";
    });
    const disconnect = (v) => act(v.provider, "disconnect", async () => {
      const remove = imported(v) ? await window.askCheck(`${nameOf(v)} 연결을 끊을까요?\n가져온 문서와 거기서 나온 기억은 남아요.`, "가져온 문서와 기억도 지우기 (되돌릴 수 없어요)", "연결 끊기")
        : (await window.ask(`${nameOf(v)} 연결을 끊을까요?`, "연결 끊기")) ? false : null;
      return remove === null ? "" : end(v, remove);
    });
    const remove = (v) => act(v.provider, "remove", async () =>
      (await window.ask(`${nameOf(v)}에서 가져온 문서 ${imported(v)}개를 지울까요?\n거기서 나온 기억도 지우고, 되돌릴 수 없어요.`, "지우기")) ? end(v, true) : "");
    // The same request ends a connection and deletes what stayed of an ended one. A long removal goes on after the answer.
    async function end(v, remove_documents) {
      const r = await post(v.provider, "disconnect", { remove_documents });
      if (!remove_documents) return "연결을 끊었어요.";
      if (r.running) { S.started = v.provider; return "가져온 문서를 지우고 있어요."; }
      return r.pending_deletes ? `문서 ${r.pending_deletes}개는 아직 지우지 못했어요. 조금 뒤 다시 해 주세요.` : "가져온 문서를 지웠어요.";
    }

    function skippedList(v) {
      const box = el("details", "d-rules");
      box.dataset.keep = `connector-skipped-${v.provider}`;
      box.append(el("summary", "", `건너뛴 문서 ${v.stats?.skipped || v.skipped.length}개`));
      for (const { locator, reason } of v.skipped) {
        const line = el("small"), title = locator === "untitled" ? el("span", "", "제목 없음") : raw(el("span", "", locator));
        line.append(title, " · ", el("span", "", skipText(reason)));
        box.append(line);
      }
      return box;
    }
    // What the service reads and, once it is connected, how often by itself. What is typed waits in S.draft for 저장 or the next sync.
    function form(v) {
      const p = v.provider, d = { ...saved(v), ...S.draft[p] }, auto = S.scheduled && syncs(v);
      if (!v.available || (p === "notion" && !auto)) return el("div"); // nothing to set
      const f = el("details", "d-rules cn-set");
      f.dataset.keep = `connector-${p}`;
      f.open = S.open[p] ?? unfiltered(v);
      f.addEventListener("toggle", () => { S.open[p] = f.open; });
      const keep = button("저장", "primary", null, () => void save(v));
      f.refresh = () => { keep.disabled = !!S.busy || !Object.keys(changes(v, S.draft[p])).length; };
      const field = (label, key, node, hint, placeholder = "") => {
        node.setAttribute("name", `${p}-${key}`); node.value = String(d[key]);
        if (placeholder) node.placeholder = placeholder;
        node.addEventListener(key === "every" ? "change" : "input", () => {
          (S.draft[p] ||= saved(v))[key] = key === "every" ? Number(node.value) : node.value;
          f.refresh();
        });
        const l = el("label", "field", label), b = el("div", "cn-field");
        l.append(node); b.append(l);
        if (hint) b.append(el("p", "pg-hint", hint));
        return b;
      };
      const rows = [];
      if (p === "gmail") rows.push(field("검색어", "query", el("input"), "Gmail 검색창에 쓰는 말 그대로 적어요.", "from:team@example.com"),
        field("라벨", "labels", el("input"), "쉼표로 나눠요. 적은 라벨이 모두 붙은 메일만 가져와요.", "업무, 계약"));
      if (p === "gdrive") rows.push(field("폴더", "folders", el("textarea"), "폴더 링크를 한 줄에 하나씩 넣어요. 하위 폴더는 따로 넣어야 해요. 비우면 이 계정으로 볼 수 있는 문서를 모두 가져와요.", folderLink("…")));
      if (p === "notion") rows.push(el("p", "pg-hint", "가져올 페이지는 Notion에서 골라요. 페이지를 더 공유하면 다음 동기화 때 가져와요."));
      const foot = el("div", "cn-foot");
      if (auto) {
        const pick = el("select");
        for (const n of [...new Set([0, 15, 60, 360, 1440, 10080, saved(v).every])].sort((a, b) => a - b)) pick.append(Object.assign(el("option", "", every(n)), { value: String(n) }));
        foot.append(field("자동 동기화", "every", pick, ""));
      }
      foot.append(keep);
      f.append(el("summary", "", auto && v.enabled ? `동기화 설정 · ${every(v.interval_minutes)}` : "동기화 설정"), ...rows, foot);
      f.refresh();
      return f;
    }
    function top(v) {
      const name = raw(el("strong", "", nameOf(v)));
      const [label, tone] = STATE[v.state] || [v.state, ""];
      const head = el("div", "pg-actions");
      head.append(name, el("span", `pill${tone ? ` ${tone}` : ""}`, v.available ? label : "서버 설정 필요"));
      const info = [];
      if (v.account) info.push(raw(el("small", "mono", v.account)));
      // what still works on a service that is not connected deletes what it imported
      const ended = v.state === "not_connected", left = ended ? v.pending_deletes : v.waiting;
      const asked = S.busy === v.provider && S.doing === "sync", busy = asked || working(v, S.scheduled);
      if (busy) info.push(el("small", "", [ended ? "가져온 문서를 지우는 중" : "동기화하는 중", asked ? "" : counts(v.stats), left ? `남은 문서 ${left}개` : ""].filter(Boolean).join(" · ")));
      else if (v.last_sync_at) info.push(el("small", "", `마지막 동기화 ${new Date(v.last_sync_at).toLocaleString([], { dateStyle: "medium", timeStyle: "short" })} · ${statsLine(v.stats)}`));
      if (v.last_error && !busy) info.push(el("small", "warn", errText(v.last_error)));
      if (v.waiting && !busy) info.push(el("small", "", `남은 문서 ${v.waiting}개는 다음 실행에서 이어서 가져와요.`));
      if (v.pending_deletes && !ended) info.push(el("small", "", `지울 문서 ${v.pending_deletes}개는 다음 실행에서 지워요.`));
      if (ended && !busy && imported(v)) info.push(el("small", "", `가져온 문서 ${imported(v)}개가 남아 있어요.`));
      if (v.available && unfiltered(v)) info.push(el("small", "", "검색어나 라벨을 정해야 메일을 가져와요."));
      if (v.skipped?.length) info.push(skippedList(v));
      const right = el("div", "pg-actions"), syncNow = button("지금 동기화", "", null, () => void sync(v));
      for (const a of actions(v)) {
        if (a === "connect") right.append(signing(v) ? button("로그인 창 열기", "primary", null, openPage) : button(v.state === "needs_reauth" ? "다시 연결" : "연결하기", "primary", null, () => void connect(v)));
        if (a === "sync") right.append(syncNow);
        if (a === "disconnect") right.append(button("연결 끊기", "ghost", null, () => void disconnect(v)));
        if (a === "remove") right.append(button("가져온 문서 지우기", "ghost", null, () => void remove(v)));
      }
      for (const b of right.querySelectorAll("button")) b.disabled = !!S.busy || (busy && (ended || b === syncNow));
      const c = el("div", "setting");
      const body = el("div");
      body.append(head, ...info);
      c.append(body, right);
      return c;
    }

    // A card keeps its settings while the state above them changes: the field being typed in is never replaced.
    const mark = (v) => JSON.stringify([saved(v), syncs(v)]);
    function card(v) {
      const c = { wrap: el("div", "cn-service"), top: top(v), form: form(v), was: mark(v) };
      c.wrap.append(c.top, c.form);
      return c;
    }
    function draw() {
      const next = JSON.stringify([S.loaded, S.err, S.scheduled, S.items.map((v) => [v.provider, v.available])]);
      if (next === shape) {
        for (const v of S.items) {
          const c = cards[v.provider], fresh = top(v);
          c.top.replaceWith(fresh); c.top = fresh;
          if (c.was !== mark(v)) { const f = form(v); c.form.replaceWith(f); c.form = f; c.was = mark(v); }
          c.form.refresh?.();
        }
        return;
      }
      shape = next; cards = {};
      box.hidden = !S.loaded || S.err === "unsupported" || (!S.err && !S.items.length); // part of 설정 › 연결: nothing to connect, nothing to show
      const rows = [];
      if (S.err) rows.push(el("p", "pg-hint warn", errText(S.err)));
      else {
        if (!S.scheduled) rows.push(el("p", "pg-hint", "서버의 자동 동기화가 꺼져 있어요. '지금 동기화'로 직접 가져올 수 있어요."));
        for (const v of S.items) rows.push((cards[v.provider] = card(v)).wrap);
      }
      box.replaceChildren(title, ...rows);
    }
    function tab(parts) {
      if (S.key && S.key !== scopeKey()) Object.assign(S, { loaded: false, items: [], err: "", draft: {}, open: {} });
      if (!S.loaded) void load();
      kit = parts; box = kit.group("서비스 연결"); title = box.childNodes[0]; shape = "";
      draw();
      follow();
      return [box];
    }
    return { tab };
  }
  const api = Object.assign(create, lib);
  root.ArkismConnectors = api;
  if (typeof window === "undefined" && typeof module !== "undefined" && module.exports) module.exports = api;
})(typeof window !== "undefined" ? window : globalThis);
