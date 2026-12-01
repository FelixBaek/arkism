// Redrawing a search field mid-composition detaches the input method from its text.
export function onSearchInput(field, apply) {
  field.addEventListener("input", event => {
    if (!event.isComposing) apply();
  });
  field.addEventListener("compositionend", apply);
}
