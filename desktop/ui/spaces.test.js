// Run with: node --test desktop/ui/*.test.js
// 설정 › 기억 공간 (spaces.js): the bundle preview, 대표 별칭 order, rename, clone and template bodies, the space list.
const test = require("node:test");
const assert = require("node:assert/strict");
const dom = require("./testdata/fake-dom.cjs");
const { document } = dom.install();
require("./memory-time.js"); // the shared day helpers
require("./failure.js"); // the shared words of a failed request
const h = dom.helpers(document);
require("./spaces.js");
require("./space-settings.js");
const S = window.ArkismSpaces;

const manifest = (o) => JSON.stringify({ manifest: { format: "arkism.space", format_version: 1, template: false, sections: [], ...o } });

test("bundlePreview reads the manifest, the settings keys and the names of rules and outlines; a foreign or newer file is refused", () => {
  const schema = { "x-format": "arkism.space", "x-format-version": 1 };
  const text = [manifest({ template: true, sections: [{ name: "config", count: 1 }, { name: "directives", count: 2 }] }),
    JSON.stringify({ section: "config", config: { extraction_mode: "verbose", aliases: [], notes: "" } }),
    JSON.stringify({ section: "directives", record: { directive: { title: "리뷰는 파일별로" } } }),
    JSON.stringify({ section: "mental_models", record: { mental_model: { name: "주간 정리" } } }), "not json"].join("\n");
  assert.deepEqual(S.bundlePreview(text, schema), { template: true, sections: [{ name: "config", count: 1 }, { name: "directives", count: 2 }], settings: ["extraction_mode"], names: ["리뷰는 파일별로", "주간 정리"] });
  assert.equal(S.bundlePreview("{}", schema).error, "not_bundle");
  assert.equal(S.bundlePreview(manifest({ format: "other" }), schema).error, "not_bundle");
  assert.equal(S.bundlePreview(manifest({ format_version: 2 }), schema).error, "newer");
  assert.equal(S.bundlePreview(manifest({}), null).template, false, "no schema (an older server): read unchecked");
});

test("a template's settings are named by the headings of the page, in its order, and a newer key as 그 밖의 설정", () => {
  assert.deepEqual(S.settingAreas(["recall_quality", "defense_rules", "extraction_mode", "extraction_mission", "memory_language", "recall_budget", "default_reach", "a_newer_key"]),
    ["기억 뽑기", "막을 내용", "질문에 답하는 방식", "기억 찾기", "그 밖의 설정"]);
  const own = Object.keys(window.ArkismSpaceSettings.EDIT).filter((k) => S.settingAreas([k])[0] === "그 밖의 설정");
  assert.deepEqual(own, [], "every setting the page edits has a heading");
});

test("primaryMoves takes out and re-adds only the aliases in front of the pick", () => {
  assert.deepEqual(S.primaryMoves(["a", "b", "c"], "c"), ["a", "b"]);
  assert.deepEqual(S.primaryMoves(["a", "b"], "a"), []);
  assert.deepEqual(S.primaryMoves(["a"], "zz"), []);
  assert.ok(S.ALIAS.test("front-1.x") && !S.ALIAS.test("Front") && !S.ALIAS.test("-a"));
});

