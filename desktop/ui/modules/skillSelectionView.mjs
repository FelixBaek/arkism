import { referenceMentions } from "./skillReferenceContext.mjs";
import { repositoryDirectory } from "./skillReferencePaths.mjs";
export const omissionReason = { binary: "바이너리", too_large: "파일 크기", limit: "전체 용량", secret: "민감 정보" };
const scopeKeys = ["workspace_id", "project_id", "user_id", "agent_id"];
const encoder = new TextEncoder();
const hashPattern = /^[0-9a-f]{64}$/;
const fields = {
  analysis: { problem:"목적", use_when:"사용 조건", avoid_when:"피해야 할 조건", input_format:"입력 형식", output_format:"출력 형식", success_criteria:"성공 기준", failure_types:"실패 유형" },
  requirements: { tools:"도구", apis:"API", permissions:"권한", secret_names:"비밀 이름", irreversible_actions:"되돌릴 수 없는 작업", environments:"환경", dependencies:"의존성", reads:"읽기", writes:"쓰기", external_transfer:"외부 전송" },
  resolution: { compatibility:"런타임 호환 정보" },
};
async function sha(text) {
  const bytes = await crypto.subtle.digest("SHA-256", encoder.encode(text));
  return Array.from(new Uint8Array(bytes), b => b.toString(16).padStart(2, "0")).join("");
}
function fail() { throw Error("invalid_selection_evidence"); }
export function matchesScope(row, scope) {
  return row?.scope && scopeKeys.every(k => (row.scope[k] || "") === (scope[k] || "")) && !row.content_erased && !row.privacy_quarantined;
}

export async function manifest(bundle) {
  if (bundle == null) return null;
  if (!hashPattern.test(bundle.sha256) || !Array.isArray(bundle.files) || bundle.files.length > 2048) fail();
  let previous = "";
  const files = new Map();
  const manifestLines = [];
  for (const f of bundle.files) {
    if (!f || typeof f.path !== "string" || !f.path || f.path.length > 512 || files.has(f.path) ||
        (/[\\:]/.test(f.path) || Array.from(f.path).some(c => c.charCodeAt(0) < 32 || c.charCodeAt(0) === 127)) || f.path.split("/").some(s => !s || s.startsWith(".")) || !hashPattern.test(f.sha256)) fail();
    // Go sorts paths as UTF-8 bytes. JavaScript's UTF-16 order differs for some Unicode names.
    if (previous && compareUTF8(previous, f.path) >= 0) fail();
    previous = f.path;
    const hashOnly = Object.hasOwn(f, "omitted");
    if (hashOnly) {
      if (Object.hasOwn(f,"content") || !["binary","too_large","limit","secret"].includes(f.omitted) || !Number.isSafeInteger(f.size) || f.size <= 0) fail();
    } else if (typeof f.content !== "string" || await sha(f.content) !== f.sha256) fail();
    files.set(f.path, { sha256:f.sha256, omitted:hashOnly ? f.omitted : "", size:hashOnly ? f.size : encoder.encode(f.content).length });
    manifestLines.push(f.path + "\n" + f.sha256 + "\n");
  }
  if (await sha(manifestLines.join("")) !== bundle.sha256) fail();
  return files;
}
async function approvedItem(deps, skill, version, check_links, missing_links_offset) {
  const ref = skill.id + "@latest-approved";
  const batch = await deps.request("/v1/skills/resolve", { method: "POST", body: JSON.stringify({ scope: deps.state.scope, refs: [ref], check_links, missing_links_offset }) });
  const item = batch?.items?.[0];
  if (batch?.items?.length !== 1 || !item || item.error || item.ref !== ref || item.skill_id !== skill.id ||
      item.version_id !== skill.version_id || version.id !== item.version_id || version.skill_id !== skill.id ||
      (version.skill_bundle_sha256 || "") !== (item.bundle?.sha256 || "")) fail();
  return item;
}

export async function approvedCompanionFiles(deps, skill, version, offset) {
  let item;
  try {
    item = await approvedItem(deps, skill, version, true, offset);
  } catch (error) {
    if (offset !== 0 || error.status !== 400) throw error;
    item = await approvedItem(deps, skill, version, true);
  }
  const evidence = await companionEvidence(item);
  const expected = version.analysis?.content_hash || skill.content_hash;
  const excerpts = new Map();
  if (evidence.missing.length && matchesScope(version,deps.state.scope) && item.latest_approved===true &&
      item.validation_status==="active" && !item.deprecated && hashPattern.test(expected) && item.content_hash === expected &&
      typeof item.instructions === "string" && await sha(item.instructions) === expected) {
    for (const name of evidence.missing) {
      const mentions = referenceMentions(item.instructions,name,repositoryDirectory(item));
      if (mentions.length) excerpts.set(name,mentions);
    }
  }
  if (offset !== undefined) {
    const total=item.missing_links_total;
    if (offset === 0 && total === undefined) return {...evidence,excerpts,total:evidence.missing.length < 32 ? evidence.missing.length : null};
    if (!Number.isSafeInteger(total) || total<0 || evidence.missing.length !== Math.min(32, Math.max(0,total-offset))) fail();
    return {...evidence,excerpts,total};
  }
  return {...evidence, excerpts};
}

