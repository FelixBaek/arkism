const test=require("node:test"), assert=require("node:assert/strict"),{createHash}=require("node:crypto");
const {createDocument,house}=require("./testdata/views-dom.js");
const sha=s=>createHash("sha256").update(s).digest("hex");
const id="demo",scope={workspace_id:"w"},versions=["skill-"+sha("one"),"skill-"+sha("two")],marker="never expose file contents";
function bundle(files) {return {sha256:sha(files.map(f=>f.path+"\n"+f.sha256+"\n").join("")),files};}
const inline=(path,content)=>({path,content,sha256:sha(content)});
function setup({legacy=false,missing=false,deny=false,invalid=false,delay=false,mutate=null,recordBundleHash=undefined}={}) {
  const doc=createDocument();globalThis.document=doc;
  const state={server:"local",token:"tokenA",scope:{...scope},view:"skills",selected:"skill:demo"},calls=[];
  const skill={id,scope,active_version:versions[legacy?0:1],version_history:legacy?undefined:versions};
  const analysis={content_hash:sha("same"),input_format:"text"};
  const text=JSON.stringify(analysis);
  const b1=bundle([inline("guide.md",marker),inline("old.md",marker)]);
  const b2=bundle([inline("added.md",marker),{path:"guide.md",sha256:sha(marker),omitted:"binary",size:marker.length}]);
  let release; const gate=new Promise(resolve=>release=resolve);
  const req=async(path,opt)=>{
    calls.push([path,opt?.method||"GET"]);
    if(path.startsWith("/v1/skills/demo?"))return skill;
    if(path==="/v1/skills/resolve"){
      if(delay)await gate;
      const {refs}=JSON.parse(opt.body);
      const items=refs.map(ref=>{
        const i=legacy||ref.endsWith("@1")?0:1;
        return {ref,version_id:versions[i],resolved_version:i+1,skill_id:id,instructions:"same",content_hash:sha("same"),
          requirements:{reads:true,writes:!!i,secret_names:i?["PRIVATE-NEW"]:["PRIVATE-OLD"]},bundle:i?b2:missing?undefined:b1};
      });
      if(mutate)mutate(items,refs);
      return {items};
    }
    const i=versions.findIndex(v=>path.startsWith("/v1/skill_versions/"+v+"?"));
    if(deny||i<0)throw Error("denied");
    return {id:versions[i],skill_bundle_sha256:recordBundleHash,skill_id:id,scope:invalid?{...scope,user_id:"other"}:scope,text,content_hash:sha(text),analysis};
  };
  return {deps:{el:house(doc).el,state,request:req,query:()=>"q=1"},doc,calls,release};
}
async function start(options) {
  const {skillSelectionView}=await import("./modules/skillSelectionView.mjs");
  const ctx=setup(options),panel=skillSelectionView(ctx.deps,id);ctx.doc.body.append(panel);
  assert.equal(ctx.calls.length,0);panel.open=true;
  return {...ctx,panel,loading:panel.fire("toggle")};
}
test("selected versus live approved version, exact file picker, hashes only",async()=>{
  const s=await start();await s.loading;
  assert.match(s.panel.textContent,/선택 1판 · 최신 승인 2판 · 본문 같음/);
  assert.match(s.panel.textContent,/쓰기 · 변경/);
  assert.doesNotMatch(s.panel.textContent,/PRIVATE-NEW|PRIVATE-OLD|never expose/);
  const [version,file]=s.panel.querySelectorAll("select");
  assert.match(file.textContent,/added.md · 추가/);assert.match(file.textContent,/old.md · 삭제/);
  file.value="guide.md";await file.fire("change");assert.match(s.panel.textContent,/지문만 제공 \(바이너리\)/);assert.match(s.panel.textContent,new RegExp(sha(marker)));
  version.value="1";await version.fire("change");assert.match(s.panel.textContent,/선택 2판 · 최신 승인 2판/);
  assert(s.calls.every(([path,method])=>method==="GET"||path==="/v1/skills/resolve"&&method==="POST"));
});
test("missing historical manifest remains unknown",async()=>{
  const s=await start({missing:true});await s.loading;assert.match(s.panel.textContent,/선택판 명세 미기재/);
  assert.match(s.panel.querySelectorAll("select")[1].textContent,/added.md · 확인 불가/);
});
test("inaccessible or wrong-scope version never publishes metadata",async()=>{
  for(const opt of [{deny:true},{invalid:true}]){const s=await start(opt);await s.loading;assert.match(s.panel.textContent,/확인할 수 없어요/);assert.doesNotMatch(s.panel.textContent,/보조 파일 비교|guide.md/);}
});
test("late resolve discarded when changing skill, closing or changing credentials",async()=>{
  for(const act of [s=>s.deps.state.selected="other",s=>s.panel.open=false,s=>s.deps.state.token="new"]){
    const s=await start({delay:true});await new Promise(r=>setImmediate(r));act(s);s.release();await s.loading;assert(!s.calls.some(([p])=>p.includes("/skill_versions/")));assert.doesNotMatch(s.panel.textContent,/최신 승인 2판|guide.md/);
  }
});

