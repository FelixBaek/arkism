// The tab of an account sign-in is loaded again: the token it holds opens the account the server named.
// Run: node --test desktop/ui/web-signin-reload.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const { boot, startPreview } = require("./testdata/app-harness.js");

const realFetch = globalThis.fetch;
let app, pages, preview;
test.before(async () => {
  preview = await startPreview();
  app = await boot({
    preview,
    stored: { "arkism.mode": null },
    beforeEntry: (env) => {
      delete env.window.__TAURI__;
      const u = new URL(preview.origin + "/app/");
      Object.assign(env.window.location, { href: u.href, origin: u.origin, host: u.host, hostname: u.hostname, pathname: u.pathname });
      env.window.fetch = realFetch;
      env.window.sessionStorage.setItem("arkism.webToken", "role-token");
      env.window.sessionStorage.setItem("arkism.webAccount", "role:member");
      let fn;
      Object.defineProperty(env.window, "ArkismPages", { configurable: true, get: () => fn, set: (f) => { fn = (d) => { pages = d; return f(d); }; } });
    }
  });
  await app.settle(300);
});
test.after(() => { app?.stop(); preview?.stop(); });

test("a reloaded tab keeps the account and stores it for nobody else", async () => {
  const stored = () => app.window.localStorage.getItem("arkism.scope"); // written once everything has loaded
  for (let i = 0; i < 300 && !stored() && !app.$("#unlock-error").textContent; i++) await app.settle(20);
  assert.equal(app.$("#unlock-error").textContent, "");
  assert.equal(app.$("#unlock").hidden, true);
  assert.equal(pages.state.scope.user_id, "role:member");
  assert.equal(app.window.sessionStorage.getItem("arkism.webAccount"), "role:member");
  assert.equal(JSON.parse(stored()).user_id, "management:owner");
});
