// 스킬 (modules/skillViews.mjs): checks, the list and its filters, staged agent changes, the detail and the in-view pages.
const test = require("node:test");
const assert = require("node:assert/strict");
require("./keep.js"); // the shared stale-reply and redraw guards the screens use
require("./failure.js"); // the words of a failed request
const { createDocument, house, flush } = require("./testdata/views-dom.js");
const mod = import("./modules/skillViews.mjs");

test("repository paths and default-branch file comparisons use the selected source", async () => {
  const { skillInRepo } = await mod;
  assert.equal(skillInRepo("C:\\Users\\Me\\Repo\\A\\SKILL.md", "c:/users/me/repo"), true);
  assert.equal(skillInRepo("/archive/other/repo/A/SKILL.md", "/repo"), false);
  const { compareSkillFile } = await import("./modules/skillFileVersion.mjs");
  const get = async url => {
    assert.equal(url, "https://api.github.com/repos/org/repo/contents/examples/SKILL.md");
    return { ok: true, json: async () => ({ type: "file", encoding: "base64", size: 3, content: "YWJj" }) };
  };
  const file = "org/repo/examples/SKILL.md", hash = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad";
  assert.equal(await compareSkillFile(file, hash, get), true);
  assert.equal(await compareSkillFile(file, "0".repeat(64), get), false);
  await assert.rejects(compareSkillFile("org/repo/../SKILL.md", hash, get), /형식/);
  await assert.rejects(compareSkillFile(file, hash, async () => ({ok:false,status:404})), /404/);
});

const AGENTS = [["claude_code", "Claude Code", "cc"], ["codex", "Codex", "cx"], ["gemini", "Gemini", "gm"]];

