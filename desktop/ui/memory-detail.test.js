// Drive the memory and candidate detail views through a small DOM/API stand-in.
const test = require("node:test");
const assert = require("node:assert/strict");
require("./keep.js"); // errorText: a failed request in plain words
const moduleTask = import("./modules/memoryDetail.mjs");

function el(tag, className = "", text = "") {
  return {tag, className, textContent: text, value: "", children: [], listeners: {}, attrs: {}, style: {},
    append(...children) { this.children.push(...children); },
    prepend(...children) { this.children.unshift(...children); },
    insertBefore(child, ref) { this.children.splice(Math.max(0, this.children.indexOf(ref)), 0, child); },
    get lastChild() { return this.children.at(-1); },
    replaceChildren(...children) { this.children = children; },
    setAttribute(name, value) { this.attrs[name] = value; },
    addEventListener(name, fn) { this.listeners[name] = fn; },
    setCustomValidity(message) { this.validity = message; }, reportValidity() {},
    isConnected: true};
}

const all = (node, out = []) => { if (node && typeof node === "object") { out.push(node); for (const child of node.children || []) all(child, out); } return out; };
const find = (root, text) => all(root).find(node => node.tag === "button" && node.textContent === text);
const texts = root => all(root).map(node => node.textContent).filter(Boolean).join("\n");
const click = button => button.onClick({currentTarget: button});
const settle = () => new Promise(resolve => setImmediate(resolve));

async function setup({caps = {}, routes = {}, ...overrides} = {}) {
  const calls = [], notices = [], decisions = [], conflicts = [], sources = [], restored = [];
  let reloads = 0, renders = 0, needs = 0;
  const shell = el("section");
  const ctx = {
    state: {selected: "m1", scope: {workspace_id: "w"}, caps: {actions: caps}},
    generation: 1, KEEP_KEY: "keep",
    el, raw: node => node, facts: rows => el("dl", "", rows.flat().join(" ")),
    section: (title, meta) => el("section", "", title + (meta ? ` ${meta}` : "")),
    actionCard: (text, ...buttons) => { const card = el("div", "card", text); card.append(...buttons); return card; },
    button: (text, cls, icon, onClick) => { const node = Object.assign(el("button", cls, text), {onClick}); return Object.assign(node, {click: () => click(node)}); },
    detailShell: () => shell, detailHead: (body, ...head) => body.append(el("header", "", head.join(" | "))),
    usageOf: () => ({last: "2026-10-01", label7: 2, d30: 5}), memStat: () => ({injected: 3, used: 0}),
    memUse: () => ({days: 7}), kindLabel: kind => kind, originOf: () => "chat", shortDate: when => String(when || "-").slice(0, 10),
    memRepo: () => "", ago: () => "어제", standing: () => false, savedHow: () => "직접", tr: text => text, withAgent: () => "Claude",
    overlapReview: () => false, reviewOverdue: () => false, idle: () => false,
    renderMemoryContext: () => el("div", "", "context"), renderModelGeneration: () => el("div", "", "model"),
    privacy: {memorySections: () => [el("section", "", "privacy")]},
    originals: {sourceDetails: (box, record, response) => sources.push([record.id, response])},
    query: () => "scope=w", reviewOnce: (key, fn) => fn(),
    notice: (text, action) => { notices.push(text); notices.action = action; }, restore: m => restored.push(m), failNotice: (error, denied, other) => notices.push(other),
    render: () => renders++, renderDetail: () => {}, reloadMemories: async () => { reloads++; },
    decide: async (c, action, reason) => decisions.push([action, reason]),
    resolveConflict: async (c, choice, why) => conflicts.push(why ? [choice, why] : choice),
    waitReason: () => ["반복해서 나온 말이에요"], isCorrection: () => false,
    request: async (route, options) => {
      calls.push([route, options && JSON.parse(options.body)]);
      for (const [prefix, answer] of Object.entries(routes)) if (route.startsWith(prefix)) return typeof answer === "function" ? answer(route) : answer;
      return {};
    },
    ...overrides
  };
  const stored = {};
  globalThis.localStorage = {setItem: (key, value) => { stored[key] = value; }};
  globalThis.window = {
    ArkismMemoryManagement: {approval: () => ({label: "직접 승인", detail: "사람이 승인"})},
    ArkismMemoryEvaluation: {mount: () => {}},
    ArkismNeed: () => { needs++; }
  };
  // the real reason helpers; only the picker is a stand-in that keeps what it was opened with
  delete require.cache[require.resolve("./delete-reason.js")];
  require("./delete-reason.js");
  const picks = [];
  window.ArkismDeleteReason.picker = opts => { picks.push(opts); return el("div", "del-reason", opts.title || "왜 지우나요?"); };
  globalThis.ask = async () => true;
  globalThis.askText = async () => "고친 문장";
  const { createMemoryDetail } = await moduleTask;
  Object.assign(ctx, createMemoryDetail(ctx));
  return {ctx, shell, calls, notices, restored, decisions, conflicts, sources, stored, picks,
    reloads: () => reloads, renders: () => renders, needs: () => needs};
}

