// Account sign-in on the /app/ login screen: an allowed account comes back from the provider.
// Run: node --test desktop/ui/web-signin.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const bootSignIn = require("./testdata/web-signin-harness.js");

let t;
// The whole answer as the server sends it (OIDCSignIn in internal/memory/oidc_login.go).
const ANSWER = { token: "role-token", email: "me@example.com", role: "member", principal_id: "role:member", workspace_id: "ws", project_id: "pr" };
test.before(async () => { t = await bootSignIn(200, ANSWER); });
test.after(() => t?.stop());

test("an allowed account opens the space the server names and keeps the token in this tab", async () => {
  await t.until(() => t.app.$("#unlock").hidden && t.app.window.sessionStorage.getItem("arkism.webToken"));
  assert.equal(t.app.$("#unlock-error").textContent, "");
  assert.equal(t.app.$("#unlock").hidden, true);
  assert.equal(t.app.window.sessionStorage.getItem("arkism.webToken"), "role-token");
  assert.equal(t.app.window.sessionStorage.getItem("arkism.webSignIn"), null, "the pending sign-in is used once");
  assert.equal(t.pages.state.scope.workspace_id, "ws");
  assert.equal(t.pages.state.scope.project_id, "pr");
  assert.equal(t.pages.state.scope.user_id, "role:member", "the account the server signed in, not this app's default person");
});
