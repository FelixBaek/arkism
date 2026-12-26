// Shared widgets without the app: in-app ask boxes, drop-down lists, right-click menu, field hints, popup drag and
// tear-off, window buttons and zoom keys. Run: node --test desktop/ui/*.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const dom = require("./testdata/dom.js");

const winCalls = [];
let maximized = false, resized = null;
const env = dom.install({ html: `
  <div id="window-bar" hidden><button data-win="min"></button><button data-win="max"></button><button data-win="close"></button></div>
  <main id="page"></main>`, stored: { "arkism.look": JSON.stringify({ theme: "light", font: "lg", zoom: 1 }) } });
const { window, document, timers, clipboard, selection, media } = env;
const invokes = [], tauriEvents = {};
window.__TAURI__ = {
  core: { invoke: async (cmd, a) => { invokes.push([cmd, a]); if (window.failInvoke) throw new Error("denied"); return null; } },
  event: { listen: async (name, fn) => { tauriEvents[name] = fn; } },
  window: { getCurrentWindow: () => ({
    isMaximized: async () => maximized,
    onResized: async (fn) => { resized = fn; },
    minimize: () => winCalls.push("min"),
    toggleMaximize: async () => { maximized = !maximized; winCalls.push("max"); },
    close: () => winCalls.push("close")
  }) }
};
const notices = [];
window.ArkismNotice = (t) => notices.push(t);
for (const f of ["look.js", "ask.js", "combo.js", "context-menu.js", "field-need.js", "popup-drag.js", "window-controls.js"]) require("./" + f);
const { $, fire, key, flush } = dom;
const page = $("#page");
const add = (html) => { page.replaceChildren(); dom.parseHTML(document, html, page); return page; };

test("ask resolves true on 확인 and false on 취소, and Enter in the field submits as 확인", async () => {
  let p = window.ask("지울까요?\n되돌릴 수 없어요.", "지우기");
  let d = $("dialog.cn-confirm");
  assert.equal(d.querySelector("h2").textContent, "지울까요?");
  assert.equal(d.querySelector("p").textContent, "되돌릴 수 없어요.");
  assert.equal(document.activeElement.textContent, "취소");
  d.querySelector("button[value=ok]").click();
  assert.equal(await p, true);
  assert.equal($("dialog.cn-confirm"), null);

  p = window.ask("그냥 제목");
  d = $("dialog.cn-confirm");
  assert.equal(d.querySelector("p"), null);
  assert.equal(d.querySelector("button[value=ok]").textContent, "확인");
  d.querySelector("button[value=cancel]").click();
  assert.equal(await p, false);

  p = window.askText("이름을 바꿀까요?", "옛 이름");
  d = $("dialog.cn-confirm");
  const input = d.querySelector("input");
  assert.equal(input.value, "옛 이름");
  assert.equal(d.querySelector("button[value=ok]").className, "btn danger", "callers without options keep the old look");
  input.value = "새 이름";
  d.querySelector("form").requestSubmit(); // Enter: no submitter
  assert.equal(await p, "새 이름");
  p = window.askText("이름을 정할까요?", "", { okLabel: "저장", primary: true });
  d = $("dialog.cn-confirm");
  assert.deepEqual([d.querySelector("button[value=ok]").className, d.querySelector("button[value=ok]").textContent], ["btn primary", "저장"]);
  d.querySelector("button[value=cancel]").click();
  assert.equal(await p, null);
  p = window.askText("비워 둘까요?", null);
  assert.equal($("dialog.cn-confirm input").value, "");
  $("dialog.cn-confirm button[value=cancel]").click();
  assert.equal(await p, null);
});

test("askCheck asks one more thing with the question: null when called off, else whether its box is ticked", async () => {
  const open = () => window.askCheck("연결을 끊을까요?\n문서는 남아요.", "문서도 지우기", "연결 끊기");
  let p = open(), d = $("dialog.cn-confirm");
  assert.equal(d.querySelector("label").textContent, "문서도 지우기");
  assert.equal(d.querySelector("input").checked, false, "nothing more happens unless it is ticked");
  assert.equal(document.activeElement.textContent, "취소", "Enter calls it off");
  d.querySelector("button[value=ok]").click();
  assert.equal(await p, false);
  p = open(); d = $("dialog.cn-confirm");
  d.querySelector("input").checked = true;
  d.querySelector("button[value=ok]").click();
  assert.equal(await p, true);
  p = open(); d = $("dialog.cn-confirm");
  d.querySelector("input").checked = true;
  d.querySelector("button[value=cancel]").click();
  assert.equal(await p, null, "a ticked box does not count when it is called off");
});

test("askTyped opens 확인 only when the exact name is typed", async () => {
  const p = window.askTyped("팀을 지울까요?", "my-team", "지우기");
  const d = $("dialog.cn-confirm"), input = d.querySelector("input"), ok = d.querySelector("button[value=ok]");
  assert.equal(input.placeholder, "my-team");
  assert.equal(ok.disabled, true);
  dom.type(input, "my-tea");
  assert.equal(ok.disabled, true);
  d.querySelector("form").requestSubmit(); // Enter with the wrong text is stopped
  assert.equal(d.open, true);
  dom.type(input, " my-team ");
  assert.equal(ok.disabled, false);
  ok.click();
  assert.equal(await p, true);
  const q = window.askTyped("또?", "x");
  $("dialog.cn-confirm button[value=cancel]").click(); // 취소 always closes
  assert.equal(await q, false);
});

