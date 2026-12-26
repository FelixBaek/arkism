// @ts-check
// 스킬로 만들기 on an approved memory: a person turns it, with other memories if they like, into a skill.
// The SKILL.md comes from one fixed template (no model call). Saving is the person's approval: a new skill is in
// use at once, and a new text for a skill already in use waits in 검토.
const MEMORIES_MAX = 16, FOUND = 8;
const lines = (text) => String(text || "").split("\n").map((s) => s.trim()).filter(Boolean);
const oneLine = (text) => lines(text).join(" ");

const NAME_MAX = 40;
const phrases = (text) => oneLine(text).split(/(?<=[.!?])\s+|[,;:]\s+|[。、，；：！？]\s*/).map((s) => s.replace(/[\s.!?]+$/, "")).filter(Boolean);

/** A name from the first phrase of a memory: whole, or cut after a whole word. */
export function nameFrom(text) {
  const first = phrases(text)[0] || "";
  if (first.length <= NAME_MAX) return first;
  const cut = first.slice(0, NAME_MAX + 1), end = cut.lastIndexOf(" ");
  return end > 0 ? cut.slice(0, end) : first.slice(0, NAME_MAX);
}

// Endings of verbs that look like the topic marker 은/는 ("하는", "같은"): no topic is read from those.
const NOT_TOPIC = /[하되쓰보오가주나지리키치이있없읽맞]는$|[같많좋받작높낮맞짧늦찾남넣놓않]은$/;

/** When to use it, in the memory's own words: the condition it names, or what it is about. "" when it says neither. */
export function whenFrom(text) {
  for (const phrase of phrases(text)) {
    const ko = phrase.match(/^(.*\S\s*(?:때|전에|후에|뒤에|경우|경우에)|.*(?:하|되|으|려)면)(?:는|마다|마다는)?(?=\s|$)/);
    if (ko && ko[1].includes(" ")) return ko[1];
    const en = phrase.match(/\b(?:when|whenever|before|after|while|if)\s+\S.*$/i);
    if (en) return en[0][0].toUpperCase() + en[0].slice(1);
  }
  const words = (phrases(text)[0] || "").split(" "), at = words.findIndex((w) => /[가-힣A-Za-z0-9)][은는]$/.test(w));
  return at >= 1 && at <= 4 && !NOT_TOPIC.test(words[at]) ? `${words.slice(0, at + 1).join(" ").slice(0, -1)} 관련 일을 할 때` : "";
}

/** The skill's id, from its name: another name is another skill. */
export const skillId = (name) => `from-memory/${oneLine(name).normalize("NFC").toLowerCase().replace(/[^\p{L}\p{N}]+/gu, "-").slice(0, 60).replace(/^-+|-+$/g, "")}`;

/** What the person typed as SKILL.md. tr gives the fixed headings in the app's language. */
export function skillText(form, tr) {
  const list = (text) => lines(text).map((s) => `- ${s}`), name = oneLine(form.name);
  return ["---", `name: ${JSON.stringify(name)}`, `description: ${JSON.stringify(oneLine(form.use))}`, "---", "", `# ${name}`, "",
    `## ${tr("언제 쓰나요")}`, "", ...list(form.use), "",
    ...(lines(form.avoid).length ? [`## ${tr("쓰지 않을 때")}`, "", ...list(form.avoid), ""] : []),
    `## ${tr("할 일")}`, "", ...lines(form.steps).map((s, i) => `${i + 1}. ${s}`), ""].join("\n");
}

