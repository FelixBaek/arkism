import {rootedScriptMention,siblingMention} from "./skillReferencePaths.mjs";

const INLINE_MENTIONS = 3;
const MAX_MARGIN = 100;

function exampleItemPrefix(prefix) {
  const parts=prefix.split(",");
  const last=parts.pop().trim().replace(/^(and|or)\s+/i,"");
  if (last!=="`") return false;
  return parts.every(part=>{
    const item=part.trim(), close=item.indexOf("`",1);
    if (!item.startsWith("`") || close<2) return false;
    const rest=item.slice(close+1).trim();
    return !rest || (/^for\s+\S/i.test(rest) && !/[`;.!?]/.test(rest));
  });
}

// Describe visible source notation, never whether an unavailable file is required.
function mentionKind(line,at,end,fenced) {
  if (fenced) return "mention";
  const before=line.slice(0,at).replace(/\.\/$/,""), after=line.slice(end);
  const linkEnd=before.endsWith("<") ? /^(?:#[^\s)>]*)?>\)/ : /^(?:#[^\s)>]*)?\)/;
  if (/(?:^|[^\\])\[[^[\]`]+\]\(<?$/.test(before) && linkEnd.test(after)) {
    let delimiter="";
    for (const [ticks] of before.matchAll(/`+/g)) {
      if (!delimiter) delimiter=ticks;
      else if (ticks===delimiter) delimiter="";
    }
    if (!delimiter) return "link";
  }
  // Only count a code span that is an item of an explicitly labelled example list.
  // A new clause (e.g. '; then read ...') must keep its own interpretation.
  const prefix=before.match(/^\s*(?:[-*+]\s+)?(?:\*\*)?(?:examples?|예시|예제)\s*:(?:\*\*)?\s*/i);
  if (prefix && after.startsWith("`") && exampleItemPrefix(before.slice(prefix[0].length))) return "example";
  return "mention";
}

function kindLabel(kind) {
  if (kind==="example") return "예시 목록";
  if (kind==="link") return "링크 표기";
  return "본문 언급";
}

// Keep display coordinates in the original, authorized text. A declared missing
// path stays visible even if it has no literal spelling in the source.
export function referenceMentions(text,name,repositoryDir="") {
  const lines = text.split(/\r\n|\n|\r/), matches = [];
  let fence="";
  for (let i=0; i<lines.length; i++) {
    const line = lines[i];
    const marker=/^ {0,3}(`{3,}|~{3,})/.exec(line);
    const fenced=Boolean(marker || fence);
    if (marker && !fence) fence=marker[1];
    else if (marker && marker[1].startsWith(fence) && !line.slice(marker[0].length).trim()) fence="";
    let match;
    let from = 0;
    while (from < line.length) {
      const at = line.indexOf(name,from);
      if (at<0) break;
      from=at+name.length;
      const before=line.slice(0,at).replace(/\.\/$/,"").slice(-1), after=line[from] || "";
      if ((/[\p{L}\p{N}_./-]/u.test(before) && !rootedScriptMention(line,at,name)) || /[\p{L}\p{N}_/-]/u.test(after) || (after==="." && /[\p{L}\p{N}]/u.test(line[from+1] || ""))) continue;
      if (!match) { match={line:i+1,at,kinds:[]}; matches.push(match); }
      const kind=mentionKind(line,at,from,fenced);
      if (!match.kinds.includes(kind)) match.kinds.push(kind);
    }
    if (!match && !fenced) {
      const at=siblingMention(line,repositoryDir,name);
      if(at>=0) matches.push({line:i+1,at,kinds:["mention"]});
    }
  }
  return matches;
}
function displayLine(text,at,name) {
  if (text.length<=2*MAX_MARGIN+name.length) return text;
  const start=at>MAX_MARGIN+60?at-MAX_MARGIN:0, end=at+name.length+MAX_MARGIN;
  return (start?text.slice(0,60)+"…":"")+text.slice(start,end)+(end<text.length?"…":"");
}
function contextStart(lines,line) {
  const start=Math.max(1,line-2);
  let previous=line-2;
  while (previous>=start-1 && !lines[previous]?.trim()) previous--;
  const closing=/^ {0,3}(`{3,}|~{3,})\s*$/.exec(lines[previous] || "");
  if (!closing) return start;
  const fence=closing[1], limit=Math.max(0,line-18);
  for (let i=previous-1;i>=limit;i--) {
    const opening=/^ {0,3}(`{3,}|~{3,})(.*)$/.exec(lines[i]);
    if (!opening || opening[1][0]!==fence[0] || opening[1].length>fence.length) continue;
    // Include the sentence introducing a nearby fenced example and its closing marker.
    let lead=i-1;
    while (lead>=limit && !lines[lead].trim()) lead--;
    return Math.max(limit,lead)+1;
  }
  return start;
}
export function referencePassages(text,name,matches) {
  const lines=text.split(/\r\n|\n|\r/), chosen=new Map(matches.map(m=>[m.line,m.at]));
  const windows=matches.map(({line})=>[contextStart(lines,line),Math.min(lines.length,line+2)]);
  windows.sort((a,b)=>a[0]-b[0]);
  const ranges=[];
  for (const [start,end] of windows) {
    const last=ranges.at(-1);
    if (last && start<=last[1]+1) last[1]=Math.max(last[1],end);
    else ranges.push([start,end]);
  }
  return ranges.map(([start,end])=>{
    const result=[];
    for(let number=start; number<=end; number++) {
      const hit=chosen.has(number),line=lines[number-1];
      const content=hit?displayLine(line,chosen.get(number),name):displayLine(line,0,"");
      result.push((hit?"› ":"  ")+"L"+number+" | "+content);
    }
    return result.join("\n");
  });
}

export function referenceContext(deps,name,matches,read) {
  const {el,raw,state}=deps;
  const panel=el("details"),summary=el("summary","v4s-link"),body=el("div");
  const first=matches.slice(0,INLINE_MENTIONS).map(m=>"L"+m.line).join(", ");
  const remainder=matches.length>INLINE_MENTIONS?" +"+(matches.length-INLINE_MENTIONS):"";
  summary.append(raw(el("code","",name)), " · ", raw(el("span","mono","SKILL.md "+first+remainder)), " · ",el("span","","앞뒤 부분"));
  for (const kind of new Set(matches.flatMap(m=>m.kinds))) summary.append(" · ",el("span","meta",kindLabel(kind)));
  panel.append(summary);
  const generation=deps.generation;
  const identity=()=>JSON.stringify([state.server,state.token,state.scope,state.view,state.selected,state.skillPage]);
  const owner=identity();
  const picker=matches.length>INLINE_MENTIONS ? el("select","") : null;
  const label=el("label","field","SKILL.md");
  if (picker) {
    for (const m of matches) {
      const opt=el("option","","L"+m.line);opt.value=String(m.line);picker.append(opt);
    }
    picker.value=String(matches[0].line);
    label.append(picker);panel.append(label);
    picker.addEventListener("change",show);
  }
  panel.append(body);
  let turn=0;
  panel.addEventListener("toggle",show);
  async function show(){
    const ticket=++turn;
    body.replaceChildren();
    const live=()=>panel.isConnected && panel.open && ticket===turn && generation===deps.generation && identity()===owner;
    if (!live()) return;
    body.append(el("small","meta","불러오는 중…"));
    try {
      const {text,repositoryDir}=await read(live);
      if (!live()) return;
      const fresh=referenceMentions(text,name,repositoryDir);
      if (fresh.length!==matches.length || fresh.some((m,i)=>m.line!==matches[i].line || m.at!==matches[i].at)) throw Error();
      const selected=picker?fresh.filter(m=>String(m.line)===picker.value):fresh;
      const labels=selected.map(m=>{
        const label=el("small","meta");
        label.append("L"+m.line);
        for (const kind of m.kinds) label.append(" · ",el("span","",kindLabel(kind)));
        return label;
      });
      body.replaceChildren(...labels,...referencePassages(text,name,selected).map(value=>raw(el("pre","skill-instructions",value))));
    } catch {
      if (live()) body.replaceChildren(el("small","meta","불러오지 못했어요. 연결과 접근 권한을 확인하고 다시 조회하세요."));
    }
  }
  return panel;
}
