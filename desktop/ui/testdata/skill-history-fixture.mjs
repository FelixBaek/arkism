export async function historyFixture(el) {
  const {historyFileSearch} = await import("../modules/skillFileHistory.mjs");
  const sha = async text => Array.from(new Uint8Array(await crypto.subtle.digest("SHA-256",new TextEncoder().encode(text))),n=>n.toString(16).padStart(2,"0")).join("");
  const content = "synthetic guide 417", instructions = "read guide.md", hash = await sha(instructions);
  const file = {path:"guide.md",content,sha256:await sha(content)};
  const bundle = {files:[file],sha256:await sha(file.path+"\n"+file.sha256+"\n")};
  const ids = ["skill-"+await sha("candidate"),"skill-"+await sha("active")];
  const extra = "skill-"+await sha("older");
  const scope = {project_id:"qa"}, id = "demo", source = "D:/qa/demo/SKILL.md";
  const analysis = {content_hash:hash}, text = JSON.stringify(analysis), textHash = await sha(text);
  const state = {scope,selected:"skill:demo",view:"skills",token:"qa"};
  const active = {id:ids[1],scope,analysis};
  const control = {source, reviewedPath:"reviewed-zip/"+bundle.sha256+"/SKILL.md", base:ids[1], lineage:false, denied:false, long:false, requests:[], resolves:[], beforeResolve:async()=>{}, omitted:false};
  const request = async (path,opts) => {
    control.requests.push(path);
    if (path.startsWith("/v1/skills/demo?")) return {id,scope,active_version:ids[1],version_history:control.long?[...ids,extra]:ids};
    if (path === "/v1/skills/resolve") {
      await control.beforeResolve();
      if (control.denied) throw Error("denied");
      const {refs,check_links} = JSON.parse(opts.body);
      if (refs.some(ref=>!["demo@1","demo@3","demo@latest-approved"].includes(ref)) || !!check_links !== refs.includes("demo@latest-approved")) throw Error("unexpected read");
      control.resolves.push(refs);
      return {items:refs.map(ref=>{const i=Number(ref.endsWith("@latest-approved")); return {ref,skill_id:id,resolved_version:ref==="demo@3"?3:i+1,version_id:ref==="demo@3"?extra:ids[i],instructions,content_hash:hash,
        bundle:i?null:control.omitted?{...bundle,files:[{path:file.path,sha256:file.sha256,omitted:"secret",size:19}]}:bundle,
        latest_approved:!!i,validation_status:i?"active":"candidate",missing_links:i?["guide.md"]:[],
        provenance_summary:{source_path:i?source:control.source}};})};
    }
    const older = path.startsWith("/v1/skill_versions/"+extra+"?");
    const i = older ? 0 : ids.findIndex(v=>path.startsWith("/v1/skill_versions/"+v+"?"));
    if (i<0 || opts?.method) throw Error("unexpected route");
    return {id:older?extra:ids[i],scope,skill_id:id,text,content_hash:textHash,analysis,approved_by:i?"tester":"",status:i?"active":"candidate",
      base_version:i?"":control.base,skill_zip_repair_base:!i && control.lineage ? control.base : undefined,
      skill_bundle_sha256:i?"":bundle.sha256};
  };
  const panel = historyFileSearch({el,state,query:()=>"q=1",generation:0,request},{id,source_path:source},active,["guide.md"]);
  return {control,panel,state,content};
}
