// @ts-check
// 쓰는 범위 · 태그 on the memory detail: a person changes where an active memory is recalled
// (POST /v1/memories/{id}/reach) and its labels (POST /v1/memories/{id}/tags). Both are human-only
// edits of a live memory (http_route_policies.go, transition:memories); the capability probe calls it supersede.
// The server keeps the text and approval as they are and refuses a memory with a correction waiting.

// recalltext.systemTagPrefixes: what the server writes itself; a person can neither add nor remove these.
const SYSTEM = ["session:", "event_id:", "event:", "trace:", "basis:", "sys:"];
const TAG_MAX = 32, TAG_BYTES = 128, PROJECT_BYTES = 256;
const bytes = (s) => new TextEncoder().encode(s).length;
const system = (t) => SYSTEM.some((p) => t.startsWith(p));

export const REACH = [["personal", "개인"], ["general", "범용"], ["project", "이 프로젝트만"]];

/** The reach a memory recalls with: stored, or the default before reach existed (memoryReach in memory_reach.go). */
export const currentReach = (m) => m?.reach || (m?.kind === "user" ? "personal" : "general");

/** Tags a person may remove: everything but system tags and the plain capture marker. */
export const editableTags = (m) => (Array.isArray(m?.tags) ? m.tags : []).filter((t) => typeof t === "string" && t && t !== "capture" && !system(t));

/** One typed tag checked as the server will (validTagInput): {tag} or {error}. A tag may be several words. */
export function tagToAdd(m, typed) {
  const tag = String(typed ?? "").trim().replace(/\s+/gu, " "), tags = Array.isArray(m?.tags) ? m.tags : [];
  if (!tag) return { error: "empty" };
  if (/[,\p{Cc}]/u.test(tag) || bytes(tag) > TAG_BYTES || system(tag)) return { error: "invalid" };
  if (tags.includes(tag)) return { error: "exists" };
  if (tags.length >= TAG_MAX) return { error: "full" };
  return { tag };
}

/** The body of POST …/tags. */
export const tagsBody = (scope, m, { add = [], remove = [] }) => ({ scope, expected_revision: m.revision, ...(add.length ? { add } : {}), ...(remove.length ? { remove } : {}) });

// A project key only works when sessions send the same one (host.ProjectKey): owner/repo, or path:<hash> without a
// remote. A repository address is fine too: the server keeps its owner/repo (host.NormalProjectKey).
const PROJECT_KEY = /^(?:[^\s/:]+\/[^\s/]+|path:[0-9a-f]{16}|(?:[a-z][a-z+.-]*:\/\/[^\s/]+\/|[^\s/:@]+@[^\s/:]+[:/]|[^\s/:@]*\.[^\s/:@]*(?::\d+\/|[:/]))[^\s/]+\/\S+)$/i;

/** Why a typed project key cannot be used, or "". known: keys already in use may have any shape. */
export function projectKeyProblem(typed, known = []) {
  const key = String(typed ?? "").trim();
  if (!key) return "프로젝트 키를 적어 주세요.";
  return bytes(key) <= PROJECT_BYTES && !/\p{Cc}/u.test(key) && (PROJECT_KEY.test(key) || known.includes(key.toLowerCase())) ? "" : "owner/repo처럼 적거나 저장소 주소를 붙여 넣어 주세요.";
}

/** Project keys the loaded memories already use: their own reach and the repository they came from. */
export const knownProjects = (memories) => [...new Set((memories || []).flatMap((m) => [m.reach_project, (m.tags || []).find((t) => t.startsWith("repo:"))?.slice(5)])
  .filter((k) => k && !k.includes("://")).map((k) => k.toLowerCase()))].sort((a, b) => a.localeCompare(b));

/** The body of POST …/reach, or null when the pick cannot be sent (a project needs a key that sessions can send). */
export function reachBody(scope, m, reach, project = "", known = []) {
  const key = String(project ?? "").trim().toLowerCase();
  if (!REACH.some(([r]) => r === reach)) return null;
  if (reach === "project" && projectKeyProblem(key, known)) return null;
  return { scope, expected_revision: m.revision, reach, ...(reach === "project" ? { reach_project: key } : {}) };
}

let lists = 0;
/** The known project keys as choices under a text field; the returned list goes next to it. */
export function offerProjects(deps, field, known) {
  const list = deps.el("datalist"); list.id = `mem-projects-${++lists}`;
  for (const k of known) { const o = deps.el("option"); o.value = k; list.append(o); }
  field.setAttribute("list", list.id);
  return list;
}

const failure = (e, denied) => e?.message === "revision_conflict" ? "그새 바뀐 기억이에요. 다시 선택해 주세요."
  : e?.message === "access_denied" || e?.message === "denied" ? denied : `바꾸지 못했어요 (${globalThis.ArkismFailure.words(e)}).`;

/**
 * The two sections, or [] when this person cannot edit this memory.
 * deps: el, button, section, request, state, notice, reloadMemories, memRepo.
 */
