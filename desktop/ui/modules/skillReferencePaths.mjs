const encoder=new TextEncoder();

export function validBundlePath(path) {
  return typeof path === "string" && encoder.encode(path).length <= 512 &&
    !/[\\:\p{Cc}]/u.test(path) && path.split("/").every(part => part && !part.startsWith(".") &&
      !/^(?:node_modules|__pycache__)$|\.(?:key|pem|token)$/i.test(part));
}

// The engine resolves sibling documents only for a repository import whose
// source ends in the complete skill ID, then drops the provider segment.
export function repositoryDirectory(item) {
  const id=item.skill_id, source=item.provenance_summary?.source_path;
  if (!validBundlePath(id) || typeof source!=="string" || !("/"+source.replaceAll("\\","/")).endsWith("/"+id+"/SKILL.md")) return "";
  return id.split("/").slice(1).join("/");
}

// Match only the engine's script-root variables and documented script forms.
export function rootedScriptMention(line, at, name) {
  if (!/^scripts\/[A-Za-z0-9_./-]+\.(?:py|sh|js|cjs|mjs)$/.test(name)) return false;
  const before=line.slice(0,at);
  const variable=["${SKILL_ROOT}/","${CLAUDE_SKILL_DIR}/"].find(v=>before.endsWith(v));
  if (!variable) return false;
  const lead=before.slice(0,-variable.length), next=line[at+name.length] || "";
  if (lead.endsWith("`") && next==="`") return true;
  return /(?:^|[\s`])(?:python3?|bash|sh|node)[ \t]+["']?$/.test(lead) && (!next || /["'\s`]/.test(next));
}

function siblingName(span,dir) {
  const parts=span.split("/");
  let up=0;
  while(parts[up]==="..") up++;
  const base=dir.split("/"), tail=parts.slice(up), ref=tail.indexOf("references");
  if (!up || up>base.length || ref<0 || ref===tail.length-1 || !tail.at(-1).endsWith(".md")) return "";
  if (!tail.every((part,i)=>(i<ref ? /^[\p{L}\p{N}_-][\p{L}\p{N}_.-]*$/u : /^[\p{L}\p{N}_-][\p{L}\p{N}_. -]*$/u).test(part))) return "";
  const name=base.slice(0,base.length-up).concat(tail).join("/");
  return name.startsWith(dir+"/")?name.slice(dir.length+1):name;
}

// Preserve the offset of the original spelling. Skip nested/escaped spans
// and code examples where an inline sibling path would be ambiguous.
export function siblingMention(line,dir,name) {
  if (!dir || !line.includes("../") || line.includes("[") || line.includes("]")) return -1;
  let delimiter="", start=0;
  for(const mark of line.matchAll(/`+/g)){
    const ticks=mark[0], at=mark.index;
    if(!delimiter) {
      if(line[at-1]==="\\") continue;
      delimiter=ticks;start=at+ticks.length;
    } else if(ticks===delimiter){
      delimiter="";
      if(ticks.length===1 && siblingName(line.slice(start,at),dir)===name) return start;
    }
  }
  return -1;
}
