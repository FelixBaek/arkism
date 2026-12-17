// 관계 그래프: two read-only views. 이름 관계 picks a named entity (GET /v1/entities) and draws the relations around it from
// POST /v1/knowledge-graph/expand (depth 1–3) on the memory-bubbles canvas: a relation the dream applied (provenance "auto")
// draws dashed, a person's assertion solid. 스킬 의존 draws a chosen skill's requires tree from the skills list
// (dependencies[].relation requires · recommended) as nodes that open and close, and a click opens that skill.
// Entity names, relation labels and skill names are data, never translated.
window.ArkismGraphViewer = (() => {
  "use strict";
  const ETYPE_COLOR = { person: "#5b8def", organization: "#4fb6a8", project: "#f0a35e", place: "#7fc7a0", product: "#a596f7", technology: "#e0a3c8", concept: "#e6c25a" };
  const OTHER = "#9a9a94", START = "#D04200";
  const DEPTH_NAME = ["고른 이름", "바로 이어짐", "두 단계", "세 단계"];
  const TREE_DEPTH = 6;
  const nodeKey = (e) => `${e?.kind || ""}:${e?.id || ""}`;
  const raw = (n) => { n.setAttribute("data-no-i18n", ""); return n; };

  // Expand answer → bubbles: one node per entity, its hop distance from the start (breadth-first over the answer's own
  // edges), and one edge per relation, auto or human.
  function graphOf(items, start, names = new Map()) {
    const nodes = new Map(), edges = [], adj = new Map();
    const add = (e) => { const k = nodeKey(e); if (!nodes.has(k)) nodes.set(k, { id: k, entity: e, deg: 0 }); return k; };
    const s = add(start);
    for (const r of Array.isArray(items) ? items : []) {
      if (!r?.source?.id || !r?.target?.id) continue;
      const a = add(r.source), b = add(r.target), auto = r.provenance === "auto";
      edges.push({ from: a, to: b, t: auto ? "kg_auto" : "kg_human", relation: r.relation || "", weight: auto ? Number(r.weight) || 0 : 1 });
      nodes.get(a).deg++; nodes.get(b).deg++;
      for (const [x, y] of [[a, b], [b, a]]) { if (!adj.has(x)) adj.set(x, []); adj.get(x).push(y); }
    }
    const depth = new Map([[s, 0]]), queue = [s];
    while (queue.length) { const x = queue.shift(); for (const y of adj.get(x) || []) if (!depth.has(y)) { depth.set(y, depth.get(x) + 1); queue.push(y); } }
    const list = [...nodes.values()].map((n) => {
      const ent = names.get(n.entity.id);
      return { id: n.id, v: 1 + n.deg, kind: ent?.type || n.entity.kind, color: n.id === s ? START : ETYPE_COLOR[ent?.type] || OTHER, reach: "", depth: depth.get(n.id) ?? 3, name: ent?.name || n.entity.id, start: n.id === s };
    });
    return { nodes: list, edges, auto: edges.filter((e) => e.t === "kg_auto").length, human: edges.filter((e) => e.t === "kg_human").length };
  }

  // the relation list under the canvas (also what a screen reader and the tests read): "A —label→ B", auto or human
  function relationRows(graph, deps) {
    if (!graph.edges.length) return [deps.el("p", "ov-win-empty", "이 이름에서 이어진 관계가 없어요.")];
    const name = new Map(graph.nodes.map((n) => [n.id, n.name]));
    return graph.edges.map((e) => {
      const r = deps.el("div", `ov-win-item kg-rel ${e.t === "kg_auto" ? "auto" : "human"}`), t = deps.el("span", "ov-win-item-title");
      t.append(raw(deps.el("b", "", name.get(e.from) || e.from)), " ", raw(deps.el("span", "kg-rel-label", e.relation)), " ", raw(deps.el("b", "", name.get(e.to) || e.to)));
      const side = deps.el("div", "ov-win-item-r");
      side.append(deps.el("span", "kg-prov", e.t === "kg_auto" ? `자동 · 확신 ${Math.round(e.weight * 100)}%` : "사람이 단 관계"));
      r.append(t, side);
      return r;
    });
  }

  // A skill's requires tree: children are its dependencies (requires first, then recommended), each once per branch;
  // a skill already on the branch is a cycle and stops there, and the tree stops at TREE_DEPTH.
  function treeOf(skillId, skills) {
    const byId = new Map((Array.isArray(skills) ? skills : []).filter((s) => s?.id).map((s) => [s.id, s]));
    const grow = (id, relation, path, depth) => {
      const s = byId.get(id), node = { id, name: s?.name || id, relation, missing: !s, cycle: path.has(id), children: [] };
      if (node.cycle || !s || depth >= TREE_DEPTH) { node.cut = !node.cycle && !!s && depth >= TREE_DEPTH && (s.dependencies || []).length > 0; return node; }
      const next = new Set(path).add(id);
      const deps = [...(s.dependencies || [])].filter((d) => d?.skill_id).sort((a, b) => (a.relation === "requires" ? 0 : 1) - (b.relation === "requires" ? 0 : 1));
      node.children = deps.map((d) => grow(d.skill_id, d.relation === "recommended" ? "recommended" : "requires", next, depth + 1));
      return node;
    };
    return grow(skillId, "", new Set(), 0);
  }
  const countTree = (n) => 1 + n.children.reduce((a, c) => a + countTree(c), 0);

  // the tree as nested lists; a node with children opens and closes, its name opens the skill
  function treeView(root, deps, open) {
    const item = (n) => {
      const li = deps.el("li", `sk-node${n.relation === "recommended" ? " soft" : ""}${n.missing ? " missing" : ""}`), row = deps.el("div", "sk-node-row");
      li.setAttribute("role", "treeitem");
      let kids = null;
      if (n.children.length) {
        const t = deps.el("button", "sk-toggle", "▾"); t.type = "button"; t.setAttribute("aria-label", "접기·펼치기"); t.setAttribute("aria-expanded", "true");
        t.addEventListener("click", () => { const shut = t.getAttribute("aria-expanded") === "true"; t.setAttribute("aria-expanded", String(!shut)); t.textContent = shut ? "▸" : "▾"; kids.hidden = shut; });
        row.append(t);
      } else row.append(deps.el("span", "sk-toggle-gap"));
      const name = raw(deps.el("button", "sk-name", n.name)); name.type = "button";
      if (n.missing) name.disabled = true; else name.addEventListener("click", () => open(n.id));
      row.append(name);
      if (n.relation) row.append(deps.el("small", "sk-rel", n.relation === "recommended" ? "권장" : "필수"));
      if (n.missing) row.append(deps.el("small", "sk-flag", "설치 안 됨"));
      if (n.cycle) row.append(deps.el("small", "sk-flag", "순환"));
      if (n.cut) row.append(deps.el("small", "sk-flag", "더 있음"));
      li.append(row);
      if (n.children.length && !n.cycle) { kids = deps.el("ul", "sk-tree-kids"); kids.setAttribute("role", "group"); kids.append(...n.children.map(item)); li.append(kids); }
      return li;
    };
    const ul = deps.el("ul", "sk-tree"); ul.setAttribute("role", "tree"); ul.setAttribute("aria-label", "스킬 의존 트리");
    ul.append(item(root));
    return ul;
  }

  // deps: { el, button, request, query(extra), scope(), failText(error), bubbles(opts) → {el, setItems, setEdges, destroy}, openSkill(id) }
  function mount(host, deps) {
    const { el, button } = deps;
    const tabs = el("div", "kg-tabs"), panes = { ent: el("div", "kg-pane"), skill: el("div", "kg-pane") };
    tabs.setAttribute("role", "group"); tabs.setAttribute("aria-label", "보는 그래프");
    for (const [k, label] of [["ent", "이름 관계"], ["skill", "스킬 의존"]]) {
      const c = el("button", `chip mem-kind${k === "ent" ? " active" : ""}`, label); c.type = "button"; c.setAttribute("aria-pressed", String(k === "ent"));
      c.addEventListener("click", () => { for (const b of tabs.children) { const on = b === c; b.classList.toggle("active", on); b.setAttribute("aria-pressed", String(on)); } for (const [pk, p] of Object.entries(panes)) p.hidden = pk !== k; if (k === "skill" && !skillsLoaded) void loadSkills(); });
      tabs.append(c);
    }
    panes.skill.hidden = true;
    host.append(tabs, panes.ent, panes.skill);
    const failed = (box, e, again) => { box.replaceChildren(el("p", "ov-win-err", deps.failText(e))); if (e?.message !== "access_denied") box.append(button("다시 시도", "small", null, again)); };

    // 이름 관계
    const search = el("input"), depthSel = el("select"), pick = el("div", "ov-win-list kg-pick"), canvas = el("div", "kg-canvas"), legend = el("div", "dbg-legend"), rel = el("div", "ov-win-list kg-rels");
    search.type = "search"; search.maxLength = 120; search.placeholder = "이름 찾기"; search.setAttribute("aria-label", "이름 찾기");
    for (const d of [1, 2, 3]) { const o = el("option", "", `${d}단계`); o.value = String(d); depthSel.append(o); }
    depthSel.value = "1"; depthSel.setAttribute("aria-label", "몇 단계까지");
    const bar = el("div", "ov-wide-bar"); bar.append(search, depthSel);
    for (const [cls, label] of [["kg-key-human", "사람이 단 관계"], ["kg-key-auto", "자동 관계"]]) { const k = el("span", `dbg-key ${cls}`); k.append(el("i", ""), el("span", "", label)); legend.append(k); }
    canvas.append(el("p", "ov-win-empty", "이름을 고르면 이어진 관계를 그려요."));
    panes.ent.append(bar, pick, canvas, legend, rel);
    const names = new Map();
    let chosen = null, map = null, entGen = 0, graphGen = 0, timer = 0;
    async function loadEntities() {
      const mine = ++entGen;
      pick.replaceChildren(el("p", "ov-win-empty", "불러오는 중…"));
      try {
        const r = await deps.request(`/v1/entities?${deps.query({ q: search.value.trim(), limit: 30 })}`);
        if (mine !== entGen) return;
        const items = (Array.isArray(r?.items) ? r.items : []).filter((x) => x?.id);
        for (const x of items) names.set(x.id, x);
        if (!items.length) { pick.replaceChildren(el("p", "ov-win-empty", search.value.trim() ? "맞는 이름이 없어요." : "아직 모아 둔 이름이 없어요.")); return; }
        pick.replaceChildren(...items.map((x) => {
          const b = el("button", `kg-ent${chosen === x.id ? " on" : ""}`); b.type = "button"; b.setAttribute("aria-pressed", String(chosen === x.id));
          b.append(raw(el("span", "", x.name || x.id)), el("small", "", `기억 ${Number(x.mentions) || 0}개`));
          b.addEventListener("click", () => { chosen = x.id; for (const o of pick.children) { const on = o === b; o.classList.toggle("on", on); o.setAttribute("aria-pressed", String(on)); } void expand(); });
          return b;
        }));
      } catch (e) { if (mine === entGen) failed(pick, e, () => void loadEntities()); }
    }
    async function expand() {
      if (!chosen) return;
      const mine = ++graphGen, start = { kind: "named_entity", id: chosen };
      canvas.replaceChildren(el("p", "ov-win-empty", "관계를 불러오는 중…")); rel.replaceChildren();
      try {
        const r = await deps.request("/v1/knowledge-graph/expand", { method: "POST", body: JSON.stringify({ scope: deps.scope(), start, max_depth: Number(depthSel.value), limit: 50 }) });
        if (mine !== graphGen) return;
        const g = graphOf(r?.items, start, names);
        map?.destroy(); map = null;
        canvas.replaceChildren();
        if (g.edges.length) {
          map = deps.bubbles({
            tabs: [["depth", "거리별"], ["type", "종류별"]],
            groupOf: (m, p) => (m === "depth" ? { key: `d${p.depth}`, name: DEPTH_NAME[p.depth] || DEPTH_NAME[3], ord: p.depth, color: p.depth === 0 ? START : OTHER } : { key: p.kind, name: p.kind, color: p.color }),
            tip: (id) => { const n = g.nodes.find((x) => x.id === id); return n && { text: n.name, meta: n.kind }; },
            card: (id) => { const n = g.nodes.find((x) => x.id === id); return n && { title: n.name, place: DEPTH_NAME[n.depth] || "", meta: n.kind }; },
            onSelect: () => {}, onClear: () => {}, onZoom: () => {},
          });
          canvas.append(map.el); map.setItems(g.nodes); map.setEdges(g.edges);
        }
        if (r?.truncated) canvas.append(el("small", "", "관계가 많아 50개까지만 그렸어요."));
        rel.replaceChildren(...relationRows(g, deps));
      } catch (e) { if (mine === graphGen) failed(canvas, e, () => void expand()); }
    }
    search.addEventListener("input", () => { clearTimeout(timer); timer = setTimeout(() => void loadEntities(), 250); });
    depthSel.addEventListener("change", () => void expand());

    // 스킬 의존
    const skillPick = el("select"), tree = el("div", "sk-tree-box");
    skillPick.setAttribute("aria-label", "스킬 고르기");
    panes.skill.append(skillPick, tree);
    let skills = [], skillsLoaded = false;
    const drawTree = () => {
      const root = treeOf(skillPick.value, skills);
      tree.replaceChildren(treeView(root, deps, deps.openSkill), el("small", "", root.children.length ? `스킬 ${countTree(root) - 1}개에 기대요` : "이 스킬은 다른 스킬에 기대지 않아요."));
    };
    async function loadSkills() {
      skillsLoaded = true;
      tree.replaceChildren(el("p", "ov-win-empty", "불러오는 중…"));
      try {
        const r = await deps.request(`/v1/skills?${deps.query({ limit: 500 })}`);
        skills = Array.isArray(r?.items) ? r.items : [];
        const withDeps = skills.filter((s) => (s.dependencies || []).length).sort((a, b) => String(a.name).localeCompare(String(b.name)));
        if (!withDeps.length) { skillPick.replaceChildren(); tree.replaceChildren(el("p", "ov-win-empty", "다른 스킬을 필요로 하는 스킬이 없어요.")); return; }
        skillPick.replaceChildren(...withDeps.map((s) => { const o = raw(el("option", "", s.name || s.id)); o.value = s.id; return o; }));
        skillPick.value = withDeps[0].id;
        drawTree();
      } catch (e) { skillsLoaded = false; failed(tree, e, () => void loadSkills()); }
    }
    skillPick.addEventListener("change", drawTree);

    const done = loadEntities();
    return { done, expand, choose: (id) => { chosen = id; return expand(); }, loadSkills, destroy: () => { clearTimeout(timer); map?.destroy(); } };
  }

  return { graphOf, relationRows, treeOf, treeView, mount };
})();