test("a select opens the app's list, picks with the pointer and the keyboard, and Escape closes it", async () => {
  add(`<select id="s"><option value="a">에이</option><option value="b" selected>비</option><option value="h" hidden>숨김</option><option value="c" disabled>씨</option><option value="d">디</option></select>`);
  const s = $("#s");
  const changes = [];
  s.addEventListener("change", () => changes.push(s.value));
  fire(s, "pointerdown", { button: 0 });
  const pop = $(".combo-pop");
  assert.ok(pop._popover);
  assert.deepEqual([...pop.querySelectorAll(".combo-opt")].map((n) => n.textContent), ["에이", "비", "씨", "디"]);
  assert.ok(pop.querySelector(".combo-opt.on.at"));
  assert.equal(s.getAttribute("aria-expanded"), "true");
  fire(s, "pointerdown", { button: 0 }); // second press closes
  assert.equal(pop._popover, false);
  key(s, " ");
  assert.equal(pop._popover, true);
  key(s, "ArrowDown"); // skips the disabled 씨
  assert.equal(pop.querySelector(".at").textContent, "디");
  key(s, "ArrowUp");
  assert.equal(pop.querySelector(".at").textContent, "비");
  key(s, "ArrowUp");
  key(s, "Enter");
  assert.deepEqual(changes, ["a"]);
  key(s, "F4");
  fire(pop.querySelector(".combo-opt.off"), "pointerdown"); // a disabled option does nothing
  assert.equal(pop._popover, true);
  fire(pop.querySelector(".combo-opt.on"), "pointerdown"); // the same value: closes, no change
  assert.deepEqual(changes, ["a"]);
  key(s, "ArrowDown", { altKey: true });
  const esc = key(s, "Escape");
  assert.equal(esc.defaultPrevented, true);
  assert.equal(pop._popover, false);
  key(s, "Enter");
  key(s, "Tab");
  assert.equal(pop._popover, false);
  key(s, "x"); // other keys on a closed select do nothing
  fire(s, "pointerdown", { button: 2 });
  assert.equal(pop._popover, false);
});

test("data-badges draw the connection marks (MAX, API) after a group head and a model name", () => {
  const s = document.createElement("select");
  const g = document.createElement("optgroup"); g.label = "Anthropic"; g.dataset.badges = "MAX,API";
  const o = document.createElement("option"); o.value = "anthropic|opus"; o.textContent = "opus"; o.dataset.badges = "SUPER GROK"; g.append(o); s.append(g);
  page.append(s);
  fire(s, "pointerdown", { button: 0 });
  const pop = $(".combo-pop");
  assert.deepEqual([...pop.querySelectorAll(".combo-head .ag-plan")].map((b) => b.textContent), ["MAX", "API"]);
  assert.deepEqual([...pop.querySelectorAll(".combo-opt .ag-plan")].map((b) => b.textContent), ["SUPER GROK"]);
  fire(s, "pointerdown", { button: 0 });
  s.remove();
});

test("a select's optgroup heads draw the group's own logo element, else its data-icon mark", () => {
  window.ArkismBrand = { mark: (name) => { const m = document.createElement("i"); m.className = "mark-" + name; return m; } };
  const s = document.createElement("select");
  for (const [label, logo] of [["Z.ai", "tile-zai"], ["Ollama", ""]]) {
    const g = document.createElement("optgroup"); g.label = label;
    if (logo) { g.logo = document.createElement("span"); g.logo.className = logo; } else g.dataset.icon = "ollama";
    const o = document.createElement("option"); o.value = label; o.textContent = label; g.append(o); s.append(g);
  }
  page.append(s);
  fire(s, "pointerdown", { button: 0 });
  const pop = $(".combo-pop");
  assert.deepEqual([...pop.querySelectorAll(".combo-head")].map((h) => h.textContent), ["Z.ai", "Ollama"]);
  assert.ok(pop.querySelector(".combo-head .tile-zai") && pop.querySelector(".combo-head .mark-ollama"));
  assert.ok(s.querySelector("optgroup").logo.parentNode == null); // a copy is drawn; the select keeps its own
  fire(s, "pointerdown", { button: 0 });
  s.remove();
});

test("a list input heads one group per way a provider is connected, with its marks", () => {
  add(`<input id="w" list="ways"><datalist id="ways">
    <option value="auto"></option>
    <option value="opus" data-group="Anthropic" data-group-badges="MAX" data-badges="MAX"></option>
    <option value="opus" data-group="Anthropic" data-group-badges="API" data-badges="API"></option></datalist>`);
  const w = $("#w"), pop = $(".combo-pop");
  fire(w, "focusin"); fire(w, "pointerdown", { button: 0 });
  assert.deepEqual([...pop.querySelectorAll(".combo-head")].map((h) => h.textContent), ["Anthropic MAX", "Anthropic API"]);
  assert.deepEqual([...pop.querySelectorAll(".combo-opt")].map((n) => n.textContent), ["auto", "opus MAX", "opus API"]);
  fire(document.body, "pointerdown", { button: 0 });
});

