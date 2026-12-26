// Account sign-in by a person whose role may not act for the owner: the shared part of the project opens.
// Run: node --test desktop/ui/web-signin-shared.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const bootSignIn = require("./testdata/web-signin-harness.js");

let t;
test.before(async () => { t = await bootSignIn(200, {}, "management:owner"); });
test.after(() => t?.stop());

test("a role without the owner's user scope signs in to what the project shares", async () => {
  await t.until(() => t.app.window.sessionStorage.getItem("arkism.webToken") || t.app.$("#unlock-error").textContent);
  assert.equal(t.app.$("#unlock-error").textContent, "");
  assert.equal(t.app.$("#unlock").hidden, true);
  assert.equal(t.pages.state.scope.project_id, "pr");
  assert.equal(t.pages.state.scope.user_id, "", "no user in the scope");
  assert.equal(JSON.parse(t.app.window.localStorage.getItem("arkism.scope")).user_id, "management:owner", "the next person here is not kept out of their own scope");
});
