// 카나리·초안 관리: one screen for what waits on a person. 검토 대기 lists candidate skill versions (GET /v1/skill-drafts, dream
// drafts included) with a way to the skill's own review, where approval needs a passing evaluation. 진행 중인 카나리 lists
// GET /v1/skill-canaries and compares the arms from POST /v1/skills/{id}/canary/evaluate: a dry run first, then 적용 applies
// the decision it showed (promote or roll back), after a confirm. 비밀값 가리기 reads GET /v1/secret-redactions/stats.
// Every call here is a person's own (the routes refuse agents). Skill ids and kinds are server data, never translated.
window.ArkismCanaryQueue = (() => {
  "use strict";
  const pct = (v) => `${Math.round((Number(v) || 0) * 100)}%`;
  const DECISION = { promote: "승격 기준을 넘었어요", rollback: "되돌림 기준이에요", insufficient_samples: "표본이 아직 모자라요" };
  const raw = (n) => { n.setAttribute("data-no-i18n", ""); return n; };

  // candidate versions newest first; name from the skills list when known
  function draftRows(items, names, deps, open) {
    const list = Array.isArray(items) ? items : [];
    if (!list.length) return [deps.el("p", "ov-win-empty", "검토를 기다리는 초안이 없어요.")];
    return list.map((d) => {
      const r = deps.el("div", "ov-win-item"), left = deps.el("div", "ov-win-item-l");
      left.append(raw(deps.el("span", "ov-win-item-title", names.get(d.skill_id) || d.skill_id)),
        deps.el("small", "", `${d.created_by_type === "human" ? "사람" : d.created_by_type === "agent" ? "에이전트" : "자동"} · ${deps.ago(d.created_at)}`));
      const side = deps.el("div", "ov-win-item-r");
      side.append(deps.button("검토하기", "small", null, () => open(d.skill_id)));
      r.append(left, side);
      return r;
    });
  }

  // one arm: success rate as a bar, then runs and tokens per load
  function arm(label, a, deps) {
    const box = deps.el("div", "dbg-arm"), track = deps.el("div", "dbg-bar"), fill = deps.el("i", "dbg-seg");
    fill.style.width = `${Math.max(0, Math.min(100, (Number(a?.success_rate) || 0) * 100))}%`;
    track.append(fill);
    box.append(deps.el("span", "dbg-arm-name", label), track,
      deps.el("small", "", `성공률 ${pct(a?.success_rate)} · 실행 ${Number(a?.runs) || 0}회 · 토큰 ${Number(a?.injected_tokens) || 0}`));
    return box;
  }

  // a canary card: weight and runtime, then the two arms when an evaluation answered
  function canaryCard(c, ev, names, deps, actions) {
    const card = deps.el("div", "ov-win-item dbg-canary"), left = deps.el("div", "ov-win-item-l");
    left.append(raw(deps.el("span", "ov-win-item-title", names.get(c.skill_id) || c.skill_id)),
      deps.el("small", "", `${Number(c.traffic_weight) || 0}% 세션 · ${c.runtime || "—"} · ${deps.ago(c.started_at)}`));
    if (ev?.error) left.append(deps.el("p", "ov-win-err", deps.failText(ev.error)));
    else if (ev?.value) {
      left.append(arm("지금 버전", ev.value.stable, deps), arm("카나리", ev.value.canary, deps),
        deps.el("p", "dbg-decision", ev.value.applied ? "적용했어요" : DECISION[ev.value.decision] || ev.value.decision || ""));
    } else left.append(deps.el("small", "", "비교하는 중…"));
    const side = deps.el("div", "ov-win-item-r");
    const again = deps.button("미리 평가", "small", null, () => actions.evaluate(c));
    const apply = deps.button("결과 적용", "primary small", null, () => actions.apply(c));
    apply.disabled = !ev?.value || ev.value.applied || !["promote", "rollback"].includes(ev.value.decision);
    side.append(again, apply);
    card.append(left, side);
    return card;
  }

  // redaction stats: total, per kind (bars), per day (a small column chart over the range)
  function redactionView(s, deps) {
    const box = deps.el("div", "dbg-redact");
    const total = Number(s?.total) || 0;
    box.append(deps.el("p", "ov-sum-line", total ? `${total}번 가렸어요 (저장한 글 기준, 종류별로 셈).` : "이 기간에 가린 비밀값이 없어요."));
    const kinds = (s?.by_kind || []).filter((k) => k?.key), max = Math.max(1, ...kinds.map((k) => Number(k.count) || 0));
    for (const k of kinds) {
      const row = deps.el("div", "dbg-kind"), track = deps.el("div", "dbg-bar"), fill = deps.el("i", "dbg-seg");
      fill.style.width = `${(Number(k.count) / max) * 100}%`; track.append(fill);
      row.append(raw(deps.el("span", "dbg-kind-name", k.key)), track, deps.el("b", "", String(Number(k.count) || 0)));
      box.append(row);
    }
    const days = (s?.by_day || []).filter((d) => d?.bucket);
    if (days.length) {
      const chart = deps.el("div", "dbg-days"), dmax = Math.max(1, ...days.map((d) => Number(d.count) || 0));
      for (const d of days) { const b = deps.el("i", ""); b.style.height = `${6 + (Number(d.count) / dmax) * 40}px`; b.title = `${d.bucket} · ${d.count}`; chart.append(b); }
      box.append(chart);
    }
    const proc = (s?.process || []).reduce((a, k) => a + (Number(k.count) || 0), 0);
    if (proc) box.append(deps.el("small", "", `서버가 켜진 뒤 가린 값 ${proc}개 (모든 공간)`));
    return box;
  }

  // deps: { el, button, request, query, scope(), ago, failText(error), confirm(text) → Promise<boolean>, openSkill(id) }
  function mount(host, deps) {
    const { el } = deps;
    const sec = (title) => { const s = el("section", "dbg-sec"), body = el("div", "ov-win-list"); s.append(el("div", "ov-win-list-title", title), body); host.append(s); return body; };
    const drafts = sec("검토 대기"), canaries = sec("진행 중인 카나리"), redact = sec("비밀값 가리기 (30일)");
    const names = new Map(), evals = new Map();
    let list = [];
    const loading = (box) => box.replaceChildren(el("p", "ov-win-empty", "불러오는 중…"));
    const failed = (box, e, again) => { box.replaceChildren(el("p", "ov-win-err", deps.failText(e))); if (e?.message !== "access_denied") box.append(deps.button("다시 시도", "small", null, again)); };
    const post = (path, body) => deps.request(path, { method: "POST", body: JSON.stringify({ scope: deps.scope(), ...body }) });
    const paintCanaries = () => canaries.replaceChildren(...(list.length ? list.map((c) => canaryCard(c, evals.get(c.skill_id), names, deps, { evaluate, apply })) : [el("p", "ov-win-empty", "진행 중인 카나리가 없어요.")]));

    async function evaluate(c) {
      evals.set(c.skill_id, null); paintCanaries();
      try { evals.set(c.skill_id, { value: await post(`/v1/skills/${encodeURIComponent(c.skill_id)}/canary/evaluate`, { dry_run: true }) }); }
      catch (e) { evals.set(c.skill_id, { error: e }); }
      paintCanaries();
    }
    async function apply(c) {
      const shown = evals.get(c.skill_id)?.value;
      if (!shown || !(await deps.confirm(shown.decision === "promote" ? "카나리 버전을 모든 세션에 적용할까요? 나중에 되돌릴 수 있어요." : "카나리를 멈추고 지금 버전만 쓸까요?"))) return;
      try {
        const done = await post(`/v1/skills/${encodeURIComponent(c.skill_id)}/canary/evaluate`, { dry_run: false });
        evals.set(c.skill_id, { value: done });
      } catch (e) { evals.set(c.skill_id, { error: e }); }
      paintCanaries();
    }
    async function loadNames() {
      try { const r = await deps.request(`/v1/skills?${deps.query({ limit: 200 })}`); for (const s of r?.items || []) if (s?.id) names.set(s.id, s.name || s.id); } catch (_) { /* ids stay */ }
    }
    async function loadDrafts() {
      loading(drafts);
      try { const r = await deps.request(`/v1/skill-drafts?${deps.query()}`); drafts.replaceChildren(...draftRows(r?.items, names, deps, deps.openSkill)); }
      catch (e) { failed(drafts, e, () => void loadDrafts()); }
    }
    async function loadCanaries() {
      loading(canaries);
      try {
        const r = await deps.request(`/v1/skill-canaries?${deps.query()}`);
        list = Array.isArray(r?.items) ? r.items : [];
        paintCanaries();
        await Promise.all(list.map(evaluate));
      } catch (e) { failed(canaries, e, () => void loadCanaries()); }
    }
    async function loadRedactions() {
      loading(redact);
      try { redact.replaceChildren(redactionView(await deps.request(`/v1/secret-redactions/stats?${deps.query()}`), deps)); }
      catch (e) { failed(redact, e, () => void loadRedactions()); }
    }
    const reload = async () => { await loadNames(); await Promise.all([loadDrafts(), loadCanaries(), loadRedactions()]); };
    const done = reload();
    return { reload, evaluate, apply, done };
  }

  return { draftRows, canaryCard, redactionView, mount };
})();
