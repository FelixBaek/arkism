const test = require("node:test"), assert = require("node:assert/strict");
const {createDocument,house} = require("./testdata/views-dom.js");

async function setup() {
  const doc = createDocument();
  const {historyFixture} = await import("./testdata/skill-history-fixture.mjs");
  const fixture = await historyFixture(house(doc).el);
  doc.body.append(fixture.panel);
  return fixture;
}
async function open(node) {node.open=true;await node.fire("toggle");}
test("history alias resolution follows exact/unique installed root rules including omitted precedence",async()=>{
  const {historyPath} = await import("./modules/skillFileHistory.mjs");
  const files = new Map([["org/plugins/tool/guide.md",{}]]);
  const source = "D:\\repo\\org\\plugins\\tool\\SKILL.md", id="org/plugins/tool";
  assert.equal(historyPath(files,"guide.md",id,source),"org/plugins/tool/guide.md");
  assert.equal(historyPath(files,"guide.md",id,"elsewhere/SKILL.md"),"");
  files.set("plugins/tool/guide.md",{});
  assert.equal(historyPath(files,"guide.md",id,source),"");
  files.set("guide.md",{omitted:"secret"});
  assert.equal(historyPath(files,"guide.md",id,source),"guide.md");
  for(const path of ["x.pem","../guide.md","node_modules/x","a".repeat(513)]) {
    files.set(path,{});assert.equal(historyPath(files,path,id,source),"");
  }
});
test("on-demand candidates show status only until fresh verified read",async()=>{
  const {panel,control,content}=await setup();
  assert.equal(control.requests.length,0);await open(panel);
  assert.match(panel.textContent,/@1.*후보/);assert.ok(!panel.textContent.includes(content));
  const preview=panel.querySelector("details"), before=control.requests.length;
  await open(preview);assert.ok(control.requests.length>before);assert.ok(panel.textContent.includes(content));
  control.denied=true;await open(preview);assert.ok(!panel.textContent.includes(content));assert.match(panel.textContent,/접근 권한/);
});
test("skip source changes and hash-only files even when their digest matches",async()=>{
  for(const change of [c=>c.source="elsewhere",c=>c.omitted=true]){
    const {control,panel}=await setup();change(control);await open(panel);assert.equal(panel.querySelector("details"),null);assert.match(panel.textContent,/검색 결과 없음/);
  }
});
test("late results discarded after switching grants, selection or collapsing",async()=>{
  for(const change of [s=>s.state.token="new",s=>s.state.scope={project_id:"new"},s=>s.state.selected="other",s=>s.panel.open=false]){
    const s=await setup();await open(s.panel);
    const preview=s.panel.querySelector("details");let release;
    s.control.beforeResolve=()=>new Promise(resolve=>{release=resolve;});
    const work=open(preview);change(s);release();await work;assert.ok(!s.panel.textContent.includes(s.content));
  }
});

test("one approved resolution and record per search; opening a file verifies the pair again",async()=>{
  const {control,panel} = await setup(); control.long = true; await open(panel);
  assert.deepEqual(control.resolves,[["demo@latest-approved"],["demo@3"],["demo@1"]]);
  const records = control.requests.filter(path=>path.startsWith("/v1/skill_versions/"));
  assert.equal(records.length,3);assert.equal(new Set(records).size,3);
  await open(panel.querySelector("details"));
  assert.deepEqual(control.resolves.at(-1),["demo@3","demo@latest-approved"]);
  assert.equal(control.requests.filter(path=>path.startsWith("/v1/skill_versions/")).length,5);
});

test("verified ZIP lineage and unlinked archive candidates require different disclosure",async()=>{
  for(const lineage of [false,true]){
    const {control,panel,content}=await setup();control.lineage=lineage;control.source=control.reviewedPath;
    await open(panel);let preview=panel.querySelector("details");
    if (!lineage) {
      assert.doesNotMatch(panel.textContent,/@1/);
      assert.match(preview.textContent,/가져온 경로.*후보 검토/);
      await open(preview);
      preview=preview.querySelector("details");
    }
    assert.match(preview.textContent,/@1.*후보/);assert.ok(preview.textContent.includes(control.source));
    assert.ok(!panel.textContent.includes(content));await open(preview);assert.ok(panel.textContent.includes(content));
    control.base="other";await open(preview);assert.ok(!panel.textContent.includes(content));
  }
});
