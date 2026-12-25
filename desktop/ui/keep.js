// @ts-check
// Shared guards and the typed-list reader for the screens. each(): a bounded number of reads at a time. latest(): a reply that comes back after a newer request for the same key
// (or after cancel) is dropped, so an older answer never overwrites a newer choice. view(): a redraw that rebuilds
// a box keeps the field being typed in (text, caret, focus), open <details> and the scroll of the boxes it names.
(() => {
  function latest() {
    const turns = new Map();
    const stop = (key) => { const turn = turns.get(key); if (turn) { turns.delete(key); turn.abort(); } };
    return {
      // begin(key) supersedes the key's earlier turn; turn.live() stays true until a newer begin or a cancel.
      // turn.signal aborts the superseded fetch where the transport supports it; live() is the guard either way.
      begin(key = "") {
        stop(key);
        const controller = typeof AbortController === "function" ? new AbortController() : null;
        const turn = { signal: controller?.signal, live: () => turns.get(key) === turn, abort: () => controller?.abort() };
        turns.set(key, turn);
        return turn;
      },
      // cancel(key) drops one key's turn; cancel() drops every key (a reset, leaving the screen).
      cancel(key) { if (key === undefined) for (const k of [...turns.keys()]) stop(k); else stop(key); }
    };
  }

  // What names a control across a rebuild: its label, name, id or placeholder; a <details> by data-keep, else its summary.
  // The old box is on the screen in the picked language and the rebuilt one is still Korean, so both names are translated.
  const say = (s) => globalThis.ArkismI18n?.translate?.(s) ?? s;
  const words = (node) => (node.childNodes?.length ? [...node.childNodes].map(words).join("") : say(node.textContent || ""));
  function name(node) {
    if (node.tagName === "DETAILS") { if (node.dataset?.keep) return node.dataset.keep; const s = node.querySelector("summary"); return s ? words(s) : ""; }
    return say(node.getAttribute("aria-label") || node.getAttribute("name") || node.id || node.getAttribute("placeholder") || "");
  }
  function mark(root, node) {
    const tag = node.tagName, label = name(node);
    const same = [...root.querySelectorAll(tag.toLowerCase())].filter((n) => name(n) === label);
    return { tag, label, at: same.indexOf(node) };
  }
  function find(root, m) {
    return [...root.querySelectorAll(m.tag.toLowerCase())].filter((n) => name(n) === m.label)[m.at] || null;
  }
  // view(root, ...boxes): call before rebuilding root; the returned restore() puts the state back afterwards.
  // boxes are the scroll containers to hold still: ones that outlive the redraw (root itself when it scrolls).
  function view(root, ...boxes) {
    const doc = root.ownerDocument || document, active = doc.activeElement;
    // only a field being typed in or picked from; a pressed button is not put back (its row may be gone on purpose)
    const inside = !!active && active !== root && root.contains(active) && /^(INPUT|TEXTAREA|SELECT)$/.test(active.tagName);
    const focus = inside ? mark(root, active) : null;
    const field = inside && active.tagName !== "SELECT" ? { value: active.value, start: active.selectionStart, end: active.selectionEnd } : null;
    const open = [...root.querySelectorAll("details")].filter((d) => d.open).map((d) => mark(root, d));
    const scrolls = boxes.filter(Boolean).map((box) => [box, box.scrollTop]);
    return () => {
      for (const m of open) { const d = find(root, m); if (d) d.open = true; }
      for (const [box, top] of scrolls) if (box.scrollTop !== top) box.scrollTop = top;
      const now = doc.activeElement; // still on a live control (the redraw kept it, or focus moved on): leave it
      if (!focus || (now && now !== doc.body && now.isConnected !== false)) return;
      const next = find(root, focus);
      if (!next) return;
      // a reply that redrew the box must not take back what is being typed
      if (field && next.value !== field.value) next.value = field.value;
      next.focus?.({ preventScroll: true });
      try { if (field && field.start != null) next.setSelectionRange?.(field.start, field.end); } catch { /* a number or date field has no caret */ }
    };
  }

  // each(items, limit, fn, alive): fn on every item, at most limit at a time; no new item starts once alive() is false.
  async function each(items, limit, fn, alive = () => true) {
    const queue = [...items];
    await Promise.all(Array.from({ length: Math.min(limit, queue.length) }, async () => { while (queue.length && alive()) await fn(queue.shift()); }));
  }

  // listOf(text): a list a person typed with commas (ASCII or full-width) → its items, trimmed, empty ones and repeats dropped.
  const listOf = (text) => [...new Set(String(text || "").split(/[,，]/).map((s) => s.trim()).filter(Boolean))];

  // errorText(e): a failed request in plain words; a code nobody wrote words for is kept, in brackets.
  const ERROR_TEXT = { access_denied: "이 계정은 이 작업을 할 수 없어요.", unauthorized: "로그인이 풀렸어요. 다시 연결해 주세요.", revision_conflict: "이미 처리됐거나 다른 곳에서 바뀌었어요. 새로 불러온 뒤 다시 해 주세요.",
    not_found: "찾을 수 없어요. 이미 지워졌을 수 있어요.", invalid_request: "서버가 받지 못하는 내용이에요. 내용을 확인해 주세요.", dependency_unavailable: "서버가 지금 처리하지 못해요. 잠시 뒤 다시 시도해 주세요.",
    secret_detected: "키나 토큰처럼 보이는 값이 있어 저장하지 않았어요.", memory_not_active: "지금 쓰는 기억만 넣을 수 있어요. 바뀐 기억을 빼 주세요.", skill_id_taken: "다른 공간에 같은 이름의 스킬이 있어요. 이름을 바꿔 주세요.", api_context_changed: "연결이 바뀌었어요. 다시 시도해 주세요." };
  function errorText(e) {
    const message = typeof e === "string" ? e : String(e?.message || ""), known = [String(e?.code || ""), message].find((c) => Object.hasOwn(ERROR_TEXT, c));
    if (known) return ERROR_TEXT[known];
    if (/^HTTP 5\d\d$/.test(message)) return ERROR_TEXT.dependency_unavailable;
    if (/failed to fetch|networkerror|load failed/i.test(message)) return "서버에 닿지 못했어요. 연결을 확인하고 다시 시도해 주세요.";
    return message ? `다시 시도해 주세요. (${message})` : "다시 시도해 주세요.";
  }

  const api = { latest, view, each, listOf, errorText };
  globalThis.ArkismKeep = api;
  if (typeof module !== "undefined") module.exports = api;
})();
