// Web mode in the DOM stand-in: memoryd serves the screens at /app/ and the person signs in with a pasted token.
// The token is kept in sessionStorage only (never localStorage) and goes out as a Bearer header to this origin.
// Run: node --test desktop/ui/web-login.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const { boot, startPreview } = require("./testdata/app-harness.js");

const realFetch = globalThis.fetch;
const sent = [];
let app, pages, preview, away = false;
test.before(async () => {
  preview = await startPreview();
  app = await boot({
    preview,
    stored: { "arkism.mode": null }, // a browser on this origin has never chosen a mode
    beforeEntry: (env) => {
      delete env.window.__TAURI__;
      const u = new URL(preview.origin + "/app/");
      Object.assign(env.window.location, { href: u.href, origin: u.origin, host: u.host, hostname: u.hostname, pathname: u.pathname });
      env.window.fetch = (url, init) => {
        const auth = init?.headers?.Authorization || "";
        sent.push([url, auth]);
        if (away) return Promise.reject(new TypeError("Failed to fetch"));
        if (auth === "Bearer wrong") return Promise.resolve(new Response("{\"error\":\"unauthorized\"}", { status: 401 }));
        if (url.includes("project_id=closed")) return Promise.resolve(new Response("{\"code\":\"access_denied\"}", { status: 403 }));
        return realFetch(url, init);
      };
      let fn;
      Object.defineProperty(env.window, "ArkismPages", { configurable: true, get: () => fn, set: (f) => { fn = (d) => { pages = d; return f(d); }; } });
    }
  });
  await app.settle(300);
});
test.after(() => { app?.stop(); preview?.stop(); });

const tokenInput = () => app.$("#ssh-form input");
async function signIn(value) {
  sent.length = 0;
  tokenInput().value = value;
  await app.click("#ssh-button", 300);
}
const localValues = () => [...app.window.localStorage._map.values()];

test("the login form asks for a token, in Korean, with no SSH or this-PC choice", () => {
  assert.equal(app.$("#unlock").hidden, false);
  assert.equal(app.$("#unlock-title").textContent, "Arkism 서버에 로그인");
  assert.equal(app.$("#unlock-box").hidden, false, "the token form is visible");
  assert.equal(app.$("#start-choice").hidden, true, "no 이 PC / SSH cards in a browser");
  assert.equal(app.$("#ssh-test").hidden, true);
  assert.equal(tokenInput().type, "password");
  assert.ok(sent.every(([, auth]) => auth === "Bearer " || auth === ""), "no token goes out before sign-in");
});

test("a malformed token is refused before any request", async () => {
  await signIn("two words");
  assert.match(app.$("#unlock-error").textContent, /접속 토큰/);
  assert.ok(!sent.some(([url]) => url.includes("/v1/capabilities")), "no sign-in request");
});

test("a token the server rejects is not kept anywhere", async () => {
  await signIn("wrong");
  assert.ok(sent.some(([url, auth]) => url.startsWith(preview.origin + "/v1/") && auth === "Bearer wrong"));
  assert.notEqual(app.$("#unlock-error").textContent, "");
  assert.equal(app.$("#unlock").hidden, false);
  assert.equal(app.window.sessionStorage.getItem("arkism.webToken"), null);
  assert.equal(pages.state.token, "");
});

test("a server that does not answer is said in words, with no raw browser text", async () => {
  away = true;
  await signIn("good-token");
  away = false;
  assert.match(app.$("#unlock-error").textContent, /^서버 연결이 끊겼어요\. 서버 주소와 네트워크를 확인하세요\.$/);
});

const counts = () => [...app.$$(".rail-counts output"), ...app.$$(".nav-count")].map((n) => n.textContent).filter(Boolean);

