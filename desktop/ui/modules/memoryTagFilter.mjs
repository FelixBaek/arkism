// @ts-check
export function tagFilterControls(deps) {
  const selected = deps.memory.tagsAll || [];
  const set = (tags) => {
    deps.memory.tagsAll = tags;
    deps.render(false);
    deps.$(".mem-tags-open")?.focus();
  };
  const edit = deps.button("모든 태그 포함", "ghost small mem-tags-open", null, () => openTagFilter(deps, selected, set));
  if (!selected.length) return [edit];
  edit.append(deps.el("output", "", String(selected.length)));
  return [edit, deps.button("태그 조건 해제", "ghost small", null, () => set([]))];
}

function openTagFilter(deps, selected, set) {
  const dialog = deps.el("dialog", "cn-confirm"), form = deps.el("form");
  const label = deps.el("label", "mem-tag-lines", "태그를 한 줄에 하나씩 입력하세요.");
  const field = deps.el("textarea", "cn-confirm-input");
  field.rows = 4;
  field.value = selected.join("\n");
  label.append(field);
  const buttons = deps.el("div", "cn-confirm-btns");
  const cancel = deps.button("취소", "", null, () => dialog.close());
  cancel.type = "button";
  const apply = deps.el("button", "btn primary", "적용");
  apply.type = "submit";
  buttons.append(cancel, apply);
  const title = deps.el("h2", "", "모든 태그 포함");
  title.id = "memory-tag-filter-title";
  dialog.setAttribute("aria-labelledby", title.id);
  form.append(title, label, buttons);
  dialog.append(form);
  document.body.append(dialog);
  const owner = () => JSON.stringify([deps.state.server, deps.state.scope, deps.state.token]);
  const openedFor = owner();
  form.addEventListener("submit", event => {
    event.preventDefault();
    const tags = [...new Set(field.value.split(/\r?\n/).map(tag => tag.trim()).filter(Boolean))];
    if (tags.length > 32 || tags.some(tag => new TextEncoder().encode(tag).length > 128)) {
      const message = "태그는 최대 32개이며 각각 128바이트까지 입력할 수 있어요.";
      field.setCustomValidity(globalThis.ArkismI18n?.translate(message) ?? message);
      field.reportValidity();
      return;
    }
    dialog.close();
    if (openedFor === owner() && deps.state.view === "memories" && deps.memory.memTab === "active" && !deps.memory.validAt) set(tags);
  });
  field.addEventListener("input", () => field.setCustomValidity(""));
  dialog.addEventListener("close", () => dialog.remove(), { once: true });
  dialog.showModal();
  field.focus();
}
