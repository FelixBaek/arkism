import { companionPreview, historyApprovedEvidence, historyVersionEvidence, selectionEvidence } from "./skillSelectionView.mjs";

const unavailable = "불러오지 못했어요. 연결과 접근 권한을 확인하고 다시 조회하세요.";
const states = {candidate:"후보", superseded:"이전 버전", approved:"승인됨"};
const encoder = new TextEncoder();

function validPath(path) {
  return typeof path === "string" && encoder.encode(path).length <= 512 &&
    !/[\\:\p{Cc}]/u.test(path) && path.split("/").every(part => part && !part.startsWith(".") &&
      !/^(?:node_modules|__pycache__)$|\.(?:key|pem|token)$/i.test(part));
}

// Match the engine's PinnedCompanionPath, including exact hash-only pins.
export function historyPath(files, requested, skillID, source) {
  if (!files || !validPath(requested)) return "";
  if (files.has(requested)) return requested;
  const normalized = source.replaceAll("\\","/");
  if (!normalized.endsWith("/SKILL.md")) return "";
  const root = "/" + normalized.slice(0,-9);
  let found = "";
  for (let dir = skillID; dir.includes("/"); dir = dir.slice(dir.indexOf("/") + 1)) {
    const name = dir + "/" + requested;
    if (!root.endsWith("/" + dir) || !validPath(name) || !files.has(name)) continue;
    if (found) return "";
    found = name;
  }
  return found;
}

function matches(a,b,version,source,requested,id) {
  if (!source || a.id === b.id || b.id !== version.id || b.hash !== version.analysis?.content_hash ||
      a.hash !== b.hash || b.history.source !== source ||
      !b.history.current || b.history.status !== "active" || !b.history.approved ||
      a.history.current || !Object.hasOwn(states,a.history.status) ||
      (a.history.status === "approved" && !a.history.approved) ||
      !Array.isArray(b.history.missing) || !b.history.missing.includes(requested)) return;
  let separate = false;
  if (a.history.source !== source) {
    if (a.history.base !== b.id || !a.history.bundleHash || typeof a.history.source !== "string") return;
    const root = "reviewed-zip/" + a.history.bundleHash + "/";
    if (!a.history.source || !a.history.source.replaceAll("\\","/").endsWith("/SKILL.md")) return;
    if (a.history.repairBase && (a.history.repairBase !== b.id || !a.history.source.startsWith(root) ||
        !validPath(a.history.source.slice(root.length)))) return;
    separate = !a.history.repairBase;
  }
  const path = historyPath(a.files,requested,id,a.history.source), file = a.files?.get(path);
  if (file && !file.omitted) return {path, digest:file.sha256, status:a.history.status, separate, source:a.history.source};
}

export function historyFileSearch(deps, row, version, missing, offset) {
  const {el,state} = deps;
  const panel = el("details"), action = el("summary","v4s-link"), body = el("div");
  action.append(el("span","","버전 기록"), " · ", el("span","","찾기"));
  panel.append(action,body);
  const identity = () => JSON.stringify([deps.generation,state.server,state.token,state.scope,state.view,state.selected,state.skillPage]);
  const owner = identity();
  let sequence = 0;
  panel.addEventListener("toggle", async () => {
    const ticket = ++sequence;
    body.replaceChildren();
    const current = () => panel.isConnected && panel.open && ticket === sequence && owner === identity();
    if (!current()) return;
    body.append(el("small","meta","불러오는 중…"));
    try {
      const skill = await deps.request("/v1/skills/" + encodeURIComponent(row.id) + "?" + deps.query());
      if (!current()) return;
      if (!skill.scope || ["workspace_id","project_id","user_id","agent_id"].some(k => (skill.scope[k] || "") !== (state.scope[k] || "")) ||
          skill.id !== row.id || skill.privacy_quarantined || skill.content_erased || skill.active_version !== version.id) throw Error();
      const history = skill.version_history ?? [skill.active_version];
      if (!Array.isArray(history) || !history.includes(version.id) || new Set(history).size !== history.length) throw Error();
      const snapshot = {...skill,version_history:history};
      const results = [], separateSources = [], source = row.source_path;
      const b = history.length > 1 ? await historyApprovedEvidence(deps,snapshot,current,offset) : null;
      let incomplete = false;
      for (let index = history.length - 1; index >= 0 && current(); index--) {
        if (history[index] === version.id) continue;
        try {
          const a = await historyVersionEvidence(deps,snapshot,index,current);
          for (const name of missing) {
            const found = matches(a,b,version,source,name,row.id);
            if (!found) continue;
            const label = el("span");
            label.append(el("code","",name), " · @" + a.version + " · ", el("span","",states[found.status]));
            if (found.path !== name) label.append(" · ",el("code","",found.path));
            const read = async previewCurrent => {
              const live = () => current() && previewCurrent();
              const pair = await selectionEvidence(deps,snapshot,index,live,{path:found.path,offset});
              const fresh = matches(pair.a,pair.b,version,source,name,row.id);
              if (!live() || fresh?.path !== found.path || fresh.digest !== found.digest ||
                  fresh.status !== found.status || fresh.separate !== found.separate || fresh.source !== found.source || typeof pair.a.history.text !== "string") throw Error();
              return pair.a.history.text;
            };
            if (found.source !== source) label.append(" · ",el("span","","가져온 경로")," ",el("code","",found.source));
            const entries = found.separate ? separateSources : results;
            entries.push(companionPreview(deps,row,version,found.path,found.digest,label,read));
          }
        } catch { incomplete = true; }
      }
      if (!current()) return;
      if (separateSources.length) {
        const other = el("details");
        const review = el("summary","v4s-link");
        review.append(el("span","","기타"), " · ", el("span","","가져온 경로"), " · ", el("span","","후보 검토"));
        other.append(review);
        // Defer attaching candidate controls until this independent source is explicitly reviewed.
        other.addEventListener("toggle", () => {
          for (const entry of separateSources) {
            entry.open = false;
            entry.remove();
            if (other.open && current()) other.append(entry);
          }
        });
        results.push(other);
      }
      if (incomplete) results.push(el("small","meta",unavailable));
      if (!results.length) results.push(el("small","meta","검색 결과 없음"));
      body.replaceChildren(...results);
    } catch { if (current()) body.replaceChildren(el("small","meta",unavailable)); }
  });
  return panel;
}