test("a list input filters as typed, shows tabs, groups, tags, keys and an empty note", async () => {
  window.ArkismBrand = { mark: (name) => { const m = document.createElement("i"); m.className = "mark-" + name; return m; } };
  add(`<input id="m" list="models" data-combo-empty="없음"><datalist id="models" data-tabs="전체">
    <option value="haiku" label="빠름" data-group="Claude" data-tab="cloud" data-tag="추천" data-key="k1"></option>
    <option value="sonnet" data-group="Claude" data-tab="cloud" data-icon="claude"></option>
    <option value="llama" data-group="Local" data-group-icon="ollama" data-tab="local"></option></datalist>`);
  const m = $("#m"), pop = $(".combo-pop");
  window.innerHeight = 100; // little room below: opens upward
  m._rect = { left: 10, top: 60, width: 200, height: 20 };
  fire(m, "focusin");
  assert.equal(m.dataset.comboList, "models");
  assert.equal(m.hasAttribute("list"), false);
  fire(m, "pointerdown", { button: 0 });
  assert.deepEqual([...pop.querySelectorAll(".combo-tab")].map((b) => b.textContent), ["전체", "cloud", "local"]);
  assert.deepEqual([...pop.querySelectorAll(".combo-head")].map((h) => h.textContent), ["Claude", "Local"]);
  assert.ok(pop.querySelector(".combo-head .mark-ollama") && pop.querySelector(".combo-opt .mark-claude"));
  assert.equal(pop.querySelector(".combo-tag").textContent, "추천");
  assert.equal(pop.querySelector("small").textContent, "빠름");
  fire(pop.querySelectorAll(".combo-tab")[2], "pointerdown");
  assert.deepEqual([...pop.querySelectorAll(".combo-opt")].map((n) => n.textContent), ["llama"]);
  window.innerHeight = 800;
  m.value = "zzz";
  fire(m, "input", { isTrusted: true });
  assert.equal(pop.querySelector(".combo-none").textContent, "없음");
  m.value = "haik";
  fire(pop.querySelectorAll(".combo-tab")[0], "pointerdown");
  fire(m, "input", { isTrusted: true });
  fire(pop.querySelector(".combo-opt"), "pointerdown");
  assert.equal(m.value, "haiku");
  assert.equal(m.dataset.comboKey, "k1");
  assert.equal(m.dataset.comboTyped, "0");
  key(m, "ArrowDown"); // ↓ opens a list input
  assert.equal(pop._popover, true);
  key(m, "ArrowDown"); key(m, "Enter");
  fire(document.body, "pointerdown", { button: 0 }); // a press elsewhere closes it
  window.ArkismCombo.open(m);
  assert.equal(pop._popover, true);
  m.focus(); document.body.focus();
  fire(m, "focusout");
  await timers.tick(1);
  assert.equal(pop._popover, false);
  window.ArkismCombo.open(m);
  fire(page, "scroll");
  assert.equal(pop._popover, false);
  window.ArkismCombo.open(m);
  fire(window, "resize");
  assert.equal(pop._popover, false);
  window.ArkismCombo.open(m);
  fire(page, "close");
  assert.equal(pop._popover, false);
  add(`<input id="n" list="empty"><datalist id="empty"></datalist><input id="plain">`);
  window.ArkismCombo.open($("#n")); // no options and no empty note: stays shut
  window.ArkismCombo.open($("#plain"));
  assert.equal(pop._popover, false);
  // inside an open window the list goes into it
  add(`<dialog id="w"><select id="ws"><option>하나</option></select></dialog>`);
  $("#w").showModal();
  fire($("#ws"), "pointerdown", { button: 0 });
  assert.equal(pop.parentNode, $("#w"));
  fire($("#ws"), "pointerdown", { button: 0 });
  $("#w").close();
  delete window.ArkismBrand;
});