/** The body of POST /v1/skills/import. The server fills in the version, hash and paths of the analysis itself. */
export function importBody(scope, id, form, memories, tr) {
  const name = oneLine(form.name), path = `${id}/SKILL.md`;
  return { scope, skill_id: id, path, content: skillText(form, tr), analysis: {
    skill_id: id, version: "", content_hash: "", name, description: oneLine(form.use), problem: oneLine(form.use),
    use_when: lines(form.use), avoid_when: lines(form.avoid), input_format: tr("사용자의 요청"), output_format: tr("할 일을 마친 결과"),
    tools: [], apis: [], permissions: [], secret_names: [], reads: false, writes: false, external_transfer: false, irreversible_actions: [],
    agents: [], environments: [], dependencies: [], conflicts: [], success_criteria: [tr("할 일을 모두 지켰어요")], failure_types: [],
    verification: [tr("결과를 할 일과 하나씩 비교해요")], example_requests: [], evaluation_stats: {}, source_path: path, source_file: "SKILL.md"
  }, memories: memories.map((m) => ({ collection: "memories", id: m.id, revision: m.revision })) };
}

/**
 * { open, box }: the button for the memory's actions and the place its form opens in, or null when this
 * person cannot make a skill of this memory. The server takes people only, and memories of one space.
 * deps: el, raw, button, request, state, tr, openSavedSkill.
 */
