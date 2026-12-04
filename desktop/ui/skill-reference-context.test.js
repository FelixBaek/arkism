const test=require("node:test"),assert=require("node:assert/strict"),{createHash}=require("node:crypto");
const {createDocument,house}=require("./testdata/views-dom.js");
const sha=s=>createHash("sha256").update(s).digest("hex");

test("root-variable command and inline paths preserve the documented line without matching other variables or commands",async()=>{
  const {referenceMentions}=await import("./modules/skillReferenceContext.mjs");
  const name="scripts/check.py";
  const lines=['python "${SKILL_ROOT}/scripts/check.py"','Use `${CLAUDE_SKILL_DIR}/scripts/check.py`.',
    'cat ${SKILL_ROOT}/scripts/check.py','python ${OTHER}/scripts/check.py','python /absolute/scripts/check.py',
    'python ${SKILL_ROOT}/scripts/check.py.old','python ${SKILL_ROOT}/scripts/check.py/part'];
  assert.deepEqual(referenceMentions(lines.join("\n"),name).map(m=>m.line),[1,2]);
});

test("sibling paths keep original coordinates and must re-resolve from approved source provenance",async()=>{
  const {referenceMentions,referenceContext}=await import("./modules/skillReferenceContext.mjs");
  const {repositoryDirectory}=await import("./modules/skillReferencePaths.mjs");
  const item={skill_id:"vendor/skills/current",provenance_summary:{source_path:"C:\\library\\vendor\\skills\\current\\SKILL.md"}};
  const dir=repositoryDirectory(item), name="skills/neighbor/references/quick guide.md";
  assert.equal(dir,"skills/current");
  const span="../neighbor/references/quick guide.md", text=["Read `"+span+"`.","```","`"+span+"`","```","A `../../../skills/neighbor/references/quick guide.md`.","Read `"+span+".other`.","[`"+span+"`](different.md)"].join("\n");
  const hits=referenceMentions(text,name,dir);assert.deepEqual(hits,[{line:1,at:6,kinds:["mention"]}]);
  const wrong=repositoryDirectory({...item,provenance_summary:{source_path:"C:/other/skills/current/SKILL.md"}});
  assert.equal(wrong,"");assert.deepEqual(referenceMentions(text,name,wrong),[]);
  const doc=createDocument(),deps={...house(doc),raw:n=>n,state:{scope:{}}};
  let freshDir=dir;
  const panel=referenceContext(deps,name,hits,async()=>({text,repositoryDir:freshDir}));
  doc.body.append(panel);panel.open=true;await panel.fire("toggle");assert.ok(panel.querySelector("pre").textContent.includes(span));
  freshDir="";await panel.fire("toggle");assert.equal(panel.querySelector("pre"),null);
});

test("example notation is per occurrence and never demotes an instruction, a link or an ambiguous line",async()=>{
  const {referenceMentions,referenceContext}=await import("./modules/skillReferenceContext.mjs");
  const name="refs/schema.md", text=[
    "- **Examples:** `refs/a.md` for policies, `refs/schema.md` for tables.",
    "Read [schema](./refs/schema.md#fields).",
    "Examples: `refs/schema.md`; then load `refs/schema.md`.",
    "예시: `refs/schema.md`",
    "```md", "[schema](refs/schema.md)", "Examples: `refs/schema.md`", "```",
    "Read `refs/schema.md` before making changes.", "Examples: [read](refs/schema.md)",
  ].join("\n");
  const hits=referenceMentions(text,name);
  assert.deepEqual(hits.map(h=>h.kinds),[["example"],["link"],["example","mention"],["example"],["mention"],["mention"],["mention"],["link"]]);
  const doc=createDocument(),deps={...house(doc),raw:n=>n,state:{scope:{}}};
  const panel=referenceContext(deps,name,hits,async()=>({text}));doc.body.append(panel);panel.open=true;await panel.fire("toggle");
  const summary=panel.querySelector("summary").textContent;
  for(const label of [name,"예시 목록","링크 표기","본문 언급"]) assert.ok(summary.includes(label));
  const picker=panel.querySelector("select");picker.value="3";await picker.fire("change");
  assert.match(panel.textContent,/L3 · 예시 목록 · 본문 언급/);
});