test("GitHub version checks keep Korean names, spaces and URL punctuation in their file segment", async () => {
  const { compareSkillFile } = await import("./modules/skillFileVersion.mjs");
  const folder = "한국어 초안 #1?100%";
  const expected = "https://api.github.com/repos/example/skills/contents/" + encodeURIComponent(folder) + "/SKILL.md";
  const get = async url => {
    assert.equal(url, expected);
    return { ok: true, json: async () => ({ type: "file", encoding: "base64", size: 0, content: "" }) };
  };
  assert.equal(await compareSkillFile("example/skills/" + folder + "/SKILL.md", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", get), true);
  for (const path of ["example/../x/SKILL.md", "example/skills//SKILL.md", "example/skills/a\\b/SKILL.md"]) {
    await assert.rejects(compareSkillFile(path, "0".repeat(64), get), /형식/);
  }
});

function setup({ skills = [], snapshot = {}, handler, wide = true } = {}) {
  const doc = createDocument();
  globalThis.document = doc;
  const chats = [];
  globalThis.window = { matchMedia: () => ({ matches: wide }), ArkismAIChat: { button: (o) => { chats.push(o); return doc.createElement("button"); } } };
  const h = house(doc);
  for (const id of ["app", "head-actions", "controls", "chips", "stats", "table", "title-count", "change-count", "change-text"]) doc.body.append(Object.assign(h.el("div"), { id }));
  doc.body.append(Object.assign(h.el("input"), { id: "search" }));
  doc.body.append(Object.assign(h.el("div"), { id: "change-bar" }));
  for (const id of ["change-apply", "change-revert"]) doc.body.append(Object.assign(h.el("button"), { id }));
  const calls = [], notices = [], log = [], keys = {};
  const state = { skillSort: "used", skillDir: 0, skillTab: "all", skillCat: "all", skillModel: "", selected: null, query: "", skillLimit: 0, view: "skills", scope: { project_id: "p" },
    pending: new Map(), openCopies: new Set(), versions: new Map(), versionsDone: true, data: { skills, skillUse: new Map(), tools: { skill_checks: [], skill_updates: [], requests: [] } } };
  const snap = { items: skills, total: skills.length, facets: {}, error: null, loading: false, cursor: "", ...snapshot };
  const records = () => state.data.skills;
  const deps = {
    ...h, state, generation: 1, TRASH_KEY: "trash",
    shownAgents: () => AGENTS, skillAgents: () => AGENTS,
    segment: (tabs, cur, pick) => { const w = h.el("div", "segment"); for (const [k, l, n] of tabs) { const b = h.el("button", `tab${k === cur ? " active" : ""}`, n === undefined ? l : `${l}${n}`); b.addEventListener("click", () => pick(k)); w.append(b); } return w; },
    loadAll: () => log.push("loadAll"), compareCatalog: () => log.push("compare"), barActions: () => [h.button("설치")],
    store: (k, v) => log.push(["store", k, v]), render: (x) => log.push(["render", x]), renderDetail: () => log.push("detail"),
    catalogQuery: { deferSkillSearch: () => {}, record: (id) => records().find((x) => `skill:${x.id}` === id) || null, ensure: (c) => log.push(["ensure", c]), snapshot: () => snap, more: async (c) => { log.push(["more", c]); if (snap.moreFails) throw new Error("x"); }, refreshVisible: async () => log.push("refresh") },
    trashed: () => state.trash || [],
    pages: { categoryOf: (sk) => (sk.category ? { name: sk.category } : null), prefs: { categories: [] } },
    go: (...a) => log.push(["go", ...a]), agentName: (k) => Object.fromEntries(AGENTS.map(([a, n]) => [a, n]))[k] || "",
    agentLogo: (logo, n) => Object.assign(h.el("img", "logo"), { title: n }),
    row: (id, cls, parts, onOpen) => { const r = h.el("div", `row ${cls}`.trim()); r.dataset.id = id; r.append(...parts); r.addEventListener("click", () => { state.selected = id; onOpen(); }); return r; },
    virtualList: { mount: ({ container, items, row }) => { container.append(...items.map(row)); log.push(["mount", items.length]); } },
    setSkillStatus: async (sk, st) => { if (state.restoreFails) throw new Error("locked"); log.push(["status", sk.id, st]); },
    writeKey: (k, v) => { keys[k] = v; }, readKey: (k, d) => keys[k] ?? d,
    collectionPaging: { read: async () => { if (state.readFails) throw new Error("r"); return state.data.skills; } },
    loadTrash: async () => [],
    notice: (t) => notices.push(t),
    detailShell: (t) => { const panel = h.el("aside", "panel"), b = h.el("div", "detail"); b.heading = t; panel.append(h.el("button", "detail-close"), b); doc.body.append(panel); return b; },
    crew: { explainSkill: async (sk, q, talk) => `${sk.version_id} ${q} ${talk.length}`, skillExperts: (sk) => (sk.experts ? h.el("section", "experts") : null) },
    ago: () => "방금", repoOf: (sk) => sk.repo || null,
    updateSkills: (u) => log.push(["update", u.length]), checkSkillRepo: (r) => log.push(["check", r.repo]),
    confirmBatch: (list, fn) => { log.push(["confirm", list.length]); fn(); }, trashSkills: (list) => log.push(["trash", list.map((x) => x.id)]),
    checksSection: () => h.el("section", "checks"), facts: (rows) => h.el("dl", "facts", rows.map((r) => r.join(":")).join(",")),
    pcLink: (k) => Object.assign(h.el("span", "pc"), { title: `PC ${k}` }), pcLegend: () => h.el("p", "legend"),
    query: () => "q=1",
    pageBack: (label, fn) => { const b = h.el("button", "page-back", label); b.addEventListener("click", fn); doc.body.prepend(b); },
    catalog: { installPage: (side, alive) => { side.append("설치 안내"); const m = h.el("div", "install"); m.alive = alive; return m; } },
    skillGenerate: () => h.el("details", "generate"), skillImprove: { status: () => h.el("div", "better-status"), page: () => h.el("div", "better-page") }, skillReview: (sk, part, side) => Object.assign(h.el("details", `review-${part}`), { version: side.version }),
    request: async (path, opt) => { const body = opt?.body && JSON.parse(opt.body); calls.push([path, body]); return handler ? handler(path, body) : {}; },
  };
  return { doc, h, deps, state, snap, calls, notices, log, keys, chats };
}
async function views(o) { const s = setup(o); const { createSkillViews } = await mod; s.v = createSkillViews(s.deps); return s; }
const btn = (root, label) => root.querySelectorAll("button").find((b) => b.textContent.includes(label));
const SK = (id, x = {}) => ({ id, name: id, version_id: `v-${id}`, revision: 1, status: "active", description: "", source_path: `/home/u/.claude/skills/${id}/SKILL.md`, ...x });

test("an earlier version opens the page that brings it back; the version in use does not", async () => {
  const sha = (x) => require("node:crypto").createHash("sha256").update(x).digest("hex"), ids = ["skill-" + sha("1"), "skill-" + sha("2")];
  const scope = { project_id: "p" }, text = JSON.stringify({ content_hash: sha("same") }), sk = SK("a", { active_version: ids[1], version_history: ids });
  const s = await views({ skills: [sk], handler: (path, body) => {
    if (path.startsWith("/v1/skills/a?")) return { id: "a", scope, active_version: ids[1], version_history: ids };
    if (path === "/v1/skills/resolve") return { items: body.refs.map((ref) => { const i = ref.endsWith("@1") ? 0 : 1; return { ref, skill_id: "a", resolved_version: i + 1, version_id: ids[i], content_hash: sha("same"), instructions: "same" }; }) };
    const i = ids.findIndex((id) => path.startsWith(`/v1/skill_versions/${id}?`));
    return i < 0 ? {} : { id: ids[i], skill_id: "a", scope, status: i ? "active" : "superseded", text, content_hash: sha(text) };
  } });
  s.state.selected = "skill:a";
  await s.v.skillDetailV4(sk);
  const versions = s.doc.querySelector(".skill-selection-compare");
  versions.open = true; await versions.fire("toggle");
  const pick = versions.querySelector("select");
  assert.equal(pick.value, "0"); // the one before the version in use
  const back = btn(versions, "이 버전으로 되돌리기");
  pick.value = "1"; await pick.fire("change");
  assert.ok(!btn(versions, "이 버전으로 되돌리기"));
  back.click();
  assert.deepEqual(s.state.skillPage, { kind: "improve", id: "a", step: 2, version: ids[0] });
});

test("a finding names its line, or only the file when no line is known", async () => {
  const { v } = await views();
  assert.equal(v.findingText("remote_exec · curl_pipe_shell · CRITICAL · scripts/run.sh:4"), "인터넷에서 받은 코드를 바로 실행해요 · scripts/run.sh 4번째 줄 · 심각도 아주 높음");
  assert.equal(v.findingText("secret · withheld_file · HIGH · .env:0"), "키나 토큰 같은 비밀값이 그대로 적혀 있어요 · .env · 심각도 높음");
});

test("checks: derived analysis, host scans, verdict order and finding text", async () => {
  const s = await views();
  const sk = SK("a");
  assert.equal(s.v.skillChecks(sk), null);
  s.state.versions.set("v-a", null);
  assert.equal(s.v.skillChecks(sk).security.label, "확인 못 함");
  s.state.versions.set("v-a", { validation_id: "x", analysis: { problem: "p", use_when: ["a"], avoid_when: [], output_format: " ", irreversible_actions: ["rm"], external_transfer: true, secret_names: ["TOKEN"] }, inspection: { redacted: true, personal_data: true } });
  const c = s.v.skillChecks(sk);
  assert.equal(c.quality.label, "설명 충실도");
  assert.equal(c.quality.score, 33);
  assert.equal(c.quality.grade, "F");
  assert.equal(c.security.cls, "bad");
  assert.equal(c.security.reasons.length, 5);
  assert.equal(c.validated, true);
  for (const [parts, grade] of [[6, "A"], [5, "B"], [4, "C"], [3, "D"]]) {
    const a = Object.fromEntries(["problem", "use_when", "avoid_when", "output_format", "success_criteria", "verification"].slice(0, parts).map((k) => [k, "x"]));
    s.state.versions.set("v-a", { analysis: a });
    assert.equal(s.v.skillChecks(sk).quality.grade, grade);
  }
  s.state.data.tools.skill_checks = [
    { name: "a", verdict: "SAFE", quality_score: 80 },
    { name: "a", verdict: "CAUTION", quality_score: 50.4, quality_grade: "C", top_findings: ["secret · HIGH · run.sh:12"], findings: 3, risk_score: 4 },
    { name: "a", quality_score: 90 },
    { name: "b", verdict: "DO_NOT_INSTALL" },
  ];
  const h = s.v.skillChecks(sk);
  assert.equal(h.source, "host");
  assert.deepEqual(h.quality, { label: "동명 폴더 검사", score: 50, grade: "C", cls: "warn", missing: ["결과 형식", "성공 기준", "확인 방법"] });
  assert.equal(h.securitySourceLabel, "동명 폴더 보안");
  s.state.data.tools.skill_checks[1].path = "~/.claude/skills/a";
  assert.equal(s.v.skillChecks(sk).quality.label, "폴더 검사");
  assert.equal(s.v.skillChecks(sk).securitySourceLabel, "보안");
  assert.equal(s.v.skillChecks({ ...sk, source_path: "/home/u/staging/a/SKILL.md" }).quality.label, "동명 폴더 검사");
  assert.deepEqual(h.security.reasons, ["secret · HIGH · run.sh:12", "발견 3건"]);
  assert.equal(s.v.skillChecks(SK("b")).security.cls, "bad");
  s.state.data.tools.skill_checks = [{ name: "c", verdict: "SAFE" }, { name: "c", quality_score: 10 }];
  assert.equal(s.v.skillChecks(SK("c")).security.reasons.length, 0);
  s.state.data.tools.skill_checks = [{ name: "d", verdict: "UNKNOWN" }];
  assert.equal(s.v.skillChecks(SK("d")).source, "app");
  assert.equal(s.v.findingText("plain"), "plain");
  assert.equal(s.v.findingText("secret · HIGH · run.sh:12"), "키나 토큰 같은 비밀값이 그대로 적혀 있어요 · run.sh 12번째 줄 · 심각도 높음");
  assert.equal(s.v.findingText("odd thing · info"), "odd thing · 참고");
  assert.deepEqual(s.v.compatOf({}), {});
  assert.equal(s.v.allowed({ skill_compatibility: { codex: "unsupported" } }, "codex"), false);
  assert.equal(s.v.allowed({ enabled_after_scan: [], skill_compatibility: { codex: "supported" } }, "codex"), false);
  assert.equal(s.v.allowed({ enabled_after_scan: ["codex"] }, "codex"), true);
  // A skill the server holds says why, although this computer has no scan of it; one a person approved does not.
  s.state.versions.set("v-held", { skill_security_check: { verdict: "DO_NOT_INSTALL", top_findings: ["destructive · CRITICAL · SKILL.md:7"] } });
  assert.deepEqual(s.v.skillChecks(SK("held", { enabled_after_scan: [] })).security, { label: "위험", cls: "bad", reasons: ["destructive · CRITICAL · SKILL.md:7"] });
  assert.notEqual(s.v.skillChecks(SK("held")).security.cls, "bad");
});

// Nothing noticed at import is not a passed check: the skill says it was not checked until its files were.
test("checks: a skill no scan has read says so, and its open detail asks the server to check the files", async () => {
  const check = (verdict, findings = []) => ({ version_id: "v-a", verdict, findings, unread_files: [], risk_score: findings.length * 25 });
  const script = { category: "remote_exec", pattern: "curl_pipe_shell", severity: "HIGH", file: "scripts/get.sh", line: 2 };
  const open = async (answer, extra = {}) => {
    const sk = SK("a", extra);
    const s = await views({ skills: [sk], handler: (path) => (path.includes("/check?") ? (answer instanceof Error ? Promise.reject(answer) : answer) : path.startsWith("/v1/skill_versions/") ? { id: "v-a", skill_id: "a", analysis: { problem: "p" } } : {}) });
    s.state.versions.set("v-a", { id: "v-a", analysis: { problem: "p" } });
    s.state.selected = "skill:a";
    assert.deepEqual(s.v.skillChecks(sk).security, { label: "아직 검사 안 함", cls: "off", reasons: [] });
    s.v.renderSkills();
    const badges = () => s.doc.querySelector("#table .v4s-row").querySelectorAll(".v4s-badge").map((x) => x.textContent);
    assert.deepEqual(badges(), []);
    await s.v.skillDetailV4(sk);
    s.badges = badges();
    s.sk = sk; s.detail = s.doc.querySelector(".detail");
    s.pill = s.detail.querySelectorAll(".v4s-pill").find((x) => x.textContent.startsWith("보안"));
    return s;
  };
  const old = await open(new Error("404"));
  assert.equal(old.pill.textContent, "보안 아직 검사 안 함");
  assert.equal(old.pill.className, "v4s-pill muted");
  assert.doesNotMatch(old.detail.textContent, /통과/);
  const safe = await open(check("SAFE"));
  assert.equal(safe.pill.textContent, "보안 통과");
  assert.equal(safe.detail.querySelectorAll(".v4s-why").length, 0);
  assert.equal(safe.v.skillChecks(safe.sk).security.cls, "ok");
  assert.deepEqual(safe.badges, []);
  const careful = await open(check("CAUTION", [script]));
  assert.equal(careful.pill.textContent, "보안 주의");
  assert.match(careful.detail.querySelector(".v4s-why").textContent, /인터넷에서 받은 코드를 바로 실행해요 · scripts\/get\.sh 2번째 줄/);
  // Dangerous but in use from before: agents still get it, so the card must not claim it is held back.
  const bad = await open(check("DO_NOT_INSTALL", [{ ...script, category: "destructive", severity: "CRITICAL" }]));
  assert.match(bad.detail.querySelector(".v4s-why").textContent, /보안 위험.*지금도 쓸 수 있어요/);
  assert.doesNotMatch(bad.detail.textContent, /추천하지 않아요/);
  assert.equal(bad.detail.querySelectorAll(".v4s-why").length, 1);
  assert.deepEqual([careful.badges, bad.badges], [["보안 주의"], ["보안 위험"]], "the row in the list learns it at once");
  // The scan of its own folder already spoke: no second check.
  const sk = SK("a");
  const scanned = await views({ skills: [sk], handler: () => ({}) });
  scanned.state.data.tools.skill_checks = [{ name: "a", verdict: "SAFE", path: "~/.claude/skills/a" }];
  scanned.state.selected = "skill:a";
  await scanned.v.skillDetailV4(sk);
  assert.equal(scanned.calls.filter(([path]) => path.includes("/check?")).length, 0);
  // Only a folder of the same name was scanned: the worse of that and the stored files counts.
  const twin = await views({ skills: [sk], handler: (path) => (path.includes("/check?") ? check("SAFE") : {}) });
  twin.state.data.tools.skill_checks = [{ name: "a", verdict: "CAUTION", path: "~/other/a" }];
  twin.state.selected = "skill:a";
  await twin.v.skillDetailV4(sk);
  assert.equal(twin.v.skillChecks(sk).security.label, "주의");
  assert.equal(twin.v.skillChecks(sk).securitySourceLabel, "동명 폴더 보안");
});

test("list: filters, sort, copies, categories and the footer", async () => {
  const skills = [
    SK("alpha", { category: "개발", description: "첫 문장이다. 둘째 문장.", skill_compatibility: { codex: "unsupported" }, updated_at: "2026-10-01" }),
    SK("beta", { source_path: "C:\\x\\plugins\\beta\\SKILL.md", updated_at: "2026-10-03" }),
    SK("beta", { id: "beta2", source_path: "/x/codex/beta/SKILL.md" }),
    SK("gamma", { status: "deprecated" }),
    SK("delta", { source_path: "/home/u/repo/tools/delta/SKILL.md" }),
  ];
  const s = await views({ skills, snapshot: { total: 120, cursor: "next", facets: { agents: {claude_code: 115, codex: 97, gemini: 68}, categories: { dev: 2, "": 1 } } } });
  s.state.data.skillUse = new Map([["alpha", { count: 5, last_used_at: "2026-10-02" }], ["beta", { count: 1, last_used_at: "2026-10-05" }]]);
  s.state.versions.set("v-alpha", { analysis: { problem: "x" }, inspection: { personal_data: true } });
  s.state.data.tools.skill_updates = [{ name: "delta", repo: "~/repo/tools", to: "2.0" }];
  s.deps.pages.prefs.categories = [{ id: "dev", name: "개발" }, { id: "ops", name: "운영" }];
  s.state.skillModel = "!zzz";
  s.v.renderSkills();
  assert.equal(s.state.skillModel, "");
  assert.equal(s.doc.querySelector("#title-count").textContent, "120개");
  assert.equal(s.doc.querySelector("#controls .v4s-attn"), null, "a row carries its own badge; 필터 › 상태 lists them");
  // 필터 ⌄: one button opens grouped chips; counts stay, 0 is hidden; the picked chip is marked active.
  assert.equal(s.doc.querySelectorAll("#head-actions select").length, 0);
  assert.equal(s.doc.querySelectorAll("#chips .chip").length, 0);
  const bar = s.doc.querySelector("#head-actions .v4s-bar");
  assert.deepEqual(bar.querySelectorAll(".btn").map((b) => b.textContent), ["설치"]);
  const open = () => { const b = s.doc.querySelector(".v4s-filter-btn"); if (b.getAttribute("aria-expanded") !== "true") b.click(); return s.doc.querySelector(".v4s-pop"); };
  let pop = open();
  const group = (title) => pop.querySelectorAll(".v4s-pop-group").find((g) => g.querySelector("h4").textContent === title);
  assert.deepEqual(pop.querySelectorAll("h4").map((x) => x.textContent), ["카테고리", "상태", "에이전트", "정렬"]);
  assert.deepEqual(group("카테고리").querySelectorAll(".chip").map((c) => c.textContent), ["전체3", "개발2", "분류 안 됨1"]);
  assert.deepEqual(group("상태").querySelectorAll(".chip").map((c) => c.textContent), ["전체", "일부 에이전트에서 꺼짐", "안 씀", "보안 주의", "업데이트 있음", "플러그인에 든 스킬"]);
  assert.equal(group("상태").querySelector(".chip.active").textContent, "전체");
  assert.equal(group("정렬").querySelector(".chip.active").textContent, "많이 쓴 순 ↓");
  assert.equal(group("정렬").querySelector(".chip.active").firstChild.textContent, "많이 쓴 순", "the arrow is a piece of its own, so the words are translated");
  btn(group("정렬"), "이름 순").click();
  assert.equal(s.state.skillSort, "name");
  assert.equal(s.state.skillDir, 0);
  // 에이전트: one chip per agent with its logo, counting the skills it can use; no toggle until one is picked.
  assert.deepEqual(group("에이전트").querySelectorAll(".chip").map((c) => c.textContent), ["모든 에이전트", "Claude Code115", "Codex97", "Gemini68"]);
  assert.equal(group("에이전트").querySelectorAll(".chip img").length, 3);
  assert.equal(group("에이전트").querySelector(".segment"), null);
  btn(group("에이전트"), "Codex").click();
  assert.equal(s.state.skillModel, "codex");
  s.v.renderSkills(); pop = s.doc.querySelector(".v4s-pop");
  const seg = group("에이전트").querySelector(".segment");
  assert.deepEqual(seg.querySelectorAll(".tab").map((b) => b.textContent), ["쓰는 스킬", "못 쓰는 스킬"]);
  btn(seg, "못 쓰는 스킬").click();
  assert.equal(s.state.skillModel, "!codex");
  s.v.renderSkills(); pop = s.doc.querySelector(".v4s-pop");
  assert.match(group("에이전트").querySelector(".chip.active").textContent, /Codex/); // the agent stays picked
  btn(group("에이전트").querySelector(".segment"), "쓰는 스킬").click();
  assert.equal(s.state.skillModel, "codex");
  btn(group("에이전트"), "Claude Code").click();
  s.v.renderSkills(); pop = s.doc.querySelector(".v4s-pop");
  // A server page of supported skills cannot tell us whether unsupported skills exist.
  btn(group("에이전트").querySelector(".segment"), "못 쓰는 스킬").click();
  assert.equal(s.state.skillModel, "!claude_code");
  s.state.skillModel = "codex";
  btn(group("카테고리"), "개발").click();
  assert.equal(s.state.skillCat, "dev");
  // A re-render keeps the bubble open and counts what is set; the picked sort flips on a second pick.
  s.v.renderSkills();
  pop = s.doc.querySelector(".v4s-pop");
  assert.ok(pop);
  assert.match(s.doc.querySelector(".v4s-filter-btn").textContent, /필터2/);
  btn(group("정렬"), "이름 순").click();
  assert.equal(s.state.skillDir, -1);
  const rows = s.doc.querySelectorAll("#table .v4s-row");
  assert.equal(rows.length, 4);
  assert.match(rows[0].textContent, /^첫 문장이다\.alpha/);
  assert.match(rows[0].textContent, /보안 주의/);
  assert.match(rows[0].textContent, /5번/);
  assert.match(rows[3].textContent, /업데이트 있음/);
  assert.equal(s.state.selected, null); // nothing opens until a row is clicked (the detail is a popup)
  const copy = btn(rows[1], "같은 이름 2개");
  copy.click();
  assert.ok(s.state.openCopies.has("beta"));
  s.v.renderSkills();
  const opened = s.doc.querySelectorAll("#table .v4s-row");
  assert.equal(opened.length, 5);
  assert.ok(opened[2].classList.contains("copy"));
  assert.match(opened[2].textContent, /\/x\/codex\/beta\/SKILL\.md/);
  btn(opened[1], "같은 이름 2개").click();
  assert.equal(s.state.openCopies.has("beta"), false);
  // Footer: more loads the next server page.
  const foot = s.doc.querySelector("#table .v4s-foot");
  assert.ok(foot);
  await foot.querySelector("button").click();
  assert.ok(s.log.some((x) => x[0] === "more"));
  // Each sort key orders without error.
  for (const k of ["recent", "updated", "quality", "security", "agents", "unknown"]) { s.state.skillSort = k; s.state.skillDir = 0; s.v.renderSkills(); }
  s.state.openCopies.add("beta");
  s.state.skillSort = "quality"; s.v.renderSkills();
});

test("list: no usage yet, no categories, empty, search empty, failed first page and retry", async () => {
  const s = await views({ skills: [SK("a")], wide: false });
  s.state.data.skillUse = null; s.state.versionsDone = false;
  s.v.renderSkills();
  s.doc.querySelector(".v4s-filter-btn").click();
  assert.match(s.doc.querySelector(".v4s-pop").textContent, /안 씀…/);
  assert.doesNotMatch(s.doc.querySelector(".v4s-pop").textContent, /카테고리/); // no categories: no empty group
  assert.match(s.doc.querySelector("#table").textContent, /…/);
  assert.equal(s.state.selected, null);
  assert.equal(s.doc.querySelector("#chips").children.length, 0);
  s.state.data.skillUse = new Map();
  s.deps.pages.prefs.categories = [{ id: "dev", name: "개발" }];
  s.snap.total = undefined;
  s.v.renderSkills();
  assert.match(s.doc.querySelector("#table .v4s-uses").textContent, /^기록 없음$/, "nothing was recorded: that is not 안 씀");
  s.state.data.skillUse = new Map([["a", { count: 0, last_used_at: "2026-01-02" }]]);
  s.v.renderSkills();
  assert.match(s.doc.querySelector("#table .v4s-uses").textContent, /^안 씀$/);
  assert.deepEqual(s.doc.querySelectorAll(".v4s-pop .v4s-pop-group")[0].querySelectorAll(".chip").map((c) => c.textContent), ["전체", "개발"]); // older server: no number rather than 0
  // The empty text waits for a loaded page, so a filter change does not flash it.
  s.snap.items = []; s.v.renderSkills();
  assert.doesNotMatch(s.doc.querySelector("#table").textContent, /조건에 맞는 스킬이 없어요/);
  s.snap.ready = true; s.v.renderSkills();
  assert.match(s.doc.querySelector("#table").textContent, /아직 스킬이 없어요/); // nothing filtered: the first-skill state
  btn(s.doc.querySelector("#table"), "스킬 설치").click();
  assert.deepEqual(s.state.skillPage, { kind: "install" });
  s.state.skillPage = null;
  s.state.skillCat = "dev"; s.v.renderSkills();
  assert.match(s.doc.querySelector("#table").textContent, /조건에 맞는 스킬이 없어요/);
  s.state.skillCat = "all";
  s.state.query = "x"; s.v.renderSkills();
  assert.match(s.doc.querySelector("#table").textContent, /검색과 맞는 스킬이 없어요/);
  s.snap.loading = true; s.snap.items = [SK("a")]; s.v.renderSkills();
  assert.match(s.doc.querySelector("#stats").textContent, /찾는 중/);
  s.snap.loading = false; s.snap.error = "x"; s.v.renderSkills();
  assert.match(s.doc.querySelector("#stats").textContent, /전체 목록을 불러오지 못했어요/);
  s.snap.items = []; s.state.skillTab = "trash"; s.snap.moreFails = true;
  s.v.renderSkills();
  assert.equal(s.doc.querySelector("#title-count").textContent, "");
  assert.deepEqual(s.log.find((x) => x[0] === "ensure" && x[1] === "skillTrash"), ["ensure", "skillTrash"]);
  btn(s.doc.querySelector("#table"), "다시 불러오기").click();
  await flush();
  assert.deepEqual(s.log.filter((x) => x[0] === "more").at(-1), ["more", "skillTrash"]);
  s.state.view = "home";
  btn(s.doc.querySelector("#table"), "다시 불러오기").click();
  await flush();
});

test("staged agent changes: chips, change bar, apply per skill, revert and failures", async () => {
  const skills = [SK("a", { skill_compatibility: { codex: "unsupported" } }), SK("b")];
  const s = await views({ skills, handler: (path) => {
    if (path.startsWith("/v1/skills/a?") || path.startsWith("/v1/skills/b?")) { if (s.state.applyFails) throw new Error("conflict"); return { revision: 4, status: "active", skill_compatibility: { gemini: "supported" } }; }
    return {};
  } });
  s.state.data.skillUse = new Map([["a", { count: 2, last_used_at: "x", by_runtime: { codex: 1, claude_code: 3, odd: 1 } }]]);
  s.state.selected = "skill:a";
  s.v.stage("a", "codex", "allow");
  assert.equal(s.state.pending.get("a|codex"), "allow");
  s.v.stage("a", "codex", "allow");
  assert.equal(s.state.pending.size, 0);
  s.v.stage("a", "claude_code", "allow");
  assert.equal(s.state.pending.size, 0);
  s.v.renderChangeBar();
  assert.equal(s.doc.querySelector("#change-bar").hidden, true);
  await s.v.skillDetailV4(skills[0]);
  const d = s.doc.querySelector(".detail");
  const chips = d.querySelectorAll(".v4s-agent");
  assert.match(chips[1].title, /Codex에서 못 써요 · 누르면 추가 예정 · PC codex/);
  chips[0].click(); chips[1].click();
  s.v.stage("b", "gemini", "block");
  s.v.renderChangeBar();
  assert.equal(s.doc.querySelector("#change-count").textContent, "바뀐 칸 3개");
  assert.equal(s.doc.querySelector("#change-text").textContent, "a → Claude Code에서 빼기 외 2개");
  await s.v.skillDetailV4(skills[0]);
  const d2 = s.doc.querySelectorAll(".detail")[1];
  assert.equal(d2.querySelector(".v4s-confirm"), null); // one apply bar: the change bar
  assert.match(d2.textContent, /적용을 눌러야 바뀌어요/);
  assert.match(d2.querySelectorAll(".v4s-agent")[0].title, /예정을 취소해요/);
  // until it is applied the detail says what is planned, not that it already is so
  assert.match(d2.textContent, /적용하면 \d개 에이전트가 이 스킬을 받아요/);
  assert.deepEqual([...d2.querySelectorAll(".v4s-agent")].slice(0, 2).map((x) => x.textContent), ["Claude Code끌 예정", "Codex켤 예정"]);
  assert.match(d2.textContent, /claude_code|Claude Code:3번/);
  // the switch stages every shown agent off, and then stages them all back on (pending for a empties).
  d2.querySelector(".v4s-switch .switch").click();
  assert.deepEqual([...s.state.pending].filter(([k]) => k.startsWith("a|")).map(([, w]) => w).every((w) => w === "block"), true);
  await s.v.skillDetailV4(skills[0]);
  const d3 = s.doc.querySelectorAll(".detail").at(-1);
  assert.match(d3.textContent, /적용하면 어느 에이전트도 받지 않아요/);
  assert.doesNotMatch(d3.textContent, /지금은 어느 에이전트도/);
  d3.querySelector(".v4s-switch .switch").click();
  assert.deepEqual([...s.state.pending.keys()].filter((k) => k.startsWith("a|")), ["a|codex"]);
  s.state.pending.delete("a|codex");
  assert.equal(s.state.pending.size, 1);
  s.v.renderChangeBar();
  assert.equal(s.doc.querySelector("#change-text").textContent, "b → Gemini에서 빼기");
  s.state.pending.set("zz|codex", "allow");
  s.state.pending.delete("b|gemini");
  s.v.renderChangeBar();
  assert.equal(s.doc.querySelector("#change-text").textContent, "zz → Codex에 추가");
  s.state.pending.clear();
  s.v.stage("a", "codex", "allow");
  s.v.stage("b", "gemini", "block");
  await s.doc.querySelector("#change-apply").click();
  await flush();
  const posts = s.calls.filter((c) => c[0].endsWith("/availability"));
  assert.deepEqual(posts.map((c) => c[1].compatibility), [{ gemini: "supported", codex: "supported" }, { gemini: "unsupported" }]);
  assert.equal(posts[0][1].expected_revision, 4);
  assert.match(s.notices.at(-1), /스킬 2개에 적용했어요/);
  assert.equal(s.state.pending.size, 0);
  s.v.stage("a", "codex", "allow");
  s.state.applyFails = true; s.state.readFails = true;
  await s.doc.querySelector("#change-apply").click();
  await flush();
  assert.match(s.notices.at(-1), /적용하지 못했어요 \(그사이 다른 곳에서 바뀌었어요\)/);
  assert.equal(s.state.pending.size, 1);
  s.doc.querySelector("#change-revert").click();
  assert.equal(s.state.pending.size, 0);
  s.state.view = "home"; s.v.stage("a", "codex", "allow"); s.v.renderChangeBar();
  assert.equal(s.doc.querySelector("#change-bar").hidden, true);
});

test("a double click on 적용 in a skill's detail sends one change", async () => {
  const s = await views({ skills: [SK("a", { skill_compatibility: { codex: "unsupported" } })] });
  s.v.stage("a", "codex", "allow");
  await s.v.skillDetailV4(s.state.data.skills[0]);
  const apply = btn(s.doc.querySelectorAll(".detail").at(-1), "적용");
  apply.click(); apply.click(); s.doc.querySelector("#change-apply").click();
  await flush(); await flush();
  assert.equal(s.calls.filter((c) => c[0].endsWith("/availability")).length, 1);
  assert.match(s.notices.at(-1), /스킬 1개에 적용했어요/);
  s.v.stage("a", "gemini", "block"); // and the next one goes out again
  await s.doc.querySelector("#change-apply").click(); await flush();
  assert.equal(s.calls.filter((c) => c[0].endsWith("/availability")).length, 2);
});

test("the foot of 필터 leads to the trash, and that list leads back to the skills", async () => {
  const s = await views({ skills: [SK("a")], snapshot: { ready: true } });
  const foot = () => { s.v.renderSkills(); if (!s.doc.querySelector(".v4s-pop-foot")) s.doc.querySelector(".v4s-filter-btn").click(); return s.doc.querySelector(".v4s-pop-foot"); };
  assert.ok(!btn(foot(), "휴지통"), "nothing in the trash, nothing to open");
  s.state.trash = [SK("old", { status: "deprecated" })];
  btn(foot(), "휴지통").click();
  assert.deepEqual(s.log.at(-1), ["go", "skills", "trash"]);
  assert.ok(!s.doc.querySelector(".page-back"));
  s.state.skillTab = "trash"; s.snap.items = s.state.trash;
  assert.ok(!btn(foot(), "휴지통"));
  assert.ok(!s.doc.querySelector(".v4s-filter-btn output"), "the trash is a list of its own, not a filter that is on");
  assert.equal(s.doc.querySelectorAll(".v4s-row").length, 1);
  s.doc.querySelector(".page-back").click();
  assert.deepEqual(s.log.at(-1), ["go", "skills", "all"]);
  s.snap.items = []; s.v.renderSkills();
  assert.match(s.doc.querySelector("#table").textContent, /휴지통이 비었어요/);
});

test("a planned switch is applied or taken back in the detail, for that skill alone, and an opened section stays open", async () => {
  const skills = [SK("a"), SK("b")];
  const s = await views({ skills, handler: (path) => (path.startsWith("/v1/skills/a?") ? { revision: 4, status: "active", skill_compatibility: {} } : {}) });
  const open = async (sk) => { s.state.selected = `skill:${sk.id}`; await s.v.skillDetailV4(sk); return s.doc.querySelectorAll(".detail").at(-1); };
  s.v.stage("b", "codex", "block");
  let d = await open(skills[0]);
  assert.ok(!btn(d, "되돌리기") && !btn(d, "적용"), "nothing is planned for this one");
  for (const sel of [".v4s-pick", ".v4s-rec"]) { d.querySelector(sel).open = true; d.querySelector(sel).fire("toggle"); }
  d.querySelectorAll(".v4s-agent")[1].click();
  d = await open(skills[0]);
  assert.deepEqual([d.querySelector(".v4s-pick").open, d.querySelector(".v4s-rec").open], [true, true]);
  btn(d, "되돌리기").click();
  assert.deepEqual([...s.state.pending.keys()], ["b|codex"]);
  d.querySelectorAll(".v4s-agent")[1].click();
  d = await open(skills[0]);
  await btn(d, "적용").click();
  await flush();
  assert.deepEqual(s.calls.filter(([path]) => path.endsWith("/availability")).map(([path, body]) => [path, body.compatibility]), [["/v1/skills/a/availability", { codex: "unsupported" }]]);
  assert.deepEqual([...s.state.pending.keys()], ["b|codex"]);
  d = await open(skills[1]);
  assert.ok(!d.querySelector(".v4s-pick").open && !d.querySelector(".v4s-rec").open, "another skill starts folded");
});

test("detail: security card, updates, repo check, experts, AI chat, version facts and the late analysis", async () => {
  const sk = SK("a", { description: "설명.", version: "1.0", version_history: [1, 2, 3], active_version: 3, experts: true, category: "개발", source_path: "/repo/a/SKILL.md" });
  const s = await views({ skills: [sk], handler: (path) => (path.startsWith("/v1/skill_versions/") ? s.analysis : {}) });
  s.state.data.skillUse = new Map();
  s.state.data.tools.skill_checks = [{ name: "a", verdict: "DO_NOT_INSTALL", quality_score: 95 }];
  s.state.data.tools.skill_updates = [{ name: "a", repo: "/repo", to: "2.0" }];
  s.state.selected = "skill:a";
  s.analysis = { analysis: { use_when: ["PR 리뷰"], tools: "gh" } };
  await s.v.skillDetailV4(sk);
  const d = s.doc.querySelector(".detail");
  assert.equal(d.heading, "개발");
  assert.match(d.textContent, /보안 위험 · 쓰지 않는 걸 권해요/);
  assert.match(d.textContent, /검사 도구가 구체적인 이유를 보내지 않았어요/);
  // A risky skill is paused for every agent until a person turns it on; that agent alone gets it after.
  assert.match(d.textContent, /직접 켜기 전까지 Arkism이 에이전트에게 추천하지 않아요/);
  assert.match(d.textContent, /보안 위험이라 멈춰 있어요/);
  assert.equal(s.v.allowed(sk, "claude_code"), false);
  assert.equal(s.v.allowed({ ...sk, skill_compatibility: { claude_code: "supported" } }, "claude_code"), true);
  assert.equal(s.v.allowed({ ...sk, skill_compatibility: { claude_code: "supported" } }, "codex"), false);
  assert.equal(d.querySelector(".v4s-switch .switch").getAttribute("aria-checked"), "false");
  assert.match(d.textContent, /폴더 검사 — · 95/);
  assert.match(d.textContent, /사용 기록 없음/);
  assert.match(d.querySelector(".v4s-more").textContent, /사용 기록이 없어요\. 안 썼거나, 에이전트가 기록을 남기지 않은 거예요\./);
  assert.match(d.textContent, /v1\.0 → v2\.0 있음/);
  assert.match(d.textContent, /이럴 때PR 리뷰/);
  assert.ok(d.querySelector(".experts"));
  btn(d, "업데이트 받기").click();
  assert.deepEqual(s.log.at(-1), ["update", 1]);
  // One AI button; its chat footer opens 개선하기.
  const chat = s.chats[0];
  assert.equal(chat.label, "AI 설명");
  assert.match(chat.greeting, /무엇이 궁금하세요\?\n/);
  assert.equal(chat.footer.label, "이 스킬 개선하기");
  chat.footer.onClick();
  assert.deepEqual(s.state.skillPage, { kind: "better", id: "a" });
  // 개선하기 in the last fold opens the same one-click page; the watch or the lesson hint sits under the chips.
  s.state.skillPage = null;
  btn(d.querySelector(".v4s-trash"), "개선하기").click();
  assert.deepEqual(s.state.skillPage, { kind: "better", id: "a" });
  assert.ok(d.querySelector(".v4s-head .better-status"));
  // 버전과 기록: 언제 쓰나요 comes before it, history opens the read-only version selector, 검사·사용 reveals the folded checks and usage.
  assert.ok(d.textContent.indexOf("언제 쓰나요") < d.textContent.indexOf("버전과 기록"));
  // What to say comes first; the records start folded, but a waiting update opens its section.
  assert.ok(d.textContent.indexOf("이렇게 말해 보세요") < d.textContent.indexOf("언제 쓰나요"));
  assert.equal(d.querySelector(".v4s-say-item span").textContent, "a 스킬로 도와줘");
  const folds = [...d.querySelectorAll(".v4s-fold")];
  assert.ok(folds.length >= 3);
  assert.ok(!d.querySelector(".v4s-rec").open);
  assert.equal(folds.find((x) => /원본 저장소와 버전/.test(x.textContent)).open, true);
  s.state.skillPage = null;
  btn(d, "지난 버전 2개 ›").click(); // three in the history, one of them in use
  assert.equal(s.state.skillPage, null);
  const versions = d.querySelector(".skill-selection-compare");
  assert.equal(versions.open, true);
  assert.equal(s.doc.activeElement, versions.querySelector("summary"));
  const more = d.querySelector(".v4s-more");
  assert.equal(more.hidden, true);
  assert.ok(more.querySelector(".checks") && more.querySelector(".legend"));
  btn(d, "품질·보안 검사, 에이전트별 사용 기록").click();
  assert.equal(more.hidden, false);
  assert.equal(btn(d, "품질·보안 검사").getAttribute("aria-expanded"), "true");
  btn(d, "품질·보안 검사").click();
  assert.equal(more.hidden, true);
  assert.ok(d.querySelector(".v4s-trash"));
  btn(d.querySelector(".v4s-trash"), "휴지통으로").click();
  assert.deepEqual(s.log.at(-1), ["trash", ["a"]]);
  assert.equal(chat.state, s.chats[0].state);
  assert.equal((await chat.ask("뭐야?", [])).say, "v-a 뭐야? 0");
  s.state.data.skills = [{ ...sk, version_id: "v-next" }]; // the list moved on while the detail is open: ask about the version agents use now
  assert.equal((await chat.ask("또?", [{ who: "me", text: "a" }, { who: "ai", text: "b" }])).say, "v-next 또? 2");
  // A repo to check (pending check shows 확인 중), a caution card, no analysis text.
  const r = SK("r", { repo: { repo: "/repo", remote: "git@x", behind: 2, checked_at: "x" }, version: "main" });
  s.state.data.tools.skill_checks = [{ name: "r", verdict: "CAUTION" }];
  s.state.data.tools.requests = [{ kind: "skill_check", name: "/repo", status: "pending" }];
  s.state.selected = "skill:r";
  s.analysis = {};
  await s.v.skillDetailV4(r);
  const d2 = s.doc.querySelectorAll(".detail")[1];
  assert.match(d2.textContent, /보안 주의 · 아래 내용을 확인해 주세요/);
  assert.match(d2.textContent, /main · 새 커밋 2개/);
  assert.equal(btn(d2, "확인 중…").disabled, true);
  assert.match(d2.textContent, /스킬 설명에 쓰는 때가 적혀 있지 않아요/);
  s.state.data.tools.requests = [];
  const latest = SK("l", { repo: { repo: "/r2" }, version: "3" });
  s.state.selected = "skill:l";
  await s.v.skillDetailV4(latest);
  const d3 = s.doc.querySelectorAll(".detail")[2];
  assert.match(d3.textContent, /v3/);
  assert.doesNotMatch(d3.textContent, /최신/);
  assert.ok(btn(d3, "지난 버전 보기 ›"));
  btn(d3, "업데이트 확인").click();
  assert.deepEqual(s.log.at(-1), ["check", "/r2"]);
  // A detail replaced before its analysis arrives leaves the rows alone.
  s.state.selected = "skill:other";
  await s.v.skillDetailV4(SK("q"));
  assert.match(s.doc.querySelectorAll(".detail")[3].textContent, /불러오는 중/);
  // Without usage data or a version, and no category.
  s.state.data.skillUse = null; s.state.data.tools = null;
  await s.v.skillDetailV4(SK("n", { version: "" }));
  assert.equal(s.doc.querySelectorAll(".detail")[4].heading, "분류 안 됨");
});

test("deprecated detail restores the skill, and restore failures are reported", async () => {
  const sk = SK("a", { status: "deprecated" });
  const s = await views({ skills: [sk] });
  s.keys.trash = [{ id: "a" }, { id: "b" }];
  await s.v.skillDetailV4(sk);
  const d = s.doc.querySelector(".detail");
  assert.match(d.textContent, /휴지통에 있어요/);
  assert.equal(s.chats.at(-1).footer, null);
  assert.equal(btn(d, "휴지통으로"), undefined);
  assert.equal(btn(d, "지난 버전"), undefined);
  btn(d, "되돌리기").click();
  await flush();
  assert.deepEqual(s.keys.trash, [{ id: "b" }]);
  assert.match(s.notices.at(-1), /a를 되돌렸어요/);
  s.state.restoreFails = true;
  btn(d, "되돌리기").click();
  await flush();
  assert.match(s.notices.at(-1), /되돌리지 못했어요 \(locked\)/);
});

test("detail offers the quoted phrases of the description as things to say", async () => {
  const sk = SK("a", { description: '사진을 만들 때 쓴다("내 얼굴로 바꿔줘", "나로 만들어줘").' });
  const s = await views({ skills: [sk] });
  await s.v.skillDetailV4(sk);
  const said = s.doc.querySelector(".detail");
  assert.deepEqual([...said.querySelectorAll(".v4s-say-item")].map((x) => x.querySelector("span").textContent), ["내 얼굴로 바꿔줘", "나로 만들어줘"]);
  assert.equal(said.querySelector("h2").textContent, "사진을 만들 때 쓴다.");
});

test("detail lists the skills a version needs and warns about the missing ones", async () => {
  const sk = SK("a", { dependencies: [{ skill_id: "ops/build", relation: "requires" }, { skill_id: "ops/lint", relation: "recommended" }], missing_dependencies: ["ops/lint"] });
  const s = await views({ skills: [sk] });
  await s.v.skillDetailV4(sk);
  const sec = [...s.doc.querySelectorAll(".v4s-sec")].find((x) => /필요한 스킬/.test(x.textContent));
  assert.ok(sec);
  assert.match(sec.textContent, /ops\/build[\s\S]*먼저 필요[\s\S]*ops\/lint[\s\S]*함께 쓰면 좋음 없음/);
  assert.match(sec.textContent, /이 공간에 없는 스킬 1개가 있어요/);
  const plain = await views({ skills: [SK("b")] });
  await plain.v.skillDetailV4(SK("b"));
  assert.equal([...plain.doc.querySelectorAll(".v4s-sec")].some((x) => /필요한 스킬/.test(x.textContent)), false);
});

test("detail exports the version as a zip, also from the trash, and reports a failure", async () => {
  const urls = [];
  const realURL = globalThis.URL;
  globalThis.URL = Object.assign(function () {}, { createObjectURL: (b) => { urls.push(b); return "blob:x"; }, revokeObjectURL: () => {} });
  try {
    const sk = SK("a", { status: "deprecated" });
    let fail = false;
    const s = await views({ skills: [sk], handler: (path) => {
      if (fail && path.includes("/zip")) throw new Error("x");
      return path.includes("/zip") ? { filename: "a.zip", content_base64: Buffer.from("PK zip").toString("base64") } : {};
    } });
    await s.v.skillDetailV4(sk);
    const d = s.doc.querySelector(".detail");
    btn(d.querySelector(".v4s-trash"), "zip으로 내보내기").click();
    await flush();
    assert.ok(s.calls.some(([p]) => p === "/v1/skill_versions/v-a/zip?q=1"));
    assert.equal(Buffer.from(await urls[0].arrayBuffer()).toString(), "PK zip");
    assert.equal(s.notices.at(-1), "a.zip 다운로드를 시작했어요.");
    fail = true;
    btn(d.querySelector(".v4s-trash"), "zip으로 내보내기").click();
    await flush();
    assert.match(s.notices.at(-1), /zip을 만들지 못했어요/);
  } finally { globalThis.URL = realURL; }
});

test("improve pages walk the four steps and their side text", async () => {
  const sk = SK("a", { version: "1" });
  const s = await views({ skills: [sk] });
  s.doc.querySelector("#table").scrollTop = 99;
  s.v.openSkillPage({ kind: "improve", id: "a", step: 0 });
  assert.equal(s.state.selected, "skill:a");
  assert.equal(s.doc.querySelector("#table").scrollTop, 0);
  s.v.renderSkills();
  assert.ok(s.doc.querySelector("#table .generate"));
  assert.equal(s.doc.querySelector("#table .generate").open, true);
  const steps = s.doc.querySelectorAll("#table .v4s-steps button");
  assert.equal(steps[0].getAttribute("aria-current"), "step");
  steps[0].click();
  assert.equal(s.state.skillPage.step, 0);
  steps[2].click();
  assert.equal(s.state.skillPage.step, 2);
  s.v.renderSkills();
  assert.ok(s.doc.querySelector("#table .review-review"));
  // 198:4328: only the step tabs move between steps, no 이전/다음 buttons
  assert.equal(s.doc.querySelector("#table .v4s-actions"), null);
  s.doc.querySelectorAll("#table .v4s-steps button")[1].click();
  assert.equal(s.state.skillPage.step, 1);
  s.state.skillPage = { kind: "improve", id: "a", step: 3 };
  s.v.renderSkills();
  // The same page key keeps the cached page (forms survive a refresh).
  const before = s.doc.querySelector("#table").firstChild;
  s.v.renderSkills();
  assert.equal(s.doc.querySelector("#table").firstChild, before);
  s.doc.querySelector(".page-back").click();
  assert.deepEqual(s.log.at(-1), ["go", "skills"]);
  for (const step of [0, 1, 2, 3]) { s.state.skillPage = { kind: "improve", id: "a", step }; s.v.skillPageDetail(); }
  assert.match(s.doc.querySelectorAll(".detail").at(-1).textContent, /정한 기간만 시험해요/);
  s.state.skillPage = { kind: "improve", id: "gone", step: 0 };
  s.v.skillPageDetail();
  s.v.renderSkills();
  assert.equal(s.state.skillPage, null);
  s.v.openSkillPage({ kind: "install" });
  assert.equal(s.state.selected, null);
  // 개선하기: the one-click page, its expert steps reached through the page's own callback.
  let opened = null;
  s.deps.skillImprove = { status: () => s.h.el("div", ""), page: (sk, side, openStep) => { opened = { sk, side, openStep }; return s.h.el("section", ""); } };
  s.v.openSkillPage({ kind: "better", id: "a" });
  s.v.renderSkills();
  assert.equal(opened.sk.id, "a");
  assert.equal(typeof opened.side.facts, "function");
  opened.openStep(1);
  assert.deepEqual(s.state.skillPage, { kind: "improve", id: "a", step: 1 });
  opened.openStep(2, "v-2");
  assert.deepEqual(s.state.skillPage, { kind: "improve", id: "a", step: 2, version: "v-2" });
  s.state.skillPage = { kind: "better", id: "a" };
  s.v.skillPageDetail();
  assert.equal(s.doc.querySelectorAll(".detail").at(-1).heading, "개선하기");
});

test("waiting versions: the newest usable one per skill, a row for 검토 and a card in the skill's detail, all opening the review", async () => {
  const at = (id, skill_id, more = {}) => ({ id, skill_id, name: skill_id, source_path: `${skill_id}/SKILL.md`, ...more });
  const s = await views({ skills: [SK("a")], handler: (path) => path.startsWith("/v1/skill-drafts") ? { items: [at("a3", "a"), at("a2", "a"), at("b2", "b", { stale: true }), at("c2", "c")] } : {} });
  s.state.caps = { role: "agent" };
  assert.deepEqual(await s.v.loadDrafts(), []);
  assert.equal(s.calls.length, 0, "only a person is asked");
  assert.equal(s.v.draftsTodo(), null);
  s.state.caps = { role: "human" };
  s.state.data.skillDrafts = await s.v.loadDrafts();
  assert.deepEqual(s.state.data.skillDrafts.map((d) => d.id), ["a3", "c2"]);
  const two = s.v.draftsTodo(), list = s.h.el("div");
  assert.equal(two.n, 2);
  assert.equal(two.run, undefined, "with several the person picks one");
  two.detail(list);
  assert.equal(list.querySelector("h2").getAttribute("data-no-i18n"), null, "the heading is a sentence of the app too");
  list.querySelectorAll("button")[1].click(); // c is past the loaded page of the skill list
  assert.deepEqual(s.state.skillPage, { kind: "improve", id: "c", step: 2, version: "c2", from: "todo", skill: { id: "c", name: "c", source_path: "c/SKILL.md", status: "active" } });
  s.v.renderSkills();
  assert.equal(s.doc.querySelector("#table .review-review").version, "c2");
  assert.equal(s.doc.querySelector(".page-back").textContent, "검토");
  s.doc.querySelector(".page-back").click();
  assert.deepEqual(s.log.at(-1), ["go", "todo"]);
  s.state.data.skillDrafts.pop();
  s.v.draftsTodo().run();
  assert.deepEqual(s.state.skillPage, { kind: "improve", id: "a", step: 2, version: "a3", from: "todo" });
  // the skill's own detail
  await s.v.skillDetailV4(SK("a"));
  const detail = s.doc.querySelectorAll(".detail").at(-1);
  const title = detail.querySelectorAll("strong").find((x) => x.textContent === "새 버전이 기다려요");
  assert.equal(title.getAttribute("data-no-i18n"), null, "a sentence of the app is translated; only names are left as they are");
  btn(detail, "검토하기").click();
  assert.deepEqual(s.state.skillPage, { kind: "improve", id: "a", step: 2, version: "a3" });
  await s.v.skillDetailV4(SK("b"));
  assert.doesNotMatch(s.doc.querySelectorAll(".detail").at(-1).textContent, /새 버전이 기다려요/);
  // a skill in an agent's own folder: that agent reads the file itself, so nobody is told that it waits
  const KEPT = /승인하기 전에는 에이전트가 지금 버전을 계속 써요/, READ = /에이전트의 스킬 폴더에 있는 스킬은 그 에이전트가 바뀐 파일을 이미 써요/;
  assert.match(two.sub, KEPT); assert.match(detail.textContent, KEPT);
  Object.assign(s.state.data.skillDrafts[0], { source_path: "/home/u/.claude/skills/a/SKILL.md" });
  assert.match(s.v.draftsTodo().sub, READ);
  await s.v.skillDetailV4(SK("a"));
  assert.match(s.doc.querySelectorAll(".detail").at(-1).textContent, READ);
  assert.doesNotMatch(s.doc.querySelectorAll(".detail").at(-1).textContent, KEPT);
  // an older server does not send the name
  s.deps.request = async () => ({ items: [{ id: "a9", skill_id: "team/a" }] });
  s.state.data.skillDrafts = await s.v.loadDrafts();
  assert.equal(s.v.draftsTodo().title, "스킬 새 버전 확인: team/a");
  s.deps.request = async () => { throw new Error("offline"); };
  assert.equal(await s.v.loadDrafts(), null, "a failed read is not an empty list");
});

test("the step bar ticks only what the version of the page has been through", async () => {
  const bar = async (page, version, eligible = []) => {
    const s = await views({ skills: [SK("a")], handler: (path) => path.startsWith("/v1/skills/a?") ? { id: "a", version_history: ["v-0", "v-1"] }
      : path.startsWith("/v1/skill_versions/v-1?") ? { id: "v-1", revision: 2, ...version } : path === "/v1/evaluations/summary" ? { eligible_validation_ids: eligible } : {} });
    s.v.openSkillPage({ kind: "improve", id: "a", ...page });
    s.v.renderSkills();
    await flush();
    return s.doc.querySelectorAll("#table .v4s-steps i").map((i) => i.textContent).join(" ");
  };
  const plan = { comparison_plan: {} }, synced = { base_version: "v-0" };
  // never evaluated, nothing proposed: 개선하기 › 자세히 › 시험 적용
  assert.equal(await bar({ step: 3 }, { status: "active" }), "1 2 3 4");
  assert.equal(await bar({ step: 3 }, { status: "active", ...synced }), "1 2 3 4", "the last proposal is closed");
  // a version from a changed folder waits: there is a proposal, nobody compared it
  assert.equal(await bar({ step: 2, version: "v-1" }, { status: "candidate", ...synced }), "✓ 2 3 4");
  assert.equal(await bar({ step: 3 }, { status: "candidate", ...synced }), "✓ 2 3 4");
  // a comparison plan counts when a comparison passed
  assert.equal(await bar({ step: 2 }, { status: "candidate", ...synced, ...plan }), "✓ 2 3 4");
  assert.equal(await bar({ step: 2 }, { status: "candidate", ...synced, ...plan }, ["e"]), "✓ ✓ 3 4");
  assert.equal(await bar({ step: 3 }, { status: "approved", ...synced, ...plan }), "✓ ✓ ✓ 4");
  assert.equal(await bar({ step: 3, version: "v-1" }, { status: "active", ...synced }), "✓ 2 ✓ 4");
  assert.equal(await bar({ step: 3 }, { status: undefined }), "1 2 3 4", "an answer that says nothing ticks nothing");
});

test("a skill page keeps the version it was opened with, and its right column cannot be closed", async () => {
  const s = await views({ skills: [SK("a")] });
  const app = s.doc.querySelector("#app"); app.classList.add("detail-open");
  s.v.openSkillPage({ kind: "improve", id: "a", step: 2, version: "v-1" });
  assert.equal(app.classList.contains("detail-open"), false); // no drawer over the page, and Esc has nothing to close
  s.v.renderSkills();
  assert.equal(s.doc.querySelector("#table .review-review").version, "v-1");
  s.v.skillPageDetail();
  assert.ok(!s.doc.querySelector(".detail-close"));
  s.doc.querySelectorAll("#table .v4s-steps button")[1].click();
  assert.deepEqual(s.state.skillPage, { kind: "improve", id: "a", step: 1, version: "v-1" });
});

test("install page: the catalog install form in the list, its guide in the side", async () => {
  const s = await views({ skills: [SK("a")] });
  s.state.skillPage = { kind: "install" };
  s.v.renderSkills();
  assert.ok(s.doc.querySelector("#table .install"));
  assert.equal(s.doc.querySelector("#table .install").alive(), true);
  s.v.skillPageDetail();
  assert.match(s.doc.querySelector(".detail").textContent, /설치 안내/);
});

// The 고르기 시험 (route) and 휴지통·중복 (trash) pages were removed from the skill view in e3f633a (#224); the list's 휴지통 tab is covered above.

test("switching connections during a skill read cancels the pending write", async () => {
  let finish;
  const s = await views({ skills: [SK("a", { skill_compatibility: { codex: "unsupported" } })], handler: () => new Promise(resolve => { finish = resolve; }) });
  s.v.stage("a", "codex", "allow");
  const click = s.doc.querySelector("#change-apply").click();
  s.deps.generation++;
  finish(SK("a"));
  await click;
  await flush();
  assert.equal(s.calls.length, 1);
  assert.equal(s.state.pending.get("a|codex"), "allow");
});

test("failed version details retry within the same popup", async () => {
  const sk = SK("a");
  let attempts = 0;
  const s = await views({ skills: [sk], handler: async (path) => {
    if (!path.startsWith("/v1/skill_versions/") || path.includes("/check?")) return {};
    if (++attempts === 1) throw Error("offline");
    return { analysis: { use_when: ["원고 검토"] } };
  } });
  s.state.selected = "skill:a";
  await s.v.skillDetailV4(sk);
  const popup = s.doc.querySelector(".detail");
  assert.match(popup.textContent, /접근 권한을 확인/);
  assert.doesNotMatch(popup.textContent, /쓰는 때가 적혀 있지/);
  await btn(popup, "다시 시도").click();
  await flush();
  assert.match(popup.textContent, /원고 검토/);
  assert.equal(attempts, 2);
});

test("legacy skill origin requires matching path and exact installed bytes", async () => {
  const { matchingInstallReceipt } = await mod;
  const hash = "c".repeat(64), path = "C:/Users/Mira/.codex/skills/a/SKILL.md";
  const receipt = { repository: "https://github.com/org/repo", commit: "a".repeat(40), content_hash: hash, file: path.toLowerCase(), upstream_file: "skills/a/SKILL.md" };
  assert.equal(matchingInstallReceipt([receipt], path, hash), receipt);
  assert.equal(matchingInstallReceipt([receipt], path, "b".repeat(64)), null);
  assert.equal(matchingInstallReceipt([receipt], path.replace("/a/", "/other/"), hash), null);
  assert.equal(matchingInstallReceipt([receipt, { ...receipt, commit: "d".repeat(40) }], path, hash), null);
  assert.equal(matchingInstallReceipt([{ ...receipt, file: path.replace("Mira","Other") }], path, hash), null);
});

test("file comparison uses the monitored checkout root and preserves the spelling of its files", async () => {
  const remote = "https://github.com/org/library.git";
  for (const [file, root, origin, expected] of [
    ["C:/Users/Mira/renamed/Tools/SKILL.md", "c:/users/mira/RENAMED", remote, "org/library/Tools/SKILL.md"],
    ["/home/mira/library/library/Tools/SKILL.md", "~/library", remote, "org/library/library/Tools/SKILL.md"],
    ["/copies/library/private/SKILL.md", "", remote, ""],
    ["/copies/library/Tools/SKILL.md", "/copies/library", "https://github.com/other/library", ""],
  ]) {
    const sk = SK("a", {source_path:file, repo:root ? {repo:root, remote} : null});
    const s = await views({skills:[sk], handler: () => ({skill_origin:{repository:origin}, analysis:{content_hash:"c".repeat(64)}})});
    s.state.selected = "skill:a";
    await s.v.skillDetailV4(sk);
    const field = s.doc.querySelectorAll("input").find(input => input.getAttribute("aria-label") === "비교할 GitHub 파일");
    assert.equal(field.value || "", expected, file);
  }
});

test("a copied GitHub file link checks the indicated revision and bounds the download", async () => {
  const { compareSkillFile } = await import("./modules/skillFileVersion.mjs");
  const hash = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad";
  const url = "https://github.com/org/repo/blob/feature/labels/one%20two/SKILL.md?plain=1#L1";
  const get = async (target, options) => {
    assert.equal(target, "https://raw.githubusercontent.com/org/repo/feature/labels/one%20two/SKILL.md");
    assert.equal(options.credentials, "omit");
    assert.equal(options.referrerPolicy, "no-referrer");
    return new Response("abc");
  };
  assert.equal(await compareSkillFile(url, hash, get), true);
  await assert.rejects(compareSkillFile(url, hash, async () => new Response(new Uint8Array(1048577))), /비교 가능한/);
  for (const input of [url.replaceAll("/blob/", "/tree/"), url.replaceAll("github.com", "github.com.invalid"), url.replaceAll("one%20two", "%2e%2e"), url.replaceAll("one%20two", "%2F")]) {
    await assert.rejects(compareSkillFile(input, hash, () => assert.fail("unexpected request")), /형식/);
  }
});

test("the approved detail pages all 45 missing paths and rechecks the selected source line", async () => {
  const sk = SK("guide"), names = Array.from({length:45},(_,i)=> "references/note-"+(i+1)+".md");
  const instructions=names.map(path=>"[note]("+path+")").join("\n");
  const digest=require("node:crypto").createHash("sha256").update(instructions).digest("hex");
  const version={id:sk.version_id,skill_id:sk.id,approved_by:"owner",analysis:{content_hash:digest}};
  let denied=false;
  const s=await views({skills:[sk],handler(path,body) {
    if(path!=="/v1/skills/resolve") return version;
    if(denied) throw Error("denied");
    const offset=body.missing_links_offset??0;
    return {items:[{ref:"guide@latest-approved",skill_id:sk.id,version_id:version.id,latest_approved:true,
      validation_status:"active",content_hash:digest,instructions,missing_links:names.slice(offset,offset+32),
      ...(body.missing_links_offset===undefined?{}:{missing_links_total:names.length})}]};
  }});
  version.scope=s.state.scope;
  s.state.selected="skill:guide";
  await s.v.skillDetailV4(sk);
  const show=btn(s.doc,"승인 버전의 보조 파일"),panel=show.parentNode;
  await show.fire("click");
  assert.match(panel.textContent,/1–32 \/ 45/);
  assert.ok(!panel.textContent.includes(names[44]));
  await btn(panel,"다음").fire("click");
  assert.match(panel.textContent,/33–45 \/ 45/);
  const ref=panel.querySelectorAll("details").find(node=>node.textContent.includes(names[44]));
  ref.open=true;await ref.fire("toggle");
  assert.match(ref.querySelector("pre").textContent,/› L45/);
  assert.equal(s.calls.at(-1)[1].missing_links_offset,32);
  await btn(panel,"이전").fire("click");
  assert.match(panel.textContent,/1–32 \/ 45/);
  denied=true;await btn(panel,"다음").fire("click");
  assert.match(panel.textContent,/접근 권한/);
  assert.ok(!panel.textContent.includes(names[44]));
});

test("approved companion list retries, shows hash-only files, and reopens without fetching twice", async () => {
  const hash = text => require("node:crypto").createHash("sha256").update(text).digest("hex");
  const files = [
    {path:"SKILL.md", content:"instructions", sha256:hash("instructions")},
    {path:"guide.md", content:"guide", sha256:hash("guide")},
    {path:"sample.bin", omitted:"binary", size:3, sha256:hash("abc")},
  ];
  const bundle = {files, sha256:hash(files.map(f => f.path + "\n" + f.sha256 + "\n").join(""))};
  const sk = SK("guide");
  const version = {id:sk.version_id, skill_id:sk.id, approved_by:"owner", skill_bundle_sha256:bundle.sha256};
  let resolveCalls = 0;
  const s = await views({skills:[sk], handler(path) {
    if (path !== "/v1/skills/resolve") return version;
    if (++resolveCalls === 1) throw Error("connection down");
    return {items:[{ref:"guide@latest-approved",skill_id:sk.id,version_id:version.id,bundle,missing_links:["references/absent.md"]}]};
  }});
  version.scope = s.state.scope;
  s.state.selected = "skill:guide";
  await s.v.skillDetailV4(sk);
  const show = btn(s.doc, "승인 버전의 보조 파일");
  assert.equal(resolveCalls, 0);
  show.click();
  await flush();
  assert.match(show.parentNode.textContent, /불러오지 못했어요/);
  show.click();
  for (let i=0; i<30 && show.disabled; i++) await new Promise(resolve => setTimeout(resolve, 5));
  const list = show.parentNode.querySelector("ul");
  assert.match(list.children[2].textContent, /references\/absent.md/);
  assert.deepEqual(list.children.slice(0,2).map(row => row.textContent), ["guide.md", "sample.bin해시만 보관 · 바이너리"]);
  show.click();
  assert.equal(list.hidden, true);
  show.click();
  assert.equal(show.getAttribute("aria-expanded"), "true");
  assert.equal(resolveCalls, 2);
  const preview = list.querySelector("details");
  assert.ok(preview);
  assert.equal(list.querySelectorAll("details").length, 2);
  assert.match(list.querySelectorAll("details")[1].textContent, /버전 기록.*찾기/);
  assert.equal(preview.querySelector("pre"), null);
  preview.open = true;
  await preview.fire("toggle");
  assert.equal(preview.querySelector("pre").textContent, "guide");
  preview.open = false;
  await preview.fire("toggle");
  assert.equal(preview.querySelector("pre"), null);
  files[1].content = "changed without a matching digest";
  preview.open = true;
  await preview.fire("toggle");
  assert.equal(preview.querySelector("pre"), null);
  assert.match(preview.textContent, /불러오지 못했어요/);
});

test("default branch comparison preserves the pinned file path and requires a full commit", async () => {
  const { defaultBranchComparison } = await import("./modules/skillFileVersion.mjs");
  const repo = "https://github.com/example/skills/blob/";
  const file = "/my%20folder/SKILL.md#L9";
  assert.equal(defaultBranchComparison(repo + "a".repeat(40) + file), repo + "HEAD" + file);
  for (const ref of ["main", "release/v1", "abcd123"]) assert.equal(defaultBranchComparison(repo + ref + file), "");
  assert.equal(defaultBranchComparison(repo + "b".repeat(40) + "/../SKILL.md"), "");
});

test("the detail preserves a pinned match while checking and retrying the default branch", async (t) => {
  const sk = SK("guide", {source_path:"C:/skills/guide/SKILL.md"});
  const digest = require("node:crypto").createHash("sha256").update("original").digest("hex");
  const s = await views({skills:[sk], handler:() => ({analysis:{content_hash:digest}})});
  s.state.selected = "skill:guide";
  const pin = "https://github.com/example/skills/blob/" + "a".repeat(40) + "/guide/SKILL.md";
  s.state.data.tools = {skill_install_receipts:[{file:sk.source_path, content_hash:digest, repository:"https://github.com/example/skills", commit:"a".repeat(40), upstream_file:"guide/SKILL.md"}]};
  let folderState = "unavailable";
  let headAvailable = false;
  t.mock.method(globalThis, "fetch", async (url) => {
    if (url.includes("/git/trees/")) {
      if (folderState === "unavailable") return new Response(null,{status:403});
      const sha = "a".repeat(40);
      const tree = [{type:"blob",mode:"100644",path:"guide.md",sha}];
      if (folderState === "changed" && url.includes("/HEAD%3A")) tree[0].sha = "b".repeat(40);
      return Response.json({sha, tree, truncated:false});
    }
    if (!url.includes("/HEAD/")) return new Response("original");
    return headAvailable ? new Response("changed") : new Response(null,{status:503});
  });
  async function open() {
    await s.v.skillDetailV4(sk);
    const check = btn(s.doc, "파일 버전 확인");
    return { check, current:btn(s.doc, "기본 브랜치와 비교"), input:check.parentNode.querySelector("input") };
  }
  async function click(button) {
    button.click();
    for (let i=0; i<50 && button.disabled; i++) await new Promise(resolve => setTimeout(resolve, 5));
    assert.equal(button.disabled,false);
  }
  const legacyKey = JSON.stringify(["skill-file-check", null, "p", null, sk.id, sk.version_id, digest]);
  s.keys[legacyKey] = {path:"example/skills/guide/SKILL.md", same:true, at:new Date().toISOString()};
  let {check,current,input} = await open();
  assert.equal(current.hidden,true);
  assert.equal(input.value, pin);
  await click(check);
  assert.equal(current.hidden,false);
  const folder = btn(s.doc,"GitHub 원본 폴더 변경 확인");
  assert.equal(folder.hidden,false);
  await click(folder);
  assert.match(s.doc.body.textContent,/403/);
  folderState = "same";
  await click(folder);
  assert.match(s.doc.body.textContent,/원본 폴더의 파일 변경이 없어요/);
  folderState = "changed";
  await click(folder);
  assert.match(s.doc.body.textContent,/변경 · guide.md/);
  assert.doesNotMatch(s.doc.body.textContent,/원본 폴더의 파일 변경이 없어요/);
  await click(current);
  assert.match(s.doc.body.textContent,/503/);
  headAvailable = true;
  await click(current);
  assert.match(s.doc.body.textContent,/기본 브랜치 · 내용 다름/);
  s.doc.querySelector(".detail").remove();
  ({current,input} = await open());
  assert.equal(input.value,pin);
  assert.equal(current.hidden,false);
  assert.match(s.doc.body.textContent,/기본 브랜치 · 내용 다름/);
  input.value = "";
  input.dispatchEvent({type:"input"});
  assert.equal(current.hidden,true);
  assert.doesNotMatch(s.doc.body.textContent,/기본 브랜치 · 내용 다름/);
});

test("upstream folder comparison detects companion changes with an unchanged SKILL.md", async () => {
  const {compareUpstreamFolder} = await import("./modules/skillFileVersion.mjs");
  const pin = "a".repeat(40), next = "b".repeat(40);
  const location = "https://github.com/org/repo/blob/" + pin + "/my%20skills/demo/SKILL.md";
  const blob = (path, sha=pin, mode="100644") => ({type:"blob",path,sha,mode});
  const doc = (rows,truncated=false) => Response.json({sha:pin, tree:rows, truncated});
  const calls=[];
  const report=await compareUpstreamFolder(location,async (url,options)=>{
    calls.push(url);
    assert.equal(options.credentials,"omit");
    const rows = [blob("SKILL.md")];
    if(url.includes(pin)) rows.push(blob("old.txt"),blob("run.sh"),blob("guide.md"));
    else rows.push(blob("new.txt"),blob("run.sh",pin,"100755"),blob("guide.md",next));
    return doc(rows);
  });
  assert.equal(calls.length,2);
  assert(calls.every(url=>url.endsWith("%3Amy%20skills%2Fdemo?recursive=1")));
  assert.deepEqual(report.changes,[
    {path:"guide.md",status:"변경"},{path:"new.txt",status:"추가"},
    {path:"old.txt",status:"삭제"},{path:"run.sh",status:"변경"}
  ]);
  await assert.rejects(compareUpstreamFolder(location,async()=>doc([],true)),/전체 파일 목록/);
  await assert.rejects(compareUpstreamFolder(location,async()=>new Response(null,{status:404})),/404/);
});

test("verified comparison link is saved across fresh views and stale changes are refused", async t => {
  const digest = require("node:crypto").createHash("sha256").update("original").digest("hex");
  const sk = SK("shared");
  const pin = "https://github.com/example/skills/blob/" + "a".repeat(40) + "/guide/SKILL.md";
  let parent = {id:sk.id, active_version:sk.version_id, revision:1};
  let writes = 0;
  t.mock.method(globalThis,"fetch",async () => new Response("original"));
  const handler = (url, body) => {
    if (url.includes("/skill_versions/")) return {analysis:{content_hash:digest}};
    if (url.includes("/comparison_reference")) {
      assert.equal(body.expected_revision,parent.revision);
      assert.equal(body.content_hash,digest);
      const reference = body.location ? {version_id:sk.version_id,content_hash:digest,location:body.location} : null;
      parent = {...parent,revision:parent.revision+1,skill_file_reference:reference};
      writes++;
    }
    return parent;
  };
  async function open() {
    const row={...sk,skill_file_reference:parent.skill_file_reference};
    const s=await views({skills:[row],handler});
    s.state.selected="skill:shared";await s.v.skillDetailV4(row);
    return {s,doc:s.doc,input:s.doc.querySelectorAll("input").find(i=>i.getAttribute("aria-label")==="비교할 GitHub 파일")};
  }
  let {doc,input}=await open();
  input.value=pin;
  await btn(doc,"파일 버전 확인").click();
  for(let i=0;i<50&&!doc.body.textContent.includes("이 버전의 비교 주소 저장");i++)await new Promise(r=>setTimeout(r,5));
  await btn(doc,"이 버전의 비교 주소 저장").click();await flush();
  assert.equal(writes,1);assert.match(doc.body.textContent,/비교 주소를 저장했어요/);
  ({doc,input}=await open());
  assert.equal(input.value,pin);
  const other=await open();
  await btn(doc,"비교 주소 지우기").click();await flush();
  assert.equal(writes,2);
  await btn(other.doc,"비교 주소 지우기").click();await flush();
  assert.equal(writes,2);assert.match(other.doc.body.textContent,/저장된 비교 기준이 바뀌었어요/);
  ({input}=await open());assert.equal(input.value||"","");
});

test("empty filtered search can reset list filters without losing the query or scope", async () => {
  const s = await views({ snapshot: { ready: true } });
  const table = s.doc.querySelector("#table");
  const scope = { ...s.state.scope };
  Object.assign(s.state, { query: "sample-workflow-ko", skillTab: "caution", skillCat: "dev", skillModel: "!codex", skillLimit: 100 });
  s.v.renderSkills();
  assert.match(table.textContent, /조건에 맞는 스킬이 없어요/);
  btn(table, "필터 초기화").click();
  assert.deepEqual([s.state.skillTab, s.state.skillCat, s.state.skillModel, s.state.skillLimit], ["all", "all", "", 0]);
  assert.equal(s.state.query, "sample-workflow-ko");
  assert.deepEqual(s.state.scope, scope);
  assert.deepEqual(s.log.at(-1), ["render", false]);
  s.v.renderSkills();
  assert.match(table.textContent, /검색과 맞는 스킬이 없어요/);
  assert.equal(btn(table, "필터 초기화"), undefined);
});

test("default branch verification follows a reported rename and checks the replacement body", async () => {
  const { compareDefaultSkillFile } = await import("./modules/skillFileVersion.mjs");
  const ref = "a".repeat(40), old = "a/SKILL.md", moved = "b/new name/SKILL.md";
  const url = `https://github.com/org/repo/blob/${ref}/${old}`;
  const hash = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad";
  for (const [contents, same] of [["abc", true], ["xyz", false]]) {
    const calls = [];
    const result = await compareDefaultSkillFile(url, hash, async (u, options) => {
      calls.push(u);
      assert.equal(options.credentials, "omit");
      if (calls.length === 1) return new Response("", { status: 404 });
      if (calls.length === 2) return Response.json({ files: [{ status: "renamed", previous_filename: old, filename: moved }] });
      return new Response(contents);
    });
    assert.deepEqual(calls, [
      "https://raw.githubusercontent.com/org/repo/HEAD/a/SKILL.md",
      `https://api.github.com/repos/org/repo/compare/${ref}...HEAD?per_page=1`,
      "https://raw.githubusercontent.com/org/repo/HEAD/b/new%20name/SKILL.md"
    ]);
    assert.deepEqual(result, { same, relocated: moved });
  }
  for (const files of [[], [{ status: "added", previous_filename: old, filename: moved }]]) {
    let n = 0;
    await assert.rejects(compareDefaultSkillFile(url, hash, async () =>
      ++n === 1 ? new Response("", { status: 404 }) : Response.json({ files })), /404/);
    assert.equal(n, 2);
  }
});

test("origin facts verify the active Arkism pin independently of upstream labels", async () => {
  const hash = "1234567890abcdef".repeat(4), prefix = hash.slice(0, 16);
  const scope = {project_id:"p"};
  for (const [history, active, scopeOfParent, version, digest, expected, sourceLabel] of [
    [["first","v-a","candidate"], "v-a", scope, prefix, hash, "@2", "본문 지문"],
    [undefined, "v-a", scope, "2.1", hash, "@1", "원본 버전"],
    [[], "v-a", scope, "abcdef0123456789", hash, "@1", "원본 버전"],
    [["v-a","new-active"], "new-active", scope, prefix, hash, "확인할 수 없음", "본문 지문"],
    [["elsewhere"], "v-a", scope, prefix, "", "확인할 수 없음", "기록된 버전 값"],
    [["v-a"], "v-a", {project_id:"another"}, prefix, hash, "확인할 수 없음", "본문 지문"],
  ]) {
    const sk = SK("a", {version, content_hash:digest});
    const parent = {id:"a",scope:scopeOfParent,status:"active",active_version:active,version_history:history};
    const record = {id:"v-a",skill_id:"a",scope,status:"active",analysis:{version,content_hash:digest}};
    const s = await views({skills:[sk],handler:path=>path.startsWith("/v1/skill_versions/") ? record : parent});
    s.state.selected="skill:a";
    await s.v.skillDetailV4(sk);
    const detail=s.doc.querySelector(".detail");
    const label=Array.from(detail.querySelectorAll("dt")).find(el=>el.textContent==="Arkism 승인판");
    const rows=Array.from(label.parentNode.childNodes);
    assert.equal(rows[rows.indexOf(label)+1].textContent,expected);
    assert.ok(rows.some(el=>el.textContent===sourceLabel));
  }
});
