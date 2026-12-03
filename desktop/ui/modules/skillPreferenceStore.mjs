// Bind browser-only skill suggestions to the authenticated connection. Raw
// tokens, private examples and drafts never appear in the storage key.
const fields = ["workspace_id", "project_id", "user_id", "agent_id"];
const scopeParts = scope => fields.map(k => scope?.[k] || "");
const keys = new Set(["arkism.skillSuggest", "arkism.similarDismissed"]);

function authority(state, caps) {
  if (!state.token || !state.server || caps?.role !== "human" || !caps.principal_id || !caps.scope ||
      !caps.actions || !fields.every(k => (caps.scope[k] || "") === (state.scope?.[k] || ""))) return "";
  const grants = Object.keys(caps.actions).filter(k => caps.actions[k] === true).sort();
  // The desktop allocates a fresh loopback port when reconnecting. SSH's
  // verified destination and the built-in store's own credential are stable.
  const backend = state.mode === "remote" && state.defaults.ssh_host ? ["ssh", state.defaults.ssh_host, state.defaults.ssh_port || 22] :
    state.mode === "local" ? ["built-in"] : ["url", state.server];
  return JSON.stringify([backend, state.token, caps.principal_id, grants, ...scopeParts(state.scope)]);
}

export function createSkillPreferenceStore(state, storage) {
  let active = null, ownerKey = "", endpoint = "", abort, binding = 0;
  const reset = () => { binding++; active = null; ownerKey = ""; abort?.abort(); };
  const current = () => active && endpoint === state.server && authority(state, state.caps) === ownerKey ? active : null;
  async function bind(caps) {
    reset();
    const ticket = binding, server = state.server, owner = authority(state, caps);
    if (!owner) return;
    // Plain HTTP may lack SubtleCrypto. Keep suggestions usable in this
    // session without writing the credential or a weak fingerprint to disk.
    const bytes = await globalThis.crypto?.subtle?.digest("SHA-256", new TextEncoder().encode(owner));
    if (ticket !== binding || server !== state.server || owner !== authority(state, state.caps)) return;
    const digest = bytes && Array.from(new Uint8Array(bytes), b => b.toString(16).padStart(2, "0")).join("");
    const temporary = new Map();
    const key = name => {
      if (!keys.has(name) || current() !== store) throw new Error("changed_identity");
      return digest ? name + ".v2." + digest : name;
    };
    abort = new AbortController();
    const store = {
      signal: abort.signal,
      read: name => digest ? storage.getItem(key(name)) : temporary.get(key(name)) ?? null,
      write: (name, value) => digest ? storage.setItem(key(name), value) : temporary.set(key(name), value)
    };
    endpoint = server;
    ownerKey = owner;
    active = store;
  }
  return { bind, current, reset, matches: caps => !!current() && authority(state, caps) === ownerKey };
}
