const test = require("node:test");
const assert = require("node:assert/strict");

test("list search redraws after an IME commits, and on ordinary input", async () => {
  const { onSearchInput, searchIsComposing } = await import("./modules/searchComposition.mjs");
  const field = new EventTarget();
  const searches = [];
  onSearchInput(field, () => searches.push(field.value));
  field.dispatchEvent(new Event("compositionstart"));
  assert.equal(searchIsComposing(field), true);
  for (const value of ["ㅎ", "하", "한"]) {
    field.value = value;
    field.dispatchEvent(Object.assign(new Event("input"), { isComposing: true }));
  }
  assert.deepEqual(searches, []);
  field.dispatchEvent(new Event("compositionend"));
  assert.equal(searchIsComposing(field), false);
  field.value = "한a";
  field.dispatchEvent(new Event("input"));
  assert.deepEqual(searches, ["한", "한a"]);
});