export function memorySkill(m, deps) {
  const agent = deps.state.scope.agent_id || "";
  const usable = (r) => r.status === "active" && !r.conflict_id && (r.scope?.agent_id || "") === agent;
  if (deps.state.caps?.role !== "human" || !usable(m)) return null;
  const box = deps.el("div", "");
  const open = deps.button("스킬로 만들기", "small", null, () => { open.hidden = true; box.replaceChildren(form()); });
  const close = () => { open.hidden = false; box.replaceChildren(); };

  function form() {
    const chosen = [m], root = deps.el("form", "mem-skill"), status = deps.el("p", "meta"); status.setAttribute("role", "status");
    root.dataset.syncDirty = "true"; // the refresh of the lists leaves the page alone while the form is open
    const field = (label, tag, value, max, rows = 0, hint = "") => {
      const wrap = deps.el("label", "field", label), input = deps.el(tag);
      if (tag === "input") input.type = "text";
      if (rows) input.rows = rows;
      if (hint) input.placeholder = hint;
      input.value = value; input.maxLength = max; input.addEventListener("input", preview);
      wrap.append(input); return { wrap, input };
    };
    const name = field("이름", "input", nameFrom(m.text), 100);
    const use = field("언제 쓰나요", "textarea", whenFrom(m.text), 2000, 2, "예: 배포하기 전에");
    const avoid = field("쓰지 않을 때", "textarea", "", 2000, 1, "예: 문서만 고칠 때 (비워도 돼요)");
    const steps = field("할 일 (한 줄에 하나)", "textarea", oneLine(m.text), 12000, 4);
    const typed = () => ({ name: name.input.value, use: use.input.value, avoid: avoid.input.value, steps: steps.input.value });
    const full = deps.el("details", ""), text = deps.raw(deps.el("pre", "mono", ""));
    full.open = true; // saving approves this text, so it is in sight
    full.append(deps.el("summary", "", "SKILL.md 미리 보기"), text);
    function preview() { text.textContent = skillText(typed(), deps.tr); }

    // 다른 기억도 넣기: each one adds its sentence to 할 일; taking it out removes that line again unless it was edited.
    const more = deps.el("div", "field", "다른 기억도 넣기"), row = deps.el("div", "d-buttons d-project"), found = deps.el("div", "mem-skill-list"), added = deps.el("div", "mem-skill-list");
    const search = deps.el("input"); search.type = "search"; search.placeholder = "기억 찾기"; search.setAttribute("aria-label", "넣을 기억 찾기");
    const pick = (r) => {
      if (chosen.length >= MEMORIES_MAX) { status.textContent = `기억은 ${MEMORIES_MAX}개까지 넣을 수 있어요.`; return; }
      chosen.push(r); steps.input.value = [...lines(steps.input.value), oneLine(r.text)].join("\n");
      found.replaceChildren(); drawAdded(); preview();
    };
    const drop = (r) => {
      chosen.splice(chosen.indexOf(r), 1);
      const rest = lines(steps.input.value), at = rest.indexOf(oneLine(r.text));
      if (at >= 0) { rest.splice(at, 1); steps.input.value = rest.join("\n"); }
      drawAdded(); preview();
    };
    const line = (r, action, run) => {
      const item = deps.el("div", "mem-skill-row"), b = deps.button(action, "ghost small", null, run);
      b.setAttribute("aria-label", `${deps.tr(action)}: ${r.text}`);
      item.append(deps.raw(deps.el("span", "", r.text)), b); return item;
    };
    function drawAdded() { added.replaceChildren(...chosen.slice(1).map((r) => line(r, "빼기", () => drop(r)))); }
    let asked = 0;
    const look = async () => {
      const turn = ++asked;
      found.replaceChildren(deps.el("p", "meta", "찾는 중…"));
      try {
        const page = await deps.request("/v1/memories/query", { method: "POST", body: JSON.stringify({ scope: deps.state.scope, q: search.value.trim(), state: "active", limit: FOUND + chosen.length }) });
        if (turn !== asked) return;
        const rows = (page.items || []).filter((r) => usable(r) && !chosen.some((c) => c.id === r.id)).slice(0, FOUND);
        found.replaceChildren(...(rows.length ? rows.map((r) => line(r, "넣기", () => pick(r))) : [deps.el("p", "meta", "찾은 기억이 없어요.")]));
      } catch (e) { if (turn === asked) found.replaceChildren(deps.el("p", "warn-text", `찾지 못했어요 (${globalThis.ArkismFailure.words(e)}).`)); }
    };
    search.addEventListener("keydown", (e) => { if (e.key === "Enter" && !e.isComposing) { e.preventDefault(); void look(); } });
    row.append(search, deps.button("찾기", "small", null, () => look()));
    more.append(row, found, added);

    const ask = (text, at) => { status.textContent = text; at.input.focus?.(); };
    const save = deps.button("스킬로 저장", "primary small", null, async () => {
      const now = typed(), id = skillId(now.name);
      if (id === skillId("")) return ask("이름을 적어 주세요.", name);
      if (!lines(now.use).length) return ask("언제 쓰는 스킬인지 적어 주세요. 에이전트가 이 말을 보고 골라요.", use);
      if (!lines(now.steps).length) return ask("할 일을 적어 주세요.", steps);
      save.disabled = true; status.textContent = "저장하는 중…";
      try {
        const made = await deps.request("/v1/skills/import", { method: "POST", body: JSON.stringify(importBody(deps.state.scope, id, now, chosen, deps.tr)) });
        const active = made.record?.status === "active", saved = { id: made.skill?.id || id, name: oneLine(now.name), version: made.record?.id, active };
        const links = deps.el("div", "d-buttons"), done = deps.el("div", "mem-skill");
        links.append(deps.button(active ? "이 스킬 보기" : "검토하러 가기", "primary small", null, () => deps.openSavedSkill(saved)), deps.button("닫기", "ghost small", null, close));
        const said = deps.el("p", "", active ? "스킬로 저장했어요. 이제 에이전트가 쓸 수 있어요." : "이미 있는 스킬의 새 버전 후보로 저장했어요. 승인하기 전에는 에이전트가 쓰지 않아요."); said.setAttribute("role", "status");
        done.append(said, links); box.replaceChildren(done);
      } catch (e) {
        save.disabled = false; status.textContent = `저장하지 못했어요 (${globalThis.ArkismFailure.words(e)}).`;
        if ((e?.code || e?.message) === "skill_id_taken") name.input.focus?.();
      }
    });
    const actions = deps.el("div", "d-buttons");
    actions.append(save, deps.button("취소", "ghost small", null, close));
    root.addEventListener("submit", (e) => e.preventDefault());
    root.append(deps.el("strong", "", "스킬로 만들기"), name.wrap, use.wrap, avoid.wrap, steps.wrap, more, full, status, actions);
    preview();
    return root;
  }
  return { open, box };
}
