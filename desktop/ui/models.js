// @ts-check
// 설정 › 에이전트's provider parts. Providers, logged-in CLI accounts, quota, stored keys (last four
// only) and which models workflow AI nodes may use. Keys go to the server through Arkism's one-time handoff:
// the host runner (`arkism crew` providers watch) stores or tests them; nothing here keeps a key.
// "5h" → "5시간 한도", "week" → "주간 한도".
// "week-fable" → "주간 한도 · fable", "day-gemini-2.5-pro" → "일일 한도 · gemini-2.5-pro".
function windowName(w) {
  const [base, ...model] = String(w).split("-");
  const name = base === "week" ? "주간 한도" : base === "day" ? "일일 한도" : /^\d+h$/.test(base) ? `${Number.parseInt(base, 10)}시간 한도` : `${base} 한도`;
  return model.length ? `${name} · ${model.join("-")}` : name;
}
window.ArkismModels = (ctx) => {
  "use strict";
  const { state, el, icon, button, render, request, query, notice, agentLogo, ago } = ctx;

  const KNOWN = [
    ["anthropic", "Anthropic", "img:claude.svg", "https://console.anthropic.com/settings/keys"],
    ["openai", "OpenAI", "sym:a-codex", "https://platform.openai.com/api-keys"],
    ["google", "Google", "sym:a-gemini", "https://aistudio.google.com/apikey"],
    ["zai", "Z.ai", "sym:a-zcode", "https://z.ai/manage-apikey/apikey-list"]
  ];
  const known = (id) => KNOWN.find(([k]) => k === id);
  // Every suffix of a key's base URL host (api.deepseek.com → deepseek.com), for a brand mark of a hand-added provider.
  const hosts = (u) => { try { const h = new URL(u).hostname.split("."); return h.map((_, i) => h.slice(i).join(".")); } catch { return []; } };
  // The provider's LobeHub mark (brand.js) by id, name or key base URL; else the KNOWN logo; else the generic stack.
  const logo = (p, name = p.name) => {
    const m = [p.id, p.name, ...(p.keys || []).flatMap((k) => hosts(k.base_url))].map((n) => window.ArkismBrand?.mark(n)).find(Boolean);
    if (m) { const t = el("span", "agent-tile"); t.title = name; t.append(m); return t; }
    if (known(p.id)) return agentLogo(known(p.id)[2], name);
    const t = el("span", "agent-tile mono-logo"); t.append(icon(p.id === "xai" ? "x" : "stack")); return t;
  };
  const filters = {}; // 모델 찾기 text per provider
  let typing = null; // the provider whose filter had focus before a redraw

  const doc = () => state.data.providers || { providers: [], requests: [], disabled: [] };
  // A write's answer is newer than any providers read still out: publish() drops those reads, so a read that
  // started before a pick (opening the tab, a refresh poll) cannot land afterwards and put the old pick back.
  const loads = globalThis.ArkismKeep.latest();
  // POST answers (assist_model, role_model) leave out role_defaults: keep the ones the last read brought, or every role shows 아직 확인 안 됨.
  const publish = (next) => { loads.cancel(); const rd = state.data.providers?.role_defaults; if (next && !next.role_defaults && rd) next = { ...next, role_defaults: rd }; state.data.providers = next; return next; };
  let readFor = "", lost = null; // the server and space the report on screen came from; why the last read failed
  async function load() {
    const turn = loads.begin(), here = `${state.server}?${query()}`;
    let next, failed = null;
    try {
      next = (await request(`/v1/providers?${query()}`, { signal: turn.signal })).providers || null;
    } catch (e) {
      // only a missing route means an older server (the tab says so); a server that is away for a moment takes nothing off the screen
      failed = e;
      next = e?.status === 404 ? null : readFor === here ? state.data.providers : undefined;
    }
    if (turn.live()) { state.data.providers = next; lost = failed; readFor = here; }
    return state.data.providers;
  }
  // The list always shows the four known providers, so a key can be added before the first report.
  function providers() {
    const reported = doc().providers || [];
    const out = KNOWN.map(([id, name]) => reported.find((p) => p.id === id) || { id, name, kind: "api", accounts: [], keys: [], models: [] });
    return [...out, ...reported.filter((p) => !known(p.id))];
  }
  // Reported models plus the ones the owner added by hand (earlier 모델 추가, or a 직접 추가 provider's switch).
  const extraOf = (pid) => (doc().extra || []).filter((k) => k.startsWith(`${pid}/`)).map((k) => k.slice(pid.length + 1));
  // 직접 추가 providers (one per key: custom-…) can offer hundreds of models: only the ones the owner turned on count.
  const isCustom = (pid) => pid.startsWith("custom-");
  const customPid = (keyId) => `custom-${keyId.replace(/^key_/, "").slice(0, 12).toLowerCase()}`;
  const enabled = (pid, model) => !(doc().disabled || []).includes(`${pid}/${model}`) && (!isCustom(pid) || extraOf(pid).includes(model));
  const modelsOf = (p) => [...new Set([...(p.models || []), ...extraOf(p.id)])].filter((m) => !p.runs || p.runs(m));
  // Google's models run through two programs, and the screens show each as a provider of its own: Antigravity runs the
  // antigravity-* ones, on its own sign-in and never on a key; Gemini CLI or a key runs the rest.
  const AGY = "antigravity-";
  const bare = (m) => (m.startsWith(AGY) ? m.slice(AGY.length) : m); // the name people read
  function programs(p) {
    if (p.id !== "google") return [p];
    return ["gemini", "agy"].map((cli) => {
      const agy = cli === "agy", runs = (m) => m.startsWith(AGY) === agy, accounts = (p.accounts || []).filter((a) => (a.cli === "agy") === agy);
      return { ...p, cli, runs, accounts, kind: accounts.length ? "subscription" : "api", models: (p.models || []).filter(runs), ...(agy ? { name: "Antigravity", keys: [] } : {}) };
    });
  }
  const rowKey = (p) => (p.cli ? `${p.id}:${p.cli}` : p.id);
  // Signed in, and the company lets this computer use the models. Google keeps Gemini from some places (blocked: "region").
  const works = (a) => a.status === "connected" && !a.blocked;
  const REGION = "이 컴퓨터가 있는 지역에서는 Google이 Gemini를 막고 있어요.";
  const PERSONAL = "개인 Google 계정은 이제 Gemini CLI 대신 Antigravity에 로그인해요."; // where a person is sent to Gemini CLI's sign-in
  const refused = (p) => (p.accounts || []).some((a) => a.blocked === "region") && !usable(p);
  // Models workflow AI nodes may pick: every listed model that is on.
  const enabledModels = () => providers().flatMap((p) => modelsOf(p).filter((m) => enabled(p.id, m)));
  // The same, per provider ({name, models}), for pickers that show where a model comes from.
  // 설정 › 역할별 모델 and AI 도구 split a provider the way 설정 › 에이전트 lists it (its account row and its API row): one group
  // on the subscription (Max, Pro…) and one on the stored key (API), each saved with its billing (model-pick.js pickValue),
  // so the pick decides which one pays. Workflow pickers save a plain model name and keep enabledByProvider().
  const pickerGroups = () => enabledByProvider().flatMap(byBilling);
  function byBilling(g) {
    const p = providers().flatMap(programs).find((x) => rowKey(x) === rowKey(g));
    if (!p || !Object.values(AGENT_SOURCE).some(([pid]) => pid === p.id)) return [g]; // only an agent's CLI runs on a login or a key
    const sub = (p.accounts || []).some(works), api = (p.keys || []).length > 0;
    if (!sub && !api) return [g];
    const tiers = [...new Set((p.accounts || []).filter(works).map((a) => subscriptionLabel(a.plan)))];
    const subs = tiers.length > 1 ? tiers.filter((t) => t !== "구독") : tiers; // a known tier says it all
    return [...(sub ? [{ ...g, billing: "subscription", badges: subs }] : []), ...(api ? [{ ...g, billing: "api", badges: ["API"] }] : [])];
  }
  const enabledByProvider = () => providers().flatMap(programs).map((p) => ({ id: p.id, cli: p.cli, name: p.name || p.id, keys: p.keys, badges: viaBadges(p), usable: usable(p), why: refused(p) ? REGION : "", models: modelsOf(p).filter((m) => enabled(p.id, m)) })).filter((p) => p.models.length);
  // Signed in, a key stored, or added by hand: its models can run. model-pick.js keeps the others behind 「연결 안 된 모델도 보기」.
  const usable = (p) => !!(p.custom || isCustom(p.id) || (p.keys || []).length || (p.accounts || []).some(works));
  // 연결하러 가기 in a picker: 설정 › 에이전트, where a provider signs in or takes a key.
  const toAgents = () => window.dispatchEvent(new CustomEvent("arkism:open-settings", { detail: { tab: "agents" } }));

  const ERR = {
    access_denied: "이 계정은 모델·키 설정을 바꿀 수 없어요.",
    invalid_request: "서버가 받지 않는 값이 있어요. 적은 내용을 다시 확인해 주세요.",
    secret_detected: "이름이나 주소에 키처럼 보이는 값이 있어요."
  };
  const errText = (e) => ERR[e.message] || `처리하지 못했어요 (${globalThis.ArkismFailure.words(e)}).`;
  // Why the runner could not do it: its own sentence, or the words for a code (a program update, a model's run).
  const why = (q) => !q.error ? "알 수 없음" : /^[a-z][a-z_]*$/.test(q.error) ? globalThis.ArkismFailure.words(q.error) : q.error;
  // An endpoint saved without a key has no last four characters; its extra headers show by name only.
  const masked = (k) => [k.last4 ? `••••${k.last4}` : "키 없음", k.header_names?.length ? `헤더 ${k.header_names.join(", ")}` : ""].filter(Boolean).join(" · ");

  async function switchModel(pid, model, on, extra = {}) {
    try {
      publish((await request("/v1/providers/models", { method: "POST", body: JSON.stringify({ scope: state.scope, provider: pid, model, enabled: on, ...extra }) })).providers);
      render(false);
    } catch (e) { notice(errText(e)); }
  }
  // 연결 시험: 서버 sends one short prompt to the model through its CLI and reports how long it took.
  const lastTest = (pid, model) => (doc().requests || []).findLast((q) => q.kind === "model_test" && q.provider === pid && q.model === model);
  async function testModel(pid, model, btn) {
    if (btn) btn.disabled = true;
    try {
      const rec = await request("/v1/providers/test", { method: "POST", body: JSON.stringify({ scope: state.scope, provider: pid, model }) });
      publish(rec.providers);
      render(false);
      model = bare(model);
      notice(`${model}에 시험 문장을 보냈어요. 길면 1분쯤 걸려요.`);
      const q = await waitFor(last(rec).id, 120000);
      if (!q) notice(state.mode === "local" ? "아직 답이 없어요. 잠시 뒤 다시 확인해 주세요." : "서버 실행기가 아직 답하지 않았어요. 잠시 뒤 다시 확인해 주세요.");
      else notice(q.status === "done" ? `${model} 연결 정상 · ${q.note || "응답 받음"}` : `${model} 시험 실패: ${why(q)}`);
    } catch (e) { notice(errText(e)); } finally { if (btn) btn.disabled = false; }
  }
  function testTag(pid, model) {
    const q = lastTest(pid, model);
    if (!q) return null;
    if (q.status === "pending") return el("span", "tag", "시험 중");
    return el("span", `tag ${q.status === "done" ? "ok" : "warn"}`, q.status === "done" ? (q.note || "정상") : "시험 실패");
  }
  // 계정 추가: on this PC the app opens the CLI's own sign-in (agent_login: a terminal window that opens the browser)
  // and waits for it; on a server the login happens there, so the window shows the command to run.
  const LOGIN = { codex: "codex login", claude: "claude auth login", gemini: "gemini  →  로그인 선택",
    grok: "grok  →  /login", agy: "agy login", copilot: "arkism oauth login copilot", nous: "arkism oauth login nous",
    xai: "arkism oauth login xai", cursor: "cursor-agent login" };
  // Account logins (not an agent CLI): signing out is a command too, and the provider's terms may forbid other apps.
  const LOGOUT = { copilot: "arkism oauth logout copilot", nous: "arkism oauth logout nous", xai: "arkism oauth logout xai", cursor: "cursor-agent logout" };
  const APP_LOGIN = ["claude", "codex", "gemini"]; // agent_login.rs knows these
  const ANOTHER = ["claude", "codex"]; // CLIs whose second account lives in its own folder (subscription accounts)
  const LOGIN_ERR = { login_timeout: "10분 안에 로그인이 끝나지 않았어요. 다시 눌러 주세요.", login_terminal_missing: "로그인 창을 열지 못했어요. 터미널에서 아래 명령을 실행해 주세요.",
    account_register_failed: "로그인은 됐지만 계정을 넣지 못했어요. 다시 눌러 주세요." };
  const canAppLogin = (cli) => state.mode === "local" && !!window.__TAURI__?.core && APP_LOGIN.includes(cli);
  // On a server nobody sits in front of a browser: agy then prints an address and waits for the code from it.
  const loginCommand = (cli) => (cli === "agy" && state.mode !== "local" ? `${LOGIN.agy} --no-browser` : LOGIN[cli] || `${cli} login`);
  function openAccountHelp(p) {
    const clis = [...new Set([...(p.accounts || []).map((a) => a.cli), { openai: "codex", anthropic: "claude", google: "agy" }[p.id]].filter(Boolean))];
    const local = state.mode === "local";
    const dlg = el("dialog", "crew-dialog");
    const form = el("form");
    form.method = "dialog";
    const head = el("div", "dialog-head");
    const t = el("div", "");
    t.append(el("h2", "", `${p.name} 계정 추가`), el("p", "", !local ? "구독 로그인은 서버에서 한 번 해 두면 돼요. 로그인하면 1분 안에 여기 보여요."
      : clis.length && !clis.some(canAppLogin) ? "터미널에서 아래 명령으로 로그인하세요. 로그인한 뒤 새로고침을 누르면 여기 보여요." // Antigravity: only its own program can look at its sign-in
        : "로그인 버튼을 누르면 로그인 창이 열려요. 브라우저에서 로그인을 마치면 여기 바로 보여요."));
    const close = el("button", "icon-btn plain");
    close.value = "cancel";
    close.setAttribute("aria-label", "닫기");
    close.append(icon("x"));
    head.append(t, close);
    const body = el("div", "dialog-body");
    if (!clis.length) body.append(el("p", "", `${p.name}는 API 키로 연결해요. 아래 '키 넣기'에서 키를 넣으면 바로 써요.`));
    const status = el("div", "key-result");
    status.hidden = true;
    const say = (ok, title, sub, cmd) => {
      status.hidden = false;
      status.className = `key-result ${ok ? "ok" : ok === false ? "bad" : ""}`;
      const tx = el("div");
      tx.append(el("strong", "", title));
      if (sub) tx.append(el("small", "", sub));
      if (cmd) tx.append(el("code", "", cmd));
      status.replaceChildren(icon(ok ? "check-circle" : ok === false ? "warning-circle" : "arrows-clockwise"), tx);
    };
    const logins = [];
    async function login(c, another, btn) {
      const name = CLI_NAMES[c] || c;
      logins.forEach((b) => { b.disabled = true; });
      say(null, "로그인 창을 열었어요", "브라우저에서 로그인을 마치면 여기서 바로 알려 줘요. 창을 닫지 마세요.");
      const n = (p.accounts || []).filter((a) => a.cli === c).length;
      try {
        await window.__TAURI__.core.invoke("agent_login", { cli: c, another, label: another ? `${name} ${n + 1}` : null });
        await load();
        render(false);
        say(true, `${name}에 로그인했어요`, "이제 이 계정으로 AI를 쓸 수 있어요.");
        btn.textContent = "로그인됨";
        notice(`${name}에 로그인했어요.`);
      } catch (e) {
        const code = String(e?.message || e);
        say(false, LOGIN_ERR[code] || "로그인하지 못했어요. 다시 눌러 주세요.", "", code === "login_terminal_missing" ? LOGIN[c] : "");
        logins.forEach((b) => { b.disabled = false; });
      }
    }
    for (const c of clis) {
      const row = el("div", "login-row");
      const name = CLI_NAMES[c] || c;
      if (canAppLogin(c)) {
        const signed = (p.accounts || []).some((a) => a.cli === c && a.status === "connected");
        const info = el("div", "");
        info.append(el("strong", "", name), el("small", "dim", signed ? "로그인돼 있어요" : "아직 로그인 안 됨"));
        row.append(info);
        const another = signed && ANOTHER.includes(c);
        if (!signed || another) {
          const b = button(another ? "다른 계정으로 로그인" : "로그인", another ? "" : "primary", null, () => void login(c, another, b));
          b.type = "button";
          logins.push(b);
          row.append(b);
        }
      } else row.append(el("strong", "", /CLI$/.test(name) || LOGOUT[c] ? name : `${name} CLI`), el("code", "", loginCommand(c)));
      body.append(row);
      if (LOGOUT[c] && (p.accounts || []).some((a) => a.cli === c && a.status !== "missing")) {
        const out = el("div", "login-row");
        out.append(el("small", "dim", "로그아웃"), el("code", "", LOGOUT[c]));
        body.append(out);
      }
    }
    if (clis.includes("gemini")) body.append(el("p", "pg-hint", PERSONAL));
    if (clis.some((c) => LOGOUT[c])) body.append(el("p", "pg-hint", "로그인하기 전에는 아무것도 켜지지 않아요. 회사 약관이 다른 프로그램에서 쓰는 것을 막을 수 있으니 먼저 확인해 주세요."));
    body.append(status);
    const keyed = p.cli !== "agy"; // Antigravity runs on its own sign-in only
    if (!local && keyed) body.append(el("p", "pg-hint", "여러 계정을 번갈아 쓰려면 계정마다 따로 로그인한 홈 폴더를 쓰세요. API로 쓰려면 '키 넣기'를 눌러요."));
    const foot = el("div", "dialog-foot");
    const key = button("키 넣기", clis.length ? "ghost" : "primary", null, () => { dlg.close(); openKeyDialog(p); });
    key.type = "button";
    key.title = "구독 대신 API 키로 연결해요";
    const ok = button("닫기", clis.length && !logins.length ? "primary" : "");
    ok.type = "submit";
    foot.append(...(keyed ? [key] : []), el("span", "grow"), ok);
    form.append(head, body, foot);
    dlg.append(form);
    dlg.addEventListener("close", () => dlg.remove());
    document.body.append(dlg);
    dlg.showModal();
  }
  async function removeKey(pid, key) {
    if (!await ask(`'${key.name}' 키(끝 ${key.last4})를 서버에서 지울까요?`)) return;
    try {
      const r = await request("/v1/providers/keys/remove", { method: "POST", body: JSON.stringify({ scope: state.scope, provider: pid, key_id: key.id }) });
      publish(r.providers);
      notice("지우기를 요청했어요. 서버에서 지우면 목록에서 빠져요.");
      render(false);
      const done = await waitFor(last(r).id);
      if (done?.status === "failed") notice(`지우지 못했어요: ${why(done)}`);
    } catch (e) { notice(errText(e)); }
  }
  const last = (rec) => rec.providers.requests[rec.providers.requests.length - 1];
  // The runner checks every few seconds; wait for it to settle a request.
  async function waitFor(id, ms = 30000) {
    const until = Date.now() + ms;
    while (Date.now() < until) {
      await new Promise((r) => setTimeout(r, 1500));
      const d = await load().catch(() => null);
      const q = d?.requests?.find((x) => x.id === id);
      if (q && q.status !== "pending") { render(false); return q; }
    }
    return null;
  }

  // ---------------------------------------------------------------- the tab
  function quotaCard(title, q) {
    const card = el("div", "quota");
    const used = q.left_pct == null ? null : 100 - q.left_pct;
    const top = el("div", "quota-top");
    top.append(el("span", "", title), el("strong", "", used == null ? "—" : `${used}%`));
    const bar = el("div", "quota-bar");
    const fill = el("i");
    fill.style.width = `${used ?? 0}%`;
    bar.append(fill);
    card.append(top, bar, el("small", "", q.resets_at ? `${new Date(q.resets_at).toLocaleString(globalThis.ArkismI18n?.locale() || "ko-KR", { month: "long", day: "numeric", hour: "2-digit", minute: "2-digit" })} 초기화` : "초기화 시각 모름"));
    return card;
  }
  function statusTag(status) {
    const [cls, text] = { connected: ["ok", "연결됨"], expired: ["warn", "다시 인증"], missing: ["warn", "로그인 필요"] }[status] || ["", status];
    const t = el("span", `tag mp-status ${cls}`);
    t.append(el("i", `mp-dot ${cls}`), text);
    return t;
  }
  // 07b: one head per logged-in CLI (name, status, refresh, 계정 추가) over a grey card with its limits,
  // then keys (API providers, or any provider holding one), then the model list.
  const CLI_NAMES = { claude: "Claude Code", codex: "Codex", glm: "ZCode", gemini: "Gemini CLI", grok: "Grok", agy: "Antigravity",
    copilot: "GitHub Copilot", nous: "Nous Portal", xai: "xAI", cursor: "Cursor CLI" };
  // 연필: the owner's own names for accounts and models; an empty answer goes back to the default name.
  const labelOf = (kind, pid, id) => doc().labels?.[`${kind}:${pid}/${id}`] || "";
  const modelName = (pid, m) => labelOf("model", pid, m) || bare(m);
  async function rename(kind, pid, id, current) {
    const name = await askText(kind === "account" ? "이 계정을 뭐라고 부를까요? (비우면 기본 이름)" : "이 모델을 뭐라고 부를까요? (비우면 모델 이름 그대로)", current);
    if (name === null) return;
    try {
      const rec = await request("/v1/providers/labels", { method: "POST", body: JSON.stringify({ scope: state.scope, provider: pid, kind, id, label: name.trim() }) });
      publish(rec.providers);
      render(false);
    } catch (e) { notice(errText(e)); }
  }
  function pencil(kind, pid, id, current, what) {
    const b = button("", "icon-btn plain", "pencil-simple", () => rename(kind, pid, id, current));
    b.title = "이름 고치기";
    b.setAttribute("aria-label", `${what} 이름 고치기`);
    return b;
  }
  // 새로 고침: 도는 동안 아이콘을 돌리고 다시 누르지 못하게 한다.
  // 내장 Arkism이면 버튼이 한도를 그 자리에서 새로 확인하고, 서버면 서버가 1분마다 올린 최신 보고를 다시 읽는다.
  // 새로고침: every provider's model list and the limits, read again past their caches. On this PC the host does it
  // now; on a server the runner gets a models_refresh request and the list comes back with its next report.
  async function reload(b) {
    b.disabled = true;
    b.classList.add("busy");
    try {
      if (state.mode === "local") await window.__TAURI__?.core?.invoke("providers_refresh").catch(() => notice("한도와 모델 목록을 새로 받지 못했어요. 마지막 결과를 보여 줘요."));
      else {
        const rec = await request("/v1/providers/models_refresh", { method: "POST", body: JSON.stringify({ scope: state.scope }) }).catch((e) => e.message === "revision_conflict" ? null : Promise.reject(e));
        // A conflict usually means one already waits: follow it. It is also sent for a full request list or a write clash,
        // when nothing was queued, so only a still-pending refresh is followed; an older finished one would mislead.
        const id = rec?.providers ? last(rec).id : (await load())?.requests?.findLast((x) => x.kind === "models_refresh" && x.status === "pending")?.id;
        if (!id) notice("서버가 새로고침 요청을 받지 않았어요. 잠시 뒤 다시 눌러 주세요.");
        const q = id ? await waitFor(id, 60000) : null;
        if (q?.status === "failed" || q?.status === "expired") notice(`모델 목록을 새로 받지 못했어요: ${why(q)}`);
        else if (id && !q) notice("서버 실행기가 아직 답하지 않았어요. 잠시 뒤 다시 눌러 주세요."); // server mode only (this PC refreshes directly)
      }
      await load();
    } catch (e) { notice(errText(e)); } finally { render(false); }
  }
  async function renameTo(kind, pid, id, name) {
    try {
      const rec = await request("/v1/providers/labels", { method: "POST", body: JSON.stringify({ scope: state.scope, provider: pid, kind, id, label: name.trim() }) });
      publish(rec.providers);
      notice("이름을 저장했어요.");
      render(false);
    } catch (e) { notice(errText(e)); }
  }
  const actionsRow = (...buttons) => { const r = el("div", "v4-side-actions"); r.append(...buttons); return r; };
  const card = (title, hint) => {
    const c = el("section", "mp-card");
    c.append(el("h3", "", title));
    if (hint) c.append(el("p", "mp-card-hint", hint));
    return c;
  };
  // CLI 버전 (cli_info) and 업데이트: POST /v1/providers/cli_update queues it; the host runner updates Claude Code / Codex.
  const UPDATABLE = { anthropic: "claude", openai: "codex" };
  const VIA = { npm: "npm", brew: "Homebrew", self: "자체 업데이트" };
  const requestId = () => [...crypto.getRandomValues(new Uint8Array(16))].map((b) => b.toString(16).padStart(2, "0")).join("");
  const UPDATE_WAIT = 120000; // an update nobody answers for this long no longer counts as running: the button comes back
  const waits = new Map(); // update request → its wait is still on
  const queued = (cli) => (doc().requests || []).findLast((q) => q.kind === "cli_update" && q.cli === cli && q.status === "pending");
  function updating(cli) {
    const q = queued(cli);
    if (!q || !(waits.get(q.id) ?? Date.now() - new Date(q.requested_at).getTime() < UPDATE_WAIT)) return false;
    void followUpdate(q); // also after a reload, or when it was asked for in another window
    return true;
  }
  async function followUpdate(q) {
    if (waits.get(q.id)) return;
    waits.set(q.id, true);
    const done = await waitFor(q.id, UPDATE_WAIT);
    waits.set(q.id, false);
    if (done?.status === "done") notice(`${CLI_NAMES[q.cli] || q.cli}를 업데이트했어요.`);
    else if (done?.status === "failed") notice(`업데이트하지 못했어요: ${why(done)}`);
    else notice(state.mode === "local" ? "아직 답이 없어요. 잠시 뒤 다시 확인해 주세요." : "서버 실행기가 아직 답하지 않았어요. 잠시 뒤 다시 눌러 주세요.");
    render(false);
  }
  async function updateCLI(p, a, btn) {
    btn.disabled = true;
    try {
      const r = await request("/v1/providers/cli_update", { method: "POST", body: JSON.stringify({ scope: state.scope, provider: p.id, cli: a.cli,
        request_id: requestId(), expected_version: a.cli_info.version, expected_via: a.cli_info.via }) }).catch(async (e) => {
        if (e.message !== "revision_conflict") throw e;
        await load();
        if (!queued(a.cli)) { render(false); throw e; } // else the earlier request still waits for the runner: go on with that one
      });
      if (r?.providers) publish(r.providers);
      const name = CLI_NAMES[a.cli] || a.cli;
      notice(state.mode === "local" ? `${name} 업데이트를 요청했어요. 이 PC에서 설치하면 버전이 바뀌어요.` : `${name} 업데이트를 요청했어요. 서버에서 설치하면 버전이 바뀌어요.`);
      const q = queued(a.cli);
      const wait = q && followUpdate(q);
      render(false);
      await wait;
    } catch (e) { notice(e.message === "revision_conflict" ? "버전이 바뀌었거나 이미 업데이트 중이에요. 새로고침해 주세요." : errText(e)); btn.disabled = false; }
  }
  function cliLine(p, a) {
    const info = a.cli_info;
    if (!info?.version) return null;
    const row = el("div", "mp-cli");
    const pending = updating(a.cli);
    const failed = [...(doc().requests || [])].reverse().find((q) => q.kind === "cli_update" && q.cli === a.cli);
    const text = el("span", "", `${CLI_NAMES[a.cli] || a.cli} ${info.version}${info.via ? ` · ${VIA[info.via] || info.via}` : ""}`);
    row.append(text);
    if (info.update && info.latest) row.append(el("span", "tag warn", `새 버전 ${info.latest}`));
    if (pending) row.append(el("span", "tag", "업데이트 중…"));
    else if (info.update && UPDATABLE[p.id] === a.cli && info.via) {
      const b = button("CLI 업데이트", "", null, () => updateCLI(p, a, b));
      row.append(b);
    }
    if (!pending && failed?.status === "failed" && info.update) row.append(el("small", "mp-cli-err", `지난 업데이트 실패: ${why(failed)}`));
    return row;
  }
  function accountBlock(p, a, first) {
    const box = el("div", "mp-account");
    const head = el("div", "mp-account-head");
    head.append(logo(p, a.label), el("strong", "", CLI_NAMES[a.cli] || a.label), statusTag(a.status));
    box.append(head);
    // 이름: the owner's own name for this account (empty = the default name).
    const nameRow = el("div", "mp-name-row");
    const nameIn = el("input");
    nameIn.maxLength = 60;
    nameIn.value = labelOf("account", p.id, a.id);
    nameIn.placeholder = CLI_NAMES[a.cli] || a.label || "계정 이름";
    nameIn.setAttribute("aria-label", "계정 이름");
    nameRow.append(nameIn, button("이름 저장", "", null, () => renameTo("account", p.id, a.id, nameIn.value)));
    box.append(nameRow);
    if (a.status !== "connected") {
      const local = state.mode === "local", cli = a.cli || "CLI";
      // Gemini CLI renews its own sign-in whenever it runs; Arkism never refreshes it.
      const hint = a.cli === "gemini" && a.status === "expired"
        ? (local ? "이 PC에서 Gemini CLI를 한 번 실행하면 로그인이 갱신돼요." : "서버에서 Gemini CLI를 한 번 실행하면 로그인이 갱신돼요.")
        : local ? `이 PC에서 ${cli} 로그인을 다시 해 주세요.` : `서버에서 ${cli} 로그인을 다시 해 주세요.`;
      box.append(el("div", "mp-warn", hint));
      if (canAppLogin(a.cli)) { const again = el("div", "mp-actions"); again.append(button("다시 로그인", "primary", null, () => openAccountHelp(p))); box.append(again); }
      if (a.cli === "agy") box.append(el("code", "", loginCommand("agy")));
      if (a.cli === "gemini") box.append(el("p", "pg-hint", PERSONAL));
    } else if (a.blocked === "region") box.append(el("div", "mp-warn", REGION));
    let windows = [];
    if (a.quotas?.length) windows = a.quotas;
    else if (a.quota) windows = [a.quota];
    if (windows.length) {
      const qs = el("div", "quota-row");
      for (const q of windows) qs.append(quotaCard(windowName(q.window), q));
      box.append(qs);
    } else if (works(a)) box.append(el("small", "dim", "이 계정은 사용 한도를 알려 주지 않아요."));
    const cli = cliLine(p, a);
    if (cli) box.append(cli);
    const acts = el("div", "mp-actions");
    const re = button("새로고침", "ghost", null, () => reload(re));
    const at = doc().collected_at;
    re.title = at ? (state.mode === "local" ? `이 PC에서 ${ago(at)} 확인 · 눌러서 지금 확인` : `서버에서 ${ago(at)} 확인 · 눌러서 지금 확인`) : "지금 확인";
    acts.append(re);
    const firstOn = modelsOf(p).find((m) => enabled(p.id, m));
    if (firstOn && a.status === "connected") {
      const plug = button("연결 시험", "", null, () => testModel(p.id, firstOn, plug));
      plug.title = `${bare(firstOn)}로 연결 시험`;
      acts.append(plug);
    }
    if (first && !p.custom) acts.append(button("계정 추가", "", null, () => openAccountHelp(p)));
    box.append(acts);
    return box;
  }
  function accountsCard(p) {
    const accounts = p.accounts || [];
    const clis = [...new Set(accounts.map((a) => CLI_NAMES[a.cli] || a.label))].join("·");
    const kindText = p.kind === "subscription" ? (clis && clis !== p.name ? `${p.name} · ${clis} 구독 계정이에요.` : `${p.name} · 구독 계정이에요.`) : `${p.name} · API 키로 연결해요.`;
    const c = card("계정", kindText);
    accounts.forEach((a, i) => c.append(accountBlock(p, a, i === 0)));
    if (!accounts.length) {
      c.append(el("p", "mp-empty", p.custom ? "직접 추가한 제공자는 키로만 연결해요." : "로그인한 계정이 없어요. 구독으로 쓰려면 계정을 추가하고, API로 쓰려면 아래 'API 키'에서 키를 넣어요."));
      if (!p.custom) { const acts = el("div", "mp-actions"); acts.append(button("계정 추가", "", null, () => openAccountHelp(p))); c.append(acts); }
    }
    return c;
  }
  // Keys still being stored by the runner (or that failed), shown under the stored ones.
  function pendingKeyRows(p) {
    const out = [];
    for (const q of (doc().requests || []).filter((x) => x.provider === p.id && x.kind === "key_add" && x.status !== "done").slice(-3)) {
      const msg = { pending: "서버에 저장하는 중", failed: `저장 실패: ${why(q)}`, expired: "실행기가 받지 못해 버렸어요. 다시 넣어 주세요." }[q.status];
      const r = el("div", "mp-key");
      r.append(el("span", "mp-key-name", `${q.name} ${masked(q)}`), el("span", `tag ${q.status === "pending" ? "" : "warn"}`, q.status === "pending" ? "대기" : "실패"));
      out.push(r, el("small", "mp-key-meta", msg));
    }
    return out;
  }
  function keysSection(p) {
    const s = card("API 키");
    const pending = pendingKeyRows(p);
    if (!(p.keys || []).length && !pending.length) s.append(el("p", "", p.kind === "subscription" ? "저장된 키가 없어요. 구독 로그인만 쓰면 키가 없어도 돼요." : "저장된 키가 없어요."));
    for (const k of p.keys || []) {
      const r = el("div", "mp-key");
      r.append(el("span", "mp-key-name", k.name), el("span", "mono", [masked(k), k.monthly_budget_usd != null ? `$${k.monthly_budget_usd}/월` : ""].filter(Boolean).join("  ·  ")));
      const del = button("", "icon-btn plain", "trash", () => removeKey(p.id, k));
      del.title = "키 제거";
      del.setAttribute("aria-label", `${k.name} 키 지우기`);
      r.append(del);
      const meta = [k.base_url ? k.base_url.replace(/^https?:\/\//, "") : "", k.created_at ? ago(k.created_at) : ""].filter(Boolean).join(" · ");
      s.append(r);
      if (meta) s.append(el("small", "mp-key-meta", meta));
    }
    s.append(...pending);
    if (!p.custom) s.append(actionsRow(button("키 추가", "", null, () => openKeyDialog(p))));
    return s;
  }
  // compact (an agent's detail): no title or count. Models come from 새로고침 only; ones added by hand earlier stay removable.
  function modelsCard(p, compact) {
    const c = compact ? el("section", "mp-card ag-models") : card("모델", "켠 모델을 AI 도구에서 골라 쓸 수 있어요.");
    // A 직접 추가 provider may list hundreds: the ones turned on come first.
    const all = isCustom(p.id) ? modelsOf(p).sort((a, b) => Number(enabled(p.id, b)) - Number(enabled(p.id, a))) : modelsOf(p);
    const extra = extraOf(p.id), key = rowKey(p);
    // The filter's text and focus survive the screen redrawing.
    const q = () => (filters[key] || "").trim().toLowerCase();
    const tools = el("div", "mp-model-tools");
    const f = el("input", "mp-model-filter");
    f.type = "search";
    f.value = filters[key] || "";
    f.placeholder = all.length > 20 ? `모델 ${all.length}개에서 찾기` : "모델 검색";
    f.setAttribute("aria-label", "모델 찾기");
    f.addEventListener("focus", () => { typing = key; });
    f.addEventListener("blur", (ev) => { if (ev.relatedTarget) typing = null; });
    if (typing === key) requestAnimationFrame(() => { if (!document.activeElement || document.activeElement === document.body) { f.focus(); f.setSelectionRange(f.value.length, f.value.length); } });
    const re = button(compact ? "목록 새로고침" : "새로고침", compact ? "" : "ghost", null, () => reload(re));
    tools.append(f, re);
    c.append(tools);
    // No login and no key yet: the models are listed but cannot answer, so say what turns them on.
    if (!usable(p) && all.length) { c.classList.add("mp-unusable"); c.append(el("p", "callout-line", refused(p) ? REGION : p.cli === "agy" ? "로그인하면 이 모델들을 쓸 수 있어요." : "로그인하거나 API 키를 넣으면 이 모델들을 쓸 수 있어요.")); }
    const ml = el("div", "mp-models");
    f.addEventListener("input", () => { filters[key] = f.value; ml.querySelectorAll(".mp-model-row").forEach((r) => { r.hidden = !!q() && !r.dataset.model.toLowerCase().includes(q()); }); });
    if (!all.length) ml.append(el("p", "mp-empty", state.mode === "local" ? "아직 받은 모델이 없어요. '목록 새로고침'으로 다시 받아 보세요." : "서버 실행기가 알려 준 모델이 없어요. '목록 새로고침'으로 다시 받아 보세요."));
    let onCount = 0;
    for (const m of all) {
      const on = enabled(p.id, m);
      if (on) onCount++;
      const r = el("div", `mp-model-row${on ? "" : " off"}`);
      r.dataset.model = m;
      r.hidden = !!q() && !m.toLowerCase().includes(q());
      const t = el("div", "mp-model");
      const shown = modelName(p.id, m), name = bare(m);
      t.append(el("code", "", shown));
      if (shown !== name) t.append(el("small", "dim mono", name));
      if (extra.includes(m) && !(p.models || []).includes(m)) t.append(el("span", "tag", "직접 추가"));
      const acts = el("div", "mp-model-actions");
      const tag = testTag(p.id, m);
      if (tag) acts.append(tag);
      acts.append(pencil("model", p.id, m, shown, name));
      const plug = button("", "icon-btn plain", "plug", () => testModel(p.id, m, plug));
      plug.title = "연결 시험";
      plug.setAttribute("aria-label", `${name} 연결 시험`);
      acts.append(plug);
      if (extra.includes(m) && !(p.models || []).includes(m)) {
        const del = button("", "icon-btn plain", "trash", async () => { if (await ask(`${name}를 목록에서 뺄까요?`)) void switchModel(p.id, m, true, { remove: true }); });
        del.setAttribute("aria-label", `${name} 빼기`);
        acts.append(del);
      }
      const s = el("button", "switch");
      s.type = "button";
      s.setAttribute("role", "switch");
      s.setAttribute("aria-checked", String(on));
      s.setAttribute("aria-label", `${name} 켜기`);
      s.append(el("i"));
      // 직접 추가: on means listed in extra, so turning on adds and turning off removes it
      let change = {};
      if (isCustom(p.id)) change = on ? { remove: true } : { add: true };
      s.addEventListener("click", () => switchModel(p.id, m, !on, change));
      acts.append(s);
      r.append(t, acts);
      ml.append(r);
    }
    c.append(ml);
    if (all.length && !compact) c.append(el("small", "mp-count", `${all.length}개 중 ${onCount}개 켜짐`));
    return c;
  }
  // ---------------------------------------------------------------- 설정 › 에이전트 (Figma 1300:5254)
  // Which provider and CLI an agent runs on, so its row and detail read the same providers report.
  const AGENT_SOURCE = { claude_code: ["anthropic", "claude"], codex: ["openai", "codex"], gemini: ["google", "gemini"], antigravity: ["google", "agy"], zcode: ["zai", "glm"], grok: ["xai", "grok"] };
  // The tier a CLI's own login reports (the server reads its sign-in file: Claude's subscriptionType, Codex's plan), as a name;
  // "" for a tier this app does not know, so nothing made up is shown. One reading for 설정 › 에이전트 and every picker.
  const PLAN_TIERS = { free: "Free", pro: "Pro", plus: "Plus", max: "Max", ultra: "Ultra", team: "Team", business: "Business", enterprise: "Enterprise", supergrok: "SuperGrok" };
  function planName(plan) {
    const words = String(plan || "").toLowerCase().split(/[^a-z0-9]+/).filter(Boolean); // "max", "Claude Max", "default_claude_max_20x"
    const hit = [words.join(""), ...words].find((w) => PLAN_TIERS[w]);
    return hit ? PLAN_TIERS[hit] : "";
  }
  // A subscription as pickers and 설정 › 에이전트 name it: its tier alone (Max, Ultra…), or plain 구독 when the tier is unknown.
  const subscriptionLabel = (plan) => planName(plan) || "구독";
  // How a provider is connected, as its 설정 › 에이전트 rows say it: each signed-in subscription's tier (Max, Pro…), then API when a key is stored.
  const viaBadges = (p) => [...new Set((p.accounts || []).filter(works).map((a) => planName(a.plan)).filter(Boolean)), ...((p.keys || []).length ? ["API"] : [])];
  // An agent's report: its provider, its CLI's accounts (the default first) and whether a key is stored.
  function agentSource(agentId) {
    const [pid, cli] = AGENT_SOURCE[agentId] || [];
    if (!pid || state.data.providers == null) return null;
    const p = providers().flatMap(programs).find((x) => x.id === pid && (!x.cli || x.cli === cli));
    if (!p) return null;
    const accounts = (p.accounts || []).filter((a) => !a.cli || a.cli === cli).sort((a, b) => Number(!!b.default) - Number(!!a.default));
    const main = accounts.find(works) || accounts[0] || null;
    return { p, cli, accounts, main, info: accounts.find((a) => a.cli_info?.version)?.cli_info || null, keys: p.keys || [] };
  }
  // The row's CLI version and, when a newer one exists, a button that installs it (POST /v1/providers/cli_update).
  function cliBadge(src) {
    const a = src.accounts.find((x) => x.cli_info?.version);
    if (!a) return [];
    const info = a.cli_info;
    const out = [el("span", "ag-cli", `CLI ${info.version}`)];
    if (updating(a.cli)) out.push(el("span", "ag-update busy", "업데이트 중…"));
    else if (info.update && info.latest) {
      const can = UPDATABLE[src.p.id] === a.cli && info.via;
      const b = el("button", "ag-update", `↓ ${info.latest}`);
      b.type = "button";
      b.title = can ? `${CLI_NAMES[a.cli] || a.cli}를 ${info.latest}로 업데이트` : `새 버전 ${info.latest}: 이 설치 방식은 직접 업데이트해 주세요`;
      b.disabled = !can;
      b.addEventListener("click", (e) => { e.stopPropagation(); void updateCLI(src.p, a, b); });
      out.push(b);
    }
    return out;
  }
  const quotaMini = (q) => {
    const used = q.left_pct == null ? null : 100 - q.left_pct;
    const w = el("span", "ag-quota");
    const bar = el("i");
    const fill = el("b");
    fill.style.width = `${used ?? 0}%`;
    bar.append(fill);
    w.append(el("small", "", windowName(q.window).replace(" 한도", "").replace("주간", "7일")), bar, el("small", "", used == null ? "—" : `${used}%`));
    return w;
  };
  // 계정: every login of this agent's CLI. 사용 중 = the default one, 다음 차례 = another signed-in one, 안 씀 = signed out.
  function agentAccounts(src, title) {
    const c = el("section", "ag-card");
    const live = src.accounts.filter(works).length;
    const head = el("div", "ag-card-head");
    head.append(el("strong", "", "계정"), el("small", "", src.accounts.length ? `${src.accounts.length}개 중 ${live}개 사용` : ""));
    c.append(head);
    const list = el("div", "ag-accounts");
    for (const a of src.accounts) {
      const on = works(a);
      const row = el("div", `ag-account${on ? "" : " off"}`);
      const mark = el("span", `ag-check${on ? " on" : ""}`);
      if (on) mark.append(icon("check"));
      const name = el("div", "ag-account-name");
      const top = el("div", "ag-account-top");
      const shown = labelOf("account", src.p.id, a.id) || a.label || CLI_NAMES[a.cli] || a.id;
      top.append(el("strong", "", shown), pencil("account", src.p.id, a.id, labelOf("account", src.p.id, a.id), shown));
      if (a.plan) top.append(el("span", "ag-plan", subscriptionLabel(a.plan)));
      name.append(top);
      const windows = a.quotas?.length ? a.quotas : a.quota ? [a.quota] : [];
      if (on && windows.length) { const qs = el("div", "ag-quotas"); windows.slice(0, 2).forEach((q) => qs.append(quotaMini(q))); name.append(qs); }
      else if (!on) name.append(el("small", "ag-account-warn", a.status === "expired" ? "다시 로그인해 주세요" : a.status === "connected" ? REGION : "로그인 필요"));
      const inUse = on && a === src.main; // the default login, else the first signed-in one
      let pillText = "안 씀";
      if (on) pillText = inUse ? "사용 중" : "다음 차례";
      const re = button("", "icon-btn plain", "arrows-clockwise", () => reload(re));
      re.title = "한도 새로 확인";
      re.setAttribute("aria-label", `${a.label || a.id} 한도 새로 확인`);
      row.append(mark, name, el("span", `ag-pill${inUse ? " live" : ""}`, pillText), re);
      list.append(row);
    }
    if (!src.accounts.length) list.append(el("p", "ag-empty", "로그인한 계정이 없어요."));
    const add = el("button", "ag-add-line");
    add.type = "button";
    add.append(icon(src.accounts.length ? "plus" : "plug"), el("span", "", src.accounts.length ? `다른 ${title} 계정 추가` : `${title}에 로그인`));
    add.addEventListener("click", () => openAccountHelp(src.p));
    list.append(add);
    c.append(list);
    return c;
  }
  // API 행의 상세: 저장된 키(끝 네 자리만)와 키 추가.
  function agentKeys(src) {
    const c = el("section", "ag-card");
    const head = el("div", "ag-card-head");
    head.append(el("strong", "", "API 키"), el("small", "", src.keys.length ? `${src.keys.length}개` : ""));
    c.append(head);
    const list = el("div", "ag-accounts");
    for (const k of src.keys) {
      const row = el("div", "ag-account");
      const mark = el("span", "ag-check on");
      mark.append(icon("check"));
      const name = el("div", "ag-account-name");
      const top = el("div", "ag-account-top");
      top.append(el("strong", "", k.name), el("span", "ag-plan api", "API"));
      name.append(top, el("small", "mono", [masked(k), k.monthly_budget_usd != null ? `$${k.monthly_budget_usd}/월` : ""].filter(Boolean).join(" · ")));
      const del = button("", "icon-btn plain", "trash", () => removeKey(src.p.id, k));
      del.setAttribute("aria-label", `${k.name} 키 지우기`);
      row.append(mark, name, del);
      list.append(row);
    }
    list.append(...pendingKeyRows(src.p));
    const add = el("button", "ag-add-line");
    add.type = "button";
    add.append(icon("plus"), el("span", "", "키 추가"));
    add.addEventListener("click", () => openKeyDialog(src.p));
    list.append(add);
    c.append(list);
    return c;
  }
  // AI 도구 기본 모델 (설정 › 에이전트): which model fills prompt fields, polishes text and classifies. Empty = the runner's default.
  // Grouped by provider and saved with it: several providers offer the same model name. Value = "provider|model" (model names have no |).
  // combo.js draws the optgroups like the workflow model list: the provider's logo (the same one as its 설정 › 에이전트 row) and name, then each model with its provider and input kind.
  // One enabledByProvider() entry as a picker's optgroup. combo.js draws the badges (data-badges, comma-separated) after the name, on the head and on each model.
  // valueOf: what an option saves; workflow pickers save the plain model name.
  function modelGroup(p, valueOf = (m) => `${p.id}|${m}`) {
    const tr = (x) => (window.ArkismI18n ? window.ArkismI18n.translate(x) : x);
    const g = el("optgroup"); g.label = p.name; g.logo = logo(p); g.dataset.badges = p.badges.join(",");
    for (const m of p.models) {
      const o = Object.assign(el("option", "", bare(m)), { value: valueOf(m) });
      o.dataset.hint = p.name;
      o.dataset.badges = g.dataset.badges;
      o.dataset.tag = tr(window.ArkismBrand?.kindLabel(m) || "");
      g.append(o);
    }
    return g;
  }
  function assistPicker() {
    const d = doc();
    const sel = el("select", "mp-assist");
    sel.setAttribute("aria-label", "AI 도구 기본 모델");
    const { pickValue, parsePick } = globalThis.ArkismModelPick;
    const current = d.assist_model ? pickValue({ id: d.assist_provider || "", billing: d.assist_via }, d.assist_model) : "";
    sel.append(Object.assign(el("option", "", "기본값 · 서버 설정"), { value: "" }));
    const groups = pickerGroups();
    globalThis.ArkismModelPick.fill(sel, groups, { current, group: modelGroup, onConnect: toAgents });
    sel.addEventListener("change", async () => {
      const { provider, model, via } = parsePick(sel.value, groups);
      const from = groups.find((p) => p.id === provider && p.models.includes(model))?.name, name = bare(model);
      sel.disabled = true;
      try {
        publish((await request("/v1/providers/assist_model", { method: "POST", body: JSON.stringify({ scope: state.scope, model, ...(provider ? { provider } : {}), ...(via ? { via } : {}) }) })).providers);
        notice(!model ? "AI 도움은 서버 기본 모델로 답해요." : from ? `AI 도움은 이제 ${from}의 ${name}로 답해요.` : `AI 도움은 이제 ${name}로 답해요.`);
        render(false);
      } catch (e) { notice(errText(e)); sel.value = current; } finally { sel.disabled = false; }
    });
    return sel;
  }
  // Providers no agent runs on (직접 추가 ones, or a reported provider whose agent is not listed): 설정 › 에이전트 shows them as their own rows.
  const looseProviders = (covered) => providers().flatMap(programs).filter((p) => !covered.has(rowKey(p)) && (isCustom(p.id) || p.custom || (p.accounts || []).length || (p.keys || []).length || (p.models || []).length));
  // Such a provider's detail: its accounts (names, limits, CLI), keys and the full model list with 모델 추가.
  const providerDetail = (p) => [accountsCard(p), ...(p.cli === "agy" ? [] : [keysSection(p)]), modelsCard(p)];
  // Above 설정 › 에이전트: an older server without the providers report, or a runner that has not reported yet.
  function notices() {
    if (state.data.providers === null) return [el("p", "pg-hint", "이 서버는 아직 계정·모델 정보를 보내지 않아요. 서버를 새 버전으로 바꾸면 보여요.")];
    if (!state.data.providers) return lost ? [el("p", "callout-line", `계정·모델 정보를 불러오지 못했어요 (${globalThis.ArkismFailure.words(lost)}).`)] : [];
    if (doc().collected_at) return [];
    return [el("p", "callout-line", state.mode === "local" ? "이 PC의 Arkism이 아직 로그인 상태를 읽는 중이에요. 잠시 뒤 보여요." : "서버 실행기가 아직 보고하지 않았어요. 실행기를 켜면 로그인 상태와 한도가 보여요.")];
  }
  // 제공자 추가 (Figma 1355:50848): how the new provider connects. 구독요금제 → subscribe (the CLI picker, pages.js),
  // API 키 → the key dialog of the known provider picked under it, 엔드포인트 → an OpenAI-compatible address.
  function addProvider(picked, subscribe) {
    let how = "cli";
    let pid = KNOWN[0][0];
    const dlg = el("dialog", "crew-dialog add-provider");
    const form = el("form");
    form.method = "dialog";
    const head = el("div", "dialog-head");
    const ht = el("div", "mp-head");
    ht.append(icon("plug"), el("h2", "", "제공자 추가"));
    const close = el("button", "icon-btn plain");
    close.value = "cancel";
    close.setAttribute("aria-label", "닫기");
    close.append(icon("x"));
    head.append(ht, close);
    const body = el("div", "dialog-body");
    const WAYS = [["cli", "terminal", "구독요금제", "Claude·Codex처럼 구독 요금제로 로그인한 CLI를 써요 · 키 없이 정액이에요"],
      ["key", "key", "API 키", "제공자 콘솔에서 받은 키를 붙여 넣어요 · 쓴 만큼 결제해요"],
      ["endpoint", "link-simple", "엔드포인트", "OpenAI 호환 주소를 직접 넣어요 · 로컬 모델이나 사내 게이트웨이"]];
    function draw() {
      body.replaceChildren();
      for (const [id, ic, title, desc] of WAYS) {
        const b = el("button", `provider-way${how === id ? " on" : ""}`);
        b.type = "button";
        b.setAttribute("aria-pressed", String(how === id));
        const t = el("div", "");
        t.append(el("strong", "", title), el("small", "", desc));
        const mark = el("span", "way-icon");
        mark.append(icon(ic));
        b.append(mark, t);
        if (how === id) b.append(icon("check", "icon way-check"));
        b.addEventListener("click", () => { how = id; draw(); });
        body.append(b);
        if (id === "key" && how === "key") { // which provider's key: the four the list always shows
          const row = el("div", "way-providers");
          for (const [kid, name] of KNOWN) {
            const c = el("button", `chip${pid === kid ? " active" : ""}`);
            c.type = "button";
            c.setAttribute("aria-pressed", String(pid === kid));
            c.append(logo({ id: kid, name }), name);
            c.addEventListener("click", () => { pid = kid; draw(); });
            row.append(c);
          }
          body.append(row);
        }
      }
    }
    const foot = el("div", "dialog-foot");
    const cancel = button("취소", "ghost");
    cancel.type = "submit";
    cancel.value = "cancel";
    const ok = button("다음", "primary");
    ok.type = "submit";
    ok.value = "ok";
    foot.append(el("span", "grow"), cancel, ok);
    form.append(head, body, foot);
    form.addEventListener("submit", (e) => {
      if (e.submitter?.value !== "ok") return;
      if (how === "cli") subscribe();
      else if (how === "key") openKeyDialog(providers().find((p) => p.id === pid));
      else openKeyDialog({ id: "custom", name: "엔드포인트", custom: true }, picked);
    });
    dlg.append(form);
    dlg.addEventListener("close", () => dlg.remove());
    document.body.append(dlg);
    draw();
    dlg.showModal();
  }

  // ---------------------------------------------------------------- API key dialog
  function openKeyDialog(p, picked) {
    const dialog = el("dialog", "crew-dialog key-dialog");
    const form = el("form");
    form.method = "dialog";
    const head = el("div", "dialog-head");
    const ht = el("div", "mp-head");
    // 직접 추가 = 엔드포인트 추가 (Figma 1361:3932): name, address, then an optional key; no budget.
    if (p.custom) ht.append(el("h2", "", "엔드포인트 추가"));
    else ht.append(logo(p), el("h2", "", `${p.name} API 키 추가`));
    const close = el("button", "icon-btn plain");
    close.value = "cancel";
    close.setAttribute("aria-label", "닫기");
    close.append(icon("x"));
    head.append(ht, close);
    const body = el("div", "dialog-body");
    const field = (label, input, hint) => {
      const f = el("label", "field", label);
      f.append(input);
      if (hint) f.append(hint);
      return f;
    };
    const name = el("input");
    name.maxLength = 60;
    name.placeholder = p.custom ? "집 Ollama" : `업무용 ${p.name}`;
    const key = el("input");
    key.type = "password";
    key.autocomplete = "off";
    key.spellcheck = false;
    key.required = !p.custom;
    key.placeholder = p.custom ? "sk-…" : "키를 붙여 넣어요";
    const keyRow = el("div", "key-input");
    const peek = el("button", "icon-btn plain", "보기");
    peek.type = "button";
    peek.addEventListener("click", () => { key.type = key.type === "password" ? "text" : "password"; peek.textContent = key.type === "password" ? "보기" : "숨기기"; });
    keyRow.append(key, peek);
    const keyHint = el("div", "key-hint");
    if (known(p.id)) {
      const a = el("a", "", `키 받기 · ${p.name}`);
      a.href = known(p.id)[3];
      a.target = "_blank";
      a.rel = "noreferrer";
      keyHint.append(a);
    } else keyHint.append(el("span"));
    keyHint.append(el("small", "dim", "서버에만 저장 · 화면엔 끝 4자리만"));
    const budget = el("input");
    budget.type = "number";
    budget.min = "0";
    budget.step = "1";
    budget.placeholder = "$30";
    const base = el("input");
    base.placeholder = p.custom ? "http://localhost:11434/v1" : "https://…/v1";
    base.required = !!p.custom;
    const adv = el("details", "key-adv");
    if (p.custom) adv.open = true;
    adv.append(el("summary", "", p.custom ? "기본 주소 (필수)" : "고급 · 기본 주소 바꾸기 (프록시·게이트웨이를 쓸 때)"), base);
    const result = el("div", "key-result");
    result.hidden = true;
    const chips = el("div", "key-chips");
    const off = new Set();
    let found = [];
    function showChips() {
      chips.replaceChildren();
      if (!found.length) return;
      chips.append(el("small", "dim", "모델 선택 목록에 보이기"));
      const row = el("div", "chip-row");
      for (const m of found) {
        const c = el("button", `chip mono${off.has(m) ? "" : " active"}`, m);
        c.type = "button";
        c.addEventListener("click", () => { off.has(m) ? off.delete(m) : off.add(m); showChips(); });
        row.append(c);
      }
      chips.append(row);
    }
    const err = el("p", "form-error");
    err.setAttribute("role", "alert");
    // 고급 · 요청 헤더 (Figma 1361:3932): extra headers a company gateway wants; the values are kept like the key.
    const headers = el("details", "key-adv req-headers");
    const headerRows = el("div", "header-rows");
    const addHeader = button("헤더 추가", "ghost", "plus");
    addHeader.type = "button";
    const hrows = [];
    function headerRow() {
      const r = el("div", "header-row");
      const n = el("input", "mono");
      n.placeholder = "X-Gateway-Token";
      n.setAttribute("aria-label", "헤더 이름");
      n.maxLength = 64;
      const v = el("input");
      v.type = "password";
      v.autocomplete = "off";
      v.spellcheck = false;
      v.placeholder = "값";
      v.setAttribute("aria-label", "헤더 값");
      const rm = el("button", "icon-btn plain");
      rm.type = "button";
      rm.setAttribute("aria-label", "헤더 지우기");
      rm.append(icon("x"));
      const row = { n, v };
      rm.addEventListener("click", () => { r.remove(); hrows.splice(hrows.indexOf(row), 1); addHeader.disabled = false; });
      r.append(n, v, rm);
      headerRows.append(r);
      hrows.push(row);
      addHeader.disabled = hrows.length >= 8;
    }
    addHeader.addEventListener("click", headerRow);
    headerRow();
    headers.append(el("summary", "", "고급 · 요청 헤더 추가 (사내 게이트웨이 인증)"), headerRows, addHeader,
      el("small", "dim", "값은 키처럼 서버에만 저장돼요 · 화면엔 이름만 보여요"));
    const headerList = () => hrows.map(({ n, v }) => ({ name: n.value.trim(), value: v.value.trim() })).filter((h) => h.name || h.value);
    const reserved = ["authorization", "x-api-key", "anthropic-version", "content-type", "content-length", "host", "connection", "transfer-encoding", "user-agent", "accept", "accept-encoding"];
    const headerError = () => headerList().some((h) => !h.value || !/^[A-Za-z0-9][A-Za-z0-9-]{0,63}$/.test(h.name) || reserved.includes(h.name.toLowerCase()))
      ? "헤더 이름은 영문·숫자·-로 쓰고 값도 넣어 주세요. 키는 API 키 칸에 넣어요." : "";
    if (p.custom) {
      base.className = "mono";
      body.append(field("이름 (선택)", name, el("small", "dim", "엔드포인트가 여러 개일 때 구분하는 이름이에요")),
        field("주소", base, el("small", "dim", "OpenAI 호환 /v1 주소예요 · 로컬이면 Ollama 주소")),
        field("API 키 (선택)", keyRow, el("small", "dim", "비워 두면 키 없이 연결해요")), headers, result, chips, err);
    } else body.append(field("이름 (선택)", name, el("small", "dim", "키가 여러 개일 때 구분하는 이름이에요")), field("API 키", keyRow, keyHint),
      field("월 예산 (선택)", budget, el("small", "dim", "정해 두면 쓴 만큼 빼서 보여 줘요")), adv, result, chips, err);
    const hostOf = (u) => { try { return new URL(u).host; } catch { return ""; } };
    const defaultName = () => (p.custom ? hostOf(base.value.trim()).slice(0, 60) || "엔드포인트" : `${p.name} 키`);
    const payload = (testOnly) => ({
      scope: state.scope, provider: p.id, name: name.value.trim() || (testOnly ? "" : defaultName()), key: key.value.trim(), ...(p.custom && headerList().length ? { headers: headerList() } : {}),
      base_url: base.value.trim(), ...(budget.value !== "" ? { monthly_budget_usd: Number(budget.value) } : {}), ...(testOnly ? { test_only: true } : {})
    });
    // What the server would refuse (validProviderKeyTarget, validProviderKeyLabel), said in the words of the field that is
    // wrong, before the form is sent. Shows the first one and goes to its field; false when the form is fine.
    function wrongField(testing) {
      const at = base.value.trim(), k = key.value.trim(), usd = Number(budget.value);
      const hit = [
        [p.custom && !at, base, testing ? "주소를 먼저 넣어 주세요." : "주소를 넣어 주세요."],
        [!p.custom && !k, key, testing ? "키를 먼저 넣어 주세요." : "키를 넣어 주세요."],
        [at && !/^https?:\/\/[^\s/]\S*$/.test(at), base, "주소는 http://나 https://로 시작하고 띄어쓰기가 없어야 해요."],
        [at.length > 200, base, "주소가 너무 길어요. 200자까지 쓸 수 있어요."],
        [p.id === "zai" && at && !at.startsWith("https://"), base, "Z.ai 주소는 https://로 시작해야 해요."], // #171
        [k && (k.length < 8 || k.length > 512 || /\s/.test(k)), key, "키를 다시 확인해 주세요. 띄어쓰기 없이 8자에서 512자까지예요."],
        [new TextEncoder().encode(name.value.trim()).length > 60, name, "이름이 너무 길어요. 한글은 20자, 영문은 60자까지예요."],
        [budget.value !== "" && !(usd >= 0 && usd <= 1e6), budget, "월 예산은 0달러에서 100만 달러까지 적을 수 있어요."],
        [headerError(), hrows[0]?.n, headerError()]
      ].find(([bad]) => bad);
      err.textContent = hit ? hit[2] : "";
      if (hit?.[1] === base && !p.custom) adv.open = true; // the address is folded away there
      hit?.[1]?.focus();
      return !!hit;
    }
    function say(ok, title, text) {
      result.hidden = false;
      result.className = `key-result ${ok ? "ok" : "bad"}`;
      result.replaceChildren(icon(ok ? "check-circle" : "warning-circle"));
      const t = el("div");
      t.append(el("strong", "", title), el("small", "", text));
      result.append(t);
    }
    const foot = el("div", "dialog-foot");
    const test = button("연결 테스트", "ghost", "plug");
    test.type = "button";
    const cancel = button("취소", "ghost");
    cancel.type = "submit";
    cancel.value = "cancel";
    const ok = button("저장", "primary");
    ok.type = "submit";
    ok.value = "save";
    const spacer = el("span", "grow");
    foot.append(test, spacer, cancel, ok);
    test.addEventListener("click", async () => {
      if (wrongField(true)) return;
      test.disabled = true;
      say(true, "확인하는 중…", "서버가 공급자에 물어보고 있어요.");
      try {
        const r = await request("/v1/providers/keys", { method: "POST", body: JSON.stringify(payload(true)) });
        publish(r.providers);
        const q = await waitFor(last(r).id);
        if (!q) say(false, "답이 없어요", state.mode === "local" ? "잠시 뒤 다시 시험해 주세요." : "서버 실행기가 켜져 있는지 확인해 주세요.");
        else if (q.status === "done") {
          found = q.models || [];
          if (p.custom) { off.clear(); found.forEach((m) => off.add(m)); } // many models: the owner picks the ones to use
          say(true, p.custom ? `연결됐어요 · 모델 ${found.length}개를 찾았어요` : `키가 맞아요 · 모델 ${found.length}개를 찾았어요`, p.custom ? "쓸 모델을 눌러 켜요. 켠 모델만 워크플로우 모델 목록에 보여요" : "켜 둔 모델만 워크플로우 모델 목록에 보여요");
          showChips();
        }
        else say(false, "연결하지 못했어요", q.error || "키나 주소를 확인해 주세요.");
      } catch (e) { result.hidden = true; err.textContent = errText(e); } finally { test.disabled = false; }
    });
    form.append(head, body, foot);
    form.addEventListener("submit", async (e) => {
      if (e.submitter?.value !== "save") return;
      e.preventDefault();
      if (wrongField(false)) return;
      ok.disabled = true;
      try {
        const r = await request("/v1/providers/keys", { method: "POST", body: JSON.stringify(payload(false)) });
        key.value = "";
        hrows.forEach(({ v }) => { v.value = ""; });
        publish(r.providers);
        if (p.custom) { // the new key becomes its own provider; the models picked here are the ones it starts with
          const pid = customPid(last(r).key_id || "");
          for (const m of found) if (!off.has(m)) await switchModel(pid, m, true, { add: true });
          picked?.(pid);
        } else for (const m of off) await switchModel(p.id, m, false);
        dialog.close();
        notice("서버에 저장하도록 보냈어요.");
        render(false);
        const q = await waitFor(last(r).id);
        notice(!q ? (state.mode === "local" ? "아직 저장되지 않았어요. 잠시 뒤 다시 열어 확인해 주세요." : "아직 저장되지 않았어요. 서버 실행기를 확인해 주세요.") : q.status === "done" ? "키를 저장했어요." : `저장하지 못했어요: ${why(q)}`);
      } catch (x) { err.textContent = errText(x); } finally { ok.disabled = false; }
    });
    dialog.append(form);
    dialog.addEventListener("close", () => { key.value = ""; dialog.remove(); });
    document.body.append(dialog);
    dialog.showModal();
    (p.custom ? base : key).focus();
  }

  return { REGION, rowKey, openAccountHelp, canAppLogin, load, publish, providers, usable, toAgents, looseProviders, providerDetail, notices, addProvider, enabledModels, enabledByProvider, pickerGroups, modelGroup, assistPicker, openKeyDialog, agentSource, cliBadge, planName, subscriptionLabel, agentAccounts, agentKeys, modelsCard, logo };
};
