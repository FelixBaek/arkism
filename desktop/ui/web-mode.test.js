// Web mode (memoryd serves the screens under /app/): detection, the same-origin API base and
// the session-only token. Run: node --test desktop/ui/web-mode.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");

const load = () => import("./modules/webMode.mjs");
const memory = () => { const m = new Map(); return { getItem: (k) => m.get(k) ?? null, setItem: (k, v) => m.set(k, String(v)), removeItem: (k) => m.delete(k), m }; };

test("web mode is a plain browser under /app/, never the desktop shell", async () => {
  const { isWebMode } = await load();
  assert.equal(isWebMode({ pathname: "/app/" }, undefined), true);
  assert.equal(isWebMode({ pathname: "/app/index.html" }, null), true);
  assert.equal(isWebMode({ pathname: "/app/" }, { invoke() {} }), false, "the desktop app keeps its own transport");
  assert.equal(isWebMode({ pathname: "/" }, undefined), false, "the UI preview server is not web mode");
  assert.equal(isWebMode({ pathname: "/application" }, undefined), false);
  assert.equal(isWebMode(undefined, undefined), false);
});

test("a pasted token is trimmed; whitespace, control characters or huge pastes are refused", async () => {
  const { cleanToken } = await load();
  assert.equal(cleanToken("  abc.DEF-123_x  \n"), "abc.DEF-123_x");
  assert.equal(cleanToken("two words"), "");
  assert.equal(cleanToken("a\r\nX-Evil: 1"), "", "no header injection");
  assert.equal(cleanToken("a\x00b"), "");
  assert.equal(cleanToken("x".repeat(4097)), "");
  assert.equal(cleanToken(null), "");
});

test("the token lives in the given session storage and is removed on empty", async () => {
  const { readWebToken, saveWebToken, WEB_TOKEN_KEY } = await load();
  const s = memory();
  saveWebToken(s, "tok");
  assert.equal(s.m.get(WEB_TOKEN_KEY), "tok");
  assert.equal(readWebToken(s), "tok");
  saveWebToken(s, "");
  assert.equal(s.m.has(WEB_TOKEN_KEY), false);
  s.setItem(WEB_TOKEN_KEY, "bad token");
  assert.equal(readWebToken(s), "", "a stored value is validated again before it becomes a header");
  const broken = { getItem() { throw new Error("off"); }, setItem() { throw new Error("off"); }, removeItem() { throw new Error("off"); } };
  assert.equal(readWebToken(broken), "");
  assert.doesNotThrow(() => saveWebToken(broken, "tok"));
  assert.equal(readWebToken(undefined), "");
});

test("in web mode the API goes to the same origin with the token as a Bearer header", async () => {
  const { createAppApi } = await import("./modules/appApi.mjs");
  const seen = [];
  const realFetch = globalThis.fetch;
  globalThis.fetch = async (url, opts) => { seen.push([url, opts.headers]); return { status: 200, text: async () => "{\"ok\":true}" }; };
  try {
    const state = { server: "http://10.0.0.5:8091", token: "tok", scope: { workspace_id: "default" }, connection: { generation: 0 } };
    const api = createAppApi({ state, tauri: undefined, trimSlash: (u) => u.replace(/\/+$/, ""), readJSON: (t) => JSON.parse(t) });
    assert.deepEqual(await api.request("/v1/capabilities"), { ok: true });
    assert.equal(seen[0][0], "http://10.0.0.5:8091/v1/capabilities");
    assert.equal(seen[0][1].Authorization, "Bearer tok");
  } finally { globalThis.fetch = realFetch; }
});

const b64url = (buf) => Buffer.from(buf).toString("base64url");
async function withFetch(answer, run) {
  const real = globalThis.fetch, seen = [];
  globalThis.fetch = async (url, init) => { seen.push([url, init?.body ? JSON.parse(init.body) : null]); return answer(url); };
  try { return await run(seen); } finally { globalThis.fetch = real; }
}
const json = (body, status = 200) => new Response(JSON.stringify(body), { status });

test("the sign-in button follows the server: Google, another provider, off, or unreachable", async () => {
  const { webSignInProvider } = await load();
  const ask = (answer) => withFetch(answer, () => webSignInProvider("https://a.test"));
  assert.deepEqual(await ask(() => json({ client_id: "c", issuer: "https://accounts.google.com" })), { google: true });
  assert.deepEqual(await ask(() => json({ client_id: "c", issuer: "https://idp.test" })), { google: false });
  assert.equal(await ask(() => json({ code: "not_found" }, 404)), null);
  assert.equal(await ask(() => { throw new TypeError("offline"); }), null);
});

test("starting a sign-in sends an S256 challenge and keeps the verifier in this tab only", async () => {
  const { beginWebSignIn, WEB_SIGNIN_KEY } = await load();
  const s = memory();
  await withFetch(() => json({ authorization_url: "https://idp.test/auth?x=1", state: "st" }), async (seen) => {
    assert.equal(await beginWebSignIn("https://a.test", s), "https://idp.test/auth?x=1");
    const kept = JSON.parse(s.getItem(WEB_SIGNIN_KEY));
    assert.equal(kept.redirect, "https://a.test/app/");
    assert.match(kept.verifier, /^[\w-]{43}$/);
    const digest = b64url(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(kept.verifier)));
    assert.deepEqual(seen, [["https://a.test/v1/auth/oidc/start", { redirect_uri: "https://a.test/app/", code_challenge: digest }]]);
  });
  const none = memory();
  await withFetch(() => json({ authorization_url: "javascript:alert(1)", state: "st" }), () => assert.rejects(beginWebSignIn("https://a.test", none)));
  assert.equal(none.m.size, 0, "a non-https address is never followed");
});

test("the provider's answer is used once, only in the tab that asked, and leaves the address bar", async () => {
  const { takeWebSignIn, WEB_SIGNIN_KEY } = await load();
  const start = () => { const s = memory(); s.setItem(WEB_SIGNIN_KEY, JSON.stringify({ state: "st", verifier: "v", redirect: "https://a.test/app/" })); return s; };
  const urls = [], hist = { replaceState: (_a, _b, u) => urls.push(u) };
  assert.equal(takeWebSignIn({ search: "" }, start(), hist), null);
  assert.equal(takeWebSignIn({ search: "?state=st" }, start(), hist), null);
  assert.deepEqual(urls, []);
  const s = start();
  assert.deepEqual(takeWebSignIn({ search: "?code=c&state=st" }, s, hist), { code: "c", state: "st", code_verifier: "v", redirect_uri: "https://a.test/app/" });
  assert.deepEqual(urls, ["/app/"]);
  assert.equal(s.m.size, 0);
  assert.deepEqual(takeWebSignIn({ search: "?code=c&state=st" }, s, hist), { error: "unknown_state" }, "a replay");
  assert.deepEqual(takeWebSignIn({ search: "?code=c&state=other" }, start(), hist), { error: "unknown_state" }, "someone else's link");
  assert.deepEqual(takeWebSignIn({ search: "?error=access_denied&state=st" }, start(), hist), { error: "access_denied" });
});
