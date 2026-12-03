// Owns transport and API errors. Dependencies are explicit live ports, never a global scope.

// A failed load in words, never the raw code: the server was not reached, or it answered
// with an error or a shape this app cannot read (HTTP errors carry status; *_invalid is a bad shape).
export function loadFailure(error) {
  const code = String(error?.code || error?.message || ""), status = Number(error?.status) || 0;
  if (code.endsWith("_invalid")) return { code, reached: true, title: "서버 답을 읽지 못했어요", text: "서버가 이 앱이 읽을 수 없는 형식으로 답했어요. 앱과 서버의 Arkism 버전을 맞춰 주세요." };
  if (status === 401 || status === 403 || code === "access_denied") return { code, reached: true, title: "서버가 접속을 거절했어요", text: "접속 토큰이나 이 계정의 권한을 확인해 주세요." };
  if (status >= 500) return { code, reached: true, title: "서버에 문제가 생겼어요", text: "서버가 요청을 처리하지 못했어요. 잠시 뒤 다시 시도해 주세요." };
  if (status) return { code, reached: true, title: "서버가 요청을 받지 않았어요", text: "앱과 서버의 Arkism 버전이 맞지 않을 수 있어요. 둘 다 업데이트해 주세요." };
  return { code, reached: false, title: "서버 연결이 끊겼어요", text: "" };
}

export function createAppApi(deps) {

  const query = (extra = {}) => new URLSearchParams(Object.fromEntries(Object.entries({ ...deps.state.scope, ...extra }).filter(([, v]) => v !== ""))).toString();

  // In the desktop app the Rust side makes the call (no CORS, token stays local);
  // a plain browser (development) talks to the server directly.
  /** @returns {Promise<object>} Failed requests retain HTTP status and machine code. */
  const identity = () => JSON.stringify([deps.state.server, deps.state.token, deps.state.scope, deps.state.connection?.generation]);
  async function request(path, options = {}) {
    const session = identity();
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
      const res = await fetch(deps.trimSlash(deps.state.server) + path, { ...options, headers: { Authorization: `Bearer ${deps.state.token}`, "Content-Type": "application/json", ...(deps.lang?.() ? { "Accept-Language": deps.lang() } : {}) } });
      status = res.status;
      if (options.binary && res.ok) bytes = new Uint8Array(await res.arrayBuffer()); else text = await res.text();
    }
    if (session !== identity()) {
      const error = new Error("api_context_changed");
      error.status = 0; error.code = "api_context_changed";
      throw error;
    }
    const body = ((options.raw || bytes) && status >= 200 && status < 300 ? null : deps.readJSON(text)) || {};
    if (status < 200 || status >= 300) {
      const error = new Error(body.code || `HTTP ${status}`);
      error.status = status; error.code = body.code || "http_error";
      if (error.code === "zip_repair_non_text" && typeof body.entry === "string") error.entry = body.entry;
      throw error;
    }
    if (bytes) return bytes; // binary: a file (a kept original, the wiki archive) as bytes
    if (status === 202 && body.kind === "deferred_call" && body.location) return later(body.location);
    return options.raw ? text : body; // raw: a file body (NDJSON download) the caller saves as is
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
    get query() { return query; },
    get request() { return request; }
  };
}