test("the right-click menu offers field, selection, link and own items, and closes on Esc, pointer, blur and scroll", async () => {
  add(`<input id="f" value="hello"><input id="ro" readonly value="x"><div id="ce" contenteditable></div>
    <a id="l" href="https://example.com/x">링크</a><a id="m" href="mailto:a@b">메일</a><p id="t">글</p><div id="own"><span id="in">안</span></div>`);
  const menu = () => $(".ctx-menu");
  const items = () => [...menu().querySelectorAll("button")].map((b) => `${b.textContent}${b.disabled ? "×" : ""}`);
  const f = $("#f");
  f.setSelectionRange(1, 3);
  fire(f, "contextmenu", { clientX: 5, clientY: 5 });
  assert.deepEqual(items(), ["잘라내기", "복사", "붙여넣기", "모두 선택"]);
  menu().querySelectorAll("button")[0].click();
  assert.deepEqual(document.execCommands.at(-1), ["cut"]);
  assert.equal(menu(), null);
  fire(f, "contextmenu", { clientX: 5, clientY: 5 });
  menu().querySelectorAll("button")[1].click();
  fire(f, "contextmenu", { clientX: 5, clientY: 5 });
  menu().querySelectorAll("button")[3].click();
  assert.equal(f.selectionEnd, 5);
  clipboard.text = "붙일 글";
  fire(f, "contextmenu", { clientX: 5, clientY: 5 });
  menu().querySelectorAll("button")[2].click();
  await flush();
  assert.deepEqual(document.execCommands.at(-1), ["insertText", false, "붙일 글"]);
  clipboard.fail = true;
  fire(f, "contextmenu", { clientX: 5, clientY: 5 });
  menu().querySelectorAll("button")[2].click();
  await flush();
  assert.equal(notices.at(-1), "Ctrl+V로 붙여넣어 주세요.");
  clipboard.fail = false;
  // a webview without the clipboard API still says to paste by key
  const readText = clipboard.readText;
  delete clipboard.readText;
  notices.push("");
  fire(f, "contextmenu", { clientX: 5, clientY: 5 });
  menu().querySelectorAll("button")[2].click();
  await flush();
  assert.equal(notices.at(-1), "Ctrl+V로 붙여넣어 주세요.");
  clipboard.readText = readText;
  fire($("#ro"), "contextmenu", { clientX: 5, clientY: 5 });
  assert.deepEqual(items(), ["잘라내기×", "복사×", "붙여넣기×", "모두 선택"]);
  // contenteditable: the selection is a range
  selection.rangeCount = 1;
  fire($("#ce"), "contextmenu", { clientX: 0, clientY: 0 }); // the menu key: placed by the element
  assert.deepEqual(items(), ["잘라내기×", "복사×", "붙여넣기", "모두 선택"]);
  menu().querySelectorAll("button")[3].click();
  assert.deepEqual(document.execCommands.at(-1), ["selectAll"]);
  fire($("#ce"), "contextmenu", { clientX: 1, clientY: 1 });
  clipboard.text = "x";
  menu().querySelectorAll("button")[2].click();
  await flush();
  selection.rangeCount = 0;
  // selected text
  selection.text = "고른 글";
  fire($("#t"), "contextmenu", { clientX: 1, clientY: 1 });
  assert.deepEqual(items(), ["복사"]);
  menu().querySelector("button").click();
  await flush();
  assert.equal(clipboard.text, "고른 글");
  assert.equal(notices.at(-1), "복사했어요.");
  selection.text = "";
  // links and own items
  fire($("#l"), "contextmenu", { clientX: 1, clientY: 1 });
  assert.deepEqual(items(), ["링크 복사"]);
  clipboard.fail = true;
  menu().querySelector("button").click();
  await flush();
  assert.equal(notices.at(-1), "복사하지 못했어요.");
  clipboard.fail = false;
  // a webview without the clipboard API still says the copy failed
  const writeText = clipboard.writeText;
  delete clipboard.writeText;
  notices.push("");
  fire($("#l"), "contextmenu", { clientX: 1, clientY: 1 });
  menu().querySelector("button").click();
  await flush();
  assert.equal(notices.at(-1), "복사하지 못했어요.");
  clipboard.writeText = writeText;
  fire($("#m"), "contextmenu", { clientX: 1, clientY: 1 });
  assert.equal(menu(), null);
  let ran = 0;
  $("#own").ctxItems = () => [{ label: "하나", run: () => ran++ }, { label: "꺼짐", off: true, run() {} }, { label: "둘", run() {} }];
  fire($("#in").firstChild, "contextmenu", { clientX: 1, clientY: 1 }); // a text node: its parent
  assert.deepEqual(items(), ["하나", "꺼짐×", "둘"]);
  key(document.activeElement, "ArrowDown");
  assert.equal(document.activeElement.textContent, "둘");
  key(document.activeElement, "ArrowUp");
  assert.equal(document.activeElement.textContent, "하나");
  key(document.activeElement, "x");
  document.activeElement.click();
  assert.equal(ran, 1);
  const lone = document.createTextNode("x");
  fire(lone, "contextmenu", {}); // no parent: nothing
  fire($("#t"), "contextmenu", { clientX: 1, clientY: 1 });
  assert.equal(menu(), null);
  for (const close of [
    () => key(document.body, "Escape"),
    () => fire(document.body, "pointerdown"),
    () => fire(window, "blur"),
    () => fire(window, "resize"),
    () => fire(page, "scroll")
  ]) {
    fire($("#in"), "contextmenu", { clientX: 1, clientY: 1 });
    fire(menu().firstChild, "pointerdown"); // inside: stays
    assert.ok(menu());
    close();
    assert.equal(menu(), null);
  }
  key(document.body, "Escape"); // no menu: ignored
  // inside an open dialog the menu joins it
  add(`<dialog id="dd"><input id="di"></dialog>`);
  $("#dd").showModal();
  fire($("#di"), "contextmenu", { clientX: 1, clientY: 1 });
  assert.equal(menu().parentNode, $("#dd"));
  key(document.body, "Escape");
  $("#dd").close();
});

test("ArkismNeed marks a field by element or label, says why, and clears on the next edit", async () => {
  add(`<dialog id="nd"><label class="field"><span>이름</span><input id="nm"></label><div class="field"><b>설명</b><textarea id="ds"></textarea></div>
    <small>없는칸</small><button aria-label="모델" id="mb"></button></dialog><input id="lone">`);
  $("#nd").showModal();
  const nm = $("#nm");
  assert.equal(window.ArkismNeed("이름", "이름을 넣어 주세요."), undefined);
  assert.ok(nm.classList.contains("field-need") && nm.classList.contains("field-shake"));
  assert.equal(nm.nextElementSibling.textContent, "이름을 넣어 주세요.");
  assert.equal(notices.at(-1), "이름을 넣어 주세요.");
  assert.equal(document.activeElement, nm);
  assert.equal(nm._scrolled.behavior, "smooth");
  await timers.tick(400);
  assert.equal(nm.classList.contains("field-shake"), false);
  window.ArkismNeed(nm, "다시"); // again: the old message is replaced
  assert.equal($$count(".field-need-msg"), 1);
  fire(nm, "input");
  assert.equal(nm.classList.contains("field-need"), false);
  assert.equal($$count(".field-need-msg"), 0);
  media["(prefers-reduced-motion: reduce)"] = true;
  window.ArkismNeed("설명");
  assert.equal($("#ds")._scrolled.behavior, "auto");
  assert.ok($("#ds").classList.contains("field-need"));
  window.ArkismNeed("모델");
  assert.ok($("#mb").classList.contains("field-need"));
  fire($("#mb"), "click");
  assert.equal($("#mb").classList.contains("field-need"), false);
  window.ArkismNeed("없는칸");
  window.ArkismNeed("모르는 칸", "안내만");
  assert.equal(notices.at(-1), "안내만");
  media["(prefers-reduced-motion: reduce)"] = false;
  $("#nd").close();
  window.ArkismNeed("이름"); // no open dialog: looks in the page
  window.ArkismNeed(document.createElement("input"), ""); // not on the page: nothing
});
const $$count = (s) => document.querySelectorAll(s).length;

// window.open's child window: its own document, as WebView2 gives the opener (popout.rs)
const opened = [];
window.screenX = 10; window.screenY = 20;
window.open = (url, name, features) => {
  opened.push([url, name, features]);
  if (window.failOpen) return null;
  const d = new dom.Document(); d._focus = false;
  return (d.defaultView = { document: d, closed: false, innerWidth: 600, innerHeight: 400, on: {}, addEventListener(t, f) { (this.on[t] ||= []).push(f); }, close() { this.closed = true; } });
};

