// Redrawing a search field mid-composition detaches the input method from its text.
const composingFields = new WeakSet();

export function searchIsComposing(field) {
  return composingFields.has(field);
}

export function onSearchInput(field, apply) {
  field.addEventListener("compositionstart", () => composingFields.add(field));
  field.addEventListener("input", event => {
    if (!event.isComposing) apply();
  });
  field.addEventListener("compositionend", () => {
    composingFields.delete(field);
    apply();
  });
}
