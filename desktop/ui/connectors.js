// @ts-check
// 설정 › 서비스 연결: the space's connectors (GET /v1/connectors). The space's owner connects one through the provider's
// sign-in page (POST …/authorize opens it in the browser; the server keeps the grant), syncs it now, turns the schedule
// on or off and disconnects it. Tokens never reach this screen; it shows the state, the account and the last run only.
(function (root) {
  "use strict";
  const NAMES = { gdrive: "Google Drive", notion: "Notion", gmail: "Gmail" };
  const STATE = { connected: ["연결됨", "on"], not_connected: ["연결 안 됨", ""], needs_reauth: ["다시 연결 필요", "warn"], error: ["오류", "warn"] };
  const ERR = {
    connector_not_configured: "서버에 이 서비스의 앱이 설정되지 않았어요. 서버 관리자에게 알려 주세요.",
    connector_not_connected: "먼저 연결해 주세요.", connector_auth: "서비스가 권한을 거절했어요. 다시 연결해 주세요.",
    connector_rate_limited: "서비스가 잠시 쉬라고 했어요. 조금 뒤 다시 해 주세요.", connector_provider_error: "서비스에서 읽지 못했어요. 설정을 확인해 주세요.",
    access_denied: "이 공간의 주인만 연결을 바꿀 수 있어요.", invalid_request: "설정 값을 확인해 주세요.",
  };
  // Why the last run left a document out.
  const SKIP = {
    source_deleted: "여기서 지운 글이라 다시 가져오지 않았어요.", secret_detected: "키나 토큰처럼 보이는 값이 있어 저장하지 않았어요.",
    defense_blocked: "공간의 방어 규칙이 막았어요.", payload_too_large: "너무 크거나 글로 읽을 수 없어요.",
    connector_item_limit: "한 연결로 가져올 수 있는 2,000개가 찼어요.",
  };
  const errText = (code) => ERR[code] || `처리하지 못했어요 (${code}).`;
  // One line of what the last run did, for the card.
  function statsLine(s) {
    const st = s || {};
    const parts = [["가져옴", st.imported], ["고침", st.updated], ["지움", st.removed], ["건너뜀", st.skipped]].filter(([, n]) => n > 0).map(([k, n]) => `${k} ${n}`);
    return parts.length ? parts.join(" · ") : "바뀐 것 없음";
  }
  // Which buttons a card offers: connect when not connected (or the grant needs renewing), otherwise sync, schedule and disconnect.
  function actions(v) {
    if (!v.available) return [];
    if (v.state === "not_connected" || v.state === "needs_reauth") return ["connect"];
    return ["sync", "schedule", "disconnect"];
  }
  const lib = { statsLine, actions, NAMES, STATE };

  function create(ctx) {
    const { state, el, button, notice, request, render } = ctx;
    const S = { key: "", loaded: false, loading: false, err: "", items: [], scheduled: false, busy: "", signIn: "" };
    const scope = () => ({ workspace_id: state.scope?.workspace_id || "", project_id: state.scope?.project_id || "" });
    const scopeKey = () => JSON.stringify([state.server, scope()]);
    const raw = (n) => { n.setAttribute("data-no-i18n", ""); return n; };
    const redraw = () => { if (state.view === "settings" && state.settingsTab === "connect") render(false); };
    const path = (p, act = "") => `/v1/connectors/${encodeURIComponent(p)}${act ? `/${act}` : ""}`;
    const post = (p, act, extra = {}) => request(path(p, act), { method: "POST", body: JSON.stringify({ scope: scope(), ...extra }) });

    async function load() {
      if (S.loading) return;
      S.loading = true; S.key = scopeKey();
      try { const r = await request(`/v1/connectors?${new URLSearchParams(scope())}`); S.items = r.items || []; S.scheduled = !!r.scheduled; S.err = ""; }
      catch (e) { S.err = /HTTP 404|not_found/.test(e.message) ? "unsupported" : e.message; S.items = []; }
      finally { S.loading = false; S.loaded = true; redraw(); }
      if (S.items.some((v) => v.provider === S.signIn && v.state === "connected")) { S.signIn = ""; notice(""); }
    }
    // The sign-in ends in another window: show its result when the person comes back.
    window.addEventListener?.("focus", () => { if (S.signIn) void load(); });
    async function act(p, label, fn) {
      if (S.busy) return;
      S.busy = p; redraw();
      try { const r = await fn(); if (r) notice(r); } catch (e) { notice(errText(e.message)); } finally { S.busy = ""; }
      await load();
    }
    const connect = (v) => act(v.provider, "connect", async () => {
      const r = await post(v.provider, "authorize");
      window.open(r.authorization_url, "_blank", "noreferrer");
      S.signIn = v.provider;
      return `${NAMES[v.provider] || v.provider} 로그인 창을 열었어요. 허용한 뒤 여기로 돌아와 주세요.`;
    });
    const sync = (v) => act(v.provider, "sync", async () => {
      const r = await post(v.provider, "sync");
      return r.error ? errText(r.error) : `${NAMES[v.provider] || v.provider}: ${statsLine(r.stats)}${r.more ? " · 남은 것은 다음 실행에서 이어요" : ""}`;
    });
    const schedule = (v, on) => act(v.provider, "schedule", async () => {
      await request(path(v.provider), { method: "PATCH", body: JSON.stringify({ scope: scope(), enabled: on }) });
      return on ? "정해진 간격마다 동기화해요." : "자동 동기화를 껐어요.";
    });
    const disconnect = (v) => act(v.provider, "disconnect", async () => {
      if (!(await window.ask(`${NAMES[v.provider] || v.provider} 연결을 끊을까요? 가져온 문서는 남아요.`, "연결 끊기"))) return "";
      await post(v.provider, "disconnect", { remove_documents: false });
      return "연결을 끊었어요.";
    });

    function skippedList(v) {
      const box = el("details", "d-rules");
      box.append(el("summary", "", `건너뛴 문서 ${v.stats?.skipped || v.skipped.length}개`));
      for (const { locator, reason } of v.skipped) {
        const line = el("small"), title = locator === "untitled" ? el("span", "", "제목 없음") : raw(el("span", "", locator));
        line.append(title, " · ", el("span", "", SKIP[reason] || errText(reason)));
        box.append(line);
      }
      return box;
    }
    function card(kit, v) {
      const name = raw(el("strong", "", NAMES[v.provider] || v.provider));
      const [label, tone] = STATE[v.state] || [v.state, ""];
      const head = el("div", "pg-actions");
      head.append(name, el("span", `pill${tone ? ` ${tone}` : ""}`, v.available ? label : "서버 설정 필요"));
      const info = [];
      if (v.account) info.push(raw(el("small", "mono", v.account)));
      if (v.last_sync_at) info.push(el("small", "", `마지막 동기화 ${new Date(v.last_sync_at).toLocaleString()} · ${statsLine(v.stats)}`));
      if (v.last_error) info.push(el("small", "warn", errText(v.last_error)));
      if (v.pending_deletes) info.push(el("small", "", `지울 문서 ${v.pending_deletes}개는 다음 실행에서 지워요.`));
      if (v.skipped?.length) info.push(skippedList(v));
      const right = el("div", "pg-actions");
      for (const a of actions(v)) {
        if (a === "connect") right.append(button(v.state === "needs_reauth" ? "다시 연결" : "연결", "primary", null, () => void connect(v)));
        if (a === "sync") right.append(button("지금 동기화", "", null, () => void sync(v)));
        if (a === "schedule") right.append(kit.sw(!!v.enabled, "자동 동기화", (on) => void schedule(v, on)));
        if (a === "disconnect") right.append(button("연결 끊기", "ghost", null, () => void disconnect(v)));
      }
      for (const b of right.querySelectorAll("button")) b.disabled = !!S.busy;
      const c = el("div", "setting");
      const body = el("div");
      body.append(head, ...info);
      c.append(body, right);
      return c;
    }

    function tab(kit) {
      if (S.key && S.key !== scopeKey()) Object.assign(S, { loaded: false, items: [], err: "" });
      if (!S.loaded) void load();
      const g = kit.group("서비스 연결");
      if (!S.loaded || S.err === "unsupported" || (!S.err && !S.items.length)) return []; // part of 설정 › 연결: nothing to connect, nothing to show
      if (S.err) { g.append(el("p", "pg-hint warn", errText(S.err))); return [g]; }
      if (!S.scheduled) g.append(el("p", "pg-hint", "서버의 자동 동기화가 꺼져 있어요. '지금 동기화'로 직접 가져올 수 있어요."));
      g.append(...S.items.map((v) => card(kit, v)));
      return [g];
    }
    return { tab, reset() { S.loaded = false; S.key = ""; } };
  }
  const api = Object.assign(create, lib);
  root.ArkismConnectors = api;
  if (typeof window === "undefined" && typeof module !== "undefined" && module.exports) module.exports = api;
})(typeof window !== "undefined" ? window : globalThis);