const memory = {id: "m1", revision: 4, text: "결론부터 쓴다", kind: "procedural", status: "active", created_at: "2026-09-01T00:00:00Z"};

test("memory detail lists history, offers revert, and hands sources to the evidence view", async () => {
  const h = await setup({caps: {propose: true}, routes: {
    "/v1/memories/m1/sources": {items: ["src"]},
    "/v1/memories/m1/lineage": {links: [
      {relation: "proposal", record: {text: "ignored"}},
      {relation: "conflict", record: {created_at: "2026-09-03", text: "다른 말"}},
      {relation: "supersedes", record: {updated_at: "2026-08-01", text: "older"}},
      {relation: "supersedes", record: {updated_at: "2026-08-20", text: "newer"}}
    ]}
  }});
  await h.ctx.memoryDetail(memory);
  assert.deepEqual(h.sources, [["m1", {items: ["src"]}]]);
  // 변경 이력: one entry per version, newest on top; a conflict is another memory, so it gets none
  assert.match(texts(h.shell), /변경 이력/);
  const heads = all(h.shell).filter(node => /mem-brief-head/.test(node.className));
  const brief = b => all(b).find(n => n.className === "mem-brief-text").textContent;
  assert.deepEqual(heads.map(brief), ["결론부터 쓴다", "newer", "older"]);
  assert.doesNotMatch(texts(h.shell), /ignored|다른 말/);
  assert.equal(all(h.shell).filter(node => node.textContent === "이전으로 되돌리기").length, 2, "only the older versions offer it");
  heads[1].listeners.click();
  assert.equal(heads[1].attrs["aria-expanded"], "true");
  const back = all(h.shell).find(node => node.textContent === "이전으로 되돌리기");
  back.listeners.click();
  await settle();
  const capture = h.calls.find(([route]) => route === "/v1/capture")[1];
  assert.equal(capture.claims[0].text, "newer");
  assert.ok(find(h.shell, "고치기"));
});

test("memory detail shows approved causes and effects apart from the history", async () => {
  const h = await setup({routes: {"/v1/memories/m1/lineage": {links: [
    {relation: "caused_by", record: {text: "스테이징 확인을 건너뜀"}},
    {relation: "causes", record: {text: "배포 롤백"}},
    {relation: "causes"}
  ]}}});
  await h.ctx.memoryDetail(memory);
  const t = texts(h.shell);
  assert.match(t, /원인과 결과 2개/);
  assert.match(t, /이 기억의 원인/);
  assert.match(t, /“배포 롤백”/);
  assert.doesNotMatch(t, /변경 이력/, "a memory that never changed shows no timeline");
  const none = await setup({routes: {"/v1/memories/m1/lineage": {links: []}}});
  await none.ctx.memoryDetail(memory);
  assert.doesNotMatch(texts(none.shell), /원인과 결과/);
});