let typed; // what the person types into a typed confirm: undefined = the exact match, null = 취소
function setup({ role = "human", revision = 2, aliases = ["front", "web"], report = { imported: 2, candidates: 2 } } = {}) {
  const state = { view: "settings", settingsTab: "space", server: "s", scope: { workspace_id: "w", project_id: "p" }, caps: { actions: role === "human" ? {} : { review_decide: false } } };
  const sent = [], asks = [], went = [];
  globalThis.ask = async (m) => { asks.push(m); return true; };
  globalThis.askText = async () => "새 이름";
  globalThis.askTyped = async (m, match) => { asks.push(m); return typed === null ? false : typed ?? match; };
  const request = async (path, o = {}) => {
    if (o.method) {
      const body = o.body ? JSON.parse(o.body) : null;
      sent.push([o.method, path, body]);
      if (path.startsWith("/v1/spaces/delete?")) return { results: body.spaces.map((x) => x.project_id === "busy" ? { project_id: x.project_id, error: "revision_conflict" } : { project_id: x.project_id, report: { deleted: { memories: 3 } } }) };
      if (path.includes("/memories?confirm=")) return { workspace_id: "w", project_id: path.split("/")[4], deleted: { memories: 3, memory_candidates: 1 } };
      if (path.endsWith("/rename")) return { records: { memories: 12, wiki_pages: 2 }, skipped: body.execute ? ["project_memberships"] : [], executed: body.execute };
      return path.endsWith("/clone") || path.endsWith("/import") ? { id: "j1", state: "queued" } : {};
    }
    if (path === "/v1/spaces/w/p/config") return { revision, config: { display_name: "기본", aliases } };
    if (path.startsWith("/v1/files/memories/documents?")) return { items: [{ id: "fd1", label: "plan.pdf" }, { id: "fd2", label: "memo.md" }] };
    if (path.startsWith("/v1/spaces/template-schema")) return { "x-format": "arkism.space", "x-format-version": 1 };
    if (path.startsWith("/v1/spaces?")) return { items: [{ project_id: "p", config: { display_name: "기본", aliases }, counts: { memories: 12 } }, { project_id: "orbit", config: { display_name: "", aliases: [] }, counts: { memories: 3 }, created: "2026-03-02T09:00:00Z", last_activity: "2026-11-01T10:00:00Z" }, { project_id: "busy", config: { display_name: "작업 중", aliases: [] }, counts: { memories: 1 } }], next: "" };
    throw new Error("not_found");
  };
  const kit = { group: (t, hint) => { const g = h.el("section", "", t); if (hint) g.append(h.el("p", "", hint)); return g; },
    line: (t, hint, ctl) => { const r = h.el("div", "", t); r.append(h.el("small", "", hint), ctl); return r; },
    more: (s, ...n) => { const d = h.el("details", "", s); d.append(...n); return d; } };
  let box = h.el("div");
  const draw = () => { box = h.el("div"); box.append(...ui.groups(kit)); };
  const files = [];
  const ui = S({ state, ...h, request, query: (o = {}) => new URLSearchParams({ workspace_id: "w", project_id: "p", ...o }).toString(), notice() {}, render: draw, go: (...to) => went.push(to),
    pickFile: async () => files.shift() || null, saveFile() {}, spaceJob: async (kind, job) => ({ ...job, state: "done", report }) });
  draw();
  return { state, sent, asks, files, went, get box() { return box; }, press: async (label) => { const b = dom.buttons(box, label)[0]; assert.ok(b, label); assert.ok(!b.disabled, `${label} enabled`); b.click(); await dom.flush(); await dom.flush(); await dom.flush(); } };
}

test("the list shows every space with its count, the current one as accent text; the name and 대표 별칭 change with a person's writes", async () => {
  const t = setup(); await dom.flush(); await dom.flush();
  const text = t.box.textContent;
  assert.match(text, /orbit · 기억 3개/); assert.match(text, /지금 공간/);
  assert.ok(t.box.querySelectorAll(".sp-here").some((n) => n.textContent === "지금 공간"), "current space marked with accent text, not a bar");
  assert.match(text, /@front대표/, "the first alias is 대표");
  await t.press("이름 바꾸기");
  assert.deepEqual(t.sent[0], ["PATCH", "/v1/spaces/w/p/config", { expected_revision: 2, display_name: "새 이름" }]);
  t.sent.length = 0;
  await t.press("대표로");
  assert.deepEqual(t.sent.map(([m, p, b]) => [m, p, b]), [["DELETE", "/v1/spaces/w/p/aliases/front", null], ["POST", "/v1/spaces/w/p/aliases", { alias: "front" }]], "web becomes first");
});

test("clone sends the target and the picked parts after asking; a template import shows the file first and goes in as_template", async () => {
  const t = setup({ revision: 0 }); await dom.flush(); await dom.flush();
  const input = t.box.querySelectorAll("input").find((n) => n.getAttribute("aria-label") === "새 프로젝트 이름");
  input.value = "orbit-copy"; input.dispatchEvent(new dom.Event("input"));
  await t.press("복제하기");
  assert.match(t.asks[0], /orbit-copy/);
  assert.deepEqual(t.sent.at(-1), ["POST", "/v1/spaces/w/p/clone", { target: { workspace_id: "w", project_id: "orbit-copy" }, parts: ["config", "data"] }]);
  t.files.push([manifest({ template: true, sections: [{ name: "directives", count: 1 }] }), JSON.stringify({ config: { extraction_mode: "verbose", mcp_tools: ["recall"] } }), JSON.stringify({ record: { directive: { title: "리뷰는 파일별로" } } })].join("\n"));
  await t.press("템플릿 가져오기");
  assert.match(t.box.textContent, /들어 있는 설정기억 뽑기 · 에이전트가 쓸 도구/); assert.doesNotMatch(t.box.textContent, /extraction_mode|mcp_tools/);
  assert.match(t.box.textContent, /템플릿 파일이에요/); assert.match(t.box.textContent, /규칙 1/); assert.match(t.box.textContent, /리뷰는 파일별로/);
  await t.press("이 공간에 템플릿으로 넣기");
  assert.deepEqual(t.sent.at(-1).slice(0, 2), ["POST", "/v1/spaces/w/p/import"]);
  assert.equal(t.sent.at(-1)[2].as_template, true); assert.equal(t.sent.at(-1)[2].import_as, "candidate");
});

