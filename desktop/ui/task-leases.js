// 지금 잡혀 있는 작업: the task leases agents hold now (GET /v1/task-leases), soonest to end first.
// Only a list. Release (POST /v1/task-leases/release) is the holder's own call and this app never holds a lease,
// so there is no release button. Keys and holders are server data, drawn as plain text and never translated.
window.ArkismTaskLeases = (() => {
  "use strict";
  const MIN = 60000;
  const at = (v) => { const t = new Date(v || NaN).getTime(); return Number.isNaN(t) ? NaN : t; };

  // time left until expires_at; "" when the server gave no time. Under a minute is not "0분 남음".
  function leftText(expiresAt, now = Date.now()) {
    const t = at(expiresAt);
    if (Number.isNaN(t)) return "";
    const left = t - now;
    if (left <= 0) return "끝남";
    if (left < MIN) return "1분 안에 끝나요";
    return `${Math.floor(left / MIN)}분 남음`;
  }

  // the holder is principal|agent|session, each query-escaped by the server; show the agent (else the principal) and a short session
  function holderShort(holder) {
    const dec = (s) => { try { return decodeURIComponent(String(s || "").replace(/\+/g, " ")); } catch { return String(s || ""); } };
    const [who, agent, session] = String(holder || "").split("|").map(dec);
    const name = agent || who;
    if (!name) return "알 수 없음";
    const short = name.length > 24 ? `${name.slice(0, 24)}…` : name;
    return session ? `${short} · ${session.slice(0, 8)}` : short;
  }

  // what is still held at now, soonest to end first; a row that ended since the read is dropped
  const live = (items, now = Date.now()) => (Array.isArray(items) ? items : [])
    .filter((l) => l?.resource_key && at(l.expires_at) > now)
    .sort((a, b) => at(a.expires_at) - at(b.expires_at));

  function rows(items, { el, ago }, now = Date.now()) {
    const shown = live(items, now);
    if (!shown.length) return [el("p", "ov-win-empty", "지금 잡혀 있는 작업이 없어요.")];
    return shown.map((l) => {
      const r = el("div", "ov-win-item ov-lease"), left = el("div", "ov-win-item-l"), t = el("div", "ov-win-item-t");
      const key = el("span", "ov-win-item-title", l.resource_key); key.setAttribute("data-no-i18n", ""); key.title = l.resource_key;
      t.append(key);
      const who = el("span", "ov-lease-holder", holderShort(l.holder)); who.setAttribute("data-no-i18n", ""); who.title = String(l.holder || "");
      const meta = el("small", "ov-lease-meta"); meta.append(who, el("span", "", ago(l.acquired_at)));
      left.append(t, meta);
      const side = el("div", "ov-win-item-r"); side.append(el("span", "ov-lease-left", leftText(l.expires_at, now)));
      r.append(left, side);
      return r;
    });
  }

  // Reads the leases into host and keeps the time left current every 30 s while host is on screen.
  // deps: { el, button, request, query, ago, failText(error) }
  function mount(host, deps) {
    const list = deps.el("div", "ov-win-list ov-lease-list"), foot = deps.el("div", "ov-wide-foot");
    host.append(list, foot);
    let items = null, timer = 0, gen = 0;
    const paint = () => { if (items) list.replaceChildren(...rows(items, deps)); };
    async function load() {
      const mine = ++gen;
      foot.replaceChildren();
      if (!items) list.replaceChildren(deps.el("p", "ov-win-empty", "불러오는 중…"));
      try {
        const r = await deps.request(`/v1/task-leases?${deps.query({ limit: 200 })}`);
        if (mine !== gen) return;
        items = Array.isArray(r?.items) ? r.items : [];
        paint();
      } catch (e) {
        if (mine !== gen) return;
        items = null;
        list.replaceChildren(deps.el("p", "ov-win-err", deps.failText(e)));
        if (e?.message !== "access_denied") foot.append(deps.button("다시 시도", "small", null, () => void load()));
      }
    }
    timer = setInterval(() => { if (!host.isConnected) { clearInterval(timer); return; } paint(); }, 30000);
    timer?.unref?.(); // a test run under node does not wait on it
    const done = load();
    return { reload: load, stop: () => clearInterval(timer), done };
  }

  return { leftText, holderShort, live, rows, mount };
})();