export async function readReferenceBody(deps,skill,version,name,live,offset) {
  if (!live() || !matchesScope(version,deps.state.scope)) fail();
  const item = await approvedItem(deps,skill,version,true,offset);
  const expected = version.analysis?.content_hash || skill.content_hash;
  if (!live() || item.latest_approved !== true || item.validation_status !== "active" || item.deprecated ||
      !hashPattern.test(expected) || item.content_hash !== expected ||
      !Array.isArray(item.missing_links) || !item.missing_links.includes(name) ||
      typeof item.instructions !== "string" || await sha(item.instructions) !== expected || !live()) fail();
  return {text:item.instructions,repositoryDir:repositoryDirectory(item)};
}

async function companionEvidence(item) {
  const files = await manifest(item.bundle);
  const missing = item.missing_links ?? [];
  if (!Array.isArray(missing) || missing.length > 32 || new Set(missing).size !== missing.length || missing.some(name =>
      typeof name !== "string" || name.length > 512 || name === "SKILL.md" || files?.has(name) ||
      Array.from(name).some(c => c.charCodeAt(0) < 32 || c.charCodeAt(0) === 127) ||
      /[\\:]/.test(name) || name.split("/").some(part => !part || part.startsWith(".")))) fail();
  return { files, missing };
}

// Resolve both current approvals together, then bind each response to its
// own scoped, fingerprinted version. Never infer equality from catalog text.
export async function approvedPairEvidence(deps, left, right, current = () => true) {
  if (!left?.id || !right?.id || left.id === right.id || !current()) fail();
  const rows = [left, right], scope = {...deps.state.scope}, query = deps.query();
  const refs = rows.map(row => row.id + "@latest-approved");
  const batch = await deps.request("/v1/skills/resolve", {method:"POST",body:JSON.stringify({scope,refs,check_links:true})});
  if (!current() || !Array.isArray(batch?.items) || batch.items.length !== 2) fail();
  const pair = await Promise.all(rows.map(async (row, i) => {
    const item = batch.items[i];
    if (!item || item.error || item.ref !== refs[i] || item.skill_id !== row.id ||
        !row.version_id || row.version_id !== item.version_id || !Number.isSafeInteger(item.resolved_version) ||
        item.resolved_version < 1 || typeof item.instructions !== "string" ||
        (row.content_hash && row.content_hash !== item.content_hash) ||
        await sha(item.instructions) !== item.content_hash || !current()) fail();
    const v = await deps.request("/v1/skill_versions/" + encodeURIComponent(item.version_id) + "?" + query);
    if (!current() || !matchesScope(v, scope) || v.status !== "active" || !v.approved_by ||
        v.id !== item.version_id || v.skill_id !== row.id || typeof v.text !== "string" ||
        await sha(v.text) !== v.content_hash || v.analysis?.content_hash !== item.content_hash) fail();
    const bundleHash = item.bundle?.sha256 || "";
    if ((v.skill_bundle_sha256 || "") !== bundleHash ||
        (row.skill_bundle_sha256 && row.skill_bundle_sha256 !== bundleHash)) fail();
    return {id:row.id, name:row.name, version:item.resolved_version, body:item.instructions,
      bodyHash:item.content_hash, bundleHash, ...await companionEvidence(item)};
  }));
  if (!current()) fail();
  return pair;
}

