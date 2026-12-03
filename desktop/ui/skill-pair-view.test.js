const test = require("node:test"), assert = require("node:assert/strict");
const {createHash} = require("node:crypto");
const {createDocument, house} = require("./testdata/views-dom.js");
const sha = text => createHash("sha256").update(text).digest("hex");

function fixture(bodies) {
  const doc = createDocument(), scope = {workspace_id:"demo"};
  const rows = [], versions = [], items = [], calls = [];
  for (const [i,id] of ["water","compiler"].entries()) {
    const instructions = bodies?.[i] ?? "demo\n"+id, hash = sha(instructions);
    const analysis = {content_hash:hash}, text = JSON.stringify(analysis);
    const content = "hidden file "+id;
    const bundle = {sha256:sha("guide.md\n"+sha(content)+"\n"),files:[{path:"guide.md",sha256:sha(content),content}]};
    const version_id = "skill-"+sha(id), resolved_version = i+1;
    rows.push({id,name:id,version_id,content_hash:hash,skill_bundle_sha256:bundle.sha256});
    items.push({ref:id+"@latest-approved",skill_id:id,version_id,resolved_version,content_hash:hash,instructions,bundle});
    versions.push({scope,skill_id:id,id:version_id,approved_by:"owner",status:"active",text,content_hash:sha(text),analysis,skill_bundle_sha256:bundle.sha256});
  }
  const state={scope,view:"skills",selected:"water",token:"first"};
  const request=async(path,opt)=>{
    calls.push(path);
    if(path==="/v1/skills/query") {
      const body=JSON.parse(opt.body);
      assert.equal(body.state,"all");
      return body.cursor ? {items:[rows[1]],next_cursor:""} : {items:[rows[0]],next_cursor:"next"};
    }
    if(path==="/v1/skills/resolve"){
      assert.equal(JSON.parse(opt.body).check_links,true);
      assert.deepEqual(JSON.parse(opt.body).refs,["water@latest-approved","compiler@latest-approved"]);
      return {items};
    }
    return versions.find(v=>path==="/v1/skill_versions/"+v.id+"?w=demo");
  };
  return {rows,items,versions,calls,doc,deps:{...house(doc),state,request,query:()=>"w=demo"}};
}

test("manual comparison is on demand, excludes self, crosses pages and keeps instructions literal",async()=>{
  const {skillPairView}=await import("./modules/skillPairView.mjs");
  const f=fixture(),panel=skillPairView(f.deps,f.rows[0]);
  f.doc.body.append(panel);
  panel.open=true;
  await panel.fire("toggle");
  assert.equal(f.calls.length,0);
  const click=label=>Array.from(panel.querySelectorAll("button")).find(b=>b.textContent===label).fire("click");
  await click("검색");
  assert.equal(panel.querySelector("select"),null);
  await click("다음");
  assert.equal(f.calls.length,2);
  await click("비교");
  assert.match(panel.textContent,/본문 · 다름/);
  assert.match(panel.textContent,/처음 다른 줄 · 2/);
  assert.match(panel.textContent,/보조 파일 지문 · 다름/);
  assert.ok(!panel.textContent.includes("hidden file"));
  assert.equal(panel.querySelector(".skill-companion-warning"),null);
  assert.deepEqual(Array.from(panel.querySelectorAll("pre")).map(p=>p.textContent),f.items.map(v=>v.instructions));
  const loading=click("비교");
  f.deps.state.token="other";
  await loading;
  assert.equal(panel.querySelector("pre"),null);
});

test("purpose literals use only the two selected approved instructions after authorization",async()=>{
  const {skillPairView}=await import("./modules/skillPairView.mjs");
  const f=fixture(["first\nCedarDial-QA-361", "compiler"]);
  const request=(path,opts)=>path==="/v1/search"?Promise.resolve({items:[{...f.versions[1],collection:"skill_versions"}]}):f.deps.request(path,opts);
  const panel=skillPairView({...f.deps,request},f.rows[0]);f.doc.body.append(panel);panel.open=true;
  const input=panel.querySelector("input"), click=text=>panel.querySelectorAll("button").find(b=>b.textContent===text).fire("click");
  input.value='CedarDial-QA-361 "hidden file"';await click("용도로 찾기");
  assert.ok(panel.querySelector(".skill-literal-note"));assert.equal(panel.querySelector("select").children.length,1);
  assert.equal(panel.querySelector(".skill-literal-checks"),null);
  await click("비교");
  const [left,right]=panel.querySelectorAll(".skill-literal-checks");
  assert.match(left.textContent,/CedarDial-QA-361 · 승인 SKILL.md에서 찾음 · L2/);
  assert.match(right.textContent,/CedarDial-QA-361 · 승인 SKILL.md에 없음/);
  assert.match(left.textContent,/hidden file · 승인 SKILL.md에 없음/);
  input.value="end-to-end comparisons";await input.fire("input");
  assert.equal(panel.querySelector(".skill-literal-checks"),null);
  await click("용도로 찾기");await click("비교");assert.equal(panel.querySelector(".skill-literal-checks"),null);
});

