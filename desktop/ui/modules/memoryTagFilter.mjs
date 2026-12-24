// @ts-check
export function tagFilterControls(deps) {
  const selected = deps.memory.tagsAll || [];
  const set = (tags) => {
    deps.memory.tagsAll = tags;
    deps.render(false);
    deps.$(".mem-tags-open")?.focus();
  };
  const edit = deps.button("태그 고르기", "ghost small mem-tags-open", null, () => openTagFilter(deps, selected, set));
  if (!selected.length) return [edit];
  // each picked tag is a chip of its own; pressing it takes that tag out
  const picked = selected.map((tag) => {
    const chip = deps.button("", "small mem-tag-on", null, () => set(selected.filter((t) => t !== tag)));
    chip.append(deps.raw(deps.el("span", "", tag)), deps.el("span", "mem-tag-x", "×"));
    chip.setAttribute("aria-label", `${tag} ${globalThis.ArkismI18n?.translate("빼기") ?? "빼기"}`);
    return chip;
  });
  return [...picked, edit, deps.button("태그 조건 해제", "ghost small", null, () => set([]))];
}

// Only offer labels from the current authorized catalog and rows visible inside its scroll area.
function visibleMemoryIds(table) {
  const bounds = table.getBoundingClientRect();
  const visible = new Set();
  for (const row of table.querySelectorAll("[data-id]")) {
    const rect = row.getBoundingClientRect();
    if (row.closest("[hidden]") || row.checkVisibility?.({ visibilityProperty: true, opacityProperty: true }) === false) continue;
    if (rect.width > 0 && rect.height > 0 && rect.bottom > bounds.top && rect.top < bounds.bottom) visible.add(row.dataset.id);
  }
  return visible;
}

function visibleTagChoices(deps) {
  const visible = visibleMemoryIds(deps.$("#table"));
  const labels = new Set();
  for (const row of deps.catalogQuery.snapshot("memories").items) {
    if (row.status !== "active" || !visible.has(row.id)) continue;
    for (const tag of row.tags || []) {
      if (typeof tag === "string" && tag && tag !== "capture" && !/^(session|event_id|event|trace|basis|sys|repo):/.test(tag)) labels.add(tag);
      if (labels.size === 12) return [...labels];
    }
  }
  return [...labels];
}

function choiceControls(deps, field) {
  const choices = visibleTagChoices(deps);
  if (!choices.length) return [];
  const select = deps.el("select", "mem-select"), label = deps.el("label", "mem-tag-lines", "현재 보이는 기억의 태그");
  for (const tag of choices) {
    const option = deps.raw(deps.el("option", "", tag));
    option.value = tag;
    select.append(option);
  }
  label.append(select);
  const add = deps.button("추가", "small", null, () => {
    const lines = field.value.split(/\r?\n/);
    if (!lines.some(line => line.trim() === select.value)) field.value = [...lines.filter(line => line.trim()), select.value].join("\n");
    field.setCustomValidity("");
    field.focus();
  });
  return [label, add];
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
  form.append(title, label, ...choiceControls(deps, field), buttons);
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