test("a good token signs in to this origin and lives in sessionStorage only", async () => {
  const user = app.$("#ssh-form").querySelectorAll("details input").at(-1);
  assert.equal(user.placeholder, "management:owner");
  user.value = "  project-owner  ";
  await signIn("  good-token  ");
  const done = () => app.window.sessionStorage.getItem("arkism.webToken") || app.$("#unlock-error").textContent;
  for (let i = 0; i < 1500 && !done(); i++) await app.settle(20); // real fetches to the preview server; a busy computer takes a while
  assert.equal(app.$("#unlock-error").textContent, "");
  assert.equal(app.$("#unlock").hidden, true);
  assert.ok(sent.length > 0 && sent.filter(([url]) => url.includes("/v1/capabilities")).every(([url, auth]) => url.startsWith(preview.origin + "/") && auth === "Bearer good-token"));
  assert.equal(app.window.sessionStorage.getItem("arkism.webToken"), "good-token");
  assert.ok(!localValues().some((v) => String(v).includes("good-token")), "the token never reaches localStorage");
  assert.equal(pages.state.scope.user_id, "project-owner");
  const card = () => app.dom.text(app.$("#status-list"));
  assert.match(card(), /로그인 상태\s*로그인됨/);
  assert.doesNotMatch(card(), /SSH/, "a browser has no SSH connection");
  const scope = JSON.parse(app.window.localStorage.getItem("arkism.scope"));
  assert.equal(scope.user_id, "project-owner");
  assert.ok(sent.some(([url]) => new URL(url).searchParams.get("user_id") === "project-owner"));
  assert.ok(pages.state.data.memories.length > 0 && counts().length > 0, "the signed-in screens hold records and counts");
  assert.equal(tokenInput().value.trim(), "good-token");
  // the server stops: the banner comes by itself, and its 지금 다시 연결 answers although nothing could be loaded
  away = true;
  for (let i = 0; i < 20 && app.$("#server-banner").hidden; i++) await app.settle(5000);
  assert.match(app.dom.text(app.$("#server-banner")), /서버 연결이 끊겼어요/);
  await app.click("#server-banner button", 50);
  assert.match(app.dom.text(app.$("#notice")), /아직 서버에 닿지 못했어요\./);
  away = false;
});

test("another space opens for the same account and stays after a reload; a refused one leaves the app where it was", async () => {
  const at = () => [pages.state.scope.project_id, JSON.parse(app.window.localStorage.getItem("arkism.scope")).project_id];
  sent.length = 0;
  await pages.openSpace("orbit");
  assert.deepEqual(at(), ["orbit", "orbit"]); assert.equal(pages.state.scope.user_id, "project-owner");
  assert.ok(sent.filter(([url]) => url.includes("project_id=")).every(([url]) => url.includes("project_id=orbit")), "nothing more is read from the space it left");
  await assert.rejects(pages.openSpace("closed"), /access_denied/);
  assert.deepEqual(at(), ["orbit", "orbit"]);
  await assert.rejects(pages.openSpace("closed", true), /access_denied/);
  assert.deepEqual(at(), ["closed", "closed"], "a renamed space has no way back");
});

test("연결 끊기 forgets the token", async () => {
  sent.length = 0;
  pages.disconnect();
  await app.settle(50);
  assert.equal(app.window.sessionStorage.getItem("arkism.webToken"), null);
  assert.equal(app.$("#unlock").hidden, false);
  assert.equal(tokenInput().value, "", "one click on 연결하기 must not sign the same person in again");
  assert.equal(app.$("#ssh-form").querySelectorAll("details input").at(-1).value, "project-owner", "the workspace fields are no secret and stay filled in");
  assert.deepEqual(counts(), [], "the menu keeps no number of the account that left");
  assert.equal(pages.state.data.memories.length, 0);
  assert.equal(app.$("#table").childElementCount, 0);
  assert.deepEqual(sent, [], "nothing is asked of the server without a sign-in");
  await app.click("#ssh-button", 300);
  assert.match(app.$("#unlock-error").textContent, /접속 토큰을 넣어 주세요/);
});