test("a popup drags by its head, stays on screen, moves into its own window outside the app and closes on an outside click", async () => {
  add(`<dialog id="pd" data-popout='{"event":"arkism:open-x"}' data-popout-title="창"><div class="dialog-head"><span id="hd">제목</span><button id="hb">x</button></div><svg><use id="pu" href="#i-x"></use></svg></dialog>
       <dialog id="np"><div class="crew-popup-head" id="ch">새 전문가</div></dialog><dialog id="plain"><div class="dialog-head" id="ph">p</div></dialog>`);
  const pd = $("#pd"), hd = $("#hd");
  window.innerWidth = 1280; window.innerHeight = 800;
  pd._rect = { left: 100, top: 100, width: 400, height: 300 };
  window.failOpen = true; // opening: no window to go to, so it stays here
  pd.showModal();
  await flush(); await timers.tick(20);
  assert.equal(pd.ownerDocument, document);
  assert.equal(pd.classList.contains("popping"), false);
  assert.equal(notices.at(-1), "안내만", "opening quietly falls back to the app");
  fire(hd, "pointerdown", { button: 2 });
  fire($("#hb"), "pointerdown", { button: 0 }); // a button in the head is not a grip
  assert.equal(pd.classList.contains("dragging"), false);
  pd.style.translate = "-80px";
  fire(hd, "pointerdown", { button: 0, clientX: 150, clientY: 110, pointerId: 1 });
  assert.ok(pd.classList.contains("dragging"));
  const head = pd.querySelector(".dialog-head");
  fire(head, "pointermove", { clientX: 170, clientY: 140 });
  assert.equal(pd.style.translate, "-60px 30px");
  $("#window-bar").hidden = false;
  fire(head, "pointermove", { clientX: 150, clientY: -500 }); // never above the window strip
  assert.equal(pd.style.translate, "-80px -68px");
  $("#window-bar").hidden = true;
  fire(head, "pointermove", { clientX: -5, clientY: 110 });
  $("#window-bar").hidden = false;
  assert.ok(pd.classList.contains("tear-off"));
  // a window that cannot open puts the popup back
  fire(head, "pointerup", { clientX: -5, clientY: 110, screenX: 20, screenY: 30 });
  assert.equal(pd.style.translate, "-80px 0px");
  assert.equal(pd.ownerDocument, document);
  window.failOpen = false;
  // dropped outside: the popup itself moves into a new window there
  const css = document.createElement("link"); css.setAttribute("rel", "stylesheet"); css.href = "http://tauri.localhost/app.css";
  css.sheet = { cssRules: [{ cssText: ".x { color: red; }" }, { cssText: '@font-face { src: url("fonts/a.woff2"); }' }] };
  const late = document.createElement("link"); late.setAttribute("rel", "stylesheet"); late.setAttribute("href", "late.css"); // still loading: no sheet yet
  document.head.append(css, late);
  const sprite = document.createElement("svg"); sprite.append(Object.assign(document.createElement("symbol"), { id: "i-x" })); document.body.append(sprite);
  fire(hd, "pointerdown", { button: 0, clientX: 150, clientY: 110, pointerId: 1 });
  fire(head, "pointerup", { clientX: -5, clientY: 110, screenX: 20, screenY: 30 });
  const [url, label, features] = opened.at(-1);
  assert.match(url, new RegExp(`^about:blank#${label}\\|%EC%B0%BD$`));
  assert.match(label, /^popout-\d+$/);
  assert.match(features, /left=-30,top=20,width=400,height=300/);
  const kd = pd.ownerDocument;
  assert.notEqual(kd, document);
  assert.ok(kd.body.contains(pd) && pd.open && pd.classList.contains("popout-root"));
  assert.ok(kd.documentElement.classList.contains("popout"), "dressed like this window, marked popout");
  // one sheet still loading: every sheet is linked in its own order (constructed sheets would come after them all); the browser test covers the constructed path
  assert.deepEqual([...kd.head.querySelectorAll("link")].map((l) => l.href.split("/").pop()), ["app.css", "late.css"]);
  assert.equal(kd.head.querySelector("style"), null);
  assert.ok(kd.body.querySelector(`svg symbol${pd.querySelector("#pu").getAttribute("href")}`), "the icon sprite goes over too, so <use href=\"#i-…\"> icons draw there");
  css.remove(); late.remove(); sprite.remove();
  assert.equal(kd.title, "창 · Arkism");
  // no OS title bar there: the head moves the window, a double-click maximizes it, a button in it stays a button
  fire(pd.querySelector(".dialog-head"), "mousedown", { button: 0, detail: 1 });
  assert.deepEqual(invokes.at(-1), ["plugin:window|start_dragging", { label }]);
  fire(pd.querySelector(".dialog-head"), "mousedown", { button: 0, detail: 2 });
  assert.deepEqual(invokes.at(-1), ["plugin:window|toggle_maximize", { label }]);
  const before = invokes.length;
  const down = fire(pd.querySelector("#hb"), "mousedown", { button: 0, detail: 1 });
  assert.equal(invokes.length, before);
  assert.equal(down.defaultPrevented, false);
  // the popup closing closes its window
  pd.close();
  await timers.tick(1); await flush();
  assert.deepEqual(invokes.at(-1), ["popout_destroy", { label }]);
  // the window's own ✕ asks the popup first: a guard that stops cancel keeps it
  page.append(document.adoptNode(pd)); pd.classList.remove("popout-root");
  key(document.body, "o", { code: "KeyO", altKey: true, shiftKey: true }); // nothing open
  pd.showModal(); await flush(); await timers.tick(20); // opens straight in a window
  assert.notEqual(pd.ownerDocument, document);
  const second = opened.at(-1)[1];
  const stop = (e) => e.preventDefault();
  pd.addEventListener("cancel", stop);
  await tauriEvents["popout-close"]({ payload: second });
  assert.equal(pd.open, true);
  pd.removeEventListener("cancel", stop);
  await tauriEvents["popout-close"]({ payload: second });
  assert.equal(pd.open, false);
  await timers.tick(1); await flush();
  assert.deepEqual(invokes.at(-1), ["popout_destroy", { label: second }]);
  await tauriEvents["popout-close"]({ payload: "popout-404" }); // a window with no popup just goes
  assert.deepEqual(invokes.at(-1), ["popout_destroy", { label: "popout-404" }]);
  // an unsaved crew popup and a popup that cannot go
  $("#np").showModal();
  key(document.body, "o", { code: "KeyO", altKey: true, shiftKey: true });
  assert.equal(notices.at(-1), "저장한 뒤에 앱 밖 새 창으로 옮길 수 있어요.");
  fire($("#ch"), "pointerdown", { button: 0, clientX: 10, clientY: 10 });
  fire($("#ch"), "pointerup", { clientX: -1, clientY: 10 });
  assert.equal(notices.at(-1), "저장한 뒤에 앱 밖 새 창으로 옮길 수 있어요.");
  $("#np").close();
  $("#plain").showModal();
  key(document.body, "o", { code: "KeyO", altKey: true, shiftKey: true });
  assert.equal(notices.at(-1), "이 창은 새 창으로 열 수 없어요.");
  $("#plain").classList.add("popout-root");
  key(document.body, "o", { code: "KeyO", altKey: true, shiftKey: true });
  fire($("#ph"), "pointerdown", { button: 0 });
  $("#plain").classList.remove("popout-root");
  // Alt+Shift+O moves the top popup where it sits
  $("#plain").setAttribute("data-popout", "{}"); await flush();
  $("#plain")._rect = { left: 40, top: 50, width: 400, height: 300 };
  const plain = $("#plain");
  key(document.body, "O", { code: "KeyO", altKey: true, shiftKey: true });
  assert.notEqual(plain.ownerDocument, document);
  assert.match(opened.at(-1)[2], /left=50,top=70/);
  plain.close(); await timers.tick(1); await flush();
  plain.removeAttribute("data-popout"); page.append(document.adoptNode(plain)); plain.classList.remove("popout-root");
  // no desktop app: it says so
  const core = window.__TAURI__.core;
  delete window.__TAURI__.core;
  plain.setAttribute("data-popout", "{}"); plain.showModal(); await flush(); await timers.tick(20);
  key(document.body, "o", { code: "KeyO", altKey: true, shiftKey: true });
  assert.equal(notices.at(-1), "새 창은 데스크톱 앱에서 열 수 있어요.");
  plain.close(); plain.removeAttribute("data-popout");
  window.__TAURI__.core = core;
  // outside click: press and release both on the backdrop
  page.append(document.adoptNode(pd)); pd.classList.remove("popout-root");
  window.failOpen = true; pd.showModal(); await flush(); await timers.tick(20); window.failOpen = false;
  pd._rect = { left: 100, top: 100, width: 400, height: 300 };
  fire(pd, "pointerdown", { clientX: 50, clientY: 50 });
  fire(pd, "click", { clientX: 50, clientY: 50 });
  assert.equal(pd.open, false);
  window.failOpen = true; pd.showModal(); await flush(); await timers.tick(20); window.failOpen = false;
  fire(pd, "pointerdown", { clientX: 150, clientY: 150 }); // inside
  fire(pd, "click", { clientX: 150, clientY: 150 });
  assert.equal(pd.open, true);
  pd.close();
});