test("memory detail stops when the selection changed while reading", async () => {
  const h = await setup({routes: {"/v1/memories/m1/lineage": {links: [{relation: "supersedes", record: {text: "old"}}]}}});
  h.ctx.state.selected = "other";
  await h.ctx.memoryDetail(memory);
  assert.deepEqual(h.sources, []);
  assert.doesNotMatch(texts(h.shell), /변경 이력/, "the lineage answer for another selection is not drawn");
});

test("an unconfirmed memory can be kept or forgotten", async () => {
  const h = await setup({overlapReview: () => true, keptMemories: () => ["old"]});
  await h.ctx.memoryDetail(memory);
  assert.match(texts(h.shell), /3번 건넸는데/);
  find(h.shell, "맞아요, 유지").onClick();
  assert.deepEqual(JSON.parse(h.stored.keep), ["old", "m1"]);
  assert.equal(h.notices.at(-1), "유지할게요. 이 기억은 다시 묻지 않아요.");
  assert.equal(h.renders(), 1);
  await find(h.shell, "잊기").onClick();
  assert.equal(h.picks[0].reason, "unused", "잊기 starts on 사용하지 않음");
  assert.ok(!h.calls.some(([, b]) => b), "nothing changes before the reason is confirmed");
  await h.picks[0].onConfirm({code: "unused", note: "안 씀"});
  const [route, body] = h.calls.at(-1);
  assert.equal(route, "/v1/memories/m1/transition");
  assert.deepEqual(body, {scope: {workspace_id: "w"}, expected_revision: 4, status: "rejected", reason_code: "unused", reason: "안 씀"});
  assert.equal(h.notices.at(-1), "지웠어요. 「지운 기억」에서 언제든 되살릴 수 있어요.");
  assert.equal(h.notices.action[0], "되돌리기", "the delete notice offers one-click undo");
  h.notices.action[1](); assert.equal(h.restored[0].id, "m1"); assert.equal(h.restored[0].revision, 5, "undo sends the revision after the delete");
  assert.equal(h.ctx.state.selected, null);
  assert.equal(h.reloads(), 1);
});

test("forgetting reports a refused delete and keeps the picker open", async () => {
  const h = await setup({idle: () => true, request: async () => { throw new Error("forbidden"); }});
  await h.ctx.memoryDetail(memory);
  await find(h.shell, "잊기").onClick();
  const res = await h.picks[0].onConfirm({code: "stale", note: ""});
  assert.equal(h.notices.at(-1), "지우지 못했어요. 다시 시도해 주세요. (forbidden)");
  assert.match(res.error, /forbidden/);
  assert.equal(h.reloads(), 0);
});

test("memory detail offers 지우기 with a reason and shows why a removed memory went", async () => {
  const h = await setup({caps: {review_decide: true}});
  await h.ctx.memoryDetail(memory);
  find(h.shell, "지우기").onClick();
  assert.equal(h.picks.length, 1);
  await h.picks[0].onConfirm({code: "changed", note: ""});
  assert.deepEqual(h.calls.at(-1)[1], {scope: {workspace_id: "w"}, expected_revision: 4, status: "rejected", reason_code: "changed"});
  const gone = await setup({caps: {review_decide: true}});
  await gone.ctx.memoryDetail({...memory, status: "rejected", removal: {code: "stale", note: "새 파일로 옮김", by: "u", at: "2026-10-20T00:00:00Z"}});
  assert.match(texts(gone.shell), /지운 이유: 오래된 기억 · 새 파일로 옮김 · 2026-10-20/);
  assert.equal(find(gone.shell, "지우기"), undefined, "a removed memory has nothing left to remove");
});

