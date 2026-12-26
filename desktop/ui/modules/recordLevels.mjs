// @ts-check
// A person's memory lists show their own records next to the ones everyone in the project shares and the ones only one
// of their agents uses (state.around, the server's levels option). A record names the level it is kept at in its scope,
// and every request about it has to name that level again. The request layer (appApi.mjs) does that by the record's id,
// so the screens go on asking with the app's own scope.

const BY_ID = /^\/v1\/(?:memories|memory_candidates|memory_relations|sources)\/([^/?]+)/;
const same = (a, b, keys) => keys.every((k) => (a?.[k] || "") === (b?.[k] || ""));
const SPACE = ["workspace_id", "project_id"], LEVEL = ["user_id", "agent_id"];

/** The scope a record is kept in, in the shape of the app's own; the app's own also for a record of another space or without a scope. */
export const recordScope = (own, record) => !record?.scope || !same(record.scope, own, SPACE) || same(record.scope, own, LEVEL) ? own
  : { ...own, user_id: record.scope.user_id || "", agent_id: record.scope.agent_id || "" };

/** "shared": the level everyone in the project uses; "agent": one of this person's agents; "": the app's own. */
export function recordLevel(own, record) {
  const at = recordScope(own, record);
  return at === own ? "" : at.agent_id ? "agent" : "shared";
}

/** The records of each level apart, for the routes that take one scope and several records. */
export function byLevel(own, records) {
  const groups = new Map();
  for (const record of records) {
    const scope = recordScope(own, record), key = JSON.stringify(scope);
    if (!groups.has(key)) groups.set(key, { scope, records: [] });
    groups.get(key).records.push(record);
  }
  return [...groups.values()];
}

/**
 * @param {any} state the app state; the ids are forgotten when its server or scope changes. A reload keeps them: until its
 * answers are there, a record of the last load can still be on screen.
 */
export function createRecordLevels(state) {
  let owner = "";
  const found = new Map(); // id -> the scope of a record kept at another level than the app's own
  const put = (id, scope) => {
    if (typeof id !== "string" || !id) return;
    if (scope === state.scope) found.delete(id); else found.set(id, scope);
  };
  // Whatever a record of another level points at (its sources, relation, versions) is kept at that level too.
  function putAll(value, at) {
    if (!value || typeof value !== "object") return;
    if (value.scope) at = recordScope(state.scope, value);
    if (!Array.isArray(value)) { put(value.id, at); put(value.source_id, at); }
    for (const inner of Object.values(value)) putAll(inner, at);
  }
  return {
    /** The scope to ask in for the record the path names, or null when that is the app's own. */
    at(path) {
      const now = JSON.stringify([state.server, state.scope]);
      if (now !== owner) { owner = now; found.clear(); }
      const id = BY_ID.exec(path)?.[1];
      return id && found.get(decodeURIComponent(id)) || null;
    },
    /** The same request asked in scope at. @returns {[string, any]} */
    ask(path, options, at) {
      const [route, search] = path.split("?");
      if (search) {
        const params = new URLSearchParams(search);
        if (same(Object.fromEntries(params), state.scope, SPACE)) for (const k of LEVEL) { if (at[k]) params.set(k, at[k]); else params.delete(k); }
        path = `${route}?${params}`;
      }
      const body = typeof options.body === "string" ? JSON.parse(options.body) : null;
      return [path, body?.scope && same(body.scope, state.scope, [...SPACE, ...LEVEL]) ? { ...options, body: JSON.stringify({ ...body, scope: at }) } : options];
    },
    /** Remembers the levels an answer names; at: the scope it was asked in, when not the app's own. */
    learn(body, at) {
      if (at) { putAll(body, at); return; }
      for (const row of [body, ...(Array.isArray(body?.items) ? body.items : [])]) {
        if (!row?.scope || !same(row.scope, state.scope, SPACE)) continue;
        const scope = recordScope(state.scope, row);
        put(row.id, scope); put(row.conflict_id, scope);
        for (const s of Array.isArray(row.sources) ? row.sources : []) put(s?.source_id, scope);
      }
    }
  };
}