test("in a popout window: Esc closes its popup, the next popup it opens stays there, and code-opened menus follow", async () => {
  add(`<dialog id="w1" data-popout='{}' data-popout-title=""><div class="dialog-head">a</div>
    <div class="field"><span>이름</span><input id="kn"></div><select id="ks"><option>가</option><option>나</option></select></dialog>`);
  const w1 = $("#w1");
  const dressed = [];
  window.ArkismPopoutSetup.probe = (d) => dressed.push(d);
  w1.showModal(); await flush(); await timers.tick(20);
  delete window.ArkismPopoutSetup.probe;
  const kd = w1.ownerDocument, label = opened.at(-1)[1];
  assert.notEqual(kd, document);
  assert.deepEqual(dressed, [kd], "other scripts' wiring runs on the new popout document");
  assert.deepEqual(window.ArkismPopout.setups(kd), ["zoomKeys", "combo", "contextMenu", "probe"]);
  assert.equal(kd.title, "Arkism");
  assert.equal(window.ArkismPopout.current(), document, "the app, while that window has no focus");
  kd._focus = true; // the user is in that window now
  assert.deepEqual(window.ArkismPopout.docs(), [kd]);
  assert.equal(window.ArkismPopout.current(), kd);
  // its select opens the app's list there, and the right-click menu opens there, kept inside that window
  const ks = kd.querySelector("#ks"), kn = kd.querySelector("#kn");
  fire(ks, "pointerdown", { button: 0 });
  assert.equal(kd.querySelector(".combo-pop")?._popover, true);
  key(ks, "Escape");
  assert.equal(kd.querySelector(".combo-pop")._popover, false);
  fire(kn, "contextmenu", { clientX: 700, clientY: 10 });
  const ctx = kd.querySelector(".ctx-menu");
  assert.ok(ctx);
  assert.equal(ctx.style.left, "1192px", "kept inside that window's 600px, not the app's 1280px");
  key(ctx, "Escape");
  assert.equal(kd.querySelector(".ctx-menu"), null);
  // a field it asks for is marked there
  window.ArkismNeed("이름", "이름을 넣어 주세요.");
  assert.ok(kn.classList.contains("field-need"));
  assert.equal(kd.activeElement, kn);
  // look changes and the zoom keys reach that window too
  window.ArkismLook.set({ theme: "dark", font: "sm" });
  assert.equal(kd.documentElement.getAttribute("data-theme"), "dark");
  assert.equal(kd.documentElement.style.getPropertyValue("--fs"), "1");
  key(kn, "=", { ctrlKey: true });
  assert.equal(kd.documentElement.style.zoom, "1.1");
  window.ArkismLook.set({ theme: "light", font: "lg", zoom: 1 });
  // a confirm it asks for and a menu it puts on the page open there, not in the app; the confirm stays modal, focus kept
  const ask = document.createElement("dialog"); dom.parseHTML(document, `<button>취소</button><button id="ok">확인</button>`, ask); document.body.append(ask); ask.showModal();
  ask.querySelector("#ok").focus(); await flush();
  assert.equal(ask.ownerDocument, kd);
  assert.equal(ask.classList.contains("popout-root"), false);
  assert.ok(ask.matches(":modal") && kd._topLayer.includes(ask), "modal in that window, so the popup under it waits");
  assert.equal(kd.activeElement, ask.querySelector("#ok"));
  // Esc there closes the top popup (the confirm), the way it does here
  key(ask.querySelector("#ok"), "Escape");
  assert.equal(ask.open, false);
  assert.equal(w1.open, true);
  ask.showModal(); await flush();
  const menu = document.createElement("div"); menu.className = "auto-menu"; document.body.append(menu); await flush();
  assert.equal(menu.ownerDocument, kd);
  const plainDiv = document.createElement("div"); document.body.append(plainDiv); await flush();
  assert.equal(plainDiv.ownerDocument, document, "only floating things move");
  plainDiv.remove();
  // closing the confirm keeps the window: its popup is still open there
  ask.close(); menu.remove();
  await timers.tick(1); await flush();
  assert.notDeepEqual(invokes.at(-1), ["popout_destroy", { label }]);
  // a popup that swaps itself for the next keeps the window
  w1.close();
  const next = document.createElement("dialog"); next.dataset.popout = "{}"; document.body.append(next); next.showModal(); await flush();
  assert.equal(next.ownerDocument, kd);
  assert.ok(next.classList.contains("popout-root"), "the next popup fills the window");
  await timers.tick(1); await flush();
  assert.notDeepEqual(invokes.at(-1), ["popout_destroy", { label }]);
  kd._focus = false;
  next.close(); await timers.tick(1); await flush();
  assert.deepEqual(invokes.at(-1), ["popout_destroy", { label }]);
});

