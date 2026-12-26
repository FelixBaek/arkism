// Where a memory was said: who · title (or project) · date, and 대화 보기, which shows the whole conversation in the place of what
// was there, opened at the message the memory came from. No window opens. Names, titles and messages are data, drawn as plain text.
const TRUSTED = "data_only_untrusted";
const STATES = { expired: "보관된 대화가 만료됐거나 지워졌어요.", unsupported: "이 형식의 대화는 아직 볼 수 없어요." };

export function createConversationOrigin(deps) {
  const { el, raw, button } = deps;
  const SL = () => window.ArkismSessionList;
  const locale = () => globalThis.ArkismI18n?.locale() || "ko-KR";
  const day = (at) => SL().day(at, locale());
  const post = (path, data) => deps.request(path, { method: "POST", body: JSON.stringify({ scope: deps.state.scope, ...data }) });
  const who = (c) => (c.agent ? deps.savedFromName(c.agent) : c.app || "");
  const typed = (c) => c.channel === "app" || c.agent === "arkism_desktop"; // written in this app, so there was no conversation

  // The conversations of one record; null when the server does not tell (an older one, or no right to ask).
  async function read(id, collection = "memories") {
    const r = await post("/v1/memories/conversations", { ids: [id], collection }).catch(() => null);
    const item = r?.authority === TRUSTED && Array.isArray(r.items) ? r.items.find((x) => x?.id === id) : null;
    return item?.conversation ? [item.conversation, ...(item.other_conversations || [])] : null;
  }

  function note(c) {
    if (!c.known) return typed(c) ? "Arkism 앱에서 직접 쓴 기억이에요." : "어디서 나눈 대화인지 몰라요.";
    if (c.full_text === "available") return "";
    if (c.full_text !== "expired") return "볼 수 있는 대화 원문이 없어요.";
    const text = c.deleted ? "사람이 지운 대화라 원문이 없어요" : "대화 원문은 지워졌어요", at = day(c.expired_at);
    return at ? `${text} · ${at}` : `${text}.`;
  }
  // The link an assistant gave to its own chat: opened outside, https only. The button names the site it goes to.
  function outside(c) {
    if (!/^https:\/\//i.test(c.url || "") || !URL.canParse(c.url)) return null;
    const a = el("a", "btn ghost small cv-link", "원래 대화 열기"); a.href = c.url; a.target = "_blank"; a.rel = "noopener noreferrer";
    a.append(raw(el("span", "cv-host", new URL(c.url).hostname)));
    return a;
  }
  // One line for each conversation. view: {page: the box whose content gives way to the conversation, hide: a box out of the way meanwhile, back: where ← goes}
  function lines(list, view) {
    const box = el("div", "cv-list");
    box.append(...list.map((c) => line(c, view)));
    return box;
  }
  function line(c, view) {
    const row = el("div", "cv-row"), where = el("div", "cv-where"), acts = el("div", "cv-acts"), say = note(c), link = outside(c);
    const said = typed(c) && !c.known ? [] : [who(c), c.title || c.project].filter(Boolean), at = day(c.at), text = raw(el("p", "cv-line", said.join(" · ")));
    if (at) text.append(said.length ? " · " : "", el("span", "cv-day", at));
    if (said.length || at) where.append(text);
    if (say) where.append(el("p", "cv-note", say));
    if (link) acts.append(link);
    if (c.full_text === "available" && c.archive_id) {
      const open = button("대화 보기", "small", null, () => show(c, view, open, row));
      acts.append(open);
    }
    row.append(where, ...(acts.childNodes.length ? [acts] : []));
    return row;
  }

  // The same nodes come back on ←, where they were: open 자세히, typed text and scroll stay.
  function show(c, view, trigger, row) {
    const { page, hide, back } = view;
    const kept = [...page.childNodes], tops = [];
    for (let n = page; n; n = n.parentElement) if (n.scrollTop) tops.push([n, n.scrollTop]);
    const root = el("section", "cv-read"), title = raw(el("h2", "cv-title", c.title || c.project || who(c) || day(c.at)));
    root.dataset.syncDirty = ""; // the ten-second refresh leaves the page alone while someone reads
    const bar = el("div", "cv-bar"), acts = el("div", "cv-acts"), link = outside(c);
    const leave = (to) => {
      page.replaceChildren(...kept); if (hide) hide.hidden = false;
      for (const [n, top] of tops) n.scrollTop = top;
      to.focus({ preventScroll: true });
    };
    const erase = button("대화 지우기", "ghost small", "trash", () => { ask.hidden = false; erase.hidden = true; no.focus(); });
    const { ask, no } = eraser(c, () => { ask.hidden = true; erase.hidden = false; erase.focus(); }, () => {
      const gone = line(c, view); gone.tabIndex = -1;
      row.replaceWith(gone); leave(gone);
    });
    acts.append(...(link ? [link] : []), erase);
    bar.append(button(back, "ghost small", "arrow-left", () => leave(trigger)), acts);
    root.append(bar, ask, title, raw(el("p", "meta", [c.title || c.project ? who(c) : "", c.title && c.project, day(c.at)].filter(Boolean).join(" · "))));
    if (hide) hide.hidden = true;
    page.replaceChildren(root);
    title.tabIndex = -1; title.focus({ preventScroll: true }); root.scrollIntoView?.({ block: "nearest" });
    reader(root, c);
  }

  // The question before a conversation is deleted, in the page itself. The server deletes every log of the session.
  function eraser(c, cancel, done) {
    const ask = el("div", "cv-ask"), failed = el("p", "cv-note"), acts = el("div", "cv-acts"), no = button("취소", "ghost small", null, cancel);
    failed.setAttribute("role", "status");
    const yes = button("지우기", "danger small", null, async () => {
      no.disabled = yes.disabled = true; failed.textContent = "지우는 중…";
      try {
        const r = await post("/v1/usage/sessions/delete", { archive_ids: [c.archive_id] });
        if (!r?.deleted?.includes(c.archive_id)) throw new Error("invalid_response");
        Object.assign(c, { full_text: "expired", deleted: true, expired_at: new Date().toISOString(), title: "", project: "", archive_id: undefined, message: undefined });
        if (ask.isConnected) done();
      } catch (e) {
        failed.textContent = /access_denied/.test(e?.message || "") ? "지울 권한이 없어요." : `지우지 못했어요 (${globalThis.ArkismFailure.words(e)}).`;
        no.disabled = yes.disabled = false;
      }
    });
    acts.append(no, yes); ask.hidden = true;
    ask.append(el("strong", "", "이 대화를 지울까요?"), el("p", "cv-note", "보관된 대화가 지워지고 되돌릴 수 없어요. 에이전트의 원래 파일과 기억 내용은 남아요."), failed, acts);
    return { ask, no };
  }

  // 30 messages a page. "message" starts at the one the memory came from, "start" at the first, "more" goes on.
  function reader(root, c) {
    const kept = el("p", "meta"), lost = el("p", "meta", "기억이 나온 메시지를 찾지 못해 처음부터 보여요."), list = el("div", "ss-msgs"), secret = el("p", "ss-note"), status = el("p", "meta");
    status.setAttribute("role", "status");
    let next = "", last = null, said = null, hidden = 0, busy = false, begun = false, failed = "";
    const turn = button("처음부터 보기", "small cv-turn", null, () => load(begun ? "message" : "start"));
    const more = button("메시지 더 보기", "small cv-more", null, () => load(failed || "more"));
    lost.hidden = secret.hidden = turn.hidden = more.hidden = true;
    root.append(kept, lost, turn, list, secret, status, more);

    async function load(how) {
      if (busy) return;
      busy = true; turn.disabled = more.disabled = true; status.textContent = "불러오는 중…";
      try {
        const r = await post("/v1/usage/sessions/transcript", { archive_id: c.archive_id, limit: 30, ...(how === "more" ? { after: next } : how === "message" ? { message: c.message } : {}) });
        if (!root.isConnected) return;
        if (r?.authority !== TRUSTED || !Array.isArray(r.items)) throw new Error("invalid_response");
        if (how !== "more") { list.replaceChildren(); last = null; hidden = 0; begun = !r.at_message; }
        if (r.at_message) said = r.items[0] || null;
        draw(r); failed = "";
        lost.hidden = how !== "message" || !!r.at_message || r.state !== "active";
        turn.hidden = !said; turn.textContent = begun ? "기억이 나온 메시지로 가기" : "처음부터 보기";
        status.textContent = list.childNodes.length || next ? "" : STATES[r.state] || "보여 줄 대화가 없어요.";
      } catch (e) {
        if (!root.isConnected) return;
        failed = how; status.textContent = `대화를 불러오지 못했어요 (${globalThis.ArkismFailure.words(e)}).`;
      } finally {
        busy = false; turn.disabled = more.disabled = false;
        more.hidden = !failed && !next; more.textContent = failed ? "다시 불러오기" : "메시지 더 보기";
      }
    }
    function draw(r) {
      for (const m of r.items) {
        const [node] = SL().message(el, m, { agent: who(c), prev: last, locale: locale() });
        if (said && m.role === said.role && m.at === said.at && m.text === said.text) { node.classList.add("cv-said"); node.prepend(el("small", "cv-tag", "기억이 나온 메시지")); }
        list.append(node); last = m;
      }
      next = r.next_cursor || ""; hidden += r.hidden?.secret_records || 0;
      secret.hidden = !hidden; secret.textContent = `비밀값이 들어 있어 숨긴 메시지 ${hidden}개`;
      kept.textContent = SL().kept(r, locale());
    }
    void load(c.message ? "message" : "start");
  }

  return { read, lines };
}
