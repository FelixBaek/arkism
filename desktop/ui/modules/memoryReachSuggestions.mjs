// Approved memories can acquire a new reach suggestion after use in other projects.
// The cursor pages memories (even an empty page can have a successor).
import { knownProjects, offerProjects, projectKeyProblem } from "./memoryEdits.mjs";

export function createReachSuggestions(deps) {
  const { state, el, button, request, query } = deps;
  const labels = { personal: "개인", general: "범용", project: "이 프로젝트만" };
  const tr = text => globalThis.ArkismI18n?.translate(text) || text;
  const describe = (reach, project) => [tr(labels[reach] || reach), project].filter(Boolean).join(" · ");
  let owner, panel;
  function draw() {
    const host = deps.$("#table");
    const authority = () => JSON.stringify([deps.generation, state.server, state.scope, state.token, state.caps?.principal_id, state.caps?.role, state.caps?.actions?.supersede]);
    const identity = authority();
    deps.$("#chips").replaceChildren(); deps.$("#controls").replaceChildren(); deps.$("#stats").replaceChildren();
    if (panel?.parentNode === host && owner === identity) return;
    const root = el("section", "mem-reach-review");
    owner = identity; panel = root; host.replaceChildren(root);
    const scope = JSON.stringify(state.scope);
    const live = () => panel === root && root.isConnected && state.view === "memories" && deps.memory.memTab === "reach" &&
      identity === authority();
    const writable = () => live() && state.caps?.role === "human" && state.caps?.actions?.supersede === true;
    const notice = el("p", "meta"), rows = el("div"), nav = el("div", "d-buttons");
    notice.setAttribute("role", "status"); root.append(notice, rows, nav);
    let busy = false, epoch = 0;
    const cursors = new Set();
    const route = cursor => "/v1/memory-reach-suggestions?" + query({ limit: 50, ...(cursor ? { cursor } : {}) });
    function describeItem(item) {
      const block = el("div", "d-action");
      block.append(deps.raw(el("strong", "", item.text)), el("p", "", [describe(item.reach, item.reach_project), describe(item.suggestion.reach, item.suggestion.reach_project)].join(" → ")),
        el("p", "", item.suggestion.reason));
      return block;
    }
    async function read(cursor = "", result = "") {
      if (!live() || busy) return;
      busy = true; epoch++;
      nav.replaceChildren(); rows.replaceChildren(); notice.textContent = tr("불러오는 중…");
      try {
        const page = await request(route(cursor));
        if (!live()) return;
        const entries = page.items || [], next = page.next_cursor;
        if (cursor) cursors.add(cursor); else cursors.clear();
        notice.textContent = result;
        if (!entries.length) rows.append(el("p", "", next ? "이 페이지에 범위 제안이 없어요." : "이 페이지에서 검토할 범위 제안이 없어요."));
        for (const item of entries) {
          const block = describeItem(item); rows.append(block);
          if (writable()) {
            block.append(button("제안 적용", "small", null, () => decide(item, cursor, false)),
              button("제안 기각", "small", null, () => decide(item, cursor, true)));
          }
        }
        if (next && !cursors.has(next)) nav.append(button("다음 페이지", "small", null, () => read(next)));
      } catch { if (live()) notice.textContent = tr("범위 제안을 불러올 수 없어요. 연결과 조회 권한을 확인하세요."); }
      finally { busy = false; if (live()) nav.append(button("처음부터 다시 보기", "small", null, () => read())); }
    }
    function decide(item, cursor, dismiss) {
      if (!writable() || busy) return;
      const ticket = ++epoch, block = describeItem(item), proposed = item.suggestion;
      const chooseProject = !dismiss && proposed.reach === "project" && !proposed.reach_project;
      const project = el("input"), known = knownProjects(state.data?.memories); project.maxLength = 256; project.placeholder = "owner/repo";
      project.addEventListener("input", () => project.setCustomValidity(""));
      rows.replaceChildren(block); nav.replaceChildren();
      if (chooseProject) {
        const label = el("label", "", "적용할 프로젝트 식별자"); label.append(project, offerProjects(deps, project, known)); block.append(label);
      }
      block.append(el("p", "", dismiss ? "이 제안을 기각하고 현재 범위를 유지할까요?" : "이 기억의 회상 범위를 변경할까요?"));
      block.append(button("취소", "small", null, () => read(cursor)), button("확인", "small", null, async () => {
        if (busy || !writable() || epoch !== ticket) return;
        const key = chooseProject ? project.value.trim() : proposed.reach_project;
        const problem = chooseProject && projectKeyProblem(key, known);
        if (problem) { project.setCustomValidity(tr(problem)); project.reportValidity(); return; }
        busy = true; rows.replaceChildren(); notice.textContent = tr("불러오는 중…");
        let result;
        try {
          const fresh = (await request(route(cursor))).items?.find(entry => entry.memory_id === item.memory_id);
          if (!writable() || epoch !== ticket) return;
          if (!fresh || fresh.revision !== item.revision || fresh.suggestion_hash !== item.suggestion_hash || fresh.suggestion.reach !== proposed.reach || fresh.suggestion.reach_project !== proposed.reach_project) {
            result = "제안이 바뀌었어요. 최신 내용을 다시 확인하세요.";
          } else {
            await request("/v1/memories/" + encodeURIComponent(item.memory_id) + (dismiss ? "/reach-suggestion/dismiss" : "/reach"), {
              method: "POST", body: JSON.stringify({ scope: JSON.parse(scope), expected_revision: item.revision, reach: proposed.reach, ...(!dismiss && item.suggestion_hash ? { expected_suggestion_hash: item.suggestion_hash } : {}), ...(key ? { reach_project: key } : {}) })
            });
            result = dismiss ? "범위 제안을 기각했어요." : "기억의 회상 범위를 변경했어요.";
          }
        } catch (error) {
          result = error.status === 409 ? "제안이 바뀌었어요. 최신 내용을 다시 확인하세요." : "변경 결과를 확인할 수 없어요. 최신 제안을 다시 확인하세요.";
        }
        finally { busy = false; }
        if (live()) await read(cursor, tr(result));
      }));
    }
    void read();
  }
  return { draw };
}
