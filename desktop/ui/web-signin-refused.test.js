// Account sign-in on the /app/ login screen when the server refuses the account, and the button itself.
// Run: node --test desktop/ui/web-signin-refused.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const bootSignIn = require("./testdata/web-signin-harness.js");

let t;
test.before(async () => { t = await bootSignIn(403); });
test.after(() => t?.stop());

test("an account the server refuses stays on the login screen with the reason and no token", async () => {
  await t.until(() => t.app.$("#unlock-error").textContent);
  assert.deepEqual(t.posted, [["/v1/auth/oidc", { code: "c1", state: "st", code_verifier: "v".repeat(43), redirect_uri: t.preview.origin + "/app/" }]]);
  assert.match(t.app.$("#unlock-error").textContent, /들어올 수 없어요/);
  assert.equal(t.app.$("#unlock").hidden, false);
  assert.equal(t.app.window.sessionStorage.getItem("arkism.webToken"), null);
});

test("the Google button shows beside the token field and leaves for the provider", async () => {
  assert.equal(t.app.$("#web-signin").hidden, false);
  assert.equal(t.app.$("#web-signin-button").textContent, "Google로 로그인");
  assert.equal(t.app.$("#ssh-form input").type, "password", "the token stays as the way back in");
  await t.app.click("#web-signin-button", 50);
  await t.until(() => t.went.length);
  assert.deepEqual(t.went, ["https://accounts.google.com/auth?s=2"]);
  assert.equal(t.app.$("#unlock-error").textContent, "");
  t.startStatus = 429;
  await t.app.click("#web-signin-button", 50);
  await t.until(() => t.app.$("#unlock-error").textContent);
  assert.match(t.app.$("#unlock-error").textContent, /너무 여러 번/);
  assert.equal(t.app.$("#web-signin-button").disabled, false);
});
