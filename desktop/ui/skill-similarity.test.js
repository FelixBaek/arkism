// modules/skillSimilarity.mjs: small catalogs answer at once and cache; a newer read retires an older chunked one.
const test = require("node:test");
const assert = require("node:assert/strict");
require("./keep.js"); // the shared stale-reply and redraw guards the screens use

test("dismissing a semantic match reveals the next eligible reciprocal pair", async () => {
  const { createSkillSimilarity } = await import("./modules/skillSimilarity.mjs");
  const engine = createSkillSimilarity({ notify() {} });
  const skill = (id, description, bits) => ({
    id, name: id, description, comparison: { space: "a".repeat(64), bits }
  });
  const records = [
    skill("a", "alpha", "00".repeat(32)),
    skill("b", "bravo", "ff" + "00".repeat(31)),
    skill("c", "charlie", "00".repeat(28) + "ff".repeat(4))
  ];
  const keys = dismissed => engine.read(records, dismissed).map(pair => pair.key);
  assert.deepEqual(keys([]), ["a|b"]);
  assert.deepEqual(keys(["a|b"]), ["a|c"]);
  assert.deepEqual(keys([]), ["a|b"]);
});

test("small catalogs answer synchronously, skip deprecated skills and reuse the same answer", async () => {
  const { createSkillSimilarity } = await import("./modules/skillSimilarity.mjs");
  const engine = createSkillSimilarity({ notify() {} });
  const skills = [
    { id: "b", name: "doc-writer", description: "문서를 간결하게 작성한다" },
    { id: "a", name: "doc-writer-pro", description: "문서를 간결하게 작성한다" },
    { id: "c", name: "old", description: "문서를 간결하게 작성한다", status: "deprecated" },
    { id: "d", name: "x", description: "" },
  ];
  const first = engine.read(skills, []);
  assert.deepEqual(first.map((p) => p.key), ["a|b"]);
  assert.equal(engine.read(skills, []), first);
  assert.deepEqual(engine.read(skills, ["a|b"]), []);
  assert.equal(engine.busy, false);
});

test("only the best twenty pairs stay, and a newer read retires the chunked one before it finishes", async () => {
  const { createSkillSimilarity } = await import("./modules/skillSimilarity.mjs");
  let notified = 0;
  const engine = createSkillSimilarity({ notify: () => notified++ }); // the default pause yields with setTimeout
  const many = Array.from({ length: 200 }, (_, i) => ({ id: `s${String(i).padStart(3, "0")}`, name: `same-${i}`, description: i < 30 ? "같은 설명 문장" : "같은 설명 문장 조금 다른 끝" }));
  assert.deepEqual(engine.read(many, []), []);
  assert.equal(engine.busy, true);
  const small = many.slice(0, 3);
  assert.equal(engine.read(small, []).length, 3);
  await new Promise((r) => setTimeout(r, 50));
  assert.equal(notified, 0);
  engine.read(many, ["x|y"]);
  for (let i = 0; i < 200 && engine.busy; i++) await new Promise((r) => setTimeout(r, 5));
  await new Promise((r) => setImmediate(r));
  const top = engine.read(many, ["x|y"]);
  assert.equal(top.length, 20);
  assert.ok(top.every((p, i) => !i || top[i - 1].score >= p.score));
  assert.equal(notified, 1);
  const filtered = engine.read(many, ["x|y"], "s199");
  assert.equal(engine.busy, false);
  assert.equal(filtered.length, 20);
  assert.ok(filtered.every(pair => pair.a.id === "s199" || pair.b.id === "s199"));
  assert.equal(engine.read(many, ["x|y"], ""), top);
  assert.equal(notified, 1);
});