test("rejects contradictory numbered skill references before reading version records",async()=>{
  const faults=[
    items=>items[0].resolved_version=0,
    items=>items[0].resolved_version=1.5,
    items=>items[0].resolved_version=String(items[0].resolved_version),
    items=>items[0].resolved_version=items[1].resolved_version,
    items=>items[1].version_id=items[0].version_id,
    items=>items[1].resolved_version=Number.MAX_SAFE_INTEGER+1,
  ];
  for(const mutate of faults){
    const s=await start({mutate});await s.loading;
    assert.match(s.panel.textContent,/확인할 수 없어요/);
    assert(!s.calls.some(([p])=>p.includes("/skill_versions/")));
  }
});
test("same version ID with different self-consistent body hashes is refused",async()=>{
  const s=await start({mutate:(items,refs)=>{
    if(refs[0].endsWith("@2")){
      items[1].instructions="different but correctly hashed";items[1].content_hash=sha(items[1].instructions);
    }
  }});
  await s.loading;
  const selector=s.panel.querySelector("select");
  const reads=s.calls.filter(([p])=>p.includes("/skill_versions/")).length;
  selector.value="1";await selector.fire("change");
  assert.match(s.panel.textContent,/확인할 수 없어요/);
  assert.doesNotMatch(s.panel.textContent,/different but correctly hashed|보조 파일 비교/);
  assert.equal(s.calls.filter(([p])=>p.includes("/skill_versions/")).length,reads);
});

test("switching versions displays the selected verified instructions", async () => {
  const s = await start({mutate(items) {
    for (const item of items) {
      item.instructions = "Guidance for version " + item.resolved_version;
      item.content_hash = sha(item.instructions);
    }
  }});
  await s.loading;
  const pick = s.panel.querySelector("select");
  for (const n of [1, 2, 1]) {
    pick.value = String(n - 1);
    await pick.fire("change");
    assert.equal(s.panel.querySelector("pre").textContent, "Guidance for version " + n);
    assert(s.panel.textContent.includes("선택한 " + n + "판 지침 보기"));
  }
});

test("only a first-page unsupported request can retry the capped legacy resolve", async () => {
  const {approvedCompanionFiles}=await import("./modules/skillSelectionView.mjs");
  const skill={id,version_id:versions[1]},version={id:versions[1],skill_id:id};
  const item={ref:"demo@latest-approved",skill_id:id,version_id:version.id,
    missing_links:Array.from({length:32},(_,i)=>i+".md")};
  const calls=[];
  let status=400;
  const deps={state:{scope},request:async(_path,options)=>{
    const body=JSON.parse(options.body);
    calls.push(body.missing_links_offset);
    if (body.missing_links_offset!==undefined) throw Object.assign(Error(),{status});
    return {items:[item]};
  }};
  const page=await approvedCompanionFiles(deps,skill,version,0);
  assert.equal(page.total,null);
  assert.equal(page.missing.length,32);
  assert.deepEqual(calls,[0,undefined]);
  calls.length=0;
  await assert.rejects(approvedCompanionFiles(deps,skill,version,32));
  assert.deepEqual(calls,[32]);
  calls.length=0;
  status=403;
  await assert.rejects(approvedCompanionFiles(deps,skill,version,0));
  assert.deepEqual(calls,[0]);
});

