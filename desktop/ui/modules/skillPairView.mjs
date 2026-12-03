import { purposeLiterals, showLiteralChecks } from "./skillPurposeLiterals.mjs";
import { renderLineDiff } from "./skillLineDiff.mjs";
import { approvedPairEvidence, compareUTF8, matchesScope, omissionReason } from "./skillSelectionView.mjs";

function companionWarnings({el,raw}, version) {
  const warnings = [];
  function add(label, entries) {
    if (!entries.length) return;
    const details = el("details","skill-companion-warning"), summary = el("summary");
    summary.append(el("span","",label), " · ", String(entries.length));
    const list = el("ul");
    for (const [path,reason] of entries) {
      const row = el("li");
      row.append(raw(el("code","",path)));
      if (reason) row.append(" · ", el("span","",omissionReason[reason]));
      list.append(row);
    }
    details.append(summary,list);
    warnings.push(details);
  }
  add("표시된 누락 경로 (최대 32개)",version.missing.map(path => [path]));
  add("본문이 보류된 보조 파일",Array.from(version.files || [])
    .filter(([,file]) => file.omitted)
    .map(([path,file]) => [path,file.omitted]));
  return warnings;
}

function comparison(deps, pair, terms) {
  const {el, raw} = deps, [a,b] = pair, box = el("div");
  const same = v => v ? "같음" : "다름";
  function status(label, value) {
    const line = el("p","meta");
    line.append(el("span","",label), " · ", el("strong","",value));
    box.append(line);
  }
  status("본문", same(a.bodyHash === b.bodyHash));
  status("보조 파일 지문", a.files && b.files ? same(a.bundleHash === b.bundleHash) : "확인 불가");
  let first = -1;
  if (a.body !== b.body) {
    const x = a.body.split("\n"), y = b.body.split("\n");
    let n = 0;
    while (n < x.length && x[n] === y[n] && (n+1 < x.length) === (n+1 < y.length)) n++;
    first = n;
    status("처음 다른 줄", String(n + 1));
    box.append(renderLineDiff(deps,pair));
  }
  const columns = el("div","skill-pair-columns");
  for (const v of pair) {
    const col = el("section");
    const body = raw(el("pre","skill-instructions"));
    body.tabIndex = 0;
    const lines = v.body.split("\n");
    if (first >= 0 && first < lines.length) {
      if (first) body.append(lines.slice(0,first).join("\n") + "\n");
      body.append(el("mark","",lines[first]));
      if (first + 1 < lines.length) body.append("\n" + lines.slice(first+1).join("\n"));
    } else body.append(v.body);
    col.append(raw(el("strong","",v.name || v.id)), raw(el("p","meta",v.id + " @" + v.version)));
    if (terms.length) col.append(showLiteralChecks(deps,v,terms));
    col.append(...companionWarnings(deps,v),body);
    const hashes = el("details");
    hashes.append(el("summary","","SHA-256"),el("p","meta","본문"),raw(el("code","",v.bodyHash)),
      el("p","meta","보조 파일 지문"),v.bundleHash ? raw(el("code","",v.bundleHash)) : el("span","","명세 미기재"));
    col.append(hashes);
    columns.append(col);
  }
  box.append(columns);
  const paths = [...new Set(pair.flatMap(v => v.files ? [...v.files.keys()] : []))].sort(compareUTF8);
  if (!paths.length) return box;
  const pick = el("select"), label = el("label","field","보조 파일 지문"), detail = el("div");
  function differs(path) {
    const left = a.files?.get(path), right = b.files?.get(path);
    return left?.sha256 !== right?.sha256 || left?.omitted !== right?.omitted;
  }
  for (const path of paths) {
    const op = raw(el("option","",path));
    op.value = path;
    pick.append(op);
  }
  pick.value = paths.find(differs) || paths[0];
  label.append(pick);
  box.append(label,detail);
  function show() {
    detail.replaceChildren();
    for (const v of pair) {
      const file = v.files?.get(pick.value), line = el("p","meta");
      line.append(raw(el("code","",v.id)), " · ");
      if (file) {
        line.append(raw(el("code","",file.sha256)), " · ", el("span","",file.omitted ? "지문만 제공" : "본문 포함"));
        if (file.omitted) line.append(" · ", el("span","",omissionReason[file.omitted]));
      } else line.append(el("span","",v.files ? "목록에 없음" : "명세 미기재"));
      detail.append(line);
    }
  }
  pick.addEventListener("change",show);
  show();
  return box;
}

// Skill search can retain a nearest candidate outside the server's verified
// distance ceiling. Keep it available for manual comparison.
function hasPurposeEvidence(match) {
  return typeof match?.space === "string" && match.space.trim() !== "" &&
    Number.isFinite(match.max_distance) && match.max_distance > 0 && match.max_distance < 2 &&
    Number.isFinite(match.distance) && match.distance >= 0 && match.distance <= match.max_distance;
}