test("similarity distinguishes identical approved text, descriptions in other scripts and name collisions", async () => {
  const { createSkillSimilarity } = await import("./modules/skillSimilarity.mjs");
  const engine = createSkillSimilarity({ notify() {} });
  const a = { id:"a", name:"리뷰", description:"공연 좌석을 예매한다" };
  const b = { id:"b", name:"리뷰", description:"서버 장애 원인을 분석한다" };
  assert.deepEqual(engine.read([a,b], []), []);
  for (const description of ["文章を校正して読みやすくする", "修订文章并保留原意", "Проверяет русскую орфографию"]) {
    const [pair] = engine.read([{...a,name:"alpha",description},{...b,name:"beta",description}], []);
    assert.equal(pair.score, 1);
    assert.equal(pair.exactBody, false);
  }
  a.content_hash = b.content_hash = "e".repeat(64);
  const c = {...a, id:"c", content_hash:"f".repeat(64)};
  const [first, second] = engine.read([a,c,b], []);
  assert.equal(first.key, "a|b");
  assert.equal(first.exactBody, true);
  assert.equal(second.exactBody, false);
  b.content_hash = "1".repeat(64);
  assert.deepEqual(engine.read([a,b], []), []);
});

test("catalog search reveals pairs outside the first twenty and keeps the other side", async () => {
  const { createSkillSimilarity } = await import("./modules/skillSimilarity.mjs");
  const engine = createSkillSimilarity({ notify() {} });
  const records = Array.from({length: 9}, (_, i) => ({
    id: "duplicate-" + i, name: "summary", description: "write a summary", content_hash: "1".repeat(64)
  }));
  records.push(
    { id: "late-left", name: "교정", description: "맞춤법 검사", content_hash: "2".repeat(64) },
    { id: "late-right", name: "proofread", description: "check spelling", content_hash: "2".repeat(64) }
  );
  const key = "late-left|late-right";
  assert.equal(engine.read(records, []).length, 20);
  assert.ok(engine.read(records, []).every(pair => pair.key !== key));
  for (const query of [" LATE-RIGHT ", "교정".normalize("NFD"), "spelling"]) {
    assert.deepEqual(engine.read(records, [], query).map(pair => pair.key), [key]);
  }
  assert.deepEqual(engine.read(records, [key], "교정"), []);
  assert.deepEqual(engine.read(records, [], "unknown"), []);
  assert.equal(engine.read(records, [], "").length, 20);
});

test("fingerprint evidence distinguishes differences from missing catalog data", async () => {
  const { fingerprintComparison } = await import("./modules/skillSimilarity.mjs");
  const a = "a".repeat(64);
  assert.equal(fingerprintComparison(a,a), "같음");
  assert.equal(fingerprintComparison(a,"b".repeat(64)), "변경");
  for (const invalid of [undefined,"","invalid",[a],require("node:crypto").createHash("sha256").digest("hex")]) {
    assert.equal(fingerprintComparison(invalid,invalid), "확인 불가");
    assert.equal(fingerprintComparison(a,invalid), "확인 불가");
  }
});
test("changing only companion files refreshes the comparison", async () => {
  const {createSkillSimilarity} = await import("./modules/skillSimilarity.mjs");
  const engine = createSkillSimilarity({notify() {}});
  const a = {id:"a",name:"alpha",content_hash:"a".repeat(64)};
  const b = {...a,id:"b"};
  const first = engine.read([a,b],[]);
  const refreshed = engine.read([a,{...b,skill_bundle_sha256:"b".repeat(64)}],[]);
  assert.equal(refreshed.length,1);
  assert.notEqual(first,refreshed);
});

test("comparison labels use the evidence actually available", async () => {
  const { createSkillSimilarity, similarEvidence } = await import("./modules/skillSimilarity.mjs");
  const engine = createSkillSimilarity({ notify() {} });
  const a = { id: "a", name: "review", description: "Check a draft" };
  const b = { ...a, id: "b" };
  for (const description of [undefined, "", " · "]) {
    const [pair] = engine.read([a, { ...b, description }], []);
    assert.equal(similarEvidence(pair), "이름만 비교 · 100%");
  }
  assert.equal(similarEvidence(engine.read([a, b], [])[0]), "이름·설명 유사도 100%");
  const hash = "a".repeat(64);
  const [different] = engine.read([{ ...a, content_hash: hash }, { ...b, content_hash: "b".repeat(64) }], []);
  assert.equal(similarEvidence(different), "이름·설명 유사도 100% · 본문 다름");
  const pair = engine.read([{ ...a, content_hash: hash }, { ...b, description: "", content_hash: hash }], [])[0];
  assert.equal(similarEvidence(pair), "SKILL.md 본문 일치");
});