test("numbered reference context includes the fenced example introduction and skips different paths",async()=>{
  const {referenceMentions,referencePassages}=await import("./modules/skillReferenceContext.mjs");
  const name="refs/a.md", text=["For example:","","```text","refs/","`-- a.md","```","","Use ./refs/a.md.","refs/a.md.backup","older/refs/a.md","Use refs/a.md#examples"].join("\r\n");
  const hits=referenceMentions(text,name);assert.deepEqual(hits.map(h=>h.line),[8,11]);
  const [passage]=referencePassages(text,name,hits);
  assert.match(passage,/L1 \| For example:/);assert.match(passage,/› L8 \| Use \.\/refs\/a.md/);assert.match(passage,/› L11 \| Use refs\/a.md#examples/);
});
test("a later reference can join separated passages back to their fenced example introduction",async()=>{
  const {referenceMentions,referencePassages}=await import("./modules/skillReferenceContext.mjs");
  const name="refs/a.md";
  const lines=["Example source:","~~~text","first",name,...Array(7).fill("context"),name,"~~~","Review "+name];
  const text=lines.join("\n"), hits=referenceMentions(text,name);
  assert.deepEqual(hits.map(hit=>hit.line),[4,12,14]);
  const passages=referencePassages(text,name,hits);
  assert.equal(passages.length,1);
  const numbers=passages[0].split("\n").map(line=>Number(/L(\d+) \|/.exec(line)[1]));
  assert.deepEqual(numbers,lines.map((_,index)=>index+1));
  assert.match(passages[0],/L1 \| Example source:/);
});
test("later references remain selectable and stale replies never replace a new selection",async()=>{
  const {referenceContext,referenceMentions}=await import("./modules/skillReferenceContext.mjs");
  const doc=createDocument(), name="refs/a.md", text=Array.from({length:24},(_,i)=>i%5===0?name+" "+i:"sample").join("\n");
  let release,wait=false;const deps={...house(doc),raw:n=>n,state:{scope:{workspace_id:"w"},token:"old"}};
  const panel=referenceContext(deps,name,referenceMentions(text,name),async()=>{if(wait)await new Promise(r=>{release=r;});return {text};});
  doc.body.append(panel);panel.open=true;await panel.fire("toggle");
  const pick=panel.querySelector("select");assert.equal(pick.children.length,5);
  wait=true;pick.value="16";const delayed=pick.fire("change");wait=false;pick.value="21";await pick.fire("change");release();await delayed;
  assert.match(panel.querySelector("pre").textContent,/› L21/);assert.doesNotMatch(panel.querySelector("pre").textContent,/› L16/);
  wait=true;const stale=pick.fire("change");deps.state.token="different";release();await stale;assert.equal(panel.querySelector("pre"),null);
});
test("commentary requires the pinned approved body hash, active reference and current authorization",async()=>{
  const {readReferenceBody}=await import("./modules/skillSelectionView.mjs");
  const skill={id:"a",version_id:"v"},scope={workspace_id:"w"},body="Use refs/a.md",name="refs/a.md";
  const version={id:"v",skill_id:"a",scope,analysis:{content_hash:sha(body)}};
  const item={ref:"a@latest-approved",skill_id:"a",version_id:"v",instructions:body,content_hash:sha(body),missing_links:[name],latest_approved:true,validation_status:"active"};
  const deps={state:{scope},request:async()=>({items:[item]})};
  assert.deepEqual(await readReferenceBody(deps,skill,version,name,()=>true),{text:body,repositoryDir:""});
  for(const changed of [{instructions:"stale"},{version_id:"other"},{missing_links:[]},{latest_approved:false},{validation_status:"candidate"},{deprecated:true}]){
    await assert.rejects(readReferenceBody({...deps,request:async()=>({items:[{...item,...changed}]})},skill,version,name,()=>true));
  }
  for(const changed of [{privacy_quarantined:true},{content_erased:true},{scope:{workspace_id:"different"}}]){
    await assert.rejects(readReferenceBody(deps,skill,{...version,...changed},name,()=>true));
  }
});