test("a memory whose end date passed says so and can be brought back, marked expired or not yet", async () => {
  for (const status of ["expired", "active"]) {
    const h = await setup({caps: {review_decide: true}});
    await h.ctx.memoryDetail({...memory, status, expires_at: "2026-10-20T00:00:00Z"});
    assert.match(texts(h.shell), /정해 둔 기한이 지난 기억이에요/);
    assert.equal(find(h.shell, "지우기"), undefined);
    click(find(h.shell, "되살리기"));
    assert.deepEqual(h.restored.map(m => m.id), ["m1"]);
  }
  const running = await setup({caps: {review_decide: true}});
  await running.ctx.memoryDetail({...memory, expires_at: "2999-01-01T00:00:00Z"});
  assert.ok(find(running.shell, "지우기"), "a later end date changes nothing yet");
});

for (const [name, overrides, expected] of [
  ["overdue", {reviewOverdue: () => true}, /재검토 예정일이 지났어요/],
  ["idle", {idle: () => true, caps: {propose: true}}, /검색으로 전달된 기록이 없어요/],
  ["standing", {standing: () => true}, /대화를 시작할 때마다/]
]) {
  test(`memory detail explains the ${name} state`, async () => {
    const h = await setup(overrides);
    await h.ctx.memoryDetail({...memory, conflict_id: "x", scope: {agent_id: "codex"}});
    assert.match(texts(h.shell), expected);
    assert.match(texts(h.shell), /정정 또는 충돌 검토가 대기 중/);
  });
}

test("original retention status reports both answers and failures", async () => {
  const h = await setup({routes: {"/v1/memories/m1/management-status": {originals_available: 2, originals_expired: 1, originals_unknown: 0, complete: false}}});
  await h.ctx.memoryDetail(memory);
  const check = find(h.shell, "원본 보관 확인");
  await click(check);
  assert.match(texts(h.shell), /원본 보관 중 2개 · 만료 1개 · 확인 불가 0개 · 일부만 확인/);
  assert.equal(check.disabled, false);
  h.ctx.request = async () => { throw new Error("offline"); };
  await click(check);
  assert.match(texts(h.shell), /원본 상태를 확인하지 못했어요/);
});

test("review due dates must lie ahead and can be saved or cleared", async () => {
  const h = await setup({caps: {review_decide: true}});
  await h.ctx.memoryDetail({...memory, review_due_at: "2026-11-01T00:00:00Z"});
  const date = all(h.shell).find(node => node.tag === "input");
  assert.equal(date.value, "2026-11-01");
  date.value = "2000-01-01";
  find(h.shell, "예정일 저장").onClick();
  assert.equal(date.validity, "앞으로의 날짜를 선택해 주세요.");
  date.listeners.input();
  assert.equal(date.validity, "");
  date.value = "2999-01-01";
  find(h.shell, "예정일 저장").onClick();
  await settle();
  let [route, body] = h.calls.at(-1);
  assert.equal(route, "/v1/memories/m1/review-due");
  assert.equal(body.review_due_at.slice(0, 4), "2999");
  assert.equal(h.notices.at(-1), "재검토 예정일을 변경했어요.");
  await find(h.shell, "예정일 해제").onClick();
  [, body] = h.calls.at(-1);
  assert.equal(body.review_due_at, null);
  h.ctx.request = async () => { throw new Error("stale"); };
  await find(h.shell, "예정일 해제").onClick();
  assert.equal(h.notices.at(-1), "변경하지 못했어요. 다시 시도해 주세요. (stale)");
});

// 쓰는 범위 · 태그 (memoryEdits.mjs): human-only edits of a live memory, POST …/reach and POST …/tags.
const byLabel = (root, label) => all(root).find(node => node.tag === "button" && node.attrs["aria-label"] === label);
const inputs = root => all(root).filter(node => node.tag === "input");

