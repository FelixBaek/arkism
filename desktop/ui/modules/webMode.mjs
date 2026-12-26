// @ts-check
// Web mode: memoryd serves these screens under /app/ to a plain browser on the private network.
// The API is the same origin; the access token lives in sessionStorage only (gone when the tab closes)
// and is sent as a Bearer header, so there is no cookie and no CSRF surface.
export const WEB_PATH = "/app/";
export const WEB_TOKEN_KEY = "arkism.webToken";
export const WEB_ACCOUNT_KEY = "arkism.webAccount";

/** @param {{ pathname?: string } | undefined} loc @param {unknown} tauri */
export const isWebMode = (loc, tauri) => !tauri && String(loc?.pathname || "").startsWith(WEB_PATH);

/** Trimmed token, or "" when it holds whitespace or control characters (a bad paste, never a header). */
export function cleanToken(value) {
  const token = String(value ?? "").trim();
  return token && token.length <= 4096 && !/[\s\p{Cc}]/u.test(token) ? token : "";
}

/** @param {Storage | undefined} storage */
export function readWebToken(storage) {
  try { return cleanToken(storage?.getItem(WEB_TOKEN_KEY)); } catch { return ""; }
}

/** Saves a token (or removes it on "") and the account the server named for it, if it did. Storage that refuses writes asks again next time.
 * @param {Storage | undefined} storage */
export function saveWebToken(storage, token, account = "") {
  try {
    token ? storage?.setItem(WEB_TOKEN_KEY, token) : storage?.removeItem(WEB_TOKEN_KEY);
    token && account ? storage?.setItem(WEB_ACCOUNT_KEY, account) : storage?.removeItem(WEB_ACCOUNT_KEY);
  } catch { /* private window: not kept */ }
}

/** @param {Storage | undefined} storage */
export function readWebAccount(storage) {
  try { return storage?.getItem(WEB_ACCOUNT_KEY) || ""; } catch { return ""; }
}

// Person sign-in in the browser: the authorization code flow with PKCE against /v1/auth/oidc. The verifier and
// state wait in sessionStorage while the tab is at the provider, and are used once.
export const WEB_SIGNIN_KEY = "arkism.webSignIn";
const GOOGLE_ISSUER = "https://accounts.google.com";
const base64url = (bytes) => btoa(String.fromCharCode(...bytes)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");

/** The server's sign-in provider, or null when it is off, unreachable, or this page is not a secure context. */
export async function webSignInProvider(origin) {
  if (!globalThis.crypto?.subtle) return null; // plain http on a network address: no PKCE digest, and providers refuse it
  try {
    const res = await fetch(origin + "/v1/auth/oidc");
    if (!res.ok) return null;
    const out = await res.json();
    return out?.client_id ? { google: out.issuer === GOOGLE_ISSUER } : null;
  } catch { return null; }
}

/** Starts a sign-in and returns the https address to send this tab to. @param {Storage} storage */
export async function beginWebSignIn(origin, storage) {
  const verifier = base64url(crypto.getRandomValues(new Uint8Array(32)));
  const challenge = base64url(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(verifier))));
  const redirect = origin + WEB_PATH;
  const out = await postJSON(origin + "/v1/auth/oidc/start", { redirect_uri: redirect, code_challenge: challenge });
  if (new URL(out.authorization_url).protocol !== "https:") throw new Error("authorization_url");
  storage.setItem(WEB_SIGNIN_KEY, JSON.stringify({ state: out.state, verifier, redirect }));
  return out.authorization_url;
}

/**
 * The provider's answer in this page's address, or null when there is none. The address is cleaned and the pending
 * sign-in forgotten at once, so a reload or a shared link never replays the code.
 * @param {Location} loc @param {Storage} storage @param {History} hist
 */
export function takeWebSignIn(loc, storage, hist) {
  const q = new URLSearchParams(loc?.search || "");
  if (!q.has("state") || !(q.has("code") || q.has("error"))) return null;
  hist?.replaceState(null, "", WEB_PATH);
  let pending = null;
  try { pending = JSON.parse(storage.getItem(WEB_SIGNIN_KEY) || "null"); storage.removeItem(WEB_SIGNIN_KEY); } catch { /* treated as unknown */ }
  if (!pending?.verifier || pending.state !== q.get("state")) return { error: "unknown_state" }; // not started in this tab
  if (q.has("error")) return { error: q.get("error") };
  return { code: q.get("code"), state: pending.state, code_verifier: pending.verifier, redirect_uri: pending.redirect };
}

/** Trades the provider's code for {token, email, role, principal_id, workspace_id, project_id}. */
export const finishWebSignIn = (origin, answer) => postJSON(origin + "/v1/auth/oidc", answer);

async function postJSON(url, body) {
  const res = await fetch(url, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
  if (!res.ok) throw Object.assign(new Error("sign_in_failed"), { status: res.status });
  return res.json();
}