test("approved companion list binds bytes to the opened version and exposes only file metadata", async () => {
  const {approvedCompanionFiles}=await import("./modules/skillSelectionView.mjs");
  const b=bundle([inline("reference.md",marker)]);
  const item={ref:"demo@latest-approved",skill_id:id,version_id:versions[1],bundle:b};
  const deps={state:{scope},request:async()=>({items:[item]})};
  const skill={id,version_id:versions[1]}, version={id:versions[1],skill_id:id,skill_bundle_sha256:b.sha256};
  for (const missing_links of [["../outside.md"], ["reference.md"], ["SKILL.md"], [""], [42], Array(33).fill("absent.md")]) {
    item.missing_links = missing_links;
    await assert.rejects(approvedCompanionFiles(deps,skill,version));
  }
  delete item.missing_links;
  const {files}=await approvedCompanionFiles(deps,skill,version);
  assert.deepEqual([...files.keys()],["reference.md"]);
  assert.ok(!JSON.stringify([...files]).includes(marker));
  await assert.rejects(approvedCompanionFiles(deps,skill,{...version,id:versions[0]}));
  item.bundle=null;
  await assert.rejects(approvedCompanionFiles(deps,skill,version));
  assert.deepEqual(await approvedCompanionFiles(deps,skill,{...version,skill_bundle_sha256:""}),{files:null,missing:[],excerpts:new Map()});
  item.missing_links=["refs/example.md"];
  item.instructions="Introduction\nExamples: use `refs/example.md` to illustrate a data table.";
  item.content_hash=sha(item.instructions);
  Object.assign(item,{latest_approved:true,validation_status:"active"});
  const current={...version,scope,skill_bundle_sha256:"",analysis:{content_hash:item.content_hash}};
  const {excerpts}=await approvedCompanionFiles(deps,skill,current);
  assert.deepEqual(excerpts.get("refs/example.md"),[{line:2,at:15,kinds:["mention"]}]);
  assert.equal((await approvedCompanionFiles(deps,skill,{...current,content_erased:true})).excerpts.size,0);
  item.instructions+=" changed";
  assert.equal((await approvedCompanionFiles(deps,skill,current)).excerpts.size,0);
});

test("legacy active-only parents require both references to resolve to version one",async()=>{
  const s=await start({legacy:true});await s.loading;
  assert.match(s.panel.textContent,/선택 1판 · 최신 승인 1판/);
  const bad=await start({legacy:true,mutate:items=>{items[1].resolved_version=2;}});
  await bad.loading;
  assert.match(bad.panel.textContent,/확인할 수 없어요/);
});