test("reject swapped, revoked, stale, cross-scope and tampered pairs",async()=>{
  const {approvedPairEvidence}=await import("./modules/skillSelectionView.mjs");
  const f=fixture();
  await assert.rejects(approvedPairEvidence(f.deps,f.rows[0],f.rows[0]));
  assert.equal(f.calls.length,0);
  for (const alter of [
    x=>x.items.reverse(), x=>x.items[1].error="denied", x=>x.rows[1].version_id="old",
    x=>x.versions[0].status="deprecated", x=>x.versions[0].scope={}, x=>x.versions[0].privacy_quarantined=true,
    x=>x.versions[1].text="bad", x=>x.items[1].instructions="bad",
    x=>x.items[0].missing_links=["../outside.md"], x=>x.items[1].missing_links=["guide.md"],
    x=>x.items[0].missing_links=["a","a"], x=>x.items[1].missing_links=["a\nb"],
    x=>x.items[0].missing_links=Array.from({length:33},(_,i)=>i+".md"),
    x=>x.items[1].bundle.files[0].content="bad", x=>x.versions[1].skill_bundle_sha256="bad"
  ]) {
    const x=fixture(); alter(x);
    await assert.rejects(approvedPairEvidence(x.deps,...x.rows));
  }
});

test("matching bodies do not imply matching files, absent manifests stay unknown",async()=>{
  const {approvedPairEvidence}=await import("./modules/skillSelectionView.mjs");
  const f=fixture();
  for (const k of ["instructions","content_hash"]) f.items[1][k]=f.items[0][k];
  f.rows[1].content_hash=f.rows[0].content_hash;
  for(const k of ["analysis","text","content_hash"]) f.versions[1][k]=f.versions[0][k];
  const [a,b]=await approvedPairEvidence(f.deps,...f.rows);
  assert.equal(a.bodyHash,b.bodyHash);
  assert.notEqual(a.bundleHash,b.bundleHash);
  delete f.rows[1].skill_bundle_sha256;
  delete f.versions[1].skill_bundle_sha256;
  delete f.items[1].bundle;
  assert.equal((await approvedPairEvidence(f.deps,...f.rows))[1].files,null);
});

test("early metadata and distant opposite instructions both stay visible with aligned line numbers",async()=>{
  const {skillPairView}=await import("./modules/skillPairView.mjs");
  const common=Array.from({length:600},(_,i)=>i%9===0?"공통 문단":"같은 내용");
  const bodies=[["버전 1",...common,"승인 전에는 보내지 마세요.","끝"].join("\n"),
    ["버전 2","새 메모",...common,"승인 전에도 보내세요.","끝"].join("\n")];
  const f=fixture(bodies),panel=skillPairView(f.deps,f.rows[0]);f.doc.body.append(panel);panel.open=true;
  await panel.fire("toggle");
  for(const label of ["검색","다음","비교"]) await panel.querySelectorAll("button").find(b=>b.textContent===label).fire("click");
  const diff=panel.querySelector(".skill-line-diff");
  assert.ok(diff.querySelectorAll(".skill-diff-remove").some(n=>n.textContent.includes("602 / · −승인 전에는 보내지 마세요.")));
  assert.ok(diff.querySelectorAll(".skill-diff-add").some(n=>n.textContent.includes("· / 603 +승인 전에도 보내세요.")));
  assert.ok(diff.textContent.includes("새 메모"));
  const fold=diff.querySelector("details");assert.ok(!fold.open);assert.equal(fold.querySelector("summary").textContent,"같은 줄 · 598");
  assert.equal(fold.querySelector("pre").tabIndex,0);
  assert.deepEqual(panel.querySelector(".skill-pair-columns").querySelectorAll("pre").map(p=>p.textContent),bodies);
});