// Only the words the user enters are sent to the configured embedding service.
export async function purposeSkills(deps, query, isCurrent) {
  const scope = {...deps.state.scope}, suffix = deps.query();
  const limit = 6;
  const hits = await deps.request("/v1/search",{method:"POST",body:JSON.stringify({
    scope, query, purpose:"skills", modes:["vector"], limit
  })});
  if (!isCurrent()) return [];
  if (!Array.isArray(hits?.items) || hits.items.length > limit) throw Error("invalid_search");
  const eligible = hits.items.filter(hit => hit.collection === "skill_versions" && hit.status === "active" &&
    matchesScope(hit,scope) && /^skill-[0-9a-f]{64}$/.test(hit.id));
  const reads = await Promise.allSettled(eligible.map(async hit => {
    const v = await deps.request("/v1/skill_versions/"+encodeURIComponent(hit.id)+"?"+suffix);
    if (!isCurrent() || !matchesScope(v,scope) || v.id !== hit.id || v.status !== "active" ||
        !v.approved_by || !v.skill_id || !v.analysis?.content_hash) return null;
    return {id:v.skill_id, version_id:v.id, name:v.analysis.name || v.skill_id, purposeEvidence:hasPurposeEvidence(hit.vector_match),
      content_hash:v.analysis.content_hash, skill_bundle_sha256:v.skill_bundle_sha256};
  }));
  const rows = reads.flatMap(read => read.status === "fulfilled" && read.value ? [read.value] : []);
  const unavailable = reads.find(read => read.status === "rejected" && ![403,404,410].includes(read.reason?.status));
  if (!rows.length && unavailable && isCurrent()) throw Error("purpose_read_unavailable");
  return rows;
}

export function skillPairView(deps, left) {
  const {el,state,button,raw} = deps;
  const panel = el("details","skill-selection-compare skill-pair-compare");
  const input = el("input"), label = el("label","field","스킬 검색");
  input.type = "search";
  input.maxLength = 256;
  label.append(input);
  const controls = el("div"), result = el("div");
  result.setAttribute("aria-live","polite");
  const owner = () => JSON.stringify([state.server,state.token,state.scope,state.connection?.generation,state.view,state.selected,state.skillPage]);
  const origin = owner();
  let turn = 0;
  const live = n => n === turn && panel.open && panel.isConnected && owner() === origin;
  const loading = () => el("p","meta","불러오는 중…");
  const warning = () => el("p","meta","두 승인판을 확인할 수 없어요. 스킬과 접근 권한을 다시 확인해 주세요.");
  function clear() {
    turn++;
    controls.replaceChildren();
    result.replaceChildren();
  }
  async function search(cursor = "", byPurpose = false) {
    clear();
    const n = turn;
    if (!live(n)) return;
    result.append(loading());
    try {
      const words = input.value.trim();
      if (byPurpose && !words) {
        result.replaceChildren(el("p","meta","찾을 스킬의 용도를 입력하세요."));
        input.focus();
        return;
      }
      const page = byPurpose ? {items:await purposeSkills(deps,words,() => live(n)),next_cursor:""} : await deps.request("/v1/skills/query",{method:"POST",body:JSON.stringify({
        scope:state.scope, q:input.value.trim(), state:"all", sort:"name", limit:50, cursor
      })});
      if (!live(n)) return;
      if (!Array.isArray(page?.items) || page.items.length > 50 || typeof page.next_cursor !== "string" ||
          (cursor && page.next_cursor === cursor)) throw Error("invalid_page");
      const rows = page.items.filter(row => row.id !== left.id);
      const terms = byPurpose ? purposeLiterals(words) : [];
      result.replaceChildren();
      if (rows.length) {
        const pick = el("select"), choice = el("label","field","선택");
        rows.forEach((row,i) => {
          const evidence = byPurpose && !row.purposeEvidence ? " · " + deps.tr("의미 유사성 미확인") : "";
          const op = raw(el("option","",row.name + " · " + row.id + evidence));
          op.value = String(i);
          pick.append(op);
        });
        pick.value = "0";
        choice.append(pick);
        if (terms.length) {
          const note=el("p","meta skill-literal-note","검색 순위는 문구 일치를 확인하지 않아요. 비교를 누르면 선택한 두 스킬의 승인 SKILL.md에서 확인해요.");
          for (const term of terms) note.append(" ",raw(el("code","",term.text)));
          controls.append(note);
        }
        pick.addEventListener("change",() => { turn++; result.replaceChildren(); });
        if (byPurpose) controls.append(el("p","meta",rows.some(row => !row.purposeEvidence)
          ? "미확인 후보는 검색에서 입력한 용도와 의미가 가깝다고 확인되지 않았습니다. 같은 작업을 하는지는 본문에서 확인하세요."
          : "입력한 용도와 가까운 순서입니다. 두 스킬이 같은 작업을 하는지는 본문에서 확인하세요."));
        controls.append(choice,button("비교","small",null,async () => {
          const current = ++turn;
          if (!live(current) || !pick.isConnected) return;
          result.replaceChildren(loading());
          try {
            const pair = await approvedPairEvidence(deps,left,rows[Number(pick.value)],() => live(current));
            if (live(current)) result.replaceChildren(comparison(deps,pair,terms));
          } catch { if (live(current)) result.replaceChildren(warning()); }
        }));
      } else result.append(el("p","meta","검색 결과 없음"));
      if (page.next_cursor) controls.append(button("다음","small",null,() => search(page.next_cursor)));
    } catch {
      if (live(n)) result.replaceChildren(byPurpose ? el("p","meta","용도 검색을 사용할 수 없어요. 임베딩 연결을 확인하거나 이름으로 검색하세요.") : warning());
    }
  }
  input.addEventListener("input",clear);
  input.addEventListener("keydown",e => {
    if (e.key === "Enter" && !e.isComposing && e.keyCode !== 229) { e.preventDefault(); return search(); }
  });
  panel.addEventListener("toggle",() => { if (!panel.open) clear(); });
  panel.append(el("summary","","다른 승인 스킬과 비교"),
    el("p","meta","이름·설명이 비슷해도 의미는 다를 수 있어요. 현재 승인된 두 스킬의 본문과 보조 파일 지문을 비교합니다."),
    label,button("검색","small",null,() => search()),button("용도로 찾기","small",null,() => search("",true)),controls,result);
  return panel;
}
