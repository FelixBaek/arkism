import { defaultBranchComparison } from "./skillFileVersion.mjs";

// A shared reference belongs to one approved body. Saving it does not establish its provenance.
export function sharedSkillReference(deps, skill, digest, ownerBox) {
  const scope = {...deps.state.scope};
  const query = deps.query();
  const skillURL = "/v1/skills/" + encodeURIComponent(skill.id);
  const generation = deps.generation;
  const area = deps.el("div", "");
  const note = deps.el("p", "meta", "");
  note.setAttribute("role", "status");
  const active = () => area.isConnected && generation === deps.generation;
  let saved = skill.skill_file_reference;
  let selected = "";
  let saving = false;

  function pathOf(reference) {
    return reference?.version_id === skill.version_id && reference.content_hash === digest &&
      typeof reference.location === "string" && defaultBranchComparison(reference.location) ? reference.location : "";
  }
  async function update(location) {
    if (saving || !active()) return;
    saving = true;
    draw();
    try {
      const parent = await deps.request(skillURL + "?" + query);
      if (!active()) return;
      if (parent.active_version !== skill.version_id || pathOf(parent.skill_file_reference) !== pathOf(saved)) {
        throw new Error("저장된 비교 기준이 바뀌었어요. 스킬을 다시 열어 확인하세요.");
      }
      const data = {scope, expected_revision:parent.revision, version_id:skill.version_id, content_hash:digest, location};
      const updated = await deps.request(skillURL + "/comparison_reference", {method:"POST",body:JSON.stringify(data)});
      if (!active()) return;
      if (updated.active_version !== skill.version_id || pathOf(updated.skill_file_reference) !== location) {
        throw new Error("비교 주소를 저장하지 못했어요.");
      }
      saved = updated.skill_file_reference;
      skill.skill_file_reference = saved;
      note.textContent = location ? "비교 주소를 저장했어요." : "저장된 비교 주소를 지웠어요.";
    } catch (error) {
      if (active()) note.textContent = error.message;
    } finally {
      saving = false;
      draw();
    }
  }
  function draw() {
    const path = pathOf(saved);
    const children = [];
    if (path) {
      const anchor = deps.el("a", "v4s-link", path);
      anchor.href = path; anchor.target = "_blank"; anchor.rel = "noopener noreferrer";
      const remove = deps.button("비교 주소 지우기", "small", null, () => update(""));
      remove.disabled = saving;
      children.push(deps.el("span", "meta", "저장된 비교 주소"), anchor, remove);
    }
    if (selected && selected !== path) {
      const save = deps.button("이 버전의 비교 주소 저장", "small", null, () => update(selected));
      save.disabled = saving;
      children.push(save);
    }
    area.replaceChildren(...children,note);
  }
  ownerBox.append(area);
  draw();
  return {
    savedPath:pathOf(saved),
    select(location) {
      selected = "";
      if (location && defaultBranchComparison(location)) {
        const u = new URL(location);
        selected = u.origin + u.pathname;
      }
      note.textContent = "";
      draw();
    }
  };
}
