// @ts-check
// 설정 › 연결 › 연결 요청. An assistant that asks to be connected waits on its page in the browser with a short
// number. The owner finds the same number here and answers 허용하기 or 거절하기; that page then goes on by itself.
// Server: GET /v1/oauth/requests and POST /v1/oauth/requests/{id}/decide (internal/memory/oauth_requests.go),
// absent when sign-in for assistants is off or the server is older. The group shows only while something waits.
window.ArkismConnectRequests = (() => {
  "use strict";
  const EVERY = 5000; // the server forgets a request after ten minutes, and its page waits for the answer
  const SETTLE = 700; // cards moved under the pointer: a click this soon was meant for the card before
  const MISSING = new Set([403, 404, 405]); // off, an older server, or not the owner: nothing to ask again

  // The reader 검토 and this group share. null: this connection has no such list.
  function reader({ request, query, generation }) {
    let gone = null;
    return async () => {
      const g = generation();
      if (gone === g) return null;
      try { return (await request(`/v1/oauth/requests?${query()}`)).items || []; } catch (e) {
        if (MISSING.has(e?.status)) gone = g;
        return null;
      }
    };
  }

  // The one row of 검토 while requests wait.
  const todo = (items, open) => ({ id: "connect", n: items?.length || 0, icon: "plug", label: "연결 요청", title: `연결 요청 ${items?.length || 0}개`,
    sub: "직접 시작한 연결인지 번호를 확인하고 답해 주세요", warn: true, action: "확인하기", run: open, preview: [] });

  const until = (iso) => new Intl.DateTimeFormat(globalThis.ArkismI18n?.locale() || "ko-KR", { hour: "numeric", minute: "2-digit" }).format(new Date(iso));

  // 읽기만 or 읽고 쓰기, only when the assistant asked for writing. Reading is what it gets unless the owner says more.
  function access(r, el) {
    if (r.access !== "write") return { node: el("span", "", "읽기만"), value: () => "read" };
    const box = el("span", "cr-access"), inputs = [];
    box.setAttribute("role", "radiogroup");
    box.setAttribute("aria-label", "권한");
    for (const [value, text] of [["read", "읽기만"], ["write", "읽고 쓰기"]]) {
      const label = el("label"), input = /** @type {HTMLInputElement} */ (el("input"));
      input.type = "radio"; input.name = `cr-${r.id}`; input.value = value; input.checked = value === "read";
      label.append(input, el("span", "", text));
      box.append(label);
      inputs.push(input);
    }
    return { node: box, value: () => (inputs[1].checked ? "write" : "read") };
  }

  function card(r, deps, answer) {
    const { el, button, scope } = deps, plain = (n) => { n.setAttribute("data-no-i18n", ""); return n; };
    const box = el("article", "cr-card"), head = el("h3", "cr-name"), facts = el("dl", "cr-facts");
    const fact = (label, ...value) => { const d = el("dd"); d.append(...value); facts.append(el("dt", "", label), d); };
    // the name is what the assistant calls itself, so it stands apart from the app's own words
    head.append(plain(el("bdi", "", r.client_name || r.redirect_host)));
    const where = [plain(el("strong", "cr-host", r.redirect_host)), plain(el("small", "cr-uri", r.redirect_uri))];
    if (r.loopback) where.push(el("small", "", "연결을 시작한 컴퓨터의 프로그램이에요."));
    const s = scope(), can = access(r, el);
    fact("확인 번호", plain(el("strong", "cr-number", r.number)));
    fact("답을 받는 곳", ...where);
    fact("공간", plain(el("span", "", `${s.workspace_id} / ${s.project_id}`)));
    fact("권한", can.node);
    const acts = el("div", "cr-acts"), buttons = [];
    const act = (label, cls, decision) => { const b = button(label, cls, null, () => answer(r, decision, can.value(), buttons)); buttons.push(b); acts.append(b); };
    acts.append(el("span", "cr-until", `${until(r.expires_at)}까지`));
    act("거절하기", "", "deny");
    act("허용하기", "primary", "approve");
    box.append(head, facts, el("p", "cr-warn", "연결 화면의 번호와 같을 때만 허용하세요. 직접 시작한 연결이 아니면 거절하세요."), acts);
    return box;
  }

  const failed = (e) => (e?.status === 404 ? "이미 끝났거나 시간이 지난 요청이에요." : e?.status === 403 ? "연결 요청은 이 공간의 주인만 답할 수 있어요."
    : `답을 보내지 못했어요 (${globalThis.ArkismFailure.words(e)}).`);

  // ctx: { el, button, group, request, query, scope(), notice, generation(), changed() }. changed: a new app may be connected.
  function section(ctx) {
    const { request, notice } = ctx, g = ctx.group("연결 요청"), list = ctx.el("div", "cr-list"), read = reader(ctx), cards = new Map();
    let movedAt = 0, first = true, joining = 0, told = "";
    g.hidden = true;
    g.append(list);
    // Cards stay as they are while their request waits, so a choice made in one and the focus are not lost.
    function draw(items) {
      const now = new Set(items.map((r) => r.id));
      for (const [id, node] of cards) if (!now.has(id)) { node.remove(); cards.delete(id); movedAt = performance.now(); }
      for (const r of items) if (!cards.has(r.id)) { const node = card(r, ctx, answer); cards.set(r.id, node); list.append(node); }
      g.hidden = !items.length;
      if (String([...now]) !== told) { told = String([...now]); window.dispatchEvent(new CustomEvent("arkism:connects", { detail: items })); }
    }
    async function load() {
      const items = await read();
      if (items) draw(items);
    }
    async function answer(r, decision, wanted, buttons) {
      if (performance.now() - movedAt < SETTLE) return;
      const s = ctx.scope();
      for (const b of buttons) b.disabled = true;
      try {
        await request(`/v1/oauth/requests/${encodeURIComponent(r.id)}/decide`, { method: "POST",
          body: JSON.stringify({ scope: { workspace_id: s.workspace_id, project_id: s.project_id }, decision, ...(decision === "approve" ? { access: wanted } : {}) }) });
        notice(decision === "approve" ? "연결을 허용했어요. 연결 화면이 곧 이어서 끝내요." : "연결을 거절했어요.");
        if (decision === "approve") joining = 6;
      } catch (e) {
        notice(failed(e));
        for (const b of buttons) b.disabled = false;
      }
      await load();
    }
    async function watch() {
      if (!first && !g.isConnected) return; // another screen is open
      first = false;
      if (!document.hidden) await load();
      if (joining > 0) { joining--; ctx.changed?.(); } // the assistant finishes a moment after the answer
      setTimeout(watch, EVERY);
    }
    void watch();
    return g;
  }

  return { reader, todo, section };
})();
