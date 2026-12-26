// Settings and the Arkism design-token pages. app.js passes the shared helpers in once, so these screens use the same state and builders.
window.ArkismPages = (ctx) => {
  "use strict";
  const { state, $, el, icon, button, segment, go, render, query, AGENTS, agentLogo, allowed, notice, store, stored, disconnect, useLocal, startLocal, sshFields, sshTest, sshConnect, sshLabel, storageRow, tauri, models, request, reloadTools, assist, pcStatus, ago, saveFile } = ctx;

  // ---------------------------------------------------------------- saved choices (this PC only)
  const PREFS_KEY = "arkism.prefs";
  // An agent folder: ~/, /, a Windows drive (C:\ or C:/) or a \\server\share path, never with "..". The server checks the same (validAgentDir).
  const agentDirOk = (d) => /^(~\/|\/|[A-Za-z]:[\\/]|\\\\[^\\])/.test(d) && !d.includes("..");
  const DEFAULT_CATEGORIES = [
    { id: "code", name: "개발·코드", icon: "code", rules: [["path", "engineering"], ["name", "*review*"], ["name", "tdd"]] },
    { id: "writing", name: "글쓰기·블로그", icon: "file-text", rules: [["path", "blog/"], ["name", "writing-*"]] },
    { id: "browser", name: "브라우저·수집", icon: "database", rules: [["path", "browser/"], ["name", "*crawl*"]] },
    { id: "docs", name: "문서·PDF", icon: "archive", rules: [["path", "pdf"], ["name", "*docx*"]] }
  ];
  function loadPrefs() {
    let saved = null;
    try { saved = JSON.parse(stored(PREFS_KEY) || "null"); } catch (_) { /* start fresh */ }
    return { agentsOff: saved?.agentsOff || [], categories: saved?.categories || structuredClone(DEFAULT_CATEGORIES), collectUnused: saved?.collectUnused !== false, comfyUrl: window.ArkismPreferenceTransfer.comfyAddress(saved?.comfyUrl) || "" };
  }
  const prefs = loadPrefs();
  const savePrefs = () => store(PREFS_KEY, JSON.stringify(prefs));
  // An agent the host reports as not installed counts as off too, matching its switch in 설정 › 에이전트.
  const shownAgents = () => AGENTS.filter(([k]) => !prefs.agentsOff.includes(k) && !missingAgent(k));
  // An older host neither reports nor serves Antigravity, so without a report it is not here either.
  const missingAgent = (key) => { const a = (state.data.tools?.agents || []).find((x) => x.id === key); return a ? a.found === false : key === "antigravity"; };

  // ---------------------------------------------------------------- categories: a skill belongs to the first category with a matching rule
  const RULE_KINDS = [["name", "이름이"], ["path", "경로에"], ["desc", "설명에"]];
  const CAT_ICONS = ctx.catIconChoices; // the same choices as a crew category's icon (app.js)
  const globRe = (g) => new RegExp(g.split("*").map((p) => p.replace(/[.+?^${}()|[\]\\]/g, "\\$&")).join(".*"), "i");
  function ruleHit([kind, value], sk) {
    const v = value.trim();
    if (!v) return false;
    if (kind === "name") return new RegExp(`^${globRe(v).source}$`, "i").test(sk.name || "");
    return globRe(v).test(kind === "path" ? `${sk.id || ""} ${sk.source_path || ""}` : sk.description || "");
  }
  const inCategory = (cat, sk) => cat.rules.some((r) => ruleHit(r, sk));
  function categoryOf(sk, cats = prefs.categories) {
    return cats.find((c) => inCategory(c, sk)) || null;
  }
  const tr = (s) => (window.ArkismI18n ? window.ArkismI18n.translate(s) : s); // 규칙 값(사용자 입력) 앞의 말만 번역
  const ruleSummary = (cat) => cat.rules.filter(([, v]) => v.trim()).map(([k, v]) => `${tr(RULE_KINDS.find(([x]) => x === k)[1])} ${v}`).join(" · ") || "규칙 없음";

  // ---------------------------------------------------------------- small builders
  function sw(on, label, onToggle) {
    const b = el("button", "switch");
    b.type = "button";
    b.setAttribute("role", "switch");
    b.setAttribute("aria-checked", String(on));
    b.setAttribute("aria-label", label);
    b.append(el("i"));
    b.addEventListener("click", () => onToggle(b.getAttribute("aria-checked") !== "true")); // a caller that does not re-render flips aria itself
    return b;
  }
  const group = (title, hint) => {
    const g = el("section", "pg-group");
    g.append(el("h2", "", title));
    if (hint) g.append(el("p", "pg-hint", hint));
    return g;
  };
  const line = (title, hint, right) => {
    const r = el("div", "setting");
    const t = el("div");
    t.append(el("strong", "", title));
    if (hint) t.append(el("small", "", hint));
    r.append(t, right);
    return r;
  };
  const pill = (text, on) => el("span", `pill${on ? " on" : ""}`, text);
  // 자세히: what most people never need to change, folded (the same details look as the key dialog's 고급).
  const more = (summary, ...nodes) => { const d = el("details", "key-adv pg-more"); d.append(el("summary", "", summary), ...nodes); return d; };

  // ---------------------------------------------------------------- app update (desktop only)
  const update = { info: null, busy: false, text: "아직 확인하지 않았어요", label: "업데이트 확인", current: "" };
  // The running version is known at start (Tauri app API), before any update check answers.
  void window.__TAURI__?.app?.getVersion?.().then((v) => { update.current = v; if (state.view === "settings" && state.settingsTab === "info") render(false); }, () => {});
  function setUpdate(text, label) {
    update.text = text; update.label = label;
    $("#settings-button").classList.toggle("has-update", !!update.info?.newer);
    if (state.view === "settings" && state.settingsTab === "info") render(false);
  }
  async function checkUpdate(quiet) {
    if (!tauri || update.busy) return;
    if (!state.defaults.updates) {
      if (!quiet) setUpdate("이 빌드에는 업데이트 주소가 없어요. 새 버전은 직접 설치해 주세요.", "다시 확인");
      return;
    }
    update.busy = true;
    if (!quiet) setUpdate("확인하는 중…", "확인 중");
    try {
      update.info = await tauri.invoke("update_check");
      update.busy = false;
      if (update.info.newer) {
        setUpdate(`새 버전 ${update.info.latest}이 있어요. 설치하면 앱이 잠깐 닫혔다 다시 열려요.`, "지금 업데이트");
        // Said once per version: the daily check stays quiet after that; the dot on 설정 stays.
        if (quiet && update.told !== update.info.latest) { update.told = update.info.latest; notice(`Arkism ${update.info.latest} 새 버전이 있어요. 설정 › 더 보기 › 정보에서 설치할 수 있어요.`); }
      } else setUpdate("최신 버전이에요.", "다시 확인");
    } catch (err) {
      update.busy = false;
      update.info = null;
      if (!quiet) setUpdate(String(err?.message || err).includes("unreachable") ? "업데이트 서버에 연결하지 못했어요. 네트워크 연결을 확인하세요." : "업데이트를 확인하지 못했어요.", "다시 확인");
    }
  }
  async function installUpdate() {
    update.busy = true;
    setUpdate("내려받는 중… 끝나면 앱이 다시 열려요.", "설치 중");
    try {
      await tauri.invoke("update_install");
    } catch (err) {
      update.busy = false;
      const code = String(err?.message || err);
      if (code.includes("update_manual")) setUpdate(`새 버전 ${update.info?.latest || ""}은 GitHub Releases에서 내려받아 바꿔 주세요. 기억은 그대로 남아요.`, "다시 확인");
      else setUpdate(code.includes("hash") ? "내려받은 파일이 맞지 않아 설치하지 않았어요." : "설치하지 못했어요. 잠시 뒤 다시 눌러 주세요.", "다시 시도");
    }
  }

  // ---------------------------------------------------------------- 설정
  const spaceSettings = window.ArkismSpaceSettings(ctx);
  const connectors = window.ArkismConnectors(ctx);
  const statistics = globalThis.ArkismStatistics(ctx);
  // 설정 pages (Figma 07 · 설정, 03 · 모델): [title, one-line description]. The tabs themselves are the area tabs in shell.js.
  const SETTINGS_TABS = {
    general: ["화면", "바꾸면 바로 적용돼요."],
    agents: ["에이전트", "스킬과 대화를 읽어 올 에이전트를 정해요."],
    connect: ["연결", "이 PC의 Arkism을 쓸지, 서버의 Arkism에 이을지 정해요."],
    more: ["더 보기", ""],
    roles: ["역할별 모델", "일마다 쓸 모델을 정해요."],
    space: ["기억 설정", "기억을 뽑고 막고 답하는 방식을 정해요."],
    categories: ["스킬 카테고리", "스킬을 규칙에 따라 묶어요."],
    stats: ["통계", "저장하고 버리고 고치고 지운 수예요."],
    advanced: ["데이터와 개인정보", "백업, 설정 옮기기, 개인정보 지우기예요."],
    info: ["정보", "앱 버전과 기억을 다루는 규칙이에요."]
  };
  const SETTINGS_MORE = ["roles", "space", "categories", "stats", "advanced", "info"]; // the pages listed on 더 보기 (shell.js)
  const SETTINGS_WAS = { appearance: "general", services: "connect" }; // pages that became part of another
  // The right column and the area-bar buttons of the settings page being drawn (renderSettings fills them in).
  let sideParts = [], headParts = [];
  const toSide = (...nodes) => { sideParts.push(...nodes); };
  const toHead = (...nodes) => { headParts.push(...nodes); };
  // A picked row of 에이전트 or 스킬 카테고리. In a narrow window the right column stands below the list (shell.css): bring it into view.
  function openSide() {
    render(false);
    const side = $("#detail");
    if (side.getBoundingClientRect().top < $("#table").getBoundingClientRect().bottom) return; // beside the list
    side.scrollIntoView({ block: "start", behavior: window.matchMedia?.("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth" });
  }
  function sideSec(title, ...nodes) {
    const s = el("section", "v4-side-sec");
    if (title) s.append(el("h3", "", title));
    s.append(...nodes);
    return s;
  }
  function kvRow(k, v) {
    const r = el("div", "v4-kv");
    r.append(el("span", "", k), typeof v === "string" ? el("b", "", v) : v);
    return r;
  }
  const sideNote = (text) => el("p", "v4-side-note", text);
  // A settings group moved to the right column: its title becomes the section title.
  const asSide = (grp) => sideSec(grp.querySelector("h2")?.textContent || "", ...[...grp.childNodes].filter((n) => n.tagName !== "H2"));
  const AGENT_PATHS = {
    claude_code: ["~/.claude/skills", "~/.claude/projects"],
    codex: ["~/.codex/skills · ~/.agents/skills", "~/.codex/sessions"],
    zcode: ["~/.zcode/skills", "~/.zcode/sessions"],
    gemini: ["~/.gemini/skills · ~/.agents/skills", "~/.gemini/tmp"],
    antigravity: ["~/.gemini/config/skills · ~/.agents/skills", "~/.gemini/antigravity-cli/conversations"],
    grok: ["~/.grok/skills · ~/.claude/skills", "~/.grok/sessions"],
    hermes: ["~/.hermes/skills", "~/.hermes/state.db"]
  };

  const openInjectPreview = () => window.dispatchEvent(new Event("arkism:inject-preview")); // a popup over 설정, no page change
  // 설정 › 더 보기 › 정보: what the owner cannot change (the server's memory rules) and the app version.
  function tabInfo() {
    // 이 규칙은 서버가 정한다. 바꿀 수 있는 것처럼 보이지 않게 스위치·알약 대신 글자로만 보여 준다.
    const fixed = (text) => el("output", "", text);
    const a = group("기억이 쓰이는 방식");
    a.append(line("선호·작업 규칙", "말투·보고 방식·작업 절차처럼 늘 지킬 것", fixed("대화를 시작할 때")),
      line("결정·교훈", "", fixed("질문할 때")));
    const c = group("자동으로 저장하는 방식");
    c.append(line("내가 직접 말한 것", "“앞으로 ~해”처럼 말한 선호·결정·규칙", fixed("자동 저장")),
      line("AI가 추론한 교훈·결정", "위험하지 않은 것은 서버가 스스로 저장하고, 나머지는 내 확인을 기다려요", fixed("일부는 자동 저장")),
      line("명령처럼 보이는 문장", "붙여 넣은 글이나 웹 문서에 섞인 지시", fixed("항상 내가 확인")));
    if (tauri) return [...doctorGroup(), updateGroup(), a, c];
    const server = group("업데이트"); // the browser cannot update, but still shows what the server runs
    if (ctx.serverBanner && state.serverInfo !== undefined) server.append(ctx.serverBanner.row());
    return [server, a, c];
  }
  // 설정 › 화면 (Figma 198:5962): 수집, 정리, 시작과 종료, 언어와 단축키, 알림.
  function tabGeneral() {
    const langs = tabAppearance();
    if (!tauri) return [langs];
    const capture = captureGroup();
    // general.rs: 창을 닫아도 계속 실행 and the shortcut, saved together.
    let gen = null;
    const setGeneral = (patch, done) => tauri.invoke("general_set", { keepRunning: gen.keep_running, shortcut: gen.shortcut, ...patch })
      .then((g) => { gen = g; drawGeneral(); if (done) notice(done); },
        (e) => { drawGeneral(); notice(String(e).includes("shortcut_taken") ? "다른 앱이 이미 쓰는 키예요. 다른 조합을 골라 주세요." : String(e).includes("shortcut_invalid") ? "이 조합은 단축키로 쓸 수 없어요." : "설정을 바꾸지 못했어요."); });
    // 앱이 떠 있어야 수집·정리가 돈다: 로그인할 때 트레이로 시작(기본 켜짐).
    const start = group("시작과 종료");
    const slot = el("span"), keepSlot = el("span");
    const draw = (on) => slot.replaceChildren(sw(on, "로그인할 때 Arkism 시작", (next) => tauri.invoke("autostart_set", { on: next })
      .then(() => { draw(next); notice(next ? "로그인할 때 Arkism이 트레이에서 시작해요." : "로그인할 때 시작하지 않아요. 앱이 꺼져 있으면 수집도 멈춰요."); })
      .catch(() => notice("시작 설정을 바꾸지 못했어요."))));
    tauri.invoke("autostart_get").then(draw, () => slot.replaceChildren(el("output", "", "확인 못 함")));
    start.append(line("로그인할 때 Arkism 시작", "창 없이 트레이에서 시작해 대화를 계속 저장해요.", slot),
      line("창을 닫아도 계속 실행", "트레이에 남아 수집을 계속해요. 완전히 끝내려면 트레이에서 종료해요.", keepSlot));
    const keySlot = el("div", "pg-shortcut");
    langs.append(line("Arkism 열기 단축키", "어디서든 이 키를 누르면 Arkism 창이 앞으로 와요", keySlot));
    function drawGeneral() {
      if (!gen) return;
      keepSlot.replaceChildren(sw(gen.keep_running, "창을 닫아도 계속 실행", (on) => setGeneral({ keepRunning: on },
        on ? "창을 닫아도 트레이에서 계속 실행해요." : "창을 닫으면 Arkism이 끝나요. 끝나 있는 동안은 수집도 멈춰요.")));
      const shown = el("kbd", "mono", gen.shortcut ? keyLabel(gen.shortcut) : tr("없음"));
      const change = button("바꾸기", "", null, () => captureKey(shown, change, (k) => setGeneral({ shortcut: k }, k ? `단축키를 ${keyLabel(k)}로 바꿨어요.` : "단축키를 껐어요.")));
      keySlot.replaceChildren(shown, change, ...(gen.shortcut_error ? [el("small", "warn", "다른 앱이 이 키를 쓰고 있어 지금은 동작하지 않아요.")] : []));
    }
    tauri.invoke("general_get").then((g) => { gen = g; drawGeneral(); }, () => { keepSlot.replaceChildren(el("output", "", "확인 못 함")); keySlot.replaceChildren(el("output", "", "확인 못 함")); });
    return [langs, ...capture, start, alertGroup()];
  }
  // "Ctrl+Shift+KeyA" → "Ctrl + Shift + A"
  const keyLabel = (k) => k.split("+").map((p) => p.replace(/^Key(?=[A-Z]$)|^Digit(?=\d$)/, "")).join(" + ");
  // 바꾸기: the next key combination (with Ctrl, Alt or Shift) becomes the shortcut; Esc cancels, Backspace turns it off.
  function captureKey(shown, btn, done) {
    const before = shown.textContent;
    shown.textContent = tr("키를 누르세요…");
    btn.disabled = true;
    const stop = () => { document.removeEventListener("keydown", onKey, true); document.removeEventListener("pointerdown", cancel, true); btn.disabled = false; };
    const cancel = () => { stop(); shown.textContent = before; };
    function onKey(e) {
      e.preventDefault(); e.stopPropagation();
      if (e.key === "Escape") { cancel(); return; }
      if (e.key === "Backspace" && !e.ctrlKey && !e.altKey && !e.shiftKey) { stop(); done(""); return; }
      if (["Control", "Shift", "Alt", "Meta"].includes(e.key) || !(e.ctrlKey || e.altKey || e.metaKey)) return; // a modifier besides Shift is needed
      stop();
      done([e.ctrlKey && "Ctrl", e.altKey && "Alt", e.shiftKey && "Shift", e.metaKey && "Super", e.code].filter(Boolean).join("+"));
    }
    document.addEventListener("keydown", onKey, true);
    document.addEventListener("pointerdown", cancel, true); // a click elsewhere cancels, so keys are not swallowed app-wide
  }
  // 기억 설정 › the owner's own two: what a new session receives, and which memories come back to be looked at
  function memoryPrefs() {
    const g = group("받는 기억");
    g.append(line("새 대화가 받는 기억", "", button("미리보기", "", null, openInjectPreview)),
      line("답에 안 드러난 기억 모으기", "7일 동안 3번 넘게 넣었는데 답과 겹치지 않으면 검토 목록에 모아요",
        sw(prefs.collectUnused !== false, "답에 안 드러난 기억 모으기", (on) => { prefs.collectUnused = on; savePrefs(); render(false); })));
    return g;
  }
  // 알림 (alerts.js): sent only while the window is hidden or in the back.
  function alertGroup() {
    const g = group("알림");
    const a = window.ArkismAlerts?.get();
    if (!a) return g;
    const row = (key, title, hint) => line(title, hint, sw(a[key], title, (on) => { window.ArkismAlerts.set({ [key]: on }); render(false); }));
    g.append(row("review", "검토할 기억 알림", "승인이 필요한 기억이 생기면 알려줘요."),
      row("error", "연결·수집 오류 알림", "연결이 끊기거나 대화를 저장하지 못하면 알려줘요."),
      row("sound", "알림 소리", "데스크톱 알림이 올 때 소리를 내요."));
    return g;
  }

  // 07 설정 › 에이전트: what the server found plus the owner's own switch for this app's tables.
  const AGENT_LOGOS = { claude_code: "img:claude.svg", codex: "sym:a-codex", gemini: "sym:a-gemini", zcode: "sym:a-zcode", grok: "sym:a-grok", hermes: "sym:a-hermes" };
  function monogram(name) {
    const t = el("span", "agent-tile mono-tile");
    t.textContent = (name || "?").replace(/[^A-Za-z0-9가-힣]/g, "").slice(0, 2).toUpperCase();
    t.title = name;
    return t;
  }
  const logoOf = (a) => (AGENT_LOGOS[a.id] ? agentLogo(AGENT_LOGOS[a.id], a.name) : window.ArkismBrand?.tile(a.name) || window.ArkismBrand?.tile(a.id) || monogram(a.name));
  async function agentRequest(body, okText) {
    try {
      await request("/v1/agent_tools/requests", { method: "POST", body: JSON.stringify({ scope: state.scope, ...body }) });
      notice(okText);
      await reloadTools();
    } catch (e) {
      notice(`보내지 못했어요 (${globalThis.ArkismFailure.words(e)}).`);
    }
  }
  const pendingAgent = (id) => (state.data.tools?.requests || []).filter((q) => q.status === "pending" && q.kind === "agent" && q.agent === id).pop();
  // A switch shows what the owner asked for at once; the server applies it within a minute ("적용 대기" until then).
  const agentWanted = (a) => { const q = pendingAgent(a.id); return q ? !!q.enabled : !!a.enabled; };
  // 설정 › 에이전트 (Figma 1300:5254): the agents on the left, the chosen one's accounts, models and link to Arkism on the right.
  // An agent with a subscription login and a stored API key gets two rows ("claude_code" and "claude_code:api").
  let selAgent = null;
  const AGENT_SITES = { anthropic: ["claude.ai", "https://claude.ai"], openai: ["chatgpt.com", "https://chatgpt.com"], google: ["gemini.google.com", "https://gemini.google.com"], antigravity: ["antigravity.google", "https://antigravity.google"], zai: ["z.ai", "https://z.ai"], xai: ["grok.com", "https://grok.com"] };
  // The switch says what it changes (it does not decide whether Arkism may run the agent): for the built-in agents only
  // whether this app's skill tables show them; for an added agent whether Arkism reads its skills and chats.
  function agentSwitch(a, on, toggle) {
    const builtin = AGENTS.some(([k]) => k === a.id);
    const s = sw(on, builtin ? `${a.name} 스킬 표에 보이기` : `${a.name} 스킬·대화 읽기`, (next) => { if (a.found !== false) toggle(a, next); });
    s.title = a.found === false ? "설치되어 있지 않아요"
      : builtin ? "켜면 이 앱의 스킬 표에 보여요. 끄면 표에서만 숨기고, 대화 수집은 그대로예요." : "켜면 Arkism이 이 에이전트의 스킬과 대화를 읽어요. 끄면 더 읽지 않아요.";
    if (a.found === false) s.disabled = true;
    return s;
  }
  function tabAgents() {
    const tools = state.data.tools;
    // The list comes from where Arkism runs: a Hermes on this PC is there too.
    const pcHermes = hermesHooks().status || (tools?.pc_links || []).some((l) => l.agent === "hermes");
    const host = (tools?.agents || []).map((a) => (a.id === "hermes" && pcHermes ? { ...a, found: true } : a));
    const servers = tools?.servers || [];
    // Arkism reads these: the host's enabled agents.
    const agents = host.filter(agentWanted);
    if (!host.length) for (const [key, name] of AGENTS.filter(([k]) => !missingAgent(k))) agents.push({ id: key, name, skills_dirs: [(AGENT_PATHS[key] || [])[0]], chats_dir: (AGENT_PATHS[key] || [])[1], enabled: true, skills: null });
    const entries = [];
    for (const a of agents) {
      const src = models.agentSource(a.id);
      if (!src || src.accounts.length || !src.keys.length) entries.push({ key: a.id, a, src, api: false });
      if (src?.keys.length) entries.push({ key: `${a.id}:api`, a, src, api: true });
    }
    // Providers with no agent (직접 추가 ones and the like) get their own rows: their keys, accounts and models live here too.
    const covered = new Set(entries.map((e) => e.src && models.rowKey(e.src.p)).filter(Boolean));
    for (const p of state.data.providers ? models.looseProviders(covered) : []) entries.push({ key: `provider:${models.rowKey(p)}`, p });
    const cur = entries.find((e) => e.key === selAgent) || entries[0] || null;
    selAgent = cur?.key || null;
    const isOn = (a) => {
      if (a.found === false) return false; // not installed where Arkism runs: nothing to read, so it starts off
      const shownKey = AGENTS.some(([k]) => k === a.id) ? a.id : null;
      return shownKey ? !prefs.agentsOff.includes(shownKey) : agentWanted(a);
    };
    const toggle = (a, next) => {
      const shownKey = AGENTS.some(([k]) => k === a.id) ? a.id : null;
      if (shownKey) {
        if (!next && shownAgents().length === 1) { notice("에이전트가 하나는 켜져 있어야 해요."); return; }
        prefs.agentsOff = next ? prefs.agentsOff.filter((k) => k !== shownKey) : [...prefs.agentsOff, shownKey];
        savePrefs();
        render(false);
      } else {
        void agentRequest({ agent: a.id, kind: "agent", name: a.name, enabled: next, skills_dir: next ? (a.skills_dirs || [])[0] : undefined }, next ? `${a.name}를 켰어요.` : `${a.name}를 껐어요. 스킬과 대화를 더 읽지 않아요.`);
      }
    };
    // Arkism's own MCP server on for this agent = its memory and skill tools are linked.
    const arkismOn = (id) => servers.some((x) => ["arkism", "skill-router"].includes(x.name) && x.agents?.[id] === "on");
    const mcpOn = (id) => servers.some((x) => x.agents?.[id] === "on");
    // The PC side's last hook or skill call for this agent (tools.pc_links) stands in for "its hooks are installed".
    const hook = (id) => pcStatus((tools?.pc_links || []).find((l) => l.agent === id));
    const skillCount = (a) => (a.skills === null || a.skills === undefined ? state.data.skills.filter((sk) => allowed(sk, a.id)).length : a.skills);

    const list = el("section", "ag-list");
    for (const e of entries) {
      if (e.p) { list.append(providerRow(e, e === cur)); continue; }
      const { a, src } = e;
      const on = isOn(a);
      const row = el("div", `ag-row${e === cur ? " on" : ""}${on ? "" : " off"}`);
      const info = el("button", "ag-row-main");
      info.type = "button";
      const top = el("div", "ag-row-top");
      top.append(el("strong", "", a.name));
      const plan = e.api ? "API" : src?.main?.plan ? models.subscriptionLabel(src.main.plan) : "";
      if (plan) top.append(el("span", `ag-plan${e.api ? " api" : ""}`, plan));
      if (!e.api && src) top.append(...models.cliBadge(src));
      else if (a.version) top.append(el("span", "ag-cli", `CLI ${a.version}`)); // an agent without a model account (Hermes Agent)
      if (pendingAgent(a.id)) top.append(el("span", "tag warn", "적용 대기"));
      if (a.custom) top.append(el("span", "tag", "직접 추가"));
      const sub = [arkismOn(a.id) ? "기억" : "", `스킬 ${skillCount(a)}`, hook(a.id)[0] === "off" ? "" : "훅", mcpOn(a.id) ? "MCP" : ""].filter(Boolean).join(" · ");
      info.append(top, el("small", "", sub));
      info.addEventListener("click", () => { selAgent = e.key; openSide(); });
      const go = el("button", "icon-btn plain ag-chev");
      go.type = "button";
      go.setAttribute("aria-label", `${a.name} 자세히`);
      go.append(icon("caret-right"));
      go.addEventListener("click", () => { selAgent = e.key; openSide(); });
      if (a.found === false) top.append(el("span", "tag", "설치 안 됨"));
      if (a.id === "hermes" && !e.api && hermes.waiting) top.append(el("span", "tag warn", "허용 필요"));
      row.append(logoOf(a), info, agentSwitch(a, on, toggle), go);
      list.append(row);
    }
    // one 에이전트 추가 for every way in (subscription, API key, endpoint, CLI): the owner asked for a single entry
    const add = el("button", "ag-add-agent");
    add.type = "button";
    add.append(icon("plus"), el("span", "", "에이전트 추가"));
    add.title = "구독·API 키·엔드포인트 중 하나로 넣어요";
    add.addEventListener("click", () => models.addProvider((pid) => { selAgent = `provider:${pid}`; }, openAddCLI));
    list.append(add);
    const out = [...models.notices(), ...startCard(host), list];
    if (!tools?.agents) out.push(el("p", "pg-hint", "서버가 아직 에이전트 목록을 보내지 않았어요. 잠시 뒤 다시 열어 보세요."));

    // 함께 읽는 공용 폴더
    const shared = group("함께 읽는 공용 폴더");
    const sbox = el("div", "pg-card");
    for (const dir of tools?.shared_dirs || ["~/.agents/skills"]) {
      const row = el("div", "shared-line");
      const readers = host.filter((a) => agentWanted(a) && (a.skills_dirs || []).includes(dir));
      const logos = el("span", "crew-logos");
      readers.forEach((a) => logos.append(logoOf(a)));
      row.append(el("span", "mono", dir), icon("arrow-right"), logos);
      if (readers.length) row.append(el("span", "shared-readers", `${readers.map((a) => a.name).join(" · ")}가 읽음`));
      if (dir !== "~/.agents/skills") {
        const del = el("button", "icon-btn plain");
        del.type = "button";
        del.setAttribute("aria-label", `${dir} 빼기`);
        del.append(icon("x"));
        del.addEventListener("click", () => agentRequest({ agent: "shared", kind: "shared", name: dir, enabled: false }, "공용 폴더를 뺐어요."));
        row.append(del);
      }
      sbox.append(row);
    }
    const addDir = el("div", "shared-add");
    const dirIn = el("input");
    dirIn.placeholder = "~/team/skills";
    dirIn.className = "mono";
    addDir.append(dirIn, button("폴더 추가", "small", "plus", () => {
      const d = dirIn.value.trim();
      if (!agentDirOk(d)) { notice("~/, / 또는 C:\\ 로 시작하는 폴더를 써 주세요."); return; }
      void agentRequest({ agent: "shared", kind: "shared", name: d, enabled: true }, "공용 폴더를 넣었어요. 1분 안에 반영돼요.");
    }));
    sbox.append(addDir);
    shared.append(sbox);

    const found = host.filter((a) => a.found && !agentWanted(a));
    let foundBar = null;
    if (found.length) {
      foundBar = el("button", "found-bar");
      foundBar.type = "button";
      const logos = el("span", "crew-logos");
      found.forEach((a) => logos.append(logoOf(a)));
      foundBar.append(el("span", "", state.mode === "local" ? "이 PC에서 찾은 새 에이전트" : "서버에서 찾은 새 에이전트"), logos, el("strong", "", "추가하기 ›"));
      foundBar.addEventListener("click", () => openAddAgent(found[0].id));
    }
    if (foundBar) shared.append(foundBar);
    out.push(shared);

    if (cur?.p) toSide(...providerDetail(cur.p));
    else if (cur) toSide(...agentDetail(cur, { isOn, toggle, arkismOn, hook, tools }));
    return out;
  }
  // AI 연결하기: until some AI has a login or a key, one card on top says the three steps and offers the AI this PC found.
  function startCard(host) {
    const ready = models.providers().some((p) => (p.keys || []).length || (p.accounts || []).some((x) => x.status === "connected"));
    if (ready || state.data.providers == null) return [];
    const c = el("section", "pg-card ag-start");
    c.append(el("strong", "", "AI 연결하기"), el("p", "pg-hint", "AI를 하나 연결하면 Arkism이 기억과 스킬을 그 AI에 이어 줘요."));
    const steps = el("ol", "ag-steps");
    for (const t of ["쓸 AI 고르기", "로그인하거나 API 키 넣기", "연결 시험"]) steps.append(el("li", "", t));
    const acts = el("div", "v4-side-actions");
    const found = host.filter((a) => a.found && models.agentSource(a.id)).slice(0, 3);
    for (const a of found) {
      acts.append(button(`${a.name} 연결`, "primary", null, async () => {
        if (!agentWanted(a)) await agentRequest({ agent: a.id, kind: "agent", name: a.name, enabled: true, skills_dir: (a.skills_dirs || [])[0] }, `${a.name}를 켰어요.`);
        selAgent = a.id;
        render(false);
        models.openAccountHelp(models.agentSource(a.id).p);
      }));
    }
    acts.append(button("API 키로 연결", found.length ? "" : "primary", null, () => models.addProvider((pid) => { selAgent = `provider:${pid}`; }, openAddCLI)));
    const local = state.mode === "local", names = found.map((a) => a.name).join(" · ");
    c.append(steps, el("small", "dim", found.length ? (local ? `이 PC에서 찾은 AI: ${names}` : `서버에서 찾은 AI: ${names}`)
      : local ? "이 PC에서 찾은 AI 앱이 없어요. API 키로 연결하거나 AI 앱을 설치한 뒤 다시 열어 주세요."
        : "서버에서 찾은 AI 앱이 없어요. API 키로 연결하거나 AI 앱을 설치한 뒤 다시 열어 주세요."), acts);
    return [c];
  }
  // A provider row: logo, name, how many keys and models are on; no switch (its models are turned on one by one).
  function providerRow(e, on) {
    const { p } = e;
    const row = el("div", `ag-row${on ? " on" : ""}`);
    const info = el("button", "ag-row-main");
    info.type = "button";
    const top = el("div", "ag-row-top");
    top.append(el("strong", "", p.name || p.id), el("span", "tag", p.custom || p.id.startsWith("custom-") ? "직접 추가" : "공급자"));
    const live = models.enabledByProvider().find((x) => models.rowKey(x) === models.rowKey(p))?.models.length || 0;
    info.append(top, el("small", "", models.usable(p) ? [`키 ${(p.keys || []).length}`, `모델 ${live}개 켜짐`].join(" · ") : "아직 연결 안 됨 · 로그인하거나 키를 넣어요"));
    const pick = () => { selAgent = e.key; openSide(); };
    info.addEventListener("click", pick);
    const go = el("button", "icon-btn plain ag-chev");
    go.type = "button";
    go.setAttribute("aria-label", `${p.name || p.id} 자세히`);
    go.append(icon("caret-right"));
    go.addEventListener("click", pick);
    row.append(models.logo(p), info, go);
    return row;
  }
  function providerDetail(p) {
    const head = el("div", "ag-detail-head");
    head.append(models.logo(p), el("strong", "", p.name || p.id));
    return [head, ...models.providerDetail(p)];
  }
  // Hermes runs our hooks only after the person allowed them in Hermes itself. Only its PC knows, so this app's own
  // diagnosis is asked, at most once a minute; status stays "" where Hermes is not on this PC.
  const hermes = { at: 0, status: "", waiting: false };
  async function checkHermes() {
    hermes.at = Date.now();
    const before = JSON.stringify(hermes);
    const c = await tauri.invoke("doctor", { fix: false }).then((r) => (r.checks || []).find((x) => x.id === "agent.hermes"), () => null);
    if (c) Object.assign(hermes, { status: c.status, waiting: !!c.details?.waiting });
    return JSON.stringify(hermes) !== before;
  }
  function hermesHooks() {
    if (tauri && Date.now() - hermes.at > 60000) void checkHermes().then((changed) => { if (changed && state.view === "settings" && state.settingsTab === "agents") render(false); });
    return hermes;
  }
  // The right column for the chosen row: who it is, its accounts or keys, its models, and how it is linked to Arkism.
  function agentDetail(e, { isOn, toggle, arkismOn, hook, tools }) {
    const { a, src } = e;
    const head = el("div", "ag-detail-head");
    head.append(logoOf(a), el("strong", "", e.api ? `${a.name} API` : a.name));
    const site = src && (AGENT_SITES[a.id] || AGENT_SITES[src.p.id]);
    if (site) {
      const link = el("a", "ag-site", `${site[0]} ↗`);
      link.href = site[1]; link.target = "_blank"; link.rel = "noreferrer";
      head.append(link);
    }
    head.append(agentSwitch(a, isOn(a), toggle));
    const parts = [head];
    // The same switch means two things: the built-in agents are only hidden from this app's tables.
    parts.push(el("small", "ag-switch-hint", a.found === false ? "설치되어 있지 않아 꺼 뒀어요. 설치하면 켤 수 있어요."
      : AGENTS.some(([k]) => k === a.id) ? "끄면 이 앱의 스킬 표에서만 숨겨요. 대화 수집은 그대로예요." : "끄면 Arkism이 이 에이전트의 스킬과 대화를 더 읽지 않아요."));
    if (src) {
      const acc = e.api ? models.agentKeys(src) : models.agentAccounts(src, a.name);
      // Figma 1583:88188: an agent that is not installed shows its account plainly, with nothing to rename.
      if (a.found === false) acc.querySelectorAll('.icon-btn:has(use[href="#i-pencil-simple"])').forEach((b) => b.remove());
      parts.push(acc, models.modelsCard(src.p, true));
    }
    const link = el("section", "ag-card ag-link");
    link.append(el("strong", "", "Arkism 연결"));
    const age = tools?.collected_at ? Math.round((Date.now() - new Date(tools.collected_at).getTime()) / 60000) : null;
    const dot = (ok, text) => { const s = el("span", `ag-state${ok ? " ok" : ""}`); s.append(el("i"), el("span", "", text)); return s; };
    const [hookCls, hookText] = hook(a.id);
    // 기억 연결 = Arkism's hooks and MCP server in this agent's settings; 지금 연결 puts them back (install-arkism).
    const hooks = a.id === "hermes" ? hermesHooks() : null;
    const linked = hooks?.status ? hooks.status === "ok" : hookCls === "ok" && (!!hooks || arkismOn(a.id)), part = hooks?.waiting || hookCls === "ok" || arkismOn(a.id);
    const memRow = kvRow("기억 연결", dot(linked, linked ? "연결됨" : part ? "일부만 연결됨" : "안 됨"));
    if (!linked && tauri && a.found !== false && !hooks?.waiting) {
      const fix = button("지금 연결", "primary small", null, async () => {
        fix.disabled = true;
        try {
          const setup = window.ArkismHomeStart.setupSummary(await tauri.invoke("agents_setup_retry"));
          if (setup?.connected.includes(a.id)) { notice(`${a.name}에 기억을 연결했어요. 에이전트를 다시 시작하면 적용돼요.`); hermes.at = 0; await reloadTools(); return; }
          if (!setup?.skipped.length) throw new Error(setup?.error || "not connected");
          notice(`설정 파일을 고치지 못해 연결하지 못했어요. 형식, 쓰기 권한, 같은 이름의 항목을 확인하고 다시 누르세요: ${setup.skipped.join(", ")}`); fix.disabled = false;
        }
        catch { notice("기억을 연결하지 못했어요. 설정 › 더 보기 › 정보 › 문제 해결에서 바로 고치기를 눌러 보세요."); fix.disabled = false; }
      });
      memRow.append(fix);
    }
    const why = el("details", "key-adv ag-link-more");
    why.append(el("summary", "", "자세히"), kvRow("훅", dot(hookCls === "ok", hookCls === "ok" ? "연결됨 · 최근 PC 통신" : hookText)),
      kvRow("MCP", dot(arkismOn(a.id), arkismOn(a.id) ? "연결됨 · 기억·스킬 도구" : "연결 안 됨")));
    link.append(memRow, kvRow("대화 수집", isOn(a) ? `켜짐${age == null ? "" : ` · 마지막 ${age < 1 ? "방금" : `${age}분 전`}`}` : "꺼짐"));
    const seen = (tools?.pc_links || []).find((l) => l.agent === a.id)?.last_seen;
    if (seen || hooks && a.found !== false) link.append(kvRow("마지막 통신", seen ? ago(seen) : "아직 없음"));
    if (hooks?.waiting) {
      const row = kvRow("훅 허용", dot(false, "Hermes에서 허용해야 해요"));
      const again = button("다시 확인", "small", null, async () => { again.disabled = true; await checkHermes(); render(false); });
      row.append(again);
      link.append(row, el("p", "pg-hint", "지금은 Hermes에서 나눈 대화가 남지 않아요. 이 PC의 터미널에서 hermes chat을 실행하고, 훅을 허용할지 물을 때마다 y로 답한 뒤 새 대화를 여세요."));
    } else if (hooks && !linked && !tauri) {
      link.append(el("p", "pg-hint", "PC의 Arkism 앱에서 이 화면을 열면 Hermes에서 무엇을 눌러야 하는지 알려 줘요."));
    }
    link.append(why);
    const dirs = [...(a.skills_dirs || []).map((d) => kvRow("스킬", el("span", "mono", d))), ...(a.chats_dir ? [kvRow("대화", el("span", "mono", a.chats_dir))] : [])];
    if (dirs.length) why.append(el("strong", "ag-sub", "폴더"), ...dirs);
    parts.push(link);
    if (tools?.agents) {
      const rm = el("button", "link-btn ag-remove", "에이전트 제거");
      rm.type = "button";
      rm.addEventListener("click", async () => { if (await ask(`${a.name}를 목록에서 뺄까요? 에이전트 쪽 파일은 그대로 둬요.`)) void agentRequest({ agent: a.id, kind: "agent", name: a.name, enabled: false }, `${a.name}를 뺐어요.`); });
      parts.push(rm);
    }
    return parts;
  }
  // 추가 in 에이전트 추가 and 구독 추가: the hand-typed agent (name and skills folder) when there is one, else the picked one.
  // false: the typed fields are not usable, so the window stays open.
  function addAgent(manual, dir, chats, a) {
    if (manual) {
      const slug = manual.toLowerCase().replace(/[^a-z0-9]+/g, "-"); // runs collapse to one dash, so no "--" remains
      const id = slug.replace(/^-|-$/g, "").replace(/^([^a-z])/, "a$1").slice(0, 40);
      if (!id || !agentDirOk(dir)) { notice("영문 이름과 ~/ 나 C:\\ 로 시작하는 스킬 폴더를 써 주세요."); return false; }
      void agentRequest({ agent: id, kind: "agent", name: manual, enabled: true, skills_dir: dir, chats_dir: chats || undefined }, `${manual}를 추가했어요. 1분 안에 반영돼요.`);
    } else if (a) void agentRequest({ agent: a.id, kind: "agent", name: a.name, enabled: true, skills_dir: (a.skills_dirs || [])[0] }, `${a.name}를 추가했어요. 1분 안에 반영돼요.`);
    return true;
  }
  // 구독 추가 (Figma 1361:3819), from 제공자 추가 › 구독요금제: the agent CLIs this PC knows, each with its login state.
  // 추가 turns the picked one on like 에이전트 추가 does, or opens its row when it is on already; logins stay in the CLI.
  function openAddCLI() {
    const choices = (state.data.tools?.agents || []).filter((a) => !a.custom);
    const status = (a) => {
      const src = models.agentSource(a.id);
      const acc = src?.accounts.find((x) => x.status === "connected");
      if (acc) return { src, login: true, text: ["로그인됨", models.planName(acc.plan)].filter(Boolean).join(" · ") };
      if (!a.found) return { src, missing: true, text: "설치 안 됨" };
      return { src, text: src ? "설치됨 · 로그인 필요" : "설치됨" };
    };
    let sel = (choices.find((a) => status(a).login) || choices.find((a) => a.found))?.id || null;
    const dlg = el("dialog", "crew-dialog add-agent add-cli");
    const form = el("form");
    form.method = "dialog";
    const head = el("div", "dialog-head");
    const ht = el("div", "mp-head");
    ht.append(icon("terminal"), el("h2", "", "구독 추가"));
    const close = el("button", "icon-btn plain");
    close.value = "cancel";
    close.setAttribute("aria-label", "닫기");
    close.append(icon("x"));
    head.append(ht, close);
    const q = el("input");
    q.placeholder = "이름으로 찾기 · 예: codex, cursor";
    const findField = el("label", "field", "CLI 찾기");
    findField.append(q);
    const grid = el("div", "agent-choices");
    const name = el("input");
    name.placeholder = "예: Aider";
    const skillsDir = el("input");
    skillsDir.className = "mono";
    skillsDir.placeholder = "~/.aider/skills";
    const chatsDir = el("input");
    chatsDir.className = "mono";
    chatsDir.placeholder = "~/.aider/history";
    const f = (label, input) => { const l = el("label", "field", label); l.append(input); return l; };
    const manualBox = el("details", "key-adv cli-manual");
    manualBox.append(el("summary", "", "목록에 없는 CLI 직접 추가 (이름·스킬 폴더 지정)"), f("이름", name), f("스킬 폴더", skillsDir), f("대화 기록 폴더 (선택)", chatsDir));
    const result = el("div", "key-result");
    const draw = () => {
      const term = q.value.trim().toLowerCase();
      grid.replaceChildren(...choices.filter((a) => !term || a.name.toLowerCase().includes(term) || a.id.includes(term)).map((a) => {
        const st = status(a);
        const b = el("button", `agent-choice${sel === a.id ? " on" : ""}${st.missing ? " dim" : ""}`);
        b.type = "button";
        b.setAttribute("aria-pressed", String(sel === a.id));
        const t = el("div", "");
        t.append(el("strong", "", a.name), el("small", "dim", st.text));
        b.append(logoOf(a), t);
        b.addEventListener("click", () => { sel = a.id; name.value = ""; draw(); });
        return b;
      }));
      if (!choices.length) grid.append(el("p", "dim", "서버가 아직 CLI 목록을 보내지 않았어요. 잠시 뒤 다시 찾아 주세요."));
      // What the pick needs: a signed-in CLI is ready; one without a login is signed in on the server, in the CLI itself.
      const a = !name.value.trim() && choices.find((x) => x.id === sel);
      const st = a && status(a);
      result.hidden = !st?.src || st.missing;
      if (!result.hidden) {
        const n = (st.src.p.models || []).length;
        result.className = `key-result ${st.login ? "ok" : "bad"}`;
        const t = el("div");
        if (st.login) t.append(el("strong", "", `${a.name} 로그인을 확인했어요 · 모델 ${n}개`), el("small", "", `다른 계정을 쓰려면 계정 목록의 ‘다른 ${a.name} 계정 추가’를 눌러요`));
        else t.append(el("strong", "", `${a.name}에 로그인해 주세요`), el("small", "", models.canAppLogin(st.src.cli) ? "추가를 누르면 로그인 창이 열려요. 브라우저에서 로그인을 마치면 여기 보여요."
          : state.mode === "local" ? "추가를 누르면 로그인 명령이 보여요." : "구독 로그인은 서버에서 한 번 해 두면 돼요. 로그인하면 1분 안에 여기 보여요."));
        result.replaceChildren(icon(st.login ? "check-circle" : "warning-circle"), t);
      }
    };
    q.addEventListener("input", draw);
    name.addEventListener("input", () => { if (name.value.trim()) sel = null; draw(); });
    const body = el("div", "dialog-body");
    body.append(findField, grid, manualBox, result);
    const foot = el("div", "dialog-foot");
    const again = button("다시 찾기", "ghost", "arrows-clockwise", async () => {
      again.disabled = true;
      try { await Promise.all([reloadTools(), models.load()]); } finally { again.disabled = false; }
      choices.splice(0, choices.length, ...(state.data.tools?.agents || []).filter((a) => !a.custom));
      draw();
    });
    again.type = "button";
    const cancel = button("취소", "ghost");
    cancel.type = "submit";
    cancel.value = "cancel";
    const ok = button("추가", "primary");
    ok.type = "submit";
    ok.value = "ok";
    foot.append(again, el("span", "grow"), cancel, ok);
    form.append(head, body, foot);
    form.addEventListener("submit", (e) => {
      if (e.submitter?.value !== "ok") return;
      const a = choices.find((x) => x.id === sel);
      const st = !name.value.trim() && a && status(a);
      // Not signed in yet: the login window follows (this PC opens the CLI's own sign-in).
      const thenLogin = () => { if (st?.src && !st.login && !st.missing) setTimeout(() => models.openAccountHelp(st.src.p), 0); }; // after this window closes
      if (!name.value.trim() && a && agentWanted(a)) { selAgent = a.id; render(false); thenLogin(); return; } // on already: show its accounts
      if (!addAgent(name.value.trim(), skillsDir.value.trim(), chatsDir.value.trim(), a)) e.preventDefault();
      else thenLogin();
    });
    dlg.append(form);
    dlg.addEventListener("close", () => dlg.remove());
    document.body.append(dlg);
    draw();
    dlg.showModal();
  }
  // 08 에이전트 추가
  function openAddAgent(preselect) {
    const host = state.data.tools?.agents || [];
    const choices = host.filter((a) => !agentWanted(a) && !a.custom);
    let sel = preselect || choices.find((a) => a.found)?.id || null;
    const dlg = el("dialog", "crew-dialog add-agent");
    const form = el("form");
    form.method = "dialog";
    const head = el("div", "dialog-head");
    const ht = el("div", "");
    ht.append(el("h2", "", "에이전트 추가"), el("p", "", "목록에서 고르거나, 스킬 폴더를 직접 지정하세요."));
    const close = el("button", "icon-btn plain");
    close.value = "cancel";
    close.setAttribute("aria-label", "닫기");
    close.append(icon("x"));
    head.append(ht, close);
    const q = el("input");
    q.placeholder = "에이전트 이름으로 찾기";
    const grid = el("div", "agent-choices");
    const name = el("input");
    name.placeholder = "예: Aider";
    const skillsDir = el("input");
    skillsDir.className = "mono";
    skillsDir.placeholder = "~/.aider/skills";
    const chatsDir = el("input");
    chatsDir.className = "mono";
    chatsDir.placeholder = "~/.aider/history";
    const ok = button("추가", "primary");
    ok.type = "submit";
    ok.value = "ok";
    const draw = () => {
      const term = q.value.trim().toLowerCase();
      grid.replaceChildren(...choices.filter((a) => !term || a.name.toLowerCase().includes(term)).map((a) => {
        const b = el("button", `agent-choice${sel === a.id ? " on" : ""}`);
        b.type = "button";
        const t = el("div", "");
        const h = el("strong", "", a.name);
        if (a.found) h.append(el("small", "tag", "찾음"));
        t.append(h, el("small", "mono dim", (a.skills_dirs || [])[0] || ""));
        b.append(logoOf(a), t);
        b.addEventListener("click", () => { sel = a.id; name.value = ""; draw(); });
        return b;
      }));
      if (!choices.length) grid.append(el("p", "dim", "목록의 에이전트는 모두 켜져 있어요."));
      const manual = name.value.trim();
      if (manual) ok.textContent = `${manual} 추가`;
      else if (sel) ok.textContent = `${choices.find((a) => a.id === sel)?.name || ""} 추가`;
      else ok.textContent = "추가";
    };
    q.addEventListener("input", draw);
    name.addEventListener("input", () => {
      if (name.value.trim()) {
        sel = null;
      }
      draw();
    });
    const manualBox = el("div", "agent-manual");
    const mh = el("div", "agent-manual-head");
    mh.append(icon("plus"), el("strong", "", "직접 추가"), el("small", "dim", "목록에 없는 에이전트"));
    const f = (label, input) => { const l = el("label", "field", label); l.append(input); return l; };
    manualBox.append(mh, f("이름", name), f("스킬 폴더", skillsDir), f("대화 기록 폴더 (선택)", chatsDir));
    const body = el("div", "dialog-body");
    body.append(q, grid, manualBox);
    const foot = el("div", "dialog-foot");
    const cancel = button("취소", "ghost");
    cancel.type = "submit";
    cancel.value = "cancel";
    foot.append(cancel, ok);
    form.append(head, body, foot);
    form.addEventListener("submit", (e) => {
      if (e.submitter?.value !== "ok") return;
      if (!addAgent(name.value.trim(), skillsDir.value.trim(), chatsDir.value.trim(), choices.find((x) => x.id === sel))) e.preventDefault();
    });
    dlg.append(form);
    dlg.addEventListener("close", () => dlg.remove());
    document.body.append(dlg);
    draw();
    dlg.showModal();
  }

  // Categories are edited in a draft and saved together.
  let draft = null;
  const catTalk = {}; // AI로 다시 분류 talk (ai-chat.js state)
  let open = null;
  const dirty = () => draft && JSON.stringify(draft) !== JSON.stringify(prefs.categories);
  // Figma 198:6220: a table of categories on the left, the open one's editor on the right.
  function tabCategories() {
    draft ||= structuredClone(prefs.categories);
    const skills = state.data.skills;
    if (!draft.some((c) => c.id === open)) open = draft[0]?.id || null;
    const g = el("section", "pg-group v4-plain");
    const list = el("div", "v4-table cat-table");
    const th = el("div", "v4-tr th");
    th.append(el("span", "", "카테고리"), el("span", "", "스킬"), el("span", "", "규칙"));
    list.append(th);
    draft.forEach((cat, i) => {
      const mine = skills.filter((sk) => categoryOf(sk, draft)?.id === cat.id);
      const row = el("button", `v4-tr${open === cat.id ? " selected" : ""}`);
      row.type = "button";
      row.setAttribute("aria-pressed", String(open === cat.id));
      const name = el("strong", "");
      name.append(icon(cat.icon, "icon dim"), cat.name || "이름 없음");
      row.append(name, el("span", "mono", String(mine.length)), el("span", "cat-rules", ruleSummary(cat)));
      row.addEventListener("click", () => { open = cat.id; openSide(); });
      list.append(row);
      if (open === cat.id) toSide(catEditor(cat, i, mine));
    });
    if (!draft.length) { list.append(el("p", "pg-hint", "카테고리가 없어요. ‘새 카테고리’로 만들어요.")); toSide(sideNote("카테고리를 고르면 여기서 이름과 규칙을 고쳐요.")); }
    const add = button("새 카테고리", "", "plus", () => {
      const id = `c${Date.now().toString(36)}`;
      draft.push({ id, name: "새 카테고리", icon: "stack", rules: [["name", ""]] });
      open = id;
      openSide();
    });
    const rest = skills.filter((sk) => !categoryOf(sk, draft)).length;
    // AI로 전부 다시 분류 (ai-chat.js): the category persona puts each unsorted skill in one category; each category
    // it fills is a proposal (name rules there), nothing is kept before 저장.
    const ai = window.ArkismAIChat.button({ state: catTalk, label: "AI로 전부 다시 분류", title: "AI로 다시 분류", sub: "분류 안 된 스킬을 맞는 카테고리에 넣어요",
      greeting: "분류 안 된 스킬을 지금 카테고리에 나눠 넣을게요. 기준이 있으면 말해 주세요.", placeholder: "예: 깃 관련은 전부 릴리스로",
      quick: ["전부 분류해 줘", "확실한 것만 넣어 줘"],
      ask: async (want) => {
        const todo = skills.filter((sk) => !categoryOf(sk, draft || prefs.categories));
        const cats = draft || prefs.categories;
        if (!todo.length || !cats.length) return { say: cats.length ? "분류 안 된 스킬이 없어요." : "카테고리를 먼저 만들어 주세요." };
        const skillLines = todo.slice(0, 150).map((sk) => `${sk.name}: ${(sk.description || "").slice(0, 100)}`).join("\n");
        const prompt = `Categories: ${cats.map((c) => c.name).join(", ")}\nThe owner says: ${want}\n\nSkills (name: description):\n${skillLines}\n\nShape: {"skill name": "category name"}, using only the categories above. Leave out a skill no category fits.`;
        const a = await assist("json", prompt, { purpose: "category" });
        if (a.status !== "done") throw new Error(a.error || "AI가 답하지 못했어요");
        const text = a.output || "";
        const start = text.indexOf("{");
        const end = text.lastIndexOf("}");
        const map = start >= 0 && end > start ? JSON.parse(text.slice(start, end + 1)) : {};
        const by = new Map();
        for (const [skill, catName] of Object.entries(map)) {
          const cat = cats.find((c) => c.name === catName);
          if (!cat || !todo.some((sk) => sk.name === skill)) continue;
          by.set(cat.id, [...(by.get(cat.id) || []), skill]);
        }
        const props = [...by].map(([id, names]) => ({ label: cats.find((c) => c.id === id).name, from: [], to: names, apply: () => {
          draft ||= structuredClone(prefs.categories);
          const cat = draft.find((c) => c.id === id);
          if (!cat) return false;
          cat.rules = [...cat.rules.filter(([, v]) => v.trim()), ...names.filter((n) => !cat.rules.some(([k, v]) => k === "name" && v === n)).map((n) => ["name", n])];
          render(false);
        } }));
        const n = props.reduce((t, p) => t + p.to.length, 0);
        return { say: n ? `${n}개를 ${props.length}개 카테고리에 나눠 넣자고 제안해요. 아래에서 보고 적용한 뒤 저장해 주세요.` : "AI가 맞는 카테고리를 찾지 못했어요.", props };
      } });
    toHead(add);
    const restBar = el("div", "v4-bar");
    const restText = el("div", "");
    restText.append(el("span", "", `분류 안 된 스킬 ${rest}개`));
    restBar.append(restText, ai.dock); // AI at the right end of this row; its purple list below it
    g.append(list, restBar, ai);
    const out = [g];
    if (dirty()) {
      const bar = el("div", "pg-save");
      bar.append(el("span", "", "저장하지 않은 변경이 있어요."),
        button("취소", "ghost", null, () => { draft = null; render(false); }),
        button("저장", "primary", null, () => {
          draft.forEach((c) => { c.rules = c.rules.filter(([, v]) => v.trim()); c.name = c.name.trim() || "이름 없음"; });
          prefs.categories = draft; draft = null; savePrefs();
          // A filter on a category that no longer exists would hide every skill with no chip left to clear it.
          if (state.skillCat !== "all" && !(state.skillCat === "none" ? prefs.categories.length : prefs.categories.some((c) => c.id === state.skillCat))) state.skillCat = "all"; notice("카테고리를 저장했어요."); render(false);
        }));
      out.push(bar);
    }
    return out;
  }
  function catEditor(cat, i, mine) {
    const box = el("div", "cat-body");
    box.append(el("h2", "v4-side-title", cat.name || "이름 없음"));
    const name = el("input"); name.value = cat.name; name.maxLength = 30; name.setAttribute("aria-label", "카테고리 이름");
    name.addEventListener("input", () => { cat.name = name.value; });
    name.addEventListener("change", () => render(false));
    const nameField = el("label", "field", "이름"); nameField.append(name);
    const icons = el("div", "icon-pick");
    for (const n of CAT_ICONS) {
      const b = el("button", `icon-btn${n === cat.icon ? " on" : ""}`);
      b.type = "button"; b.setAttribute("aria-label", n); b.setAttribute("aria-pressed", String(n === cat.icon));
      b.append(icon(n));
      b.addEventListener("click", () => { cat.icon = n; render(false); });
      icons.append(b);
    }
    const iconField = el("div", "field", "아이콘"); iconField.append(icons);
    const top = el("div", "cat-top"); top.append(nameField, iconField);
    box.append(top, el("div", "pg-sub", "자동 분류 규칙 · 하나라도 맞으면"));
    cat.rules.forEach((rule, ri) => {
      const r = el("div", "rule");
      const kind = el("select");
      kind.setAttribute("aria-label", "규칙 종류");
      for (const [k, label] of RULE_KINDS) { const o = el("option", "", label); o.value = k; o.selected = k === rule[0]; kind.append(o); }
      kind.addEventListener("change", () => { rule[0] = kind.value; render(false); });
      const val = el("input", "mono"); val.value = rule[1]; val.placeholder = rule[0] === "name" ? "commit-*" : "git"; val.setAttribute("aria-label", "규칙 값");
      val.addEventListener("change", () => { rule[1] = val.value; render(false); });
      const del = el("button", "icon-btn plain"); del.type = "button"; del.setAttribute("aria-label", "조건 지우기"); del.append(icon("x"));
      del.addEventListener("click", () => { cat.rules.splice(ri, 1); render(false); });
      r.append(kind, val, del);
      box.append(r);
    });
    box.append(button("조건 추가", "ghost", "plus", () => { cat.rules.push(["name", ""]); render(false); }));
    const now = el("div", "match");
    now.append(icon("check"), "지금 맞는 스킬:");
    if (!mine.length) now.append(el("span", "pg-hint", "없어요"));
    // The same skill in two agents' folders is one name here.
    const names = [...new Set(mine.map((sk) => sk.name))];
    for (const n of names.slice(0, 12)) now.append(el("code", "", n));
    if (names.length > 12) now.append(el("span", "pg-hint", `외 ${names.length - 12}개`));
    box.append(now);
    const foot = el("div", "cat-foot");
    const up = button("위로", "ghost", null, () => { if (i) { [draft[i - 1], draft[i]] = [draft[i], draft[i - 1]]; render(false); } });
    up.disabled = i === 0;
    foot.append(up, button("카테고리 지우기", "ghost danger", "trash", () => { draft.splice(i, 1); open = null; render(false); }));
    box.append(foot);
    return box;
  }

  // 설정 › 일반 › 업데이트 (was its own tab, Figma 198:6306): the version line with 다시 확인 / 지금 업데이트. Desktop only.
  function updateGroup() {
    const g = group("업데이트"); // a build without an update feed says so in the status line (checkUpdate)
    const row = el("div", "v4-version");
    const left = el("div", "v4-version-text");
    // Figma 1367:4224: the status line, then "Arkism 0.1.4"; the server line sits below in the same shape.
    const ver = el("div", "v4-version-num");
    const shown = update.info ? update.info.current : update.current;
    ver.append(el("span", "", "Arkism"), el("strong", "mono", shown || "—"));
    left.append(el("small", "", update.text), ver);
    const acts = el("div", "v4-version-actions");
    const again = button(update.info?.newer ? "다시 확인" : update.label, update.info?.newer ? "" : "primary", null, () => {
      if (state.mode === "managed") void ctx.serverBanner?.check();
      return checkUpdate(false);
    });
    again.disabled = update.busy;
    acts.append(again);
    if (update.info?.newer) { const now = button("지금 업데이트", "primary", null, installUpdate); now.disabled = update.busy; acts.append(now); }
    row.append(left, acts);
    // The connected server gets its own line: version, build, status and its own update (serverVersion.mjs).
    g.append(row, ...(ctx.serverBanner && state.serverInfo !== undefined ? [ctx.serverBanner.row()] : []));
    if (!update.info && !update.busy && update.label === "업데이트 확인") void checkUpdate(false);
    return g;
  }

  // 설정 › 모양: 테마·글자 크기·화면 배율 (화면 언어는 설정 › 일반). 저장과 적용은 look.js가 맡는다.
  function tabAppearance() {
    const look = window.ArkismLook;
    const cur = look.get();
    const pick = (patch) => { look.set(patch); render(false); };
    const card = el("section", "pg-group v4-rows");
    const zoom = el("div", "zoom-control");
    zoom.append(button("", "", "minus", () => pick({ zoom: cur.zoom - look.ZOOM_STEP })),
      el("output", "", `${Math.round(cur.zoom * 100)}%`),
      button("", "", "plus", () => pick({ zoom: cur.zoom + look.ZOOM_STEP })),
      button("기본값", "", null, () => pick({ zoom: 1 })));
    zoom.querySelectorAll("button").forEach((b, i) => { if (i < 2) b.setAttribute("aria-label", i ? "화면 크게" : "화면 작게"); });
    const THEMES = [["system", "기기 설정대로"], ["light", "밝게"], ["dark", "어둡게"]], FONTS = [["sm", "작게"], ["md", "보통"], ["lg", "크게"], ["xl", "아주 크게"]];
    const langs = el("select", "ag-select");
    langs.setAttribute("aria-label", "화면 언어");
    langs.setAttribute("data-no-i18n", ""); // 언어 이름은 늘 그 언어로 보여 준다 (aria-label은 화면 문구라 번역된다)
    for (const [k, name] of look.languages) { const o = el("option", "", name); o.value = k; o.selected = k === cur.lang; langs.append(o); }
    langs.addEventListener("change", () => pick({ lang: langs.value }));
    card.append(line("글자 크기", "", segment(FONTS, cur.font, (k) => pick({ font: k }))),
      line("밝기", "", segment(THEMES, cur.theme, (k) => pick({ theme: k }))),
      line("화면 언어", "", langs),
      line("화면 배율", "Ctrl + 와 Ctrl − 로도 바꿔요", zoom));
    return card;
  }
  // Edit models.json through set_model_roles (설정 › 역할별 모델: 역할별 모델 and 스킬·MCP·플러그인).
  const roleField = (value, label, placeholder, secret) => {
    const i = el("input", "mono");
    i.value = value || ""; i.placeholder = placeholder || ""; i.setAttribute("aria-label", label);
    if (secret) { i.type = "password"; i.autocomplete = "off"; }
    return i;
  };
  // A model is picked from this PC's Ollama list (asked: no typed model names); with Ollama off there is no list, so it is typed.
  const EMBEDDING = /embed|bge|minilm|e5-|gte|arctic/i;
  const ollamaPick = (value, label, placeholder, models) => {
    if (!models.length) return roleField(value, label, placeholder);
    const s = el("select", "ag-select mono");
    s.setAttribute("aria-label", label);
    const now = value || placeholder; // what runs today stays picked, so opening the page never changes a model by itself
    for (const m of models.includes(now) ? models : [now, ...models]) { const o = el("option", "", m); o.value = m; s.append(o); }
    s.value = now;
    return s;
  };
  const roleSub = (label, input) => { const r = el("label", "v4-subfield"); r.append(el("span", "", label), input); return r; };
  const roleBlock = (row, ...extra) => { const b = el("div", "v4-role"); b.append(row, ...extra); return b; };
  const pick = (list, value, label, onChange) => {
    const s = el("select", "ag-select");
    s.setAttribute("aria-label", label);
    for (const [k, name] of list) { const o = el("option", "", name); o.value = k; o.selected = k === value; s.append(o); }
    s.addEventListener("change", () => onChange(s.value));
    return s;
  };
  const SKILL_JUDGE = [["same", "기본값"], ["fixed", "고정 규칙"], ["clef", "Clef"], ["jev", "Jev"]];
  const SUMMARY = [["basic", "스킬 설명 그대로"], ["chat", "내 모델"]];
  const SCANNERS = [["spector", "NVIDIA SkillSpector", "위험한 명령·비밀값 유출을 찾아요."],
    ["evaluator", "NVIDIA SkillEvaluator", "SKILL.md 품질을 0–100점으로 매겨요."],
    ["cisco", "Cisco Skill Scanner", "알려진 위험 패턴을 심각도로 나눠요."]];
  // Saves `patch` over the loaded roles and restarts the built-in Arkism. Empty secrets keep the saved ones.
  async function saveRoles(cur, patch) {
    notice("저장하고 Arkism을 다시 시작하는 중이에요.");
    try {
      const all = { ...cur, cloudflare_token: "", jev_key: "", picker_key: "", summary_key: "", ...patch };
      const roles = Object.fromEntries(Object.entries(all).filter(([k]) => !k.endsWith("_saved")));
      await tauri.invoke("set_model_roles", { roles });
      await startLocal();
      notice("저장했어요.");
      return true;
    } catch (e) { notice(String(e).includes("invalid") ? "모델 이름이나 주소를 확인해 주세요." : "저장하지 못했어요."); return false; }
  }
  function skillJudgeBlock(cur) {
    const savedHint = (k, placeholder) => (cur[`${k}_saved`] ? "저장됨 · 바꿀 때만 입력" : placeholder);
    const account = roleField(cur.cloudflare_account, "Cloudflare 계정 ID", "account id");
    const token = roleField("", "Cloudflare API 토큰", savedHint("cloudflare_token", "API token"), true);
    const jevKey = roleField("", "Jev API 키", savedHint("jev_key", "API key"), true);
    const judgeFields = {
      clef: [roleSub("Cloudflare 계정 ID", account), roleSub("Cloudflare API 토큰", token)],
      jev: [roleSub("Jev API 키", jevKey)],
    };
    const configured = ["clef", "jev"].includes(cur.judge) ? cur.judge : "fixed";
    let skillJudge = cur.skill_judge || "same";
    const skillBox = el("div", "v4-judge-fields");
    const skillUses = () => (skillJudge === "same" ? configured : skillJudge);
    const showJudge = () => skillBox.replaceChildren(...(judgeFields[skillUses()] || []));
    showJudge();
    const skillNode = roleBlock(line("스킬 판정", "",
      pick(SKILL_JUDGE, skillJudge, "스킬 판정 모델", (k) => { skillJudge = k; showJudge(); })), skillBox);
    const read = () => {
      const next = { skill_judge: skillJudge, cloudflare_account: account.value.trim(), cloudflare_token: token.value.trim(), jev_key: jevKey.value.trim() };
      const has = (k) => next[k] || cur[`${k}_saved`];
      if (skillUses() === "clef" && (!next.cloudflare_account || !has("cloudflare_token"))) { notice("Clef를 쓰려면 Cloudflare 계정 ID와 토큰이 필요해요."); return null; }
      if (skillUses() === "jev" && !has("jev_key")) { notice("Jev를 쓰려면 API 키가 필요해요."); return null; }
      return next;
    };
    return { skillNode, read };
  }
  // 스킬 요약·후보 찾기·보안 검사: the rest of the skill routing flow (summary → candidates → judge, scanned on the way in).
  function skillBlocks(cur) {
    const url = roleField(cur.summary_url, "요약 모델 주소", "http://127.0.0.1:11434/v1");
    const summaryLocal = !cur.summary_url || /^http:\/\/(127\.0\.0\.1|localhost):11434\b/.test(cur.summary_url); // as for 판별 모델: this PC's Ollama list
    const model = ollamaPick(cur.summary_model, "요약 모델", "qwen3:4b", summaryLocal ? (cur.ollama_models || []).filter((m) => !EMBEDDING.test(m)) : []);
    const key = roleField("", "요약 모델 API 키", cur.summary_key_saved ? "저장됨 · 바꿀 때만 입력" : "없으면 비워 두기", true);
    let summary = cur.summary || "basic";
    const subs = el("div", "v4-judge-fields");
    const showSubs = () => subs.replaceChildren(...(summary === "chat" ? [roleSub("주소", url), roleSub("모델", model), roleSub("API 키", key)] : []));
    showSubs();
    let candidates = String(cur.skill_candidates || 8);
    const counts = [["4", "4개"], ["6", "6개"], ["8", "8개"]];
    if (!counts.some(([k]) => k === candidates)) counts.unshift([candidates, `${candidates}개`]);
    const scanners = new Set(cur.scanners || SCANNERS.map(([k]) => k));
    // scanners_installed (model_roles): an engine this PC lacks says so instead of a switch that does nothing.
    const has = (k) => !cur.scanners_installed || cur.scanners_installed.includes(k);
    const scan = roleBlock(line("스킬 보안 검사", "기본 검사는 늘 돌아요. 이 PC에 설치된 엔진 중 함께 돌릴 것을 고르세요.", el("span")),
      ...SCANNERS.map(([k, name, hint]) => line(name, hint, has(k) ? sw(scanners.has(k), name, function (on) { if (on) scanners.add(k); else scanners.delete(k); scan.querySelector(`[aria-label="${name}"]`).setAttribute("aria-checked", String(on)); })
        : el("span", "tag", "설치 안 됨"))));
    const nodes = [
      roleBlock(line("스킬 요약", "",
        pick(SUMMARY, summary, "스킬 요약 모델", (k) => { summary = k; showSubs(); })), subs),
      roleBlock(line("스킬 후보 찾기", "",
        pick(counts, candidates, "스킬 후보 수", (k) => { candidates = k; }))),
    ];
    const read = () => {
      const next = { summary, summary_url: url.value.trim(), summary_model: model.value.trim(), summary_key: key.value.trim(),
        skill_candidates: Number(candidates), scanners: SCANNERS.map(([k]) => k).filter((k) => scanners.has(k)) };
      if (summary === "chat" && (!next.summary_url || !next.summary_model)) { notice("내 모델로 요약하려면 주소와 모델 이름이 필요해요."); return null; }
      if (summary === "chat" && !/^(https:\/\/|http:\/\/(127\.0\.0\.1|localhost)[:/])/.test(next.summary_url)) { notice("주소는 https이거나 이 PC(127.0.0.1)여야 해요."); return null; }
      return next;
    };
    return { nodes, scan, read };
  }
  // 역할별 모델 and 스킬·MCP·플러그인 share one models.json load and one 저장 (at the bottom of the second card, as in Figma).
  // Kept across re-renders of the tab so typed values survive; dropped when the tab changes.
  // kitProviders is the providers report the card's model pickers were drawn from; kitRedraw redraws them from a newer one.
  let kitCard = null, kitHasProviders = false, kitProviders = null, kitRedraw = [];
  const ROOTS = [["skills_root", "스킬 폴더"], ["mcp_root", "MCP 폴더"], ["plugins_root", "플러그인 폴더"]];
  const ROLE_MODELS = [["haiku", "Claude Haiku"], ["sonnet", "Claude Sonnet"], ["opus", "Claude Opus"]];
  const EMBED = [["auto", "자동 (Ollama가 있으면)"], ["ollama", "Ollama"], ["none", "끄기"]];
  // 설정 › 역할별 모델 on a server: each role's pick goes to POST /v1/providers/role_model and runs from the next call.
  // The first option names what the server runs with nothing picked (providers.role_defaults).
  // The built-in Arkism of 이 PC keeps the 기억 추출 and 반성·검토 picks the same way; own() is its models.json, whose
  // models run until something is picked. Returns the function that draws the rows again.
  const ENGINE = { fixed: "고정 규칙", clef: "Clef", jev: "Jev", chat: "내 모델" };
  const SCAN_NAMES = Object.fromEntries(SCANNERS.map(([k, name]) => [k, name]));
  const API_MODEL = "openai-compatible:";
  // An embedding space id (ollama:qwen3-embedding:0.6b:1024d:<hash>, gemini:<model>:<revision>:768d) as its model:
  // the provider, the dimensions and the prefix hash dropped. Short enough for the row; the full id is the title.
  function embedName(id) {
    const p = String(id || "").split(":");
    if (p.length > 2 && /^[0-9a-f]{16,}$/i.test(p.at(-1))) p.pop();
    if (p.length > 2 && /^\d+d$/.test(p.at(-1))) p.pop();
    if (p.length > 1) p.shift();
    return p.join(":");
  }
  function serverRoles(fill, rows, own = null) {
    const d = () => state.data.providers || {};
    const hint = Object.fromEntries(rows);
    async function save(role, patch, done) {
      try {
        models.publish((await request("/v1/providers/role_model", { method: "POST", body: JSON.stringify({ scope: state.scope, role, ...patch }) })).providers); // a providers read still out cannot undo the pick
        notice(done);
      } catch (e) { notice(e.message === "access_denied" ? "이 계정은 역할별 모델을 바꿀 수 없어요." : "저장하지 못했어요."); }
      draw();
    }
    const source = (picked) => pill(picked ? "내가 고름" : "기본값", picked);
    const controls = (...parts) => { const c = el("div", "v4-role-pick"); c.append(...parts.filter(Boolean)); return c; };
    // options: [[value, label]]; claude adds the models the host can run for the role: Anthropic ones through the
    // Claude CLI, and any other provider advertised for that role.
    function picker(role, title, defaultLabel, options, claude, ...extra) {
      const pick = d().roles?.[role] || {};
      const current = pick.model ? (pick.provider ? globalThis.ArkismModelPick.pickValue({ id: pick.provider, billing: pick.via }, pick.model) : pick.model) : "";
      const sel = el("select", claude ? "mp-assist" : "ag-select");
      sel.setAttribute("aria-label", `${title}: 모델`);
      // The host roles' defaults arrive with the runner's report; until then the server cannot name them.
      const runsNow = defaultLabel || "아직 확인 안 됨";
      sel.append(Object.assign(el("option", "", own ? `기본값 · ${runsNow}` : `서버 기본값 · ${runsNow}`), { value: "" }));
      for (const [v, name] of options) sel.append(Object.assign(el("option", "", name), { value: v }));
      // A pick made earlier and now off still shows (model-pick.js adds it).
      const runs = claude && d().role_options?.[role] || ["anthropic"];
      const groups = claude ? models.pickerGroups().filter((x) => runs.includes(x.id)) : [];
      globalThis.ArkismModelPick.fill(sel, groups, { current, group: models.modelGroup, onConnect: models.toAgents });
      sel.addEventListener("change", () => {
        const { provider, model, via } = globalThis.ArkismModelPick.parsePick(sel.value, groups);
        sel.disabled = true;
        void save(role, { model, ...(provider ? { provider } : {}), ...(via ? { via } : {}) }, model || own ? `${title}: ${sel.selectedOptions[0].label}. 다음 실행부터 써요.` : `${title}: 서버 기본값으로 돌아갔어요.`);
      });
      return controls(...extra, source(!!current), sel); // the select last, so every row lines up on the right
    }
    const engines = (role) => (d().role_options?.[role] || ["fixed"]).map((k) => [k, ENGINE[k] || k]);
    const def = (role) => d().role_defaults?.[role] || own?.()[`${role}_model`] || "";
    // haiku/sonnet/opus as the host reports them read as the model's name, an endpoint model (openai-compatible:<model>,
    // set on the server for extraction or review) as its own name; anything else is shown as reported.
    const modelName = (v) => ROLE_MODELS.find(([k]) => k === v)?.[1] || (v.startsWith(API_MODEL) ? `${v.slice(API_MODEL.length)} (API)` : globalThis.ArkismModelPick.claudeName(v));
    // 반성·검토 reports the reflection model, then the review's after a comma when the review runs another one.
    const reflectName = (v) => { const [lessons, review] = v.split(","); return review ? [`반성 ${modelName(lessons)}`, `검토 ${modelName(review)}`].join(" · ") : modelName(lessons); };
    const row = (title, right, ...extra) => roleBlock(line(title, hint[title], right), ...extra);
    function scanRow() {
      const installed = (def("skill_scan") || "").split(",").filter((k) => SCAN_NAMES[k]);
      const off = d().roles?.skill_scan?.off || [];
      const engineRows = installed.map((k) => line(SCAN_NAMES[k], SCANNERS.find(([x]) => x === k)[2],
        sw(!off.includes(k), SCAN_NAMES[k], (on) => void save("skill_scan", { off: on ? off.filter((x) => x !== k) : [...off, k] }, on ? `${SCAN_NAMES[k]}: 켰어요.` : `${SCAN_NAMES[k]}: 껐어요.`))));
      const note = installed.length ? null : el("p", "pg-hint", "이 서버에 설치된 검사 엔진이 없어요. 기본 검사만 돌아요.");
      return row("스킬 보안 검사", source(off.length > 0), ...engineRows, ...(note ? [note] : []));
    }
    function draw() {
      const summaryDef = def("skill_summary") === "basic" ? "스킬 설명 그대로" : modelName(def("skill_summary"));
      const counts = ["4", "6", "8"].map((k) => [k, `${k}개`]);
      const embed = el("select", "ag-select");
      embed.setAttribute("aria-label", "임베딩 모델");
      // The id names the embedder in full (provider:model:dims:hash); the option shows the model and keeps the id as its title.
      embed.append(Object.assign(el("option", "", `서버 기본값 · ${def("embed") === "none" ? "끄기" : embedName(def("embed")) || "아직 확인 안 됨"}`), { value: "", title: def("embed") }));
      embed.disabled = true; // one embedder per server: changing it means a server setting and a full re-index
      // A picked model Google keeps from this computer: the runs go on with the default (host.RoleModel).
      const kept = (role) => models.enabledByProvider().some((g) => g.why && g.models.includes(d().roles?.[role]?.model)) ? [el("p", "pg-hint", `${models.REGION} 지금은 기본값으로 일해요.`)] : [];
      const memory = [row("기억 추출", picker("extract", "기억 추출", modelName(def("extract")), [], true), ...kept("extract")),
        row("반성·검토", picker("reflect", "반성·검토", reflectName(def("reflect")), [], true), ...kept("reflect")),
        row("임베딩", controls(source(false), embed), el("p", "pg-hint", "이 서버가 돌릴 수 있는 임베딩은 이것 하나예요. 바꾸려면 서버 설정을 바꾸고 기억을 다시 색인해야 해요."))];
      const skill = [row("스킬 요약", picker("skill_summary", "스킬 요약", summaryDef, [["basic", "스킬 설명 그대로"]], true)),
        row("스킬 후보 찾기", picker("skill_candidates", "스킬 후보 찾기", def("skill_candidates") && `${def("skill_candidates")}개`, counts, false)),
        row("스킬 판정", picker("skill_judge", "스킬 판정", ENGINE[def("skill_judge")], engines("skill_judge"), false, button("최근 판정", "ghost small", null, () => go("manage")))),
        scanRow()];
      if (state.serverLacks?.has("role_model_picks")) { // an older server has no POST /v1/providers/role_model: show, do not offer
        for (const n of [...memory, ...skill]) for (const c of n.querySelectorAll("select, input, [role=switch]")) c.disabled = true;
        memory.unshift(el("p", "pg-hint", "서버 업데이트가 필요해요 · 이 서버는 역할별 모델 저장을 아직 몰라요."));
      }
      fill(memory, skill);
    }
    draw();
    kitRedraw.push(draw);
    return draw;
  }
  // 역할별 모델: one card per kind of work, no page title (the tab already names the page, asked three times).
  // The AI 도구 row (assist) opens 요청 처리; kitRedraw replaces it where it sits.
  let assistRow = null;
  function roleSections() {
    const secs = ["기억", "스킬", "요청 처리"].map((t) => { const g = group(t); g.classList.add("ag-roles"); const b = el("div", "v4-roles-body"); g.append(b); return { g, b }; });
    const fill = (memory, skill) => { secs[0].b.replaceChildren(...memory); secs[1].b.replaceChildren(...skill); secs[2].g.hidden = !assistRow; secs[2].b.replaceChildren(...(assistRow ? [assistRow] : [])); };
    return { cards: secs.map((x) => x.g), fill, fail: (node) => { secs.slice(1).forEach((x) => { x.g.hidden = true; }); secs[0].b.replaceChildren(node); } };
  }
  function agentRoleCards() {
    // Rebuilt once the providers report arrives, so a card drawn before it does not keep the older-server rows.
    // A newer report (a key or account added, removed or renamed in 설정 › 에이전트) redraws only the model pickers, so typed values stay.
    if (kitCard && kitHasProviders === (state.data.providers != null)) {
      if (kitProviders !== state.data.providers) { kitProviders = state.data.providers; kitRedraw.forEach((f) => f()); }
      return kitCard;
    }
    kitHasProviders = state.data.providers != null;
    kitProviders = state.data.providers; kitRedraw = [];
    // The runner reports new accounts, keys and their models on its own schedule: read the report again each time the tab opens.
    if (state.data.providers !== null) void models.load().then(() => { if (state.view === "settings" && state.settingsTab === "roles") render(false); });
    const roles = roleSections();
    assistRow = null;
    const kit = group("스킬·MCP·플러그인");
    kitCard = [...roles.cards, kit];
    // AI 도구 saves on its own (the providers report); servers without one have nothing to pick.
    if (state.data.providers != null) {
      assistRow = roleBlock(line("AI 도구", "", models.assistPicker()));
      kitRedraw.push(() => { const next = roleBlock(line("AI 도구", "", models.assistPicker())); assistRow.replaceWith(next); assistRow = next; });
    }
    const ROWS = [["기억 추출", ""],
      ["반성·검토", ""],
      ["임베딩", "기억을 뜻으로 찾을 때 써요. 바꾸면 기억을 다시 색인해요."]];
    const SKILL_ROWS = [["스킬 요약", ""], ["스킬 후보 찾기", ""],
      ["스킬 판정", ""], ["스킬 보안 검사", ""]];
    const kitBody = el("div", "v4-kit-body");
    kit.append(kitBody);
    if (!(tauri && state.mode === "local")) {
      // role_defaults comes with POST /v1/providers/role_model: a server without it cannot save a pick, so it shows none.
      if (state.data.providers?.role_defaults) {
        serverRoles(roles.fill, [...ROWS, ...SKILL_ROWS]);
      } else {
        // An older server keeps its role models in env on the host only.
        const fixed = ([t, hint]) => roleBlock(line(t, hint, pill("서버가 정함")));
        roles.fill(ROWS.map(fixed), SKILL_ROWS.map(fixed));
      }
      kitBody.append(el("p", "pg-hint", "서버에 연결해 쓰는 동안에는 서버가 정한 폴더 위치를 써요."));
      return kitCard;
    }
    let busy = false, own = {}, memory = [], drawMemory = null;
    // A newer report replaces only the first two rows, so what is typed in the rest stays.
    const putMemory = (rows) => { const two = rows.slice(0, 2); two.forEach((r, i) => memory[i]?.replaceWith(r)); memory = two; };
    const draw = (cur) => {
      const next = {};
      own = cur;
      const judge = skillJudgeBlock(cur);
      const skill = skillBlocks(cur);
      const embedModel = ollamaPick(cur.embed_model, "임베딩 모델", "qwen3-embedding:0.6b", (cur.ollama_models || []).filter((m) => EMBEDDING.test(m)));
      const embedSub = roleSub("Ollama 임베딩 모델", embedModel);
      embedSub.hidden = cur.embedder === "none";
      // A new embedder re-indexes every memory on save, so it asks first.
      const embedPick = pick(EMBED, cur.embedder || "auto", "임베딩", async (k) => {
        if (!await ask("임베딩을 바꿀까요?\n저장하면 기억을 모두 다시 색인해요. 기억이 많으면 시간이 걸려요.")) { embedPick.value = next.embedder || cur.embedder || "auto"; return; }
        next.embedder = k; embedSub.hidden = k === "none";
      });
      if (drawMemory) drawMemory(); else drawMemory = serverRoles(putMemory, [...ROWS, ...SKILL_ROWS], () => own);
      roles.fill([...memory, roleBlock(line(...ROWS[2], embedPick), embedSub)], [...skill.nodes, judge.skillNode, skill.scan]);
      const inputs = ROOTS.map(([k, label]) => [k, roleField(cur[k], label, "기본 위치")]);
      const folders = roleBlock(line("폴더 위치", "비워 두면 기본 위치를 써요", el("span")), ...inputs.map(([, i], n) => roleSub(ROOTS[n][1], i)));
      const actions = el("div", "pg-actions");
      actions.append(button("저장", "primary", null, async () => {
        if (busy) return;
        const patch = judge.read();
        const skillPatch = patch && skill.read();
        if (!skillPatch) return;
        Object.assign(patch, skillPatch);
        for (const [k, i] of inputs) {
          const v = i.value.trim();
          if (v && !/^(\/|[A-Za-z]:[\\/])/.test(v)) { notice("폴더 위치는 / 또는 드라이브 문자(C:\\)로 시작하는 전체 경로여야 해요."); return; }
          patch[k] = v;
        }
        Object.assign(patch, next, { embed_model: embedModel.value.trim() || "qwen3-embedding:0.6b" });
        busy = true;
        try { if (await saveRoles(cur, patch)) load(); } finally { busy = false; }
      }));
      kitBody.replaceChildren(more("자세히 · 폴더 위치", folders), actions);
    };
    const load = () => tauri.invoke("model_roles").then(draw, () => roles.fail(el("p", "pg-hint", "역할별 모델을 읽지 못했어요.")));
    load();
    return kitCard;
  }

  // 설정 › 연결 (Figma 293:18786): 연결 방식 on the left; what is connected now, switching back and 진단 on the right.
  // 연결된 앱 · API 키 (api-keys.js): keys for assistant apps, on the desktop app and the web screens alike.
  // An assistant that waits to be connected (connect-requests.js) stands above everything else on the tab.
  function appLinks() {
    const kit = { el, button, group, request, query, notice, scope: () => state.scope }, keys = window.ArkismApiKeys?.section(kit) || null;
    const asks = window.ArkismConnectRequests?.section({ ...kit, generation: () => state.connection?.generation, changed: () => keys?.reload(), expected: !!state.data?.connects?.length }) || null;
    return (...rest) => [asks, ...rest, keys].filter(Boolean);
  }
  function tabConnect() {
    // 연결 방식: 이 PC(내장) 또는 SSH. SSH는 서버의 Arkism을 터널로 잇는다 — 토큰·주소를 넣을 일이 없다.
    const g = group("연결 방식");
    // Web screens (memoryd /app/): SSH, this-PC mode and the model router token belong to the desktop app.
    if (state.defaults.web) {
      g.append(el("p", "pg-hint", `웹 화면으로 이 서버(${location.host})에 연결돼 있어요.`));
      const acts = el("div", "pg-actions mode-actions");
      acts.append(button("연결 끊기", "ghost", null, disconnect));
      g.append(acts);
      return appLinks()(g);
    }
    const modes = [];
    if (state.defaults.local) modes.push(["local", "이 PC", "이 PC에서 Arkism을 실행해요. 인터넷 없이도 돼요."]);
    modes.push(["ssh", "SSH로 연결", "서버의 Arkism을 SSH로 이어요. 서버에서 따로 할 일은 없어요."]);
    let pick = state.mode === "local" ? "local" : "ssh";
    const cards = el("div", "mode-cards"), body = el("div", "mode-body"), actions = el("div", "pg-actions mode-actions");
    const form = sshFields(state.ssh);
    const out = el("p", "pg-hint mode-out");
    out.setAttribute("role", "status");
    const say = (text, bad) => { out.textContent = text; out.classList.toggle("warn", !!bad); };
    const test = button("SSH 테스트", "", null, async () => {
      test.disabled = true;
      say("확인하는 중…");
      const r = await sshTest(form.read());
      say(r.text, !r.ok);
      test.disabled = false;
    });
    // '이 PC' 카드 아래: 저장 위치 (처음 실행 화면과 같은 줄, modules/appConnection.mjs 의 storageRow).
    const storage = tauri && state.defaults.local ? storageRow() : null;
    // 저장 위치 rarely changes: folded under 자세히 (the default folder needs nothing).
    const storageMore = storage && more("자세히 · 저장 위치", storage.node);
    const save = button("저장하고 다시 연결", "primary", null, async () => {
      if (pick === "local") {
        // changed() reads false until the lookup ends, so a folder typed meanwhile would be dropped.
        // A failed lookup already shows its error in the storage row.
        if (storage && !(await storage.ready)) return;
        if (state.mode !== "local") {
          if (storage?.changed() && !(await storage.save())) return;
          useLocal();
          return;
        }
        if (!storage?.changed()) { say("이미 이 PC의 Arkism을 쓰고 있어요."); return; }
        if (!(await window.ask(`저장 위치를 바꿀까요?\n\n지금 데이터는 옮기지 않고 ${storage.loc.path}에 그대로 둬요. 새 폴더가 비어 있으면 빈 Arkism으로 시작해요.`, "바꾸기"))) return;
        const l = await storage.save();
        if (l) say(l.next === l.path ? "저장 위치를 바꿨어요." : "앱을 다시 열면 새 위치에서 시작해요.");
        return;
      }
      save.disabled = true;
      say("연결하는 중…");
      try {
        await sshConnect(form.read());
        say(`${sshLabel(state.ssh)}에 연결했어요.`);
      } catch (e) {
        say(e.message, true);
      } finally {
        save.disabled = false;
      }
    });
    const off = button("연결 끊기", "ghost", null, disconnect);
    const draw = () => {
      cards.replaceChildren(...modes.map(([key, title, text]) => {
        const c = el("button", `mode-card${key === pick ? " active" : ""}`);
        c.type = "button";
        c.setAttribute("aria-pressed", String(key === pick));
        const h = el("span", "mode-card-title");
        h.append(el("span", "", title)); // Figma 293:18786: no icons on the mode cards
        if (key === pick) h.append(icon("check"));
        c.append(h, el("span", "mode-card-text", text));
        c.addEventListener("click", () => { pick = key; say(""); draw(); });
        return c;
      }));
      // 고른 카드 아래에는 그 모드의 설정만: SSH 폼 또는 저장 위치.
      body.replaceChildren(...(pick === "ssh" ? [form.node, el("p", "pg-hint", "SSH 키 또는 비밀번호로 접속해요. 비밀번호는 이 PC의 키체인에 저장해 다시 묻지 않고, 연결 끊기를 누르면 지금 연결된 서버의 비밀번호를 지워요.")] : storage ? [storageMore] : []));
      // 연결 끊기: only while on a server; next launch goes back to the first-run choice.
      // Figma 1282:82528: 연결 끊기 | 저장하고 다시 연결 | SSH 테스트
      actions.replaceChildren(...(pick === "ssh" && state.mode !== "local" ? [off] : []), save, ...(pick === "ssh" ? [test] : []));
    };
    draw();
    g.append(cards, body, out, actions);
    // 모델 중계기 (gateway-token.js): its own group under 연결 방식, so the page needs no right column.
    const gw = window.ArkismGatewayToken?.({ el, button, tauri, notice })?.side((_, ...nodes) => { const d = el("div", "gw-sec"); d.append(...nodes); return d; });
    if (!gw) return appLinks()(g);
    // The token is made again by itself when missing (gateway-token.js); only a failure shows the card, outside 자세히.
    const [alertCard, ...rest] = gw;
    return appLinks()(g, alertCard, more("자세히 · 모델 라우터 토큰", ...rest));
  }
  // 설정 › 고급 (Figma 198:6392): 수집·데이터·지우기 on the left; 진단, 설정 옮기기, ComfyUI on the right.
  function tabAdvanced() {
    const comfy = group("ComfyUI", "이미지 프롬프트의 ‘ComfyUI에서 열기’가 여는 주소예요.");
    const cu = el("input");
    cu.type = "url";
    cu.placeholder = "http://127.0.0.1:8188";
    cu.value = prefs.comfyUrl || "";
    cu.maxLength = 512;
    const bad = el("p", "pg-hint warn"); bad.setAttribute("role", "alert"); bad.hidden = true;
    cu.addEventListener("change", () => {
      const url = window.ArkismPreferenceTransfer.comfyAddress(cu.value);
      bad.textContent = url === null ? "주소는 http://나 https://로 시작하고 띄어쓰기가 없어야 해요." : "";
      bad.hidden = url !== null;
      cu.setAttribute("aria-invalid", String(url === null));
      if (url === null) return; // the address saved before stays
      prefs.comfyUrl = url;
      savePrefs();
      notice("ComfyUI 주소를 저장했어요.");
    });
    const cf = el("label", "field wide", "주소");
    cf.append(cu);
    comfy.append(cf, bad);
    // 가져오기: 파일을 고르면 내용을 검사하고, 하나라도 틀리면 아무것도 바꾸지 않는다.
    const currentAccount = async () => {
      const owner = JSON.stringify([state.server, state.token, state.scope]);
      const caps = await request(`/v1/capabilities?${query()}`);
      if (owner !== JSON.stringify([state.server, state.token, state.scope])) throw new Error("changed_identity");
      return { ...caps, scope: { ...state.scope } };
    };
    const importError = (e) => ({ other_account: "다른 계정에서 내보낸 파일이에요. 그 계정으로 로그인한 뒤 가져와 주세요.", other_scope: "다른 작업 범위에서 내보낸 파일이에요. 설정 › 연결의 범위를 맞춰 주세요." })[e?.message] || "가져오지 못했어요. Arkism에서 내보낸 파일인지 확인해 주세요. 기존 설정은 그대로예요.";
    const transfer = group("화면 설정 옮기기", "화면·정렬·분류 설정을 파일로 옮겨요.");
    transfer.append(button("화면 설정 내보내기", "", null, () => {
      try {
        const text = window.ArkismPreferenceTransfer.export((key) => localStorage.getItem(key));
        saveFile("arkism-preferences.json", text, "application/json");
        notice("설정 파일 다운로드를 시작했어요. 저장되면 다른 기기의 설정 › 더 보기에서 가져오세요."); // a link click cannot tell whether the save went through
      } catch (_) { notice("설정 파일을 만들지 못했어요. 기존 설정은 그대로예요."); }
    }), button("화면 설정 가져오기", "", null, async () => {
      const text = await pickFile();
      if (!text) return;
      try {
        window.ArkismPreferenceTransfer.import(text, (k) => localStorage.getItem(k), (k, v) => localStorage.setItem(k, v));
        notice("설정을 가져왔어요. 화면을 다시 불러와요.");
        setTimeout(() => location.reload(), 600);
      } catch (e) { notice(importError(e)); }
    }));
    const memoryTransfer = group("기억 정리 설정 옮기기", "‘유지’한 기억과 정리 설정을 옮겨요. 같은 계정에서만 가져올 수 있어요.");
    memoryTransfer.append(button("기억 정리 설정 내보내기", "", null, async () => {
      const owner = JSON.stringify([state.server, state.token, state.scope]);
      try {
        const caps = await request(`/v1/capabilities?${query()}`);
        if (owner !== JSON.stringify([state.server, state.token, state.scope]) || ["workspace_id", "project_id", "user_id", "agent_id"].some(k => (caps.scope?.[k] || "") !== (state.scope[k] || ""))) throw new Error("changed_identity");
        const text = window.ArkismPreferenceTransfer.exportMemory(k => localStorage.getItem(k), { ...caps, server: state.server });
        saveFile("arkism-memory-preferences.json", text, "application/json");
        notice("기억 정리 설정을 저장했어요. 같은 계정으로 로그인한 앱의 설정 › 더 보기에서 가져오세요.");
      } catch (_) { notice("기억 정리 설정을 내보내지 못했어요. 로그인과 연결 상태를 확인해 주세요."); }
    }), button("기억 정리 설정 가져오기", "", null, async () => {
      const text = await pickFile();
      if (!text) return;
      try {
        const n = window.ArkismPreferenceTransfer.importMemory(text, await currentAccount(), (k) => localStorage.getItem(k), (k, v) => localStorage.setItem(k, v));
        notice(`기억 정리 설정을 가져왔어요. 유지하기로 한 기억 ${n}개를 더했어요. 화면을 다시 불러와요.`);
        setTimeout(() => location.reload(), 600);
      } catch (e) { notice(importError(e)); }
    }));
    const skillTransfer = group("스킬 제안 옮기기", "스킬 제안 초안과 숨긴 제안을 옮겨요. 같은 계정에서만 가져올 수 있고, 초안 본문이 들어 있어요.");
    const verifiedSkillOwner = async owner => {
      const caps = await request(`/v1/capabilities?${query()}`);
      if (!owner || ctx.skillPrefs.current() !== owner || !ctx.skillPrefs.matches(caps)) throw new Error("changed_identity");
      return { ...caps, server: state.server };
    };
    const exportSkills = async legacy => {
      const owner = ctx.skillPrefs.current();
      try {
        const identity = await verifiedSkillOwner(owner);
        const text = window.ArkismPreferenceTransfer.exportSkills(legacy ? k => localStorage.getItem(k) : owner.read, identity, legacy ? "legacy-unscoped" : "account-scoped");
        saveFile("arkism-skill-preferences.json", text, "application/json");
        notice("스킬 제안을 저장했어요. 같은 계정으로 로그인한 앱의 설정 › 더 보기에서 가져오세요.");
      } catch (_) { notice("스킬 제안을 내보내지 못했어요. 로그인과 연결 상태를 확인해 주세요."); }
    };
    skillTransfer.append(button("스킬 제안 내보내기", "", null, () => exportSkills(false)), button("스킬 제안 가져오기", "", null, async () => {
      const owner = ctx.skillPrefs.current();
      const text = await pickFile();
      if (!text) return;
      try {
        const identity = await verifiedSkillOwner(owner);
        const n = window.ArkismPreferenceTransfer.importSkills(text, identity, owner.read, owner.write);
        notice(owner.sessionOnly ? "스킬 제안을 가져왔어요. 이 브라우저에서 저장할 수 없어 이번 연결에서만 볼 수 있어요." : `스킬 제안 초안 ${n}개를 가져왔어요. 검토에서 볼 수 있어요.`);
      } catch (e) { notice(importError(e)); }
    }));
    if (["arkism.skillSuggest", "arkism.similarDismissed"].some(k => stored(k) !== null)) {
      skillTransfer.append(button("계정 구분 전 스킬 제안 내보내기", "", null, () => exportSkills(true)));
    }
    // Right column: the same groups, flattened into short sections (the long notes stay as one line under each title).
    // Moving settings and the ComfyUI address are rare: one folded 자세히 (문제 해결 lives in 정보).
    toSide(more("자세히 · 설정 옮기기·ComfyUI", sideSec("설정 옮기기", ...[transfer, memoryTransfer, skillTransfer].map((grp) => {
      const box = el("div", "v4-transfer");
      box.append(el("strong", "", grp.querySelector("h2").textContent), ...[...grp.childNodes].filter((n) => n.tagName !== "H2"));
      return box;
    })), asSide(comfy)));
    // shortcut: the UI has no dev-build flag, so 속도 기록 is folded instead of hidden; gate it if one is added.
    return [...dataGroup(), ctx.privacyGroup(), more("자세히 · 속도 기록", speedGroup())];
  }
  // 속도 기록 (perf.js): the slowest kinds first; 100ms or more is what a person notices as a stall.
  const SPEED = { "load.all": "목록 모두 불러오기", "load.usage": "사용 기록 불러오기", longtask: "화면이 멈칫한 시간" };
  const SPEED_SCREEN = { todo: "검토", memories: "기억", skills: "스킬", tools: "플러그인", settings: "설정" };
  const speedName = (kind) => SPEED[kind] || `${SPEED_SCREEN[kind.split(".")[1]] || "다른 화면"} · ${kind.startsWith("sync.") ? "새로고침" : "화면 그리기"}`;
  function speedGroup() {
    const g = group("속도 기록", "화면을 불러오고 그린 시간이에요. 100ms를 넘으면 느리게 느껴져요.");
    const rows = Object.entries(window.ArkismPerf?.summary() || {}).sort((a, b) => b[1].p95 - a[1].p95).slice(0, 15);
    if (!rows.length) g.append(el("p", "pg-hint", "아직 기록이 없어요."));
    for (const [kind, x] of rows) {
      g.append(line(speedName(kind), `보통 ${x.p50}ms · 느릴 때 ${x.p95}ms · 가장 느림 ${x.max}ms · ${x.n}번${x.size ? ` · 최대 ${x.size}개` : ""}`, el("span", x.p95 >= 100 ? "badge warn" : "badge", `${x.p95}ms`)));
    }
    if (rows.length) g.append(button("기록 지우기", "", null, () => { window.ArkismPerf.clear(); notice("속도 기록을 지웠어요."); render(false); }));
    return g;
  }

  // 대화 원문 (the server's, for the whole project): how long a conversation is kept, and whether one a memory came from outlasts that.
  // Off until the server answers; an older server knows no such exception and gets no switch.
  function archiveLines() {
    let now = { days: 7 };
    const save = async (next, done, failed) => {
      try { now = { ...now, ...next, ...await request("/v1/session-archives/settings", { method: "POST", body: JSON.stringify({ scope: state.scope, days: now.days, ...next }) }) }; notice(done); }
      catch (_) { notice(failed); }
      show();
    };
    const days = pick([["7", "7일"], ["30", "30일"], ["90", "90일"]], "7", "대화 원문 보관 기간",
      (v) => save({ days: Number(v) }, "보관 기간을 바꿨어요. 다음에 저장하거나 쓰는 대화부터 적용돼요.", "보관 기간을 저장하지 못했어요."));
    const own = sw(true, "기억이 나온 대화는 계속 보관", (on) => save({ keep_for_memories: on },
      on ? "기억이 있는 동안 그 대화를 지우지 않아요." : "이제 기억이 나온 대화도 기간이 지나면 지워요.", "설정을 저장하지 못했어요."));
    const stay = line("기억이 나온 대화는 계속 보관", "기간이 지나도 그 기억이 있는 동안은 지우지 않아요.", own);
    function show() { days.value = String(now.days); own.setAttribute("aria-checked", String(now.keep_for_memories !== false)); stay.hidden = typeof now.keep_for_memories !== "boolean"; }
    show(); days.disabled = true;
    request(`/v1/session-archives/settings?${query()}`)
      .then((r) => { now = r; days.disabled = false; show(); }, () => { days.title = "서버가 보관 기간 바꾸기를 아직 지원하지 않아요."; });
    return [line("대화 원문 보관", "고른 기간이 지나면 원문을 지워요. 기억에 쓰인 원문은 쓸 때마다 그만큼 늘어나요.", days), stay];
  }

  // 기억 설정 in the browser; the app on a PC has these lines under 수집
  function archiveGroup() { const g = group("대화 원문"); g.append(...archiveLines()); return g; }

  // 수집: 이 PC의 에이전트 훅이 읽는 ~/.config/arkism/capture.json. 내장 모드·서버 연결 모두 같다.
  function captureGroup() {
    if (!tauri) return [];
    const g = group("수집", "멈추거나 뺀 폴더에서는 대화를 저장하지 않고 기억도 넣지 않아요.");
    const body = el("div");
    g.append(body);
    let current = { paused: false, exclude: [] };
    const archive = archiveLines();
    const save = async (next, done) => {
      try { await tauri.invoke("set_capture_settings", { settings: next }); current = next; draw(); if (done) notice(done); }
      catch (_) { notice("수집 설정을 저장하지 못했어요."); }
    };
    function draw() {
      const rows = [line("수집 켜기", current.paused ? "멈춰 있어요. 다시 켜면 다음 대화부터 저장해요." : "에이전트 대화를 저장하고 기억을 넣어요",
        sw(!current.paused, "수집", (on) => save({ ...current, paused: !on }, on ? "수집을 다시 켰어요." : "수집을 멈췄어요."))),
        ...archive];
      for (const folder of current.exclude) {
        rows.push(line(folder, "", button("삭제", "", null, () => save({ ...current, exclude: current.exclude.filter((f) => f !== folder) }, "폴더를 다시 수집해요."))));
      }
      const input = el("input"); input.placeholder = "C:\\work\\secret-repo"; input.setAttribute("aria-label", "뺄 폴더 경로");
      const add = button("제외 폴더 추가", "", null, () => {
        const folder = input.value.trim();
        if (!folder) { input.focus(); notice("폴더 경로를 넣어 주세요."); return; }
        if (current.exclude.includes(folder)) { notice("이미 뺀 폴더예요."); return; }
        void save({ ...current, exclude: [...current.exclude, folder] }, "이 폴더는 수집하지 않아요.");
      });
      input.addEventListener("keydown", (e) => { if (e.key === "Enter") add.click(); });
      // Figma 칸/수집하지 않을 폴더: the add button sits inside the path box, on the right.
      const box = el("div", "pg-input-act");
      box.append(input, add);
      const f = el("label", "field wide", "수집하지 않을 폴더");
      f.append(box);
      // 무엇을 기억할지에 대한 내 메모: 추출·반성이 규칙 아래에 덧붙여 읽는다(규칙을 느슨하게 하지는 못함).
      const note = el("textarea");
      note.maxLength = 2000; note.rows = 3; note.value = current.instructions || "";
      note.placeholder = "예: 회사 고객 이름은 기억하지 마. 배포·테스트 규칙은 꼭 기억해.";
      note.setAttribute("aria-label", "기억할 것에 대한 메모");
      note.addEventListener("change", () => save({ ...current, instructions: note.value.trim() }, "메모를 저장했어요. 다음 수집부터 써요."));
      const nf = el("label", "field wide", "무엇을 기억할지 메모");
      nf.append(note, el("small", "", "Arkism이 기억을 고를 때 참고해요. 비밀값·개인정보 규칙보다 앞서지는 않아요."));
      body.replaceChildren(...rows, f, nf, more("자세히 · 저장소 통째로 빼기", el("p", "pg-hint", "저장소 맨 위에 .arkism-ignore 파일을 두면 그 저장소의 대화도 수집하지 않아요.")));
    }
    tauri.invoke("capture_settings").then((r) => { current = { paused: !!r.paused, exclude: r.exclude || [], instructions: r.instructions || "" }; draw(); }, () => body.replaceChildren(el("p", "pg-hint", "수집 설정을 읽지 못했어요.")));
    return [g];
  }

  // 진단: arkism doctor. 바로 고치기는 에이전트 다시 연결·실패한 수집 재시도만 한다.
  function doctorGroup() {
    if (!tauri) return [];
    const g = group("문제 해결", "연결·에이전트·수집·디스크 상태를 점검하고, 고칠 수 있는 것은 고쳐요.");
    const out = el("div", "doctor-list");
    const mark = { ok: "정상", warn: "확인 필요", fail: "문제" };
    const show = (r) => {
      const rows = (r.checks || []).filter((c) => c.status !== "ok").map((c) => line(c.message, c.fix || "", el("span", c.status === "fail" ? "pill warn" : "pill", mark[c.status] || c.status)));
      const sum = r.summary || {};
      out.replaceChildren(el("p", "pg-hint", `정상 ${sum.ok || 0} · 확인 필요 ${sum.warn || 0} · 문제 ${sum.fail || 0}`), ...rows);
      for (const f of r.fixes || []) out.append(el("p", "pg-hint", f.message));
    };
    let busy = false;
    const run = (fix) => async () => {
      if (busy) return;
      busy = true;
      out.replaceChildren(el("p", "pg-hint", fix ? "고치는 중…" : "점검하는 중…"));
      try { show(await tauri.invoke("doctor", { fix })); } catch (_) { out.replaceChildren(el("p", "pg-hint", "점검하지 못했어요.")); }
      busy = false;
    };
    const actions = el("div", "pg-actions");
    actions.append(button("점검", "", null, run(false)), button("바로 고치기", "", null, run(true)));
    g.append(out, actions);
    return [g];
  }

  // A file the person picks, read as text (or as read makes of it); nothing for no pick, an unreadable file or one over max (tooBig says so).
  const pickFile = (accept = "application/json,.json", max = 1048576, tooBig = () => {}, read = (f) => f.text()) => new Promise((resolve) => {
    const input = el("input"); input.type = "file"; input.accept = accept;
    input.addEventListener("change", () => { const f = input.files?.[0]; if (!f) return resolve(null); if (f.size > max) { tooBig(); return resolve(null); } Promise.resolve(read(f)).then(resolve, () => resolve(null)); });
    input.click();
  });

  // 설정 › 기억 공간 below the space's own settings (spaces.js): moving a space, its name and aliases, cloning, the workspace's spaces.
  async function spaceJob(kind, job) { // until done or failed; 10 minutes is the server's own job limit
    for (let i = 0; i < 400 && ["queued", "running"].includes(job.state); i++) {
      await new Promise((r) => setTimeout(r, 1500));
      job = await request(`/v1/spaces/${kind}/${encodeURIComponent(job.id)}?${query()}`);
    }
    if (job.state !== "done") throw Object.assign(new Error(job.error || "space_job_failed"), { job }); // job.report says how far it got
    return job;
  }
  const spaces = window.ArkismSpaces({ ...ctx, pickFile, spaceJob });
  // 데이터: 이 PC의 Arkism(내장 모드)만. 백업은 문서 › Arkism Backups에 폴더로 남는다.
  function dataGroup() {
    if (state.mode !== "local" || !tauri) return [];
    const g = group("데이터", "이 PC에 저장한 기억·세션·스킬 기록을 백업하고 되돌려요. 백업에는 모든 기억이 들어 있으니 안전한 곳에 두세요.");
    const list = el("div", "backup-list");
    const when = (stamp) => {
      const m = /^(\d{4})(\d{2})(\d{2})-(\d{2})(\d{2})(\d{2})$/.exec(stamp || "");
      if (!m) return stamp || "";
      const d = new Date(Date.UTC(+m[1], +m[2] - 1, +m[3], +m[4], +m[5], +m[6]));
      return new Intl.DateTimeFormat(globalThis.ArkismI18n?.locale() || "ko-KR", { year: "numeric", month: "long", day: "numeric", hour: "2-digit", minute: "2-digit" }).format(d);
    };
    const size = ctx.fileSize;
    let busy = false;
    const guard = (fn) => async () => {
      if (busy) return;
      busy = true;
      try { await fn(); } finally { busy = false; }
    };
    const errorText = (e) => {
      const code = String(e?.message || e || "");
      if (code.startsWith("local_restore_failed: ")) return `되돌리지 못했어요. 바꾸기 전 데이터는 ${code.split(": ")[1]} 백업에 있어요.`;
      return ({ local_backup_nothing: "아직 백업할 데이터가 없어요.", local_backup_missing: "그 백업을 찾지 못했어요.", local_backup_damaged: "백업 파일이 손상됐어요.",
        local_backup_newer: "더 새 버전의 Arkism에서 만든 백업이에요. 앱을 업데이트한 뒤 되돌려 주세요.", local_busy: "다른 작업이 끝난 뒤 다시 시도해 주세요." })[code] || "작업하지 못했어요. 잠시 뒤 다시 시도해 주세요.";
    };
    async function refresh() {
      let r;
      try { r = await tauri.invoke("local_backups"); } catch (_) { list.replaceChildren(el("p", "pg-hint", "백업 목록을 읽지 못했어요.")); return; }
      if (!r.backups.length) { list.replaceChildren(el("p", "pg-hint", "아직 백업이 없어요.")); return; }
      list.replaceChildren(...r.backups.slice(0, 10).map((b) => line(when(b.created), `${b.auto ? "자동 · " : ""}${size(b.bytes)}${b.app_version ? ` · Arkism ${b.app_version}` : ""}`, button("이 백업으로 되돌리기", "", null, guard(async () => {
        if (!await ask(`${when(b.created)} 백업으로 되돌릴까요?\n\n지금 데이터는 먼저 새 백업으로 남겨 둬요. 그 뒤의 기억·세션 기록은 사라져요.`)) return;
        notice("되돌리는 중이에요. 잠시 기다려 주세요.");
        try {
          const done = await tauri.invoke("local_restore", { name: b.name });
          await startLocal();
          notice(done.safety_copy ? `되돌렸어요. 바꾸기 전 데이터는 ${when(done.safety_copy.replace(/^arkism-/, ""))} 백업에 있어요.` : "되돌렸어요.");
        } catch (e) { notice(errorText(e)); await startLocal(); }
      })))));
      if (r.backups.length > 10) list.append(el("p", "pg-hint", `오래된 백업 ${r.backups.length - 10}개는 백업 폴더에서 볼 수 있어요.`));
    }
    const search = line("검색 방식", "확인하는 중…", el("span"));
    tauri.invoke("search_mode").then((mode) => {
      const on = String(mode).startsWith("ollama");
      search.querySelector("small").textContent = on
        ? "뜻과 키워드로 함께 찾아요."
        : "키워드로 찾아요. Ollama를 설치하고 'ollama pull qwen3-embedding:0.6b'를 실행한 뒤 앱을 다시 열면 의미 검색이 켜져요.";
      search.lastChild.replaceWith(el("span", on ? "pill on" : "pill", on ? "의미 검색" : "키워드 검색"));
    }, () => { search.querySelector("small").textContent = "검색 방식을 확인하지 못했어요."; });
    // 쓰던 에이전트의 기억 파일(CLAUDE.md·Claude 메모리·AGENTS.md·GEMINI.md)을 검토 대기로 가져온다.
    const importLine = line("에이전트 기억 가져오기", "CLAUDE.md·AGENTS.md·GEMINI.md의 규칙을 검토 대기로 가져와요",
      button("가져오기", "", null, guard(() => window.ArkismAgentMemoryImport.run({ invoke: (cmd, args) => tauri.invoke(cmd, args), ask, notice }))));
    g.append(line("지금 백업", "문서 › Arkism Backups · 하루 한 번 자동 (최근 7개)", button("지금 백업", "primary", null, guard(async () => {
      notice("백업하는 중이에요.");
      try { const b = await tauri.invoke("local_backup"); notice(`백업했어요 · ${size(b.bytes)}`); await refresh(); } catch (e) { notice(errorText(e)); }
    }))), list, el("div", "pg-actions"));
    g.lastChild.append(button("백업 폴더 열기", "", null, () => tauri.invoke("open_backups").catch(() => notice("폴더를 열지 못했어요."))));
    g.append(more("자세히 · 검색 방식·기억 가져오기", search, importLine));
    const danger = group("모든 데이터 지우기", "이 PC의 기억·세션·스킬 기록·설정을 모두 지워요. 백업 폴더와 에이전트 파일은 남아요. 되돌릴 수 없어요.");
    danger.append(line("처음 상태로 되돌리기", "지운 뒤 빈 Arkism으로 다시 시작해요.", button("모든 데이터 지우기", "danger", null, guard(async () => {
      if (!await ask("이 PC의 Arkism 데이터를 모두 지울까요?\n\n백업하지 않은 기억은 되찾을 수 없어요.")) return;
      if (!await ask("정말 지울까요? 이 작업은 되돌릴 수 없어요.")) return;
      try { await tauri.invoke("local_erase"); notice("모두 지웠어요. 빈 Arkism으로 다시 시작해요."); } catch (e) { notice(errorText(e)); }
      await startLocal();
    }))));
    void refresh();
    return [g, danger];
  }

  const openTab = (tab) => { state.settingsTab = tab; go("settings"); };
  // 더 보기: the pages a person rarely needs, one line each
  function tabMore() {
    const list = el("div", "set-more");
    for (const key of SETTINGS_MORE) {
      const b = el("button", "set-more-row"); b.type = "button";
      const t = el("span", ""); t.append(el("strong", "", SETTINGS_TABS[key][0]), el("small", "", SETTINGS_TABS[key][1]));
      b.append(t, icon("caret-right"));
      b.addEventListener("click", () => openTab(key));
      list.append(b);
    }
    return [list];
  }
  // The top of a page behind 더 보기, like the memory sub-screens: the way back, then its own name. Back puts the focus on the row that led here.
  function subHead(tab) {
    const head = el("div", "set-sub"), back = el("button", "mem-back"), title = el("h2", "", SETTINGS_TABS[tab][0]);
    back.type = "button"; title.tabIndex = -1;
    back.append(icon("arrow-left"), "더 보기");
    back.addEventListener("click", () => { openTab("more"); document.querySelectorAll(".set-more-row")[SETTINGS_MORE.indexOf(tab)]?.focus(); });
    head.append(back, title);
    return head;
  }
  // Figma 07 · 설정 / 03 · 모델: the area tabs pick the page; each page fills the main column, the right column and the area-bar buttons.
  let shownTab = null;
  function renderSettings() {
    state.settingsTab = SETTINGS_WAS[state.settingsTab] || state.settingsTab;
    if (!SETTINGS_TABS[state.settingsTab]) state.settingsTab = "general";
    const tab = state.settingsTab;
    if (shownTab !== tab) { kitCard = null; shownTab = tab; } // a category draft stays until 저장 or 취소
    $("#controls").replaceChildren();
    sideParts = []; headParts = [];
    const kit = { side: toSide, head: toHead, sideSec, kvRow, sideNote, group, line, sw, more, spaceJob };
    const body = { general: tabGeneral, agents: tabAgents, connect: () => [...tabConnect(), ...connectors.tab(kit)], more: tabMore, roles: agentRoleCards,
      space: () => [memoryPrefs(), ...(tauri ? [] : [archiveGroup()]), ...spaceSettings.tab(kit, spaces.groups(kit))], categories: tabCategories, stats: statistics.tab, advanced: tabAdvanced, info: tabInfo }[tab]();
    const content = el("div", `pg-content v4-set v4-set-${tab}`), keepFocus = document.activeElement?.closest?.(".set-sub") ? document.activeElement.tagName : "";
    if (SETTINGS_MORE.includes(tab)) {
      content.append(subHead(tab));
    }
    content.append(...body);
    // One column: only the lists that open an item (에이전트 · 카테고리) keep the right side.
    const twoColumns = tab === "agents" || tab === "categories";
    const side = el("div", "detail-body v4-side");
    side.append(...sideParts);
    if (!twoColumns && sideParts.length) { side.className = "v4-side v4-side-in"; content.append(side); }
    $("#table").replaceChildren(content);
    $("#detail").replaceChildren(twoColumns ? side : el("div", "detail-body v4-side"));
    $("#head-actions").replaceChildren(...headParts);
    // The page a person just opened reads out its name; a redraw behind them only keeps the focus where it was.
    if (state.arrived === "settings" || keepFocus === "H2") content.querySelector(".set-sub > h2")?.focus({ preventScroll: true });
    else if (keepFocus) content.querySelector(".set-sub > .mem-back")?.focus({ preventScroll: true });
    state.arrived = "";
    if (tab === "agents") agentsResizer();
  }
  // 설정 › 에이전트: model names need a wider right column, and its left border drags (or arrow keys) to resize it.
  // The width is this viewer's convenience only; CSS shows the handle on this tab alone and keeps the list at least 40%.
  const AG_KEY = "arkism.agentsDetailWidth", AG_MIN = 360, AG_MAX = 760, AG_DEFAULT = 480;
  function agentsResizer() {
    const detail = $("#detail"), panel = detail.parentElement;
    if (!panel || panel.querySelector(".ag-resize")) return;
    const h = el("div", "ag-resize");
    h.tabIndex = 0;
    h.setAttribute("role", "separator");
    h.setAttribute("aria-orientation", "vertical");
    h.setAttribute("aria-label", "오른쪽 칸 너비");
    h.setAttribute("aria-valuemin", String(AG_MIN));
    h.setAttribute("aria-valuemax", String(AG_MAX));
    h.title = "끌어서 너비 바꾸기";
    let w = AG_DEFAULT;
    const set = (v, save) => {
      w = Math.round(Math.min(AG_MAX, Math.max(AG_MIN, Number(v) || AG_DEFAULT)));
      panel.style.setProperty("--ag-detail-w", `${w}px`);
      h.setAttribute("aria-valuenow", String(w));
      if (save) try { localStorage.setItem(AG_KEY, String(w)); } catch (_) { /* storage off: this session only */ }
    };
    let saved = null;
    try { saved = localStorage.getItem(AG_KEY); } catch (_) { /* storage off: the default */ }
    set(saved ?? AG_DEFAULT, false);
    let start = null;
    h.addEventListener("pointerdown", (e) => { const px = detail.getBoundingClientRect().width; start = { x: e.clientX, w: detail.offsetWidth || w, zoom: px / detail.offsetWidth || 1 }; h.setPointerCapture(e.pointerId); h.classList.add("on"); e.preventDefault(); });
    h.addEventListener("pointermove", (e) => { if (start) set(start.w + (start.x - e.clientX) / start.zoom, false); }); // dragging left widens the column
    const end = () => { if (!start) return; start = null; h.classList.remove("on"); set(w, true); };
    h.addEventListener("pointerup", end);
    h.addEventListener("pointercancel", end);
    h.addEventListener("keydown", (e) => {
      const step = e.shiftKey ? 64 : 16;
      const next = { ArrowLeft: w + step, ArrowRight: w - step, Home: AG_MAX, End: AG_MIN }[e.key];
      if (next === undefined) return;
      e.preventDefault();
      set(next, true);
    });
    detail.before(h);
  }

  // ---------------------------------------------------------------- Arkism 디자인 시스템 (reads the live tokens, so it never drifts from tokens.css)
  const DESIGN_TABS = [["color", "색"], ["type", "글자"], ["space", "간격·모서리"], ["parts", "부품"]];
  function rootTokens() {
    const out = new Map();
    for (const sheet of document.styleSheets) {
      let rules;
      try { rules = sheet.cssRules; } catch (_) { continue; }
      for (const r of rules) {
        if (r.selectorText !== ":root" || !r.style) continue;
        for (const name of r.style) if (name.startsWith("--")) out.set(name, r.style.getPropertyValue(name).trim());
      }
    }
    return out;
  }
  const computed = (name) => getComputedStyle(document.documentElement).getPropertyValue(name).trim();
  function swatch(name) {
    const card = el("div", "sw");
    const chip = el("i");
    chip.style.background = `var(${name})`;
    card.append(chip, el("code", "", name.slice(2)), el("small", "", computed(name)));
    card.title = `${name}: ${computed(name)}`;
    return card;
  }
  function designColor(tokens) {
    const semantic = /^--(bg|text|border|accent|warn|status|logo|paper|focus|avatar)/;
    const sem = group("화면에서 쓰는 색", "화면은 이 이름만 써요. 라이트·다크가 자동으로 바뀌어요.");
    const grid = el("div", "sw-grid");
    for (const [n] of tokens) if (semantic.test(n)) grid.append(swatch(n));
    sem.append(grid);
    const prim = group("원색 단계", "직접 쓰지 말고 위의 이름으로 가져다 써요. neutral은 클수록 어두워요.");
    for (const fam of ["neutral", "amber", "green", "red", "blue", "purple", "teal", "brand"]) {
      const names = [...tokens.keys()].filter((n) => n.startsWith(`--${fam}-`));
      if (!names.length) continue;
      const row = el("div", "ramp-row");
      row.append(el("span", "ramp-name", fam));
      const ramp = el("div", "ramp");
      for (const n of names) {
        const c = el("div", "ramp-cell");
        const chip = el("i"); chip.style.background = `var(${n})`;
        c.append(chip, el("small", "", n.slice(fam.length + 3)));
        c.title = `${n}: ${computed(n)}`;
        ramp.append(c);
      }
      row.append(ramp);
      prim.append(row);
    }
    return [sem, prim];
  }
  function designType(tokens) {
    const g = group("글자 스타일", "font: var(--이름) 으로 쓰고, heading은 자간 -0.01em을 더해요.");
    const sample = { heading: "기억은 모든 에이전트가 함께 써요", label: "스킬 적용 · 업데이트 확인", body: "에이전트가 무엇을 기억하는지 직접 봐요.", caption: "2시간 전 · 마지막 저장", mono: "claude_code · ~/.claude/skills" };
    const list = el("div", "pg-card");
    for (const [n, v] of tokens) {
      if (!n.startsWith("--type-") || n.endsWith("tracking")) continue;
      const kind = n.slice(7).split("-")[0];
      const r = el("div", "type-row");
      const s = el("div", "type-sample", sample[kind] || "Arkism");
      s.style.font = `var(${n})`;
      r.append(el("code", "", n.slice(2)), s, el("small", "", v.replace(/var\(--font-family-(\w+)\)/, "$1")));
      list.append(r);
    }
    g.append(list);
    const fam = group("글꼴");
    for (const n of ["--font-family-sans", "--font-family-mono", "--font-family-latin"]) {
      const r = el("div", "type-row");
      const s = el("div", "type-sample", n.includes("mono") ? "Aa 0123 mcp.github" : "가나다 Aa 0123 Arkism");
      s.style.fontFamily = `var(${n})`;
      r.append(el("code", "", n.slice(2)), s, el("small", "", computed(n).split(",")[0].replaceAll('"', "")));
      fam.append(r);
    }
    return [g, fam];
  }
  function designSpace(tokens) {
    const sp = group("간격", "4의 배수를 기본으로 해요.");
    for (const [n] of tokens) {
      if (!n.startsWith("--space-")) continue;
      const r = el("div", "bar-row");
      const bar = el("i"); bar.style.width = `var(${n})`;
      r.append(el("code", "", n.slice(2)), bar, el("small", "", computed(n)));
      sp.append(r);
    }
    const rd = group("모서리");
    const rg = el("div", "radius-grid");
    for (const [n] of tokens) {
      if (!n.startsWith("--radius-")) continue;
      const c = el("div", "radius-cell");
      const box = el("i"); box.style.borderRadius = `var(${n})`;
      c.append(box, el("code", "", n.slice(9)), el("small", "", computed(n)));
      rg.append(c);
    }
    rd.append(rg);
    const sh = group("그림자");
    const sg = el("div", "radius-grid");
    for (const [n] of tokens) {
      if (!n.startsWith("--shadow-")) continue;
      const c = el("div", "radius-cell");
      const box = el("i"); box.style.boxShadow = `var(${n})`;
      c.append(box, el("code", "", n.slice(9)));
      sg.append(c);
    }
    sh.append(sg);
    return [sp, rd, sh];
  }
  function designParts() {
    const out = [];
    const btns = group("버튼");
    const r1 = el("div", "demo-row");
    const dis = button("비활성", "", null); dis.disabled = true;
    r1.append(button("기본", "primary", null), button("보조", "", null), button("아이콘", "", "plus"), button("조용한", "ghost", null), dis);
    btns.append(r1);
    const sel = group("선택·상태");
    const r2 = el("div", "demo-row");
    r2.append(segment([["a", "전체", 24], ["b", "빠진 곳 있음", 3, true], ["c", "어댑터 필요", 1]], "a", () => {}),
      el("span", "chip active", "활성 칩"), el("span", "chip", "기본 칩"), pill("시작마다", true), pill("질문별"),
      el("span", "tag", "스킬 8개"), el("span", "tag warn", "어댑터 필요 2"));
    const r3 = el("div", "demo-row");
    let on = true;
    const toggle = () => { on = !on; s2.replaceWith(s2 = sw(on, "예시 스위치", () => toggle())); };
    let s2 = sw(on, "예시 스위치", () => toggle());
    r3.append(s2, el("span", "pg-hint", "스위치 — 눌러 보세요"));
    sel.append(r2, r3);
    const agents = group("에이전트 로고");
    const r4 = el("div", "demo-row");
    for (const [, n, logo] of AGENTS) r4.append(agentLogo(logo, n));
    agents.append(r4);
    const form = group("입력·설정 줄");
    const f = el("label", "field", "서버 주소"); const i = el("input"); i.value = "http://127.0.0.1:8091"; f.append(i);
    const card = el("div", "pg-card");
    card.append(line("선호", "보고 방식·말투 같은 내 취향", pill("시작마다", true)), line("최대 개수", "관련 있는 것이 적으면 더 적게", el("output", "", "6")));
    form.append(f, card);
    const stat = group("숫자 카드");
    const sg = el("div", "stats");
    sg.append(ctx.stat("쓰이는 기억", "94", "개"), ctx.stat("검토 대기", "3", "개", true), ctx.stat("반영률", "14", "%"));
    stat.append(sg);
    out.push(btns, sel, agents, form, stat);
    return out;
  }
  function renderDesign() {
    const back = el("button", "page-back");
    back.type = "button";
    back.append(icon("arrow-left"), "디자인 시스템");
    back.addEventListener("click", () => go("design"));
    $(".main > .page-head").prepend(back);
    $("#controls").replaceChildren(segment(DESIGN_TABS.map(([k, l]) => [k, l]), state.designTab, (k) => { state.designTab = k; render(false); }));
    const tokens = rootTokens();
    const parts = { color: () => designColor(tokens), type: () => designType(tokens), space: () => designSpace(tokens), parts: designParts }[state.designTab]();
    const page = el("div", "design-page");
    if (state.designTab === "color") {
      // The colours every screen starts from, then the type at a glance; the full lists follow.
      const keyColors = [["bg-window", "bg/window"], ["bg-sidebar", "bg/sidebar"], ["bg-muted", "bg/muted"], ["accent", "accent"], ["text-1", "text/primary"], ["border", "border"]];
      const main = el("section", "tk-card");
      const h = el("h2", "", "화면 색");
      h.append(el("small", "", `${keyColors.length}개`));
      main.append(h);
      for (const [n, label] of keyColors) {
        const r = el("div", "tk-color");
        const chip = el("i"); chip.style.background = `var(--${n})`;
        r.append(chip, el("code", "", label), el("small", "", computed(`--${n}`)));
        r.title = `--${n}`;
        main.append(r);
      }
      const type = el("section", "tk-card tk-type");
      type.append(el("h2", "", "글자"), el("p", "tk-h", "화면 제목"), el("p", "tk-body", `본문 · ${computed("--font-family-sans").split(",")[0].replaceAll('"', "")}`), el("p", "tk-mono", `mono / ${computed("--font-family-mono").split(",")[0].replaceAll('"', "")}`));
      page.append(main, type);
    }
    page.append(...parts);
    $("#table").replaceChildren(page);
    // Right column: spacing at a glance and a few live parts.
    const side = el("div", "detail-body tk-side");
    const spaceTable = el("div", "tk-table");
    const nums = (prefix) => [...tokens.keys()].filter((n) => n.startsWith(prefix)).map((n) => computed(n).replace("px", "")).filter((v) => v && v !== "0" && Number(v) % 4 === 0);
    const head = el("div", "tk-row head");
    head.append(el("span", "", "토큰"), el("span", "", "값"));
    spaceTable.append(head);
    for (const [k, v] of [["space", nums("--space-").join(" · ")], ["radius", nums("--radius-").filter((x) => Number(x) < 100).join(" · ")], ["shadow", [...tokens.keys()].filter((n) => n.startsWith("--shadow-")).map((n) => n.slice(9)).join(" · ")]]) {
      const r = el("div", "tk-row");
      r.append(el("code", "", k), el("span", "", v));
      spaceTable.append(r);
    }
    const sp = el("section", "section");
    sp.append(el("h3", "", "간격·모서리"), spaceTable);
    const demo = el("section", "section");
    const btns = el("div", "actions");
    btns.append(button("기본 버튼", "primary small", null), button("보조 버튼", "small", null));
    let on = true;
    let toggle = sw(on, "스위치 견본", function flip() { on = !on; const next = sw(on, "스위치 견본", flip); toggle.replaceWith(next); toggle = next; });
    const swRow = el("div", "tk-switch");
    swRow.append(el("span", "", "스위치"), toggle);
    const input = el("label", "field", "입력");
    const i = el("input"); i.placeholder = "예시"; input.append(i);
    demo.append(el("h3", "", "부품 견본"), btns, segment([["a", "선택됨"], ["b", "기본"]], "a", () => {}), swRow, input, el("p", "tk-note", "부품 견본은 미리보기예요. 실제 화면과 조금 다를 수 있어요."));
    side.append(sp, demo);
    $("#detail").replaceChildren(side);
  }
  // 테마는 설정 › 모양과 같은 값(look.js)을 쓴다. 이 버튼은 지금 보이는 테마의 반대로 고정한다.
  function themeButton() {
    const cur = document.documentElement.dataset.theme || (matchMedia("(prefers-color-scheme: light)").matches ? "light" : "dark");
    return button(cur === "light" ? "다크로 보기" : "라이트로 보기", "", null, () => {
      window.ArkismLook.set({ theme: cur === "light" ? "dark" : "light" });
      render(false);
    });
  }
  // 예전 앱이 따로 저장하던 테마(arkism.theme)는 모양 설정으로 한 번 옮기고 지운다.
  const saved = stored("arkism.theme");
  if (saved === "light" || saved === "dark") { window.ArkismLook.set({ theme: saved }); store("arkism.theme", null); }

  return {
    reset: statistics.reset, // on sign-out
    prefs, savePrefs, shownAgents, missingAgent, categoryOf, checkUpdate, logoOf, agentWanted, agentPaths: AGENT_PATHS,
    views: {
      settings: { title: "설정", sub: () => SETTINGS_TABS[state.settingsTab]?.[1] || "", head: () => [], render: renderSettings, keepDetail: true },
      tokens: { title: "Arkism 토큰", sub: () => "이 앱 화면에 쓰는 색·글자·간격 값이에요. 부품 견본으로 실제 모양을 미리 볼 수 있어요.", head: () => [themeButton(), button("라이브러리로", "", null, () => go("design"))], render: renderDesign, keepDetail: true }
    }
  };
};