test("window buttons minimize, maximize, close (asking a popout popup first) and move into a top modal", async () => {
  const bar = $("#window-bar");
  assert.equal(bar.hidden, false);
  await flush();
  const max = bar.querySelector('[data-win="max"]');
  assert.equal(max.getAttribute("aria-label"), "최대화");
  bar.querySelector('[data-win="min"]').click();
  max.click();
  await flush();
  assert.equal(max.getAttribute("aria-label"), "이전 크기로");
  assert.ok(max.classList.contains("on"));
  resized();
  bar.querySelector('[data-win="close"]').click();
  assert.deepEqual(winCalls, ["min", "max", "close"]);
  add(`<dialog id="root" class="popout-root"></dialog><dialog id="cover"></dialog><dialog id="small"></dialog>`);
  const root = $("#root");
  root.showModal();
  let stopped = true;
  root.addEventListener("cancel", (e) => { if (stopped) e.preventDefault(); });
  bar.querySelector('[data-win="close"]').click();
  assert.equal(root.open, true);
  stopped = false;
  bar.querySelector('[data-win="close"]').click();
  assert.equal(root.open, false);
  assert.equal(winCalls.length, 3);
  const cover = $("#cover");
  cover._rect = { left: 0, top: 0, width: 1280, height: 800 };
  cover.showModal();
  await flush();
  assert.equal(bar.parentNode, cover);
  cover.close();
  await flush();
  assert.equal(bar.parentNode, document.body);
  $("#small")._rect = { left: 100, top: 100, width: 10, height: 10 };
  $("#small").showModal();
  await flush();
  assert.ok(bar.classList.contains("under-modal"));
  // a popout window marks its popup popout-root (full window) only after it opened: the strip moves in then (beb626a6)
  $("#small")._rect = { left: 0, top: 0, width: 1280, height: 800 };
  $("#small").classList.add("popout-root");
  await flush();
  assert.equal(bar.parentNode, $("#small"));
  $("#small").close();
  fire(window, "resize");
  assert.equal(bar.classList.contains("under-modal"), false);
});

test("Ctrl +, Ctrl − and Ctrl 0 zoom any screen; other keys pass", () => {
  const look = window.ArkismLook;
  assert.equal(document.documentElement.getAttribute("data-theme"), "light"); // the saved look applies at start
  assert.equal(look.get().font, "lg");
  key(document.body, "=", { ctrlKey: true });
  assert.equal(look.get().zoom, 1.1);
  key(document.body, "+", { metaKey: true });
  key(document.body, "-", { ctrlKey: true });
  assert.equal(look.get().zoom, 1.1);
  const e = key(document.body, "0", { ctrlKey: true });
  assert.equal(e.defaultPrevented, true);
  assert.equal(document.documentElement.style.zoom, "1");
  assert.equal(key(document.body, "x", { ctrlKey: true }).defaultPrevented, false);
  assert.equal(key(document.body, "=", { ctrlKey: true, altKey: true }).defaultPrevented, false);
});

