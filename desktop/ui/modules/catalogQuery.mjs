// @ts-check
// Server-wide management filtering and ordering. The client retains only opened
// result pages; query/scope changes discard late replies and old cursors.
import { endOfDay, validPage } from "./memoryTimeline.mjs";
export { endOfDay };
const paths = { memories: "/v1/memories/query", candidates: "/v1/memory_candidates/query", conflicted: "/v1/memory_candidates/query", skills: "/v1/skills/query", skillTrash: "/v1/skills/query" };
export function createCatalogQuery({ state, request, createPager, preferences, render }) {
  const entries = new Map(); let picked = null;
  const identity = () => JSON.stringify([state.server, state.scope, state.connection.generation]);
  function spec(name) {
    const base = { scope: state.scope, q: state.query || "" };
    if (["skills", "skillTrash"].includes(name)) return { ...base, state: name === "skillTrash" ? "trash" : state.skillTab, sort: state.skillSort, direction: state.skillDir || 0, model: state.skillModel, category: state.skillCat, categories: preferences().categories.map(({ id, rules }) => ({ id, rules })), agents: preferences().agents };
    // 시점: which memories were true on that day, as recorded when it was picked (POST /v1/memories/at)
    if (name === "memories" && state.memTab === "active" && state.validAt) return { scope: state.scope, q: base.q, kind: state.kind === "all" ? "" : state.kind, as_of: state.validAsOf, valid_at: endOfDay(state.validAt) };
    // 타임라인 asks newest first whatever the list sort, so each next page is older (더 이전 불러오기 at its bottom end)
    const tags = name === "memories" && state.memTab === "active" && state.tagsAll?.length ? { tags_all: state.tagsAll } : {};
    // 출처 goes only when picked: a server without saved_from refuses the field, and offers no choice to pick.
    const from = name === "memories" && state.savedFrom ? { saved_from: state.savedFrom } : {};
    return { ...base, ...tags, ...from, state: name === "candidates" ? "candidate" : name === "conflicted" ? "conflicted" : ["idle", "provenance", "removed", "archived"].includes(state.memTab) ? state.memTab : "active", kind: state.kind === "all" ? "" : state.kind, repository: state.repo || "", sort: name === "candidates" ? "risk" : name === "conflicted" || ["removed", "archived"].includes(state.memTab) ? "recent" : state.memView === "timeline" && state.memTab === "active" ? "recent" : state.sort, kept_ids: preferences().kept, collect_unused: preferences().collectUnused };
  }
  const key = name => JSON.stringify({ identity: identity(), body: spec(name) });
  function entry(name) {
    if (!entries.has(name)) {
      const value = {};
      value.pager = createPager(async (serialized, page) => {
        const { body } = JSON.parse(serialized);
        if (body.valid_at) return validPage(await request("/v1/memories/at", { method: "POST", body: JSON.stringify({ ...body, limit: page.limit, ...(page.cursor ? { cursor: page.cursor } : {}) }) }));
        const result = await request(paths[name], { method: "POST", body: JSON.stringify({ ...body, limit: page.limit, ...(page.cursor ? { cursor: page.cursor } : {}) }) });
        if (!Number.isSafeInteger(result?.total) || result.total < 0 || !result.facets || typeof result.next_cursor !== "string") throw Error("catalog_page_invalid");
        const pageResult = { ...result, metadata: { total: result.total, facets: result.facets } };
        return name === "skillTrash" ? { ...pageResult, items: result.items.map(row => ({ ...row, status: "deprecated" })) } : pageResult;
      });
      entries.set(name, value);
    }
    return entries.get(name);
  }
  function snapshot(name) {
    const value = entry(name), serialized = key(name), snap = value.pager.snapshot();
    const current = snap.key === serialized ? { ...snap, total: snap.metadata?.total ?? null, facets: snap.metadata?.facets || {} } : { key: serialized, items: [], cursor: "", ready: false, loading: false, error: "", total: null, facets: {} };
    if (current.ready) value.last = { identity: identity(), shown: current };
    // While a changed skill filter loads, keep the last result of the same connection on screen (stale) instead of an empty list.
    // Memory views render items without checking stale, and one entry serves the active/idle/provenance tabs, so they never reuse it.
    else if (["skills", "skillTrash"].includes(name) && !current.error && value.last?.identity === identity()) return { ...current, items: value.last.shown.items, total: value.last.shown.total, facets: value.last.shown.facets, stale: true };
    return current;
  }
  const currentName = () => state.view === "skills" ? state.skillTab === "trash" ? "skillTrash" : "skills" : ({ candidate: "candidates", conflicted: "conflicted" }[state.memTab] || "memories");
  const visible = () => state.view === "skills" && !state.skillPage || state.view === "memories" && ["active", "idle", "provenance", "removed", "archived", "candidate", "conflicted"].includes(state.memTab);
  async function read(name, refresh = false) {
    const value = entry(name), serialized = key(name);
    try { await (refresh ? value.pager.refresh(serialized) : snapshot(name).error ? value.pager.retry(serialized) : value.pager.load(serialized)); }
    catch (error) {
      // A changed snapshot invalidates an offset. Re-read the opened window
      // atomically, rather than repeatedly retrying the old offset forever.
      if (error.message === "revision_conflict") await value.pager.refresh(serialized);
      else throw error;
    }
    snapshot(name); // remembers this page as the last shown result, even before a render reads it
    if (key(name) === serialized && visible() && currentName() === name) { if (name === "skills" || name === "skillTrash") state.versionsDone = false; render(false); }
  }
  let pendingSearch = null;
  function clearSearchDelay() {
    if (pendingSearch) clearTimeout(pendingSearch.timer);
    pendingSearch = null;
  }
  function deferSkillSearch() {
    clearSearchDelay();
    if (!state.query || state.view !== "skills" || state.skillPage) return;
    const name = currentName(), serialized = key(name);
    const timer = setTimeout(() => {
      pendingSearch = null;
      if (visible() && currentName() === name && key(name) === serialized) ensure(name);
    }, 250);
    pendingSearch = { name, serialized, timer };
  }
  function ensure(name = currentName()) {
    if (pendingSearch?.name === name && pendingSearch.serialized === key(name)) return;
    if (snapshot(name).ready || snapshot(name).loading || snapshot(name).error) return;
    const serialized = key(name);
    void read(name).catch(() => { if (key(name) === serialized && visible()) render(false); });
  }
  function record(id) {
    const pinned = picked?.identity === identity() && picked.id === id ? picked.record : null;
    for (const [name, value] of [...entries].sort(([a],[b]) => Number(b === currentName()) - Number(a === currentName()))) {
      const snap = value.pager.snapshot();
      if (!snap.key || JSON.parse(snap.key).identity !== identity()) continue;
      const item = snap.items.find(row => (["skills", "skillTrash"].includes(name) ? `skill:${row.id}` : row.id) === id);
      if (item) return (pinned?.revision ?? 0) > (item.revision ?? 0) ? pinned : item; // a record pinned after an edit is newer than the page
    }
    return pinned;
  }
  return { snapshot, ensure, deferSkillSearch, record, currentName, visible,
    more: name => read(name),
    refreshVisible: () => visible() ? read(currentName(), true) : Promise.resolve(),
    pin(id, item = record(id)) { if (item) picked = { id, record: item, identity: identity() }; }, // item: a record opened from elsewhere, maybe past the loaded pages
    reset() { clearSearchDelay(); for (const value of entries.values()) value.pager.reset(); entries.clear(); picked = null; }
  };
}
