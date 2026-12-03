const test = require("node:test");
const assert = require("node:assert/strict");

test("isolates the same scope across credentials, principals, grants, and servers", async () => {
  const { createSkillPreferenceStore } = await import("./modules/skillPreferenceStore.mjs");
  const scope = { workspace_id: "ws", project_id: "demo", user_id: "user", agent_id: "" };
  const state = { server: "https://example.invalid", token: "synthetic-credential", scope, caps: { role: "human", principal_id: "qa-user", scope, actions: { read_memories: true } } };
  const db = new Map();
  const prefs = createSkillPreferenceStore(state, {getItem: k => db.get(k) ?? null, setItem: (k,v) => db.set(k,v)});
  const key = "arkism.skillSuggest", original = structuredClone(state);
  await prefs.bind(state.caps);
  const first = prefs.current();
  first.write(key, "private fixture");
  assert.ok([...db.keys()].every(k => /^arkism\.skillSuggest\.v2\.[0-9a-f]{64}$/.test(k)));
  assert.throws(() => first.read("arkism.token"));
  for (const change of [
    () => { state.server += "/different"; },
    () => { state.token = "another-credential"; },
    () => { state.caps.principal_id = "other"; },
    () => { state.caps.actions.review_list = true; },
    () => { state.scope.project_id = state.caps.scope.project_id = "other"; }
  ]) {
    Object.assign(state, structuredClone(original));
    change();
    assert.equal(prefs.current(), null);
    await prefs.bind(state.caps);
    assert.equal(prefs.current().read(key), null);
    assert.throws(() => first.write(key, "stale"));
    Object.assign(state, structuredClone(original));
    await prefs.bind(state.caps);
    assert.equal(prefs.current().read(key), "private fixture");
  }
  state.caps.scope = {...state.scope, project_id: "bad-scope"};
  await prefs.bind(state.caps);
  assert.equal(prefs.current(), null);
  assert.ok(first.signal.aborted);
});

test("a browser without Web Crypto uses a session-only store", async t => {
  t.mock.getter(globalThis, "crypto", () => undefined);
  const { createSkillPreferenceStore } = await import("./modules/skillPreferenceStore.mjs");
  const scope = {workspace_id:"ws", project_id:"p"};
  const state = {server:"http://example.invalid", token:"synthetic", scope, caps:{scope, role:"human", principal_id:"fixture", actions:{read_memories:true}}};
  const blocked = () => assert.fail("unscoped persistent storage");
  const prefs = createSkillPreferenceStore(state, {getItem:blocked, setItem:blocked});
  await prefs.bind(state.caps);
  const earlier = prefs.current();
  earlier.write("arkism.skillSuggest", "fixture");
  assert.equal(earlier.read("arkism.skillSuggest"), "fixture");
  prefs.reset();
  await prefs.bind(state.caps);
  assert.equal(prefs.current().read("arkism.skillSuggest"), null);
  assert.throws(() => earlier.read("arkism.skillSuggest"), /changed_identity/);
});

test("SSH reconnects reuse the same destination but never a different host or port", async () => {
  const { createSkillPreferenceStore } = await import("./modules/skillPreferenceStore.mjs");
  const scope = {workspace_id:"w", project_id:"p"};
  const state = {mode:"remote", defaults:{ssh_host:"qa@example.invalid", ssh_port:2222}, server:"http://127.0.0.1:32000", token:"qa", scope, caps:{scope, role:"human", principal_id:"fixture", actions:{read_memories:true}}};
  const db = new Map(), prefs = createSkillPreferenceStore(state, {getItem:k=>db.get(k) ?? null,setItem:(k,v)=>db.set(k,v)});
  await prefs.bind(state.caps);
  const earlier = prefs.current(), key = "arkism.similarDismissed";
  earlier.write(key,"synthetic-pair");
  state.server = "http://127.0.0.1:49000";
  assert.equal(prefs.current(),null);
  await prefs.bind(state.caps);
  assert.equal(prefs.current().read(key),"synthetic-pair");
  state.defaults.ssh_port = 2223;
  await prefs.bind(state.caps);
  assert.equal(prefs.current().read(key),null);
  state.defaults.ssh_port = 2222;
  state.defaults.ssh_host = "qa@other.invalid";
  await prefs.bind(state.caps);
  assert.equal(prefs.current().read(key),null);
});

test("blocked storage and exhausted quota keep changes in the authenticated session", async () => {
  const { createSkillPreferenceStore } = await import("./modules/skillPreferenceStore.mjs");
  const scope = {workspace_id:"ws", project_id:"qa"}, state = {server:"https://example.invalid", token:"fixture", scope, caps:{scope, role:"human", principal_id:"qa", actions:{read_memories:true}}};
  let blocked = false, full = false;
  const db = new Map();
  const prefs = createSkillPreferenceStore(state, {
    getItem(k) { if (blocked) throw new DOMException("blocked", "SecurityError"); return db.get(k) ?? null; },
    setItem(k,v) { if (blocked || full) throw new DOMException("storage unavailable", full ? "QuotaExceededError" : "SecurityError"); db.set(k,v); }
  });
  const draft = "arkism.skillSuggest", dismiss = "arkism.similarDismissed";
  await prefs.bind(state.caps);
  const a = prefs.current();
  a.write(draft, "saved draft");
  blocked = true;
  assert.equal(a.read(draft), "saved draft");
  a.write(dismiss, "hidden in A");
  blocked = false; full = true;
  a.write(draft, "edited in A");
  assert.equal(a.read(draft), "edited in A");
  assert.equal(a.read(dismiss), "hidden in A");
  assert.equal(a.sessionOnly, true);
  full = false;
  a.write(dismiss, "saved pair");
  a.write(draft, "edited in A");
  assert.equal(a.sessionOnly, false);
  await prefs.bind(state.caps);
  assert.equal(prefs.current().read(draft), "edited in A");
  assert.throws(() => a.write(draft, "stale"), /changed_identity/);
  blocked = true; state.token = "second";
  await prefs.bind(state.caps);
  assert.equal(prefs.current().read(draft), null);
  assert.equal(prefs.current().read(dismiss), null);
});
