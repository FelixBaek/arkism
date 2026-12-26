// 스킬로 만들기 on a memory (modules/memorySkill.mjs): the fixed SKILL.md, the request, and the form.
// Run: node --test desktop/ui/memory-skill.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
require("./failure.js");
const dom = require("./testdata/fake-dom.cjs");
const { document } = dom.install();
const h = dom.helpers(document);
const load = import("./modules/memorySkill.mjs");
const same = (text) => text;
const scope = { workspace_id: "w", project_id: "p", user_id: "u", agent_id: "" };
const memory = { id: "m1", revision: 4, text: "배포 전에 태그를 확인한다.", status: "active", scope };

async function open({ role = "human", m = memory, answer = {} } = {}) {
  const { memorySkill } = await load;
  const calls = [], drafts = [];
  const deps = { ...h, tr: same, state: { scope, caps: { role } }, openSavedSkill: (d) => drafts.push(d),
    request: async (path, opts) => { calls.push([path, JSON.parse(opts.body)]); const a = answer[path]; if (a instanceof Error) throw a; return a || {}; } };
  const made = memorySkill(m, deps);
  const box = made?.box, button = (text) => box.querySelectorAll("button").find((b) => b.textContent === text);
  if (made) await made.open.click();
  return { made, box, calls, drafts, button, fields: () => box.querySelectorAll("textarea") };
}

test("the fixed template writes a plain SKILL.md and leaves an empty part out", async () => {
  const { skillText } = await load;
  const form = { name: '태그 "확인"', use: "배포할 때", avoid: "문서만 고칠 때", steps: "태그를 본다\n\n배포한다" };
  assert.equal(skillText(form, same), '---\nname: "태그 \\"확인\\""\ndescription: "배포할 때"\n---\n\n# 태그 "확인"\n\n## 언제 쓰나요\n\n- 배포할 때\n\n## 쓰지 않을 때\n\n- 문서만 고칠 때\n\n## 할 일\n\n1. 태그를 본다\n2. 배포한다\n');
  assert.doesNotMatch(skillText({ ...form, avoid: " " }, same), /쓰지 않을 때/);
});

test("the name is a whole phrase, or ends after a whole word", async () => {
  const { nameFrom } = await load;
  assert.equal(nameFrom("배포 전에 태그를 확인한다."), "배포 전에 태그를 확인한다");
  assert.equal(nameFrom("Orbit 백엔드는 Postgres 하나로 두고, 검색도 Postgres 전문 검색으로 시작한다."), "Orbit 백엔드는 Postgres 하나로 두고");
  assert.equal(nameFrom("Run v1.2 checks. Then tag."), "Run v1.2 checks");
  assert.equal(nameFrom("abcde ".repeat(20)), "abcde abcde abcde abcde abcde abcde");
  assert.equal(nameFrom("記".repeat(50)).length, 40);
});

test("when to use it comes from the memory's own words, or stays empty", async () => {
  const { whenFrom } = await load;
  for (const [text, want] of [
    ["Orbit 배포 전에는 스테이징에서 결제 흐름을 본다.", "Orbit 배포 전에"], ["보고서를 쓸 때는 결론부터 쓴다.", "보고서를 쓸 때"],
    ["짧게 쓰고, 테스트가 실패하면 로그부터 본다.", "테스트가 실패하면"], ["Check the tag before deploying to production.", "Before deploying to production"],
    ["When the build fails, read the log first.", "When the build fails"], ["Orbit 백엔드는 Postgres 하나로 둔다.", "Orbit 백엔드 관련 일을 할 때"],
    ["새로 배포하는 서버를 쓴다.", ""], ["Orbit 화면은 어둡게 둔다.", "Orbit 화면 관련 일을 할 때"], ["결론부터 쓴다", ""], ["Use tabs", ""], ["", ""]
  ]) assert.equal(whenFrom(text), want, text);
});

test("the id follows the name and fits the server's limit", async () => {
  const { skillId } = await load;
  assert.equal(skillId(' 태그 "확인" V2. '), "from-memory/태그-확인-v2");
  assert.ok(new TextEncoder().encode(skillId("가".repeat(100))).length <= 256);
  assert.notEqual(skillId("a"), skillId("b"));
});

test("the request names the memories at their revisions and fills every field the server requires", async () => {
  const { importBody, skillText } = await load;
  const form = { name: "이름", use: "배포할 때", avoid: "", steps: "본다" }, body = importBody(scope, "from-memory/a", form, [memory, { id: "m2", revision: 1 }], same);
  assert.deepEqual(body.memories, [{ collection: "memories", id: "m1", revision: 4 }, { collection: "memories", id: "m2", revision: 1 }]);
  assert.equal(body.path, "from-memory/a/SKILL.md");
  assert.equal(body.content, skillText(form, same));
  // SkillAnalysis and validAnalysis in internal/memory/structured.go
  assert.deepEqual(Object.keys(body.analysis).sort(), ["agents", "apis", "avoid_when", "conflicts", "content_hash", "dependencies", "description", "environments", "evaluation_stats", "example_requests", "external_transfer",
    "failure_types", "input_format", "irreversible_actions", "name", "output_format", "permissions", "problem", "reads", "secret_names", "skill_id", "source_file", "source_path", "success_criteria", "tools", "use_when", "verification", "version", "writes"]);
  for (const k of ["name", "description", "problem", "input_format", "output_format"]) assert.ok(body.analysis[k], k);
  for (const k of ["use_when", "success_criteria", "verification"]) assert.ok(body.analysis[k].length, k);
});

