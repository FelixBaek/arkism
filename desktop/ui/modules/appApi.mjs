// Owns transport and API errors. Dependencies are explicit live ports, never a global scope.
import "../failure.js"; // the words of a failed request, shared with the classic screens
import { createRecordLevels } from "./recordLevels.mjs";

export const loadFailure = globalThis.ArkismFailure.load;

// No answer came: the server is stopped, the network is down, or the proxy in front of it answers in its place.
// The message is words, because many screens print it. A refusal of the desktop shell itself keeps its own code.
function noAnswer(error) {
  const text = String(error?.message || error);
  if (error?.name === "AbortError" || /^(?!server_unreachable)[a-z]+(?:_[a-z0-9]+)+(?::|$)/.test(text)) return error instanceof Error ? error : new Error(text);
  const code = /(?:timed? ?out)|(?:HTTP (?:504|524)$)/i.test(text) ? "server_timeout" : "server_unreachable";
  return Object.assign(new Error(globalThis.ArkismFailure.words(code)), { status: 0, code, cause: error });
}

export function createAppApi(deps) {
  const levels = createRecordLevels(deps.state);

  const query = (extra = {}) => new URLSearchParams(Object.fromEntries(Object.entries({ ...deps.state.scope, ...extra }).filter(([, v]) => v !== ""))).toString();

  // In the desktop app the Rust side makes the call (no CORS, token stays local);
  // a plain browser (development) talks to the server directly.
  /** @returns {Promise<object>} Failed requests retain HTTP status and machine code. */
  const identity = () => JSON.stringify([deps.state.server, deps.state.token, deps.state.scope, deps.state.connection?.generation]);
  async function send(path, options) {
    let status, text = "", bytes = null;
    if (options.form) {
      // form: a multipart upload (POST /v1/files/memories/batch, the only route the app passes it to) goes as bytes, not base64 JSON
      const res = new Response(options.form), type = res.headers.get("content-type"), data = new Uint8Array(await res.arrayBuffer());
      const r = deps.tauri
        ? await deps.tauri.invoke("api_upload", data, { headers: { "x-arkism-base": deps.trimSlash(deps.state.server), "x-arkism-token": deps.state.token, "x-arkism-content-type": type } }).catch((e) => { throw new Error(String(e)); })
        : await fetch(deps.trimSlash(deps.state.server) + path, { method: "POST", body: data, headers: { Authorization: `Bearer ${deps.state.token}`, "Content-Type": type } }).then(async (x) => ({ status: x.status, body: await x.text() }));
      status = r.status; text = r.body;
    } else if (deps.tauri) {
      const r = await deps.tauri.invoke("api", { base: deps.trimSlash(deps.state.server), token: deps.state.token, method: options.method || "GET", path, body: options.body ?? null, lang: deps.lang?.() || null, ...(options.binary ? { binary: true } : {}) })
        .catch((e) => { throw new Error(String(e)); });
      status = r.status; text = r.body;
      if (options.binary && status >= 200 && status < 300) bytes = Uint8Array.from(atob(text), (c) => c.charCodeAt(0)); // the app sends a file base64
    } else {
      const res = await fetch(deps.trimSlash(deps.state.server) + path, { ...options, headers: { Authorization: `Bearer ${deps.state.token}`, "Content-Type": options.type || "application/json", ...(deps.lang?.() ? { "Accept-Language": deps.lang() } : {}) } });
      status = res.status;
      if (options.binary && res.ok) bytes = new Uint8Array(await res.arrayBuffer()); else text = await res.text();
    }
    return { status, text, bytes };
  }
  async function request(path, options = {}) {
    const session = identity(), at = levels.at(path); // a record of another level is asked for where it is kept
    if (at) [path, options] = levels.ask(path, options, at);
    // heard: the app's watch over the server (serverWatch.mjs) learns from every call whether it answers
    const missed = (cause) => { const e = noAnswer(cause); if (e.cause) deps.heard?.(false); return e; };
    // Another server, account or space was opened meanwhile: neither an answer nor a failure of the earlier one is for it.
    const same = () => { if (session !== identity()) throw Object.assign(new Error("api_context_changed"), { status: 0, code: "api_context_changed" }); };
    const { status, text, bytes } = await send(path, options).catch((e) => { same(); throw missed(e); });
    same();
    const answer = (options.raw || bytes) && status >= 200 && status < 300 ? {} : deps.readJSON(text), body = answer || {};
    if (status > 501 && !answer) throw missed(new Error(`HTTP ${status}`)); // Arkism refuses in JSON; a page of text comes from the proxy in front of it
    deps.heard?.(true, status);
    if (status < 200 || status >= 300) {
      const error = new Error(body.code || `HTTP ${status}`);
      error.status = status; error.code = body.code || "http_error";
      if (typeof body.detail === "string") error.detail = body.detail; // "field: reason" of a refused value, in English: to branch on, not to show
      if (error.code === "zip_repair_non_text" && typeof body.entry === "string") error.entry = body.entry;
      throw error;
    }
    if (bytes) return bytes; // binary: a file (a kept original, the wiki archive) as bytes
    if (status === 202 && body.kind === "deferred_call" && body.location) return later(body.location);
    levels.learn(body, at);
    return options.raw ? text : body; // raw: a file body (NDJSON download) the caller saves as is
  }

  // The same request, tied to the server, account and space of now: for what is sent a little later, when another may be open.
  function pinned() {
    const state = { ...deps.state, connection: { ...deps.state.connection } }, open = () => deps.state.server === state.server && deps.state.token === state.token;
    return createAppApi({ ...deps, state, heard: (...a) => { if (open()) deps.heard?.(...a); } }).request;
  }

  // A model-backed call that outlived its request answers 202 with an operation to read: wait for it
  // here, so callers get the same result or the same coded error as a call that answered in time.
  async function later(location) {
    const wait = deps.wait || ((ms) => new Promise((done) => setTimeout(done, ms)));
    for (;;) {
      await wait(2000);
      const op = await request(location);
      if (op.status === "running") continue;
      if (op.status === "done") return op.result ?? {};
      const error = new Error(op.error || "dependency_unavailable");
      error.status = 500; error.code = op.error || "dependency_unavailable";
      throw error;
    }
  }

  return {
    get pinned() { return pinned; },
    get query() { return query; },
    get request() { return request; }
  };
}
