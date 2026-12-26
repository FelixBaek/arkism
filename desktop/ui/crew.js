import { createCrewVocabulary } from "./modules/crewVocabulary.mjs";
import { createCrewModel } from "./modules/crewModel.mjs";
import { createCrewExecution } from "./modules/crewExecution.mjs";
import { createCrewSchedule } from "./modules/crewSchedule.mjs";
import { createCrewEditor, draftPrompt } from "./modules/crewEditor.mjs";
import { createCrewNodes } from "./modules/crewNodes.mjs";
import { createCrewReview } from "./modules/crewReview.mjs";
import { createCrewRunView, plainRunError } from "./modules/crewRunView.mjs";
import { createCrewPersonas } from "./modules/crewPersonas.mjs";
import { createCrewWorkers } from "./modules/crewWorkers.mjs";
import { flowItems, flowAlias } from "./modules/flowCatalog.mjs";
import { createFlowHistory, flowNeedsDecision } from "./modules/flowHistory.mjs";
import { createFlowUsage } from "./modules/flowUsage.mjs";
// FLOW keeps role, team and workflow definitions intact and presents their existing editors in one catalogue.
// app.js passes the shared helpers in once; this file owns the list, the detail panel, the settings window, the
// graph editor (with the one-step simple view and the structure review) and the run view.
// A one-node run takes JSON (an object or a list) as is, so a loop or code node can be tried on real structure.
function runInput(text, only) {
  if (only && /^[[{]/.test((text || "").trim())) {
    try { return JSON.stringify(JSON.parse(text)); } catch { /* not JSON: send it as a request text */ }
  }
  return JSON.stringify({ request: text || "" });
}
export const createCrew = (ctx) => {
  // 팀 이름(데이터)과 화면 문구가 한 줄에 섞일 때: 줄은 raw로 두고 문구만 만들 때 번역한다.
  const raw = (n) => { n.setAttribute("data-no-i18n", ""); return n; };
  const tr = (s) => (window.ArkismI18n ? window.ArkismI18n.translate(s) : s);
  const { state, $, el, icon, button, segment, render, request, query, notice, detailShell, section, copyButton, markSelected, ago, models } = ctx;
  const kit = window.ArkismAssist(ctx);
  const pins = window.ArkismPins?.(ctx);
  const crewVocabulary = createCrewVocabulary({

  });


  // ---------------------------------------------------------------- data
  const items = () => state.data.crew || [];
  // A workflow an agent works by belongs to that agent: no $ call, and no place in 자동화.
  const ownerOf = (w) => items().find((r) => r.crew.type === "agent" && r.crew.workflow && r.crew.workflow.replace(/^\$/, "") === w.crew.handle);
  const allWorkflows = () => items().filter((r) => r.crew.type === "workflow");
  const workflows = () => allWorkflows().filter((r) => !ownerOf(r));
  const flows = () => flowItems(items());
  const personas = () => items().filter((r) => r.crew.type === "persona");
  // template: a saved agent definition (instructions·model·effort·skills). 새 워크플로우 can start from one.
  const templates = () => items().filter((r) => r.crew.type === "template");
  const byId = (id) => items().find((r) => r.id === id);
  const flowHistory = createFlowHistory({ state, el, button, request, query, notice, ago, go: ctx.go, span: spanText });
  const byHandle = (h) => workflows().find((r) => r.crew.handle === (h || "").replace(/^\$/, ""));
  async function reload(selectId) {
    state.data.crew = (await request(`/v1/crew?${query()}`)).items || [];
    if (selectId !== undefined) state.selected = selectId ? `crew:${selectId}` : null;
    render();
    if (crewWorkers.wk.pop?.dialog.open) crewWorkers.wk.redraw?.(); // an open expert popup lists the workflow just made (render skips it)
  }
  const ERRORS = {
    secret_detected: "키나 토큰처럼 보이는 값이 있어 저장하지 않았어요. 키는 설정 › 에이전트에 넣어 주세요.",
    invalid_request: "빈 칸이나 형식을 확인해 주세요. @이름은 띄어쓰기 없이 글자·숫자·_·-만 써요. 앞으로 가는 선이 원을 이루면 저장되지 않아요(되돌아가는 선은 횟수를 정해요).",
    revision_conflict: "다른 곳에서 먼저 고쳤어요. 닫고 다시 열어 주세요.",
    handle_taken: "이미 쓰는 이름이에요. 다른 이름을 써 주세요."
  };
  const errorText = (e) => ERRORS[e.message] || (e.message === "HTTP 409" ? ERRORS.handle_taken : `저장하지 못했어요 (${globalThis.ArkismFailure.words(e)}).`);
  async function save(rec, crew) {
    if (rec) return request(`/v1/crew/${encodeURIComponent(rec.id)}`, { method: "POST", body: JSON.stringify({ scope: state.scope, expected_revision: rec.revision, crew }) });
    return request("/v1/crew", { method: "POST", body: JSON.stringify({ scope: state.scope, crew }) });
  }
  // 웹훅 주소·토큰: the owner asks the server once; the token is shown here to copy, never kept in the app.
  function hookPanel(rec) {
    const box = el("div", "wf-hook");
    if (!rec?.id) { box.append(el("small", "dim", "저장하고 나면 주소와 토큰이 생겨요.")); return box; }
    const show = button("주소·토큰 보기", "small", "link", async () => {
      show.disabled = true;
      try {
        const h = await request(`/v1/crew/${encodeURIComponent(rec.id)}/hook`, { method: "POST", body: JSON.stringify({ scope: state.scope }) });
        const row = (label, value) => { const r = el("div", "wf-hook-row"); r.append(el("small", "dim", label), el("code", "mono", value), copyButton(value)); return r; };
        box.replaceChildren(row("주소 (POST)", h.url), row(`토큰 · 헤더 ${h.header}`, h.token),
          el("small", "dim", h.this_pc_only ? "이 주소는 이 PC 안에서만 열려요. 다른 서비스에서 부르려면 서버에 연결해 주세요." : "토큰은 비밀번호처럼 다뤄 주세요. 보낼 때 위 헤더에 넣어요."));
      } catch (e) {
        show.disabled = false;
        notice(e.message === "access_denied" || e.message === "HTTP 403" ? "주소와 토큰은 이 Arkism의 주인만 볼 수 있어요." : "주소를 받지 못했어요. 잠시 뒤 다시 눌러 주세요.");
      }
    });
    box.append(show);
    return box;
  }
  async function quickSave(rec, patch, okText) {
    try {
      const saved = await save(rec, { ...rec.crew, ...patch });
      Object.assign(rec, saved);
      if (okText) notice(okText);
      render(false);
      renderDetail();
    } catch (e) {
      notice(errorText(e));
    }
  }
  // 지우기: 정의를 영구히 지운다(지난 실행 기록은 남음). 보관과 달리 되돌릴 수 없어 이름을 한 번 더 묻는다.
  async function remove(rec) {
    const name = rec.crew?.name || "";
    if (!await ask(`'${name}' 워크플로우를 지울까요? 되돌릴 수 없어요. (지난 실행 기록은 남아요)`)) return false;
    try {
      await request(`/v1/crew/${encodeURIComponent(rec.id)}`, { method: "DELETE", body: JSON.stringify({ scope: state.scope, expected_revision: rec.revision }) });
      notice("지웠어요.");
      await reload(null);
      return true;
    } catch (e) {
      notice(errorText(e));
      return false;
    }
  }
  async function archive(rec) {
    if (!await ask(`'${rec.crew?.name || "이 워크플로우"}'를 보관할까요? 목록에서 사라지고 일정·웹훅도 멈춰요. 실행 기록은 남아요.`)) return;
    try {
      await request(`/v1/crew/${encodeURIComponent(rec.id)}`, { method: "POST", body: JSON.stringify({ scope: state.scope, expected_revision: rec.revision, archive: true }) });
      notice("보관했어요. 기록은 남아 있어요.");
      await reload(null);
    } catch (e) {
      notice(errorText(e));
    }
  }
  const crewModel = createCrewModel({
    get byId() { return byId; },
    get IS_AI() { return crewVocabulary.IS_AI; },
    get NODES() { return crewVocabulary.NODES; },
    get PORTS() { return crewVocabulary.PORTS; },
    get state() { return state; }
  });

  const crewExecution = createCrewExecution({
    get notice() { return notice; },
    get request() { return request; },
    get runInput() { return runInput; },
    get state() { return state; },
    get stepCount() { return crewModel.stepCount; },
    get upstream() { return crewModel.upstream; }
  });


  // ---------------------------------------------------------------- small builders
  function kv(rows) {
    const t = el("div", "crew-kv");
    for (const [k, v, aside] of rows) {
      if (v === null || v === undefined || v === "") continue;
      const r = el("div", "crew-kv-row");
      const val = el("div", "crew-kv-val");
      val.append(...(Array.isArray(v) ? v : [v]));
      r.append(el("span", "crew-kv-key", k), val);
      if (aside) r.append(aside);
      t.append(r);
    }
    return t;
  }
  function switchEl(on, label, onFlip) {
    const s = el("button", "switch");
    s.type = "button";
    s.setAttribute("role", "switch");
    s.setAttribute("aria-checked", String(!!on));
    s.setAttribute("aria-label", label);
    s.append(el("i"));
    s.addEventListener("click", (e) => { e.stopPropagation(); onFlip(!on); });
    return s;
  }
  function field(label, input, hint) {
    const f = el("label", "field", label);
    f.append(input);
    if (hint) f.append(el("small", "dim", hint));
    return f;
  }
  function input(value, attrs = {}) {
    const i = el(attrs.tag || "input", attrs.cls || "");
    if (attrs.tag === "textarea") i.rows = attrs.rows || 4;
    for (const [k, v] of Object.entries(attrs)) if (!["tag", "cls", "rows"].includes(k)) i[k] = v;
    i.value = value ?? "";
    return i;
  }
  function select(options, value) {
    const s = el("select");
    for (const [k, label] of options) { const o = el("option", "", label); o.value = k; o.selected = k === value; s.append(o); }
    return s;
  }
  function modelInput(value, placeholder = "deepseek-v4-flash", list = "crew-models") {
    const i = input(value, { maxLength: 80, placeholder });
    i.setAttribute("list", list);
    return i;
  }
  // The same live list as a plain choice (자동화 팝업, 그래프 노드): "" = the fallback, then the models grouped
  // like 설정 › 역할별 모델 (logo, Max·Pro·API, input kind). The value is the plain model name; a saved model off the list stays choosable.
  function modelSelect(value, emptyLabel) {
    const s = select([["", emptyLabel]], value || "");
    // Not connected models wait behind 「연결 안 된 모델도 보기」 (model-pick.js); no jump to 설정 from here: it would drop the unsaved editor.
    return globalThis.ArkismModelPick.fill(s, models?.enabledByProvider?.() || [], { current: value || "", valueFor: (p, m) => m, group: models.modelGroup });
  }
  // only: keep the models this returns true for (the 이미지 picker lists vision models only).
  function modelList(id = "crew-models", only = null) {
    const dl = el("datalist");
    dl.id = id;
    // Grouped by provider, the provider's logo before its name; each model says on the right what it takes in. The server keeps a plain model name (no provider), so a name offered by several providers
    // says so on every copy: picking either saves the same name, and the runner picks the CLI from the name.
    // One group per way a provider is connected (Max·Pro·API, as in 설정 › 역할별 모델).
    const byProvider = (models?.enabledByProvider?.() || []).filter((p) => p.usable !== false); // a typed name still works for the rest
    const where = new Map();
    for (const p of byProvider) for (const m of p.models) where.set(m, [...new Set([...(where.get(m) || []), p.name])]);
    for (const p of byProvider) for (const m of p.models) {
      if (only && !only(m)) continue;
      const o = el("option");
      o.value = m;
      o.label = where.get(m).join(" · "); // 1209:68243: every row names its provider; a model on several routes lists them all
      o.dataset.group = p.name;
      o.dataset.groupIcon = p.id;
      o.dataset.groupBadges = o.dataset.badges = p.badges.join(",");
      o.dataset.tag = tr(window.ArkismBrand?.kindLabel(m) || "");
      dl.append(o);
    }
    return dl;
  }
  const crewSchedule = createCrewSchedule({

  });


  // ---------------------------------------------------------------- list (v4 · 198:286)
  // A small mark for a model: the maker's logo when the app has one, otherwise a robot.
  function modelMark(model) {
    const m = (model || "").toLowerCase();
    const box = el("span", "wf-mark");
    box.append(window.ArkismBrand?.mark(m) || icon(m === "auto" ? "sparkle" : "robot"));
    return box;
  }
  // 전문가 아바타 (Figma 아바타 635:57217): a preset drawing on one of the server's background colours
  // (crewAvatarBgs in internal/memory/crew.go); without one the model mark stands in.
  const AVATAR_BGS = [["cream", "크림"], ["sand", "모래"], ["tan", "황토"], ["rose", "장미"], ["lilac", "라일락"], ["sky", "하늘"], ["mint", "민트"], ["sage", "세이지"]];
  const AVATARS = ("001 005 006 007 011 014 015 016 019 021 026 027 032 034 039 042 043 044 048 050 051 054 057 061 062 063 064 069 071 072 " +
    "075 078 080 084 087 091 092 093 094 097 098 101 102 103 104 105 106 107 108 109 110 111 112 113 114 115 116 117 118 119 120 121 122 123 124 " +
    "125 126 127 128 129 130 131 132 133 134 135 136 137 138 139 140 141 142 143 144 145 146 147 148 149 150 151 152 153 154 155 156 157 158 159").split(" ");
  const validAvatar = (a) => !!a && AVATARS.includes(a.art) && AVATAR_BGS.some(([k]) => k === a.bg);
  function faceImg(art, bg) {
    const box = el("span", "wf-mark wk-face");
    box.style.setProperty("--face-bg", `var(--avatar-${bg})`);
    const img = el("img");
    img.src = `img/avatars/${art}.png`;
    img.alt = "";
    box.append(img);
    return box;
  }
  const avatarMark = (x) => validAvatar(x?.avatar) ? faceImg(x.avatar.art, x.avatar.bg) : modelMark(x?.model);
  // Resolves to {art, bg}, null to clear, or undefined when cancelled.
  function pickAvatar(cur) {
    return new Promise((resolve) => {
      const dlg = el("dialog", "crew-dialog wk-face-dialog");
      const form = el("form");
      form.method = "dialog";
      const pick = { art: validAvatar(cur) ? cur.art : AVATARS[0], bg: validAvatar(cur) ? cur.bg : "cream" };
      const radio = (name, value, label, on) => {
        const opt = el("label", `wk-face-opt ${name}`);
        const r = el("input");
        r.type = "radio";
        r.name = name;
        r.value = value;
        r.checked = on;
        r.setAttribute("aria-label", label);
        r.addEventListener("change", () => { pick[name] = value; if (name === "bg") grid.style.setProperty("--face-bg", `var(--avatar-${value})`); });
        opt.append(r);
        return opt;
      };
      const bgs = el("div", "wk-face-bgs");
      bgs.setAttribute("role", "radiogroup");
      bgs.setAttribute("aria-label", "배경색");
      for (const [k, label] of AVATAR_BGS) {
        const o = radio("bg", k, label, k === pick.bg);
        o.style.setProperty("--face-bg", `var(--avatar-${k})`);
        bgs.append(o);
      }
      const grid = el("div", "wk-face-grid");
      grid.setAttribute("role", "radiogroup");
      grid.setAttribute("aria-label", "아바타");
      grid.style.setProperty("--face-bg", `var(--avatar-${pick.bg})`);
      for (const n of AVATARS) {
        const o = radio("art", n, `아바타 ${n}`, n === pick.art);
        const img = el("img");
        img.src = `img/avatars/${n}.png`;
        img.alt = "";
        img.loading = "lazy";
        o.append(img);
        grid.append(o);
      }
      const body = el("div", "dialog-body");
      body.append(bgs, grid);
      const head = el("div", "dialog-head");
      head.append(el("h2", "", "아바타 고르기"));
      const foot = el("div", "dialog-foot");
      const clear = button("모델 아이콘 쓰기", "ghost");
      clear.type = "submit";
      clear.value = "clear";
      clear.classList.add("wk-face-clear");
      const cancel = button("취소", "ghost");
      cancel.type = "submit";
      cancel.value = "cancel";
      const ok = button("고르기", "primary");
      ok.type = "submit";
      ok.value = "ok";
      foot.append(clear, cancel, ok);
      form.append(head, body, foot);
      let answer;
      form.addEventListener("submit", (e) => { const v = e.submitter?.value; answer = v === "ok" ? { ...pick } : v === "clear" ? null : undefined; });
      dlg.append(form);
      dlg.addEventListener("close", () => { dlg.remove(); resolve(answer); });
      document.body.append(dlg);
      dlg.showModal();
      (grid.querySelector("input:checked") || grid.querySelector("input")).focus();
      grid.querySelector("input:checked")?.closest("label").scrollIntoView({ block: "center" });
    });
  }
  // The latest runs of every workflow, for the approvals card on top (a workflow's own runs are in its popup's 기록 tab).
  let recent = null;
  let recentBusy = false;
  let waiting = [];
  async function loadRecent() {
    if (recentBusy) return;
    recentBusy = true;
    // Waiting runs come on their own (status=waiting): an approval older than the latest 30 runs still asks.
    const [all, wait] = await Promise.all([
      request(`/v1/crew/runs?${query({ limit: 30 })}`).then((r) => r.items || [], () => null),
      request(`/v1/crew/runs?${query({ status: "waiting", limit: 100 })}`).then((r) => r.items || [], () => null)]);
    recent = all || recent || [];
    waiting = wait || [];
    recentBusy = false;
    if (state.view === "crew") { drawCards(); drawWaiting(); }
  }
  const waitingRuns = () => {
    const seen = new Set();
    return [...waiting, ...(recent || [])].filter((x) => x.crew_run?.status === "waiting" && flowNeedsDecision(x.crew_run.waiting) && !seen.has(x.id) && seen.add(x.id));
  };
  // The card's ring: an answer it waits for, else its latest run (recent is newest first). No ring when idle.
  const runState = (id) => {
    if (waitingRuns().some((x) => x.crew_run.crew_id === id)) return " run-waiting";
    const last = (recent || []).find((x) => x.crew_run?.crew_id === id)?.crew_run?.status;
    return last === "running" ? " run-running" : last === "failed" ? " run-failed" : "";
  };
  // A ring alone is easy to miss and says nothing to a screen reader: a waiting card also says it in words.
  const waitBadge = (id) => (waitingRuns().some((x) => x.crew_run.crew_id === id) ? [el("span", "flow-need", "확인 필요")] : []);
  function categories(list) {
    const counts = new Map();
    list.forEach((r) => { if (r.crew.category) counts.set(r.crew.category, (counts.get(r.crew.category) || 0) + 1); });
    return [...counts.entries()].sort((a, b) => a[0].localeCompare(b[0], "ko"));
  }
  const shownCards = () => flows().filter((r) => (state.crewCat === "all" || r.crew.category === state.crewCat) &&
    (!state.query || `${r.crew.name} ${r.crew.handle || ""} ${r.crew.role || ""}`.toLowerCase().includes(state.query)));
  // 자동화 상세·새로 만들기 팝업 (crew-automation.js): built on first use, once every helper below exists.
  let autoKit = null;
  const getAuto = () => (autoKit ||= window.ArkismAutomation({
    state, el, icon, button, notice, request, query, byId, kit, catMenu: ctx.catMenu, catChipBody: ctx.catChipBody, NODES: crewVocabulary.NODES, IS_AI: crewVocabulary.IS_AI, WORK: crewModel.WORK, UNTITLED, RUN_LABEL: crewExecution.RUN_LABEL,
    levels: crewModel.levels, nodeTitle: crewModel.nodeTitle, stepCount: crewModel.stepCount, isBack: crewModel.isBack, modelOf: crewModel.modelOf, modelMark, avatarMark, personas, agents: crewWorkers.agents, workflows, ownerOf, categories, ruleChecks: crewModel.ruleChecks, waitingRuns,
    plainRunError, cronText: crewSchedule.cronText, parseCron: crewSchedule.parseCron, scheduleAt: crewSchedule.scheduleAt, triggerText: crewSchedule.triggerText, when: crewSchedule.when, schedulePicker: crewSchedule.picker, DEFAULT_CRON: crewSchedule.DEFAULT_CRON, hookPanel, switchEl, copyButton, coverCredit, coverPicker, input, select, modelInput, modelSelect, freeHandle, layoutGraph, defaultGraph: crewModel.defaultGraph,
    save, reload, archive, remove, errorText, openRunResult: flowHistory.openResult, startRun: crewExecution.startRun, decide: crewExecution.decide, stopRun: crewExecution.stopRun, askTask: crewRunView.askTask, openGraph: crewEditor.openGraph, runRequest, readable, nodeDur: crewRunView.nodeDur, spanText, runMs, runTookText: runTook, ago,
    flowUsage: createFlowUsage({ el, request, query, ask: (text) => ask(text), notice, startRun: crewExecution.startRun, runRequest }),
    duplicate: (r) => dupButton(r).click(),
    flowAlias: (crew) => flowAlias({ crew }, items()),
    refreshRuns: async () => { recent = null; await loadRecent(); },
    openSettingsNew: () => openSettings(null),
    openSettings: (r) => openSettings(r),
    openAutomation: (id, tab) => { const r = byId(id); if (r) getAuto().open(r, tab); },
    afterClose: () => { markSelected(); if (state.view === "crew") drawCards(); }
  }));
  function renderList() {
    const all = flows();
    const cats = categories(all);
    if (state.crewCat !== "all" && !cats.some(([c]) => c === state.crewCat)) state.crewCat = "all";
    // 검색 | 실행 방식 · 카테고리 · 새 워크플로우: one bar (the search box here and the one on top share state.query)
    $("#app").classList.add("wide"); // the card opens a popup: no side panel
    const bar = el("div", "wf-bar auto-bar-top");
    const search = el("label", "search wf-search");
    const q = el("input");
    q.type = "search";
    q.placeholder = "검색";
    q.setAttribute("aria-label", "워크플로우 검색");
    q.value = $("#search")?.value || "";
    q.addEventListener("input", () => {
      state.query = q.value.trim().toLowerCase();
      if ($("#search")) $("#search").value = q.value;
      drawCards();
    });
    search.append(icon("magnifying-glass"), q);
    // 모든 카테고리 dropdown (1424:2375); each item is the category's icon + tag, as on the cards
    const cat = el("button", "wf-select wf-cat-btn");
    cat.type = "button";
    cat.setAttribute("aria-haspopup", "menu");
    cat.setAttribute("aria-label", "카테고리");
    const catLabel = () => state.crewCat === "all" ? [el("span", "", "모든 카테고리")] : [icon(ctx.catIcon(state.crewCat)), raw(el("span", "", state.crewCat))];
    cat.replaceChildren(...catLabel());
    cat.addEventListener("click", () => {
      const doc = cat.ownerDocument;
      doc.querySelector(".cat-menu")?.remove();
      const m = el("div", "cat-menu wf-cat-menu");
      m.setAttribute("role", "menu");
      const away = (e) => { if (!m.contains(e.target) && !cat.contains(e.target)) close(); };
      const close = (refocus) => { m.remove(); doc.removeEventListener("pointerdown", away, true); if (refocus) cat.focus(); };
      for (const [key, n] of [["all"], ...cats]) {
        const b = el("button", `cat-menu-item${key === state.crewCat ? " on" : ""}`);
        b.type = "button";
        b.setAttribute("role", "menuitemradio");
        b.setAttribute("aria-checked", String(key === state.crewCat));
        if (key === "all") b.append(icon("squares-four"), el("span", "", "모든 카테고리"));
        else { const tag = el("span", "wf-chip"); tag.append(icon(ctx.catIcon(key)), raw(el("span", "", key))); b.append(tag, el("output", "", String(n))); }
        b.addEventListener("click", () => { close(true); state.crewCat = key; state.selected = null; cat.replaceChildren(...catLabel()); drawCards(); });
        m.append(b);
      }
      m.addEventListener("keydown", (e) => {
        if (e.key === "Escape") { e.preventDefault(); close(true); return; }
        const step = { ArrowDown: 1, ArrowUp: -1 }[e.key];
        if (!step) return;
        e.preventDefault();
        const bs = [...m.querySelectorAll("button")], i = bs.indexOf(doc.activeElement);
        bs[(i + step + bs.length) % bs.length].focus();
      });
      doc.body.append(m);
      const r = cat.getBoundingClientRect();
      m.style.top = `${r.bottom + 4}px`;
      m.style.left = `${Math.max(8, Math.min(r.right - m.offsetWidth, doc.defaultView.innerWidth - m.offsetWidth - 8))}px`;
      doc.addEventListener("pointerdown", away, true);
      (m.querySelector(".on") || m.querySelector("button"))?.focus();
    });
    if (!cats.length) cat.hidden = true; // no category yet: nothing to choose
    bar.append(search, el("span", "grow"), cat, button("+ 새 워크플로우", "primary", null, openFlowCreate));
    $("#controls").replaceChildren(bar);
    $("#chips").replaceChildren();
    $("#stats").replaceChildren();
    const main = $("#table");
    main.className = "wf-main";
    main.replaceChildren(el("div", "wf-grid"));
    drawWaiting();
    drawCards();
    void loadRecent();
  }
  // A run waiting for an answer rings its card and says 확인 필요 (runState, waitBadge); the answer buttons sit in its popup.
  function drawWaiting() {
    const box = $("#stats");
    if (!box || state.view !== "crew") return;
    const out = [];
    box.replaceChildren(...out);
  }
  function drawCards() {
    const grid = $("#table .wf-grid");
    if (!grid) return;
    const cards = shownCards();
    grid.replaceChildren(...(cards.length || !state.data.crew ? cards.map(flowCard) : [emptyList()]));
    markSelected();
  }
  // A fresh install has no workflow: one line of what to do and one button, the line handed to 노드 짜기.
  // With workflows but a filter that hides them all, the one button clears the filter.
  function emptyList() {
    const box = el("div", "wf-empty-list");
    if (flows().length) {
      box.append(el("strong", "", "조건에 맞는 워크플로우가 없어요"), button("필터 지우기", "", null, () => { Object.assign(state, { query: "", crewCat: "all" }); render(false); }));
      return box;
    }
    const q = input("", { maxLength: 500, placeholder: "예: 매일 아침 9시에 열린 PR을 요약해서 텔레그램으로 보내 줘" });
    q.setAttribute("aria-label", "하고 싶은 일");
    const go = () => {
      const text = q.value.trim();
      openFlowCreate();
      if (!text) return;
      crewEditor.ed.draftText = text;
      void crewEditor.draftNodes();
    };
    q.addEventListener("keydown", (e) => { if (e.key === "Enter" && !e.isComposing) go(); });
    const row = el("div", "wf-empty-row");
    row.append(q, button("만들기", "primary", null, go));
    box.append(el("strong", "", "아직 워크플로우가 없어요"), el("p", "", "하고 싶은 일을 한 줄 적으면 AI가 단계를 짜요. 비워 두고 누르면 빈 편집기가 열려요."), row);
    return box;
  }
  // run: a FLOW run to show in its 기록 (a workflow opens it directly; an agent or team lists it under 부른 실행 결과)
  function openFlow(rec, run = null) {
    rec = (rec.crew.type === "workflow" && ownerOf(rec)) || rec; // an agent's own workflow opens in that agent, where its steps are edited
    if (rec.crew.type === "workflow") { getAuto().open(rec, run ? "history" : undefined, run); return; }
    window.dispatchEvent(new CustomEvent(rec.crew.type === "team" ? "arkism:open-team" : "arkism:open-expert", { detail: { id: rec.id, over: true, ...(run ? { tab: "history" } : {}) } }));
  }
  // Card (1478:12809 · 1486:381): one card for an agent, a team and a workflow. A photo under a shade (the default one
  // without a cover), who takes part top-left, how it starts and 확인 필요 top-right, @이름 above the name at the bottom.
  const DEFAULT_COVER = "img/flow-cover.webp";
  function participants(x) {
    if (x.type === "agent") return [x];
    const team = (t) => (t?.members || []).map((m) => m.agent_id);
    const ids = x.type === "team" ? team(x) : (x.graph?.nodes || []).flatMap((n) => (n.type === "expert" ? [n.config?.expert] : n.type === "team" ? team(byId(n.config?.team)?.crew) : []));
    return [...new Set(ids)].map((id) => byId(id)?.crew).filter((c) => c?.type === "agent").slice(0, 4);
  }
  function flowCard(rec) {
    const x = rec.crew;
    const id = `crew:${rec.id}`;
    const card = raw(el("button", `crew-card workflow wf-card flow-card has-cover${x.enabled === false ? " flow-disabled" : ""}${state.selected === id ? " selected" : ""}${runState(rec.id)}`));
    card.type = "button";
    card.dataset.id = id;
    card.dataset.flowKind = x.type;
    card.title = [x.name, flowAlias(rec, items()), x.enabled === false ? tr("꺼짐") : ""].filter(Boolean).join(" · ");
    coverImg(card, x.cover?.url ? x.cover : { url: DEFAULT_COVER }, (img) => { if (!img.src.endsWith(DEFAULT_COVER)) img.src = DEFAULT_COVER; });
    const top = el("div", "crew-cover-top");
    const faces = el("div", "flow-faces");
    for (const p of participants(x)) faces.append(avatarMark(p));
    // 실행 방식: an agent that works by its own workflow starts the way that workflow does.
    const w = x.type === "workflow" ? x : x.type === "agent" && x.workflow ? allWorkflows().find((r) => r.crew.handle === x.workflow.replace(/^\$/, ""))?.crew : null;
    const kind = w?.trigger?.kind === "schedule" ? "스케줄" : w?.trigger ? "웹훅" : "직접 실행";
    const when = w?.trigger && !w.enabled ? `${kind} · 꺼짐` : kind;
    const badge = el("span", `wf-card-when${w && crewSchedule.triggered(w) && w.trigger.kind === "schedule" ? " on" : ""}`);
    badge.title = w?.trigger ? crewSchedule.triggerText(w) : when;
    badge.append(el("i"), el("span", "", when));
    top.append(faces, badge, ...waitBadge(rec.id));
    card.append(top, raw(el("code", "flow-alias", flowAlias(rec, items()))), raw(el("strong", "crew-cover-title", x.name)));
    card.addEventListener("click", () => { state.selected = id; markSelected(); openFlow(rec); });
    card.ctxItems = () => [{ label: "열기", run: () => card.click() }, { label: "@이름 복사", off: !x.handle, run: () => Promise.resolve().then(() => card.ownerDocument.defaultView.navigator.clipboard.writeText(flowAlias(rec, items()))).then(() => notice("복사했어요."), () => notice("복사하지 못했어요.")) }];
    return card;
  }
  // 1511:4650: 「+ 새 워크플로우」 opens the graph editor on 직접 부르기 → AI 작업 → 결과; the name is asked on the first save.
  function openFlowCreate() {
    crewEditor.openGraph({ id: "", revision: 0, crew: { type: "workflow", name: "", handle: "", role: "", category: "", model: "", enabled: false } });
  }
  // 노드 짜기 (1511:4650): the AI rewrites the editor graph from one line. AI steps are AI 작업 nodes with the model on auto.
  async function draftGraph(text, cur) {
    // the workflow being edited is not offered to itself (a subflow cannot call its own workflow)
    const prompt = draftPrompt(text, cur, workflows().filter((w) => w.id !== crewEditor.ed.rec?.id));
    const a = await kit.assist("build", prompt, { purpose: "workflow" });
    if (a.status !== "done") throw new Error(kit.assistError(a));
    const j = kit.parseJSON(a.output);
    const g = j?.graph;
    if (!Array.isArray(g?.nodes) || !g.nodes.length) throw new Error(j?.ask ? String(j.ask).slice(0, 300) : "AI 답을 읽지 못했어요. 다시 눌러 주세요.");
    g.edges = Array.isArray(g.edges) ? g.edges : [];
    const callable = workflows().filter((w) => w.id !== crewEditor.ed.rec?.id).map((w) => w.crew.handle);
    for (const n of g.nodes) {
      if (n?.type === "expert" || n?.type === "ai_once") n.type = "ai"; // the prompt asks for neither
      // a subflow to a workflow that does not exist (or this one) cannot be saved: it becomes an AI step with its task
      if (n?.type === "subflow") {
        const h = String(n.config?.workflow || "").replace(/^[$@]/, "");
        if (callable.includes(h)) n.config = { workflow: h, task: n.config?.task || "{{input}}" };
        else Object.assign(n, { type: "ai", config: { goal: String(n.config?.task || n.title || "") } });
      }
    }
    const next = placeDraft(layoutGraph(g), cur);
    for (const n of next.nodes) if (n.type === "ai") { n.config.model ||= "auto"; n.config.access ||= "read"; }
    // 노드 짜기 also sets when it starts ("매일 아침 9시에 …"); a trigger the request did not give stays as it was.
    const t = j.trigger;
    const trigger = t?.kind === "schedule" && crewSchedule.parseCron(String(t.cron || "")) ? crewSchedule.scheduleAt(String(t.cron).trim())
      : t?.kind === "webhook" ? { kind: "webhook", label: String(t.label || "").slice(0, 60) } : t?.kind === "manual" ? { kind: "" } : undefined;
    return { graph: next, trigger };
  }
  function coverImg(card, cover, onFail = (img) => { img.remove(); card.classList.remove("has-cover"); }) {
    const img = el("img", "crew-cover-img");
    img.alt = "";
    img.loading = "lazy";
    img.src = cover.url;
    img.addEventListener("error", () => onFail(img));
    card.append(img);
  }
  const headActions = () => []; // 새 워크플로우 sits in the list's own bar

  // ---------------------------------------------------------------- 새 워크플로우: AI로 만들기 / 직접 만들기
  const UNTITLED = "제목 없음";
  function untitledHandle() {
    const taken = new Set(workflows().map((r) => r.crew.handle));
    let i = 1;
    while (taken.has(`제목없음${i}`)) i++;
    return `제목없음${i}`;
  }
  // A card with the gap after it, and a row of cards. The first row leaves room for the AI bar on top of the canvas.
  const CARD_W = 188, STEP_X = CARD_W + 67, ROW_Y = 190, TOP_Y = 160;
  // Steps before the first new one stay where they were. A new step and all after it go to the right of the step before
  // them, a row lower while that place is taken.
  function placeDraft(next, cur) {
    const old = new Map(cur.nodes.map((n) => [n.id, n]));
    const moved = new Set(next.nodes.filter((n) => !old.has(n.id)).map((n) => n.id));
    for (let size = -1; size !== moved.size;) { size = moved.size; for (const e of next.edges) if (!e.max && moved.has(e.from)) moved.add(e.to); }
    const placed = next.nodes.filter((n) => !moved.has(n.id));
    for (const n of placed) Object.assign(n, { x: old.get(n.id).x, y: old.get(n.id).y });
    for (const n of next.nodes.filter((x) => moved.has(x.id)).sort((a, b) => a.x - b.x)) {
      const before = placed.filter((p) => next.edges.some((e) => e.from === p.id && e.to === n.id));
      if (before.length) Object.assign(n, { x: Math.max(...before.map((p) => p.x)) + STEP_X, y: before[0].y });
      while (placed.some((p) => Math.abs(p.x - n.x) < CARD_W && Math.abs(p.y - n.y) < ROW_Y)) n.y += ROW_Y;
      placed.push(n);
    }
    return next;
  }
  // Nodes from the AI carry no place on the canvas: lay them out left to right by distance from the start.
  function layoutGraph(g) {
    // The server keeps node settings as text: numbers and lists from the AI become strings, unknown edge ends are dropped.
    g.nodes = g.nodes.filter((n) => n?.id && crewVocabulary.NODES[n.type]).slice(0, 100).map((n) => ({ id: String(n.id).slice(0, 40), type: n.type, title: String(n.title || crewVocabulary.NODES[n.type].label).slice(0, 80),
      config: Object.fromEntries(Object.entries(n.config || {}).slice(0, 20).map(([k, v]) => [k, typeof v === "string" ? v : JSON.stringify(v)])) }));
    const ids = new Set(g.nodes.map((n) => n.id));
    g.edges = g.edges.filter((e) => ids.has(e.from) && ids.has(e.to) && e.from !== e.to).map(({ from, to, port, max }) => ({ from, to, ...(port ? { port: String(port).slice(0, 20) } : {}), ...(max ? { max: Math.min(10, Number(max) || 0) } : {}) }));
    const depth = {};
    const roots = g.nodes.filter((n) => !g.edges.some((e) => e.to === n.id)).map((n) => n.id);
    const queue = (roots.length ? roots : [g.nodes[0]?.id]).filter(Boolean).map((id) => [id, 0]);
    while (queue.length) {
      const [id, d] = queue.shift();
      if (depth[id] !== undefined || d > g.nodes.length) continue;
      depth[id] = d;
      for (const e of g.edges) if (e.from === id) queue.push([e.to, d + 1]);
    }
    const rows = {};
    for (const n of g.nodes) {
      const d = depth[n.id] ?? 0;
      rows[d] = (rows[d] || 0) + 1;
      Object.assign(n, { x: 40 + d * STEP_X, y: TOP_Y + (rows[d] - 1) * ROW_Y, config: n.config || {} });
    }
    return g;
  }
  // A made-up @이름 keeps whole words up to about 12 Korean letters (24 Latin), so a long one-line name stays typeable.
  const HANDLE_WIDTH = 24;
  const width = (t) => [...t].reduce((n, ch) => n + (/[\u1100-\u11ff\u3130-\u318f\u4e00-\u9fff\uac00-\ud7af]/.test(ch) ? 2 : 1), 0);
  function shortHandle(name) {
    let h = "";
    for (const w of name.split(/\s+/)) {
      const part = w.replace(/[^\p{L}\p{N}_-]/gu, "");
      if (h && width(h + part) > HANDLE_WIDTH) break;
      h += part;
    }
    while (width(h) > HANDLE_WIDTH) h = [...h].slice(0, -1).join(""); // one word longer than the cap
    return h;
  }
  function freeHandle(name) {
    const h = name === UNTITLED ? "" : shortHandle(name);
    return h && !workflows().some((r) => r.crew.handle === h) ? h : untitledHandle();
  }
  // An untitled workflow gets its name·설명 from the AI once it has a few real steps.
  async function autoTitle(rec) {
    const steps = (rec.crew.graph?.nodes || []).filter((n) => !["start", "end", "schedule", "webhook"].includes(n.type));
    if (rec.crew.name !== UNTITLED || steps.length < 2) return;
    try {
      const a = await kit.assist("title", `Give this workflow a title and a one-line description.\nSteps: ${JSON.stringify(steps.map(({ type, title, config }) => ({ type, title, config }))).slice(0, 6000)}`, { purpose: "workflow" });
      if (a.status !== "done") return;
      const j = kit.parseJSON(a.output);
      const name = String(j?.name || "").trim().slice(0, 60);
      if (!name || name === UNTITLED) return;
      const cur = byId(rec.id) || rec;
      if (cur.crew.name !== UNTITLED) return; // the user named it meanwhile
      const handle = cur.crew.handle.startsWith("제목없음") ? freeHandle(name) : cur.crew.handle;
      const saved = await save(cur, { ...cur.crew, name, handle, role: cur.crew.role || String(j.role || "").slice(0, 200) });
      await reload();
      if (crewEditor.ed.rec?.id === saved.id) { crewEditor.ed.rec = byId(saved.id) || saved; drawGraph(); }
      notice(`AI가 제목을 '${name}'(으)로, 부르는 이름을 @${handle}로 붙였어요. 설정에서 바꿀 수 있어요.`);
    } catch { /* naming is best effort */ }
  }

  function runRequest(cr) {
    try { return JSON.parse(cr.input || "{}").request || ""; } catch { return ""; }
  }
  function spanText(ms) {
    const s = Math.max(0, Math.round(ms / 1000));
    if (s < 60) return `${s}초`;
    if (s < 3600) return `${Math.round(s / 60)}분`;
    return `${Math.floor(s / 3600)}시간 ${Math.round((s % 3600) / 60)}분`;
  }
  function runMs(run) {
    const ends = Object.values(run.crew_run?.nodes || {}).map((n) => n.finished_at).filter(Boolean).map((t) => new Date(t).getTime());
    return ends.length && run.created_at ? Math.max(...ends) - new Date(run.created_at).getTime() : 0;
  }
  const runTook = (run) => (runMs(run) ? spanText(runMs(run)) : "");

  // ---------------------------------------------------------------- detail (198:286 오른쪽)
  function renderDetail() {
    const r = state.selected?.startsWith("crew:") ? byId(state.selected.slice(5)) : null;
    if (!r || r.crew.type !== "workflow") return summary();
    workflowDetail(r);
  }
  function summary() {
    const body = detailShell("워크플로우");
    body.classList.add("wf-detail");
    const head = el("div", "wf-d-title");
    head.append(el("h2", "", "워크플로우"),
      el("p", "", "코딩 에이전트 채팅에 @이름을 치면 불러요. 부르면 실행기가 그래프대로 돌리고, 부른 자리에는 진행과 결과를 보고해요. AI 칸은 칸마다 정한 모델이 맡아요."));
    const s = section("지금");
    s.append(kv([["워크플로우", `${workflows().length}개`], ["일정·웹훅", `${workflows().filter((r) => crewSchedule.triggered(r.crew)).length}개 켜짐`], ["페르소나", `${personas().length}개 저장`], ["에이전트", `${crewWorkers.agents().length}명`]]));
    body.append(head, s, el("p", "meta", "카드를 누르면 여기서 실행하고 고쳐요."));
  }
  const dupButton = (r) => button("복제", "", null, () => {
    const copy = structuredClone(r.crew);
    copy.name = `${copy.name} 복사`.slice(0, 60);
    copy.handle = `${copy.handle}2`.slice(0, 40);
    copy.enabled = false;
    void openSettings(null, copy);
  });
  const linkBtn = (label, onClick) => { const b = el("button", "wf-link", label); b.type = "button"; b.addEventListener("click", onClick); return b; };
  function workflowDetail(r) {
    const x = r.crew;
    const body = detailShell("선택한 워크플로우");
    body.classList.add("wf-detail");
    const head = el("div", "wf-d-title");
    head.append(raw(el("h2", "", x.name)), raw(el("p", "", x.role || "")));
    const chips = el("div", "wf-chips");
    if (x.category) { const c = el("span", "wf-chip"); c.append(icon(ctx.catIcon(x.category)), raw(el("span", "", x.category))); chips.append(c); }
    const handle = el("span", "wf-chip mono", flowAlias(r, items()));
    chips.append(handle, copyButton(flowAlias(r, items())));
    head.append(chips);
    const credit = coverCredit(x);
    if (credit) head.append(credit);
    body.append(head);
    // 확인해 주세요: what the rule checks found, before anything else.
    const checks = crewModel.ruleChecks(x);
    const bad = checks.filter((c) => !c.ok);
    if (bad.length) {
      const card = el("div", "wf-attn small");
      const t = el("div", "");
      t.append(el("strong", "", `구조 검토 · 확인할 곳 ${bad.length}`));
      for (const c of bad) t.append(el("p", "", `${c.label}: ${c.detail}`));
      card.append(t, button("구조 검토", "", null, () => crewEditor.openGraph(r, { review: true })));
      body.append(card);
    }
    const runWrap = el("div", "");
    runWrap.hidden = true;
    const runBtn = button("실행", "primary", null, () => {
      runWrap.hidden = !runWrap.hidden;
      if (!runWrap.firstChild) runWrap.append(runBox(r));
      runWrap.querySelector("input")?.focus();
    });
    const acts = el("div", "crew-actions wf-acts");
    // An owned workflow runs only through its agent (@); the server refuses a manual run.
    if (!ownerOf(r)) acts.append(runBtn);
    acts.append(button("편집", "", null, () => crewEditor.openGraph(r)), dupButton(r), button("설정", "ghost", null, () => openSettings(r)), button("보관", "ghost", null, () => archive(r)));
    body.append(acts, runWrap);

    const run = section("실행", "실행기가 노드를 따라가요");
    const stops = el("div", "wf-chips");
    const backs = (x.graph?.edges || []).filter(crewModel.isBack);
    const chips2 = [x.limits?.max_minutes ? `${x.limits.max_minutes}분` : "", x.limits?.max_steps ? `단계 ${x.limits.max_steps}번` : "", backs.length ? `되돌아가기 ${Math.max(...backs.map((e) => e.max))}번` : ""].filter(Boolean);
    (chips2.length ? chips2 : ["정하지 않음"]).forEach((t) => stops.append(el("span", "wf-chip", t)));
    const next = x.trigger?.kind === "schedule" && x.enabled ? crewSchedule.nextOf(x.trigger) : null;
    const model = el("span", "wf-model");
    model.append(modelMark(x.model), el("span", "mono", x.model || "노드마다 정해요"));
    const trig = el("span", "", x.trigger ? crewSchedule.triggerText(x) : "없어요");
    const trigSub = el("small", "dim", x.trigger ? (x.enabled ? (next ? `다음 ${crewSchedule.when(next)}` : "켜져 있어요") : "꺼져 있어요") : "@이름·화면에서만 돌아요");
    run.append(kv([
      ["모델", [model, el("small", "dim", "워커 기본 모델")], linkBtn("바꾸기", () => openSettings(r))],
      ["멈추는 조건", stops, linkBtn("바꾸기", () => openSettings(r))],
      ["일정·웹훅", [trig, trigSub], x.trigger ? switchEl(x.enabled, "일정·웹훅 켜기", (on) => quickSave(r, { enabled: on })) : linkBtn("만들기", () => openSettings(r))]
    ]));
    if (x.trigger?.kind === "webhook") run.append(hookPanel(r));
    run.append(el("p", "meta", `코딩 에이전트 채팅에 ${flowAlias(r, items())}를 치면 그래프대로 돌고, 부른 자리에는 진행과 결과를 보고해요.`));
    body.append(run);

    const ais = crewModel.aiNodes(x.graph);
    if (ais.length) {
      const s = section("AI 노드", `${ais.length}개`);
      const list = el("div", "wf-rows");
      for (const n of ais) {
        const row = el("button", "wf-row");
        row.type = "button";
        row.title = "눌러서 이 노드 고치기";
        row.addEventListener("click", () => crewEditor.openGraph(r, { select: n.id }));
        const who = el("div", "");
        const persona = byId(n.config?.persona);
        const expert = n.type === "expert" ? byId(n.config?.expert) : null;
        const who0 = n.type === "expert" ? "전문가" : "에이전트";
        const kind = n.type === "ai_once" ? "한 번 묻기" : n.config?.collab === "on" ? `${who0} · 협업 워커 ${n.config?.max_workers || 5}` : who0;
        who.append(el("strong", "", crewModel.nodeTitle(n)), el("small", "", [kind, expert?.crew.name || persona?.crew.name].filter(Boolean).join(" · ")));
        row.append(expert ? avatarMark(expert.crew) : modelMark(crewModel.modelOf(n, x)), who, el("span", "mono dim", crewModel.modelOf(n, x)));
        list.append(row);
      }
      s.append(list);
      body.append(s);
    }
    const order = section("진행 순서", `${crewModel.stepCount(x.graph)}단계`);
    order.querySelector("h3").append(linkBtn("그래프로 편집", () => crewEditor.openGraph(r, { graphMode: true })));
    const ol = el("ol", "crew-steps wf-steps");
    const backTargets = new Set(backs.map((e) => e.to));
    crewModel.levels(x.graph).map((lv) => lv.filter(crewModel.WORK)).filter((lv) => lv.length).forEach((lv, i) => {
      const li = el("li", "crew-step");
      li.tabIndex = 0;
      li.title = "눌러서 이 단계 고치기";
      li.addEventListener("click", () => crewEditor.openGraph(r, { select: lv[0].id, graphMode: true }));
      li.addEventListener("keydown", (e) => { if (e.key === "Enter") crewEditor.openGraph(r, { select: lv[0].id, graphMode: true }); });
      const how = lv.length > 1 ? "동시에" : lv[0].type === "approval" ? "확인 후" : backTargets.has(lv[0].id) ? "↺ 되돌아올 수 있어요" : "";
      li.append(el("span", "mono", String(i + 1).padStart(2, "0")), el("strong", "", lv.map(crewModel.nodeTitle).join(" · ")));
      if (how) li.append(el("small", "", how));
      ol.append(li);
    });
    order.append(ol);
    body.append(order);
    if (!bad.length) {
      const ok = el("p", "wf-ok");
      ok.append(icon("check"), "규칙 검사를 모두 통과했어요 ·");
      ok.append(linkBtn("구조 검토", () => crewEditor.openGraph(r, { review: true })));
      body.append(ok);
    }
  }
  function runBox(rec) {
    const box = el("div", "try-box");
    const row = el("div", "try-row");
    const q = el("input");
    q.placeholder = `${flowAlias(rec, items())}에게 맡길 일…`;
    const go2 = el("button", "icon-btn");
    go2.type = "button";
    go2.setAttribute("aria-label", "실행");
    go2.append(icon("play"));
    const send = async () => {
      go2.disabled = true;
      const r = await crewExecution.startRun(rec, q.value.trim());
      go2.disabled = false;
      if (r) crewEditor.openGraph(rec, { run: r });
    };
    go2.addEventListener("click", send);
    q.addEventListener("keydown", (e) => { if (e.key === "Enter" && !e.isComposing) void send(); });
    row.append(q, go2);
    box.append(row);
    return box;
  }
  // A summary that is a node's JSON output reads as its answer text, not as raw JSON.
  function readable(text) {
    if (!text || !/^[[{]/.test(text.trim())) return text || "";
    try {
      const v = JSON.parse(text);
      const pick = (o) => (o && typeof o === "object" ? (typeof o.output === "string" ? o.output : typeof o.summary === "string" ? o.summary : typeof o.text === "string" ? o.text : null) : null);
      const direct = pick(v);
      if (direct) return direct.slice(0, 200);
      for (const x of Object.values(v || {})) { const t = typeof x === "string" && /^[[{]/.test(x) ? pick((() => { try { return JSON.parse(x); } catch { return null; } })()) : pick(x); if (t) return t.slice(0, 200); }
      return JSON.stringify(v).slice(0, 120);
    } catch { return text.slice(0, 200); }
  }
  function coverCredit(x) {
    const cv = x.cover;
    if (!cv) return null;
    const p = el("small", "crew-credit dim", "사진 ");
    const who = el("a", "", cv.author);
    who.href = cv.author_url;
    const site = el("a", "", "Unsplash");
    site.href = "https://unsplash.com/?utm_source=arkism&utm_medium=referral";
    for (const a of [who, site]) { a.target = "_blank"; a.rel = "noreferrer"; }
    p.append(who, " · ", site);
    return p;
  }

  // ---------------------------------------------------------------- 배경 사진 (03h): Unsplash through the server (the key stays on the server)
  // card() gives what the list card shows (name, role, category, meta) so the preview reads like the real card.
  function coverPicker(initial, hint, card) {
    let cover = initial || null;
    let page = 1;
    const wrap = el("div", "crew-cover-pick");
    const preview = el("div", "crew-cover-preview");
    const drawPreview = () => {
      preview.replaceChildren();
      const x = card();
      const mini = el("div", "crew-card wf-card wf-preview has-cover");
      if (cover) {
        const img = el("img", "crew-cover-img");
        img.alt = "";
        img.src = cover.thumb;
        mini.append(img);
      } else mini.append(el("span", "wf-preview-empty", "배경 없음"));
      const top = el("div", "crew-cover-top");
      if (x.category) { const c = el("span", "wf-chip"); c.append(icon(ctx.catIcon(x.category)), raw(el("span", "", x.category))); top.append(c); }
      const foot = el("div", "crew-cover-foot");
      foot.append(el("small", "wf-card-meta", x.meta || ""));
      mini.append(top, x.name ? raw(el("strong", "crew-cover-title", x.name)) : el("strong", "crew-cover-title", "이름"));
      if (x.role) mini.append(raw(el("p", "wf-card-role", x.role)));
      mini.append(foot);
      preview.append(mini);
      const credit = cover ? coverCredit({ cover }) : null;
      if (credit) preview.append(credit);
      clear.hidden = !cover;
    };
    const search = input(hint, { maxLength: 100, placeholder: "영어로 찾으면 더 많아요 (예: code, sunrise, desk)" });
    const go = button("찾기", "", "magnifying-glass", () => find(1));
    const clear = button("배경 빼기", "ghost small", null, () => { cover = null; drawPreview(); });
    const row = el("div", "crew-cover-search");
    row.append(search, go);
    const grid = el("div", "crew-cover-grid");
    const more = button("더 보기", "ghost small", null, () => find(page + 1));
    more.hidden = true;
    const status = el("small", "dim");
    search.addEventListener("keydown", (e) => { if (e.key === "Enter") { e.preventDefault(); void find(1); } });
    async function find(n) {
      const q = search.value.trim();
      if (!q) return;
      go.disabled = more.disabled = true;
      status.textContent = "찾는 중…";
      try {
        const res = await request(`/v1/unsplash/search?${query({ q, page: n })}`);
        page = n;
        if (n === 1) grid.replaceChildren();
        for (const ph of res.items) {
          const b = el("button", "crew-cover-thumb");
          b.type = "button";
          b.title = `${ph.alt || ""} · ${ph.author}`.replace(/^ · /, "");
          const img = el("img");
          img.alt = ph.alt || "";
          img.loading = "lazy";
          img.src = ph.thumb;
          b.append(img);
          b.addEventListener("click", () => {
            cover = { id: ph.id, url: ph.url, thumb: ph.thumb, author: ph.author, author_url: ph.author_url };
            grid.querySelectorAll(".on").forEach((x) => x.classList.remove("on"));
            b.classList.add("on");
            b.dataset.picked = "✓ 고름";
            drawPreview();
            request(`/v1/unsplash/photos/${encodeURIComponent(ph.id)}/use`, { method: "POST", body: JSON.stringify({ scope: state.scope }) }).catch(() => {});
          });
          grid.append(b);
        }
        status.textContent = grid.childElementCount ? "" : "맞는 사진이 없어요. 다른 말로 찾아 보세요.";
        more.hidden = page >= Math.min(res.total_pages || 1, 50); // the server stops at page 50
      } catch (e) {
        status.textContent = e.message === "dependency_unavailable"
          ? "사진 검색을 쓸 수 없어요. 서버에 Unsplash 키(MEMORY_UNSPLASH_ACCESS_KEY)가 있는지 확인해 주세요."
          : `찾지 못했어요 (${globalThis.ArkismFailure.words(e)}).`;
      } finally {
        go.disabled = more.disabled = false;
      }
    }
    const head = el("div", "crew-cover-head");
    const credits = el("div", "wf-preview-foot");
    credits.append(clear);
    head.append(preview, credits);
    wrap.append(row, status, grid, more);
    drawPreview();
    // side: the preview card and 배경 빼기, which the window shows in its right column (198:2952 · 198:3038).
    return { node: wrap, side: head, value: () => cover, refresh: drawPreview };
  }

  // ---------------------------------------------------------------- 새 워크플로우 · 설정 (03f · 03h)
  let dialog = null;
  // The editor's record after a save from it, then the 실행 that was waiting for that save.
  async function editorSaved(saved, msg) {
    await reload();
    crewEditor.ed.rec = byId(saved.id) || saved;
    crewEditor.ed.dirty = false;
    drawGraph();
    notice(msg);
    if (crewEditor.ed.runAfterSave) { crewEditor.ed.runAfterSave = false; await crewRunView.runFromEditor(); }
  }
  // First save of a new workflow from the editor: only the name, filled from the one line given to 노드 짜기. The graph and
  // its start come from the editor, the rest from the defaults; all of it stays editable later in 워크플로우 설정.
  async function nameNewFlow(crew) {
    const line = (crewEditor.ed.draftText || "").trim();
    const answer = await askText("이 워크플로우 이름을 정해 주세요\n목록에 크게 보이고, 코딩 에이전트 채팅에서 @이름으로 불러요. 나머지는 나중에 설정에서 바꿀 수 있어요.", line.slice(0, 60),
      { okLabel: crewEditor.ed.runAfterSave ? "저장하고 실행" : "저장", primary: true });
    if (answer === null) { crewEditor.ed.runAfterSave = false; return; }
    const name = answer.trim().slice(0, 60) || UNTITLED; // left empty: the AI names it once it has a few steps (autoTitle)
    try {
      const saved = await save(null, { ...crew, type: "workflow", name, handle: freeHandle(name), graph: crewEditor.ed.graph });
      await editorSaved(saved, "만들었어요. 설명·모델·배경 사진은 워크플로우 설정에서 바꿔요.");
    } catch (x) { crewEditor.ed.runAfterSave = false; notice(errorText(x)); }
  }
  function openSettings(rec, preset, fromEditor = false, startWith = "") {
    if (!rec && fromEditor) return nameNewFlow(preset);
    dialog?.remove();
    const base = preset || rec?.crew || { type: "workflow", name: "", handle: "", role: "", category: "", model: "", enabled: false };
    const c = structuredClone(base);
    dialog = el("dialog", "crew-dialog wf-dialog wf-settings");
    const form = el("form");
    form.method = "dialog";
    const head = el("div", "dialog-head");
    const ht = el("div", "");
    ht.append(el("h2", "", rec ? `${c.name} 고치기` : "새 워크플로우"), el("p", "", "키·토큰은 넣지 마세요. 키는 설정 › 에이전트에 넣어요."));
    const close = el("button", "icon-btn plain");
    close.value = "cancel";
    close.setAttribute("aria-label", "닫기");
    close.append(icon("x"));
    head.append(ht, close);
    const bodyEl = el("div", "dialog-body");
    const err = el("p", "form-error");
    err.setAttribute("role", "alert");
    const name = input(c.name, { required: true, maxLength: 60 });
    const handle = input(c.handle, { required: true, maxLength: 40, pattern: "[\\p{L}\\p{N}_\\-]{1,40}", placeholder: "띄어쓰기 없이" });
    const role = input(c.role, { maxLength: 200, placeholder: "주제를 받아 … 까지 해요" });
    // the same chip and menu as the popup heads, so a new category gets its icon here too
    const category = input(c.category, { maxLength: 40 }); category.type = "hidden";
    const catBtn = el("button", "auto-cat"); catBtn.type = "button"; catBtn.setAttribute("aria-label", "카테고리");
    const paintCat = () => catBtn.replaceChildren(...ctx.catChipBody(category.value.trim()));
    catBtn.addEventListener("click", () => ctx.catMenu(catBtn, { list: categories(workflows()).map(([n]) => n), current: category.value.trim(), onPick: (v) => { category.value = v; paintCat(); cover.refresh(); } }));
    paintCat();
    const cats = el("span"); cats.append(category);
    // $이름 follows the name while it was still derived from it (or untitled), also when editing a saved workflow.
    const follows = !rec || c.handle === c.name.replace(/\s+/g, "").slice(0, 40) || c.handle.startsWith("제목없음");
    name.addEventListener("input", () => { if (follows && !handle.dataset.touched) handle.value = name.value.replace(/\s+/g, "").slice(0, 40); cover.refresh(); });
    handle.addEventListener("input", () => { handle.dataset.touched = "1"; handle.value = handle.value.replace(/^[@$]/, ""); cover.refresh(); });
    role.addEventListener("input", () => cover.refresh());
    const row1 = el("div", "scope-fields");
    row1.append(field("이름", name, "카드에 크게 보여요"), field("@이름", handle, "코딩 에이전트 채팅에 @이름을 치면 이 워크플로우를 불러요"));
    const row2 = el("div", "scope-fields");
    row2.append(field("설명", role), field("카테고리", catBtn));
    bodyEl.append(cats, modelList(), row1, row2);
    let start = startWith || (preset?.graph ? "copy" : "simple");
    let fromTemplate = () => {};
    if (!rec && !fromEditor) { // from the editor the graph is already drawn: only name it
      const from = preset?.name?.replace(/ 복사$/, "") || "";
      const opts = [["simple", "AI 하나로 간단히", "단계 하나로 시작해요."], ["blank", "빈 그래프", "노드를 직접 이어 그려요."], ...(preset?.graph ? [["copy", `${from} 복제해서`, `${from} 그래프를 그대로 가져와요.`]] : []),
        ...(preset ? [] : templates().map((t) => [`tpl:${t.id}`, t.crew.name, `템플릿 · ${t.crew.role || "지시·모델로 AI 단계 하나를 만들어요"}`]))];
      // A template fills the empty name·설명·카테고리·모델 so the card reads right away.
      fromTemplate = (k) => {
        const t = k.startsWith("tpl:") ? byId(k.slice(4))?.crew : null;
        if (!t) return;
        if (!name.value.trim()) { name.value = t.name || ""; if (!handle.dataset.touched) handle.value = name.value.replace(/\s+/g, "").slice(0, 40); }
        if (!role.value.trim() && t.role) role.value = t.role;
        if (!category.value.trim() && t.category) { category.value = t.category; paintCat(); }
        if (!model.value.trim() && t.model) model.value = t.model;
      };
      const pick = el("div", "crew-choice big wf-choice");
      const draw = () => pick.replaceChildren(...opts.map(([k, l, sub]) => {
        const b = el("button", k === start ? "on" : "");
        b.type = "button";
        b.setAttribute("aria-pressed", String(k === start));
        b.append(el("strong", "", `${l}${k === start ? " ✓" : ""}`), el("small", "", sub));
        b.addEventListener("click", () => { start = k; fromTemplate(k); draw(); cover.refresh(); });
        return b;
      }));
      draw();
      bodyEl.append(field("어떻게 시작할까요", pick));
    }
    const model = modelInput(c.model);
    const kind = select([["", "직접 — @이름·실행 버튼으로만"], ["schedule", "정한 요일·시간마다"], ["webhook", "웹훅 — 주소로 요청이 오면"]], c.trigger?.kind || "");
    let sched = c.trigger?.kind === "schedule" && c.trigger.cron ? c.trigger : crewSchedule.scheduleAt(crewSchedule.DEFAULT_CRON);
    const label = input(c.trigger?.label, { maxLength: 60, placeholder: "GitHub PR 열림" });
    const on = el("input");
    on.type = "checkbox";
    // A schedule or webhook picked here starts on; one that was already saved keeps its on/off.
    on.checked = c.trigger ? !!c.enabled : true;
    const onLabel = el("label", "check-line");
    onLabel.append(on, "켜기");
    const cronField2 = el("div", "field", "언제");
    cronField2.append(crewSchedule.picker(sched, (t) => { sched = t; cover.refresh(); }));
    const labelField = field("웹훅 이름", label);
    if (c.trigger?.kind === "webhook") labelField.append(hookPanel(rec));
    const sync = () => { cronField2.hidden = kind.value !== "schedule"; labelField.hidden = kind.value !== "webhook"; onLabel.hidden = !kind.value; };
    kind.addEventListener("change", () => { if (kind.value && kind.value !== c.trigger?.kind) on.checked = true; });
    kind.addEventListener("change", sync);
    sync();
    const row3 = el("div", "scope-fields");
    row3.append(field("언제 시작할까요", kind), onLabel);
    const row4 = el("div", "scope-fields");
    row4.append(cronField2, labelField);
    const maxMin = input(c.limits?.max_minutes || "", { type: "number", min: 1, max: 1440, placeholder: "제한 없음" });
    const maxSteps = input(c.limits?.max_steps || "", { type: "number", min: 1, max: 500, placeholder: "제한 없음" });
    const row5 = el("div", "scope-fields");
    row5.append(field("최대 시간 (분)", maxMin), field("최대 단계 수", maxSteps, "되돌아가기까지 합친 노드 실행 횟수"));
    // 모델 and 멈추는 조건 have working defaults, so they wait under 자세히.
    const adv = el("details", "wf-adv");
    adv.open = !!(c.model || c.limits);
    adv.append(el("summary", "", "자세히 · 모델과 멈추는 조건"), field("기본 모델", model, "AI 노드에 모델을 안 정하면 이 모델로 돌아요. 비워 두면 자동으로 골라요"), el("small", "dim", "멈추는 조건 — 비워 두면 제한 없이 끝날 때까지 돌아요."), row5);
    const cover = coverPicker(c.cover, c.category || "", () => {
      const n = rec ? crewModel.stepCount(c.graph) : start === "blank" ? 0 : start === "copy" ? crewModel.stepCount(c.graph) : 1; // simple and a template: one AI step
      const when3 = kind.value === "schedule" ? crewSchedule.cronText(sched.cron) : kind.value === "webhook" ? "웹훅" : "수동 실행";
      return { name: name.value.trim(), role: role.value.trim(), category: category.value.trim(), meta: [flowAlias({ crew: { ...c, handle: handle.value.trim() || "이름" } }, items()), n ? (n === 1 ? "단계 1개" : `${n}단계`) : "단계 없음", when3].join(" · ") };
    });
    if (startWith) { fromTemplate(startWith); cover.refresh(); } // 에이전트 › 워크플로우로 만들기
    bodyEl.append(row3, row4, adv, field("배경 사진", cover.node, "고른 사진은 카드 뒤에 깔리고, 아래쪽 그라데이션으로 글씨가 보여요 · 사진: Unsplash"), err);
    // Two columns (198:2952 · 198:3038): the fields, and on the right the card as the list will show it.
    const mainCol = el("div", "wf-dlg-main");
    mainCol.append(...bodyEl.childNodes);
    const sideCol = el("div", "wf-dlg-side");
    const ph = el("div", "wf-sec-head");
    ph.append(el("strong", "", "미리보기"), el("small", "", "목록에 이렇게 보여요"));
    const note = el("div", "wf-info");
    note.append(el("strong", "", rec ? "사진 고르는 법" : "만든 뒤에"), el("p", "", rec ? "가로 사진이 잘 맞아요. 글씨가 아래에 올라가니 아래쪽이 너무 밝지 않은 사진을 고르세요." : "만들면 그래프 편집기가 열려요. 노드를 누르면 할 일을 적을 수 있어요."));
    sideCol.append(ph, cover.side, note);
    bodyEl.classList.add("wf-dlg-grid");
    bodyEl.append(mainCol, sideCol);
    kind.addEventListener("change", () => cover.refresh());
    const foot = el("div", "dialog-foot");
    const cancel = button("취소", "ghost");
    cancel.type = "submit";
    cancel.value = "cancel";
    const ok = button(rec ? "저장" : "만들기", "primary");
    ok.type = "submit";
    ok.value = "save";
    if (rec) {
      const del = button("지우기", "ghost danger", "trash", async () => { if (await remove(rec)) dialog.close(); });
      del.type = "button";
      foot.append(del, el("span", "grow"));
    }
    foot.append(cancel, ok);
    form.append(head, bodyEl, foot);
    form.addEventListener("submit", async (e) => {
      if (e.submitter?.value !== "save") return;
      e.preventDefault();
      const out = { ...c, type: "workflow", name: name.value.trim(), handle: handle.value.trim(), role: role.value.trim(), category: category.value.trim(), model: model.value.trim() };
      if (kind.value) {
        out.trigger = kind.value === "schedule" ? { kind: "schedule", cron: sched.cron.trim(), zone: sched.zone } : { kind: "webhook", label: label.value.trim() };
        out.enabled = on.checked;
      } else { delete out.trigger; out.enabled = false; }
      const limits = {};
      if (Number(maxMin.value) > 0) limits.max_minutes = Math.min(1440, Math.round(Number(maxMin.value)));
      if (Number(maxSteps.value) > 0) limits.max_steps = Math.min(500, Math.round(Number(maxSteps.value)));
      if (Object.keys(limits).length) out.limits = limits; else delete out.limits;
      const cv = cover.value();
      if (cv) out.cover = cv; else delete out.cover;
      if (!rec) out.graph = start === "copy" ? c.graph : crewModel.defaultGraph(start, out);
      if (fromEditor) out.graph = crewEditor.ed.graph; // settings saved from the editor keep the graph being edited
      ok.disabled = true;
      try {
        const saved = await save(rec, out);
        dialog.close();
        if (fromEditor) { await editorSaved(saved, "워크플로우 설정과 그래프를 저장했어요."); return; }
        await reload(saved.id);
        notice(rec ? "저장했어요." : "만들었어요.");
        if (!rec) crewEditor.openGraph(byId(saved.id) || saved, { graphMode: start === "blank" });
      } catch (x) {
        err.textContent = errorText(x);
        err.scrollIntoView({ block: "nearest" });
      } finally {
        ok.disabled = false;
      }
    });
    dialog.append(form);
    dialog.addEventListener("close", () => dialog.remove());
    document.body.append(dialog);
    dialog.showModal();
  }
  const alias = (crew) => flowAlias({ crew: { type: "workflow", ...crew } }, items());
  // 받는 곳 picker: 설정 › 메신저's destinations, read at most every 30 s; null when this server has no such list.
  let dests = { at: 0, p: null };
  const messengerDests = () => {
    if (!dests.p || Date.now() - dests.at > 30000) dests = { at: Date.now(), p: request(`/v1/messengers?${new URLSearchParams(state.scope)}`).then((r) => r.destinations || [], () => null) };
    return dests.p;
  };
  // 메신저 연결하기 from a node: the work so far is saved first (a new workflow asks for its name instead), then 설정 › 메신저.
  async function openMessenger() {
    const ed = crewEditor.ed;
    if (ed.dirty && !await crewEditor.saveGraph()) return;
    ed.fromPopup = false;
    await crewEditor.leaveGraph();
    dests = { at: 0, p: null };
    state.settingsTab = "messenger";
    ctx.go("settings");
  }
  const crewEditor = createCrewEditor({
    get alias() { return alias; },
    get DEFAULT_CRON() { return crewSchedule.DEFAULT_CRON; },
    get closeGraph() { return closeGraph; },
    get draftGraph() { return draftGraph; },
    get expertConfig() { return crewModel.expertConfig; },
    get openSettings() { return openSettings; },
    get saveAsExpert() { return crewNodes.saveAsExpert; },
    get graphBody() { return graphBody; },
    get autoTitle() { return autoTitle; },
    get avatarMark() { return avatarMark; },
    get button() { return button; },
    get byId() { return byId; },
    get cronText() { return crewSchedule.cronText; },
    get scheduleAt() { return crewSchedule.scheduleAt; },
    get scheduleText() { return crewSchedule.scheduleText; },
    get defaultGraph() { return crewModel.defaultGraph; },
    get el() { return el; },
    get errorText() { return errorText; },
    get field() { return field; },
    get FIELDS() { return crewVocabulary.FIELDS; },
    get getAuto() { return getAuto; },
    get icon() { return icon; },
    get input() { return input; },
    get inspector() { return crewNodes.inspector; },
    get IS_AI() { return crewVocabulary.IS_AI; },
    get isBack() { return crewModel.isBack; },
    get items() { return items; },
    get KIND_OF() { return crewVocabulary.KIND_OF; },
    get kv() { return kv; },
    get modelInput() { return modelInput; },
    get modelList() { return modelList; },
    get modelOf() { return crewModel.modelOf; },
    get modelSelect() { return modelSelect; },
    get NODE_LABEL() { return crewExecution.NODE_LABEL; },
    get nodeBody() { return crewNodes.nodeBody; },
    get nodeDur() { return crewRunView.nodeDur; },
    get nodeIn() { return crewReview.nodeIn; },
    get nodeLine() { return crewNodes.nodeLine; },
    get NODES() { return crewVocabulary.NODES; },
    get nodeTitle() { return crewModel.nodeTitle; },
    get notice() { return notice; },
    get openNodeDialog() { return crewNodes.openNodeDialog; },
    get ownerOf() { return ownerOf; },
    get parseCron() { return crewSchedule.parseCron; },
    get personas() { return personas; },
    get plainRunError() { return plainRunError; },
    get pollRun() { return crewRunView.pollRun; },
    get PORTS() { return crewVocabulary.PORTS; },
    get portsOf() { return crewModel.portsOf; },
    get query() { return query; },
    get readable() { return readable; },
    get reload() { return reload; },
    get render() { return paint; },
    get renderSimple() { return crewNodes.renderSimple; },
    get request() { return request; },
    get reviewPanel() { return crewReview.reviewPanel; },
    get RUN_LABEL() { return crewExecution.RUN_LABEL; },
    get runList() { return crewRunView.runList; },
    set runList(value) { crewRunView.runList = value; },
    get runPanel() { return crewRunView.runPanel; },
    get save() { return save; },
    get select() { return select; },
    get simpleNode() { return crewModel.simpleNode; },
    get spaceDown() { return spaceDown; },
    get spanText() { return spanText; },
    get startRun() { return crewExecution.startRun; },
    get state() { return state; },
    get stepState() { return crewRunView.stepState; },
    get stopPolling() { return crewRunView.stopPolling; },
    get targetsOf() { return crewReview.targetsOf; },
    get WORK() { return crewModel.WORK; },
    get resumeWorker() { return crewWorkers.resumeWorker; },
    get wouldCycle() { return crewModel.wouldCycle; }
  });

  const crewNodes = createCrewNodes({
    get alias() { return alias; },
    get schedulePicker() { return crewSchedule.picker; },
    get DEFAULT_CRON() { return crewSchedule.DEFAULT_CRON; },
    get hookPanel() { return hookPanel; },
    get messengerDests() { return messengerDests; },
    get openMessenger() { return openMessenger; },
    get parseCron() { return crewSchedule.parseCron; },
    get graphBody() { return graphBody; },
    get agents() { return crewWorkers.agents; },
    get aiField() { return crewEditor.aiField; },
    get aiNodes() { return crewModel.aiNodes; },
    get avatarMark() { return avatarMark; },
    get blankAgent() { return crewWorkers.blankAgent; },
    get button() { return button; },
    get byHandle() { return byHandle; },
    get byId() { return byId; },
    get closeX() { return crewEditor.closeX; },
    get confirmBox() { return crewEditor.confirmBox; },
    get cronText() { return crewSchedule.cronText; },
    get scheduleAt() { return crewSchedule.scheduleAt; },
    get deselect() { return crewEditor.deselect; },
    get ed() { return crewEditor.ed; },
    get EFFORTS() { return crewVocabulary.EFFORTS; },
    get el() { return el; },
    get errorText() { return errorText; },
    get expertConfig() { return crewModel.expertConfig; },
    get field() { return field; },
    get FIELDS() { return crewVocabulary.FIELDS; },
    get isFresh() { return crewModel.isFresh; },
    get items() { return items; },
    get HUMAN_KIND() { return crewVocabulary.HUMAN_KIND; },
    get icon() { return icon; },
    get input() { return input; },
    get IS_AI() { return crewVocabulary.IS_AI; },
    get isBack() { return crewModel.isBack; },
    get keepHistory() { return crewEditor.keepHistory; },
    get kv() { return kv; },
    get linkTo() { return crewEditor.linkTo; },
    get modelInput() { return modelInput; },
    get modelList() { return modelList; },
    get MODES() { return crewVocabulary.MODES; },
    get nextRun() { return crewSchedule.nextRun; },
    get nodeDlg() { return crewEditor.nodeDlg; },
    set nodeDlg(value) { crewEditor.nodeDlg = value; },
    get nodeIn() { return crewReview.nodeIn; },
    get nodePanel() { return crewEditor.nodePanel; },
    get NODES() { return crewVocabulary.NODES; },
    get nodeTitle() { return crewModel.nodeTitle; },
    get notice() { return notice; },
    get openSettings() { return openSettings; },
    get ownerOf() { return ownerOf; },
    get personas() { return personas; },
    get PORTS() { return crewVocabulary.PORTS; },
    get redraw() { return crewEditor.redraw; },
    set redraw(value) { crewEditor.redraw = value; },
    get removeNode() { return crewEditor.removeNode; },
    get render() { return paint; },
    get runFromEditor() { return crewRunView.runFromEditor; },
    get save() { return save; },
    get saveGraph() { return crewEditor.saveGraph; },
    get segment() { return segment; },
    get select() { return select; },
    get startRun() { return crewExecution.startRun; },
    get state() { return state; },
    get switchEl() { return switchEl; },
    get syncCard() { return crewEditor.syncCard; },
    get teams() { return crewWorkers.teams; },
    get touch() { return crewEditor.touch; },
    get trigDraft() { return crewEditor.trigDraft; },
    get triggerText() { return crewSchedule.triggerText; },
    get WORK() { return crewModel.WORK; },
    get workerOut() { return crewWorkers.workerOut; },
    get workflows() { return workflows; },
    get wouldCycle() { return crewModel.wouldCycle; }
  });

  const crewReview = createCrewReview({
    get state() { return state; },
    get ed() { return crewEditor.ed; },
    get el() { return el; },
    get icon() { return icon; },
    get isBack() { return crewModel.isBack; },
    get kit() { return kit; },
    get models() { return models; },
    get NODES() { return crewVocabulary.NODES; },
    get notice() { return notice; },
    get render() { return paint; },
    get ruleChecks() { return crewModel.ruleChecks; },
    get touch() { return crewEditor.touch; },
    get uid() { return crewEditor.uid; }
  });

  const crewRunView = createCrewRunView({
    get alias() { return alias; },
    get button() { return button; },
    get decide() { return crewExecution.decide; },
    get ed() { return crewEditor.ed; },
    get el() { return el; },
    get fwd() { return crewModel.fwd; },
    get input() { return input; },
    get kv() { return kv; },
    get levels() { return crewModel.levels; },
    get NODE_LABEL() { return crewExecution.NODE_LABEL; },
    get nodeDlg() { return crewEditor.nodeDlg; },
    set nodeDlg(value) { crewEditor.nodeDlg = value; },
    get nodeIn() { return crewReview.nodeIn; },
    get nodeTitle() { return crewModel.nodeTitle; },
    get PORTS() { return crewVocabulary.PORTS; },
    get query() { return query; },
    get readable() { return readable; },
    get render() { return paint; },
    get request() { return request; },
    get runRequest() { return runRequest; },
    get spanText() { return spanText; },
    get startRun() { return crewExecution.startRun; },
    get state() { return state; },
    get stopRun() { return crewExecution.stopRun; },
    get WORK() { return crewModel.WORK; }
  });


  function graphHead() {
    const rec = crewEditor.ed.rec;
    if (!rec) return [];
    if (crewEditor.ed.run) {
      const view = segment([["graph", "그래프"], ["list", "목록"]], crewEditor.ed.runList ? "list" : "graph", (k) => { crewEditor.ed.runList = k === "list"; drawGraph(); });
      view.classList.add("wf-view");
      return [view, winButtons()];
    }
    const save2 = button("저장", "primary g-save", null, crewEditor.saveGraph);
    save2.disabled = !crewEditor.ed.dirty && !!rec.id;
    const review = button(`구조 검토${crewEditor.ed.suggestions?.length ? ` · ${crewEditor.ed.suggestions.length}` : ""}`, crewEditor.ed.review ? "ex-ai-btn on" : "ex-ai-btn", "sparkle", () => { crewEditor.ed.review = !crewEditor.ed.review; drawGraph(); });
    const testing = ["running", "waiting"].includes(crewEditor.ed.test?.crew_run?.status);
    // 실행 on unsaved work saves first: a new workflow asks only for its name, then runs.
    const trial = button(testing ? "실행 중…" : crewEditor.ed.test ? "다시 실행" : "실행", "g-trial", "play", async () => {
      const ed = crewEditor.ed;
      if (!ed.rec.id) { ed.runAfterSave = true; await crewEditor.saveGraph(); return; }
      if (ed.dirty && !await crewEditor.saveGraph()) return;
      await crewRunView.runFromEditor();
    });
    trial.disabled = testing;
    trial.title = crewEditor.ed.dirty || !rec.id ? "저장하고 바로 한 번 돌려요" : "저장된 워크플로우로 지금 한 번 돌려요";
    const settings = button("설정", "ghost", "gear-six", () => (rec.id ? openSettings(crewEditor.ed.rec, null, true) : crewEditor.saveGraph()));
    settings.title = "이름·@이름·언제 시작·배경 사진·자세히(모델·멈추는 조건)";
    // An owned workflow runs only through its agent (@); the server refuses a manual run.
    return [settings, review, ...(ownerOf(rec) ? [] : [trial]), save2, winButtons()];
  }
  // 그래프로 편집하기 always opens in its own window: a data-popout dialog that popup-drag.js moves into a separate OS
  // window as it opens. Where no window can open (the browser preview) the same dialog covers this window instead.
  // It shares this window's JS, so a save reloads the list and cards here as well.
  let graphWin = null;
  const graphBody = () => graphWin?.querySelector(".graph-win-body");
  const paint = (reset) => { if (crewEditor.ed.rec) drawGraph(); else render(reset); }; // what used to redraw the graph page
  function drawGraph() {
    const rec = crewEditor.ed.rec;
    if (!rec) return closeGraph();
    if (!graphWin) {
      graphWin = el("dialog", "graph-win");
      graphWin.append(el("header", "page-head graph-win-head"), el("div", "graph-win-body page-wrap"));
      // Esc, the OS ✕ and a click outside: cancel a pending link first, else leave the way 돌아가기 does (unsaved edits ask)
      graphWin.addEventListener("cancel", (e) => {
        e.preventDefault();
        if (crewEditor.ed.linking) { crewEditor.ed.linking = null; drawGraph(); } else void crewEditor.leaveGraph();
      });
      graphWin.addEventListener("close", function () {
        this.remove();
        if (graphWin !== this) return;
        graphWin = null;
        if (crewEditor.ed.rec) { crewRunView.stopPolling(); Object.assign(crewEditor.ed, { rec: null, run: null }); } // closed from outside
      });
      document.body.append(graphWin);
    }
    // a new workflow opens in its own window too: the dialog moves there with this window's JS, so its first save works the same
    Object.assign(graphWin.dataset, { popout: JSON.stringify({ detail: rec.id ? { id: rec.id } : { new: true } }), popoutTitle: rec.id ? rec.crew.name : "새 워크플로우" });
    const line = el("div", "title-line"), title = el("h1", "graph-win-title");
    if (crewRunView.rerunOf()) title.textContent = "실패한 곳부터 재실행";
    else if (!rec.id) title.append(el("span", "", "새 워크플로우"), el("small", "g-title-sub", "이름은 저장할 때 정해요"));
    else title.append(raw(el("span", "", rec.crew.name)), el("small", "g-title-sub", crewEditor.ed.run ? "실행" : "워크플로우 편집"));
    const aside = el("div", "head-aside");
    aside.append(...graphHead());
    line.append(title);
    graphWin.querySelector(".graph-win-head").replaceChildren(line, aside);
    crewEditor.renderGraph();
    if (!graphWin.open) graphWin.showModal();
  }
  function closeGraph() {
    const w = graphWin;
    graphWin = null;
    if (w?.open) w.close(); else w?.remove();
  }
  // 최소화·최대화·닫기 at the right end, as on a window: in its own window they act on that window, over this one on
  // the app window. 닫기 leaves the way Esc does (unsaved edits ask first). The icons are the window bar's (index.html).
  function winButtons() {
    const box = el("div", "g-win-ctl");
    const label = () => window.ArkismPopout?.labelOf(graphWin?.ownerDocument) || "";
    const act = (cmd, here) => { const l = label(); if (l) void window.__TAURI__?.core?.invoke(`plugin:window|${cmd}`, { label: l }).catch(() => {}); else void here?.()?.catch?.(() => {}); };
    const win = () => window.__TAURI__?.window?.getCurrentWindow?.();
    for (const [k, text, run] of [["min", "최소화", () => act("minimize", () => win()?.minimize())], ["max", "최대화", () => act("toggle_maximize", () => win()?.toggleMaximize())], ["close", "닫기", () => void crewEditor.leaveGraph()]]) {
      const b = el("button", `win-btn${k === "close" ? " win-close" : ""}`);
      b.type = "button";
      b.setAttribute("aria-label", tr(text));
      b.title = tr(text);
      const icon = document.querySelector(`#window-bar [data-win="${k}"] svg`);
      if (icon) b.append(icon.cloneNode(true));
      b.addEventListener("click", run);
      box.append(b);
    }
    return box;
  }
  // Keys reach the document of the window the editor is in: this one, or its popout window (popup-drag.js).
  const inGraph = (e) => !!crewEditor.ed.rec && !!graphWin && graphWin.ownerDocument === e.currentTarget;
  // Space held = hand tool on the graph, as in Figma.
  let spaceDown = false;
  const typing = (d) => ["INPUT", "TEXTAREA", "SELECT"].includes(d.activeElement?.tagName) || d.activeElement?.isContentEditable;
  const setSpace = (on) => { spaceDown = on; graphWin?.querySelector(".g-stage")?.classList.toggle("space", on); };
  function graphKeys(doc) {
    doc.addEventListener("keydown", (e) => {
      if (e.code !== "Space" || !inGraph(e) || typing(doc)) return;
      e.preventDefault();
      if (!spaceDown) setSpace(true);
    });
    doc.addEventListener("keyup", (e) => { if (e.code === "Space") setSpace(false); });
    // before the dialog's own Esc (cancel), which would leave the editor
    doc.addEventListener("keydown", (e) => { if (e.key === "Escape" && crewEditor.ed.linking && inGraph(e)) { e.preventDefault(); crewEditor.ed.linking = null; drawGraph(); } });
    doc.defaultView?.addEventListener("blur", () => setSpace(false));
    // Ctrl/Cmd+Z undoes a canvas edit, Ctrl/Cmd+Shift+Z or Ctrl+Y redoes it; inside a field the text's own undo wins.
    doc.addEventListener("keydown", (e) => {
      if (!inGraph(e) || crewEditor.ed.run || crewEditor.nodeDlg || typing(doc) || [...doc.querySelectorAll("dialog[open]")].some((d) => d !== graphWin)) return;
      if (!(e.ctrlKey || e.metaKey) || e.altKey) return;
      // A non-Latin layout (두벌식: ㅋ) types another letter on the Z key: fall back to the physical key there.
      const k = /^[a-z]$/i.test(e.key) ? e.key.toLowerCase() : (e.code || "").replace(/^Key/, "").toLowerCase();
      if (k === "z") { e.preventDefault(); if (e.shiftKey) crewEditor.redo(); else crewEditor.undo(); }
      else if (k === "y" && e.ctrlKey && !e.shiftKey) { e.preventDefault(); crewEditor.redo(); }
    });
    doc.addEventListener("keydown", (e) => {
      if (!inGraph(e) || crewEditor.ed.run || (!crewEditor.ed.sel && crewEditor.ed.selEdge === null)) return;
      if (["INPUT", "TEXTAREA", "SELECT"].includes(doc.activeElement?.tagName)) return;
      if (e.key === "Delete" || e.key === "Backspace") {
        e.preventDefault();
        if (crewEditor.ed.sel) crewEditor.removeNode(crewEditor.ed.sel);
        else { crewEditor.ed.graph.edges.splice(crewEditor.ed.selEdge, 1); crewEditor.ed.selEdge = null; crewEditor.touch(); drawGraph(); }
      }
    });
  }
  graphKeys(document);
  (window.ArkismPopoutSetup ||= {}).graphKeys = graphKeys; // its popout window too (popup-drag.js)

  // AI 설명 answers from the SKILL.md: the request names the version that agents use now, and the server reads its text.
  // A skill in the trash has no such version, so the AI is told to say that it only knows the name and the description.
  const SKILL_GUIDE = { crew: { instructions: "You explain agent skills to the person who owns them, in plain words." } };
  async function explainSkill(sk, question, history) {
    const talk = history.map((m) => `${m.who === "me" ? "User" : "You"}: ${m.text}`).join("\n").slice(-4000), q = question.slice(0, 4000);
    const ask = sk.status === "deprecated" || !sk.version_id || !sk.content_hash
      ? kit.assist("explain", `Skill name: ${sk.name}\nDescription: ${sk.description || "(none)"}\nIts SKILL.md cannot be read now. Say so in your answer and do not guess what else is in it.\n${talk ? `\nConversation so far:\n${talk}\n` : ""}\nQuestion: ${q}`, { persona: SKILL_GUIDE })
      : kit.assist("explain_skill", JSON.stringify({ skill: { skill_id: sk.id, version_id: sk.version_id, content_hash: sk.content_hash }, question: q, talk }), { persona: SKILL_GUIDE });
    const a = await ask.catch((e) => {
      throw e.status === 400 ? new Error("이 서버는 아직 이 방법을 지원하지 않아요. 서버를 새 버전으로 올려 주세요.")
        : e.status === 409 ? new Error("이 스킬의 지금 버전을 읽지 못했어요. 목록을 새로 고친 뒤 다시 물어봐 주세요.") : e;
    });
    if (a.status !== "done") throw new Error(kit.assistError(a));
    return a.output.trim();
  }
  const crewPersonas = createCrewPersonas({
    get button() { return button; },
    get el() { return el; },
    get errorText() { return errorText; },
    get field() { return field; },
    get icon() { return icon; },
    get input() { return input; },
    get kit() { return kit; },
    get notice() { return notice; },
    get personas() { return personas; },
    get reload() { return reload; },
    get render() { return render; },
    get request() { return request; },
    get save() { return save; },
    get state() { return state; },
    get tr() { return tr; },
    get workflows() { return workflows; }
  });

  const crewWorkers = createCrewWorkers({
    get $() { return $; },
    get allWorkflows() { return allWorkflows; },
    get avatarMark() { return avatarMark; },
    get button() { return button; },
    get byId() { return byId; },
    get ctx() { return ctx; },
    get el() { return el; },
    get errorText() { return errorText; },
    get field() { return field; },
    get getAuto() { return getAuto; },
    get flowRuns() { return flowHistory.runs; },
    get icon() { return icon; },
    get input() { return input; },
    get IS_AI() { return crewVocabulary.IS_AI; },
    get isBack() { return crewModel.isBack; },
    get items() { return items; },
    get kit() { return kit; },
    get levels() { return crewModel.levels; },
    get modelInput() { return modelInput; },
    get modelList() { return modelList; },
    get modelMark() { return modelMark; },
    get NODES() { return crewVocabulary.NODES; },
    get nodeTitle() { return crewModel.nodeTitle; },
    get notice() { return notice; },
    get openGraph() { return crewEditor.openGraph; },
    get ownerOf() { return ownerOf; },
    get pickAvatar() { return pickAvatar; },
    get pins() { return pins; },
    get query() { return query; },
    get raw() { return raw; },
    get reload() { return reload; },
    get render() { return render; },
    get request() { return request; },
    get RUN_LABEL() { return crewExecution.RUN_LABEL; },
    get save() { return save; },
    get segment() { return segment; },
    get select() { return select; },
    get state() { return state; },
    get switchEl() { return switchEl; },
    get tr() { return tr; },
    get triggered() { return crewSchedule.triggered; },
    get validAvatar() { return validAvatar; },
    get WORK() { return crewModel.WORK; }
  });

  return {
    reset() {
      flowHistory.reset();
      crewRunView.stopPolling();
      Object.assign(crewEditor.ed, { rec: null, graph: null, run: null, test: null, suggestions: null, reviewAI: null });
      closeGraph();
      Object.assign(crewWorkers.wk, { id: null, draft: null, dirty: false, ai: null, instrAI: null, test: null, status: {}, usage: null, statusAt: 0, teamsPick: new Set() });
    },
    explainSkill, assist: (...a) => kit.assist(...a), assistError: (a) => kit.assistError(a), parseJSON: (t) => kit.parseJSON(t),
    runWorkflow: (rec, text) => crewExecution.startRun(rec, text),
    flowRuns: flowHistory.runs,
    skillExperts: () => null,
    openWorkers: crewWorkers.openWorkers,
    load: () => request(`/v1/crew?${query()}`).then((r) => {
      // ?expert=<id> opens that expert's popup once, right after the first load (Figma 843:59277).
      const want = !crewWorkers.wk.urlDone && new URLSearchParams(location.search).get("expert");
      crewWorkers.wk.urlDone = true;
      if (want) setTimeout(() => { if (byId(want)?.crew.type === "agent") crewWorkers.openWorkers(want); }, 400);
      return r.items || [];
    }), // a failure reaches loadAll's settle(), so the list reads as failed, not empty (#465)
    count: () => flows().length,
    settingsTab: crewPersonas.personaTab,
    render: renderList,
    detail: renderDetail,
    head: headActions,
    views: {
      crew: { bare: true, title: "워크플로우", count: () => `${flows().length}개`, sub: () => "역할·협업·자동화를 한곳에서 관리해요." }
    },
    pages: {
      workers: { title: () => "전문가", count: () => `${crewWorkers.agents().length}명`,
        sub: () => "",
        bare: () => true, head: () => [], render: crewWorkers.renderWorkers }
    },
    // exported for tests in a browser console
    _test: { parseCron: crewSchedule.parseCron, nextRun: crewSchedule.nextRun, cronText: crewSchedule.cronText, levels: crewModel.levels, wouldCycle: crewModel.wouldCycle, cliOf: crewVocabulary.cliOf, ruleChecks: crewModel.ruleChecks, simpleNode: crewModel.simpleNode, portsOf: crewModel.portsOf }
  };
};