test("only a person sees it, and only on an active memory of this space", async () => {
  assert.equal((await open({ role: "agent" })).made, null);
  assert.equal((await open({ m: { ...memory, status: "archived" } })).made, null);
  assert.equal((await open({ m: { ...memory, conflict_id: "c1" } })).made, null);
  assert.equal((await open({ m: { ...memory, scope: { ...scope, agent_id: "codex" } } })).made, null);
});

test("another memory is added and taken out, then the draft is saved and leads to its review", async () => {
  const other = { id: "m2", revision: 2, text: "되돌릴 방법을 적는다", status: "active", scope };
  const f = await open({ answer: { "/v1/memories/query": { items: [memory, other, { ...other, id: "m3", status: "expired" }] }, "/v1/skills/import": { skill: { id: "from-memory/made" }, record: { id: "v2", status: "candidate" } } } });
  const steps = () => f.fields()[2].value;
  assert.equal(steps(), memory.text);
  await f.button("찾기").click(); await dom.flush();
  assert.equal(f.box.querySelectorAll(".mem-skill-row").length, 1, "not itself, not one out of use");
  await f.button("넣기").click();
  assert.equal(steps(), `${memory.text}\n${other.text}`);
  await f.button("빼기").click();
  assert.equal(steps(), memory.text);
  await f.button("찾기").click(); await dom.flush(); await f.button("넣기").click();
  await f.button("스킬로 저장").click(); await dom.flush();
  const [path, body] = f.calls.at(-1);
  assert.equal(path, "/v1/skills/import");
  assert.deepEqual(body.memories.map((m) => m.id), ["m1", "m2"]);
  assert.match(f.box.textContent, /승인하기 전에는 에이전트가 쓰지 않아요/);
  await f.button("검토하러 가기").click();
  assert.deepEqual(f.drafts, [{ id: "from-memory/made", name: "배포 전에 태그를 확인한다", version: "v2", active: false }]);
});

test("a new skill is in use at once and links to its own page", async () => {
  const f = await open({ answer: { "/v1/skills/import": { skill: { id: "from-memory/made" }, record: { id: "v1", status: "active" } } } });
  assert.equal(f.box.querySelector("details").open, true, "the text being approved is in sight");
  assert.ok(f.box.querySelector("[data-sync-dirty]"), "a refresh of the lists leaves an open form alone");
  assert.equal(f.fields()[0].value, "배포 전에");
  assert.equal(f.fields()[1].value, "");
  await f.button("스킬로 저장").click(); await dom.flush();
  assert.equal(f.calls[0][1].skill_id, "from-memory/배포-전에-태그를-확인한다");
  assert.match(f.box.textContent, /이제 에이전트가 쓸 수 있어요/);
  assert.equal(f.button("검토하러 가기"), undefined);
  await f.button("이 스킬 보기").click();
  assert.deepEqual(f.drafts, [{ id: "from-memory/made", name: "배포 전에 태그를 확인한다", version: "v1", active: true }]);
});

test("a memory that names no occasion asks for one before it is saved", async () => {
  const f = await open({ m: { ...memory, text: "결론부터 쓴다" } });
  assert.equal(f.fields()[0].value, "");
  await f.button("스킬로 저장").click();
  assert.match(f.box.textContent, /언제 쓰는 스킬인지 적어 주세요/);
  assert.equal(f.calls.length, 0);
});

test("a taken id says so and another name goes to another id", async () => {
  const f = await open({ answer: { "/v1/skills/import": Object.assign(new Error("skill_id_taken"), { code: "skill_id_taken" }) } });
  await f.button("스킬로 저장").click(); await dom.flush();
  assert.match(f.box.textContent, /다른 공간에 같은 이름의 스킬이 있어요/);
  f.box.querySelectorAll("input")[0].value = "태그 확인";
  await f.button("스킬로 저장").click(); await dom.flush();
  assert.equal(f.calls[1][1].skill_id, "from-memory/태그-확인");
});

test("a refused save keeps what was typed, and a retry goes to the same skill", async () => {
  const f = await open({ answer: { "/v1/skills/import": new Error("memory_not_active") } });
  f.fields()[2].value = "내가 고친 말";
  await f.button("스킬로 저장").click(); await dom.flush();
  assert.match(f.box.textContent, /저장하지 못했어요 \(지금 쓰는 기억만 넣을 수 있어요\)/);
  assert.equal(f.fields()[2].value, "내가 고친 말");
  await f.button("스킬로 저장").click(); await dom.flush();
  assert.equal(f.calls[0][1].skill_id, f.calls[1][1].skill_id);
  f.fields()[2].value = " ";
  await f.button("스킬로 저장").click();
  assert.equal(f.calls.length, 2, "an empty form is not sent");
});
