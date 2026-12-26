// Boots the /app/ login screen on the page load that carries a provider's sign-in answer (web-signin*.test.js).
"use strict";
const { boot, startPreview } = require("./app-harness.js");

const realFetch = globalThis.fetch;
const json = (body, status = 200) => Promise.resolve(new Response(JSON.stringify(body), { status }));

/** @param {number} finish the status of POST /v1/auth/oidc
 *  @param {object} [answer] more fields of its answer
 *  @param {string} [refusedUser] a user scope the account may not open */
module.exports = async function bootSignIn(finish, answer = {}, refusedUser = "") {
  const out = { posted: [], went: [], startStatus: 200, app: null, pages: null, preview: await startPreview() };
  const origin = out.preview.origin;
  out.app = await boot({
    preview: out.preview,
    stored: { "arkism.mode": null },
    beforeEntry: (env) => {
      delete env.window.__TAURI__;
      const u = new URL(origin + "/app/?code=c1&state=st");
      Object.assign(env.window.location, { href: u.href, origin: u.origin, host: u.host, hostname: u.hostname, pathname: u.pathname, search: u.search, assign: (to) => out.went.push(to) });
      env.window.sessionStorage.setItem("arkism.webSignIn", JSON.stringify({ state: "st", verifier: "v".repeat(43), redirect: origin + "/app/" }));
      env.window.fetch = (url, init) => {
        const { pathname: path, searchParams } = new URL(url, origin);
        if (refusedUser && searchParams.get("user_id") === refusedUser) return json({ code: "access_denied" }, 403);
        if (!path.startsWith("/v1/auth/oidc")) return realFetch(url, init);
        if (!init?.method) return json({ client_id: "c", issuer: "https://accounts.google.com" });
        out.posted.push([path, JSON.parse(init.body)]);
        if (path.endsWith("/start")) return json(out.startStatus === 200 ? { authorization_url: "https://accounts.google.com/auth?s=2", state: "s2" } : {}, out.startStatus);
        return json(finish === 200 ? { token: "role-token", email: "me@example.com", role: "owner", workspace_id: "ws", project_id: "pr", ...answer } : { code: "denied" }, finish);
      };
      let fn;
      Object.defineProperty(env.window, "ArkismPages", { configurable: true, get: () => fn, set: (f) => { fn = (d) => { out.pages = d; return f(d); }; } });
    }
  });
  await out.app.settle(300);
  out.until = async (done) => { for (let i = 0; i < 300 && !done(); i++) await out.app.settle(20); };
  out.stop = () => { out.app.stop(); out.preview.stop(); };
  return out;
};
