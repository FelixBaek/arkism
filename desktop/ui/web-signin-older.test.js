// Account sign-in against a server that does not name the account yet: the app keeps its own user id.
// Run: node --test desktop/ui/web-signin-older.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const bootSignIn = require("./testdata/web-signin-harness.js");

let t;
test.before(async () => { t = await bootSignIn(200); });
test.after(() => t?.stop());

test("without principal_id the sign-in keeps the user id the app had", async () => {
  await t.until(() => t.app.$("#unlock").hidden && t.app.window.sessionStorage.getItem("arkism.webToken"));
  assert.equal(t.pages.state.scope.user_id, "management:owner");
});
