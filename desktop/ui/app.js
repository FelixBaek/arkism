import { createSkillPreferenceStore } from "./modules/skillPreferenceStore.mjs";
import { searchIsComposing } from "./modules/searchComposition.mjs";
import { skillSelectionView } from "./modules/skillSelectionView.mjs";
import { sha256 } from "./modules/sha256.mjs";
import { skillChanges, versionFiles } from "./modules/skillChanges.mjs";
import { createRemoteCollection } from "./modules/remoteCollection.mjs";
import { createCatalogQuery } from "./modules/catalogQuery.mjs";
import { openCatalogComparison } from "./modules/catalogComparison.mjs";
import { createSkillSimilarity, fingerprintComparison, similarEvidence, singleBundleSource } from "./modules/skillSimilarity.mjs";
import { retainListFocus } from "./modules/listFocus.mjs";
import { createVisibleSync } from "./modules/visibleSync.mjs";
import { createServerWatch } from "./modules/serverWatch.mjs";
import { createCollectionPaging, serverCount } from "./modules/collectionPaging.mjs";
import { createVirtualList } from "./modules/virtualList.mjs";
import { createAppState } from "./modules/state.mjs";
import { recordScope } from "./modules/recordLevels.mjs";
import { createCrew } from "./crew.js";
import { readSSH } from "./modules/storage.mjs";
import { createAppApi, loadFailure } from "./modules/appApi.mjs";
import { createMemoryPaging } from "./modules/memoryPaging.mjs";
import { createMemoryList } from "./modules/memoryList.mjs";
import { readPairs, pairChoice, CONFLICT_REASON } from "./modules/memoryPairs.mjs";
import { createSkillViews, inAgentFolder, skillInRepo } from "./modules/skillViews.mjs";
import { createImageViews } from "./modules/imageViews.mjs";
import { createDesignViews } from "./modules/designViews.mjs";
import { createToolViews } from "./modules/toolViews.mjs";
import { createReviewInbox } from "./modules/reviewInbox.mjs";
import { CHANGES, TIDY_REASON } from "./modules/changeProposals.mjs";
import { createMemoryDetail } from "./modules/memoryDetail.mjs";
import { createConversationOrigin } from "./modules/conversationOrigin.mjs";
import { knownProjects } from "./modules/memoryEdits.mjs";
import { memoryLabels, labelLine, provisionalBlock, rowLabels } from "./modules/memoryLabels.mjs";
window.ArkismMemoryLabels = { memoryLabels, labelLine, provisionalBlock, rowLabels };
import { whenPick, validPage, endOfDay } from "./modules/memoryTimeline.mjs";
window.ArkismMemoryTimeline = { whenPick, validPage, endOfDay }; // the Memory window (overview-windows.js) offers the same 시점 // the classic-script windows (overview-windows.js) draw the same labels
import { createAppConnection } from "./modules/appConnection.mjs";
import { isWebMode } from "./modules/webMode.mjs";
export function startApp() {
  "use strict";

  const defaults = { workspace_id: "default", project_id: "default", user_id: "management:owner", agent_id: "" };
  const readJSON = (raw) => { try { return JSON.parse(raw || "null"); } catch (_) { return null; } };
  const tauri = window.ArkismSSH(window.__TAURI__?.core);
  const web = isWebMode(location, tauri); // served by memoryd under /app/: the API is this origin
  const store = (key, value) => { try { value === null ? localStorage.removeItem(key) : localStorage.setItem(key, value); } catch (_) { /* storage off: ask again next time */ } };
  const stored = (key) => { try { return localStorage.getItem(key); } catch (_) { return null; } };
  const emptyData = () => ({ memories: [], candidates: [], conflicted: [], pairs: [], maintenance: [], skills: [], prompts: [], designSystems: [], tools: null, crew: [] });
  const state = createAppState({
    // Build-time defaults come from the desktop shell (app_defaults); a plain browser keeps these.
    defaults: { server: "http://127.0.0.1:8091", ssh_host: "localhost", updates: false, local: false, web },
    server: web ? location.origin : stored("arkism.server") || "http://127.0.0.1:8091",
    token: "",
    ssh: readSSH(stored("arkism.ssh")),
    email: stored("arkism.email") || "",
    scope: { ...defaults, ...readJSON(stored("arkism.scope")) },
    caps: null,
    view: "todo",
    menu: "home",
    memTab: "active",
    skillTab: "all",
    skillModel: "", // "" = every model; otherwise an agent key (claude_code, codex, ...)
    skillSort: stored("arkism.skillSort") || "used",
    skillDir: Number(stored("arkism.skillDir")) || 0,
    openCopies: new Set(),
    kind: "all",
    repo: "",
    savedFrom: "", // 출처 on the memory list: an agent id or app name from the saved_from facet, "" = all
    tagsAll: [],
    sort: "recent",
    query: "",
    validAt: "", // 시점 on the memory list: a YYYY-MM-DD day, "" = now
    validAsOf: "", // when that day was picked; fixed so the server cursor stays bound to it
    memView: stored("arkism.memView") || "list", // 기억: 목록 · 타임라인
    selected: null,
    data: emptyData(),
    crewCat: "all",
    toolTab: "mcp",
    settingsTab: "general",
    arrived: "", // the screen go() just opened, until that screen has moved the focus to its name (설정 › 더 보기)
    designTab: "color",
    skillCat: "all",
    imageTab: "image",
    promptRun: null, // 프롬프트 실행 page: the prompt id
    designGroup: stored("arkism.designGroup") === "purpose" ? "purpose" : "product",
    toolAgent: "", // MCP·플러그인 filter: "" = every agent, else an agent key
    toolCat: "all", toolStatus: "all", // MCP·플러그인 분류 chip and 상태 select
    versions: new Map(), // version_id -> skill version record (analysis + inspection), for 품질·보안
    versionsDone: false,
    engine: "all",
    imgCat: "all",
    usage: new Map(),
    usageDone: false,
    usageFailed: false, // GET /v1/memory_usage failed: screens show — instead of 0 (A2)
    memoryTotals: null, // { active, idle, kinds } over every memory on the server, not the loaded first page
    candidateTotal: null, // every candidate on the server, read apart from memoryTotals (#188)
    waitingTotals: null, // { total, unclassified } over every candidate and conflict on the server, for 개요
    skillTotal: null, // every skill on the server, while the list shows only its first page
    listErrors: {}, // list name -> loadFailure() for a list that failed while the memories loaded (#186)
    loading: true,
    ready: null, // the database answers (null = not asked yet)
    away: false, // the server itself does not answer (serverWatch.mjs)
    pending: new Map() // "skillId|agent" -> "allow" | "block", until 적용
  });
  // What the memory and review lists ask for besides this scope: what everyone in the project shares and what only one agent uses (recordLevels.mjs).
  Object.defineProperty(state, "around", { get: () => (state.caps?.record_levels ? { levels: true } : {}) });

  const skillPrefs = createSkillPreferenceStore(state, { getItem: k => localStorage.getItem(k), setItem: (k, v) => localStorage.setItem(k, v) });
  let skillDataOwner = null;
  const $ = (s) => document.querySelector(s);
  // Skills that ran at least 5 times in the usage window and failed in 30% or more of those runs. Only runs an
  // agent reported count here: a session log does not say how a run ended.
  const ranKnown = (u) => (u ? u.count - (u.logged || 0) : 0);
  function flakySkills(d) {
    if (!d.skillUse) return [];
    const rate = (sk) => { const u = d.skillUse.get(sk.id); return ranKnown(u) >= 5 ? u.failures / ranKnown(u) : 0; };
    const bad = (sk) => rate(sk) >= 0.3;
    return (d.skills || []).filter((sk) => sk.status !== "deprecated" && bad(sk)).sort((a, b) => rate(b) - rate(a));
  }
  function trimSlash(s) {
    let t = s.trim();
    while (t.endsWith("/")) {
      t = t.slice(0, -1);
    }
    return t;
  }
  const DAY = 86400000;
  const KINDS = {
    user: ["선호", "users-three"], procedural: ["작업 규칙", "stack"], decision: ["결정", "git-merge"],
    lesson: ["교훈", "lightbulb"], episodic: ["기록", "clock-counter-clockwise"], semantic: ["사실", "file-text"]
  };
  // Runtimes the skill router knows. Logos come from the agent logo set in the design file.
  const AGENTS = [["claude_code", "Claude Code", "img:claude.svg"], ["codex", "Codex", "sym:a-codex"], ["zcode", "ZCode", "sym:a-zcode"],
    ["gemini", "Gemini CLI", "sym:a-gemini"], ["antigravity", "Antigravity", "sym:a-gemini"], ["grok", "Grok", "sym:a-grok"], ["opencode", "OpenCode", "sym:a-opencode"], ["cursor", "Cursor", "sym:a-cursor"], ["hermes", "Hermes Agent", "sym:a-hermes"]];
  function agentLogo(spec, name) {
    const tile = el("span", "agent-tile");
    tile.title = name;
    const [kind, ref] = spec.split(":");
    if (kind === "img") {
      const img = el("img"); img.src = `img/${ref}`; img.alt = name; tile.append(img);
    } else {
      tile.classList.add("mono-logo");
      const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
      svg.setAttribute("aria-label", name);
      const use = document.createElementNS("http://www.w3.org/2000/svg", "use");
      use.setAttribute("href", `#${ref}`);
      svg.append(use); tile.append(svg);
    }
    return tile;
  }
  const shownAgents = () => pages.shownAgents();
  // Agents that reach Arkism over the web only (no program on this server to report): the skill filter lists each one once it
  // has saved a memory. The saved_from counts are read once per connection.
  const WEB_AGENTS = [["muse", "Muse", "img:brand/muse-color.svg"], ["pickle", "Pickle", "img:brand/pickle.png"], ["deepseek", "DeepSeek", "img:brand/deepseek-color.svg"]];
  let webSeen = { generation: null, keys: new Set() };
  function readWebAgents() {
    const generation = state.connection.generation;
    if (!state.token || webSeen.generation === generation) return;
    const mine = webSeen = { generation, keys: new Set() };
    void appApi.request("/v1/memories/query", { method: "POST", body: JSON.stringify({ scope: state.scope, ...state.around, state: "active", sort: "recent", limit: 1 }) }).then((r) => {
      if (webSeen !== mine) return;
      mine.keys = new Set(Object.keys(r?.facets?.saved_from || {}));
      if (state.view === "skills" && WEB_AGENTS.some(([k]) => mine.keys.has(k))) render(false);
    }, () => { /* an older server: the filter keeps the agents it knows */ });
  }
  const skillAgents = () => [...shownAgents(), ...WEB_AGENTS.filter(([k]) => webSeen.keys.has(k))];
  // An agent the minute report says is not installed: nothing to fix, so 홈 and the status card leave it out.
  const missingAgent = (key) => pages.missingAgent(key);
  const presentAgents = () => shownAgents().filter(([k]) => !missingAgent(k));
  const extractorIssue = () => window.ArkismHomeStart.extractorIssue(state.data.tools); // 기억 뽑을 모델 (home-start.js)
  const agentName = (key) => (AGENTS.find(([k]) => k === key) || [key, key])[1];
  // Agents the server reports beyond the skill router's runtimes (ones the owner added by hand). They read only their own
  // skill folder, so the sidebar shows that folder's count and opens 설정 › 에이전트, and the status card shows their connection.
  const extraAgents = () => (state.data.tools?.agents || []).filter((a) => pages.agentWanted(a) && !AGENTS.some(([k]) => k === a.id));
  function syncExtraAgents() {
    const extras = extraAgents();
    const ids = new Set(extras.map((a) => a.id));
    document.querySelectorAll("[data-extra-agent]").forEach((n) => { if (!ids.has(n.dataset.extraAgent)) n.remove(); });
    const row = document.getElementById("status-agents");
    for (const a of extras) {
      if (!document.querySelector(`#status-agents [data-agent="${a.id}"]`)) {
        const tile = pages.logoOf(a);
        tile.dataset.agent = tile.dataset.extraAgent = a.id;
        tile.title = a.name;
        row.append(tile);
      }
    }
  }
  const ORIGINS = { "claude-code": "Claude Code", claude_code: "Claude Code", codex: "Codex", zcode: "ZCode", gemini: "Gemini CLI", antigravity: "Antigravity", "antigravity-cli": "Antigravity", grok: "Grok", opencode: "OpenCode", cursor: "Cursor", hermes: "Hermes Agent", muse: "Meta Muse", deepseek: "DeepSeek",
    pickle: "Pickle", openclaw: "OpenClaw", openhands: "OpenHands", copilot: "GitHub Copilot", windsurf: "Windsurf", cline: "Cline", roocode: "Roo Code", kilocode: "Kilo Code",
    amp: "Amp", goose: "Goose", devin: "Devin", manus: "Manus", kiro: "Kiro", junie: "Junie", trae: "Trae", qoder: "Qoder", perplexity: "Perplexity", grokbot: "Grok Bot" };

  // ---------------------------------------------------------------- helpers
  function el(tag, cls, text) {
    const n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined && text !== null) n.textContent = text;
    return n;
  }
  // 사용자 데이터(기억 본문·스킬 설명 등): 영어 화면에서도 번역하지 않는다 (i18n.js).
  function raw(node) { node.setAttribute("data-no-i18n", ""); return node; }
  // 화면 문구가 사용자 데이터와 한 줄에 섞여 raw()로 감싸야 할 때: 만들 때 미리 번역한다 (한국어 화면이면 그대로).
  const tr = (s) => (window.ArkismI18n ? window.ArkismI18n.translate(s) : s);
  function icon(name, cls = "icon") {
    const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    svg.setAttribute("class", cls);
    svg.setAttribute("aria-hidden", "true");
    const use = document.createElementNS("http://www.w3.org/2000/svg", "use");
    use.setAttribute("href", `#i-${name}`);
    svg.append(use);
    return svg;
  }
  // Category chips and badges (208:17763): categories are the person's own words, so the icon is a guess from them.
  // An icon the person picked wins: crew categories they made (arkism.crewCatIcons, this PC only — the server keeps a crew
  // category as a plain string), then a 설정 › 카테고리 entry with the same name (arkism.prefs), then the guess.
  const guessCatIcon = (c) => (/git|release|릴리/i.test(c) ? "git-branch" : /plan|기획/i.test(c) ? "file-text" : /research|리서/i.test(c) ? "magnifying-glass"
    : /design|디자/i.test(c) ? "palette" : /code|코드/i.test(c) ? "code" : /image|이미지/i.test(c) ? "image" : /기록|비서|doc|note/i.test(c) ? "book-open" : c ? "tag" : "squares-four");
  const CAT_ICON_CHOICES = ["tag", "stack", "code", "terminal", "git-branch", "file-text", "book-open", "palette", "image", "presentation", "magnifying-glass", "lightbulb",
    "brain", "sparkle", "robot", "database", "archive", "chart-bar", "globe", "calendar", "paper-plane", "chat-text", "users-three", "puzzle-piece"];
  let crewCatIcons = {};
  try { crewCatIcons = JSON.parse(stored("arkism.crewCatIcons") || "{}") || {}; } catch (_) { /* start fresh */ }
  let prefsRaw, prefsIcons = new Map();
  function prefsCatIcon(c) {
    const now = stored("arkism.prefs");
    if (now !== prefsRaw) {
      prefsRaw = now; prefsIcons = new Map();
      try { for (const x of JSON.parse(now || "null")?.categories || []) if (x?.name && x.icon) prefsIcons.set(x.name, x.icon); } catch (_) { /* no saved categories */ }
    }
    return prefsIcons.get(c);
  }
  const catIcon = (c) => (c && (crewCatIcons[c] || prefsCatIcon(c))) || guessCatIcon(c);
  // The category chip in a crew popup head: its icon, the name (or 카테고리) and a caret.
  function catChipBody(c) { return [icon(c ? catIcon(c) : "tag"), raw(el("span", "", c || tr("카테고리"))), icon("caret-down")]; }
  // Category menu for the crew popups (expert · team · automation): pick one, clear it, or make a new one with a name and an icon.
  function catMenu(anchor, { list, current, onPick }) {
    const doc = anchor.ownerDocument; // a popout window's, when the popup is there
    doc.querySelector(".cat-menu")?.remove();
    if (current && !list.includes(current)) list = [...list, current];
    const m = el("div", "cat-menu");
    m.setAttribute("role", "dialog");
    m.setAttribute("aria-label", "카테고리");
    const close = (refocus) => { m.remove(); doc.removeEventListener("pointerdown", away, true); if (refocus && anchor.isConnected) anchor.focus(); };
    const away = (e) => { if (!m.contains(e.target) && !anchor.contains(e.target)) close(); };
    const pickNow = (v) => { close(true); onPick(v); };
    const item = (label, ic, on, fn, mine = true) => {
      const b = el("button", `cat-menu-item${on ? " on" : ""}`);
      b.type = "button";
      b.setAttribute("aria-pressed", String(on));
      b.append(icon(ic), mine ? raw(el("span", "", label)) : el("span", "", label));
      b.addEventListener("click", fn);
      m.append(b);
      return b;
    };
    // Each category: hover shows a pencil on the right that turns the row into the same name + icon form
    for (const c of list) {
      const b = item(c, catIcon(c), c === current, () => pickNow(c)), row = el("div", "cat-menu-row");
      const pen = el("button", "cat-menu-edit"); pen.type = "button"; pen.title = tr("카테고리 고치기"); pen.setAttribute("aria-label", `${tr("카테고리 고치기")}: ${c}`); pen.append(icon("pencil-simple"));
      pen.addEventListener("click", (e) => { e.stopPropagation(); const f = newForm({ name: c, icon: catIcon(c), onOk: (v, ic) => renameCat(c, v, ic) }); row.replaceWith(f); f.querySelector("input").focus(); place(); });
      b.replaceWith(row); row.append(b, pen);
    }
    // A new name moves every expert, team and automation in that category with it; the icon is kept on this PC.
    async function renameCat(old, v, ic) {
      if (v !== old && list.includes(v)) { notice(tr("같은 이름의 카테고리가 있어요.")); return; }
      crewCatIcons[v] = ic;
      let fail = 0;
      if (v !== old) for (const rec of (state.data.crew || []).filter((r) => r.crew?.category === old)) {
        try { const saved = await appApi.request(`/v1/crew/${encodeURIComponent(rec.id)}`, { method: "POST", body: JSON.stringify({ scope: state.scope, expected_revision: rec.revision, crew: { ...rec.crew, category: v } }) });
          Object.assign(rec, saved?.crew ? saved : { crew: { ...rec.crew, category: v } }); } catch (_) { fail++; }
      }
      if (v !== old && !fail) delete crewCatIcons[old]; // records that failed to move keep the old name, so keep its icon too
      store("arkism.crewCatIcons", JSON.stringify(crewCatIcons));
      if (fail) notice(`${fail}개는 이름을 바꾸지 못했어요. 다시 해 주세요.`);
      if (current === old) pickNow(v); else { close(true); onPick(current); } // repaint the chip and lists with the new name/icon
    }
    if (current) item("카테고리 없음", "x", false, () => pickNow(""), false);
    const add = item("새 카테고리", "plus", false, () => { const f = newForm(); add.replaceWith(f); f.querySelector("input").focus(); place(); }, false);
    function newForm(edit) { // edit: { name, icon, onOk(name, icon) } for an existing category
      const f = el("div", "cat-new");
      const name = el("input");
      name.maxLength = 40; name.placeholder = "새 카테고리"; name.setAttribute("aria-label", edit ? "카테고리 이름" : "새 카테고리 이름"); if (edit) name.value = edit.name;
      let pick = edit && CAT_ICON_CHOICES.includes(edit.icon) ? edit.icon : "tag", picked = !!edit;
      const grid = el("div", "cat-icons");
      grid.setAttribute("role", "radiogroup"); grid.setAttribute("aria-label", "아이콘");
      const paint = () => grid.querySelectorAll("button").forEach((b) => { const on = b.dataset.icon === pick; b.setAttribute("aria-checked", String(on)); b.tabIndex = on ? 0 : -1; });
      const choose = (n, focus) => { pick = n; picked = true; paint(); if (focus) grid.querySelector(`[data-icon="${n}"]`).focus(); };
      for (const n of CAT_ICON_CHOICES) {
        const b = el("button", "cat-icon");
        b.type = "button"; b.dataset.icon = n; b.title = n;
        b.setAttribute("role", "radio"); b.setAttribute("aria-label", n);
        b.append(icon(n));
        b.addEventListener("click", () => choose(n));
        grid.append(b);
      }
      // Arrow keys move the choice, like any radio group; up/down jump a row of 8.
      grid.addEventListener("keydown", (e) => {
        const step = { ArrowRight: 1, ArrowLeft: -1, ArrowDown: 8, ArrowUp: -8 }[e.key];
        if (!step) return;
        e.preventDefault();
        const i = CAT_ICON_CHOICES.indexOf(pick), n = CAT_ICON_CHOICES.length;
        choose(CAT_ICON_CHOICES[(i + step + n) % n], true);
      });
      // Until an icon is picked, it follows the name (디자인 → palette).
      name.addEventListener("input", () => { if (!picked) { const g = guessCatIcon(name.value.trim()); pick = CAT_ICON_CHOICES.includes(g) ? g : "tag"; paint(); } });
      const ok = () => {
        const v = name.value.trim();
        if (!v) { name.focus(); return; }
        if (edit) { if (!f.inert) { f.inert = true; edit.onOk(v, pick); } return; } // one rename at a time while the moves run
        crewCatIcons[v] = pick;
        store("arkism.crewCatIcons", JSON.stringify(crewCatIcons));
        pickNow(v);
      };
      name.addEventListener("keydown", (e) => { if (e.key === "Enter" && !e.isComposing) { e.preventDefault(); ok(); } });
      const foot = el("div", "cat-new-foot");
      foot.append(button("취소", "ghost", null, () => close(true)), button(edit ? "저장" : "추가", "primary", null, ok));
      f.append(name, el("div", "cat-new-label", "아이콘"), grid, foot);
      paint();
      return f;
    }
    m.addEventListener("keydown", (e) => { if (e.key === "Escape" && !e.defaultPrevented) { e.preventDefault(); e.stopPropagation(); close(true); } });
    // Fixed under the chip, inside its dialog (the top layer), kept on screen.
    function place() {
      const r = anchor.getBoundingClientRect(), w = m.offsetWidth, hgt = m.offsetHeight, { innerWidth, innerHeight } = doc.defaultView;
      const left = Math.max(8, Math.min(r.left, innerWidth - w - 8)), top = r.bottom + 4 + hgt > innerHeight - 8 ? Math.max(8, r.top - 4 - hgt) : r.bottom + 4;
      m.style.left = `${left}px`; m.style.top = `${top}px`;
      // a dragged dialog (translate) holds its fixed children: move by what the menu actually landed off
      const got = m.getBoundingClientRect();
      m.style.left = `${2 * left - got.left}px`; m.style.top = `${2 * top - got.top}px`;
    }
    (anchor.closest("dialog") || doc.body).append(m);
    place();
    doc.addEventListener("pointerdown", away, true);
    (m.querySelector(".cat-menu-item.on") || m.querySelector(".cat-menu-item"))?.focus();
  }
  function button(label, cls, iconName, onClick) {
    const b = el("button", `btn ${cls || ""}`.trim());
    b.type = "button";
    if (iconName) b.append(icon(iconName));
    b.append(label);
    if (onClick) b.addEventListener("click", onClick);
    return b;
  }
  const appApi = createAppApi({
    get readJSON() { return readJSON; },
    get state() { return state; },
    get tauri() { return tauri; },
    get trimSlash() { return trimSlash; },
    // the app's language, sent as Accept-Language so the server reads numeric dates in its order
    lang: () => document.documentElement.lang,
    heard: (answered, status) => serverWatch.heard(answered, status)
  });
  const serverWatch = createServerWatch({
    state, request: appApi.request, busy: () => syncVisible.blocked(),
    changed: () => { renderStatusCard(); appConnection.serverBanner.draw(); },
    // it may be a newer server now; a page with its own list that failed (규칙, 대화, 기억 문서) loads it again on the event
    back: () => { void appConnection.serverBanner.check(); void syncVisible(); window.dispatchEvent(new CustomEvent("arkism:server-back")); },
    reload: () => { notice(""); void loadAll(); }
  });

  function renderSearchResults(reset) {
    // The committed input redraws with the newest page once composition finishes.
    if (!searchIsComposing(document.activeElement)) render(reset);
  }
  const memoryPaging = createMemoryPaging({
    get $() { return $; },
    get el() { return el; },
    get generation() { return state.connection.generation; },
    set generation(value) { state.connection.generation = value; },
    get query() { return appApi.query; },
    get render() { return renderSearchResults; },
    get request() { return appApi.request; },
    get state() { return state; }
  });

  const collectionPaging = createCollectionPaging({ state, request: appApi.request, createPager: window.ArkismMemoryPages.create });
  const virtualList = createVirtualList();
  const catalogQuery = createCatalogQuery({ state, request: appApi.request, createPager: window.ArkismMemoryPages.create,
    preferences: () => ({ categories: pages.prefs.categories, agents: skillAgents().map(([id]) => id), kept: keptMemories(), collectUnused: pages.prefs.collectUnused !== false }), render: renderSearchResults });

  function ago(value) {
    if (!value) return "—";
    const t = new Date(value).getTime();
    if (Number.isNaN(t)) return "—";
    const m = Math.floor((Date.now() - t) / 60000);
    if (m < 1) return "방금";
    if (m < 60) return `${m}분 전`;
    const h = Math.floor(m / 60);
    if (h < 24) return `${h}시간 전`;
    const d = Math.floor(h / 24);
    if (d === 1) return "어제";
    if (d < 14) return `${d}일 전`;
    return new Intl.DateTimeFormat(globalThis.ArkismI18n?.locale() || "ko-KR", { month: "long", day: "numeric" }).format(new Date(value));
  }
  const shortDate = (v) => v ? new Intl.DateTimeFormat(globalThis.ArkismI18n?.locale() || "ko-KR", { month: "long", day: "numeric" }).format(new Date(v)) : "—";
  const kindLabel = (k) => (KINDS[k] || [k || "기억"])[0];
  const memRepo = (m) => (m.tags || []).find((t) => t.startsWith("repo:"))?.slice(5) || "";
  const tagValue = (item, prefix) => (item.tags || []).find((t) => t.startsWith(prefix))?.slice(prefix.length) || "";
  // Where a memory was saved from (server saved_from: the agent, or an API key or connector app). A product name is shown
  // as is; a channel only says how it came when no agent or app is named.
  const SAVED_CHANNELS = { mcp: "기억 도구", hook: "자동 수집", api_key: "API 키", connector: "커넥터", app: "앱", import: "가져오기", cli: "명령줄", api: "API" };
  const savedFromName = (key) => ORIGINS[key] || key;
  const savedFromNames = (item) => [...new Set((item.saved_from || []).map((l) => l.agent ? savedFromName(l.agent) : l.app || "").filter(Boolean))].join(", ");
  function savedFromDetail(item) {
    return (item.saved_from || []).map((l) => {
      const how = [SAVED_CHANNELS[l.channel] || "", l.host === "pc" ? "PC" : l.host === "server" ? "서버" : ""].filter(Boolean).join(" · ");
      const who = l.agent ? savedFromName(l.agent) : l.app || "";
      return [who, how].filter(Boolean).join(" · ");
    }).filter(Boolean).join(" / ");
  }
  function agentOf(item) {
    const named = savedFromNames(item);
    if (named) return named;
    const ev = tagValue(item, "event_id:");
    const key = ev.split(":")[0];
    return ORIGINS[key] || "";
  }
  const isReflection = (item) => (item.generator?.prompt_version || "").startsWith("session-reflect");
  function originOf(item) {
    const tags = item.tags || [];
    if (isReflection(item)) return "세션 반성";
    if (tags.includes("basis:explicit_user")) return "사용자 말";
    if (tags.includes("event:backfill")) return "가져옴";
    if (tags.includes("basis:assistant_result")) return "에이전트 결과";
    if (tags.includes("basis:inferred")) return "AI 추측";
    return item.created_by_type === "human" ? "직접 입력" : "가져옴";
  }
  // An approved always/never rule also becomes a directive every session opens with, so the reviewer sees that first.
  const isRule = (item) => (item.tags || []).some((t) => t === "rule:always" || t === "rule:never");
  const standing = (m) => m.kind === "user" || m.kind === "procedural";
  function usageOf(id) {
    if (!state.usageDone) return null;
    const u = state.usage.get(id);
    return { d7: u?.d7 || 0, d30: u?.d30 || 0, label7: String(u?.d7 || 0), last: u?.last || "" };
  }
  // Legacy `used` counts text overlap, not actual answer use. Review suggestions are manual.
  const memUse = () => state.data.tools?.memory_use || null;
  function memStat(id) {
    const u = memUse();
    if (!u) return null;
    if (!u._by) u._by = new Map(u.items.map((x) => [x.id, x]));
    return u._by.get(id) || { injected: 0, used: 0 };
  }
  const KEEP_KEY = "arkism.keptMemories";
  const keptMemories = () => { try { return JSON.parse(localStorage.getItem(KEEP_KEY) || "[]"); } catch (_) { return []; } };
  // A memory with a review date (맞아요 sets one) is asked about on that day, not before for how it is used.
  const overlapReview = (m) => { const s = memStat(m.id); return !!s && s.injected >= 3 && s.used === 0 && !m.review_due_at && !keptMemories().includes(m.id); };
  function savedHow(m) {
    return `${originOf(m)} · ${window.ArkismMemoryManagement.approval(m).label}`;
  }
  const reviewOverdue = (m) => !!m.review_due_at && new Date(m.review_due_at).getTime() <= Date.now();
  const idleFromUsage = (m) => {
    if (pages.prefs.collectUnused !== false && typeof overlapReview === "function" && overlapReview(m)) return true;
    const u = usageOf(m.id);
    return !!u && u.d30 === 0 && !standing(m) && Date.now() - new Date(m.created_at).getTime() > 7 * DAY;
  };
  const idle = m => m.review_due_at ? reviewOverdue(m) : idleFromUsage(m);
  const matches = (text) => !state.query || text.toLowerCase().includes(state.query);

  function setStatus(mode, text) {
    $("#status-dot").className = `dot ${mode}`;
    $("#status-dot").dataset.mode = mode;
    $("#status-text").textContent = text;
    // all well: the rows below already show it in colour, so the summary line only speaks up for a problem
    $("#status-text").parentElement.hidden = mode === "ready";
  }
  function dbLabel() {
    if (state.away) return "알 수 없음";
    if (state.ready === null) return "확인 중";
    return state.ready ? "Postgres" : "응답 없음";
  }
  // The sidebar card: one line when all is well, the details behind "주의 N ⌄".
  // Each agent's link to Arkism, from the server's minute report (agent_tools): is it installed and read,
  // did the host report lately, and does any of its MCP servers wait for a sign-in.
  function agentHealth(key) {
    const t = state.data.tools;
    const unavailable = window.ArkismHomeStart.inventoryStatus(state);
    if (unavailable) return unavailable;
    const age = Math.round((Date.now() - new Date(t.collected_at).getTime()) / 60000);
    const info = (t.agents || []).find((a) => a.id === key);
    // the report is in, so an agent it leaves out is not still being checked (#189)
    if (!info) return t.agents ? ["bad", "연결 안 됨", "서버 보고에 이 에이전트가 없어요"] : ["", "알 수 없음", "이 서버는 에이전트 상태를 보고하지 않아요"];
    if (!info.found) return ["", "설치 안 됨", state.mode === "local" ? "이 PC에 설치돼 있지 않아요" : "서버에 설치돼 있지 않아요"];
    if (!info.enabled) return ["bad", "꺼짐", "Arkism이 읽지 않아요 (설정 › 에이전트)"];
    const login = (t.servers || []).filter((x) => x.agents?.[key] === "on" && x.login?.[key] === "needed").map((x) => x.name);
    if (login.length) return ["warn", "로그인 필요", `MCP 로그인 필요: ${login.join(", ")}`];
    if (age > 3) return ["warn", "느림", `마지막 확인 ${age}분 전`];
    return ["ok", "연결됨", "연결됨"];
  }
  function renderStatusCard() {
    const d = state.data;
    const host = (() => { try { return new URL(state.server).host; } catch (_) { return state.server; } })();
    const skills = listCount("skills", state.skillTotal), skillsUnknown = skills.state === "failed";
    const items = [
      ["brain", "메모리 DB", tr(dbLabel()), state.ready !== false && !state.away],
      ["database", "서버", state.away ? tr("응답 없음") : host, !state.away],
      ["git-merge", "스킬 허브", skillsUnknown ? "—" : tr(`${skills.text}개`), !skillsUnknown],
      ...(state.mode === "local" ? [] : [["lock-simple", "로그인 상태", state.email || tr(state.defaults.web ? "로그인됨" : "SSH 연결"), true]])
    ];
    const ex = extractorIssue();
    if (ex) items.push(["warning-circle", "기억 뽑을 모델", tr(ex.short), false]);
    const failedLists = Object.keys(state.listErrors).length;
    if (failedLists) items.push(["database", "불러오지 못한 목록", tr(`${failedLists}개`), false]); // #186
    // 설정 › 에이전트에서 끈 에이전트는 타일과 목록에서 뺀다.
    syncExtraAgents();
    const tiles = [...document.querySelectorAll("#status-agents [data-agent]")];
    const off = new Set(pages.prefs.agentsOff);
    tiles.forEach((tile) => { tile.hidden = off.has(tile.dataset.agent) || missingAgent(tile.dataset.agent); });
    // The tiles carry each agent's health (border colour, hover text); no text list repeats it.
    const agents = tiles.filter((tile) => !tile.hidden).map((tile) => {
      const name = tile.title.split(" · ")[0];
      const [cls, label, why] = agentHealth(tile.dataset.agent);
      tile.classList.remove("ok", "warn", "bad");
      if (cls) tile.classList.add(cls);
      tile.title = `${name} · ${why}`;
      // v4 (Figma 198:3468): each agent is a row — logo, name, what to do next, state badge.
      if (!tile.querySelector(".st-name")) tile.append(el("span", "st-name"), el("output", "st-badge"));
      const nameBox = tile.querySelector(".st-name");
      nameBox.replaceChildren(el("span", "", name));
      if (cls === "warn" || cls === "bad") {
        const fix = el("button", "st-fix", label === "로그인 필요" ? "MCP 로그인 ›" : "에이전트 관리 ›");
        fix.type = "button";
        fix.addEventListener("click", () => { card.hidden = true; if (label === "로그인 필요") { state.toolTab = "mcp"; state.toolAgent = tile.dataset.agent; return go("tools"); } state.settingsTab = "agents"; go("settings"); });
        nameBox.append(fix);
      }
      tile.querySelector(".st-badge").textContent = label;
      tile.querySelector(".st-badge").className = `st-badge ${cls || ""}`.trim();
      return cls;
    });
    const issues = items.filter((i) => !i[3]).length + agents.filter((cls) => cls === "warn" || cls === "bad").length;
    const badge = $("#status-toggle");
    // Icon colour follows the worst state: red = server/DB down or an agent missing, amber = needs a look, green = fine.
    const level = $("#status-dot").dataset.mode !== "ready" || items.some((i) => !i[3]) || agents.includes("bad") ? "bad" : issues ? "warn" : "ok";
    badge.classList.remove("ok", "warn", "bad"); badge.classList.add(level);
    $("#status-badge").textContent = issues ? `주의 ${issues}` : "자세히";
    const card = $("#status-card");
    $("#status-list").replaceChildren(...items.map(([ic, label, value, ok]) => {
      const li = el("li", ok ? "" : "warn");
      li.append(icon(ic), el("span", "", label), raw(el("output", "", value)), el("i", `dot ${ok ? "ready" : "error"}`));
      return li;
    }));
    if (!card.querySelector(".st-foot")) {
      const foot = el("div", "st-foot");
      foot.append(el("p", "", "상태 아이콘 색: 초록 정상 · 주황 확인 필요 · 빨강 연결 문제·멈춤"), button("설정", "", null, () => { card.hidden = true; openSettings(); }));
      card.append(foot);
    }
    const newest = d.memories.reduce((t, m) => Math.max(t, new Date(m.created_at).getTime() || 0), 0);
    const last = newest ? ago(new Date(newest)) : "—";
    $("#status-meta").textContent = state.memoryTotals ? `기억 ${memoryPaging.memoryCount()}개 · 마지막 저장 ${last}` : `불러온 기억 ${memoryPaging.memoryCount()}개 · 마지막 저장 ${last}`;
  }
  // Dialog keys, on this page and on each popout window's (popup-drag.js), where its popups keep them.
  const dialogKeys = (d) => {
    // 취소·닫기 buttons close their dialog by submitting it with value "cancel": skip the form check,
    // so an empty required field (새 팀·새 자동화의 이름 …) never stops a dialog from closing.
    d.addEventListener("click", (e) => {
      const b = e.target.closest?.('dialog button[value="cancel"]');
      if (b) b.formNoValidate = true;
    }, true);
    // Enter in a dialog's field means its main button (저장·만들기 …), never the ✕ that comes first in the form.
    // Korean input confirms a syllable with Enter too, so that Enter is left alone; so is a field that handles its own
    // Enter (사진 찾기 …): this listens after it and skips an Enter it already took (preventDefault).
    d.addEventListener("keydown", (e) => {
      const t = e.target;
      if (e.key !== "Enter" || e.defaultPrevented || e.isComposing || t?.tagName !== "INPUT" || ["button", "submit", "checkbox", "radio", "file"].includes(t.type)) return;
      const form = t.closest("dialog form");
      if (!form) return;
      e.preventDefault();
      const submits = [...form.querySelectorAll("button")].filter((b) => b.type === "submit" && b.value !== "cancel" && !b.disabled);
      const main = submits.find((b) => b.classList.contains("primary")) || submits.at(-1);
      if (main) form.requestSubmit(main);
    });
  };
  dialogKeys(document);
  (window.ArkismPopoutSetup ||= {}).dialogKeys = dialogKeys;
  // 알림 줄: 문구 하나와 닫기(×). 다른 화면으로 가도 지워진다.
  // action: [label, run] adds one button to the message (되돌리기 right after a delete).
  function notice(text, action) {
    // An open window (dialog) covers the page, so its messages show inside that window instead.
    const doc = window.ArkismPopout?.current() || document; // the window the user is in: a popout's popup too
    const top = [...doc.querySelectorAll("dialog[open]")].pop();
    for (const d of [document, ...window.ArkismPopout?.docs() || []]) d.querySelectorAll(".dlg-notice").forEach((x) => { if (x.parentElement !== top) x.remove(); });
    let n = $("#notice");
    if (top) {
      n.hidden = true;
      n = top.querySelector(":scope > .dlg-notice") || top.appendChild(el("output", "notice dlg-notice"));
    }
    messageLine(n, text, action && [action[0], () => { notice(""); action[1](); }], () => notice(""));
  }
  // One message line, n: its text, its button and ×; hidden without a text.
  function messageLine(n, text, action, onClose) {
    n.replaceChildren();
    n.classList.remove("st-notice");
    n.hidden = !text;
    if (!text) return;
    text = globalThis.ArkismFailure.plain(text); // no message ends in a raw code
    const close = el("button", "notice-close");
    close.type = "button";
    close.setAttribute("aria-label", "알림 닫기");
    close.append(icon("x"));
    close.addEventListener("click", onClose);
    n.append(el("span", "", text));
    if (action) n.append(button(action[0], "small", null, action[1]));
    n.append(close);
  }

  // 알림 자리에 공통 상태 화면 하나 (Figma 198:3554, home-checks.js ArkismState.of), 닫기(×)는 그대로.
  function stateNotice(kind, on, over) {
    notice("");
    const n = $("#notice");
    n.hidden = false;
    n.classList.add("st-notice");
    const close = el("button", "notice-close");
    close.type = "button";
    close.setAttribute("aria-label", "알림 닫기");
    close.append(icon("x"));
    close.addEventListener("click", () => notice(""));
    n.replaceChildren(window.ArkismState.of(kind, on, over), close);
  }
  // 권한 오류(access_denied)는 공통 권한 화면으로; 다른 오류는 그대로 알림.
  function failNotice(e, denied, other) {
    if (e.message !== "access_denied") return notice(other);
    stateNotice("denied", { account: () => { notice(""); go("settings"); } }, { text: denied });
  }
  // ---------------------------------------------------------------- data
  let memoryFilterOwner = "";
  async function loadAll(verifiedCaps) {
    const owner = JSON.stringify([state.server, state.scope, state.token]);
    if (memoryFilterOwner !== owner) { state.tagsAll = []; inbox.over(); }
    memoryFilterOwner = owner;
    const g = ++state.connection.generation, t0 = performance.now();
    state.loading = true;
    skillDataOwner = null;
    collectionPaging.reset(); catalogQuery.reset(); similarity.reset(); closeCatalogComparison();
    memoryPaging.memoryPages.reset(); memoryPaging.memoryResults.reset(); memoryPaging.maintenanceRecords.clear(); memoryPaging.legacyMemorySearch.clear();
    state.usage = new Map();
    state.usageDone = false;
    state.usageFailed = false;
    state.memoryTotals = null;
    state.candidateTotal = null;
    state.waitingTotals = null;
    state.skillTotal = null;
    state.listErrors = {};
    state.versions = new Map();
    state.versionsDone = false;
    render();
    try {
      // open() already verified this exact capabilities object. Manual reloads
      // recheck the account so a narrower grant also changes the local bucket.
      if (!verifiedCaps || verifiedCaps !== state.caps) {
        const caps = await appApi.request(`/v1/capabilities?${appApi.query()}`);
        if (g !== state.connection.generation) return;
        state.caps = caps;
      }
      if (!skillPrefs.matches(state.caps)) await skillPrefs.bind(state.caps);
      if (g !== state.connection.generation) return;
      const loadingSkillsFor = skillPrefs.current();
      const canReview = !!state.caps?.actions?.review_list;
      void serverWatch.look(true);
      const reviewsReq = reviews.load();
      const trashReq = loadTrash(), draftsReq = skillViews.loadDrafts();
      const usageReq = appApi.request(`/v1/skills/usage?${appApi.query({ days: 60 })}`).then((r) => new Map((r.items || []).map((u) => [u.skill_id, u])), () => null);
      // Each list fails on its own and keeps its empty rows; only the memory list fails the whole load.
      const listErrors = {}, settle = (name, req, empty) => req.catch((e) => { listErrors[name] = loadFailure(e); return empty; });
      const [memories, candidates, conflicted, pairs, maintenance, skills, prompts, designSystems, tools, crewItems, providers, skillUse, reviewItems, skillTrash, skillDrafts, connects] = await Promise.all([
        memoryPaging.memoryPages.load(memoryPaging.memoryKey()),
        canReview ? settle("candidates", collectionPaging.read("candidates"), []) : [],
        canReview ? settle("conflicted", collectionPaging.read("conflicted"), []) : [],
        canReview ? settle("conflicted", loadPairs(), []) : [],
        canReview ? loadMaintenance() : [],
        settle("skills", collectionPaging.read("skills", true), []),
        settle("prompts", appApi.request(`/v1/prompts?${appApi.query()}`).then((r) => r.items || []), []),
        // null only when the server has no such route (an older server); any other failure is a failed list (#465)
        settle("designSystems", appApi.request(`/v1/design_systems?${appApi.query()}`).then((r) => r.items || [], (e) => (e?.status === 404 ? null : Promise.reject(e))), []),
        toolViews.loadTools(),
        settle("crew", crew.load(), []),
        models.load(), usageReq, reviewsReq, trashReq, draftsReq, loadConnects()
      ]);
      if (g !== state.connection.generation) return;
      skillDataOwner = loadingSkillsFor;
      state.data = { memories, candidates, conflicted, pairs, maintenance, skills, prompts, designSystems, tools, crew: crewItems, providers, skillUse, reviews: reviewItems, skillTrash, skillDrafts, connects };
      window.ArkismPerf?.note("load.all", performance.now() - t0, memories.length);
      void memoryPaging.hydrateMaintenance(g);
      state.loading = false;
      state.loadError = "";
      state.listErrors = listErrors;
      if (Object.keys(listErrors).length) setStatus("warn", "일부 목록을 불러오지 못했어요");
      else setStatus("ready", "기억 저장소·검색 정상");
      render();
      renderStatusCard();
      void loadUsage(g);
    } catch (e) {
      if (g !== state.connection.generation) return;
      state.loading = false;
      state.loadError = loadFailure(e); // { code, reached, retry, title, text }
      if (!state.loadError.reached) state.away = true; // the watch asks again, and loads by itself once the server is back
      // the last good load stays on screen; counts read "—" and Home's to-dos stay empty while loadError is set (#187)
      setStatus("error", "연결 확인 필요");
      render();
      // Home (and 전체 항목) already show the lost-connection card with its own retry, and the banner says it on every other screen
      if (state.loadError.reached && (state.view !== "todo" || homePage().kind === "start")) stateNotice("loadFailed", { retry: () => { notice(""); void loadAll(); } }, { note: state.loadError.text });
    }
  }
  // Assistants waiting to be connected (connect-requests.js); null when this server has no such list.
  const loadConnects = window.ArkismConnectRequests?.reader({ request: appApi.request, query: appApi.query, generation: () => state.connection.generation }) || (async () => null);
  // Server-wide totals (POST /v1/memories/query, one row each): every active memory and the idle ones, with kinds.
  // A server without the query keeps memoryTotals null and screens say "loaded so far" instead.
  let totalsRead = 0; // only the newest reading counts: an older answer that comes late still has what was decided since
  async function loadMemoryTotals(g) {
    const reading = ++totalsRead;
    const read = (s) => appApi.request("/v1/memories/query", { method: "POST", body: JSON.stringify({ scope: state.scope, ...state.around, state: s, limit: 1, kept_ids: keptMemories(), collect_unused: pages.prefs.collectUnused !== false }) })
      .then((r) => (Number.isSafeInteger(r?.total) ? r : null), () => null);
    const candidates = state.caps?.actions?.review_list ? appApi.request("/v1/memory_candidates/query", { method: "POST", body: JSON.stringify({ scope: state.scope, ...state.around, state: "candidate", limit: 1 }) })
      .then((r) => (Number.isSafeInteger(r?.total) ? r.total : null), () => null) : null;
    const waiting = state.caps?.actions?.review_list ? appApi.request("/v1/memory_candidates/query", { method: "POST", body: JSON.stringify({ scope: state.scope, ...state.around, state: "all", limit: 1 }) })
      .then((r) => (Number.isSafeInteger(r?.total) ? { total: r.total, unclassified: Number.isSafeInteger(r.facets?.unclassified) ? r.facets.unclassified : null } : null), () => null) : null;
    const skills = appApi.request("/v1/skills/query", { method: "POST", body: JSON.stringify({ scope: state.scope, state: "all", limit: 1 }) })
      .then((r) => (Number.isSafeInteger(r?.total) ? r.total : null), () => null);
    const [active, idleRows, candidateTotal, waitingTotals, skillTotal] = await Promise.all([read("active"), read("idle"), candidates, waiting, skills]);
    if (g !== state.connection.generation || reading !== totalsRead) return;
    state.candidateTotal = candidateTotal; // kept even when the memory totals failed
    state.waitingTotals = waitingTotals;
    state.skillTotal = skillTotal;
    if (active) state.memoryTotals = { active: active.total, idle: idleRows?.total ?? null, kinds: active.facets?.kinds || null };
    render(false);
  }
  // Use counts of every memory in one call (GET /v1/memory_usage: 7·30 days and the last use; unused memories are absent).
  async function loadUsage(g) {
    memoryPaging.lastMemoryUsage = Date.now();
    const t0 = performance.now();
    void loadMemoryTotals(g);
    const items = await appApi.request(`/v1/memory_usage?${appApi.query(state.around)}`).then((r) => r.items || [], () => null);
    if (g !== state.connection.generation) return;
    if (!items) { state.usageFailed = true; render(false); return; } // older server, no read:usage or a timeout: 쓰임 stays "…" instead of calling every memory one by one
    state.usage = new Map(items.map((u) => [u.id, u]));
    state.usageDone = true;
    state.usageFailed = false; // a visibleSync retry on the same connection recovered
    window.ArkismPerf?.note("load.usage", performance.now() - t0, items.length);
    render(false);
  }

  // shortcut: one version call per skill (6 at a time) for 품질·보안; add both to the skill list API if this gets slow.
  let versionsLoading = -1;
  async function loadVersions(g) {
    if (g !== state.connection.generation || versionsLoading === g) return;
    versionsLoading = g;
    const versions = state.versions;
    const loadedSkills = [...state.data.skills, ...catalogQuery.snapshot("skills").items, ...catalogQuery.snapshot("skillTrash").items];
    const queue = loadedSkills.filter((sk) => sk.version_id && !versions.has(sk.version_id));
    const worker = async () => {
      while (queue.length && g === state.connection.generation && versions === state.versions) {
        const sk = queue.shift();
        const version = await appApi.request(`/v1/skill_versions/${encodeURIComponent(sk.version_id)}?${appApi.query()}`).catch(() => null);
        if (g !== state.connection.generation) return;
        if (versions !== state.versions) return;
        versions.set(sk.version_id, version);
      }
    };
    await Promise.all(Array.from({ length: 6 }, worker));
    if (g !== state.connection.generation) return;
    if (versions !== state.versions) return;
    versionsLoading = -1;
    state.versionsDone = [...state.data.skills, ...catalogQuery.snapshot("skills").items, ...catalogQuery.snapshot("skillTrash").items].every(sk => !sk.version_id || versions.has(sk.version_id));
    render(false);
  }

  const syncVisible = createVisibleSync({
    state, memoryPaging, collectionPaging, catalogQuery, request: appApi.request, query: appApi.query,
    loadTools: () => toolViews.loadTools(), loadDrafts: () => skillViews.loadDrafts(), loadUsage, loadPairs: () => loadPairs(), loadConnects, render,
    get digests() { return digests; },
    panels: () => ({ relations, traits, reflections }),
    invalidateVersions: () => { versionsLoading = -1; }
  });
  document.addEventListener("input", (event) => {
    if (event.target.closest("#detail") && event.target.matches("input, textarea, select, [contenteditable=true]")) event.target.dataset.syncDirty = "true";
  });
  setInterval(syncVisible, 10000);
  setInterval(() => { if (!document.hidden) void serverWatch.look(); }, 10000);
  setInterval(() => void window.ArkismAlerts?.check({ state, request: appApi.request, query: appApi.query, tauri, runsOff: menuOff("agent") }), 10000); // 설정 › 일반 › 알림 (alerts.js)
  window.addEventListener("focus", syncVisible);
  window.addEventListener("online", () => void serverWatch.look());
  // 언어를 바꾸면 미리 번역한 글자(tr)와 날짜 형식도 새로 그린다.
  let drawnLang = window.ArkismI18n?.lang();
  window.addEventListener("arkism-look", () => { const l = window.ArkismI18n?.lang(); if (l !== drawnLang) { drawnLang = l; render(false); } });
  window.addEventListener("online", syncVisible);
  document.addEventListener("visibilitychange", syncVisible);
  window.addEventListener("arkism:connects", (e) => { state.data.connects = e.detail; updateCounts(); }); // answered in 설정 › 연결: the count of 검토 follows

  // ---------------------------------------------------------------- shell
  let shell = null; // shell.js: left menus and area tabs, set up once the screens exist
  const views = {
    todo: { title: () => todoTitle(), count: () => todoCount() },
    memories: { title: () => memoryList.memTitle()[0], sub: () => memoryList.memTitle()[1], count: () => memoryList.memTitle()[2] },
    skills: { title: () => (state.skillPage?.kind === "improve" ? `${(catalogQuery.record(`skill:${state.skillPage.id}`) || state.data.skills.find((x) => x.id === state.skillPage.id) || state.skillPage.skill)?.name || "스킬"} 개선하기` : { install: "GitHub에서 스킬 설치" }[state.skillPage?.kind] || (state.skillTab === "trash" ? "휴지통" : "스킬")),
      sub: () => ({ improve: "개선안 만들기 → 기존 버전과 비교 → 검토·승인 → 실제 작업에 시험 적용 순서로 진행해요.",
        install: "저장소 주소를 넣으면 안에 있는 스킬을 보여 줘요. 받은 파일은 실행하지 않아요." }[state.skillPage?.kind] || "에이전트가 일할 때 꺼내 쓰는 작업 방법이에요.") },
    design: { title: "디자인 시스템", sub: () => "앱·메일·웹·문서에 쓰는 색·글꼴·규칙 모음이에요. 하나를 고르면 오른쪽에서 자세히 볼 수 있어요." },
    images: {
      title: () => (state.promptRun ? `프롬프트 실행${(state.data.prompts.find((x) => x.id === state.promptRun)?.image_prompt.engine || "").startsWith("comfyui") ? " · ComfyUI" : ""}` : state.imageTab === "slide" ? "슬라이드 프롬프트" : "이미지 프롬프트"),
      sub: () => (state.promptRun ? "변수 값을 채우고 바로 만들거나, ComfyUI 워크플로우로 보내요." : state.imageTab === "slide" ? "발표·보고용 슬라이드 프롬프트와 만드는 스크립트를 모아 둬요. 카드를 고르면 오른쪽에서 고치고 바로 만들 수 있어요." : "자주 쓰는 이미지 프롬프트를 예시 이미지와 함께 모아 둬요. 모델과 카테고리로 골라 보세요.")
    },
    tools: { title: "플러그인", sub: () => (state.toolTab === "plugin" ? "플러그인은 스킬 + MCP + 명령을 한 번에 설치하는 묶음이에요." : "에이전트가 쓰는 외부 도구 서버예요. 플러그인은 스킬·MCP를 묶어서 한 번에 설치해요.") }
  };
  // Everything worth a look, most urgent first; the first three become "지금 할 일".
  // ---------------------------------------------------------------- 할 일: 새 스킬 제안 · 비슷한 스킬 · 안 쓰는 스킬
  const SUGGEST_KEY = "arkism.skillSuggest", SIMILAR_KEY = "arkism.similarDismissed";
  // Function declarations: the skills table reads these before this part of the file has run.
  function readKey(k, d) { try { return JSON.parse(localStorage.getItem(k) || "null") || d; } catch { return d; } } // private window: default
  function writeKey(k, v) { try { localStorage.setItem(k, JSON.stringify(v)); } catch { /* private window: not kept */ } }
  const homeOwner = () => skillPrefs.current() === skillDataOwner ? skillDataOwner : null;
  function homePreference(key, fallback) {
    try { return JSON.parse(homeOwner()?.read(key) || "null") ?? fallback; } catch { return fallback; }
  }
  const suggestions = () => {
    const s = homePreference(SUGGEST_KEY, {});
    const dismissed = Array.isArray(s.dismissed) ? s.dismissed : [];
    const items = Array.isArray(s.items) ? s.items.filter(x => x?.name && !dismissed.includes(x.name) && !state.data.skills.some(sk => sk.name === x.name)) : [];
    return { at: s.at, items, dismissed };
  };
  async function verifyHomeOwner(owner) {
    if (skillPrefs.current() !== owner) return false;
    const fresh = await appApi.request(`/v1/capabilities?${appApi.query()}`);
    if (skillPrefs.current() !== owner) return false;
    if (skillPrefs.matches(fresh)) return true;
    await loadAll();
    return false;
  }
  let analysisOwner = null;
  async function analyze() {
    const owner = homeOwner();
    if (!owner || !state.caps?.actions?.read_memories || analysisOwner === owner) return;
    analysisOwner = owner;
    renderHeadActions();
    const waitText = "AI가 최근 기억과 후보를 보고 새 스킬을 찾는 중이에요…";
    stateNotice("aiWait", {}, { text: waitText });
    let waitNode = $("#notice").firstChild;
    const clearWait = () => { if ($("#notice").firstChild === waitNode) notice(""); };
    owner.signal.addEventListener("abort", clearWait, { once: true });
    const slow = setTimeout(() => {
      if (skillPrefs.current() === owner && analysisOwner === owner && $("#notice").firstChild === waitNode && !$("#notice").hidden) {
        stateNotice("aiWait", {}, { text: waitText, slow: true });
        waitNode = $("#notice").firstChild;
      }
    }, 60000);
    const d = state.data;
    const lines = [...d.candidates, ...d.memories].filter((m) => ["procedural", "lesson", "decision"].includes(m.kind) || d.candidates.includes(m)).slice(0, 80).map((m) => `- ${(m.text || "").slice(0, 160)}`).join("\n");
    const prompt = `Existing skills: ${d.skills.map((sk) => sk.name).join(", ").slice(0, 4000)}\n\nRecent memories and memory candidates (traces of work the user asked for again and again):\n${lines || "(none)"}`;
    try {
      if (!await verifyHomeOwner(owner)) return;
      const a = await crew.assist("suggest", prompt, { purpose: "skill", signal: owner.signal });
      if (skillPrefs.current() !== owner) return;
      if (a.status !== "done") throw new Error(crew.assistError(a));
      if (!await verifyHomeOwner(owner)) return;
      const bracketText = a.output || "";
      const openAt = bracketText.indexOf("[");
      const closeAt = bracketText.lastIndexOf("]");
      const m = openAt >= 0 && closeAt > openAt ? [bracketText.slice(openAt, closeAt + 1)] : null;
      const items = (m ? JSON.parse(m[0]) : []).filter((x) => /^[a-z0-9][a-z0-9-]{0,63}$/.test(x?.name || "") && x.skill_md).slice(0, 3);
      const prev = JSON.parse(owner.read(SUGGEST_KEY) || "{}");
      owner.write(SUGGEST_KEY, JSON.stringify({ at: new Date().toISOString(), items, dismissed: Array.isArray(prev.dismissed) ? prev.dismissed : [] }));
      notice(items.length ? `새 스킬 제안 ${items.length}개를 찾았어요.` : "지금은 새 스킬로 만들 만한 반복 요청이 없어요.");
    } catch (e) {
      if (skillPrefs.current() === owner) notice(e.message.startsWith("Unexpected") ? "AI 답을 읽지 못했어요. 다시 해 주세요." : e.message);
    } finally {
      clearTimeout(slow);
      owner.signal.removeEventListener("abort", clearWait);
      if (analysisOwner === owner) analysisOwner = null;
      if (skillPrefs.current() === owner) render(false);
    }
  }
  const similarity = createSkillSimilarity({ notify: () => { if (!state.token || state.loading) return; if (state.view === "todo") render(false); else updateCounts(); } });
  function dismissedPairs() {
    const dismissed = homePreference(SIMILAR_KEY, []);
    return Array.isArray(dismissed) ? dismissed : [];
  }
  const similarPairs = () => homeOwner() ? similarity.read(state.data.skills, dismissedPairs()) : [];
  let comparisonDialog;
  function closeCatalogComparison() { if (comparisonDialog?.open) comparisonDialog.close(); comparisonDialog = null; }
  function compareCatalog() {
    closeCatalogComparison();
    if (!homeOwner()) return;
    comparisonDialog = openCatalogComparison({ el, button, request: appApi.request, scope: { ...state.scope },
      dismissed: dismissedPairs, detail: similarDetail });
  }
  async function setSkillStatus(sk, status) {
    const path = `/v1/skills/${encodeURIComponent(sk.id)}`;
    const cur = await appApi.request(`${path}?${appApi.query()}`);
    await appApi.request(`${path}/availability`, { method: "POST", body: JSON.stringify({ scope: state.scope, expected_revision: cur.revision, status, compatibility: cur.skill_compatibility || {} }) });
  }
  // 14 일괄 작업 확인: show the exact targets before moving them.
  function confirmBatch(list, onOk) {
    const dlg = el("dialog", "crew-dialog");
    const form = el("form");
    form.method = "dialog";
    const head = el("div", "dialog-head");
    const t = el("div", "");
    t.append(el("h2", "", `스킬 ${list.length}개를 휴지통으로 옮길까요?`), el("p", "", "이 스킬을 쓰던 에이전트는 더 이상 읽지 못해요. 스킬 › 필터 › 휴지통에서 언제든 되돌릴 수 있어요."));
    head.append(t);
    const body = el("div", "dialog-body");
    const ul = el("ul", "batch-list");
    const used = (sk) => {
      const u = state.data.skillUse?.get(sk.id), n = shownAgents().filter(([k]) => skillViews.allowed(sk, k)).length;
      return u ? `60일 동안 ${u.count}번 · ${n}곳에서 읽음` : state.data.skillUse ? `사용 기록 없음 · ${n}곳에서 읽음` : `${n}곳에서 읽음`;
    };
    for (const sk of list) {
      const li = el("li", "");
      li.append(el("code", "", sk.name), el("small", "dim", used(sk)));
      ul.append(li);
    }
    body.append(ul);
    const foot = el("div", "dialog-foot");
    const cancel = button("취소", "ghost");
    cancel.type = "submit";
    cancel.value = "cancel";
    const ok = button(`${list.length}개 옮기기`, "primary");
    ok.type = "submit";
    ok.value = "ok";
    foot.append(cancel, ok);
    form.append(head, body, foot);
    form.addEventListener("submit", (e) => { if (e.submitter?.value === "ok") onOk(); });
    dlg.append(form);
    dlg.addEventListener("close", () => dlg.remove());
    document.body.append(dlg);
    dlg.showModal();
  }
  // 휴지통 comes from the server (GET /v1/skills/trash) so every device sees it; an older server without that
  // list falls back to what this app remembers moving there.
  const TRASH_KEY = "arkism.skillTrash";
  function loadTrash() {
    return collectionPaging.read("skillTrash", true).catch(() => {
      const previous = collectionPaging.snapshot("skillTrash");
      return previous.ready ? previous.items : null;
    });
  }
  // The server's answer is the whole truth (it leaves out erased and unreadable skills); this device's own
  // records only stand in for a server without the list.
  function trashed() { return state.data.skillTrash ?? readKey(TRASH_KEY, []); }
  async function trashSkills(list) {
    const moved = [];
    let failed = "";
    for (const sk of list) {
      try {
        await setSkillStatus(sk, "deprecated");
        writeKey(TRASH_KEY, [...readKey(TRASH_KEY, []).filter((x) => x.id !== sk.id), { id: sk.id, name: sk.name, description: sk.description || "", status: "deprecated", skill_compatibility: sk.skill_compatibility || {}, updated_at: new Date().toISOString() }]);
        moved.push(sk);
      } catch (e) { failed = `${sk.name}를 옮기지 못했어요 (${e.message}).`; }
    }
    state.data.skills = await collectionPaging.read("skills", true).catch(() => state.data.skills);
    state.data.skillTrash = await loadTrash();
    await catalogQuery.refreshVisible();
    if (!moved.length) notice(failed);
    else notice(failed ? `스킬 ${moved.length}개를 휴지통으로 옮겼어요 · ${failed}` : `스킬 ${moved.length}개를 휴지통으로 옮겼어요. 스킬 › 필터 › 휴지통에도 있어요.`, ["되돌리기", () => void skillViews.restoreSkills(moved)]);
    render(false);
    if (moved.some((sk) => state.selected === `skill:${sk.id}`)) closeDetail(); // its detail still said that agents get it
  }
  const AGENT_TARGETS = [["claude_code", "Claude Code", "img:claude.svg"], ["codex", "Codex", "sym:a-codex"], ["gemini", "Gemini CLI", "sym:a-gemini"], ["zcode", "ZCode", "sym:a-zcode"]];
  // 새 스킬 제안 (Figma 210:17783): 이런 요청 · 스킬 이름 · 초안 · 어디에 넣을까요.
  function suggestDetail(body, s) {
    const owner = homeOwner();
    const dismiss = () => {
      const st = JSON.parse(owner.read(SUGGEST_KEY) || "{}");
      owner.write(SUGGEST_KEY, JSON.stringify({ ...st, dismissed: [...new Set([...(Array.isArray(st.dismissed) ? st.dismissed : []), s.name])] }));
    };
    const head = el("div", "home-sum-head");
    head.append(raw(el("h2", "", s.title || s.name)), raw(el("p", "meta", s.why || "")));
    body.append(head);
    if (s.examples?.length) {
      const sec = section("이런 요청이 있었어요");
      const q = el("div", "home-quote");
      s.examples.slice(0, 3).forEach((x) => q.append(raw(el("p", "", `“${x}”`))));
      sec.append(q);
      body.append(sec);
    }
    const name = el("input", "home-input");
    name.value = s.name;
    name.setAttribute("aria-label", "스킬 이름");
    const nf = section("스킬 이름");
    nf.append(name, el("p", "home-hint", "영문 소문자·숫자·하이픈만 써요"));
    const md = el("textarea", "");
    md.rows = 12;
    md.value = s.skill_md;
    md.setAttribute("aria-label", "초안 · SKILL.md");
    const mf = section("초안");
    const box = el("div", "home-md");
    box.append(el("span", "", "SKILL.md"), md);
    mf.append(box);
    const where = section("어디에 넣을까요");
    const picked = new Set(["claude_code", "codex", "gemini"]);
    const row = el("div", "home-targets");
    const count = el("small", "");
    const paint = () => { count.textContent = `쓰는 에이전트 ${picked.size}곳`; };
    for (const [k, n, spec] of AGENT_TARGETS) {
      const b = el("button", `home-target${picked.has(k) ? " on" : ""}`);
      b.type = "button";
      b.title = n;
      b.setAttribute("aria-pressed", String(picked.has(k)));
      b.append(agentLogo(spec, n));
      b.addEventListener("click", () => { picked.has(k) ? picked.delete(k) : picked.add(k); b.classList.toggle("on", picked.has(k)); b.setAttribute("aria-pressed", String(picked.has(k))); row.dataset.syncDirty = "true"; paint(); });
      row.append(b);
    }
    paint();
    row.append(count);
    where.append(row);
    const foot = el("div", "actions");
    const make = button("스킬 만들기", "primary", null, async () => {
      if (!owner || owner !== homeOwner()) return;
      if (!/^[a-z0-9][a-z0-9-]{0,63}$/.test(name.value.trim())) { notice("스킬 이름은 영문 소문자·숫자·하이픈만 써요."); return; }
      make.disabled = true;
      try {
        if (!await verifyHomeOwner(owner)) return;
        const a = await crew.assist("install_skill", JSON.stringify({ name: name.value.trim(), content: md.value, agents: [...picked] }), {signal: owner.signal});
        if (skillPrefs.current() !== owner) return;
        if (a.status !== "done") throw new Error(crew.assistError(a));
        const paths = JSON.parse(a.output || "[]");
        dismiss();
        notice(`만들었어요: ${paths.join(", ")}. 에이전트는 다음 대화부터 읽어요.`);
        render(false);
        renderDetail();
      } catch (e) { if (skillPrefs.current() === owner) notice(e.message); } finally { make.disabled = false; }
    });
    const no = button("스킬이 아니에요", "ghost", null, () => {
      if (!owner || owner !== homeOwner()) return;
      dismiss();
      state.selected = null;
      render();
    });
    foot.append(no, make);
    body.append(nf, mf, where, foot);
  }
  // 비슷한 스킬 비교 (Figma 198:2178): 두 카드 · 남길 이름 · AI 안내 · 합치면 이렇게 돼요.
  function similarDetail(body, p, afterDismiss) {
    const owner = homeOwner();
    const head = el("div", "home-sum-head");
    head.append(el("h2", "", similarEvidence(p)), el("p", "meta", "미리 보기는 본문 초안만 만듭니다. 보조 파일과 에이전트 연결은 그대로 유지됩니다."));
    for (const [label,key] of [["SKILL.md ·","content_hash"],["보조 파일 비교 ·","skill_bundle_sha256"]]) {
      const row = el("p","meta");
      row.append(el("span","",label)," SHA-256 · ",el("strong","",fingerprintComparison(p.a[key],p.b[key])));
      if (key === "skill_bundle_sha256") {
        const source = singleBundleSource(p.a, p.b);
        if (source) row.append(" · ", el("span", "", "파일 지문이 있는 스킬"), " ", raw(el("code", "", source.id)));
      }
      head.append(row);
    }
    const useOfSkill = (sk) => state.data.skillUse?.get(sk.id)?.count || 0;
    const most = Math.max(1, useOfSkill(p.a), useOfSkill(p.b));
    let keep = useOfSkill(p.b) > useOfSkill(p.a) ? p.b : p.a;
    const where = (sk) => shownAgents().filter(([k]) => skillViews.allowed(sk, k)).length;
    const useText = (sk) => (!state.data.skillUse?.get(sk.id) ? "사용 기록 없음" : useOfSkill(sk) ? `${useOfSkill(sk)}번 사용` : "최근 60일 안 씀");
    const cards = el("div", "home-compare");
    for (const sk of [p.a, p.b]) {
      const c = el("div", "");
      const use = el("div", "home-use");
      const bar = el("i", ""), fill = el("b", "");
      fill.style.width = `${(useOfSkill(sk) / most) * 100}%`;
      bar.append(fill);
      use.append(el("span", "", useText(sk)), bar);
      c.append(raw(el("code", "", sk.name)), use, raw(el("p", "", sk.description || "")));
      cards.append(c);
    }
    const drafts = new Map();
    const pick = section("남길 이름");
    const options = el("div", "home-pair");
    const draw = () => options.replaceChildren(...[p.a, p.b].map((sk) => {
      const o = el("button", `home-option${keep === sk ? " on" : ""}`);
      o.type = "button";
      o.setAttribute("aria-pressed", String(keep === sk));
      o.append(el("i", ""), raw(el("code", "", sk.name)), el("small", "", `${useText(sk)} · 에이전트 ${where(sk)}곳`));
      if (p.a.name === p.b.name) o.append(raw(el("small", "", sk.id)));
      o.addEventListener("click", () => {
        if (preview.disabled || keep === sk) return;
        drafts.set(keep, Array.from(out.children));
        keep = sk;
        draw();
        out.replaceChildren(...(drafts.get(keep) || []));
      });
      return o;
    }));
    pick.append(options);
    const ai = el("div", "home-card");
    ai.append(el("span", "", "AI가 두 SKILL.md를 하나로 써 줘요"), el("small", "", "합치기 전에 결과를 보고 고칠 수 있어요"));
    draw();
    const out = el("div", "section");
    const foot = el("div", "actions");
    const preview = button("합쳐서 미리 보기", "primary", null, async () => {
      if (!owner || owner !== homeOwner()) return;
      const previous = Array.from(out.children).filter(node => node.tagName !== "P");
      preview.disabled = true;
      out.dataset.syncDirty = "true"; // the refresh of the lists leaves this page alone while the draft is written and while it is here
      out.replaceChildren(el("p", "meta", "AI가 두 SKILL.md를 하나로 쓰는 중이에요…"));
      try {
        const drop = keep === p.a ? p.b : p.a;
        const refs = [keep, drop].map(sk => ({skill_id: sk.id, version_id: sk.version_id, content_hash: sk.content_hash}));
        const a = await crew.assist("merge_skills", JSON.stringify(refs), { purpose: "skill", signal: owner.signal });
        if (skillPrefs.current() !== owner) return;
        if (a.status !== "done") throw new Error(crew.assistError(a));
        const ta = el("textarea", "");
        ta.rows = 12;
        ta.value = a.output.trim();
        const md = el("div", "home-md");
        md.append(el("span", "", `합친 SKILL.md · 원본 저장소에 붙여 넣어 주세요`), ta);
        const row = el("div", "actions");
        row.append(imageViews.copyButton(() => ta.value));
        out.replaceChildren(md, row);
      } catch (e) { if (skillPrefs.current() === owner) out.replaceChildren(...previous, el("p", "warn-text", globalThis.ArkismFailure.words(e))); } finally { preview.disabled = false; }
    });
    const no = button("다른 스킬이에요", "ghost", null, () => {
      if (!owner || owner !== homeOwner()) return;
      owner.write(SIMILAR_KEY, JSON.stringify([...new Set([...dismissedPairs(), p.key])]));
      if (afterDismiss) return afterDismiss();
      state.selected = null; render();
    });
    foot.append(no, preview);
    const sources = el("div", "section");
    for (const sk of [p.a, p.b]) {
      const approved = skillSelectionView({state, el, request: appApi.request, query: appApi.query}, sk.id, sk.version_id);
      approved.querySelector("summary").append(" · ", raw(el("code", "", sk.id)));
      sources.append(approved);
    }
    body.append(head, cards, sources, pick, ai, foot, out);
  }

  // 기억 정리 제안: the nightly job pairs memories that say the same thing, or where a
  // newer one contradicts an older one. A proposal holds ids only, so the texts come from the
  // active list; a pair whose memory is gone or changed is hidden (deciding it would go stale).
  function loadMaintenance() {
    return appApi.request(`/v1/maintenance_proposals?${appApi.query({ status: "open" })}`).then((r) => r.items || [], () => []);
  }
  const loadPairs = () => readPairs(appApi.request, appApi.query);
  const knownRecords = () => new Map([...memoryPaging.maintenanceRecords.values(), ...state.data.memories].map((m) => [m.id, m]));
  function maintenanceShown() {
    const byId = knownRecords();
    return (state.data.maintenance || []).flatMap((p) => {
      const m = p.maintenance || {};
      if (!m.keep || !m.retire) return [];
      const keep = byId.get(m.keep.id), retire = byId.get(m.retire.id);
      if (!keep || !retire || keep.revision !== m.keep.revision || retire.revision !== m.retire.revision) return [];
      return [{ p, keep, retire, type: m.type, reason: m.reason }];
    });
  }
  // The other proposals: one memory in doubt, still at the revision it was read at, and changes an agent asks for.
  function changesShown() {
    const byId = knownRecords();
    return (state.data.maintenance || []).flatMap((p) => {
      const m = p.maintenance || {}, memory = m.memory && byId.get(m.memory.id);
      if (m.change) return CHANGES[m.change.action] ? [{ p, change: m.change }] : [];
      return memory && (m.memory.revision == null || memory.revision === m.memory.revision) ? [{ p, memory, type: m.type, reason: m.reason, evidence: m.evidence }] : [];
    });
  }
  // false when it did not go through, so its card stays
  async function decideTidy(t, decision, done, fields = {}) {
    let refused = false;
    const ran = await memoryList.reviewOnce(t.p.id, async () => {
      try {
        const why = [fields.reason_code && window.ArkismDeleteReason.label(fields.reason_code), fields.reason].filter(Boolean).join(": ");
        if (t.p.relations) await appApi.request("/v1/memories/conflicts", { method: "POST", body: JSON.stringify({ scope: state.scope, ...pairChoice(t, decision), reason: why || CONFLICT_REASON }) });
        else await appApi.request(`/v1/maintenance_proposals/${encodeURIComponent(t.p.id)}/decide`, { method: "POST",
          body: JSON.stringify({ scope: state.scope, expected_revision: t.p.revision, decision, ...fields }) });
      } catch (e) { // invalid_request: an older server without this decision (forget_both)
        if (e.message !== "invalid_request") throw e;
        refused = true;
        notice("서버가 아직 이 선택을 몰라요. 서버를 최신 판으로 올린 뒤 다시 해 주세요.");
        return;
      }
      notice(done);
      await memoryList.reloadMemories();
    });
    return ran && !refused;
  }

  // How risky the AI found a new memory (ADR-0022), as its card says it.
  const RISK = { high: "주의", medium: "보통", low: "낮음" };
  const riskLabel = (c) => RISK[c.classification?.risk] ? `위험도 ${RISK[c.classification.risk]}` : "";

  // 업데이트 가능: 서버 pulls each skill repository forward (git pull --ff-only), never merging.
  async function updateSkills(updates) {
    const repos = [...new Set(updates.map((u) => u.repo))];
    if (!await ask(`스킬 ${updates.length}개를 새 버전으로 받을까요?\n\n${repos.join("\n")}\n\n저장소를 앞으로만 당겨요(병합하지 않아요).`)) return;
    try {
      for (const repo of repos) {
        const r = await appApi.request("/v1/agent_tools/requests", { method: "POST", body: JSON.stringify({ scope: state.scope, agent: "shared", kind: "skill_update", name: repo, enabled: true }) });
        state.data.tools.requests = r.agent_tools?.requests || state.data.tools.requests;
      }
      notice("업데이트를 요청했어요. 1분 안에 받아져요.");
      toolViews.pollTools();
    } catch (e) { notice(`요청하지 못했어요 (${globalThis.ArkismFailure.words(e)}).`); }
  }
  // 먼저 확인 holds three rows; 기억 처리 멈춤 is a fourth row on top while it lasts (Figma 523:35767).
  // The Home row for lists that failed while the memories loaded; each failed list is named once (#186).
  const LIST_FAILED = { candidates: "새 기억 확인 목록을 불러오지 못했어요", conflicted: "서로 다른 기억 목록을 불러오지 못했어요", notes: "AI 정리 목록을 불러오지 못했어요", skills: "스킬 목록을 불러오지 못했어요",
    crew: "FLOW 목록을 불러오지 못했어요", prompts: "프롬프트 목록을 불러오지 못했어요", designSystems: "디자인 시스템 목록을 불러오지 못했어요" };
  // A paged server list as a count (#465): its server total while more pages wait, "N+" without one, "—" when the list failed.
  function listCount(name, total) {
    const more = !!collectionPaging.snapshot(name).cursor;
    let rows = name === "conflicted" ? [...state.data.conflicted, ...state.data.pairs] : state.data[name];
    if (name === "candidates") ({ rows, total } = inbox.undecided(rows, total));
    return serverCount(state.listErrors[name] || state.loadError ? null : rows, { more, total: more ? total : null });
  }
  // Memories to look at again: the server's idle total, else the loaded rows ("N+" while more pages wait); "…" until use counts load, "—" when they failed.
  const idleCount = () => serverCount(state.usageFailed || state.loadError ? null : state.usageDone ? state.data.memories.filter(idle) : undefined,
    { more: memoryPaging.partialMemories(), total: state.memoryTotals?.idle });
  function failedListsItem() {
    const failed = Object.keys(state.listErrors).filter((name) => !({ crew: menuOff("agent"), prompts: menuOff("gallery"), designSystems: menuOff("gallery") })[name]); // a list of a hidden menu is not a to-do
    if (digests.notesFailed()) failed.push("notes");
    if (!failed.length) return null;
    return { id: "lists", n: failed.length, icon: "warning-circle", label: "불러오지 못한 목록", warn: true,
      title: failed.length === 1 ? LIST_FAILED[failed[0]] : `목록 ${failed.length}개를 불러오지 못했어요`, sub: state.listErrors[failed[0]]?.text || "연결을 확인하고 다시 시도해 주세요.",
      action: "다시 불러오기", run: () => { const done = loadAll(); digests.refresh(); return done; }, preview: failed.map((name) => LIST_FAILED[name]) };
  }
  // A menu taken off the rail (FLOW, GALLERY) leaves no rows, counts or links on the other pages.
  const menuOff = (key) => !!document.querySelector(`.nav-item[data-menu="${key}"]`)?.hidden;
  // What a person has to decide comes first; the rest can wait and sits under 천천히 봐도 되는 것.
  const LATER = new Set(["suggest", "updates", "similar", "unused", "idle", "fresh"]);
  const INBOX = new Set(["review", "conflicted", "maintenance", "changes", "notes"]); // drawn as cards (modules/reviewInbox.mjs), not as rows
  const reviewNow = (items) => items.filter((t) => !LATER.has(t.id) && t.id !== "blocked"); // blocked: see todoItems
  function reviewTotal() {
    if (state.loading || state.loadError) return "";
    const now = reviewNow(todoItems()), sum = todoTotal(now);
    return sum ? `${sum}${now.some((t) => t.n === null) ? "+" : ""}` : "";
  }
  function todoItems() {
    const d = state.data;
    if (state.loadError) return []; // nothing loaded: Home shows the error instead of zeros and a false stall (#187)
    const blocked = [];
    for (const sk of d.skills) {
      for (const [k] of presentAgents()) {
        if (sk.skill_compatibility?.[k] === "unsupported") blocked.push([sk, k]);
      }
    }
    const idleList = d.memories.filter(idle);
    const fresh = d.memories.filter((m) => Date.now() - new Date(m.created_at).getTime() < 3 * DAY);
    const sug = suggestions();
    const pairs = similarPairs();
    const unusedSkills = d.skills.filter((sk) => sk.status !== "deprecated" && d.skillUse?.get(sk.id)?.count === 0); // it ran before; without any record we cannot say
    const flaky = flakySkills(d), fk = flaky[0], fkUse = fk && d.skillUse.get(fk.id);
    const first = sug.items[0], pair = pairs[0];
    const updates = d.tools?.skill_updates || [];
    const ver = (v) => (/^\d/.test(v || "") ? `v${v}` : v || "");
    // the server total while more pages wait, not the first page (#188); "N+" while that total is unknown (#465)
    const review = listCount("candidates", state.candidateTotal), conflicted = listCount("conflicted");
    const idleN = idleCount();
    const items = [
      { id: "updates", n: updates.length, icon: "arrows-clockwise", label: "업데이트 가능", title: updates.slice(0, 2).map((u) => `${u.name} ${ver(u.to)}`).join(" · "),
        sub: "원본 저장소에 새 버전이 있어요", action: "업데이트", run: () => updateSkills(updates), list: updates,
        preview: updates.map((u) => `${u.name} ${ver(u.from)} → ${ver(u.to)}`) },
      { id: "maintenance", n: maintenanceShown().length, label: "정리 제안" },
      { id: "suggest", n: sug.items.length, icon: "lightbulb", label: "새 스킬 제안", title: first ? `새 스킬 만들기: ${first.title || first.name}` : "", sub: first?.why || "",
        action: "초안 보기", detail: (body) => suggestDetail(body, first), preview: sug.items.map((x) => x.title || x.name) },
      { id: "similar", n: pairs.length, icon: "git-branch", label: "비슷한 스킬", title: pair ? `${pair.a.name} ↔ ${pair.b.name}` : "",
        sub: pair ? similarEvidence(pair) : "", action: "비교하기", detail: (body, i) => similarDetail(body, pairs[i] || pair), preview: pairs.map((x) => `${x.a.name} ↔ ${x.b.name}`) },
      { id: "unused", n: unusedSkills.length, icon: "clock-counter-clockwise", label: "안 쓰는 스킬", title: `60일 동안 안 쓴 스킬 ${unusedSkills.length}개`,
        sub: "휴지통으로 옮기면 에이전트가 더 읽지 않아요", action: "휴지통으로", run: () => confirmBatch(unusedSkills, () => trashSkills(unusedSkills)), preview: unusedSkills.slice(0, 5).map((sk) => sk.name) },
      { id: "flaky", n: flaky.length, icon: "warning-circle", label: "자주 실패하는 스킬", title: fk ? `${fk.name} · ${ranKnown(fkUse)}번 중 ${fkUse.failures}번 실패` : "",
        sub: "스킬 내용이나 설정을 확인하세요", warn: true, action: "보기", go: ["skills", "all"], preview: flaky.slice(0, 5).map((sk) => sk.name) },
      { id: "review", ...review, label: "새 기억 확인", warn: inbox.undecided(d.candidates).rows.some((c) => (c.tags || []).includes("review:instruction_like")) },
      { id: "conflicted", ...conflicted, label: "서로 다른 기억", warn: true },
      { id: "changes", n: changesShown().length, label: "변경 제안" },
      { id: "notes", n: digests.noteItems().length, label: "AI 정리" },
      { id: "blocked", n: blocked.length, icon: "plug", label: "빠진 에이전트", title: blocked.length ? `${blocked[0][0].name}를 ${agentName(blocked[0][1])}에서 못 써요` : "",
        sub: "", action: blocked.length ? `${agentName(blocked[0][1])}에 추가` : "",
        run: () => { skillViews.stage(blocked[0][0].id, blocked[0][1], "allow"); go("skills", "missing"); }, go: ["skills", "missing"],
        agent: blocked.length ? [AGENTS.find(([k]) => k === blocked[0][1])?.[2] || "sym:i-plug", agentName(blocked[0][1])] : null,
        preview: blocked.slice(0, 5).map(([sk, k]) => `${sk.name}가 ${agentName(k)}에 없음`) },
      { id: "idle", ...idleN, icon: "clock-counter-clockwise", label: "다시 볼 기억", title: idleN.state === "partial" ? `검토할 기억 ${idleN.min}개 이상` : `검토할 기억 ${idleN.text}개`,
        sub: "재검토 예정일이 지났거나 최근에 잘 안 불리거나 답에 잘 안 보여요. 직접 확인해 주세요", action: "보기", go: ["memories", "idle"], preview: idleList.slice(0, 5).map((m) => m.text) },
      { id: "fresh", n: fresh.length, icon: "sparkle", label: "새로 저장한 기억", title: `최근 3일 저장한 기억 ${fresh.length}개`, sub: "맞는 내용인지 훑어보세요",
        action: "훑어보기", go: ["memories", "active"], preview: fresh.slice(0, 5).map((m) => m.text) }
    ];
    // "blocked" stays off Home: a skill left out of an agent may be on purpose, and Tools › 일부 에이전트에서 꺼짐 lists it (owner request)
    const ORDER = ["connect", "lists", "extractor", "stalled", "flaky", "review", "conflicted", "maintenance", "changes", "notes", "suggest", "updates", "similar", "unused", "idle", "fresh", "blocked"];
    // a broken extractor is the reason processing stalled: its card says how to fix it, so the stall row waits.
    // On a fresh install the 시작하기 checklist carries the same card.
    const extractor = homeStart.issueItem();
    const stalled = extractor ? null : homeChecks.stalledItem(state.connection.generation);
    if (stalled) items.push(stalled);
    if (extractor && !homeStart.fresh()) items.push(extractor);
    const lists = failedListsItem();
    if (lists) items.push(lists);
    if (d.connects?.length) items.push(window.ArkismConnectRequests.todo(d.connects, () => { state.settingsTab = "connect"; go("settings"); }));
    const drafts = skillViews.draftsTodo();
    if (drafts) items.push(drafts);
    // a count still loading or partial keeps its row; a failed one is not a to-do (불러오지 못한 목록 names a failed list, #186)
    return items.filter((t) => t.state !== "failed" && (t.n === null || t.n > 0)).sort((a, b) => ORDER.indexOf(a.id) - ORDER.indexOf(b.id));
  }
  function updateCounts() {
    const d = state.data;
    const todo = todoItems().filter((t) => t.n !== 0); // a row whose count is still unknown (null) counts too
    const c = $("#count-todo");
    c.textContent = state.loading ? "" : String(todo.length);
    c.className = todo.some((t) => t.warn) ? "warn" : "";
    $("#count-memories").textContent = state.loading ? "" : memoryPaging.memoryCount();
    $("#count-skills").textContent = state.loading ? "" : listCount("skills", state.skillTotal).text;
    const promptsOf = (kind) => d.prompts.filter((p) => p.image_prompt.kind === kind).length;
    const prompts = state.listErrors.prompts || state.loadError ? null : d.prompts; // a failed read is "—", not 0 (#465)
    $("#count-image").textContent = state.loading ? "" : serverCount(prompts && promptsOf("image")).text;
    $("#count-slide").textContent = state.loading ? "" : serverCount(prompts && promptsOf("slide")).text;
    $("#count-design").textContent = state.loading ? "" : serverCount(state.listErrors.designSystems || state.loadError ? null : d.designSystems || []).text;
    $("#count-crew").textContent = state.loading ? "" : serverCount(state.listErrors.crew || state.loadError ? null : crew.count()).text;
    const t = d.tools;
    const toolCount = $("#count-tools");
    toolCount.textContent = state.loading || !t ? "" : String(t.servers.length + t.plugins.length);
    toolCount.className = t && (t.servers.some((x) => x.note) || toolViews.pendingTool(t)) ? "warn" : "";
    syncExtraAgents();
    shell?.sync();
  }
  // Every screen redraw is timed (설정 → 고급 → 속도 기록); size is how many rows or cards it drew.
  function render(resetDetail = true) {
    if (!state.token) return; // signed out: a late answer draws nothing and asks for nothing more
    const t0 = performance.now(), restoreFocus = retainListFocus(document);
    try { renderNow(resetDetail); restoreFocus(); } finally { window.ArkismPerf?.note(`render.${state.view}`, performance.now() - t0, $("#table").childElementCount); }
  }
  function renderNow(resetDetail) {
    appConnection.serverBanner.viewChanged();
    virtualList.clear();
    if (state.view !== "todo") { state.start = 0; inbox.over(); } // 시작 2·3단계 and the 되돌리기 of 버리기 live on 홈 only
    if (state.view !== "memories" || state.memTab !== "originals") originals.reset();
    if (state.view !== "knowledge") knowledge.leave();
    if (state.view !== "memories" || state.memTab !== "past") memoryTime.reset();
    if (state.view !== "memories" || state.memTab !== "reflections") reflections.reset();
    if (state.view !== "memories" || state.memTab !== "traits") traits.reset();
    if (state.view !== "memories" || state.memTab !== "relations") relations.reset();
    if (state.view !== "memories" || state.memTab !== "digests") digests.reset();
    for (const [tab, panel] of Object.entries(insight)) if (state.view !== "memories" || state.memTab !== tab) panel.reset();
    updateCounts();
    renderStatusCard();
    const v = views[state.view];
    $("#title").textContent = typeof v.title === "function" ? v.title() : v.title;
    $("#title").classList.toggle("sr-only", !["tools", "settings"].includes(state.view) && $("#title").textContent === $("#area-tabs").dataset.active); // the tab already names it; screen readers keep the heading
    $("#title-count").textContent = typeof v.count === "function" && !state.loading && !$("#title").classList.contains("sr-only") ? v.count() : ""; // a hidden title takes its count along; the tab badge shows it
    const bare = !state.loading && (typeof v.bare === "function" ? v.bare() : !!v.bare); // the rail and tabs already name the screen
    $(".main > .page-head").classList.toggle("bare", bare);
    $(".main > .page-head").style.display = bare ? "none" : ""; // shown again below if the screen puts buttons in it
    $(".main > .page-head .page-back")?.remove(); // a screen that has a ← link draws it again
    $(".page-head .head-back")?.remove(); $(".page-head .head-aside")?.remove(); // TOOLS screens add them again via headExtras()
    $("#app").classList.toggle("v4-connect", ["tools", "reviews"].includes(state.view));
    const table = $("#table");
    if (state.loading) {
      ["#controls", "#chips", "#stats"].forEach((s) => $(s).replaceChildren());
      table.replaceChildren(...Array.from({ length: 6 }, () => el("div", "skeleton")));
      $("#detail").replaceChildren();
      return;
    }
    if (state.view === "skills" && !state.versionsDone) void loadVersions(state.connection.generation);
    const keepView = globalThis.ArkismKeep.view(table, table); // scroll, open sections and the field being typed in
    const page = pages.views[state.view] || crew.pages[state.view];
    $("#app").classList.toggle("wide", (!!page && !page.keepDetail) || popupDetail() || plainList()); // TOOLS lists take the full width; an item opens in a popup
    if (!popupDetail()) itemPop?.dialog.close();
    $("#app").classList.toggle("keep-detail", state.view === "todo" || !!state.skillPage || (!!page && !!page.keepDetail)); // narrow windows: this detail (and the side column of 홈) sits under the list, not in a drawer
    $("#app").classList.toggle("memory-mode", state.view === "memories");
    $("#app").classList.toggle("knowledge-mode", state.view === "knowledge" || (state.view === "memories" && state.memTab === "documents"));
    $("#app").classList.toggle("skills-mode", state.view === "skills");
    $("#app").classList.toggle("gallery-mode", ["images", "design", "tokens"].includes(state.view));
    $("#app").classList.toggle("home-mode", state.view === "todo");
    table.className = { todo: "todo-wrap", images: "card-grid", crew: "card-grid crew-grid", settings: "page-wrap", design: "page-wrap", tokens: "page-wrap" }[state.view] || "table";
    renderHeadActions();
    // a bare screen drops its title row, but keeps the row while it carries buttons (팀 › 회의 보기, 사용량 › 새로고침)
    $(".main > .page-head").style.display = bare && !$("#head-actions").childElementCount ? "none" : "";
    skillViews.renderChangeBar();
    if (page) {
      ["#chips", "#stats", "#controls"].forEach((q) => $(q).replaceChildren()); // a page that wants controls draws them in render()
      page.render();
      keepView();
      return;
    }
    if (state.view === "todo") { renderTodo(); appendLoadedNote(table); }
    if (state.view === "memories") memoryList.renderMemories();
    if (state.view === "skills") skillViews.renderSkills();
    if (state.view === "images") imageViews.renderImages();
    if (state.view === "crew") crew.render();
    if (state.view === "design") designViews.renderLibrary();
    if (state.view === "tools") toolViews.renderTools();
    if (state.view === "reviews") reviews.render();
    // a list that failed at load says so instead of its empty state, until a refresh brings it back (#465)
    const failedList = { images: "prompts", crew: "crew", design: "designSystems" }[state.view];
    if (failedList && state.listErrors[failedList]) {
      const c = callout(LIST_FAILED[failedList], state.listErrors[failedList].text || "연결을 확인하고 다시 시도해 주세요.");
      c.append(button("다시 시도", "small", null, () => void loadAll()));
      table.replaceChildren(c);
    }
    keepView();
    if (resetDetail || !state.selected) renderDetail();
  }
  function appendLoadedNote(table) {
    if (similarity.busy) table.append(el("p", "meta memory-page-note", "비슷한 스킬을 확인하고 있어요."));
  }
  // Title line extras (Figma v4): a "← back" link above the title, the count after it, buttons at the right of the title row.
  function headExtras({ count = "", back = null, aside = [] } = {}) {
    $("#title-count").textContent = $("#title").classList.contains("sr-only") ? "" : count; // same rule as render(): a hidden title takes its count along (#183)
    const head = $(".page-head");
    head.querySelector(".head-back")?.remove();
    head.querySelector(".head-aside")?.remove();
    if (back) {
      const b = el("button", "head-back", `← ${back[0]}`); b.type = "button"; b.addEventListener("click", back[1]);
      head.prepend(b);
    }
    if (aside.length) { const a = el("div", "head-aside"); a.append(...aside); head.append(a); }
  }
  function renderHeadActions() {
    const box = $("#head-actions");
    const refresh = button("새로고침", "", "arrows-clockwise", loadAll);
    const pageView = pages.views[state.view] || crew.pages[state.view];
    if (pageView?.headInTitle) { // Figma v4 (198:2350 · 325:37545): the buttons sit at the right of the title row, not in the tab bar
      box.replaceChildren();
      headExtras({ count: $("#title-count").textContent, aside: pageView.head() });
    } else if (pageView) {
      box.replaceChildren(...pageView.head());
    } else if (state.view === "crew") {
      box.replaceChildren(...crew.head());
    } else if (state.view === "memories" && ["past", "reflections", "traits", "relations", "idle", "digests", "removed", "archived", ...Object.keys(insight)].includes(state.memTab)) {
      box.replaceChildren();
    } else if (state.view === "memories" && state.memTab === "originals") {
      box.replaceChildren(button("다시 불러오기", "", "arrows-clockwise", originals.reload));
    } else if (state.view === "memories" && state.memTab === "documents") {
      box.replaceChildren(button("글·파일 가져오기", "primary", null, knowledge.openAdd));
    } else if (state.view === "memories") {
      box.replaceChildren(); // 기억 추가 sits in the list toolbar
    } else if (state.view === "todo") {
      box.replaceChildren(); // Home refreshes on focus and every 10s (visibleSync); 새 스킬 제안 받기 is in 설치
    } else if (state.view === "images") {
      box.replaceChildren(state.promptRun ? button("이 프롬프트로 만들기", "primary", null, (e) => imageViews.runPrompt(e.currentTarget)) : button("프롬프트 추가", "primary", null, () => imageViews.openPromptEditor(null)));
    } else if (state.view === "design") {
      box.replaceChildren(button("Arkism 토큰", "ghost", null, () => go("tokens")), button("디자인 시스템 추가", "primary", null, () => designViews.openSystemEditor(null)));
    } else if (state.view === "tools" || state.view === "skills") {
      box.replaceChildren(); // 설치 sits in the list's own toolbar (barActions)
    } else if (state.view === "reviews") {
      box.replaceChildren(...reviews.head());
    } else box.replaceChildren(refresh);
  }
  // The end of the 스킬 · 플러그인 · MCP toolbar: 설치, the one way in to every install flow. Lists reload by themselves (visibleSync).
  const barActions = () => [button("설치", "primary", "plus", openInstall)];
  // 설치: every way the app can add a skill, an MCP server or a plugin; the current tab's kind comes first.
  function openInstall() {
    const groups = [
      ["skills", "스킬", [["GitHub에서 가져오기", "저장소 주소를 넣으면 스킬을 미리 보고 고른 곳에 설치해요.", () => { if (state.view !== "skills") go("skills"); skillViews.openSkillPage({ kind: "install" }); }],
        ["AI에게 새 스킬 제안 받기", "최근 기억에서 반복한 요청을 찾아 스킬 초안을 검토에 올려요.", analyze],
        ["폴더에 직접 넣기", "SKILL.md가 든 폴더를 Arkism이 도는 컴퓨터의 스킬 폴더(예: ~/.claude/skills)에 넣으면 10분 안에 목록에 나와요.", null]]],
      ["mcp", "MCP 서버", [["MCP 서버 추가", "실행할 프로그램이나 https 주소로 추가해요. 자주 쓰는 서버를 골라 채울 수도 있어요.", toolViews.openAddServer]]],
      ["plugin", "플러그인", [["Claude Code에서 설치", "새 플러그인은 Claude Code에서 /plugin 으로 설치해요.", null]]]];
    const first = state.view === "skills" ? "skills" : state.toolTab === "plugin" ? "plugin" : "mcp";
    groups.sort((a, b) => (b[0] === first) - (a[0] === first));
    const pop = window.ArkismCrewPopup({ el, button }).open({ title: "설치", tabs: [{ key: "pick", label: "설치", render: () => {} }], cls: "install-pop" });
    const list = el("div", "install-list");
    for (const [, title, ways] of groups) {
      const sec = el("section", "install-group");
      sec.append(el("h3", "", title));
      for (const [label, text, run] of ways) {
        const row = el(run ? "button" : "div", "install-way");
        if (run) { row.type = "button"; row.addEventListener("click", () => { pop.dialog.close(); run(); }); }
        row.append(el("strong", "", label), el("span", "", text));
        sec.append(row);
      }
      list.append(sec);
    }
    pop.body.replaceChildren(list);
  }
  // tab names the list of the screen that opens; item (검토 only) the record whose card comes first.
  function go(view, tab, item) {
    // Old links keep their destination available inside FLOW instead of opening separate catalogues.
    if (view === "routing") view = "todo";
    if (view === "workers" || view === "teams") view = "crew";
    if (state.view !== view) {
      state.query = "";
      $("#search").value = "";
    }
    state.view = state.arrived = view;
    if (view === "todo") inbox.open(tab, item);
    state.skillPage = null;
    if (view === "usage") usage.leave();
    if (view === "memories" && tab) state.memTab = tab;
    if (view === "skills" && (tab || state.skillTab === "trash")) state.skillTab = tab || "all"; // the menu leads to the skills, not back into the trash
    if (view === "images" && tab) state.imageTab = tab;
    if (view === "images") state.promptRun = null;
    gallery.reset();
    if (view === "crew" && tab) state.crewCat = "all";
    state.kind = "all";
    state.repo = "";
    state.savedFrom = "";
    state.tagsAll = [];
    state.selected = null;
    $("#app").classList.remove("detail-open"); // nothing is picked on the new screen: a narrow window's drawer would cover its list
    notice("");
    $("#table").scrollTop = 0;
    render();
    void syncVisible({ type: "navigation" });
  }
  function segment(tabs, current, onPick) {
    const s = el("div", "segment");
    s.setAttribute("role", "tablist");
    for (const [key, label, n, warn] of tabs) {
      const t = el("button", `tab${key === current ? " active" : ""}`);
      t.type = "button";
      t.setAttribute("role", "tab");
      t.setAttribute("aria-selected", String(key === current));
      t.append(label);
      // n: a number, null while unknown, or a serverCount() result
      const c = n && typeof n === "object" ? n : null;
      if (n !== undefined) t.append(el("output", warn && (c ? c.min : n) ? "warn" : "", c ? c.text : n === null ? "…" : String(n)));
      t.addEventListener("click", () => onPick(key));
      s.append(t);
    }
    return s;
  }
  function stat(label, value, unit, warn) {
    const s = el("div", "stat");
    const strong = el("strong", warn ? "warn" : "", value);
    s.append(el("p", "", label), strong, el("span", "", unit));
    return s;
  }
  function row(id, template, cells, onClick) {
    const r = el("button", `row${state.selected === id ? " selected" : ""}`);
    r.type = "button";
    r.dataset.id = id;
    r.style.gridTemplateColumns = template;
    r.append(...cells);
    r.addEventListener("click", () => { catalogQuery.pin(id); state.selected = id; markSelected(); onClick(); openDetail(); });
    return r;
  }
  function markSelected() {
    document.querySelectorAll(".row[data-id], .cn-row[data-id], .prompt-card[data-id], .ds-card[data-id], .crew-card[data-id], .mem-brief-row[data-id]").forEach((r) => r.classList.toggle("selected", r.dataset.id === state.selected));
  }

  // ---------------------------------------------------------------- 검토
  // Cards to decide first (modules/reviewInbox.mjs), then what can wait as rows. A row with a page of its own (두 스킬 비교, 스킬 초안,
  // 업데이트 목록) opens it in place of the list, with ← 검토 to go back.
  const todoKey = (id) => (id || "").replace(/^todo:/, "").split("#")[0];
  const todoIndex = (id) => Number((id || "").split("#")[1] || 0);
  const todoTotal = (items) => items.reduce((s, t) => s + (t.n ?? t.min ?? 0), 0); // a partial count adds what is known to be there
  function homePage() {
    if (state.start) return { kind: "start" };
    const t = state.selected?.startsWith("todo:") ? todoItems().find((x) => x.id === todoKey(state.selected)) : null;
    return t ? { kind: "item", t } : { kind: "home" };
  }
  function todoTitle() {
    const p = homePage();
    if (p.kind === "start") return home.startTitle();
    if (p.kind === "item") return p.t.id === "similar" ? "비슷한 스킬 비교" : p.t.label;
    return state.loadError ? state.loadError.title : "검토";
  }
  function todoCount() {
    const p = homePage();
    return p.kind === "item" && p.t.n > 1 ? `${p.t.n}개` : "";
  }
  function pickTodo(id) { state.selected = id; render(); openDetail(); }
  function homeBack() { state.selected = null; $("#app").classList.remove("detail-open"); render(); }

  // The parts of the shared frame only 검토 uses: ← 검토 above the title, and which of its three pages is open.
  function homeFrame(page) {
    if (!$("#home-back")) {
      const back = el("button", "home-back", "← 검토");
      back.type = "button"; back.id = "home-back";
      back.addEventListener("click", homeBack);
      $(".main > .page-head").prepend(back);
    }
    const app = $("#app").classList;
    app.toggle("home-sub", page.kind !== "home");
    app.toggle("home-item", page.kind === "item"); // that page alone, the list is behind ← 검토
    app.toggle("home-start", page.kind === "start");
    app.toggle("home-plain", page.kind === "home" && !(state.loadError && !state.loadError.reached)); // the side column holds only the reasons of a lost connection
  }

  function renderTodo() {
    ["#controls", "#chips", "#stats"].forEach((sel) => $(sel).replaceChildren());
    const page = homePage(), wrap = $("#table");
    homeFrame(page);
    if (page.kind === "start") { wrap.replaceChildren(home.startMain()); return; }
    if (page.kind === "item") { wrap.replaceChildren(); return; } // drawn by todoDetail
    state.selected = null; // what was picked is done or gone
    const items = todoItems(), lost = home.lostCard();
    if (lost && !items.length) { wrap.replaceChildren(lost); return; }
    // Before draw(): it takes parts of the cards on screen over into the new ones, which already makes the page shorter.
    const keep = globalThis.ArkismKeep.view(wrap, wrap, $(".main")); // this page scrolls as a whole (.home-mode .main)
    const cards = inbox.draw();
    if (!items.length && !cards) { wrap.replaceChildren(homeEmpty()); return; }
    const now = reviewNow(items), rows = now.filter((t) => !INBOX.has(t.id)), rest = items.filter((t) => LATER.has(t.id)), menus = menuRows();
    const waiting = !cards && now.some((t) => INBOX.has(t.id)); // counted, still loading
    // nothing saved yet: 시작하기 comes first, above whatever else the new install already found
    const parts = [lost, lost ? null : homeStart.checklist(), cards || (waiting || !rows.length ? el("p", "rv-none", waiting ? "불러오는 중…" : "지금 정할 것은 없어요.") : null), rows.length ? firstList(rows) : null];
    if (rest.length || menus) {
      const later = el("details", "rv-later");
      later.append(el("summary", "", "천천히 봐도 되는 것"), ...[rest.length ? restList(rest) : null, menus].filter(Boolean));
      parts.push(later);
    }
    wrap.replaceChildren(...parts.filter(Boolean)); keep(); inbox.arrive();
  }
  function homeEmpty() {
    return homeStart.checklist() || window.ArkismState.panel({ title: "지금은 확인할 일이 없어요", text: "확인할 새 기억이나 스킬 제안이 생기면 여기에 모여요.",
      actions: [["기억 보기", () => go("memories", "active")]] }); // no reload button: this page refreshes on focus and every 10s (visibleSync)
  }
  function todoAct(t, id) {
    return button(t.action, "small", null, (e) => {
      e.stopPropagation();
      if (t.run) return t.run();
      if (t.detail) return pickTodo(id);
      go(...t.go);
    });
  }
  // What needs an answer but has no card: a list that did not load, a stopped extraction, a skill that keeps failing.
  function firstList(rows) {
    const list = el("div", "todo-list home-first");
    for (const t of rows) {
      const id = `todo:${t.id}`, item = el("div", `todo-item${t.id === "stalled" ? " stalled" : ""}`), cell = el("div", "cell");
      item.dataset.id = id;
      cell.append(raw(el("div", "text", tr(t.title))));
      if (t.sub) cell.append(el("div", `sub${t.warn ? " warn-text" : ""}`, t.sub));
      item.append(cell, todoAct(t, id));
      item.addEventListener("click", () => (t.id === "stalled" || t.id === "connect" ? t.run() : pickTodo(id)));
      list.append(item);
    }
    return list;
  }
  // 천천히 봐도 되는 것 (Figma 1408:3366): a sentence of the app is translated here, since a preview is a name. A count-like title where it says enough, else the first item and how many more
  function restSummary(t) {
    if (["unused", "updates", "similar"].includes(t.id)) return tr(t.title);
    if (["suggest", "blocked"].includes(t.id) && t.preview[0]) return t.n > 1 ? tr(`${t.preview[0]} 외 ${t.n - 1}개`) : t.preview[0];
    return t.preview[0] || tr(t.sub);
  }
  function restList(rest) {
    const list = el("div", "todo-list todo-rest");
    for (const t of rest) {
      const id = `todo:${t.id}`, item = el("div", "todo-item");
      item.dataset.id = id;
      item.append(el("span", "label", t.label), raw(el("span", "sub", restSummary(t))), el("output", `home-badge${t.warn ? " warn" : ""}`, t.n === null ? "…" : String(t.n)), el("span", "home-chev", "›"));
      item.addEventListener("click", () => { if (t.detail || !t.go) pickTodo(id); else go(...t.go); });
      list.append(item);
    }
    return list;
  }
  // Rows of the menus that keep their own counts: 지식 · 워크플로우 · 플러그인. The row opens that menu.
  function menuRows() {
    const list = el("div", "todo-list home-menus");
    const rows = [homeChecks.knowledgeRow(state.connection.generation), ...(menuOff("agent") ? [] : home.menuExtras(state.connection.generation))];
    const tools = state.data.tools;
    if (tools) {
      const login = tools.servers.filter((s) => Object.values(s.login || {}).includes("needed"));
      const noted = tools.servers.filter((s) => s.note && !login.includes(s)); // its note says the sign-in too
      const parts = [...login.map((s) => ({ label: `${s.name} 로그인 필요`, n: 1 })), ...noted.map((s) => ({ label: `${s.name} 설정 확인`, n: 1 }))];
      if (toolViews.pendingTool(tools)) parts.push({ label: "적용 대기", n: tools.requests.filter((q) => q.status === "pending").length });
      rows.push(["TOOLS", "MCP", parts, ["tools"]]);
    }
    let any = false;
    for (const [, name, parts, target] of rows) {
      const n = todoTotal(parts);
      if (!parts.some((t) => t.n === null || t.n > 0)) continue; // an unknown count keeps its row
      any = true;
      const item = el("div", "todo-item");
      item.append(el("span", "label", name), raw(el("span", "sub", tr(parts.map((t) => t.label).join(" · ")))), el("output", "home-badge warn", parts.some((t) => t.n === null) ? (n ? `${n}+` : "…") : String(n)), el("span", "home-chev", "›"));
      item.addEventListener("click", () => go(...target));
      list.append(item);
    }
    return any ? list : null;
  }
  // The side column when nothing is picked: empty, unless the connection is lost and its reasons help.
  function homeSummary() {
    if (state.loadError && !state.loadError.reached) detailShell("연결 끊김").append(home.lostSide());
    else $("#detail").replaceChildren();
  }
  function todoDetail(t) {
    const body = detailShell(t.label);
    if (t.detail) return t.detail(body, todoIndex(state.selected));
    const head = el("div", "home-sum-head");
    head.append(raw(el("h2", "", t.title)), el("p", "meta", t.sub));
    body.append(head);
    if (t.id === "updates") {
      for (const u of t.list || []) {
        const v = el("div", "home-version");
        v.append(el("code", "", u.name), el("span", "dim", "지금"), el("span", "mono", ver(u.from)), el("span", "dim", "→"), el("span", "dim", "새 버전"), el("span", "mono accent", ver(u.to)));
        body.append(v);
      }
    } else if (t.preview.length) {
      const s = section("미리 보기");
      const ul = el("ul", "preview");
      t.preview.forEach((p) => ul.append(raw(el("li", "", p))));
      s.append(ul);
      body.append(s);
    }
    const act = el("div", "actions");
    if (t.go && t.run) act.append(button("목록 보기", "ghost", null, () => go(...t.go)));
    else act.append(button("취소", "", null, closeDetail));
    act.append(button(t.id === "updates" ? "업데이트 받기" : t.action, "primary", null, t.run || (() => go(...t.go))));
    body.append(act);
  }
  const ver = (v) => (/^\d/.test(v || "") ? `v${v}` : v || "");
  const memoryList = createMemoryList({
    get memory() { return state.screens.memory; },
    get shortDate() { return shortDate; },
    get openMemoryAdd() { return memoryDetail.openMemoryAdd; },
    get idleCount() { return idleCount; },
    get $() { return $; },
    get ago() { return ago; },
    get button() { return button; },
    get DAY() { return DAY; },
    get digests() { return digests; },
    get knowledge() { return knowledge; },
    get insight() { return insight; },
    get el() { return el; },
    get failNotice() { return failNotice; },
    get generation() { return state.connection.generation; },
    set generation(value) { state.connection.generation = value; },
    get go() { return go; },
    get hydrateMaintenance() { return memoryPaging.hydrateMaintenance; },
    get loadMemoryTotals() { return loadMemoryTotals; },
    get icon() { return icon; },
    // eslint-disable-next-line no-func-assign -- live port: another module may swap this function
    set icon(value) { icon = value; },
    get idle() { return idle; },
    get inject() { return inject; },
    get kindLabel() { return kindLabel; },
    get KINDS() { return KINDS; },
    get collectionPaging() { return collectionPaging; },
    get catalogQuery() { return catalogQuery; },
    get virtualList() { return virtualList; },
    get loadMaintenance() { return loadMaintenance; },
    get loadPairs() { return loadPairs; },
    get markSelected() { return markSelected; },
    get matches() { return matches; },
    get memoryKey() { return memoryPaging.memoryKey; },
    get memoryPages() { return memoryPaging.memoryPages; },
    get memoryResults() { return memoryPaging.memoryResults; },
    get memoryTime() { return memoryTime; },
    get memStat() { return memStat; },
    get memUse() { return memUse; },
    get notice() { return notice; },
    get openDetail() { return openDetail; },
    get originals() { return originals; },
    get overlapReview() { return overlapReview; },
    get query() { return appApi.query; },
    get raw() { return raw; },
    get reflections() { return reflections; },
    get relations() { return relations; },
    get render() { return render; },
    get renderDetail() { return renderDetail; },
    get pinned() { return appApi.pinned; },
    get request() { return appApi.request; },
    get reviewOverdue() { return reviewOverdue; },
    get row() { return row; },
    get savedFromName() { return savedFromName; },
    get segment() { return segment; },
    get store() { return store; },
    get state() { return state; },
    get stateNotice() { return stateNotice; },
    get traits() { return traits; },
    get usageOf() { return usageOf; }
  });

  const skillViews = createSkillViews({
    get switchButton() { return switchButton; },
    get $() { return $; },
    get barActions() { return barActions; },
    get compareCatalog() { return compareCatalog; },
    get segment() { return segment; },
    get loadAll() { return loadAll; },
    get agentLogo() { return agentLogo; },
    get agentName() { return agentName; },
    get agentNote() { return agentNote; },
    get ago() { return ago; },
    get button() { return button; },
    get catalog() { return catalog; },
    get checkSkillRepo() { return checkSkillRepo; },
    get checksSection() { return checksSection; },
    get confirmBatch() { return confirmBatch; },
    get crew() { return crew; },
    get detailShell() { return detailShell; },
    get el() { return el; },
    get facts() { return facts; },
    get generation() { return state.connection.generation; },
    set generation(value) { state.connection.generation = value; },
    get go() { return go; },
    get icon() { return icon; },
    // eslint-disable-next-line no-func-assign -- live port: another module may swap this function
    set icon(value) { icon = value; },
    get collectionPaging() { return collectionPaging; },
    get catalogQuery() { return catalogQuery; },
    get virtualList() { return virtualList; },
    get loadTrash() { return loadTrash; },
    get matches() { return matches; },
    get notice() { return notice; },
    get pageBack() { return imageViews.pageBack; },
    get pages() { return pages; },
    get pcLegend() { return pcLegend; },
    get pcLink() { return pcLink; },
    get query() { return appApi.query; },
    get raw() { return raw; },
    get readKey() { return readKey; },
    get render() { return render; },
    get renderDetail() { return renderDetail; },
    get repoOf() { return repoOf; },
    get request() { return appApi.request; },
    get row() { return row; },
    get section() { return section; },
    get setSkillStatus() { return setSkillStatus; },
    get skillAgents() { readWebAgents(); return skillAgents; },
    get shownAgents() { return shownAgents; },
    get skillGenerate() { return skillGenerate; },
    get skillImprove() { return skillImprove; },
    get skillReview() { return skillReview; },
    get state() { return state; },
    get store() { return store; },
    get tr() { return tr; },
    get TRASH_KEY() { return TRASH_KEY; },
    get trashed() { return trashed; },
    get trashSkills() { return trashSkills; },
    get updateSkills() { return updateSkills; },
    get writeKey() { return writeKey; }
  });

  const imageViews = createImageViews({
    get $() { return $; },
    get agentLogo() { return agentLogo; },
    get button() { return button; },
    get crew() { return crew; },
    get detailShell() { return detailShell; },
    get el() { return el; },
    get fillList() { return designViews.fillList; },
    get gallery() { return gallery; },
    get icon() { return icon; },
    // eslint-disable-next-line no-func-assign -- live port: another module may swap this function
    set icon(value) { icon = value; },
    get markSelected() { return markSelected; },
    get matches() { return matches; },
    get notice() { return notice; },
    get openDetail() { return openDetail; },
    get pages() { return pages; },
    get query() { return appApi.query; },
    get raw() { return raw; },
    get render() { return render; },
    get renderDetail() { return renderDetail; },
    get request() { return appApi.request; },
    get section() { return section; },
    get segment() { return segment; },
    get shortDate() { return shortDate; },
    get state() { return state; },
    get store() { return store; },
    get stored() { return stored; },
    get tr() { return tr; },
    get comfyAddress() { return window.ArkismPreferenceTransfer.comfyAddress; }
  });

  const designViews = createDesignViews({
    get $() { return $; },
    get button() { return button; },
    get callout() { return callout; },
    get copyButton() { return imageViews.copyButton; },
    get copyTitle() { return imageViews.copyTitle; },
    get detailShell() { return detailShell; },
    get el() { return el; },
    get gallery() { return gallery; },
    get go() { return go; },
    get markSelected() { return markSelected; },
    get matches() { return matches; },
    get notice() { return notice; },
    get openDetail() { return openDetail; },
    get paneSearch() { return imageViews.paneSearch; },
    get query() { return appApi.query; },
    get raw() { return raw; },
    get render() { return render; },
    get renderDetail() { return renderDetail; },
    get request() { return appApi.request; },
    get section() { return section; },
    get segment() { return segment; },
    get shortDate() { return shortDate; },
    get state() { return state; },
    get store() { return store; },
    get tr() { return tr; }
  });

  const toolViews = createToolViews({
    get switchButton() { return switchButton; },
    get $() { return $; },
    get agentLogo() { return agentLogo; },
    get agentName() { return agentName; },
    get agentsOff() { return pages.prefs.agentsOff; },
    get AGENTS() { return AGENTS; },
    get ago() { return ago; },
    get button() { return button; },
    get catalog() { return catalog; },
    get copyButton() { return imageViews.copyButton; },
    get detailShell() { return detailShell; },
    get el() { return el; },
    get generation() { return state.connection.generation; },
    set generation(value) { state.connection.generation = value; },
    get headExtras() { return headExtras; },
    get icon() { return icon; },
    // eslint-disable-next-line no-func-assign -- live port: another module may swap this function
    set icon(value) { icon = value; },
    get matches() { return matches; },
    get notice() { return notice; },
    get openDetail() { return openDetail; },
    get query() { return appApi.query; },
    get raw() { return raw; },
    get render() { return render; },
    get renderDetail() { return renderDetail; },
    get renderStatusCard() { return renderStatusCard; },
    get request() { return appApi.request; },
    get shownAgents() { return shownAgents; },
    get filterMenu() { return skillViews.filterMenu; },
    get barActions() { return barActions; },
    get compareCatalog() { return compareCatalog; },
    get keepFocus() { return skillViews.keepFocus; },
    get state() { return state; },
    get tauri() { return tauri; }
  });

  // ---------------------------------------------------------------- detail
  // 플러그인·MCP open an item in the crew popup frame (crew-popup.js) instead of the right panel.
  // 기억 · 스킬: the list takes the whole width until one is picked; the panel then opens beside it.
  const plainList = () => !state.selected && (state.view === "memories" ? ["active", "removed", "archived"].includes(state.memTab) : state.view === "skills" && !state.skillPage);
  const popupDetail = () => state.view === "tools";
  let itemPop = null;
  function detailShell(label) {
    if (popupDetail()) {
      if (itemPop) itemPop.setTitle(label);
      else itemPop = window.ArkismCrewPopup({ el, button }).open({ title: label, tabs: [{ key: "detail", label, render: () => {} }], cls: "item-pop",
        onClose: () => { itemPop = null; if (popupDetail() && state.selected) { state.selected = null; markSelected(); } } });
      const body = el("div", "detail-body");
      itemPop.body.replaceChildren(body);
      return body;
    }
    const d = $("#detail");
    const bar = el("div", "detail-bar");
    const close = el("button", "icon-btn plain detail-close"); close.type = "button"; close.setAttribute("aria-label", "닫기"); close.append(icon("x"));
    close.addEventListener("click", closeDetail);
    bar.append(el("span", "", label), close);
    const body = el("div", "detail-body");
    d.replaceChildren(bar, body);
    return body;
  }
  function switchButton(on, label, onClick) {
    const b = el("button", "switch"); b.type = "button";
    b.setAttribute("role", "switch"); b.setAttribute("aria-checked", String(on)); b.setAttribute("aria-label", label);
    b.append(el("i")); b.addEventListener("click", onClick);
    return b;
  }
  function section(title, aside) {
    const s = el("section", "section");
    const h = el("h3", "", title);
    if (aside) h.append(el("small", "", aside));
    s.append(h);
    return s;
  }
  function facts(pairs) {
    const dl = el("dl", "facts");
    pairs.filter(([, v]) => v).forEach(([k, v]) => dl.append(el("dt", "", k), el("dd", "", v)));
    return dl;
  }
  function callout(title, text, iconName = "warning-circle") {
    const c = el("div", "callout");
    const t = el("div", "");
    t.append(el("strong", "", title), el("p", "", text));
    c.append(icon(iconName), t);
    return c;
  }
  function renderDetail() {
    if (state.view === "memories" && state.memTab === "traits") return traits.detail();
    if (state.view === "memories" && state.memTab === "relations") return relations.detail();
    if (state.view === "memories" && state.memTab === "reflections") return reflections.detail();
    if (state.view === "memories" && state.memTab === "past") return memoryTime.detail();
    if (state.view === "memories" && state.memTab === "originals") return originals.detail();
    if (state.view === "memories" && state.memTab === "documents") return knowledge.documents.detail();
    if (state.view === "memories" && state.memTab === "digests") return digests.detail();
    if (state.view === "memories" && insight[state.memTab] && !(state.memTab === "ask" && state.selected)) return insight[state.memTab].detail(); // picked in 물어보기: a memory the answer names
    const id = state.selected;
    // Nothing is picked (a filter or a chip cleared it): in a narrow window the drawer would cover the list with the overview.
    if (!id && state.view !== "todo") $("#app").classList.remove("detail-open");
    if (["memories", "skills"].includes(state.view)) $("#app").classList.toggle("wide", plainList());
    if (state.view === "todo") {
      if (state.start) return home.startDetail();
      const t = id && todoItems().find((x) => x.id === todoKey(id));
      return t ? todoDetail(t) : homeSummary();
    }
    if (state.view === "images") {
      const run = state.promptRun && state.data.prompts.find((x) => x.id === state.promptRun);
      if (run) return imageViews.promptRunDetail(run);
      const p = state.data.prompts.find((x) => `prompt:${x.id}` === id);
      return p ? imageViews.promptDetail(p) : imageViews.imagesSummary();
    }
    if (state.view === "crew") return crew.detail();
    if (state.view === "reviews") return reviews.detail();
    if (state.view === "design") {
      const r = (state.data.designSystems || []).find((x) => `ds:${x.id}` === id);
      return r ? designViews.systemDetail(r) : designViews.librarySummary();
    }
    if (state.view === "tools") {
      const t = toolViews.toolEntries().find((x) => `tool:${x.name}` === id);
      return t ? toolViews.toolDetail(t) : itemPop?.dialog.close();
    }
    if (state.view === "skills") {
      if (state.skillPage) return skillViews.skillPageDetail();
      const s = catalogQuery.record(id) || [...trashed(), ...state.data.skills].find((x) => `skill:${x.id}` === id);
      if (s) return skillViews.skillDetailV4(s);
      $("#detail").replaceChildren(); return;
    }
    if (state.view === "memories" && id) {
      const m = catalogQuery.record(id) || [...state.data.memories, ...memoryPaging.memoryResults.snapshot().items].find((x) => x.id === id);
      if (m) return memoryDetail.memoryDetail(m);
    }
    summaryDetail();
  }
  function summaryDetail() {
    const body = detailShell("요약");
    const d = state.data;
    body.append(el("h2", "", "Arkism"));
    // Kinds across every memory on the server; without its totals, the loaded rows say so in the title.
    const kinds = state.memoryTotals?.kinds, unread = state.loadError && !kinds; // a failed load is not an empty memory
    const byKind = Object.keys(KINDS).map((k) => [kindLabel(k), `${kinds ? kinds[k] || 0 : d.memories.filter((m) => m.kind === k).length}개`]).filter(([, v]) => v !== "0개");
    const s = section(kinds || !memoryPaging.partialMemories() ? "사용 중인 기억" : `사용 중인 기억 · 불러온 ${d.memories.length}개 기준`); s.append(byKind.length ? facts(byKind) : el("p", "meta", unread ? "기억을 불러오지 못했어요." : "아직 저장된 기억이 없어요.")); body.append(s);
  }
  const renderMemoryContext = window.ArkismMemoryContext({ el });
  const renderModelGeneration = window.ArkismModelGeneration({ el });
  // Figma 198:630 detail: kind · title · meta → action card → 어디서 왔나요 → 언제 쓰이나요 → 바뀐 이력.
  function detailHead(body, label, title, meta) {
    const top = el("div", "d-head");
    top.append(el("p", "d-kind", label), raw(el("h2", "", title)));
    if (meta) top.append(el("p", "meta", meta));
    body.append(top);
  }
  function actionCard(text, ...buttons) {
    const c = el("div", "d-action");
    c.append(el("p", "", text));
    if (buttons.length) { const row = el("div", "d-buttons"); row.append(...buttons); c.append(row); }
    return c;
  }
  const conversations = createConversationOrigin({ el, raw, button, state, savedFromName, request: (...a) => appApi.request(...a) });
  const inbox = createReviewInbox({ el, raw, button, state, conversations, render, notice, messageLine, shortDate, agentOf, kindLabel, riskLabel, isRule, decideTidy, request: (...a) => appApi.request(...a), query: (...a) => appApi.query(...a),
    get digests() { return digests; }, get originals() { return originals; }, modelRecord: renderModelGeneration, tidy: maintenanceShown, changes: changesShown, tidyReason: TIDY_REASON,
    decide: (...a) => memoryList.decide(...a), dropper: (...a) => memoryList.dropper(...a), settled: (n) => memoryList.settled(n), reload: () => memoryList.reloadMemories(), refresh: () => { void syncVisible({ type: "decision" }); void loadMemoryTotals(state.connection.generation); }, resolveConflict: (...a) => memoryList.resolveConflict(...a), fixMemory: (m, text) => memoryDetail.fixMemory(m, text),
    staleCandidates: () => memoryList.staleCandidates(), expireStale: (...a) => memoryList.expireStale(...a),
    counts: () => ({ new: listCount("candidates", state.candidateTotal).text, conflict: listCount("conflicted").text }) });
  const memoryDetail = createMemoryDetail({
    get actionCard() { return actionCard; },
    get restore() { return memoryList.restore; },
    get ago() { return ago; },
    get button() { return button; },
    get conversations() { return conversations; },
    get detailHead() { return detailHead; },
    get detailShell() { return detailShell; },
    get el() { return el; },
    get facts() { return facts; },
    get failNotice() { return failNotice; },
    get generation() { return state.connection.generation; },
    set generation(value) { state.connection.generation = value; },
    get go() { return go; },
    get idle() { return idle; },
    get kindLabel() { return kindLabel; },
    get memRepo() { return memRepo; },
    get memStat() { return memStat; },
    get memUse() { return memUse; },
    get notice() { return notice; },
    get openImport() { return knowledge.openAdd; },
    get openSavedSkill() { return openSavedSkill; },
    get originals() { return originals; },
    get originOf() { return originOf; },
    get overlapReview() { return overlapReview; },
    get pin() { return catalogQuery.pin; },
    get privacy() { return privacy; },
    get query() { return appApi.query; },
    get raw() { return raw; },
    get reloadMemories() { return memoryList.reloadMemories; },
    get renderMemoryContext() { return renderMemoryContext; },
    get renderModelGeneration() { return renderModelGeneration; },
    get request() { return appApi.request; },
    get reviewConflict() { return memoryList.reviewConflict; },
    get reviewOnce() { return memoryList.reviewOnce; },
    get reviewOverdue() { return reviewOverdue; },
    get savedHow() { return savedHow; },
    get savedFromDetail() { return savedFromDetail; },
    get section() { return section; },
    get shortDate() { return shortDate; },
    get standing() { return standing; },
    get state() { return state; },
    get tr() { return tr; },
    get usageOf() { return usageOf; }
  });

  function agentNote(sk, k, staged) {
    if (staged) return staged === "allow" ? " · 추가 예정" : " · 뺄 예정";
    return skillViews.compatOf(sk)[k] === "requires_adapter" ? " · 어댑터" : "";
  }
  // PC에서 이 서버로 마지막 통신한 때를 색으로: 24시간 안·밀린 것 없음 초록, 오래됐거나 밀림 주황, 마지막 시도가 실패면 빨강, 기록 없으면 회색.
  const PC_STALE_MS = 24 * 3600 * 1000;
  function pcStatus(l) { // → [색 이름, 설명]
    if (!l?.last_seen || !Number.isFinite(new Date(l.last_seen).getTime())) return ["off", "연결 안 됨"];
    if (l.failing) return ["bad", "최근 통신이 실패했어요"];
    if (l.pending) return ["warn", `보내지 못한 ${l.pending}건이 밀려 있어요`];
    if (Date.now() - new Date(l.last_seen).getTime() > PC_STALE_MS) return ["warn", "오래됐어요"];
    return ["ok", "연결됨"];
  }
  function pcLink(k) {
    const l = (state.data.tools?.pc_links || []).find((x) => x.agent === k);
    const [cls, label] = pcStatus(l);
    const last = l?.last_seen ? ` · 마지막 통신 ${ago(l.last_seen)}` : "";
    const span = el("span", "pc-link " + cls);
    span.append(icon("desktop"));
    span.title = "PC · " + label + last;
    span.setAttribute("role", "img");
    span.setAttribute("aria-label", span.title);
    return span;
  }
  function pcLegend() {
    const row = el("p", "meta pc-legend", "PC 연결");
    for (const [cls, label] of [["ok", "24시간 안에 통신"], ["warn", "오래됨"], ["bad", "실패"], ["off", "연결 안 됨"]]) {
      const item = el("span", "pc-legend-item");
      const i = el("span", `pc-link ${cls}`); i.append(icon("desktop"));
      item.append(i, label);
      row.append(item);
    }
    return row;
  }
  function checksSection(sk) {
    const c = skillViews.skillChecks(sk);
    const sec = section("품질·보안 검사");
    if (!c) { sec.append(el("p", "meta", "불러오는 중…")); return sec; }
    const q = el("span", "check-cell"); q.append(el("span", `grade ${c.quality.cls}`, c.quality.grade), c.quality.score === null ? "" : `${c.quality.score}점`);
    const s2 = el("span", "check-cell"); s2.append(el("span", `sec ${c.security.cls}`, c.security.label), typeof c.security.risk === "number" ? `위험 ${c.security.risk}` : "");
    const scans = c.scans.map((x) => `${agentName(x.agent)} ${x.path}${x.error ? ` (${x.error})` : ""}`);
    const dl = facts([["빠진 설명", c.quality.missing.join(", ")], ["걸린 것", c.security.reasons.map(skillViews.findingText).join(" / ")], ["검사한 폴더", scans.join(", ")], ["내용을 볼 수 없던 파일", (c.file?.unread_files || []).map((f) => f.path).join(", ")], ["검사 시각", c.scans[0] ? shortDate(c.scans[0].scanned_at) : ""], ["독립 검증", c.validated ? "평가 기록 있음" : ""]]);
    const add = (k, node) => { const dd = el("dd", ""); dd.append(node); return [el("dt", "", k), dd]; };
    dl.prepend(...add(c.quality.label, q), ...add(c.securitySourceLabel || "보안", s2));
    const tools = state.data.tools?.skill_check_tools;
    // skill_check_tools names the scanners: "arkism-builtin 1" always, NVIDIA's only where installed.
    const nvidia = /skill(evaluator|spector) \d/.test(tools || "");
    let note = c.security.cls === "off" ? "아직 이 스킬의 파일을 검사하지 않았어요." : "스킬을 가져올 때 알게 된 내용이에요.";
    if (c.file) note = "Arkism이 보관한 스킬 파일을 검사한 결과예요.";
    else if (c.source === "host" && nvidia) note = `Arkism 내장 검사와 NVIDIA SkillEvaluator(품질)·SkillSpector(보안)가 서버의 스킬 폴더를 검사한 결과예요. ${tools}`;
    else if (c.source === "host") note = `Arkism 내장 검사(비밀값·원격 실행·삭제 명령·자격 파일·유출·프롬프트 주입, SKILL.md 구성)가 서버의 스킬 폴더를 검사한 결과예요.${tools ? ` ${tools}` : ""}`;
    sec.append(dl, el("p", "meta", note));
    return sec;
  }
  // 서버에게 원본 저장소를 지금 다시 확인하게 한다 (서버는 6시간마다 확인). 1분 안에 결과가 돌아온다.
  async function checkSkillRepo(r) {
    try {
      const res = await appApi.request("/v1/agent_tools/requests", { method: "POST", body: JSON.stringify({ scope: state.scope, agent: "shared", kind: "skill_check", name: r.repo, enabled: true }) });
      state.data.tools.requests = res.agent_tools?.requests || state.data.tools.requests;
      notice("확인을 요청했어요. 1분 안에 갱신돼요.");
      toolViews.pollTools();
      renderDetail();
    } catch (e) { notice(`요청하지 못했어요 (${globalThis.ArkismFailure.words(e)}).`); }
  }
  // 스킬이 든 저장소: 원본 주소, 지금 커밋, 새 버전이 있는지, 서버가 마지막으로 확인한 때 (서버가 6시간마다 git fetch)
  const repoOf = (sk) => (state.data.tools?.skill_repos || []).filter((r) => skillInRepo(sk.source_path, r.repo))
    .sort((x, y) => y.repo.length - x.repo.length)[0] || null;
  function openDetail() { if (!popupDetail()) $("#app").classList.add("detail-open"); } // a popup item needs no drawer
  function closeDetail() {
    itemPop?.dialog.close();
    $("#app").classList.remove("detail-open"); state.selected = null;
    if (state.view === "todo") { render(); return; } // home's title and body change with the selection too
    const panel = state.view === "memories" && { traits, reflections, relations, past: memoryTime, originals, documents: knowledge.documents, digests, ...insight }[state.memTab];
    if (panel) { panel.close(); return; }
    markSelected(); renderDetail();
  }
  // 연결 끊기: nothing of the account stays behind the sign-in screen, neither its records nor the numbers in the menu.
  // Cleared by hand: render() asks the server for some counts, and there is no sign-in left to ask with.
  function forgetAccount() {
    inbox.over();
    Object.assign(state, { data: emptyData(), selected: null, loading: true, loadError: "", listErrors: {}, ready: null, away: false, usage: new Map(), versions: new Map(), pending: new Map(),
      memoryTotals: null, candidateTotal: null, waitingTotals: null, skillTotal: null });
    for (const panel of Object.values(insight)) panel.reset(); // the last answer of 물어보기
    for (const id of ["#table", "#detail", "#chips", "#stats", "#controls"]) $(id).replaceChildren();
    document.querySelectorAll(".rail-counts output").forEach((n) => { n.textContent = ""; });
    shell?.sync();
    renderStatusCard();
  }
  const appConnection = createAppConnection({
    skillPrefs, forgetAccount,
    get overview() { return overview; },
    get knowledge() { return knowledge; },
    get collectionPaging() { return collectionPaging; },
    get catalogQuery() { return catalogQuery; },
    get virtualList() { return virtualList; },
    get similarity() { return similarity; },
    closeCatalogComparison,
    get $() { return $; },
    get button() { return button; },
    get crew() { return crew; },
    get defaults() { return defaults; },
    get el() { return el; },
    get generation() { return state.connection.generation; },
    set generation(value) { state.connection.generation = value; },
    get go() { return go; },
    get home() { return home; },
    get loadAll() { return loadAll; },
    get maintenanceRecords() { return memoryPaging.maintenanceRecords; },
    get memoryPages() { return memoryPaging.memoryPages; },
    get memoryResults() { return memoryPaging.memoryResults; },
    get notice() { return notice; },
    get pages() { return pages; },
    get query() { return appApi.query; },
    get raw() { return raw; },
    get render() { return render; },
    get request() { return appApi.request; },
    get segment() { return segment; },
    get setStatus() { return setStatus; },
    get state() { return state; },
    get store() { return store; },
    get tauri() { return tauri; },
    get usage() { return usage; }
  });

  const openSettings = () => go("settings");
  window.addEventListener("arkism:open-settings", (e) => { if (e.detail?.tab) state.settingsTab = e.detail.tab; go("settings"); });
  $("#search-toggle").addEventListener("click", () => home.palette());
  document.addEventListener("keydown", (e) => {
    const editing = ["INPUT", "TEXTAREA", "SELECT"].includes(document.activeElement?.tagName);
    if (e.key.toLowerCase() === "k" && (e.ctrlKey || e.metaKey)) { e.preventDefault(); home.palette(); return; }
    // the webview's own find bar, downloads, print, history and source view make the app feel like a web page (owner request)
    if ((e.ctrlKey || e.metaKey) && !e.altKey && ["f", "j", "g", "p", "h", "u"].includes(e.key.toLowerCase())) { e.preventDefault(); return; }
    if (e.key === "/" && !editing) { e.preventDefault(); const own = $(".panel-search input"); own?.offsetParent ? own.focus() : home.palette(); return; }
    if (e.key === "?" && !editing && !document.querySelector("dialog[open]")) { e.preventDefault(); home.shortcuts(); return; }
    if (e.key === "Escape" && $("#app").classList.contains("detail-open")) { closeDetail(); return; }
    if (!editing && (e.key === "j" || e.key === "k")) {
      const rows = listItems();
      if (!rows.length) return;
      const i = rows.findIndex(isPicked);
      const prev = Math.max(0, i - 1);
      const next = e.key === "j" ? Math.min(rows.length - 1, i + 1) : prev;
      rows[next].click();
      rows[next].scrollIntoView({ block: "nearest" });
    }
  });

  // j/k walk the list in the panel: every row, card or chip there that opens something (data-id, or a button that
  // marks itself picked). Tabs, filter chips and form controls are not list items.
  const LIST_ITEM = ":is(.row, .cn-row, .todo-item, .crew-card, .prompt-card, .ds-card, .mp-chip, .wk-row, .wf-row, .tm-team, .tm-meet-row, .tm-urow, button.v4-tr, .cat-head, [data-id])";
  const NOT_ITEM = ".tab, .area-tab, .chip, .segment, [role=tab], input, select, textarea, label, dialog *";
  function listItems() {
    const root = document.querySelector(".home-first") && state.view === "todo" ? document.querySelector(".home-first") : $(".panel-main");
    return [...(root?.querySelectorAll(LIST_ITEM) || [])].filter((n) => !n.matches(NOT_ITEM) && !n.querySelector(LIST_ITEM)
      && (n.matches("button, a, [role=button], [tabindex]") || n.onclick) && n.offsetParent !== null);
  }
  const isPicked = (n) => n.matches(".selected, .active, .on, [aria-selected=true], [aria-current], [aria-pressed=true], [aria-expanded=true]");
  const models = window.ArkismModels({ state, el, icon, button, go, render, request: appApi.request, query: appApi.query, notice, agentLogo, ago });
  // A skill just saved from memories: its own page when it is in use. A new version of a skill in use waits for a person,
  // so that one opens where versions are approved.
  const openSavedSkill = async ({ id, name, version, active }) => {
    if (!active) { skillViews.openDraft({ id: version, skill_id: id, name, source_path: `${id}/SKILL.md` }, "todo"); return; }
    const generation = state.connection.generation;
    go("skills", "all"); // the list is read again on the way
    const found = await appApi.request("/v1/skills/query", { method: "POST", body: JSON.stringify({ scope: state.scope, q: name, state: "all", limit: 50 }) }).catch(() => null);
    const row = found?.items?.find((s) => s.id === id);
    if (!row || generation !== state.connection.generation || state.view !== "skills" || state.skillPage || state.selected) return; // moved on, or not found: the list stays open
    state.selected = `skill:${id}`; catalogQuery.pin(state.selected, row); render(); renderDetail(); openDetail();
  };
  const openMemory = (id) => { state.menu = "memory"; go("memories", "active"); state.selected = id; renderDetail(); }; // one memory's detail (its 바뀐 이력 too)
  const usage = window.ArkismUsage({ state, $, el, button, segment, render, request: appApi.request, query: appApi.query, agentLogo, AGENTS, ago, go, detailShell,
    openSession: (sid) => window.dispatchEvent(new CustomEvent("arkism:open-overview-window", { detail: { wide: "sessions", args: sid ? [sid] : [] } })), openSettings: (tab) => { state.settingsTab = tab; go("settings"); },
    memory: () => ({ use: memUse(), memories: state.data.memories, kindLabel, often: overlapReview, openIdle: () => { state.menu = "memory"; go("memories", "idle"); },
      openMemory }),
    skillAgents: (name) => { const by = {}; for (const sk of state.data.skills.filter((x) => x.name === name)) for (const [k, n] of Object.entries(state.data.skillUse?.get(sk.id)?.by_runtime || {})) by[k] = (by[k] || 0) + n; return Object.entries(by).sort((a, b) => b[1] - a[1]).map(([k]) => k); } });
  const gallery = window.ArkismGalleryDelete({ state, $, el, button, icon, raw, render, request: appApi.request, query: appApi.query, notice, confirmPop: toolViews.confirmPop, shortDate });
  const remoteCollection = read => createRemoteCollection({ state, read, createPager: window.ArkismMemoryPages.create });
  const crew = createCrew({ state, $, el, icon, catIcon, catMenu, catChipBody, button, segment, go, render, request: appApi.request, query: appApi.query, notice, detailShell, section, facts, callout, copyButton: imageViews.copyButton, markSelected, openDetail, agentLogo, ago, models,
    allowed: skillViews.allowed, skillCategory: (sk) => pages.categoryOf(sk)?.name || "", skillCategories: () => pages.prefs.categories.map((c) => ({ name: c.name, icon: c.icon })),
    toolServers: () => state.data.tools?.servers || [] });
  window.ArkismAIChat.kit = { assist: crew.assist, assistError: crew.assistError, parseJSON: crew.parseJSON }; // field()'s default ask (ai-chat.js)
  const reviews = window.ArkismReviews({ state, $, el, icon, button, render, request: appApi.request, query: appApi.query, notice, detailShell, section, facts, markSelected, openDetail, ago, stat, go, headExtras, confirmPop: toolViews.confirmPop,
    assist: (kind, prompt) => crew.assist(kind, prompt) });
  // Hands a file (text or bytes) to the browser's download; a link click cannot tell whether the save went through.
  // The one save helper: 설정, 지식, 개요 and 공간 get it through their ctx.
  const saveFile = (name, data, type) => {
    const url = URL.createObjectURL(new Blob([data], { type }));
    try { const a = el("a"); a.href = url; a.download = name; a.click(); } finally { setTimeout(() => URL.revokeObjectURL(url), 1000); }
  };
  const fileSize = window.ArkismCatalog.fileSize;
  const pages = window.ArkismPages({ state, skillPrefs, $, el, icon, button, segment, go, render, saveFile, fileSize, query: appApi.query, AGENTS, agentLogo, allowed: skillViews.allowed, notice, store, stored, lock: appConnection.lock, disconnect: appConnection.disconnect, useLocal: appConnection.useLocal, startLocal: appConnection.startLocal, sshFields: appConnection.sshFields, sshTest: appConnection.sshTest, sshConnect: appConnection.sshConnect, sshLabel: appConnection.sshLabel, storageRow: appConnection.storageRow, reopen: appConnection.open, openSpace: appConnection.openSpace, serverBanner: appConnection.serverBanner, trimSlash, tauri, stat, models, crew, catIconChoices: CAT_ICON_CHOICES, pcStatus, ago,
    kindLabel, request: appApi.request, reloadTools: async () => { await toolViews.refreshTools(); toolViews.pollTools(); }, assist: (...a) => crew.assist(...a), privacyGroup: () => privacy.settingsGroup() });
  // A record another screen names: one that still waits for a decision opens as the first card of 검토, a saved one in 기억.
  // A saved memory that is held back (approved_by) is asked about together with the other one, by the id of their relation.
  function openIntelligenceRecord(record) {
    if (["candidate", "conflicted"].includes(record.status)) { go("todo", record.conflict_id ? "conflict" : "new", (record.approved_by && record.conflict_id) || record); return; }
    // The record may be beyond the first list page. Keep the freshly checked revision.
    state.data.memories = [record, ...state.data.memories.filter(item => item.id !== record.id)];
    // A memory that an answer in 물어보기 names opens next to it: going to the list would cost the answer.
    if (state.view !== "memories" || state.memTab !== "ask") {
      state.query = ""; $("#search").value = "";
      go("memories", "active");
    }
    state.selected = record.id; catalogQuery.pin(record.id, record); markSelected(); renderDetail(); openDetail();
    const heading = $("#detail h2");
    if (heading) { heading.tabIndex = -1; heading.focus(); }
  }
  const skillGenerate = window.ArkismSkillGenerate({ state, el, button, request: appApi.request, query: appApi.query, reload: loadAll, tauri });
  const skillImprove = window.ArkismSkillImprove({ state, el, button, request: appApi.request, query: appApi.query, reload: loadAll, tauri, generate: skillGenerate });
  const catalog = window.ArkismCatalog({ state, el, button, request: appApi.request, notice, agentLogo, reload: loadAll, pollTools: toolViews.pollTools, shownAgents, findingText: skillViews.findingText });
  const skillExecution = window.ArkismSkillExecution({ state, el, button, tauri });
  const skillTrial = window.ArkismSkillTrial({ state, el, button, request: appApi.request, query: appApi.query });
  const skillReview = window.ArkismSkillReview({ selection: (id, version) => skillSelectionView({state, el, request: appApi.request, query: appApi.query}, id, version), state, el, button, request: appApi.request, query: appApi.query, reload: loadAll, execution: skillExecution, trial: skillTrial, versionFiles, sha256, inAgentFolder, changes: skillChanges({ el, raw, findingText: skillViews.findingText }), findingText: skillViews.findingText });
  const relations = window.ArkismIntelligence({ canRefresh: () => !syncVisible.blocked(), state, $, el, icon, button, request: appApi.request, query: appApi.query, detailShell, openDetail, notice }, "relations");
  const traits = window.ArkismIntelligence({ canRefresh: () => !syncVisible.blocked(), state, $, el, icon, button, request: appApi.request, query: appApi.query, detailShell, openDetail, openRecord: openIntelligenceRecord }, "traits");
  const reflections = window.ArkismIntelligence({ canRefresh: () => !syncVisible.blocked(), state, $, el, icon, button, request: appApi.request, query: appApi.query, detailShell, openDetail, openRecord: openIntelligenceRecord });
  const digests = window.ArkismDigests({ canRefresh: () => !syncVisible.blocked(), state, $, el, raw, tr, icon, button, request: appApi.request, query: appApi.query, detailShell, openDetail, notice, ago, render, row, markSelected,
    kindLabel, originOf, memSelect: memoryList.memSelect, section, facts, segment, go, openRecord: (r) => openIntelligenceRecord(r), reloadMemories: memoryList.reloadMemories });
  // 물어보기 · 검색 살펴보기 · 규칙 · 자주 나온 이름 (memory-insight.js)
  const insight = Object.fromEntries(["ask", "search", "rules", "entities"].map((tab) => [tab, window.ArkismMemoryInsight({ state, $, el, raw, icon, button, request: appApi.request, query: appApi.query,
    detailShell, openDetail, notice, section, facts, callout, KINDS, kindLabel, openRecord: openIntelligenceRecord, saveFile, fileSize }, tab)]));
  const memoryTime = window.ArkismMemoryTime({ state, $, el, icon, button, request: appApi.request, query: appApi.query, detailShell, openDetail, openRecord: openIntelligenceRecord });
  const inject = window.ArkismInject({ state, el, button, request: appApi.request, query: appApi.query, section, facts, projects: () => knownProjects(state.data.memories) });
  const originals = window.ArkismOriginals({ state, $, el, icon, button, request: appApi.request, detailShell, openDetail, ago });
  const privacy = window.ArkismPrivacy({ state, el, button, request: appApi.request, query: appApi.query, notice, section, recordScope, afterChange: async () => { await memoryList.reloadMemories(); renderDetail(); } });
  const knowledge = window.ArkismKnowledge({ go, openMemory, openDetail, remoteCollection, virtualList, state, $, el, button, icon, render, request: appApi.request, query: appApi.query, ago, detailShell, headExtras, confirmPop: toolViews.confirmPop, saveFile, fileSize }); // TOOLS › 지식 (knowledge.js)
  const overview = window.ArkismOverview({ remoteCollection, state, el, button, request: appApi.request, query: appApi.query, ago, go, saveFile, reload: loadAll }); // two windows: 분석, 세션 기록 (overview.js)
  // TOOLS › 관리: what to look after, from the lists already loaded (skill use counts, update offers, apply requests).
  function manageView() {
    const skillCard = window.ArkismSkillDecisions({ el, ago });
    let decisions = { generation: -1, items: [] };
    function loadDecisions() {
      const generation = state.connection.generation;
      if (decisions.generation === generation) return;
      const current = decisions = { generation, items: [] };
      void appApi.request(`/v1/routing/skills?${appApi.query({})}`).then((r) => { current.items = r.items || []; }, (e) => { current.failed = e; }).then(() => {
        current.answered = true;
        if (state.connection.generation === generation && decisions === current && state.view === "manage") render(false);
      });
    }
    const DAY = 864e5, uses = (sk) => state.data.skillUse?.get(sk.id)?.count || 0;
    const openSkill = (sk) => () => { go("skills"); state.selected = `skill:${sk.id}`; render(); };
    // rows null: could not be read, the hint says why
    function box(title, hint, rows, more) {
      const g = el("section", "mg-box");
      const h = el("div", "mg-head"); h.append(el("h3", "", title));
      if (!rows) { g.append(h, el("p", "mg-hint", hint)); return g; }
      h.append(el("output", "", String(rows.length)));
      if (more && rows.length) h.append(button(more[0], "ghost small", null, more[1]));
      g.append(h, el("p", "mg-hint", hint));
      const ul = el("ul", "mg-list");
      for (const [name, side, run] of rows.slice(0, 8)) {
        const li = el("li"), b = el(run ? "button" : "div", "mg-row");
        if (run) { b.type = "button"; b.addEventListener("click", run); }
        b.append(raw(el("span", "mg-name", name)), el("span", "mg-side", side));
        li.append(b); ul.append(li);
      }
      g.append(rows.length ? ul : el("p", "mg-empty", "없어요"));
      return g;
    }
    function renderView() {
      loadDecisions();
      const d = state.data, live = (d.skills || []).filter((sk) => sk.status !== "deprecated");
      const often = live.filter(uses).sort((a, b) => uses(b) - uses(a));
      const rare = live.filter((sk) => d.skillUse?.get(sk.id)?.count === 0);
      const updates = d.tools?.skill_updates || [];
      const failed = (d.tools?.requests || []).filter((q) => q.status === "failed");
      const recent = live.filter((sk) => Date.now() - new Date(sk.created_at).getTime() < 14 * DAY).sort((a, b) => new Date(b.created_at) - new Date(a.created_at));
      const ver = (v) => (/^\d/.test(v || "") ? `v${v}` : v || "");
      const KIND = { skill_update: "스킬 업데이트", mcp: "MCP", plugin: "플러그인", skill: "스킬" };
      const grid = el("div", "mg-grid");
      // 설정 › 역할별 모델 › 최근 판정 opens this page, so the decisions come first, also when there are none yet
      const judged = skillCard(decisions.items);
      if (!judged && decisions.answered) grid.append(decisions.failed ? box("최근 판정", `최근 판정을 불러오지 못했어요 (${globalThis.ArkismFailure.words(decisions.failed)}).`, null)
        : box("최근 판정", "에이전트가 스킬을 찾으면 어떤 스킬을 골랐는지 여기에 남아요.", []));
      grid.append(
        box("자주 씀", "에이전트가 많이 꺼내 쓴 스킬이에요.", often.map((sk) => [sk.name, `${uses(sk)}번`, openSkill(sk)])),
        box("거의 안 씀", "60일 동안 한 번도 안 쓴 스킬이에요. 필요 없으면 「모두 보기」에서 정리하세요.", rare.map((sk) => [sk.name, "안 씀", openSkill(sk)]), ["모두 보기", () => go("skills", "unused")]),
        box("자주 실패함", "최근 60일 실행 중 30% 넘게 실패했어요. 스킬 내용이나 설정을 확인하세요.", flakySkills(d).map((sk) => { const u = d.skillUse.get(sk.id); return [sk.name, `${ranKnown(u)}번 중 ${u.failures}번 실패`, openSkill(sk)]; })),
        box("업데이트 필요", "원본 저장소에 새 버전이 있어요.", updates.map((u) => [u.name, `${ver(u.from)} → ${ver(u.to)}`, null]), ["모두 업데이트", () => updateSkills(updates)]),
        box("업데이트·설치 실패", "마지막 요청이 실패했어요. 이유를 보고 다시 시도하세요.", failed.map((q) => [q.name, `${KIND[q.kind] || q.kind} · ${q.error || "이유 모름"}`, null])),
        box("최근 추가", "최근 2주 사이에 들어온 스킬이에요.", recent.map((sk) => [sk.name, ago(sk.created_at), openSkill(sk)])));
      $("#table").className = "page-wrap";
      $("#table").replaceChildren(...[judged, grid].filter(Boolean));
    }
    return { manage: { title: "관리", sub: () => "자주 쓰는 것·안 쓰는 것·고칠 것을 한곳에서 봐요.", render: renderView, head: () => [] } };
  }
  Object.assign(pages.views, usage.views, knowledge.views, manageView());
  const home = window.ArkismHome({ pinSkill: catalogQuery.pin, skillChecks: skillViews.skillChecks, count: serverCount, state, $, el, icon, button, go, render, request: appApi.request, query: appApi.query, notice, agentLogo, AGENTS, ago, pages, detailShell, markSelected, renderDetail, openDetail,
    skillCategory: (sk) => pages.categoryOf(sk)?.name || "", isPage: (v) => pages.views[v] || crew.pages[v], settingsTabs: () => [...shell.MENUS.settings.tabs, ...shell.MENUS.settings.more], openRecord: openIntelligenceRecord,
    openSettings: (tab) => { if (tab) state.settingsTab = tab; go("settings"); }, sshLabel: appConnection.sshLabel, sshErrorText: appConnection.sshErrorText, useLocal: appConnection.useLocal, lock: appConnection.lock, reconnect: appConnection.reconnect });
  const homeChecks = window.ArkismHomeChecks({ count: serverCount, state, request: appApi.request, query: appApi.query, go, ago, render }); // 홈 › 기억 처리 멈춤 · 지식 줄 (home-checks.js)
  const homeStart = window.ArkismHomeStart.create({ state, el, button, render, notice, tauri, ask: (...a) => window.ask(...a), openSettings: (tab) => { state.settingsTab = tab; go("settings"); }, openAnalysis: () => window.dispatchEvent(new CustomEvent("arkism:open-overview-window", { detail: { key: "extract" } })) }); // 홈 › 시작하기 · 기억 뽑을 모델 (home-start.js)
  home.wireSearch();
  shell = window.ArkismShell({ state, $, el, go, render, reviewTotal });
  $("#status-toggle").addEventListener("click", () => renderStatusCard()); // after shell.js opened it: show what is known now
  Object.assign(views, pages.views);
  Object.assign(crew.pages, window.ArkismTeams({ state, $, el, icon, catIcon, catMenu, catChipBody, button, go, render, request: appApi.request, query: appApi.query, notice, ago, headExtras, hasView: (v) => !!views[v], flowRuns: (...a) => crew.flowRuns(...a) }).pages); // CREW › 팀·회의·디스코드·사용량 (team.js)
  Object.assign(views, crew.views, crew.pages, reviews.views);
  window.ArkismNotice = notice;
  // A separate window saved or closed: show its changes here too.
  window.addEventListener("storage", (e) => { if (e.key === "arkism.popout-saved" && state.token && !document.documentElement.classList.contains("popout")) void loadAll(); });
  void (async () => {
    const defaults = tauri ? await tauri.invoke("app_defaults").catch(() => null) : null;
    if (defaults) Object.assign(state.defaults, defaults);
    // A new version is looked for at start and once a day; it shows as a dot on 설정 and one notice (pages.js checkUpdate).
    if (tauri) { setTimeout(() => void pages.checkUpdate(true), 8000); setInterval(() => void pages.checkUpdate(true), 24 * 3600 * 1000); }
    if (tauri && state.defaults.managed_local) return appConnection.startManaged();
    // 처음 실행이면(고른 적 없음) 이 PC / SSH를 고르게 한다. 연결 끊기도 고른 것을 지워 이 화면으로 돌아온다.
    let picked = stored("arkism.mode");
    // 예전 판은 이 PC를 쓸 때 아무것도 저장하지 않았다: 기본 폴더에 데이터가 있으면 이미 이 PC를 고른 것.
    if (state.defaults.local && picked === null && tauri && (await tauri.invoke("local_location").catch(() => null))?.default_has_data) { picked = "local"; store("arkism.mode", picked); }
    if (state.defaults.local && picked === "local") return appConnection.startLocal();
    state.mode = state.defaults.local && picked !== "remote" ? "choose" : "remote";
    appConnection.lock();
    // 지난번에 연결한 서버로 다시 붙는다.
    // 비밀번호 방식은 키체인에 저장된 비밀번호로 붙고, 없으면 폼에서 받는다.
    if (state.ssh && stored("arkism.mode") === "remote" && tauri) void appConnection.unlockConnect();
    if (web) void appConnection.webResume();
  })();
}
