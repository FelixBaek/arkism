// @ts-check
// 설정 › 통계: how many memories were saved, dropped, edited and deleted in a period, with what happened by itself (자동) apart.
// The counts are the server's (decision-counts.js); how many memories are saved and wait now is GET /v1/stats.
// tab() gives the nodes for the settings page. The period buttons stay where they are; only what is under them is drawn again.
(() => {
  "use strict";
  /** @type {[string, string, number][]} */
  const PERIODS = [["7d", "7일", 7], ["30d", "30일", 30], ["90d", "90일", 90], ["all", "전체", 0]];
  const FRESH = 30000; // coming back to the page after this long reads the numbers again, behind the ones shown
  /** @param {number} n */
  const num = (n) => Number(n).toLocaleString("en-US");
  /** @param {string} day YYYY-MM-DD, the server's day */
  const dayName = (day) => new Intl.DateTimeFormat(/** @type {any} */ (globalThis).ArkismI18n?.locale?.() || "ko-KR", { year: "numeric", month: "long", day: "numeric", timeZone: "UTC" }).format(new Date(`${day}T00:00:00Z`));

  /** @param {any} ctx */
  function create(ctx) {
    const { state, el, button, segment, request, query } = ctx;
    const g = /** @type {any} */ (globalThis), counts = g.ArkismDecisionCounts;
    const loads = g.ArkismKeep.latest();
    /** @type {{ range: string, key: string, at: number, state: string, doc: any, now: any, error: any }} */
    const S = { range: "30d", key: "", at: 0, state: "loading", doc: null, now: null, error: null };
    /** @type {any} */ let nowBox = null;
    /** @type {any} */ let say = null; // what is going on, read out when it changes; the numbers themselves are not
    /** @type {any} */ let body = null;
    const keyOf = () => JSON.stringify([state.server, state.scope, S.range]);

    async function load() {
      const key = keyOf(), turn = loads.begin();
      if (S.key !== key) Object.assign(S, { key, state: "loading", doc: null });
      S.at = Date.now();
      void request(`/v1/stats?${query()}`).then((/** @type {any} */ doc) => { if (turn.live()) { S.now = /** @type {any} */ (window).ArkismMemoryManagement.statTiles(doc); drawNow(); } }, () => { if (turn.live()) { S.now = null; drawNow(); } });
      const [, , days] = PERIODS.find(([k]) => k === S.range) || PERIODS[1];
      try {
        const doc = await counts.load({ request, query }, days ? "day" : "month", days || counts.ALL_DAYS);
        if (!turn.live()) return;
        Object.assign(S, { state: "ready", doc });
      } catch (e) {
        if (!turn.live()) return;
        if (S.state === "ready" && g.ArkismFailure.load(e).retry) return; // the server is away: the numbers on the screen stay
        Object.assign(S, { state: counts.unsupported(e) ? "unsupported" : "error", error: e });
      }
      draw();
    }

    function drawNow() {
      if (!nowBox) return;
      const line = (/** @type {string} */ label, /** @type {number | null} */ n) => { const r = el("div", "st-now"); r.append(el("span", "", label), el("strong", "", n === null ? "—" : num(n))); return r; };
      nowBox.hidden = !S.now || (S.now.active === null && S.now.pending === null); // an older or refusing server: nothing to say here
      nowBox.replaceChildren(...(nowBox.hidden ? [] : [line("지금 저장된 기억", S.now.active), line("검토를 기다리는 기억", S.now.pending)]));
    }
    /** @param {any} r @param {number} max */
    function row(r, max) {
      const li = el("li", "st-row"), name = el("span", "st-name"), bar = el("span", "st-bar");
      name.append(el("span", "", r.label));
      if (r.hint) name.append(el("small", "", r.hint));
      bar.setAttribute("aria-hidden", "true");
      for (const [n, cls] of /** @type {[number, string][]} */ ([[r.count, ""], [r.auto, "auto"]])) {
        if (!n) continue;
        const i = el("i", cls); i.style.width = `${Math.max(1, (n / max) * 100)}%`; bar.append(i);
      }
      li.append(name, bar, el("strong", "st-num", num(r.count)), el("span", "st-auto", r.auto ? `자동 ${num(r.auto)}건` : ""));
      return li;
    }
    /** @param {any[]} shown the rows on the page */
    function notes(shown) {
      const { first_day: first, detailed_since: since } = S.doc, out = [];
      if (shown.some((r) => r.auto)) out.push("자동은 Arkism이 스스로 한 일이에요.");
      // A server from before detailed_since counted no change to a saved memory and no skill approval, and wrote every review
      // of a candidate alike, whoever made it. A newer server always says since when it does.
      const old = since === undefined;
      if (old) out.push("수정, 지움, 되돌림, 스킬 승인은 서버를 업데이트한 뒤부터 세요.");
      else if (first < since) out.push(`수정, 지움, 되돌림, 스킬 승인은 ${dayName(since)}부터 셌어요.`);
      if (old || first < since) out.push("그 전에는 자동으로 저장하거나 버린 것, 말하거나 직접 적어 저장한 것도 ‘검토에서 저장한 것’과 ‘버린 것’에 함께 들어 있어요.");
      return out.map((t) => el("p", "st-note", t));
    }
    function draw() {
      if (!body) return;
      body.setAttribute("aria-busy", String(S.state === "loading"));
      if (S.state !== "ready") {
        body.replaceChildren();
        if (S.state === "loading") { say.replaceChildren("불러오는 중…"); return; }
        if (S.state === "unsupported") { say.replaceChildren("이 서버는 아직 통계를 세지 않아요. 서버를 업데이트하면 볼 수 있어요."); return; }
        say.replaceChildren(`통계를 불러오지 못했어요 (${g.ArkismFailure.words(S.error)}).`);
        if (g.ArkismFailure.load(S.error).retry) body.append(button("다시 시도", "st-retry", null, () => { S.key = ""; void load(); draw(); }));
        return;
      }
      say.replaceChildren();
      const groups = counts.groups(S.doc.rows), shown = groups.flatMap((/** @type {any} */ x) => x.rows), parts = [];
      for (const { title, rows } of groups) {
        const max = Math.max(1, ...rows.map((/** @type {any} */ r) => r.count + r.auto));
        const part = el("section", "st-group"), list = el("ul", "st-list");
        list.setAttribute("role", "list"); // no bullets: some screen readers would drop the list with them
        list.append(...rows.map((/** @type {any} */ r) => row(r, max)));
        part.append(el("h2", "", title), list);
        parts.push(part);
      }
      if (!shown.some((/** @type {any} */ r) => r.count || r.auto)) parts.push(el("p", "st-note", "이 기간에는 아직 없어요."));
      body.replaceChildren(...parts, ...notes(shown));
    }

    // Called on every redraw of the settings page.
    function tab() {
      nowBox = el("div", "st-nows");
      body = el("div", "st-body");
      say = el("p", "st-say");
      say.setAttribute("role", "status");
      const periods = segment(PERIODS.map(([k, label]) => [k, label]), S.range, (/** @type {string} */ key) => {
        if (key === S.range) return;
        S.range = key;
        for (const [i, b] of [...periods.children].entries()) { const on = PERIODS[i][0] === key; b.classList.toggle("active", on); b.setAttribute("aria-selected", String(on)); }
        void load();
        draw();
      });
      periods.setAttribute("aria-label", "기간");
      periods.classList.add("st-periods");
      if (S.key !== keyOf()) { S.now = null; void load(); } else if (Date.now() - S.at > FRESH) void load();
      drawNow(); draw();
      return [nowBox, periods, say, body];
    }
    // Signing out: the next account must not see this one's numbers.
    function reset() {
      loads.cancel();
      Object.assign(S, { key: "", at: 0, state: "loading", doc: null, now: null, error: null });
      drawNow(); draw();
    }
    return { tab, reset };
  }
  Object.assign(globalThis, { ArkismStatistics: create });
})();