export function companionPreview(deps, skill, version, name, digest, label, readHistoryFile) {
  const details = deps.el("details"), summary = deps.el("summary", "v4s-link"), body = deps.el("div");
  summary.append(label);
  details.append(summary, body);
  const generation = deps.generation;
  let turn = 0;
  details.addEventListener("toggle", async () => {
    const ticket = ++turn;
    body.replaceChildren();
    if (!details.open) return;
    const live = () => details.open && details.isConnected && ticket === turn && deps.generation === generation;
    body.append(deps.el("small", "meta", "불러오는 중…"));
    try {
      if (!matchesScope(version, deps.state.scope)) fail();
      const text = readHistoryFile ? await readHistoryFile(live) : await approvedText();
      async function approvedText() {
        const { bundle } = await approvedItem(deps, skill, version);
        const files = await manifest(bundle);
        const file = files?.get(name);
        if (!file || file.omitted || file.sha256 !== digest) fail();
        return bundle.files.find(f => f.path === name).content;
      }
      if (!live()) return;
      const pre = deps.el("pre", "skill-instructions");
      pre.translate = false;
      pre.textContent = text;
      body.replaceChildren(pre);
    } catch {
      if (live()) body.replaceChildren(deps.el("small", "meta", "불러오지 못했어요. 연결과 접근 권한을 확인하고 다시 조회하세요."));
    }
  });
  return details;
}
export function compareUTF8(left, right) {
  const a=encoder.encode(left), b=encoder.encode(right);
  for (let n=0; n<Math.min(a.length,b.length); n++) if (a[n] !== b[n]) return a[n]-b[n];
  return a.length-b.length;
}
function fieldValue(group, value) {
  if (value == null || value === "" || (Array.isArray(value) && !value.length)) return null;
  if (Array.isArray(value) && group === "requirements") return [...new Set(value)].sort(compareUTF8);
  if (typeof value === "object" && !Array.isArray(value)) return Object.fromEntries(Object.entries(value).sort(([a],[b]) => compareUTF8(a,b)));
  return value;
}
async function selectionItems(deps,skill,pins,isCurrent,historyFile,checkLinks,offset) {
  const scope = {...deps.state.scope}, query = deps.query();
  if (!isCurrent() || pins.some(pin => !Number.isSafeInteger(pin.number) || pin.number < 1 ||
      pin.number > skill.version_history.length)) fail();
  const refs = pins.map(pin=>pin.ref);
  const batch = await deps.request("/v1/skills/resolve", {method:"POST",body:JSON.stringify({scope,refs,...(checkLinks ? {check_links:true,missing_links_offset:offset} : {})})});
  if (!isCurrent() || !Array.isArray(batch?.items) || batch.items.length !== refs.length) fail();
  for (const [i,item] of batch.items.entries()) {
    const {number,ref} = pins[i], expected = skill.version_history[number - 1];
    if (!item || item.error || item.ref !== ref || item.skill_id !== skill.id ||
        item.resolved_version !== number || !/^skill-[0-9a-f]{64}$/.test(expected) ||
        item.version_id !== expected || !hashPattern.test(item.content_hash) || typeof item.instructions !== "string") fail();
  }
  if (batch.items.length === 2) {
    const [selected,latest] = batch.items;
    const sameID = selected.version_id === latest.version_id;
    if (sameID !== (selected.resolved_version === latest.resolved_version) ||
        (sameID && selected.content_hash !== latest.content_hash)) fail();
  }
  const cache = new Map();
  const pair = await Promise.all(batch.items.map(async item => {
    const expected = item.version_id;
    if (await sha(item.instructions) !== item.content_hash) fail();
    if (!isCurrent()) fail();
    if (!cache.has(expected)) cache.set(expected, deps.request("/v1/skill_versions/"+encodeURIComponent(expected)+"?"+query));
    const v=await cache.get(expected);
    if (!matchesScope(v,scope) || v.id!==expected || v.skill_id!==skill.id || typeof v.text!=="string" || await sha(v.text)!==v.content_hash) fail();
    let analysis=v.analysis;
    if (!analysis) { try {analysis=JSON.parse(v.text);} catch {analysis=null;} }
    const files = await manifest(item.bundle);
    let history;
    if (historyFile) {
      if (v.status !== item.validation_status || item.deprecated || !analysis || analysis.content_hash !== item.content_hash ||
          (v.skill_bundle_sha256 || "") !== (item.bundle?.sha256 || "") || !isCurrent()) fail();
      history = {status:v.status, approved:!!v.approved_by, source:item.provenance_summary?.source_path,
        base:v.base_version, repairBase:v.skill_zip_repair_base, bundleHash:v.skill_bundle_sha256,
        current:item.latest_approved, missing:item.missing_links || []};
      if (item === batch.items[0] && historyFile.path && !files?.get(historyFile.path)?.omitted) {
        history.text = item.bundle?.files.find(f => f.path === historyFile.path)?.content;
      }
    }
    return {history,status:v.status,version:item.resolved_version,id:expected,hash:item.content_hash,instructions:item.instructions,analysis:analysis?.content_hash===item.content_hash ? analysis : {},
      requirements:item.requirements || {}, resolution:{compatibility:item.compatibility}, files, bundleVerified:!!item.bundle && v.skill_bundle_sha256===item.bundle.sha256};
  }));
  if (!isCurrent()) fail();
  return pair;
}

