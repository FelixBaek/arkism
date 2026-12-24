// v4 · NOCTURNE shell: menus on the left rail, each with its own row of area tabs on top (Figma 아키즘 v4, 198:2).
// A tab only points at an existing screen (view + sub-tab); the screens themselves keep their own data and actions.
// To add a tab, add a line here — app.js reads nothing else about the menu layout.
window.ArkismShell = (ctx) => {
  "use strict";
  const { state, $, el, go } = ctx;
  // A zero count is left out (an empty 홈 is not 「홈 0」) unless the screen marks its count with data-show-zero.
  const count = (id) => () => { const c = $(`#count-${id}`), n = c?.textContent || ""; return n.trim() === "0" && !c.hasAttribute("data-show-zero") ? "" : n; };
  const check = () => ctx.memoryCheck;
  const noZero = (n) => () => (n() === "0" ? "" : n()); // 홈 · 기억: an empty count shows no number

  const SETTINGS_MORE = [["roles", "역할별 모델"], ["space", "기억 설정"], ["categories", "스킬 카테고리"], ["advanced", "데이터와 개인정보"], ["info", "정보"]];
  // [key, label, open(), isActive(), count?]
  const MENUS = {
    home: { label: "검토", tabs: [ // 검토: everything that waits for a person, on one page
      ["home", "검토", () => go("todo"), () => state.view === "todo", noZero(count("todo"))]
    ] },
    memory: { label: "MEMORY", tabs: [
      ["memories", "기억", () => { state.memView = "list"; go("memories", "active"); }, () => state.view === "memories" && !check().isCheck(state.memTab), noZero(count("memories"))],
      ["check", "확인해 주세요", () => check().openCheck(), () => state.view === "memories" && check().isCheck(state.memTab), () => { const t = check().checkTotal(); return t.sum ? t.text : ""; }] // nothing known to wait: no 0 / 0+
    ] },
    // 스킬 · 플러그인: one menu each. 플러그인 holds the MCP servers as its second tab.
    skills: { label: "SKILLS", tabs: [
      ["skills", "스킬", () => go("skills"), () => state.view === "skills", count("skills")]
    ], // Off the menu but kept for later: still reached from other screens (설정 › 스킬 판정, 한눈에 › 사용량), and lit as 스킬 there.
    more: [
      ["knowledge", "지식", () => go("knowledge"), () => state.view === "knowledge"], // adopt-knowledge (knowledge.js)
      ["manage", "관리", () => go("manage"), () => state.view === "manage"], // 자주·안 씀·업데이트·실패·최근 추가 (app.js manageView)
      ["usage", "사용량", () => go("usage"), () => state.view === "usage"]
    ] },
    plugin: { label: "PLUGINS", tabs: [
      ["plugin", "플러그인", () => { state.toolTab = "plugin"; go("tools"); }, () => state.view === "tools" && state.toolTab === "plugin", () => String(state.data.tools?.plugins.length ?? "")],
      ["mcp", "도구 서버(MCP)", () => { state.toolTab = "mcp"; go("tools"); }, () => state.view === "tools" && state.toolTab !== "plugin", () => String(state.data.tools?.servers.length ?? "")]
    ] },
    // FLOW is off the menu (workflows move to n8n): its rail button is hidden like GALLERY's, and the screens stay for now.
    agent: { label: "FLOW", tabs: [
      ["crew", "워크플로우", () => go("crew"), () => ["crew", "graph", "workers", "teams", "teamNew", "meetings"].includes(state.view), count("crew")]
    ] },
    gallery: { label: "GALLERY", tabs: [
      ["design", "디자인 시스템", () => go("design"), () => ["design", "tokens"].includes(state.view), count("design")],
      ["image", "이미지", () => go("images", "image"), () => state.view === "images" && state.imageTab !== "slide", count("image")],
      ["slide", "슬라이드", () => go("images", "slide"), () => state.view === "images" && state.imageTab === "slide", count("slide")]
    ] },
    // 메신저 and 페르소나 served FLOW, so they left the tabs with it; their code stays like the FLOW screens.
    // 설정: four pages. What is rarely changed is a list behind 더 보기, and each of those pages keeps its own key.
    settings: { label: "Settings", tabs: [
      ["general", "화면"], ["agents", "에이전트"], ["connect", "연결"], ["more", "더 보기"]
    ].map(([k, label]) => [k, label, () => settings(k), () => state.view === "settings" && (state.settingsTab === k || (k === "more" && SETTINGS_MORE.some(([id]) => id === state.settingsTab)))]),
    more: SETTINGS_MORE.map(([k, label]) => [k, label, () => settings(k), () => state.view === "settings" && state.settingsTab === k]) }
  };
  for (const [key, menu] of Object.entries(MENUS)) {
    for (const [id, label] of [...menu.tabs, ...(menu.more || [])]) window.ArkismI18n.registerMessages({["navigation." + key + "." + id]: label});
  }
  function settings(tab) { state.settingsTab = tab; go("settings"); }

  // The menu a screen belongs to. 사용량 shows up under several menus, so the last menu picked wins when it has the screen.
  function menuOf() {
    const owners = Object.entries(MENUS).filter(([, m]) => [...m.tabs, ...(m.more || [])].some((t) => t[3]())).map(([k]) => k);
    if (owners.includes(state.menu)) return state.menu;
    return owners[0] || (MENUS[state.menu] ? state.menu : "home");
  }

  function sync() {
    const key = menuOf();
    state.menu = key;
    document.querySelectorAll(".nav-item[data-menu]").forEach((b) => {
      const on = b.dataset.menu === key;
      b.classList.toggle("active", on);
      if (on) b.setAttribute("aria-current", "page"); else b.removeAttribute("aria-current");
    });
    // 검토 59: what waits for a person, as a quiet number beside the menu, only when something waits
    const item = $('.nav-item[data-menu="home"]'), wait = ctx.reviewTotal?.() || "";
    let out = item?.querySelector(".nav-count");
    if (item && wait && !out) { out = el("output", "nav-count"); out.setAttribute("data-no-i18n", ""); item.append(out); }
    if (out) { out.textContent = wait; out.hidden = !wait; }
    const box = $("#area-tabs");
    // No tab line for a menu of one page (HOME, SKILLS) nor for MEMORY, which has its own navigation controls
    const tabs = key === "memory" || MENUS[key].tabs.length < 2 ? [] : MENUS[key].tabs;
    box.parentElement.hidden = !tabs.length;
    box.dataset.active = tabs.find((t) => t[3]())?.[1] || ""; // app.js hides a page title that only repeats this tab
    // 현재 위치 (shown while the rail is folded): the menu, then the open tab when the menu has more than one
    const where = [el("span", "", $(`.nav-item[data-menu="${key}"] span`)?.textContent || MENUS[key].label)];
    const tab = MENUS[key].tabs.length > 1 && MENUS[key].tabs.find((t) => t[3]());
    if (tab && tab[1] !== where[0].textContent) where.push(el("span", "sep", "›"), window.ArkismI18n.bindMessage(el("span"), "navigation." + key + "." + tab[0]));
    $("#location-bar").replaceChildren(...where);
    const left = box.scrollLeft;
    box.replaceChildren(...tabs.map(([id, , open, active, n]) => {
      const t = el("button", `area-tab${active() ? " active" : ""}`);
      t.type = "button";
      t.dataset.tab = id;
      t.setAttribute("role", "tab");
      t.setAttribute("aria-selected", String(active()));
      t.append(window.ArkismI18n.bindMessage(el("span"), "navigation." + key + "." + id));
      const num = (active() || key === "plugin") && n?.(); // the count sits on the open tab; 플러그인 · 도구 서버 are two lists, so both say how many
      if (num) t.append(el("output", "", num));
      t.addEventListener("click", () => { state.menu = key; open(); });
      return t;
    }));
    // on a phone the tabs are one line that scrolls sideways: keep its place, and keep the open tab in sight
    box.scrollLeft = left;
    const on = box.querySelector(".active");
    if (on && (on.offsetLeft < box.scrollLeft || on.offsetLeft + on.offsetWidth > box.scrollLeft + box.clientWidth)) box.scrollLeft = on.offsetLeft - 24;
  }

  // On a phone the tabs and chips of a page scroll sideways on one line: after a redraw, bring the open one back in sight.
  if (window.MutationObserver) {
    const reveal = () => document.querySelectorAll("#controls .mem-seg, #chips, #chips .mem-filter-line").forEach((line) => {
      const on = line.scrollWidth > line.clientWidth && line.querySelector(".active");
      if (!on) return;
      const a = on.getBoundingClientRect(), b = line.getBoundingClientRect();
      if (a.left < b.left || a.right > b.right) line.scrollLeft += a.left - b.left - 24;
    });
    const watch = new MutationObserver(reveal);
    ["#controls", "#chips"].forEach((id) => watch.observe($(id), { childList: true }));
  }

  // Left rail: a menu opens its first tab.
  document.querySelectorAll(".nav-item[data-menu]").forEach((b) => b.addEventListener("click", () => {
    const key = b.dataset.menu;
    state.menu = key;
    if (key === "settings" && b.classList.contains("has-update")) { settings("info"); return; } // the dot means a new version: open where it installs
    MENUS[key].tabs[0][2]();
  }));
  // 메뉴 접기: the rail folds to icons (remembered on this PC). Narrow windows always get the folded rail, without the button.
  const FOLD = "arkism.rail.folded";
  const narrow = window.matchMedia?.("(max-width: 1000px)");
  const toggle = $("#rail-toggle");
  let folded = false;
  try { folded = localStorage.getItem(FOLD) === "1"; } catch (_) { /* storage off: start open */ }
  const fold = () => {
    const small = !!narrow?.matches;
    document.documentElement.classList.toggle("rail-collapsed", folded || small);
    toggle.hidden = small;
    const label = folded ? "메뉴 펼치기" : "메뉴 접기";
    toggle.setAttribute("aria-expanded", String(!folded));
    toggle.setAttribute("aria-label", label);
    toggle.title = label;
  };
  toggle.addEventListener("click", () => {
    folded = !folded;
    try { localStorage.setItem(FOLD, folded ? "1" : "0"); } catch (_) { /* this window only */ }
    fold();
  });
  narrow?.addEventListener?.("change", fold);
  fold();
  // The dot next to the logo is the server connection; clicking it shows the details.
  const card = $("#status-card");
  $("#status-toggle").addEventListener("click", (e) => {
    card.hidden = !card.hidden;
    e.currentTarget.setAttribute("aria-expanded", String(!card.hidden));
  });
  document.addEventListener("click", (e) => {
    if (!card.hidden && !e.target.closest("#status-card, #status-toggle")) { card.hidden = true; $("#status-toggle").setAttribute("aria-expanded", "false"); }
  });

  return { MENUS, menuOf, sync };
};