test("bounded edits reconstruct both texts including blank lines, duplicates and CRLF",async()=>{
  const {lineDiff,renderLineDiff}=await import("./modules/skillLineDiff.mjs");
  const cases=["", "한 줄","\n","a\r\nb","반복\n반복","반복\n큰 변화\n반복","끝\n","시작\n끝"];
  for(const left of cases)for(const right of cases){
    const d=lineDiff(left,right);
    assert.deepEqual(d.rows.filter(r=>r.left).map(r=>r.left),d.a.map((_,i)=>i+1));
    assert.deepEqual(d.rows.filter(r=>r.right).map(r=>r.right),d.b.map((_,i)=>i+1));
    for(const r of d.rows.filter(r=>r.type==="same"))assert.equal(d.a[r.left-1],d.b[r.right-1]);
  }
  for(const [a,b] of [["a".repeat(131073),"a"],["a\n".repeat(8200),"a"],["x\n".repeat(200),"y\n".repeat(200)]]){
    assert.equal(lineDiff(a,b),null);
    const panel=renderLineDiff(fixture().deps,[{body:a,id:"a",version:1},{body:b,id:"b",version:1}]);
    assert.match(panel.textContent,/줄별 비교를 생략/);assert.equal(panel.querySelector(".skill-diff-line"),null);
  }
});

test("matching fingerprints preserve per-version access warnings and the missing path display cap",async()=>{
  const {skillPairView}=await import("./modules/skillPairView.mjs");
  const f=fixture(["same","same"]);
  const [guide]=f.items[0].bundle.files;
  const common={path:"a.md",content:"same file",sha256:sha("same file")};
  const files=[common,guide];
  const sha256=sha(files.map(file=>file.path+"\n"+file.sha256+"\n").join(""));
  f.items[0].bundle={sha256,files};
  f.items[1].bundle={sha256,files:[common,{path:guide.path,sha256:guide.sha256,size:guide.content.length,omitted:"secret"}]};
  for (const row of [...f.rows,...f.versions]) row.skill_bundle_sha256=sha256;
  f.items[0].missing_links=Array.from({length:32},(_,i)=>`ref/${i}.md`);
  const panel=skillPairView(f.deps,f.rows[0]);
  f.doc.body.append(panel);
  panel.open=true;
  for (const label of ["검색","다음","비교"]) await panel.querySelectorAll("button").find(b=>b.textContent===label).fire("click");
  assert.match(panel.textContent,/보조 파일 지문 · 같음/);
  const [left,right]=panel.querySelector(".skill-pair-columns").querySelectorAll("section");
  const [missing]=left.querySelectorAll(".skill-companion-warning");
  const [omitted]=right.querySelectorAll(".skill-companion-warning");
  assert.equal(left.querySelectorAll(".skill-companion-warning").length,1);
  assert.equal(right.querySelectorAll(".skill-companion-warning").length,1);
  assert.ok(!missing.open && !omitted.open);
  assert.equal(missing.querySelector("summary").textContent,"표시된 누락 경로 (최대 32개) · 32");
  assert.deepEqual(missing.querySelectorAll("code").map(n=>n.textContent),f.items[0].missing_links);
  assert.equal(omitted.querySelector("summary").textContent,"본문이 보류된 보조 파일 · 1");
  assert.equal(omitted.querySelector("li").textContent,"guide.md · 민감 정보");
  assert.equal(panel.querySelectorAll("select").at(-1).value,"guide.md");
  assert.ok(!panel.textContent.includes(guide.content));
});