export function memoryEditSections(m, deps) {
  if (m?.status !== "active" || m.conflict_id || deps.state.caps?.actions?.supersede !== true) return [];
  const path = (what) => `/v1/memories/${encodeURIComponent(m.id)}/${what}`;
  let busy = false;
  const send = async (box, what, body, done) => {
    if (busy) return;
    busy = true;
    for (const b of box.querySelectorAll?.("button, input") || []) b.disabled = true;
    try {
      await deps.request(path(what), { method: "POST", body: JSON.stringify(body) });
      deps.notice(done);
      await deps.reloadMemories();
    } catch (e) {
      deps.notice(failure(e, what === "reach" ? "이 계정은 쓰는 범위를 바꿀 수 없어요." : "이 계정은 태그를 바꿀 수 없어요."));
      for (const b of box.querySelectorAll?.("button, input") || []) b.disabled = false;
    } finally { busy = false; }
  };

  // 쓰는 범위: three picks; the current one is marked. 이 프로젝트만 asks for the project key first.
  const known = knownProjects(deps.state.data?.memories);
  const now = currentReach(m), label = (r) => REACH.find(([k]) => k === r)?.[1] || r;
  const reach = deps.section("쓰는 범위", label(now));
  const picks = deps.el("div", "d-buttons d-picks");
  picks.setAttribute("role", "group"); picks.setAttribute("aria-label", "쓰는 범위");
  const project = deps.el("div", "d-buttons d-project");
  const key = deps.el("input"); key.type = "text"; key.maxLength = PROJECT_BYTES;
  key.value = m.reach_project || deps.memRepo?.(m) || ""; key.placeholder = "owner/repo"; key.setAttribute("aria-label", "프로젝트 키");
  key.addEventListener("input", () => key.setCustomValidity(""));
  const onEnter = (field, button) => field.addEventListener("keydown", (ev) => { if (ev.key === "Enter" && !ev.isComposing) { ev.preventDefault(); button.click(); } });
  const saveProject = deps.button("이 프로젝트로 정하기", "small", null, () => {
    const body = reachBody(deps.state.scope, m, "project", key.value, known);
    if (!body) { key.setCustomValidity(projectKeyProblem(key.value, known)); key.reportValidity(); return; }
    // an address an older server stored as typed goes out again, so it becomes owner/repo
    if (now === "project" && body.reach_project === m.reach_project && !m.reach_project.includes("://")) return;
    void send(reach, "reach", body, "쓰는 범위를 바꿨어요.");
  });
  onEnter(key, saveProject);
  project.append(key, saveProject);
  project.append(offerProjects(deps, key, known));
  project.hidden = now !== "project";
  for (const [value, text] of REACH) {
    const b = deps.button(text, value === now ? "small d-pick on" : "small d-pick", null, () => {
      if (value === "project") { project.hidden = false; key.focus?.(); return; }
      if (value === now) return;
      void send(reach, "reach", reachBody(deps.state.scope, m, value), "쓰는 범위를 바꿨어요.");
    });
    b.setAttribute("aria-pressed", String(value === now));
    picks.append(b);
  }
  reach.append(picks, project, deps.el("p", "meta", "개인: 내 말투·선호처럼 어디서나 · 범용: 모든 프로젝트 · 이 프로젝트만: 그 프로젝트에서만 불러와요."));

  // 태그: each removable tag with its own 빼기, and one field to add.
  const own = editableTags(m);
  const tags = deps.section("태그", own.length ? `${own.length}개` : "");
  const list = deps.el("div", "d-buttons d-tags");
  for (const t of own) {
    const chip = deps.button(`${t} ×`, "small d-tag", null, () => send(tags, "tags", tagsBody(deps.state.scope, m, { remove: [t] }), "태그를 뺐어요."));
    chip.setAttribute("aria-label", `태그 빼기: ${t}`);
    list.append(chip);
  }
  if (!own.length) list.append(deps.el("p", "meta", "붙은 태그가 없어요."));
  const add = deps.el("div", "d-buttons d-project");
  const input = deps.el("input"); input.type = "text"; input.maxLength = TAG_BYTES; input.placeholder = "예: 보고서"; input.setAttribute("aria-label", "추가할 태그");
  input.addEventListener("input", () => input.setCustomValidity(""));
  const WHY = { empty: "태그를 적어 주세요.", invalid: "쉼표 없이 128바이트 안으로 적어 주세요. session: 같은 시스템 태그는 못 붙여요.", exists: "이미 붙어 있는 태그예요.", full: "태그는 32개까지 붙일 수 있어요." };
  const addTag = deps.button("태그 추가", "small", null, () => {
    const got = tagToAdd(m, input.value);
    if (got.error) { input.setCustomValidity(WHY[got.error]); input.reportValidity(); return; }
    void send(tags, "tags", tagsBody(deps.state.scope, m, { add: [got.tag] }), "태그를 붙였어요.");
  });
  onEnter(input, addTag);
  add.append(input, addTag);
  tags.append(list, add);
  return [reach, tags];
}