test("a person changes a memory's reach from the detail, the current pick marked without a side bar", async () => {
  const h = await setup({caps: {supersede: true}});
  await h.ctx.memoryDetail({...memory, reach: "general"});
  const general = find(h.shell, "범용"), personal = find(h.shell, "개인");
  assert.match(general.className, /\bon\b/);
  assert.equal(general.attrs["aria-pressed"], "true");
  assert.equal(personal.attrs["aria-pressed"], "false");
  click(general); await settle();
  assert.equal(h.calls.filter(([route]) => route.endsWith("/reach")).length, 0, "the current pick sends nothing");
  click(personal); await settle();
  assert.deepEqual(h.calls.find(([route]) => route === "/v1/memories/m1/reach")[1], {scope: {workspace_id: "w"}, expected_revision: 4, reach: "personal"});
  assert.equal(h.notices.at(-1), "쓰는 범위를 바꿨어요.");
  assert.equal(h.reloads(), 1);
});

test("이 프로젝트만 asks for the project key before it sends", async () => {
  const h = await setup({caps: {supersede: true}});
  await h.ctx.memoryDetail(memory);
  click(find(h.shell, "이 프로젝트만"));
  const [key] = inputs(h.shell).filter(node => node.attrs["aria-label"] === "프로젝트 키");
  key.value = "";
  click(find(h.shell, "이 프로젝트로 정하기")); await settle();
  assert.equal(key.validity, "프로젝트 키를 적어 주세요.");
  assert.equal(h.calls.filter(([route]) => route.endsWith("/reach")).length, 0);
  key.value = "  Owner/Repo ";
  click(find(h.shell, "이 프로젝트로 정하기")); await settle();
  assert.deepEqual(h.calls.find(([route]) => route.endsWith("/reach"))[1], {scope: {workspace_id: "w"}, expected_revision: 4, reach: "project", reach_project: "owner/repo"});
});

test("이 프로젝트만 refuses a key no session sends, takes a repository address, and offers the known projects", async () => {
  const h = await setup({caps: {supersede: true}});
  h.ctx.state.data = {memories: [{id: "a", tags: ["repo:Acme/Orbit-App"]}, {id: "b", reach_project: "billing"}, {id: "c", reach_project: "https://github.com/acme/old"}]};
  await h.ctx.memoryDetail(memory);
  click(find(h.shell, "이 프로젝트만"));
  const [key] = inputs(h.shell).filter(node => node.attrs["aria-label"] === "프로젝트 키");
  const save = async (typed) => { key.value = typed; key.validity = ""; const n = h.calls.length; click(find(h.shell, "이 프로젝트로 정하기")); await settle(); return h.calls.slice(n).find(([route]) => route.endsWith("/reach"))?.[1].reach_project; };
  assert.equal(await save("orbit app"), undefined);
  assert.equal(key.validity, "owner/repo처럼 적거나 저장소 주소를 붙여 넣어 주세요.");
  const list = all(h.shell).find(node => node.tag === "datalist");
  assert.equal(key.attrs.list, list.id);
  assert.deepEqual(all(list).filter(node => node.tag === "option").map(node => node.value), ["acme/orbit-app", "billing"]);
  assert.equal(await save("https://github.com/acme/orbit-app"), "https://github.com/acme/orbit-app", "the server keeps its owner/repo");
});