test("an import says which rules arrived switched off and leads to them, apart from the candidates", async () => {
  const t = setup({ revision: 0, report: { imported: 5, candidates: 2, directives: 3, mental_models: 0, merged: 1, rejected: 0, skipped: [] } }); await dom.flush(); await dom.flush();
  t.files.push(manifest({ sections: [{ name: "directives", count: 3 }] }));
  await t.press("기억 가져오기");
  assert.match(t.asks[0], /기억은 검토에 올라가고, 규칙은 꺼진 채로/);
  assert.match(t.box.textContent, /후보 2개를 가져왔어요\. 이미 있는 것 1개는/); assert.match(t.box.textContent, /새 규칙 3개는 꺼 두었어요/);
  await t.press("후보 확인하러 가기"); await t.press("규칙 보러 가기");
  assert.deepEqual(t.went, [["todo", "new"], ["memories", "rules"]]);
  const only = setup({ revision: 0, report: { imported: 1, candidates: 0, directives: 1 } }); await dom.flush(); await dom.flush();
  only.files.push([manifest({ template: true, sections: [{ name: "directives", count: 1 }] }), JSON.stringify({ record: { directive: { title: "리뷰는 파일별로" } } })].join("\n"));
  await only.press("템플릿 가져오기"); await only.press("이 공간에 템플릿으로 넣기");
  assert.match(only.box.textContent, /템플릿을 넣었어요\.\s새 규칙 1개는 꺼 두었어요/);
  assert.equal(dom.buttons(only.box, "후보 확인하러 가기").length, 0, "no way to an empty list");
  assert.equal(dom.buttons(only.box, "규칙 보러 가기").length, 1);
});

test("an agent token sees the list and names but no write buttons", async () => {
  const t = setup({ role: "agent" }); await dom.flush(); await dom.flush();
  for (const label of ["기억 가져오기", "템플릿 가져오기", "대표로", "빼기", "지우기", "기억만 비우기", "미리 보기"]) assert.equal(dom.buttons(t.box, label).length, 0, label);
  assert.ok(dom.buttons(t.box, "이름 바꾸기")[0].disabled); assert.ok(dom.buttons(t.box, "복제하기")[0].disabled);
  assert.match(t.box.textContent, /orbit/);
});

test("matchSpace finds by project id, shown name or alias; deleteOutcome splits what went from what did not", () => {
  const s = { project_id: "orbit", config: { display_name: "Orbit 노트", aliases: ["front"] } };
  assert.ok(S.matchSpace(s, "orb") && S.matchSpace(s, "노트") && S.matchSpace(s, "@front") && S.matchSpace(s, "") && S.matchSpace(s, "ORBIT front"));
  assert.ok(!S.matchSpace(s, "web"));
  assert.deepEqual(S.deleteOutcome({ results: [{ project_id: "a", report: {} }, { project_id: "b", error: "revision_conflict" }] }), { done: ["a"], failed: [["b", "revision_conflict"]] });
});

test("the list shows dates and a search box; one space is deleted after typing its id, the space in use never", async () => {
  typed = undefined;
  const t = setup(); await dom.flush(); await dom.flush();
  assert.match(t.box.textContent, /만든 날/); assert.match(t.box.textContent, /마지막 활동/);
  assert.equal(dom.buttons(t.box, "지우기").length, 2, "every space but the one in use");
  const find = t.box.querySelectorAll("input").find((n) => n.getAttribute("aria-label") === "공간 찾기");
  find.value = "orb"; find.dispatchEvent(new dom.Event("input"));
  const visible = t.box.querySelectorAll(".sp-row").filter((r) => !r.hidden).map((r) => r.textContent).join(" ");
  assert.match(visible, /orbit/); assert.doesNotMatch(visible, /작업 중/);
  typed = null;
  await t.press("지우기");
  assert.equal(t.sent.length, 0, "취소 sends nothing");
  typed = undefined;
  await t.press("지우기");
  assert.match(t.asks.at(-1), /orbit/);
  assert.deepEqual(t.sent.at(-1), ["POST", "/v1/spaces/delete?workspace_id=w&project_id=p", { spaces: [{ project_id: "orbit", confirm: "orbit" }] }]);
  assert.match(t.box.textContent, /공간 1개를 지웠어요/);
  assert.doesNotMatch(t.box.textContent, /orbit ·/, "the deleted space leaves the list");
});