test("empty instructions cannot establish a match or outrank description evidence", async () => {
  const { createSkillSimilarity, similarEvidence } = await import("./modules/skillSimilarity.mjs");
  const engine = createSkillSimilarity({ notify() {} });
  const empty = require("node:crypto").createHash("sha256").digest("hex");
  const a = { id: "archive", name: "archive", description: "Store a report", content_hash: empty };
  const b = { id: "translate", name: "translate", description: "Translate poetry", content_hash: empty };
  assert.deepEqual(engine.read([a, b], []), []);
  const [pair] = engine.read([a, { ...b, description: a.description }], []);
  assert.equal(pair.exactBody, false);
  assert.equal(similarEvidence(pair), "이름·설명 유사도 100%");
});

test("a one-sided bundle fingerprint identifies its skill even for equal display names", async () => {
  const { singleBundleSource } = await import("./modules/skillSimilarity.mjs");
  const valid = { id: "one", name: "demo", skill_bundle_sha256: "a".repeat(64) };
  for (const hash of [undefined, "", "invalid", require("node:crypto").createHash("sha256").digest("hex")]) {
    const missing = { id: "two", name: "demo", skill_bundle_sha256: hash };
    assert.equal(singleBundleSource(valid, missing), valid);
    assert.equal(singleBundleSource(missing, valid), valid);
    assert.equal(singleBundleSource(missing, missing), null);
  }
  assert.equal(singleBundleSource(valid, valid), null);
});

test("opposite actions are not suggested by surface overlap, even with matching index bits", async () => {
  const { createSkillSimilarity } = await import("./modules/skillSimilarity.mjs");
  const compare = (a,b,extra={}) => createSkillSimilarity({notify(){}}).read(
    [a,b].map((description,i)=>({id:String(i),name:"similar",description,comparison:{space:"a".repeat(64),bits:"b".repeat(64)},...extra})),[]);
  for(const [a,b] of [
    ["Include invoices in the report.","Exclude invoices in the report."],
    ["Sort tickets from oldest to newest.","Sort tickets from newest to oldest."],
    ["백업 완료 후 알림을 보낸다.","백업 완료 후 알림을 보내지 않는다."],
    ["주문을 자동으로 처리한다.","주문을 자동으로 처리하지 않는다."],
  ]) {
    assert.deepEqual(compare(a,b),[]);
    assert.equal(compare(a,b,{content_hash:"c".repeat(64)})[0].exactBody,true);
  }
});
test("negation comparison retains the subject and normalizes Korean endings", async () => {
  const { actionAnchors, opposedActions } = await import("./modules/skillActionDirections.mjs");
  const oppose = (left, right) => opposedActions(actionAnchors(left), actionAnchors(right));
  assert.equal(oppose("Send alerts.", "Do not send alerts."), true);
  assert.equal(oppose("Send alerts.", "Do not send invoices."), false);
  assert.equal(oppose("문서를 공개한다.", "문서를 공개하지 말아야."), true);
  assert.equal(oppose("문서를 처리한다.", "문서를 안 처리한다."), true);
  const longNoun = "가".repeat(16000);
  assert.equal(oppose(longNoun + " 결과를 읽는다.", longNoun + " 결과를 읽지 않는다."), true);
});
test("semantic candidates require compatible current signatures and a distinct reciprocal neighbor", async () => {
  const { createSkillSimilarity, similarEvidence } = await import("./modules/skillSimilarity.mjs");
  const a={id:"a",name:"red",description:"record every event",comparison:{space:"a".repeat(64),bits:"01".repeat(32)}};
  const b={id:"b",name:"blue",description:"상태 기록 작성",comparison:{...a.comparison}};
  const eng=createSkillSimilarity({notify(){}});
  assert.equal(similarEvidence(eng.read([a,b],[])[0]),"의미 색인으로 찾은 비교 후보");
  assert.deepEqual(eng.read([a,{...b,comparison:{...b.comparison,space:"c".repeat(64)}}],[]),[]);
  assert.deepEqual(eng.read([a,{...b,comparison:null}],[]),[]);
  assert.deepEqual(eng.read([a,b,{...b,id:"c",name:"green",description:"delta"}],[]),[]);
  assert.deepEqual(eng.read([a,b],["a|b"]),[]);
});