test("tags are added and removed one at a time; system tags stay out of reach", async () => {
  const h = await setup({caps: {supersede: true}});
  await h.ctx.memoryDetail({...memory, tags: ["capture", "session:abc", "보고", "repo:o/r"]});
  assert.equal(byLabel(h.shell, "태그 빼기: session:abc"), undefined);
  assert.equal(byLabel(h.shell, "태그 빼기: capture"), undefined);
  click(byLabel(h.shell, "태그 빼기: 보고")); await settle();
  assert.deepEqual(h.calls.find(([route]) => route === "/v1/memories/m1/tags")[1], {scope: {workspace_id: "w"}, expected_revision: 4, remove: ["보고"]});
  assert.equal(h.notices.at(-1), "태그를 뺐어요.");
  const [field] = inputs(h.shell).filter(node => node.attrs["aria-label"] === "추가할 태그");
  for (const bad of ["하나, 둘", "sys:x", "보고"]) {
    field.value = bad; click(find(h.shell, "태그 추가")); await settle();
    assert.ok(field.validity, `${bad} is refused before it is sent`);
  }
  assert.equal(h.calls.filter(([route]) => route.endsWith("/tags")).length, 1);
  field.value = " 주간 "; click(find(h.shell, "태그 추가")); await settle();
  assert.deepEqual(h.calls.filter(([route]) => route.endsWith("/tags")).at(-1)[1], {scope: {workspace_id: "w"}, expected_revision: 4, add: ["주간"]});
  // a tag of several words, sent by Enter; the Enter that ends a Hangul syllable sends nothing
  field.value = "hotel  reservation";
  const enter = (init) => { let stopped = false; field.listeners.keydown({key: "Enter", preventDefault() { stopped = true; }, ...init}); return stopped; };
  assert.equal(enter({isComposing: true}), false); await settle();
  assert.equal(h.calls.filter(([route]) => route.endsWith("/tags")).length, 2);
  assert.equal(enter({}), true); await settle();
  assert.deepEqual(h.calls.filter(([route]) => route.endsWith("/tags")).at(-1)[1].add, ["hotel reservation"]);
});

test("reach and tag edits stay hidden without the right, on a waiting correction, and off active memories", async () => {
  for (const [caps, m] of [[{propose: true, review_decide: true}, memory], [{supersede: true}, {...memory, conflict_id: "c1"}], [{supersede: true}, {...memory, status: "rejected"}]]) {
    const h = await setup({caps});
    await h.ctx.memoryDetail(m);
    assert.equal(find(h.shell, "태그 추가"), undefined);
    assert.equal(find(h.shell, "이 프로젝트만"), undefined);
  }
});

test("a refused or stale edit says why and gives the controls back", async () => {
  const h = await setup({caps: {supersede: true}, request: async () => { throw new Error("revision_conflict"); }});
  await h.ctx.memoryDetail(memory);
  click(find(h.shell, "개인")); await settle();
  assert.equal(h.notices.at(-1), "그새 바뀐 기억이에요. 다시 선택해 주세요.");
  assert.equal(h.reloads(), 0);
});

test("memory edit helpers match the server's checks", async () => {
  const {currentReach, editableTags, tagToAdd, reachBody, projectKeyProblem} = await import("./modules/memoryEdits.mjs");
  assert.equal(currentReach({kind: "user"}), "personal");
  assert.equal(currentReach({kind: "procedural"}), "general");
  assert.equal(currentReach({kind: "user", reach: "project"}), "project");
  assert.deepEqual(editableTags({tags: ["capture", "event_id:x", "trace:y", "basis:z", "rule:always"]}), ["rule:always"]);
  assert.deepEqual(tagToAdd({tags: []}, "x".repeat(129)), {error: "invalid"});
  assert.deepEqual(tagToAdd({tags: Array.from({length: 32}, (_, i) => `t${i}`)}, "new"), {error: "full"});
  assert.equal(reachBody({}, {revision: 1}, "project", " "), null);
  assert.equal(reachBody({}, {revision: 1}, "everywhere"), null);
  assert.deepEqual(reachBody({}, {revision: 1}, "general"), {scope: {}, expected_revision: 1, reach: "general"});
  for (const key of ["acme/orbit-app", "path:0123456789abcdef", "https://github.com/acme/orbit-app", "git@github.com:acme/orbit-app.git", "github.com/acme/orbit-app", "ssh://git@git.example.com:2222/acme/orbit-app"])
    assert.equal(projectKeyProblem(key), "", key);
  for (const key of ["orbit-app", "orbit app", "acme/team/orbit", "https://github.com", "https://github.com/acme", "path:orbit", "a".repeat(200) + "/" + "b".repeat(200)])
    assert.notEqual(projectKeyProblem(key), "", key);
  assert.equal(projectKeyProblem("Billing", ["billing"]), "", "a key already in use may have any shape");
});