test("local ZIP requires a verified preview and separate scoped submission", async () => {
  const { skillZipRepair } = await import("./modules/skillZipRepair.mjs");
  const doc = createDocument(), state = { mode:"remote", server:"http://127.0.0.1:18091", scope };
  const skill = { id, active_version:versions[0] }, version = { id:versions[0], kind:"imported_skill_baseline", analysis:{} };
  const files = bundle([inline("guide.md", marker),{path:"helper.py",omitted:"secret",size:6,sha256:sha("hidden")}]);
  const requests = [];
  let reviews = 0, broken = false, failure;
  const deps = { ...house(doc), state, raw:x=>x, request:async (path,opt) => {
    assert.equal(path, "/v1/skills/import");
    const input = JSON.parse(opt.body);
    requests.push(input);
    if (failure) throw failure;
    if (broken) return {};
    if (!input.zip_repair.reviewed_sha256) return {skill, record:version, repair_preview:files};
    return { skill, record:{skill_id:id, status:"candidate", base_version:version.id, skill_bundle_sha256:files.sha256} };
  }};
  const existing = new Map([["helper.py",{sha256:sha("hidden"),omitted:"secret",size:6}]]);
  const build = () => skillZipRepair(deps,skill,version,["guide.md","other.md"],()=>reviews++,existing);
  assert.equal(build(),null);
  state.mode="local";
  const panel = build();
  doc.body.append(panel);
  const input = panel.querySelector("input");
  input.files = [{size:2*1024*1024+1}];
  await input.fire("change");
  assert.equal(requests.length,0);
  assert.ok(panel.textContent.includes("선택한 ZIP이 2 MiB를 초과해요. 2 MiB 이하인 ZIP을 선택하세요."));
  input.files = [new Blob(["sample"])];
  await input.fire("change");
  assert.equal(requests.length,1);
  assert.equal(requests[0].zip_repair.reviewed_sha256,undefined);
  assert.ok(panel.textContent.includes(marker));
  assert.ok(panel.textContent.includes("other.md"));
  assert.ok(panel.textContent.includes("해시만 보관"));
  const action = panel.querySelector("button");
  state.scope = {};
  await action.fire("click");
  assert.equal(requests.length,1);
  state.scope = scope;
  await action.fire("click");
  assert.equal(reviews,1);
  assert.equal(requests[1].zip_repair.reviewed_sha256,files.sha256);
  assert.equal(requests[1].zip_repair.archive,requests[0].zip_repair.archive);
  existing.get("helper.py").sha256 = sha("changed");
  await input.fire("change");
  assert.ok(!panel.querySelector("button"));
  existing.get("helper.py").sha256 = sha("hidden");
  failure = Object.assign(new Error(), {code:"zip_repair_non_text",entry:"assets/logo.png"});
  await input.fire("change");
  assert.match(panel.textContent, /바이너리 파일을 빼고/);
  assert.match(panel.textContent, /assets\/logo\.png/);
  assert.ok(!panel.querySelector("button"));
  failure.entry = "assets/\u202Eunsafe.png";
  await input.fire("change");
  assert.doesNotMatch(panel.textContent, /unsafe/);
  failure = undefined;
  await input.fire("change");
  broken = true;
  await panel.querySelector("button").fire("click");
  assert.equal(reviews,1);
  await input.fire("change");
  assert.ok(!panel.querySelector("button"));
});

test("verified local document copies require the selected record fingerprint and identical bytes", async () => {
  const candidate=bundle([{path:"assets/reference.xlsx",sha256:sha("local"),size:5,omitted:"binary"}]);
  const mutate=items=>{items[0].bundle=candidate;};
  const open=async hash=>{
    const s=await start({mutate,recordBundleHash:hash});await s.loading;
    const path=s.panel.querySelectorAll("select").at(-1);
    path.value="assets/reference.xlsx";await path.fire("change");
    return s;
  };
  const unmatched=await open(sha("another bundle"));
  assert.equal(unmatched.panel.querySelector("input"),null);
  const s=await open(candidate.sha256), input=s.panel.querySelector("input");
  const requestCount=s.calls.length;
  for(const [content,accepted] of [["other",false],["local",true],["bad",false]]){
    input.files=[new Blob([content])];await input.fire("change");
    assert.equal(s.panel.textContent.includes("검증된 사본 저장"),accepted);
    assert.equal(s.calls.length,requestCount);
  }
});

test("local companion verification includes non-Office files and excludes withheld secrets", async () => {
  for (const reason of ["binary","too_large","limit","secret"]) {
    const path = "kit/diagram.mjs";
    const candidate = bundle([{path,sha256:sha("atlas"),size:5,omitted:reason}]);
    const s = await start({mutate:items=>{items[0].bundle=candidate;},recordBundleHash:candidate.sha256});
    await s.loading;
    const file = s.panel.querySelectorAll("select").at(-1);
    file.value=path; await file.fire("change");
    const input=s.panel.querySelector("input");
    if (reason==="secret") { assert.equal(input,null); continue; }
    assert.equal(input.accept,".mjs");
    const before=s.calls.length;
    for (const [body,match] of [["alias",false],["atlas",true]]) {
      input.files=[new File([body],"diagram.mjs")]; await input.fire("change");
      assert.equal(s.panel.textContent.includes("검증된 사본 저장"),match);
    }
    assert.equal(s.calls.length,before);
  }
});
