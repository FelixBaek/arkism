// @ts-check
// 설정 › 연결 › 연결된 앱 · API 키. The owner makes a key for an assistant app (one space, read or read-write,
// an expiry), sees it once to copy, lists the keys (never the key itself: only its first characters) and revokes one.
// Apps connected by OAuth sign-in are listed and revoked in the same place.
// Server: POST/GET/DELETE /v1/api-keys (internal/memory/api_keys.go); GET /v1/oauth/grants and
// POST /v1/oauth/grants/{id}/revoke (internal/memory/oauth_server.go), absent when OAuth is off.
window.ArkismApiKeys = (() => {
  "use strict";
  const ACCESS = { read: "읽기만", write: "읽고 쓰기" };
  const STATUS = { active: "사용 중", expired: "만료됨", revoked: "폐기됨" };
  const status = (k) => (k.kind === "oauth" && k.status === "revoked" ? "끊김" : STATUS[k.status] || k.status);
  const day = (iso) => (iso ? new Intl.DateTimeFormat(globalThis.ArkismI18n?.locale() || "ko-KR", { year: "numeric", month: "short", day: "numeric" }).format(new Date(iso)) : "");

  // An OAuth grant in the shape of a key row.
  const fromGrant = (g) => ({ id: g.id, kind: "oauth", name: g.client_name || g.client_id, access: g.access,
    status: g.revoked_at ? "revoked" : "active", last_used_at: g.refreshed_at || g.created_at || "" });

  // One row per key or OAuth app: name, access, status, a key's first characters, dates, and 폐기 or 연결 끊기 while active.
  function rows(items, deps, onRevoke) {
    const { el, button } = deps;
    if (!items.length) return [el("p", "pg-hint", "아직 만든 키가 없어요.")];
    return items.map((k) => {
      const row = el("div", `ak-row${k.status === "active" ? "" : " off"}`);
      const head = el("div", "ak-head");
      const name = el("span", "ak-name", k.name);
      name.setAttribute("data-no-i18n", "");
      head.append(name, el("span", "ak-chip", k.kind === "oauth" ? "OAuth" : "API 키"), el("span", "ak-chip", ACCESS[k.access] || k.access),
        el("span", `ak-chip${k.status === "active" ? "" : " off"}`, status(k)));
      const meta = el("div", "ak-meta");
      if (k.hint) { const hint = el("code", "ak-hint", `${k.hint}…`); hint.setAttribute("data-no-i18n", ""); meta.append(hint); }
      if (k.user_id) meta.append(el("span", "ak-when", `사용자 ${k.user_id}`));
      else if (k.kind !== "oauth") meta.append(el("span", "ak-when", "사용자 없이 저장한 기억만"));
      if (k.status === "active" && k.expires_at) meta.append(el("span", "ak-when", `만료 ${day(k.expires_at)}`));
      meta.append(el("span", "ak-when", k.last_used_at ? `마지막 사용 ${day(k.last_used_at)}` : "아직 안 씀"));
      row.append(head, meta);
      if (k.status === "active") row.append(button(k.kind === "oauth" ? "연결 끊기" : "폐기", "ghost small", null, () => onRevoke(k)));
      return row;
    });
  }

  // The create form's values as the request body; null with a reason when something is missing.
  function body(form, scope) {
    const name = form.name.trim();
    if (!name) return { error: "이름을 넣어 주세요." };
    const days = Number(form.days);
    const s = { workspace_id: scope.workspace_id, project_id: scope.project_id };
    if (form.user.trim()) s.user_id = form.user.trim();
    return { body: { scope: s, name, access: form.access === "write" ? "write" : "read", expires_in_days: days >= 1 && days <= 90 ? days : 90 } };
  }

  function dialog(title) {
    const dlg = document.createElement("dialog");
    dlg.className = "cn-confirm ak-dialog";
    const form = document.createElement("form");
    form.method = "dialog";
    const h = document.createElement("h2");
    h.textContent = title;
    form.append(h);
    dlg.append(form);
    dlg.addEventListener("close", () => dlg.remove());
    return { dlg, form };
  }

  function field(label, input) {
    const l = document.createElement("label");
    l.className = "ak-field";
    const span = document.createElement("span");
    span.textContent = label;
    l.append(span, input);
    return l;
  }

  /** @returns {HTMLSelectElement} */
  function select(options, value) {
    const s = /** @type {HTMLSelectElement} */ (document.createElement("select"));
    for (const [v, text] of options) { const o = document.createElement("option"); o.value = v; o.textContent = text; s.append(o); }
    s.value = value;
    return s;
  }

  // A refused key in the words of the field that is wrong. detail names it (apiKeyInputError); it is never shown.
  function refusal(e, user, own) {
    const code = e?.code, field = String(e?.detail || "").split(":")[0];
    if (code === "api_key_limit") return { text: "이 공간의 키가 너무 많아요. 안 쓰는 키를 폐기해 주세요." };
    if (code === "invalid_request" && field === "name") return { field, text: "이름은 80자 안의 보통 글자로 적어 주세요. 키나 비밀번호는 이름으로 쓸 수 없어요." };
    if (code === "invalid_request" && field === "scope.user_id") return { field: "user", text: "사용자 범위가 너무 길거나 쓸 수 없는 글자가 있어요." };
    if (code === "access_denied") return user && user !== own ? { field: "user", text: "이 계정이 맡은 사용자가 아니에요. 사용자 범위에 내 사용자를 적거나 비워 주세요." } : { text: "API 키는 이 공간의 주인만 만들 수 있어요." };
    return { text: `키를 만들지 못했어요 (${globalThis.ArkismFailure.words(e)}).` };
  }

  // 키 만들기: name, access, expiry and the user scope, by default the screen's own (a key without one finds only
  // memories saved without a user). send() makes the key while the form is still open, so a refusal keeps what was typed.
  // Resolves with the key or "".
  function askCreate(scope, send) {
    return new Promise((resolve) => {
      const { dlg, form } = dialog("API 키 만들기");
      const name = document.createElement("input");
      name.maxLength = 80;
      name.placeholder = "예: 휴대폰 비서";
      const access = select([["read", "읽기만 (기억 찾기·프로필)"], ["write", "읽고 쓰기 (위험한 기억은 내 확인을 기다려요)"]], "read");
      const days = select([["7", "7일"], ["30", "30일"], ["90", "90일"]], "90");
      const user = document.createElement("input");
      user.maxLength = 128;
      user.value = scope.user_id || "";
      user.placeholder = "비우면 사용자 없이 저장한 기억만";
      const err = document.createElement("p");
      err.className = "form-error";
      err.setAttribute("role", "alert");
      form.append(field("이름", name), field("권한", access), field("만료", days), field("사용자 범위", user), err);
      const row = document.createElement("div");
      row.className = "cn-confirm-btns";
      const mk = (label, value, cls) => { const b = document.createElement("button"); b.type = "submit"; b.value = value; b.className = cls; b.textContent = label; return b; };
      const ok = mk("만들기", "ok", "btn primary");
      row.append(mk("취소", "cancel", "btn"), ok);
      form.append(row);
      let key = "", sending = null;
      const wrong = (w) => { err.textContent = w.text; (w.field === "name" ? name : w.field === "user" ? user : ok).focus(); };
      form.addEventListener("submit", (e) => {
        if (/** @type {HTMLButtonElement | null} */ (e.submitter)?.value === "cancel") return;
        e.preventDefault();
        if (ok.disabled) return;
        err.textContent = "";
        const made = body({ name: name.value, access: access.value, days: days.value, user: user.value }, scope);
        if (made.error) { wrong({ field: "name", text: made.error }); return; }
        ok.disabled = true;
        sending = send(made.body).then((r) => { key = r.key; }, (x) => refusal(x, user.value.trim(), scope.user_id))
          .then((refused) => { ok.disabled = false; if (refused) wrong(refused); else dlg.close(); });
      });
      // Closed while the server still makes the key: it exists then, so it is shown all the same.
      dlg.addEventListener("close", () => { void Promise.resolve(sending).then(() => resolve(key)); });
      document.body.append(dlg);
      dlg.showModal();
      name.focus();
    });
  }

  // The key, once: a read-only field, 복사, and the warning that it will not be shown again.
  function showOnce(key, copy) {
    return new Promise((resolve) => {
      const { dlg, form } = dialog("키를 지금 복사해 두세요");
      const p = document.createElement("p");
      p.textContent = "이 창을 닫으면 키를 다시 볼 수 없어요. 앱에는 Authorization: Bearer 뒤에 이 키를 넣어요.";
      const input = document.createElement("input");
      input.className = "cn-confirm-input ak-key";
      input.readOnly = true;
      input.value = key;
      input.setAttribute("data-no-i18n", "");
      input.addEventListener("focus", () => input.select());
      const row = document.createElement("div");
      row.className = "cn-confirm-btns";
      const copyBtn = document.createElement("button");
      copyBtn.type = "button";
      copyBtn.className = "btn";
      copyBtn.textContent = "복사";
      copyBtn.addEventListener("click", async () => { copyBtn.textContent = (await copy(key, copyBtn)) ? "복사했어요" : "직접 선택해 복사해 주세요"; });
      const done = document.createElement("button");
      done.type = "submit";
      done.value = "ok";
      done.className = "btn primary";
      done.textContent = "닫기";
      row.append(copyBtn, done);
      form.append(p, input, row);
      dlg.addEventListener("close", () => { input.value = ""; resolve(); });
      document.body.append(dlg);
      dlg.showModal();
      input.focus();
    });
  }

  // A popout window's own clipboard: the main window's refuses the write while the popout has focus (popout-setup.test.js).
  const copyText = async (text, from) => {
    try { await from.ownerDocument.defaultView.navigator.clipboard.writeText(text); return true; } catch (_) { return false; }
  };

  // The settings group; reload reads its list again. ctx: { el, button, group, request, query, scope(), notice }.
  function section(ctx) {
    const { el, button, group, request, query, notice } = ctx;
    const g = group("연결된 앱 · API 키");
    const list = el("div", "ak-list");
    const deps = { el, button };
    async function load() {
      try {
        const [keys, grants] = await Promise.all([request(`/v1/api-keys?${query()}`),
          request(`/v1/oauth/grants?${query()}`).catch(() => ({ items: [] }))]); // OAuth off answers 404
        const all = [...(keys.items || []), ...(grants.items || []).map(fromGrant)], live = (k) => (k.status === "active" ? 0 : 1);
        list.replaceChildren(...rows(all.sort((a, b) => live(a) - live(b)), deps, revoke)); // what still works comes first
      } catch (e) {
        list.replaceChildren(el("p", "pg-hint warn", e?.status === 403 ? "API 키는 이 공간의 주인만 관리할 수 있어요." : "키 목록을 불러오지 못했어요."));
      }
    }
    async function revoke(k) {
      const app = k.kind === "oauth";
      if (!(await (app ? window.ask("이 앱의 연결을 끊을까요?\n이 앱은 바로 기억을 읽거나 쓸 수 없어요. 다시 쓰려면 새로 연결해야 해요.", "연결 끊기")
        : window.ask("이 키를 폐기할까요?\n이 키를 쓰는 앱은 바로 연결이 끊겨요. 되돌릴 수 없어요.", "폐기")))) return;
      try {
        if (app) {
          const s = ctx.scope();
          await request(`/v1/oauth/grants/${encodeURIComponent(k.id)}/revoke`, { method: "POST", body: JSON.stringify({ scope: { workspace_id: s.workspace_id, project_id: s.project_id } }) });
        } else await request(`/v1/api-keys/${encodeURIComponent(k.id)}?${query()}`, { method: "DELETE" });
        notice(app ? "연결을 끊었어요." : "키를 폐기했어요.");
      } catch (_) { notice(app ? "연결을 끊지 못했어요." : "키를 폐기하지 못했어요."); }
      await load();
    }
    async function create() {
      const key = await askCreate(ctx.scope(), (made) => request("/v1/api-keys", { method: "POST", body: JSON.stringify(made) }));
      if (!key) return;
      await showOnce(key, copyText);
      await load();
    }
    const acts = el("div", "pg-actions");
    acts.append(button("키 만들기", "primary", null, create));
    g.append(list, acts);
    void load();
    return Object.assign(g, { reload: load });
  }

  return { rows, body, section, fromGrant };
})();
