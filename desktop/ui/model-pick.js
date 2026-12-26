// @ts-check
// One rule for every model picker (설정 › 역할별 모델·AI 도구, 라우팅 설정, Flow 단계 모델): models of a connected provider
// show; the rest wait behind 「연결 안 된 모델도 보기」, greyed with 연결 필요 and a way to connect. A saved pick whose provider
// is not connected is never hidden: it stays picked, marked 연결 필요.
(() => {
  const MORE = "\u0000more", CONNECT = "\u0000connect"; // values no model name has
  const OFF = "연결 필요", REFUSED = "이 지역에서 못 씀"; // REFUSED: signed in, but its company keeps the model from this place (group.why says so)
  // What a provider|model option saves. A group billed by API key (models.pickerGroups) saves provider|api|model, so the
  // same model on the subscription (provider|model, as every pick saved before) is a separate choice.
  const pickValue = (p, m) => (p.billing === "api" ? `${p.id}|api|${m}` : `${p.id}|${m}`);
  // A saved value back as { provider, model, via }: via is the billing of the group it came from ("" = as the runner is set up).
  function parsePick(value, groups = []) {
    const parts = String(value || "").split("|");
    if (parts.length < 2) return { provider: "", model: parts[0] || "", via: "" };
    if (parts.length === 3 && parts[1] === "api") return { provider: parts[0], model: parts[2], via: "api" };
    const g = groups.find((x) => x.id === parts[0] && x.billing !== "api" && x.models.includes(parts[1]));
    return { provider: parts[0], model: parts[1], via: g?.billing || "" };
  }

  // groups: [{ name, models, usable, why }] (usable missing = connected). valueFor(group, model) is what an option saves.
  // → shown: the groups to draw, each with the models to list and off (not connected); hidden: how many models wait behind the toggle;
  //   currentOff: the saved pick is one of the not connected models (its group's why, when it has one).
  function plan(groups, current = "", valueFor = pickValue, all = false) {
    const shown = [];
    const picks = (p) => (m) => !!current && valueFor(p, m) === current;
    // a name several providers offer is fine while one of them is connected
    const onElsewhere = groups.some((p) => p.usable !== false && p.models.some(picks(p)));
    let hidden = 0;
    /** @type {boolean | string} */
    let currentOff = false;
    for (const p of groups) {
      const off = p.usable === false;
      const picked = picks(p);
      if (off && !onElsewhere && p.models.some(picked)) currentOff = p.why || true;
      const models = off && !all ? p.models.filter((m) => !onElsewhere && picked(m)) : p.models;
      if (off && !all) hidden += p.models.length - models.length;
      if (models.length) shown.push({ ...p, models, off });
    }
    // subscriptions (Max, Pro …) first, then API keys, the not connected ones last (asked: 구독/API 구분)
    const rank = (p) => (p.off ? 2 : p.billing ? Number(p.billing === "api") : (p.badges || []).some((b) => b !== "API") ? 0 : 1); // no badge (a hand-added endpoint) counts as API
    for (const p of shown) p.via = ["sub", "api", "off"][rank(p)];
    shown.sort((a, b) => rank(a) - rank(b));
    return { shown, hidden, currentOff };
  }

  // Draws the groups into sel after the options the screen already put there (기본값, 자동 …), keeps current picked and, when
  // current is in no list at all (turned off since, saved without a provider), adds it so the screen still shows the saved pick.
  // group(p, value) → <optgroup>: the screen's own drawing (models.modelGroup). onConnect: opens where providers connect;
  // without it (an unsaved editor that a jump would lose) the not connected rows only say 연결 필요.
  // Call before the screen adds its change listener: picking 보기 or 연결하러 가기 is not a pick and never reaches it.
  function fill(sel, groups, { current = "", valueFor = pickValue, group, onConnect = null }) {
    let all = false, added = [];
    const opt = (text, value) => { const o = document.createElement("option"); o.textContent = text; o.value = value; return o; };
    function draw() {
      for (const n of added) n.remove();
      added = [];
      const { shown, hidden, currentOff } = plan(groups, current, valueFor, all);
      const both = shown.some((p) => p.via === "sub") && shown.some((p) => p.via === "api");
      for (const [i, p] of shown.entries()) {
        if (both && p.via !== "off" && p.via !== shown[i - 1]?.via) { const h = opt(p.via === "sub" ? "구독으로 쓰는 모델" : "API 키로 쓰는 모델", `\u0000${p.via}`); h.disabled = true; h.dataset.section = ""; added.push(h); }
        const g = group(p, (m) => valueFor(p, m));
        // the closed picker shows only the picked row: it says the billing too (the open list keeps the bare name, data-name)
        if (p.billing) for (const o of g.children) { o.dataset.name = o.textContent; o.label = `${o.textContent} · ${p.billing === "api" ? "API" : (p.badges || []).join(", ") || "구독"}`; }
        if (p.off) {
          const need = p.why ? REFUSED : OFF;
          g.label = `${g.label} · ${need}`;
          for (const o of [...g.children]) {
            o.dataset.hint = need;
            if (currentOff && o.value === current) o.textContent = `${need} · ${o.textContent}`; // the saved pick: kept, the warning first so a narrow select still shows it
            else o.disabled = true; // runs would fail until the provider is connected
          }
        }
        added.push(g);
      }
      if (current && ![...sel.options, ...added.flatMap((g) => [...g.children])].some((o) => o.value === current)) added.push(opt((current.split("|").pop() || current).replace(/^antigravity-/, ""), current));
      if (hidden) added.push(opt(`연결 안 된 모델도 보기 (${hidden}개)`, MORE));
      if (onConnect && (currentOff === true || all && shown.some((p) => p.off && !p.why))) added.push(opt("모델 연결하러 가기 ›", CONNECT));
      sel.append(...added);
      sel.value = current;
      warn(currentOff);
    }
    function warn(off) {
      sel.classList.toggle("model-off", !!off);
      sel.title = typeof off === "string" ? off : off ? "이 모델은 제공자가 연결되지 않아 지금은 못 써요. 설정 › 에이전트에서 로그인하거나 키를 넣어요." : "";
    }
    sel.addEventListener("change", (e) => {
      if (sel.value === MORE) {
        e.stopImmediatePropagation(); all = true; draw();
        // the app's drop-down (combo.js) closed on the pick: open it again so the rows just added are in view
        if (globalThis.MouseEvent) setTimeout(() => sel.dispatchEvent(new MouseEvent("pointerdown", { bubbles: true, button: 0 })));
      }
      else if (sel.value === CONNECT) { e.stopImmediatePropagation(); sel.value = current; onConnect?.(); }
      else { current = sel.value; warn(plan(groups, current, valueFor).currentOff); } // the screen saves it; a later redraw keeps it picked
    });
    draw();
    return sel;
  }

  // A Claude model id as people read it: claude-haiku-5-5 → Claude Haiku 5.5; anything else as it is.
  /** @param {string} id */
  const claudeName = (id) => String(id).replace(/^antigravity-/, "").replace(/^claude-([a-z])([a-z]+)-(\d+)(?:-(\d{1,2}))?(?:-\d{8})?$/, (_, a, rest, major, minor) => `Claude ${a.toUpperCase()}${rest} ${major}${minor ? `.${minor}` : ""}`);

  const api = { plan, fill, pickValue, parsePick, claudeName, MORE, CONNECT };
  globalThis.ArkismModelPick = api;
  if (typeof module !== "undefined") module.exports = api;
})();