test("several picked spaces go in one call after typing how many; a refused one stays with its reason", async () => {
  typed = undefined;
  const t = setup(); await dom.flush(); await dom.flush();
  for (const id of ["orbit", "busy"]) { const c = t.box.querySelectorAll("input").find((n) => n.getAttribute("aria-label") === `${id} 고르기`); c.checked = true; c.dispatchEvent(new dom.Event("change")); }
  await t.press("고른 공간 2개 지우기");
  assert.match(t.asks.at(-1), /공간 수\(2\)/);
  assert.deepEqual(t.sent.at(-1)[2], { spaces: [{ project_id: "orbit", confirm: "orbit" }, { project_id: "busy", confirm: "busy" }] });
  assert.match(t.box.textContent, /공간 1개를 지웠어요/); assert.match(t.box.textContent, /‘busy’: 작업이 돌고 있거나/);
  assert.match(t.box.textContent, /고른 공간 1개 지우기/, "the refused space stays picked");
});

test("the project id changes after a preview and a confirm, through the rename route", async () => {
  typed = undefined;
  const t = setup(); await dom.flush(); await dom.flush();
  const input = t.box.querySelectorAll("input").find((n) => n.getAttribute("aria-label") === "새 프로젝트 ID");
  input.value = "p2"; input.dispatchEvent(new dom.Event("input"));
  await t.press("미리 보기");
  assert.deepEqual(t.sent.at(-1), ["POST", "/v1/spaces/w/p/rename", { project_id: "p2", execute: false }]);
  assert.match(t.box.textContent, /기록 14개가 ‘p2’로 옮겨져요/);
  await t.press("ID 바꾸기");
  assert.match(t.asks.at(-1), /‘p’에서 ‘p2’로/);
  assert.deepEqual(t.sent.at(-1), ["POST", "/v1/spaces/w/p/rename", { project_id: "p2", execute: true }]);
  assert.match(t.box.textContent, /프로젝트 ID를 ‘p2’로 바꿨어요/); assert.match(t.box.textContent, /서버 관리자가 옮겨야/);
});

test("자세히 · 문서: export the memories with only the picked documents; an import carries the document conflict choice", async () => {
  const t = setup(); await dom.flush(); await dom.flush(); await dom.flush();
  assert.match(t.box.textContent, /plan\.pdf/); assert.match(t.box.textContent, /memo\.md/);
  assert.ok(dom.buttons(t.box, "내보낼 문서를 골라 주세요")[0].disabled, "nothing picked, nothing to send");
  const pick = t.box.querySelectorAll("input").filter((n) => n.type === "checkbox" && n.parentNode.textContent === "memo.md")[0];
  pick.checked = true; dom.fire(pick, "change");
  await t.press("기억과 고른 문서 1개 내보내기");
  assert.deepEqual(t.sent.at(-1), ["POST", "/v1/spaces/w/p/export", { parts: ["config", "data", "documents"], document_ids: ["fd2"] }]);
  const sel = t.box.querySelectorAll("select").find((n) => n.getAttribute("aria-label") === "같은 이름의 문서가 있으면");
  sel.value = "new_id"; dom.fire(sel, "change");
  t.files.push(manifest({ sections: [{ name: "documents", count: 1 }] }));
  await t.press("기억 가져오기");
  assert.deepEqual(t.sent.at(-1).slice(0, 2), ["POST", "/v1/spaces/w/p/import"]);
  assert.equal(t.sent.at(-1)[2].document_conflict, "new_id");
  const agent = setup({ role: "agent" }); await dom.flush();
  assert.doesNotMatch(agent.box.textContent, /자세히 · 문서/, "documents travel for people only");
});

test("기억만 비우기 empties one space's memories after typing its id, the space in use too; 취소 sends nothing", async () => {
  typed = undefined;
  const t = setup(); await dom.flush(); await dom.flush();
  assert.equal(dom.buttons(t.box, "기억만 비우기").length, 3, "every space, the one in use included");
  typed = null;
  dom.buttons(t.box, "기억만 비우기")[1].click(); await dom.flush(); await dom.flush();
  assert.equal(t.sent.length, 0, "취소 sends nothing");
  typed = undefined;
  const orbit = t.box.querySelectorAll("button").find((b) => b.getAttribute("aria-label") === "orbit 기억만 비우기");
  orbit.click(); await dom.flush(); await dom.flush(); await dom.flush();
  assert.match(t.asks.at(-1), /‘orbit’ 공간의 기억만 비울까요/); assert.match(t.asks.at(-1), /설정·문서·위키·첨부 파일은 그대로 남아요/);
  assert.deepEqual(t.sent.at(-1), ["DELETE", "/v1/spaces/w/orbit/memories?confirm=orbit", null]);
  assert.match(t.box.textContent, /‘orbit’ 공간에서 기록 4개를 지웠어요/);
  assert.match(t.box.textContent, /orbit · 기억 0개/, "the row count drops without a reload");
  assert.match(t.box.textContent, /orbit/, "the space itself stays");
});