test("a zoomed page counts the room it has left: rules for narrow windows and sizes in vw/vh follow the zoom", () => {
  const look = window.ArkismLook, rule = (css) => ({ style: { cssText: css } }), when = (text, ...rules) => ({ media: { mediaText: text }, cssRules: rules });
  const drawer = rule("width: min(480px, 100vw);"), frame = rule("height: 100dvh; max-height: calc(100vh - 32px);");
  const narrow = when("(max-width: 1180px)", drawer), wide = when("(min-width: 1181px) and (max-width: 1560px)"), dark = when("(prefers-color-scheme: dark)");
  const texts = () => [narrow, wide, dark].map((r) => r.media.mediaText).concat([drawer, frame].map((r) => r.style.cssText));
  document.styleSheets = [{ get cssRules() { throw new Error("not loaded"); } }, { cssRules: [frame, narrow, wide, dark] }];
  try {
    const written = texts();
    look.set({ zoom: 1.6 });
    assert.deepEqual(texts(), ["(max-width: 1888px)", "(min-width: 1889px) and (max-width: 2496px)", "(prefers-color-scheme: dark)",
      "width: min(480px, 62.5vw);", "height: 62.5dvh; max-height: calc(62.5vh - 32px);"]);
    for (const zoom of [1.3, 0.7, 1.1]) look.set({ zoom });
    look.set({ theme: "dark" });
    assert.equal(narrow.media.mediaText, "(max-width: 1298px)", "only a new zoom writes them again");
    look.set({ theme: "light", zoom: 1 });
    assert.deepEqual(texts(), written, "back at 100% they are as the sheet has them");
  } finally { look.set({ theme: "light", zoom: 1 }); delete document.styleSheets; }
});

test("in a zoomed page a list opens at its field, the right-click menu at the pointer, and a popup follows the drag", () => {
  add(`<select id="z"><option>가</option><option>나</option></select><input id="zf"><dialog id="zd"><div class="dialog-head"><span id="zh">제목</span></div></dialog>`);
  // 160%: a box is drawn 1.6 times as large as its own pixels, 1.6 times as far from the corner
  const proto = window.Element.prototype, rect = Object.getOwnPropertyDescriptor(proto, "getBoundingClientRect"), width = Object.getOwnPropertyDescriptor(proto, "offsetWidth");
  const own = (n) => n._rect || { left: parseFloat(n.style.left) || 0, top: parseFloat(n.style.top) || 0, width: 200, height: 100 };
  proto.getBoundingClientRect = function () { const r = own(this), [left, top, w, h] = [r.left, r.top, r.width, r.height].map((v) => v * 1.6); return { left, top, width: w, height: h, right: left + w, bottom: top + h }; };
  Object.defineProperty(proto, "offsetWidth", { configurable: true, get() { return own(this).width; } });
  try {
    window.innerWidth = 1280; window.innerHeight = 800; // 800 by 500 of the page's own pixels
    const z = $("#z");
    z._rect = { left: 300, top: 100, width: 240, height: 30 };
    fire(z, "pointerdown", { button: 0 });
    const pop = $(".combo-pop");
    assert.deepEqual([pop.style.left, pop.style.top, pop.style.minWidth], ["300px", "134px", "240px"], "under the field, as wide as it");
    fire(z, "pointerdown", { button: 0 });
    z._rect = { left: 700, top: 450, width: 90, height: 30 };
    fire(z, "pointerdown", { button: 0 });
    assert.equal(pop.style.left, "592px", "kept inside the window");
    assert.equal(pop.style.maxHeight, "320px", "above the field, where there is room");
    fire(z, "pointerdown", { button: 0 });
    fire($("#zf"), "contextmenu", { clientX: 640, clientY: 320 });
    const menu = $(".ctx-menu");
    assert.deepEqual([parseFloat(menu.style.left) * 1.6, parseFloat(menu.style.top) * 1.6].map(Math.round), [640, 320]);
    key(menu, "Escape");
    const zd = $("#zd"); zd._rect = { left: 100, top: 100, width: 400, height: 200 }; zd.showModal();
    fire($("#zh"), "pointerdown", { button: 0, clientX: 200, clientY: 180, pointerId: 1 });
    fire(zd.querySelector(".dialog-head"), "pointermove", { clientX: 240, clientY: 212 });
    assert.equal(zd.style.translate, "25px 20px", "40 and 32 pixels of the window");
    fire(zd.querySelector(".dialog-head"), "pointerup", { clientX: 240, clientY: 212 });
    zd.close();
  } finally { Object.defineProperty(proto, "getBoundingClientRect", rect); Object.defineProperty(proto, "offsetWidth", width); }
});

test("with no saved language the first supported system language wins, else Korean", () => {
  const look = window.ArkismLook, nav = window.navigator, was = [nav.languages, nav.language];
  const sys = (languages, language = languages[0]) => { nav.languages = languages; nav.language = language; return look.get().lang; };
  try {
    assert.equal(sys(["ko-KR"]), "ko");
    assert.equal(sys(["ja-JP", "en-US"]), "ja");
    assert.equal(sys(["ru-RU", "zh-Hant-HK"]), "zh-TW", "an unsupported first choice falls to the next");
    assert.equal(sys(["zh-SG"]), "zh-CN");
    assert.equal(sys(["pt-BR"]), "pt");
    assert.equal(sys([], "de-AT"), "de");
    assert.equal(sys(["ru-RU", "uk"]), "ko");
    assert.equal(look.languages.length, 11);
  } finally { [nav.languages, nav.language] = was; }
});

test("the type-only contracts module loads with no runtime exports", async () => {
  assert.deepEqual(Object.keys(await import("./modules/contracts.mjs")), []);
});