function activePin(skill) {
  return {ref:skill.id+"@latest-approved",number:skill.version_history.indexOf(skill.active_version)+1};
}
function historyPin(skill,index) {
  return {ref:skill.id+"@"+(index+1),number:index+1};
}
export async function historyApprovedEvidence(deps,skill,current,offset) {
  const [approved] = await selectionItems(deps,skill,[activePin(skill)],current,{},true,offset);
  return approved;
}
export async function historyVersionEvidence(deps,skill,index,current) {
  const [selected] = await selectionItems(deps,skill,[historyPin(skill,index)],current,{},false);
  return selected;
}

export async function selectionEvidence(deps, skill, index, isCurrent = () => true, historyFile) {
  const [a,b] = await selectionItems(deps,skill,[historyPin(skill,index),activePin(skill)],isCurrent,historyFile,!!historyFile,historyFile?.offset);
  const changes=[];
  if (historyFile) return {a,b,changes};
  for (const [group, names] of Object.entries(fields)) for(const [field,label] of Object.entries(names)) {
    const x=fieldValue(group,a[group][field]), y=fieldValue(group,b[group][field]);
    const status=x===null && y===null ? "양쪽 미기재" : x===null || y===null ? "한쪽 미기재" : JSON.stringify(x)===JSON.stringify(y) ? "같음" : "변경";
    const display = v => v===null ? "미기재" : field==="secret_names" && Array.isArray(v) ? v.length+"개" : Array.isArray(v) ? v.join(", ") : typeof v==="object" ? JSON.stringify(v) : String(v);
    changes.push({label,status,left:display(x),right:display(y)});
  }
  return {a,b,changes};
}
// Some companions are pinned by hash. Copy user-selected bytes only
// after matching the selected version, without sending the file to the server.
function verifiedFileCopy(el, path, evidence, live) {
  const area = el("div"), label = el("label","field","대조할 원본 파일 선택");
  const picker = el("input"), status = el("p","meta");
  picker.type = "file";
  const extension = path.split("/").pop().match(/\.[a-z0-9]+$/i);
  if (extension) picker.accept = extension[0];
  status.setAttribute("aria-live","polite");
  label.append(picker);
  area.append(label,status);
  let sequence = 0;
  picker.addEventListener("change", async () => {
    const current = ++sequence, chosen = picker.files?.[0];
    status.replaceChildren();
    const valid = () => current === sequence && area.isConnected && live();
    if (!chosen || !valid()) return;
    try {
      if (chosen.size === evidence.size) {
        const bytes = await chosen.arrayBuffer();
        const digest = new Uint8Array(await crypto.subtle.digest("SHA-256",bytes));
        if (!valid()) return;
        if (Array.from(digest,b=>b.toString(16).padStart(2,"0")).join("") === evidence.sha256) {
          const copy = new Blob([bytes]), save = el("button","btn small","검증된 사본 저장");
          save.type = "button";
          save.addEventListener("click", () => {
            if (!valid()) return;
            const url = URL.createObjectURL(copy), link = el("a");
            link.href = url;
            // Preserve the canonical Office template name and the local name for other file types.
            link.download = /^assets\/reference\.(docx|pptx|xlsx)$/.test(path) ? path.split("/").pop() : chosen.name;
            area.append(link);
            try { link.click(); } finally { link.remove(); setTimeout(()=>URL.revokeObjectURL(url),60000); }
          });
          status.append(save);
          return;
        }
      }
      if (valid()) status.textContent = "선택한 파일이 이 버전과 일치하지 않아요.";
    } catch {
      if (valid()) status.textContent = "파일을 읽지 못했어요. 파일을 다시 선택하세요.";
    }
  });
  return area;
}