test("purpose lookup sends only entered text and checks scope and approval before offering a peer",async()=>{
  const {purposeSkills}=await import("./modules/skillPairView.mjs");
  const f=fixture(), scope=f.deps.state.scope;
  const id="skill-"+sha("approved version"),other="skill-"+sha("foreign");
  let reads=0;const hit={id,scope,collection:"skill_versions",status:"active"};
  const deps={...f.deps,request:async(path,opt)=>{
    if(path==="/v1/search"){
      assert.deepEqual(JSON.parse(opt.body),{scope,query:"양식 검토",purpose:"skills",modes:["vector"],limit:6});
      return {items:[{...hit,id:other,scope:{...scope,project_id:"elsewhere"}},hit]};
    }
    assert.equal(path,"/v1/skill_versions/"+id+"?w=demo");reads++;
    return {...f.versions[1],id};
  }};
  const rows=await purposeSkills(deps,"양식 검토",()=>true);
  assert.equal(rows.length,1);assert.equal(rows[0].id,"compiler");assert.equal(rows[0].purposeEvidence,false);assert.equal(reads,1);
  assert.deepEqual(await purposeSkills(deps,"양식 검토",()=>false),[]);assert.equal(reads,1);
  const missing={...deps,request:async(path,opt)=>{
    if (path==="/v1/search") return {items:[{...hit,id:other},hit]};
    if (path.includes(other)) throw Object.assign(Error("deleted"),{status:404});
    return deps.request(path,opt);
  }};
  assert.deepEqual(await purposeSkills(missing,"양식 검토",()=>true),rows);
  const offline={...deps,request:async(path,opt)=>{
    if(path==="/v1/search") return deps.request(path,opt);
    throw Object.assign(Error("offline"),{status:503});
  }};
  await assert.rejects(purposeSkills(offline,"양식 검토",()=>true),/purpose_read_unavailable/);
  const denied={...deps,request:async(path,opt)=>path==="/v1/search"?deps.request(path,opt):{...f.versions[1],id,status:"candidate"}};
  assert.deepEqual(await purposeSkills(denied,"양식 검토",()=>true),[]);
});

test("purpose comparison guides an empty query, opens approved bodies, and recovers from an outage",async()=>{
  const {skillPairView}=await import("./modules/skillPairView.mjs");
  const f=fixture();
  let mode="ok";
  const request=async(path,options)=>{
    if(path!=="/v1/search") return f.deps.request(path,options);
    if(mode==="offline") throw Error("unavailable");
    if(mode==="empty") return {items:[]};
    const hit={...f.versions[1],collection:"skill_versions"};
    if (mode==="verified") hit.vector_match={space:"test",distance:0.25,max_distance:0.5};
    return {items:[hit]};
  };
  const panel=skillPairView({...f.deps,request},f.rows[0]);
  f.doc.body.append(panel);
  panel.open=true;
  const input=panel.querySelector("input");
  const click=label=>panel.querySelectorAll("button").find(b=>b.textContent===label).fire("click");
  input.value=" ";
  await click("용도로 찾기");
  assert.match(panel.textContent,/찾을 스킬의 용도를 입력하세요/);
  input.value="컴파일러";
  await click("용도로 찾기");
  assert.match(panel.querySelector("option").textContent,/의미 유사성 미확인/);
  assert.match(panel.textContent,/같은 작업을 하는지는 본문에서 확인/);
  await click("비교");
  assert.deepEqual(panel.querySelectorAll("pre").map(p=>p.textContent),f.items.map(i=>i.instructions));
  mode="verified";
  await click("용도로 찾기");
  assert.doesNotMatch(panel.querySelector("option").textContent,/미확인/);
  assert.match(panel.textContent,/입력한 용도와 가까운 순서/);
  mode="offline";
  await click("용도로 찾기");
  assert.match(panel.textContent,/이름으로 검색하세요/);
  assert.equal(panel.querySelector("select"),null);
  mode="empty";
  await click("용도로 찾기");
  assert.match(panel.textContent,/검색 결과 없음/);
  assert.equal(panel.querySelector("pre"),null);
});

test("purpose candidates require a complete server distance check before losing the unconfirmed label",async()=>{
  const {purposeSkills}=await import("./modules/skillPairView.mjs");
  const f=fixture(), version=f.versions[1];
  const valid={space:"test",distance:0.5,max_distance:0.5};
  for (const [match,expected] of [
    [valid,true],[{...valid,distance:0},true],[null,false],[{},false],
    [{...valid,space:" "},false],[{...valid,distance:0.51},false],
    [{...valid,distance:-0.1},false],[{...valid,distance:"0.1"},false],
    [{...valid,max_distance:2},false],[{...valid,max_distance:0},false],
  ]) {
    const deps={...f.deps,request:async(path,opt)=>path==="/v1/search" ?
      {items:[{...version,collection:"skill_versions",vector_match:match}]} : f.deps.request(path,opt)};
    const [candidate]=await purposeSkills(deps,"compare",()=>true);
    assert.equal(candidate.id,version.skill_id);
    assert.equal(candidate.purposeEvidence,expected);
  }
});