// back(version id): where a person goes back to an earlier version; the view itself changes nothing.
export function skillSelectionView(deps,skillID,preferred,back) {
  const {el,state}=deps;
  const panel=el("details","skill-selection-compare"),inner=el("div");
  panel.append(el("summary","","승인 버전 비교"),inner);
  const owner=() => JSON.stringify([state.server,state.token,state.scope,state.view,state.selected,state.skillPage]);
  const origin=owner();
  let turn=0;
  const live=n=>n===turn && panel.open && panel.isConnected && origin===owner();
  const warn=()=>el("p","meta","선택한 버전과 최신 승인판을 확인할 수 없어요. 접근 권한과 버전 상태를 확인해 주세요.");
  async function open(){
    const n=++turn;
    inner.replaceChildren();
    if (!panel.open) return;
    inner.append(el("p","meta","버전 기록을 읽는 중…"));
    try {
      const skill=await deps.request("/v1/skills/"+encodeURIComponent(skillID)+"?"+deps.query());
      if (!live(n)) return;
      // Match skillHistory in the engine. Both @1 and @latest-approved
      // must still resolve to this exact ID and pass all fingerprint checks.
      if (skill?.active_version && (skill.version_history == null ||
          (Array.isArray(skill.version_history) && !skill.version_history.length))) {
        skill.version_history = [skill.active_version];
      }
      if (!matchesScope(skill,state.scope) || skill.id!==skillID || !Array.isArray(skill.version_history) || !skill.version_history.includes(skill.active_version) ||
          new Set(skill.version_history).size!==skill.version_history.length) fail();
      const pick=el("select"),label=el("label","field","최신 승인판과 비교할 버전"),result=el("div");
      label.append(pick);
      skill.version_history.forEach((id,i)=>{const op=el("option","","버전 "+(i+1)+(id===skill.active_version?" · 사용 중":""));op.value=String(i);pick.append(op);});
      const active=skill.version_history.indexOf(skill.active_version),selected=skill.version_history.indexOf(preferred);
      pick.value=String(selected>=0 ? selected : Math.max(0,active-1));
      inner.replaceChildren(label,result);
      const update=async()=>{
        const current=++turn;
        result.replaceChildren(el("p","meta","선택한 버전을 비교하는 중…"));
        try {
          const {a,b,changes}=await selectionEvidence(deps,skill,Number(pick.value),() => live(current));
          if (!live(current)) return;
          result.replaceChildren(el("p","meta",`선택 ${a.version}판 · 최신 승인 ${b.version}판 · 본문 ${a.hash===b.hash?"같음":"변경"}`));
          if(back && a.status==="superseded"){
            const button=el("button","btn small","이 버전으로 되돌리기");
            button.type="button";button.addEventListener("click",()=>back(a.id));result.append(button);
          }
          const body=el("details");
          body.append(el("summary","",`선택한 ${a.version}판 지침 보기`),el("pre","skill-instructions",a.instructions));
          result.append(body);
          const meta=el("details");meta.append(el("summary","",`분석·요구사항 ${changes.length}개`));
          for(const c of changes) meta.append(el("p","meta",c.label+" · "+c.status+(c.status==="변경"||c.status==="한쪽 미기재" ? " · "+c.left+" → "+c.right : "")));
          result.append(meta);
          const known=a.files!==null && b.files!==null;
          const paths=[...new Set([...(a.files?.keys() || []),...(b.files?.keys() || [])])].sort(compareUTF8);
          result.append(el("p","meta",known ? `보조 파일 비교 · ${paths.length}개 경로` : `파일 차이 확인 불가 · ${!a.files&&!b.files?"양쪽":!a.files?"선택판":"최신 승인판"} 명세 미기재`));
          if(!paths.length)return;
          const file=el("select"),fileLabel=el("label","field","검증할 보조 파일"),info=el("div");
          const change=path=>{
            const x=a.files?.get(path),y=b.files?.get(path);
            return !known?"확인 불가":!x?"추가":!y?"삭제":x.sha256!==y.sha256?"내용 변경":x.omitted!==y.omitted||x.size!==y.size?"제공 정보 변경":"같음";
          };
          paths.forEach(path=>{const op=el("option","",path+" · "+change(path));op.value=path;file.append(op);});
          file.value=paths.find(path=>change(path)!=="같음") || paths[0];
          fileLabel.append(file);result.append(fileLabel,info);
          const given=f=>[f.omitted?`지문만 제공 (${omissionReason[f.omitted]})`:"본문 포함",`${f.size}바이트`,`SHA-256 ${f.sha256}`].join(" · ");
          const detail=()=>{info.replaceChildren();for(const [name,v] of [["선택판",a],["최신 승인판",b]]){
            const f=v.files?.get(file.value);
            info.append(el("p","meta",name+" · "+(f ? given(f) : v.files?"목록에 없음":"명세 미기재")));
          }
            const selected = a.files?.get(file.value);
            if (a.bundleVerified && ["binary","too_large","limit"].includes(selected?.omitted)) {
              info.append(verifiedFileCopy(el,file.value,selected,()=>live(current)));
            }
          };
          file.addEventListener("change",detail);detail();
        }catch{if(live(current))result.replaceChildren(warn());}
      };
      pick.addEventListener("change",update);await update();
    }catch{if(live(n))inner.replaceChildren(warn());}
  }
  panel.addEventListener("toggle",open);
  return panel;
}
