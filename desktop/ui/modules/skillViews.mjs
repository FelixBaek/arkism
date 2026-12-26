import { referenceContext } from "./skillReferenceContext.mjs";
import { skillZipRepair } from "./skillZipRepair.mjs";
import { sharedSkillReference } from "./sharedSkillReference.mjs";
import { historyFileSearch } from "./skillFileHistory.mjs";
import { matchesScope, approvedCompanionFiles, readReferenceBody, companionPreview, omissionReason, skillSelectionView } from "./skillSelectionView.mjs";
import { skillPairView } from "./skillPairView.mjs";
import { collectionFooter } from "./collectionPaging.mjs";
import { compareDefaultSkillFile, compareSkillFile, compareUpstreamFolder, defaultBranchComparison } from "./skillFileVersion.mjs";

// Inventory paths can come from Windows, Unix, or a home-relative collector.
function normalizedSkillPath(value) {
  const path = String(value || "").replaceAll("\\", "/");
  let end = path.length;
  while (end && path[end - 1] === "/") end--;
  return path.slice(0, end);
}

function approvedNumber(parent, version, sk, scope) {
  if (!matchesScope(parent, scope) || !matchesScope(version, scope) || parent.id !== sk.id ||
      !sk.version_id || parent.active_version !== sk.version_id || version.id !== sk.version_id ||
      version.skill_id !== sk.id || parent.status !== "active" || !["active", "approved"].includes(version.status)) return null;
  const ids = parent.version_history;
  if (ids == null || (Array.isArray(ids) && !ids.length)) return 1;
  if (!Array.isArray(ids)) return null;
  const i = ids.indexOf(parent.active_version);
  return i >= 0 && i === ids.lastIndexOf(parent.active_version) ? i + 1 : null;
}

function relativeSkillPath(file, repo) {
  let path = normalizedSkillPath(file);
  const root = normalizedSkillPath(repo);
  if (!root || !path) return null;
  const windows = /^[a-z]:\//i.test(path);
  if (root.startsWith("~/")) {
    path = path.replace(windows ? /^[a-z]:\/users\/[^/]+\//i : /^(?:\/home\/[^/]+|\/root|\/Users\/[^/]+)\//, "~/");
  }
  const parts = path.split("/"), prefix = root.split("/");
  if (parts.length < prefix.length || !prefix.every((p, i) => windows ? p.toLowerCase() === parts[i].toLowerCase() : p === parts[i])) return null;
  return parts.slice(prefix.length).join("/");
}

export function skillInRepo(file, repo) {
  return !!relativeSkillPath(file, repo);
}

// An agent reads the skills in its own folder itself, so a file that changed there is in use before anybody approves it.
/** @param {string} [file] */
export const inAgentFolder = (file) => /(?:^|\/)\.(?:claude|codex|agents|hermes)\/(?:skills|plugins)\//.test(normalizedSkillPath(file));

function sameScanFolder(skill, check) {
  if (!check.path) return false;
  return relativeSkillPath(skill.source_path, normalizedSkillPath(check.path) + "/SKILL.md") === "";
}

// Match the selected version, even when multiple agents installed a skill of the same name.
export function matchingInstallReceipt(rows, file, digest) {
  if (!/^[a-f0-9]{64}$/i.test(digest || "")) return null;
  const target = String(file || "").replaceAll("\\", "/");
  const candidates = rows.filter(row => {
    if (row.content_hash !== digest || !githubOrigin(row.repository) || !/^[a-f0-9]{40}$/.test(row.commit)) return false;
    const path = String(row.file || "").replaceAll("\\", "/");
    if (path === target) return true;
    const win = /^[a-z]:\//i;
    if (win.test(path) && win.test(target)) return path.toLowerCase() === target.toLowerCase();
    return false;
  });
  const first = candidates[0];
  return first && candidates.every(r => r.repository === first.repository && r.commit === first.commit && r.upstream_file === first.upstream_file) ? first : null;
}

function githubOrigin(value) {
  const match = /^(?:(?:https:\/\/|git@)?github\.com[/:])?([a-z\d][a-z\d-]*)\/([a-z\d_.-]+?)(?:\.git)?$/i.exec(value || "");
  return match && ![".", ".."].includes(match[2]) ? match[1] + "/" + match[2] : "";
}
// Owns skill lists and details. Dependencies are explicit live ports, never a global scope.
export function createSkillViews(deps) {


  // ---------------------------------------------------------------- 스킬
  const compatOf = (sk) => sk.skill_compatibility || {};

  // Only "unsupported" stops the router; no label means every agent gets the skill. A skill the scan calls risky is
  // paused until a person turns it on for that agent ("supported"), the same rule as the server's routing. The server
  // marks one its importer called risky with enabled_after_scan, also when this computer never scanned it.
  const heldByServer = (sk) => Array.isArray(sk.enabled_after_scan);
  const paused = (sk) => heldByServer(sk) || hostChecks(sk)[0]?.verdict === "DO_NOT_INSTALL";
  const allowed = (sk, key) => {
    if (heldByServer(sk)) return sk.enabled_after_scan.includes(key);
    return paused(sk) ? compatOf(sk)[key] === "supported" : compatOf(sk)[key] !== "unsupported";
  };

  const blockedAny = (sk) => deps.shownAgents().some(([k]) => !allowed(sk, k));


  // 최근 60일 사용: runs agents reported and the ones in their session logs. A row with count 0 ran before that; no
  // row means nothing was ever recorded, which is not the same as unused. skillUse is null while the server has no usage API.
  const useOf = (sk) => deps.state.data.skillUse?.get(sk.id) || null;

  const unused = (sk) => sk.status !== "deprecated" && useOf(sk)?.count === 0;

  const fromPlugin = (sk) => /[\\/]plugins?[\\/]/.test(sk.source_path || "");

  const SKILL_SORTS = [["used", "많이 쓴 순"], ["recent", "최근 쓴 순"], ["name", "이름 순"], ["updated", "최근 바뀐 순"], ["quality", "품질 순"], ["security", "보안 검사 순"], ["agents", "에이전트 많은 순"]];

  const SORT_DIR0 = { name: 1 };
 // 나머지는 큰 값이 먼저
  const sortDirOf = (key) => SORT_DIR0[key] || -1;

  const skillDir = () => deps.state.skillDir || sortDirOf(deps.state.skillSort);

  function pickSkillSort(key) { // 같은 열을 다시 누르면 방향이 뒤집힌다
    deps.state.skillDir = key === deps.state.skillSort ? -skillDir() : 0;
    deps.state.skillSort = key;
    deps.store("arkism.skillSort", key); deps.store("arkism.skillDir", String(deps.state.skillDir));
    deps.render(false);
  }

  function sortSkills(list) {
    const time = (v) => new Date(v || 0).getTime();
    const val = {
      used: (sk) => useOf(sk)?.count || 0,
      recent: (sk) => time(useOf(sk)?.last_used_at),
      name: (sk) => sk.name,
      updated: (sk) => time(sk.updated_at),
      quality: (sk) => skillChecks(sk)?.quality.score ?? -1,
      security: (sk) => ({ ok: 2, warn: 1, bad: 0 }[skillChecks(sk)?.security.cls] ?? -1),
      agents: (sk) => deps.shownAgents().filter(([k]) => allowed(sk, k)).length,
    }[deps.state.skillSort];
    if (!val) return list;
    const cmp = (a, b) => { const x = val(a), y = val(b); return typeof x === "string" ? x.localeCompare(y) : x - y; };
    return list.slice().sort((a, b) => cmp(a, b) * skillDir() || a.name.localeCompare(b.name));
  }

  // 경로만 다른 같은 이름 스킬(도구별 사본·플러그인 캐시)은 한 줄로 묶고 눌러서 펼친다.
  const COPY_PATH = /[\\/](codex|copilot|build|\.claude-plugin|\.agents|plugins?|cache|marketplaces)[\\/]/;

  function groupSkills(list, serverOrder = false) { // 대표 사본을 먼저 고른 뒤, 대표 기준으로 정렬한다
    const groups = new Map();
    for (const sk of list) {
      if (!groups.has(sk.name)) groups.set(sk.name, []);
      groups.get(sk.name).push(sk);
    }
    const byRep = new Map();
    for (const g of groups.values()) {
      const rep = serverOrder ? g[0] : g.find((sk) => !COPY_PATH.test(sk.source_path || "")) || g[0];
      byRep.set(rep, [rep, ...sortSkills(g.filter((sk) => sk !== rep))]);
    }
    return (serverOrder ? [...byRep.keys()] : sortSkills([...byRep.keys()])).map((rep) => byRep.get(rep));
  }

  // 원본 저장소에 새 버전이 있는 스킬 (서버가 6시간마다 git fetch로 확인한 목록, 폴더 이름과 저장소 경로가 모두 맞아야 한다)
  const skillFolder = (sk) => (sk.source_path || "").split(/[\\/]/).slice(-2, -1)[0] || sk.name;
 // 표시 이름이 아니라 SKILL.md가 든 폴더 이름
  const updatesOf = (sk) => (deps.state.data.tools?.skill_updates || []).filter((u) => u.name === skillFolder(sk) && skillInRepo(sk.source_path, u.repo));

  // stageAll: the 이 스킬 켜기/끄기 switch stages every shown agent at once; 적용 applies it.
  function stageAll(sk, want) {
    for (const [k] of deps.shownAgents()) {
      const key = `${sk.id}|${k}`;
      if ((want === "allow") === allowed(sk, k)) deps.state.pending.delete(key); else deps.state.pending.set(key, want);
    }
    deps.render(false);
    deps.renderDetail();
  }

  function stage(skillId, key, want) {
    const sk = deps.catalogQuery.record(`skill:${skillId}`) || deps.state.data.skills.find((x) => x.id === skillId);
    const k = `${skillId}|${key}`;
    if (deps.state.pending.has(k) || (want === "allow") === allowed(sk, key)) deps.state.pending.delete(k);
    else deps.state.pending.set(k, want);
    deps.render(false);
    if (deps.state.selected === `skill:${skillId}`) deps.renderDetail();
  }

  function toggleCell(sk, key) {
    stage(sk.id, key, allowed(sk, key) ? "block" : "allow");
  }

  // 품질·보안 come from Arkism's built-in check (always) plus, where installed, NVIDIA SkillEvaluator
  // (quality-check, 0–100 and A–F) and SkillSpector (--no-llm: SAFE / CAUTION / DO_NOT_INSTALL),
  // which arkism skill-checks scan runs on the host's
  // skill folders and arkism agents sync reports with the agent tools. A skill no scan covers yet
  // falls back to what Arkism records for the active version: how complete the analysis is, and
  // what the import inspection found. An open skill asks the server to check the stored files (fileChecks).
  const QUALITY_PARTS = [["problem", "풀려는 문제"], ["use_when", "이럴 때 써요"], ["avoid_when", "이럴 땐 쓰지 마세요"], ["output_format", "결과 형식"], ["success_criteria", "성공 기준"], ["verification", "확인 방법"]];

  const filled = (v) => (Array.isArray(v) ? v.length > 0 : !!(v && String(v).trim()));

  const VERDICTS = { SAFE: 0, CAUTION: 1, DO_NOT_INSTALL: 2 };

  const SECURITY = [{ label: "통과", cls: "ok" }, { label: "주의", cls: "warn" }, { label: "위험", cls: "bad" }];

  const UNCHECKED = { label: "아직 검사 안 함", cls: "off" }; // the import noticing nothing is not a passed check

  const fileChecks = new Map(); // version id → GET /v1/skill_versions/{id}/check
  const checkLabels = (check) => check.findings.map((f) => `${f.category} · ${f.pattern} · ${f.severity} · ${f.file}:${f.line}`);

  const gradeCls = (score) => (score >= 75 ? "ok" : score >= 40 ? "warn" : "bad");

  // Every agent folder holding a skill of this name; the scan with the worst verdict speaks for the skill.
  function hostChecks(sk) {
    const all = (deps.state.data.tools?.skill_checks || []).filter((c) => c.name === sk.name);
    return all.sort((a, b) => (VERDICTS[b.verdict] ?? -1) - (VERDICTS[a.verdict] ?? -1) || (a.quality_score ?? 101) - (b.quality_score ?? 101));
  }

  function derivedChecks(v) {
    const a = v?.analysis;
    if (!a) return { quality: { label: "설명 충실도", score: null, grade: "—", cls: "off", missing: [] }, security: { label: "확인 못 함", cls: "off", reasons: ["분석 기록이 없어요"] } };
    const missing = QUALITY_PARTS.filter(([k]) => !filled(a[k])).map(([, l]) => l);
    const score = Math.round(((QUALITY_PARTS.length - missing.length) / QUALITY_PARTS.length) * 100);
    const grade = score >= 90 ? "A" : score >= 75 ? "B" : score >= 60 ? "C" : score >= 40 ? "D" : "F";
    const reasons = [];
    let level = 0;
    if (v.inspection?.redacted) { reasons.push("본문에서 비밀값을 찾아 가렸어요"); level = 2; }
    if (v.inspection?.personal_data) { reasons.push("개인정보가 들어 있어요"); level = Math.max(level, 1); }
    if (a.irreversible_actions?.length) { reasons.push(`되돌릴 수 없는 동작: ${a.irreversible_actions.join(", ")}`); level = Math.max(level, 1); }
    if (a.external_transfer) { reasons.push("밖으로 자료를 보내요"); level = Math.max(level, 1); }
    if (a.secret_names?.length) { reasons.push(`비밀값이 필요해요: ${a.secret_names.join(", ")}`); level = Math.max(level, 1); }
    return { quality: { label: "설명 충실도", score, grade, cls: gradeCls(score), missing }, security: { ...(level ? SECURITY[level] : UNCHECKED), reasons } };
  }

  function skillChecks(sk) { // null while nothing is known yet
    const v = deps.state.versions.get(sk.version_id);
    const host = hostChecks(sk);
    if (v === undefined && !host.length) return null;
    const derived = derivedChecks(v);
    const out = { ...derived, validated: !!v?.validation_id, source: "app", scans: host };
    const q = host.find((c) => typeof c.quality_score === "number");
    if (q) out.quality = { label: sameScanFolder(sk, q) ? "폴더 검사" : "동명 폴더 검사", score: Math.round(q.quality_score), grade: q.quality_grade || "—", cls: gradeCls(q.quality_score), missing: derived.quality.missing };
    const s = host.find((c) => c.verdict in VERDICTS);
    if (s) {
      const reasons = s.top_findings?.length ? [...s.top_findings] : [];
      if (s.findings > reasons.length) reasons.push(`발견 ${s.findings}건`);
      out.securitySourceLabel = sameScanFolder(sk, s) ? "보안" : "동명 폴더 보안";
      out.security = { ...SECURITY[VERDICTS[s.verdict]], reasons, risk: s.risk_score };
    }
    if (q || s) out.source = "host";
    const imported = heldByServer(sk) && !s ? v?.skill_security_check : null;
    if (imported) out.security = { ...SECURITY[VERDICTS[imported.verdict]], reasons: imported.top_findings || [] };
    // The scan of this skill's own folder speaks for it; otherwise the check of its stored files does, unless something worse is known.
    const file = s && sameScanFolder(sk, s) ? null : fileChecks.get(sk.version_id);
    if (file && VERDICTS[file.verdict] >= SECURITY.findIndex((x) => x.cls === out.security.cls)) {
      out.security = { ...SECURITY[VERDICTS[file.verdict]], reasons: [...checkLabels(file), ...(s || imported ? [] : out.security.reasons)], risk: file.risk_score };
      out.securitySourceLabel = "보안";
      out.file = file;
    }
    out.qualityScanPath = q?.path || "";
    out.securityScanPath = s?.path || "";
    return out;
  }

  // v4 · 스킬 (Figma 198:802): 확인할 것 카드 → 검색·상태·정렬 → 분류 → 목록, 오른쪽은 고른 스킬.
  // state.skillPage opens a page inside the same view: 개선하기 (4 steps), 설치.
  const SKILL_STATES = [["all", "전체"], ["missing", "일부 에이전트에서 꺼짐"], ["unused", "안 씀"], ["caution", "보안 주의"], ["update", "업데이트 있음"], ["plugin", "플러그인에 든 스킬"]]; // no 휴지통 chip (owner request): the foot of 필터 opens that list

  const IMPROVE_STEPS = [["개선안", "무엇을 고칠까요?", "관련 교훈을 찾아 고를 관측을 선택하고, 평가 과제 파일을 넣어 주세요."],
    ["비교 평가", "기존 버전과 비교해요", "같은 평가 과제로 두 버전을 돌려 점수·비용·시간을 비교해요."],
    ["검토·승인", "무엇이 바뀌었나요", "후보 버전의 원문과 평가를 보고 승인하거나 제외해요."],
    ["시험 적용", "실제 작업에 시험 적용해요", "정한 프로그램에서 일정 기간 새 버전을 써 보고 결과를 모아요."]];

  let skillPageCache = null;
 // { key, main, side }: a page with forms survives the 10-second refresh
  const skillPageKey = () => JSON.stringify(deps.state.skillPage);

  function openSkillPage(page) {
    deps.state.skillPage = page;
    if (page.id) deps.state.selected = `skill:${page.id}`; else deps.state.selected = null;
    skillPageCache = null;
    deps.$("#app").classList.remove("detail-open"); // the page has its own right column, there is no drawer to close
    deps.$("#table").scrollTop = 0;
    deps.render();
  }

  // ---- 스킬 새 버전: versions that came from a sync or from lessons and wait for a person. Agents keep the version in use.
  // The newest one of each skill; the server says which can no longer be applied. null: not known (keep what is on screen).
  async function loadDrafts() {
    if (deps.state.caps?.role !== "human") return [];
    const rows = await deps.request(`/v1/skill-drafts?${deps.query()}`).then((r) => r.items || [], () => null);
    const seen = new Set();
    return rows && rows.filter((d) => !d.stale && !seen.has(d.skill_id) && seen.add(d.skill_id)).map((d) => ({ ...d, name: d.name || d.skill_id })); // an older server sends no name
  }
  const drafts = () => deps.state.data.skillDrafts || [];
  // Where the change is shown and decided. from: the view its ← goes back to; skill: what is known of one the list has not loaded.
  function openDraft(d, from) {
    const known = deps.catalogQuery.record(`skill:${d.skill_id}`) || deps.state.data.skills.some((x) => x.id === d.skill_id);
    if (deps.state.view !== "skills") deps.go("skills");
    openSkillPage({ ...improvePage(d.skill_id, 2, d.id), ...(from && { from }), ...(!known && { skill: { id: d.skill_id, name: d.name, source_path: d.source_path, status: "active" } }) });
  }
  const KEPT = "승인하기 전에는 에이전트가 지금 버전을 계속 써요", READ = "에이전트의 스킬 폴더에 있는 스킬은 그 에이전트가 바뀐 파일을 이미 써요";
  // The row in 검토; null when nothing waits.
  function draftsTodo() {
    const list = drafts(), open = (d) => openDraft(d, "todo");
    if (!list.length) return null;
    const title = list.length > 1 ? `스킬 새 버전 ${list.length}개 확인` : `스킬 새 버전 확인: ${list[0].name}`, sub = list.some((d) => inAgentFolder(d.source_path)) ? READ : KEPT;
    return { id: "drafts", n: list.length, icon: "puzzle-piece", label: "스킬 새 버전", title, sub, action: "검토하기", ...(list.length === 1 && { run: () => open(list[0]) }), preview: list.map((d) => d.name),
      detail: (body) => {
        const head = deps.el("div", "home-sum-head");
        head.append(deps.el("h2", "", title), deps.el("p", "meta", sub));
        body.append(head, ...list.map((d) => draftCard(deps.raw(deps.el("strong", "", d.name)), deps.ago(d.created_at), () => open(d))));
      } };
  }
  function draftCard(title, text, onOpen) {
    const card = deps.el("div", "v4s-attn small"), t = deps.el("div", "v4s-attn-text");
    t.append(title, deps.el("p", "", text));
    card.append(t, deps.button("검토하기", "primary", null, onOpen));
    return card;
  }

  // After a keyboard jump into a skill page, focus its heading so the reader stays in the new screen.
  function focusPage() {
    const h = deps.$("#table h2") || deps.$("#table button");
    if (!h) return;
    if (h.tagName === "H2") h.tabIndex = -1;
    h.focus();
  }

  const skBadge = (text, cls = "") => deps.el("span", `v4s-badge ${cls}`.trim(), text);

  function skillBadge(sk) {
    const c = skillChecks(sk);
    if (["warn", "bad"].includes(c?.security.cls)) return skBadge(`보안 ${c.security.label}`, "amber");
    if (updatesOf(sk).length) return skBadge("업데이트 있음");
    return null;
  }

  // The row of the open skill says what the check of its files found, without drawing the list again.
  function repaintBadge(sk) {
    const row = [...deps.$("#table").querySelectorAll(".v4s-row")].find((r) => r.dataset.id === `skill:${sk.id}`), badge = skillBadge(sk);
    row?.querySelector(".v4s-badge")?.remove();
    if (badge) row?.insertBefore(badge, row.querySelector(".v4s-uses"));
  }

  // 분류 chip (전체 · a category) with its count; 도구 › 플러그인·MCP use the same one. A label in pieces is translated piece by piece.
  function filterChip(label, count, active, onPick) {
    const c = deps.el("button", `chip${active ? " active" : ""}`); c.type = "button";
    c.append(...[label].flat());
    if (count !== "") c.append(deps.el("output", "", String(count)));
    c.addEventListener("click", onPick);
    return c;
  }

  // 필터 ⌄ (Figma 말풍선): grouped pill chips in a bubble under the button. A pick re-renders the list and the bubble
  // stays open for the same key; an outside click or Esc closes it. groups: [{ title, set, zero, chips: [[label, count, active, onPick]] }].
  // zero keeps 0-count chips (에이전트: one chip per agent, so 못 쓰는 스킬 stays reachable).
  let filterOpen = "";
  function closeFilter() {
    filterOpen = "";
    document.querySelectorAll(".v4s-filter").forEach((w) => { w.querySelector(".v4s-pop")?.remove(); w.querySelector(".v4s-filter-btn").setAttribute("aria-expanded", "false"); });
  }
  let filterWired = false;
  function filterMenu(key, groups, extra = []) {
    if (!filterWired) {
      filterWired = true;
      document.addEventListener("pointerdown", (e) => { if (filterOpen && !e.target.closest?.(".v4s-filter")) closeFilter(); }, true);
      document.addEventListener("keydown", (e) => { if (filterOpen && e.key === "Escape") { closeFilter(); document.querySelector(".v4s-filter > button")?.focus(); } });
    }
    const wrap = deps.el("div", "v4s-filter");
    const n = groups.filter((g) => g.set).length;
    const btn = deps.el("button", `v4s-filter-btn${n ? " on" : ""}`, "필터"); btn.type = "button";
    btn.setAttribute("aria-haspopup", "dialog");
    if (n) btn.append(deps.el("output", "", String(n)));
    btn.append(deps.icon("caret-down"));
    const focused = [...document.querySelectorAll(".v4s-pop .chip")].indexOf(document.activeElement);
    const pop = () => {
      const box = deps.el("div", "v4s-pop"); box.setAttribute("role", "dialog"); box.setAttribute("aria-label", "필터");
      for (const g of groups) {
        const chips = g.chips.filter(([, count, active]) => g.zero || active || count !== 0).map(([label, count, active, onPick]) => filterChip(label, count, active, onPick));
        if (!chips.length) continue;
        const sec = deps.el("section", "v4s-pop-group");
        const row = deps.el("div", "v4s-pop-chips"); row.append(...chips);
        sec.append(deps.el("h4", "", g.title), row);
        if (g.extra) sec.append(g.extra);
        box.append(sec);
      }
      if (extra.length) { const foot = deps.el("div", "v4s-pop-foot"); foot.append(...extra.map(([label, run]) => deps.button(label, "small", null, () => { closeFilter(); run(); }))); box.append(foot); }
      return box;
    };
    const open = filterOpen === key;
    btn.setAttribute("aria-expanded", String(open));
    wrap.append(btn);
    if (open) {
      const box = pop();
      wrap.append(box);
      if (focused >= 0) queueMicrotask(() => box.querySelectorAll(".chip")[focused]?.focus({ preventScroll: true }));
    }
    btn.addEventListener("click", () => {
      if (filterOpen === key) { closeFilter(); return; }
      closeFilter();
      filterOpen = key;
      btn.setAttribute("aria-expanded", "true");
      wrap.append(pop());
    });
    return wrap;
  }

  // The list's search box sits in #controls, which the list redraw rebuilds: take the snapshot before clearing it.
  const keepFocus = () => globalThis.ArkismKeep.view(deps.$("#head-actions"));

  function skillRow({ sk, copies, open, copyIndex: i }) {
    const cell = deps.el("div", "v4s-text");
    // 무엇을 해 주는지가 제목, 이름은 그 아래 작은 줄.
    cell.append(deps.raw(deps.el("div", "v4s-title", shortLine(sk) || sk.name)));
    const meta = deps.el("div", "v4s-meta");
    meta.append(deps.raw(deps.el("span", "v4s-name", sk.name)));
    if (!i && copies.length > 1) {
      const c = deps.el("button", `copy-chip${open ? " open" : ""}`, `같은 이름 ${copies.length}개`); c.type = "button";
      c.title = open ? "접기" : "경로가 다른 같은 이름 스킬을 펼쳐요";
      c.addEventListener("click", (e) => { e.stopPropagation(); deps.state.openCopies[open ? "delete" : "add"](sk.name); deps.render(false); });
      meta.append(c);
    }
    if (i) meta.append(deps.el("span", "mono copy-path", sk.source_path || ""));
    cell.append(meta);
    const u = useOf(sk);
    const uses = deps.el("span", "v4s-uses", !deps.state.data.skillUse ? "…" : !u ? "기록 없음" : u.count ? `${u.count}번` : "안 씀");
    const side = [skillBadge(sk), uses].filter(Boolean); // which agents get it is in the skill itself
    const r = deps.row(`skill:${sk.id}`, "", [cell, ...side], deps.renderDetail);
    r.classList.add("v4s-row");
    if (i) r.classList.add("copy");
    return r;
  }

  function renderSkills() {
    if (deps.state.skillPage) return renderSkillPage();
    const collection = deps.state.skillTab === "trash" ? "skillTrash" : "skills";
    deps.catalogQuery.ensure(collection);
    const catalogState = deps.catalogQuery.snapshot(collection);
    // The first server list can take many seconds: until it lands, show the skills the app already loaded.
    const q = (deps.state.query || "").toLowerCase(), plain = deps.state.skillTab === "all" && deps.state.skillCat === "all" && !deps.state.skillModel;
    const skills = !catalogState.ready && !catalogState.error && !catalogState.items.length && plain
      ? deps.state.data.skills.filter((sk) => sk.status !== "deprecated" && (!q || `${sk.name} ${sk.description || ""}`.toLowerCase().includes(q))) : catalogState.items;
    const live = skills.filter((sk) => sk.status !== "deprecated");
    const completePage = catalogState.total === skills.length && !catalogState.stale;
    const versionsKnown = deps.state.versionsDone;
    const n = {
      missing: skills.filter(blockedAny).length, unused: deps.state.data.skillUse ? skills.filter(unused).length : null,
      caution: versionsKnown ? live.filter((sk) => ["warn", "bad"].includes(skillChecks(sk)?.security.cls)).length : null,
      update: live.filter((sk) => updatesOf(sk).length).length, plugin: skills.filter(fromPlugin).length
    };
    // The first page failed: one message in the list, no 0개 and no empty-filter text beside it.
    const failed = !!catalogState.error && !skills.length;
    deps.$("#title-count").textContent = deps.$("#title")?.classList.contains("sr-only") || failed || catalogState.total === null && !catalogState.ready ? "" : `${catalogState.total ?? live.length}개`; // no 0개 before the first page
    const restore = keepFocus();
    const agentRows = deps.skillAgents(), modelKeys = agentRows.map(([k]) => k);
    if (deps.state.skillModel && !modelKeys.includes(deps.state.skillModel.replace("!", ""))) deps.state.skillModel = "";
    // 에이전트: one chip per agent (logo + name, count = skills it can use); a picked agent gets a 쓰는/못 쓰는 toggle.
    const pickModel = (k) => () => { deps.state.skillModel = k; deps.render(false); };
    const agentOf = deps.state.skillModel.replace("!", "");
    const agentLabel = (k) => { const [, name, logo] = agentRows.find(([a]) => a === k); const l = deps.el("span", "v4s-pop-agent"); l.append(deps.agentLogo(logo, name), name); return l; };
    const models = [["모든 에이전트", "", !agentOf, pickModel("")], ...modelKeys.map((k) => [agentLabel(k), catalogState.facets.agents?.[k] ?? (completePage && !agentOf ? live.filter((sk) => allowed(sk, k)).length : ""), agentOf === k, pickModel(k)])];
    let modelToggle = null;
    if (agentOf) {
      modelToggle = deps.segment([["use", "쓰는 스킬"], ["not", "못 쓰는 스킬"]], deps.state.skillModel.startsWith("!") ? "not" : "use", (v) => pickModel(v === "not" ? `!${agentOf}` : agentOf)());
      modelToggle.classList.add("v4u-seg", "v4s-pop-toggle");
    }
    // 분류: 전체 + the owner's categories (설정 › 카테고리). An older server sends no category facets: no number rather than 0.
    const cats = deps.pages.prefs.categories;
    const pickCat = (id) => () => { deps.state.skillCat = id; deps.state.skillLimit = 0; deps.render(false); };
    const counts = catalogState.facets.categories, total = counts ? Object.values(counts).reduce((a,b) => a+b,0) : catalogState.total ?? "";
    const none = counts?.[""] || 0;
    const catChips = cats.length ? [["전체", total, deps.state.skillCat === "all", pickCat("all")], ...cats.map((c) => [c.name, counts ? counts[c.id] || 0 : "", deps.state.skillCat === c.id, pickCat(c.id)]), ...(none ? [["분류 안 됨", none, deps.state.skillCat === "none", pickCat("none")]] : [])] : [];
    // 정렬: the picked one shows its direction; picking it again flips it.
    const sorts = SKILL_SORTS.map(([k, l]) => [k === deps.state.skillSort ? [l, skillDir() > 0 ? " ↑" : " ↓"] : l, "", k === deps.state.skillSort, () => pickSkillSort(k)]);
    const bar = deps.el("div", "v4s-bar");
    const trash = deps.state.skillTab === "trash"; // its own list and heading, not a filter of this one
    if (trash) deps.pageBack("스킬", () => deps.go("skills", "all"));
    bar.append(filterMenu("skills", [
      { title: "카테고리", set: deps.state.skillCat !== "all", chips: catChips },
      { title: "상태", set: !trash && deps.state.skillTab !== "all", chips: SKILL_STATES.map(([k, l]) => [l, k === "all" || !completePage || deps.state.skillTab !== "all" ? "" : n[k] ?? "…", deps.state.skillTab === k, () => deps.go("skills", k)]) },
      { title: "에이전트", set: !!deps.state.skillModel, zero: true, chips: models, extra: modelToggle },
      { title: "정렬", chips: sorts }], [["비슷한 스킬 비교", deps.compareCatalog], ...(!trash && deps.trashed().length ? [["휴지통", () => deps.go("skills", "trash")]] : [])]), ...deps.barActions());
    deps.$("#head-actions").replaceChildren(bar);
    deps.$("#controls").replaceChildren();
    deps.$("#chips").replaceChildren();
    const statNote = failed ? "" : catalogState.error ? "전체 목록을 불러오지 못했어요. 다시 불러오기를 눌러 주세요." : catalogState.loading || catalogState.stale ? "전체 목록에서 찾는 중…" : "";
    deps.$("#stats").replaceChildren(...(statNote ? [deps.el("p", "meta memory-page-note", statNote)] : [])); // empty: no gap under the toolbar
    const items = skills;
    const groups = groupSkills(items, true);
    const limit = deps.state.skillLimit || 50;
    const list = deps.el("div", "v4s-list");
    const rows = groups.slice(0, limit).flatMap(copies => {
      const open = deps.state.openCopies.has(copies[0].name);
      return (open ? copies : copies.slice(0, 1)).map((sk, copyIndex) => ({ sk, copies, open, copyIndex }));
    });
    const table = deps.$("#table");
    table.className = "v4s-wrap";
    table.replaceChildren(list);
    deps.virtualList.mount({ container: list, scrollport: table, items: rows, row: skillRow, id: item => item.sk.id, key: JSON.stringify([deps.generation, deps.state.skillTab, deps.state.skillCat, deps.state.skillModel, deps.state.skillSort, deps.state.skillDir, deps.state.query]) });
    const generation = deps.generation, tab = deps.state.skillTab;
    if (failed) {
      const box = deps.el("div", "empty", "스킬 목록을 불러오지 못했어요. ");
      box.append(deps.button("다시 불러오기", "small", null, () => { void deps.catalogQuery.more(collection).catch(() => {}).finally(() => { if (generation === deps.generation && deps.state.view === "skills") deps.render(false); }); deps.render(false); }));
      list.append(box);
      restore();
      return;
    }
    const filtered = !trash && deps.state.skillTab !== "all" || deps.state.skillCat !== "all" || deps.state.skillModel;
    if (!items.length && catalogState.ready && trash && !filtered && !deps.state.query) list.append(deps.el("div", "empty", "휴지통이 비었어요."));
    else if (!items.length && catalogState.ready && !filtered && !deps.state.query) {
      // No skill at all yet: say so, with the one way to get the first.
      const box = deps.el("div", "empty", "아직 스킬이 없어요. GitHub 주소나 zip 파일로 첫 스킬을 설치해 보세요. ");
      box.append(deps.button("스킬 설치", "small", null, () => openSkillPage({ kind: "install" })));
      list.append(box);
    } else if (!items.length && catalogState.ready) {
      const box = deps.el("div", "empty");
      box.append(deps.el("div", "", filtered ? "조건에 맞는 스킬이 없어요." : "검색과 맞는 스킬이 없어요."));
      if (filtered) box.append(deps.button("필터 초기화", "small", null, () => {
        Object.assign(deps.state, { skillTab: trash ? "trash" : "all", skillCat: "all", skillModel: "", skillLimit: 0 });
        deps.render(false);
      }));
      list.append(box);
    }
    const more = collectionFooter({ document, name: collection, total: groups.length, shown: Math.min(limit, groups.length),
      snapshot: () => deps.catalogQuery.snapshot(collection),
      reveal: () => { deps.state.skillLimit = limit + 50; },
      fetch: () => { deps.state.skillLimit = limit + 50; return deps.catalogQuery.more(collection); },
      render: () => deps.render(false),
      isCurrent: () => generation === deps.generation && deps.state.view === "skills" && tab === deps.state.skillTab
    });
    if (more) { more.classList.add("v4s-foot"); table.append(more); }
    restore();
  }

  // ---------------------------------------------------------------- 스킬 상세 (v4)
  function skFacts(rows, wide) {
    const dl = deps.el("dl", `v4s-facts${wide ? " wide" : ""}`);
    for (const [k, v, cls] of rows) { if (!v) continue; const dd = deps.el("dd", cls || ""); dd.append(v); dl.append(deps.el("dt", "", k), dd); }
    return dl;
  }

  function skSection(title, aside) {
    const s = deps.el("section", "v4s-sec");
    const h = deps.el("div", "v4s-sec-head"); h.append(deps.el("h3", "", title));
    if (aside) h.append(deps.el("span", "mono", aside));
    s.append(h);
    return s;
  }

  // The detail is drawn again after every change and refresh: what the person opened in this skill stays open.
  let folds = { of: "", open: new Set() };
  function keepOpen(box, name) {
    const { open } = folds;
    box.open = open.has(name);
    box.addEventListener("toggle", () => open[box.open ? "add" : "delete"](name));
    return box;
  }
  // A section that starts folded: only its name shows until the owner opens it.
  function skFold(title) {
    const s = keepOpen(deps.el("details", "v4s-sec v4s-fold"), title);
    const h = deps.el("summary", "v4s-sec-head"); h.append(deps.el("h3", "", title));
    s.append(h);
    return s;
  }

  // 이렇게 말해 보세요: what to say to an agent. The phrases are the ones quoted in the skill's own description,
  // so nothing is made up; a description without any gets the plain "use this skill" line.
  function skillPhrases(sk) {
    const quoted = [...(sk.description || "").matchAll(/["“]([^"“”\n]{2,60})["”]/g)].map((m) => m[1].trim()).filter((t) => /[가-힣]/.test(t));
    return [...new Set(quoted)].slice(0, 4);
  }
  function skillSaySection(sk) {
    const sec = skSection("이렇게 말해 보세요");
    const list = deps.el("div", "v4s-say");
    const phrases = skillPhrases(sk);
    for (const text of phrases.length ? phrases : [`${sk.name} 스킬로 도와줘`]) {
      const b = deps.el("button", "v4s-say-item"); b.type = "button"; b.title = "복사";
      const words = deps.el("span", "", text);
      b.append(phrases.length ? deps.raw(words) : words, deps.icon("copy"));
      b.addEventListener("click", () => { Promise.resolve().then(() => b.ownerDocument.defaultView.navigator.clipboard.writeText(words.textContent)).then(() => deps.notice("복사했어요."), () => deps.notice("복사하지 못했어요.")); });
      list.append(b);
    }
    sec.append(list);
    return sec;
  }
  // The lead is the plain part of the description: the quoted phrases already have their own section.
  const skillLead = (sk) => (skillPhrases(sk).length ? shortLine(sk) : sk.description);

  // 필요한 스킬: the skills this version declares in its front matter (requires, recommends). A skill with
  // no active version in this space is flagged: load_skill cannot bring it along until it is added.
  function skillDependencySection(sk) {
    const missing = new Set(sk.missing_dependencies || []);
    const sec = missing.size ? skSection("필요한 스킬") : skFold("필요한 스킬"); // a missing one must be seen
    sec.append(skFacts(sk.dependencies.map((d) => {
      const v = deps.el("span", "");
      v.append(deps.el("span", "", d.relation === "requires" ? "먼저 필요" : "함께 쓰면 좋음"));
      if (missing.has(d.skill_id)) v.append(" ", deps.el("span", "v4s-pill amber", "없음"));
      return [d.skill_id, v, "mono"];
    })));
    if (missing.size) sec.append(deps.el("p", "meta", `이 공간에 없는 스킬 ${missing.size}개가 있어요. 그 스킬을 가져오기 전에는 함께 불러올 수 없어요.`));
    return sec;
  }

  // 쓰는 에이전트: one 이 스킬 켜기/끄기 switch; the per-agent chips sit under 에이전트마다 고르기. Both only stage changes: until
  // 적용 (here for this skill, or in the change bar for all of them) every sentence says what will change, not what is.
  function skillAgentsSection(sk) {
    const shown = deps.shownAgents();
    const planned = (k) => deps.state.pending.get(`${sk.id}|${k}`);
    const on = shown.filter(([k]) => (planned(k) ? planned(k) === "allow" : allowed(sk, k))).length;
    const waiting = [...deps.state.pending.keys()].some((key) => key.startsWith(`${sk.id}|`));
    const sec = deps.el("section", "v4s-sec v4s-agents-sec"), row = deps.el("div", "v4s-switch"), text = deps.el("div", "");
    const now = on ? `${on}개 에이전트가 이 스킬을 받아요.` : paused(sk) ? "보안 위험이라 멈춰 있어요. 켜면 에이전트에게 다시 추천해요." : "지금은 어느 에이전트도 받지 않아요.";
    const then = on ? `적용하면 ${on}개 에이전트가 이 스킬을 받아요.` : "적용하면 어느 에이전트도 받지 않아요.";
    text.append(deps.el("h3", "", "이 스킬 쓰기"), deps.el("p", "meta", waiting ? then : now));
    row.append(text, deps.switchButton(!!on, "이 스킬 쓰기", () => stageAll(sk, on ? "block" : "allow")));
    sec.append(row);
    if (waiting) { // on a phone the detail covers the change bar
      const wait = deps.el("div", "v4s-switch");
      wait.append(deps.el("p", "meta", "적용을 눌러야 바뀌어요."), deps.button("되돌리기", "small", null, () => dropChanges(sk.id)), deps.button("적용", "primary small", null, () => applyChanges(sk.id)));
      sec.append(wait);
    }
    const more = keepOpen(deps.el("details", "v4s-pick"), "agents");
    more.append(deps.el("summary", "", "에이전트마다 고르기"));
    const grid = deps.el("div", "v4s-agent-chips");
    for (const [k, n, logo] of shown) {
      const plan = planned(k);
      const a = deps.el("button", `v4s-agent${allowed(sk, k) ? " on" : " off"}${plan ? " staged" : ""}`); a.type = "button";
      a.append(deps.agentLogo(logo, n), deps.el("span", "", n));
      if (plan) a.append(deps.el("span", "", plan === "allow" ? "켤 예정" : "끌 예정"));
      a.title = `${plan ? "누르면 예정을 취소해요" : allowed(sk, k) ? `${n}에서 써요 · 누르면 뺄 예정` : `${n}에서 못 써요 · 누르면 추가 예정`} · ${deps.pcLink(k).title}`;
      a.addEventListener("click", () => toggleCell(sk, k));
      grid.append(a);
    }
    more.append(grid);
    sec.append(more);
    return sec;
  }

  // Out of the trash again: from the detail, or right after a move (the notice's 되돌리기).
  async function restoreSkills(list) {
    const back = [];
    let failed;
    for (const sk of list) await deps.setSkillStatus(sk, "active").then(() => back.push(sk), (e) => { failed = e; });
    if (back.length) {
      const ids = new Set(back.map((sk) => sk.id));
      deps.writeKey(deps.TRASH_KEY, deps.readKey(deps.TRASH_KEY, []).filter((x) => !ids.has(x.id)));
      deps.state.data.skills = await deps.collectionPaging.read("skills", true).catch(() => deps.state.data.skills);
      deps.state.data.skillTrash = await deps.loadTrash();
      await deps.catalogQuery.refreshVisible();
      if (ids.has(String(deps.state.selected).replace(/^skill:/, ""))) deps.state.selected = null;
      deps.render(false);
      deps.renderDetail();
    }
    deps.notice(failed ? `되돌리지 못했어요 (${failed.message}).` : back.length > 1 ? `스킬 ${back.length}개를 되돌렸어요.` : `${back[0].name}를 되돌렸어요.`);
  }

  const FINDING_KO = { secret: "키나 토큰 같은 비밀값이 그대로 적혀 있어요", remote_exec: "인터넷에서 받은 코드를 바로 실행해요",
    destructive: "폴더나 디스크를 통째로 지울 수 있는 명령이 있어요", credential_access: "SSH 키·AWS·브라우저 쿠키 같은 로그인 정보 파일을 읽어요",
    exfiltration: "비밀값을 모르는 주소로 보낼 수 있는 명령이 있어요", prompt_injection: "에이전트에게 원래 지시를 무시하거나 사용자에게 숨기라는 문장이 있어요" };
  const SEVERITY_KO = { CRITICAL: "심각도 아주 높음", HIGH: "심각도 높음", MEDIUM: "심각도 보통", LOW: "심각도 낮음", INFO: "참고" };
  function findingText(label) {
    const parts = String(label).split(" · ");
    if (parts.length < 2) return label;
    const at = /^(.+):(\d+)$/.exec(parts[parts.length - 1]);
    if (at) parts.pop();
    const sev = parts.find((x) => SEVERITY_KO[x.toUpperCase()]);
    const what = FINDING_KO[parts[0]] || parts.filter((x) => x !== sev).join(" · ");
    return [what, at ? (at[2] === "0" ? at[1] : `${at[1]} ${at[2]}번째 줄`) : "", sev ? SEVERITY_KO[sev.toUpperCase()] : ""].filter(Boolean).join(" · ");
  }
  // 보안 주의·위험 says why right under the name; the verdict is advice, only a paused skill is held back.
  function securityCard(sk, c) {
    const bad = c.security.cls === "bad";
    const card = deps.el("div", "v4s-attn small v4s-why");
    const t = deps.el("div", "v4s-attn-text");
    const list = deps.el("ul", "");
    for (const r of c.security.reasons.length ? c.security.reasons : ["검사 도구가 구체적인 이유를 보내지 않았어요"]) list.append(deps.el("li", "", findingText(r)));
    t.append(deps.el("strong", "", bad ? "보안 위험 · 쓰지 않는 걸 권해요" : "보안 주의 · 아래 내용을 확인해 주세요"),
      deps.el("p", "", !bad ? "검사에서 조심할 내용을 찾았어요. 막지는 않아서 그대로 쓸 수 있어요."
        : paused(sk) ? "검사에서 위험한 내용을 찾았어요. 아래에서 직접 켜기 전까지 Arkism이 에이전트에게 추천하지 않아요. 파일은 에이전트 폴더에 남아 있으니, 믿을 수 없으면 휴지통으로 옮기세요."
          : "검사에서 위험한 내용을 찾았어요. 막지는 않아서 에이전트가 지금도 쓸 수 있어요. 믿을 수 없으면 아래에서 끄거나 휴지통으로 옮기세요."),
      list);
    card.append(t);
    return card;
  }
  const skillTalk = new Map(); // AI talks per skill, kept while the app is open
  async function skillDetailV4(sk) {
    const openBetter = () => { openSkillPage({ kind: "better", id: sk.id }); focusPage(); };
    if (folds.of !== sk.id) folds = { of: sk.id, open: new Set() }; // another skill starts folded
    const cat = deps.pages.categoryOf(sk)?.name || "분류 안 됨";
    const body = deps.detailShell(cat);
    const top = deps.el("div", "v4s-head");
    const titleRow = deps.el("div", "v4s-namebar");
    const what = shortLine(sk);
    titleRow.append(deps.raw(deps.el("h2", what ? "" : "v4s-name", what || sk.name)));
    top.append(titleRow);
    if (what) top.append(deps.raw(deps.el("p", "v4s-lead v4s-name", sk.name)));
    if (skillLead(sk) && skillLead(sk) !== what) top.append(deps.raw(deps.el("p", "v4s-lead v4s-more-lead", skillLead(sk))));
    // One AI button (ai-chat.js, Figma 1385:5245): it explains in the bubble, and its footer opens 개선하기 for a live skill.
    const aiBtn = window.ArkismAIChat.button({ state: skillTalk.get(sk.id) || skillTalk.set(sk.id, {}).get(sk.id), label: "AI 설명", title: "AI 설명", sub: sk.name,
      greeting: "무엇이 궁금하세요?\n쉽게 설명하거나, 바로 고쳐 볼 수 있어요.",
      placeholder: "궁금한 것을 물어보세요", quick: ["쉽게 설명해 줘", "언제 쓰면 좋아?", "예시를 들어 줘"],
      footer: sk.status === "deprecated" ? null : { label: "이 스킬 개선하기", hint: "교훈을 모아 새 버전을 만들고, 기존 버전과 비교해요", onClick: openBetter },
      ask: async (q, history) => ({ say: await deps.crew.explainSkill((deps.state.data.skills || []).find((x) => x.id === sk.id) || sk, q, history) }) });
    titleRow.append(aiBtn);
    const u = useOf(sk);
    // What the checks say: the card under the name, the pills and 품질·보안 검사. The version record and the check of
    // its files arrive after the first paint, so this runs again for each.
    const chips = deps.el("div", "v4s-chips"), checksBox = deps.el("div", "");
    let warning = null;
    function paintChecks() {
      const c = skillChecks(sk);
      const pills = [];
      if (c) {
        const cls = { ok: "", off: " muted" };
        const quality = deps.el("span", "v4s-pill" + (c.quality.cls === "ok" ? "" : " amber"));
        quality.append(deps.el("span", "", c.quality.label), " " + c.quality.grade + (c.quality.score === null ? "" : " · " + c.quality.score));
        const security = deps.el("span", `v4s-pill${cls[c.security.cls] ?? " amber"}`);
        security.append(deps.el("span", "", c.securitySourceLabel || "보안"), " ", deps.el("span", "", c.security.label));
        if (c.qualityScanPath) quality.title = c.qualityScanPath;
        if (c.securityScanPath && !c.file) security.title = c.securityScanPath;
        pills.push(quality, security);
      }
      if (deps.state.data.skillUse) pills.push(deps.el("span", "v4s-pill muted", !u ? "사용 기록 없음" : u.count ? `${u.count}번 사용 · ${deps.ago(u.last_used_at)}` : "최근 60일 안 씀"));
      chips.replaceChildren(...pills);
      checksBox.replaceChildren(deps.checksSection(sk));
      warning?.remove();
      warning = c && ["warn", "bad"].includes(c.security.cls) ? securityCard(sk, c) : null;
      if (warning && top.parentNode) top.after(warning);
    }
    paintChecks();
    top.append(deps.skillImprove.status(sk, openBetter));
    const parts = [top];
    if (warning) parts.push(warning);
    const draft = sk.status !== "deprecated" && drafts().find((d) => d.skill_id === sk.id);
    if (draft) parts.push(draftCard(deps.el("strong", "", "새 버전이 기다려요"), inAgentFolder(draft.source_path || sk.source_path) ? READ : KEPT, () => openDraft(draft)));
    if (sk.status === "deprecated") {
      const card = deps.el("div", "v4s-attn small");
      const t = deps.el("div", "v4s-attn-text"); t.append(deps.el("strong", "", "휴지통에 있어요"), deps.el("p", "", "에이전트가 읽지 않아요. 되돌리면 바로 다시 받아요."));
      card.append(t, deps.button("되돌리기", "primary", null, () => restoreSkills([sk])));
      parts.push(card);
    }
    // How to use it comes first (이렇게 말해 보세요, 언제 쓰나요, 쓰는 에이전트); where it came from and its records stay folded.
    if (sk.status !== "deprecated") parts.push(skillSaySection(sk));
    const when = skSection("언제 쓰나요");
    const whenRows = deps.el("div", ""); when.append(whenRows, deps.el("p", "meta", "불러오는 중…"));
    parts.push(when);
    if (sk.dependencies?.length) parts.push(skillDependencySection(sk));
    if (sk.status !== "deprecated") parts.push(skillAgentsSection(sk));
    const crewSec = deps.crew.skillExperts(sk);
    if (crewSec) parts.push(crewSec);
    // 버전과 기록: source, version (+ its update action), place, history, and the folded checks/usage.
    const r = deps.repoOf(sk), ups = updatesOf(sk);
    const ver = (v) => (/^\d/.test(v || "") ? `v${v}` : v || "");
    const rec = skFold("버전과 기록");
    rec.classList.add("v4s-rec");
    if (chips.childNodes.length) rec.append(chips);
    const upstreamStatus = ups.length ? `→ ${ver(ups[0].to)} 있음` : r?.behind > 0 ? `새 커밋 ${r.behind}개` : r?.behind === 0 && r.checked_at ? "마지막 확인 시 최신" : "";
    const verCell = deps.el("span", "v4s-ver");
    const versionText = deps.el("span", "mono");
    verCell.append(versionText);
    const link = (label, onClick) => { const b = deps.el("button", "v4s-link", label); b.type = "button"; b.addEventListener("click", onClick); return b; };
    const versions = sk.status === "deprecated" ? null : skillSelectionView(deps, sk.id, "", (version) => openSkillPage(improvePage(sk.id, 2, version)));
    let history = null;
    if (versions) {
      if (ups.length) verCell.append(deps.button("업데이트 받기", "small", null, () => deps.updateSkills(ups)));
      else if (r) {
        const checking = (deps.state.data.tools?.requests || []).some((q) => q.kind === "skill_check" && q.name === r.repo && q.status === "pending");
        const b = deps.button(checking ? "확인 중…" : "업데이트 확인", "small", null, () => deps.checkSkillRepo(r)); b.disabled = checking; verCell.append(b);
      }
      const n = (sk.version_history || []).filter((id) => id !== sk.active_version).length; // the version in use is not a past one
      history = link(n ? `지난 버전 ${n}개 ›` : "지난 버전 보기 ›", () => {
        versions.open = true;
        versions.querySelector("summary").focus({ preventScroll: true });
        versions.scrollIntoView({ block: "nearest" });
      });
    }
    if (r?.checked_at) verCell.append(deps.el("small", "meta", `마지막 확인 ${deps.ago(r.checked_at)}`));
    const originBox = skFold("원본 저장소와 버전");
    if (ups.length) originBox.open = true; // a waiting update must be seen
    const originRows = deps.el("div", "");
    originBox.append(originRows);
    parts.push(originBox);
    function showOrigin(origin, fromInstallation = false, number = null, analysis = {}) {
      const value = analysis.version || sk.version || "";
      const hash = analysis.content_hash || sk.content_hash || "";
      const shorthand = /^[a-f0-9]{16}$/i.test(value);
      const fingerprint = shorthand && /^[a-f0-9]{64}$/i.test(hash) && hash.toLowerCase().startsWith(value.toLowerCase());
      const unverified = shorthand && !/^[a-f0-9]{64}$/i.test(hash);
      const sourceVersion = !fingerprint && !unverified && value ? (shorthand ? value : ver(value)) : "";
      versionText.textContent = [sourceVersion, upstreamStatus].filter(Boolean).join(ups.length ? " " : " · ");
      const repo = githubOrigin(origin?.repository || r?.remote);
      const anchor = (label, url) => {
        const a = deps.el("a", "v4s-link", label);
        a.href = url; a.target = "_blank"; a.rel = "noopener noreferrer";
        return a;
      };
      const commit = origin?.commit;
      const base = "https://github.com/" + repo;
      const compare = repo && /^[a-f0-9]{40}$/i.test(commit || "") ? anchor("GitHub에서 변경 확인", base + "/compare/" + commit + "...HEAD") : "";
      originRows.replaceChildren(skFacts([
        ["저장소", repo ? anchor(repo, base) : (r?.remote || r?.repo || "연결 정보 없음")],
        ["가져온 경로", sk.source_path || "", "mono"],
        [fromInstallation ? "이 PC 설치 기록의 커밋" : "가져온 커밋", commit || "", "mono"],
        ["저장소 커밋", r?.head || "", "mono"],
        ["Arkism 승인판", number ? "@" + number : "확인할 수 없음"],
        ["본문 지문", fingerprint ? value : "", "mono"], ["기록된 버전 값", unverified ? value : "", "mono"],
        [sourceVersion ? "원본 버전" : "원본 업데이트", sourceVersion || upstreamStatus || verCell.childNodes.length > 1 ? verCell : ""],
        ["원본 비교", compare],
        ["업데이트 확인", !r && !compare ? "비교할 원본 저장소나 기준 커밋이 등록되지 않았어요." : ""]
      ]));
    }
    showOrigin(null);
    // 품질·보안 검사와 에이전트별 사용 기록은 접어 두고, 검사·사용 줄을 누르면 연다.
    const more = deps.el("div", "v4s-more");
    more.hidden = true;
    more.append(checksBox);
    if (deps.state.data.skillUse) {
      const s = deps.section("최근 60일 사용", u ? `마지막 ${deps.ago(u.last_used_at)}` : "");
      s.append(u?.count ? deps.facts(Object.entries(u.by_runtime || {}).sort((a, b) => b[1] - a[1]).map(([rt, n]) => [deps.agentName(rt) || rt, `${n}번`]))
        : deps.el("p", "meta", u ? "60일 동안 안 썼어요." : "사용 기록이 없어요. 안 썼거나, 에이전트가 기록을 남기지 않은 거예요."));
      more.append(s);
    }
    const pcs = skSection("에이전트 PC 연결");
    const pcRow = deps.el("div", "v4s-chips");
    for (const [k, n] of deps.shownAgents()) { const t = deps.el("span", "v4s-pc"); t.append(deps.pcLink(k), n); pcRow.append(t); }
    pcs.append(pcRow, deps.pcLegend());
    more.append(pcs);
    const checks = link("품질·보안 검사, 에이전트별 사용 기록 ›", () => { more.hidden = !more.hidden; checks.setAttribute("aria-expanded", String(!more.hidden)); });
    checks.setAttribute("aria-expanded", "false");
    rec.append(skFacts([["이력", history], ["검사·사용", checks]]), more);
    if (versions) rec.append(versions, skillPairView(deps, sk));
    parts.push(rec);
    const foot = deps.el("div", "v4s-trash");
    if (sk.status !== "deprecated") foot.append(deps.button("개선하기", "", null, openBetter));
    if (sk.version_id) foot.append(deps.button("zip으로 내보내기", "ghost", null, () => exportSkillZip(sk)));
    if (sk.status !== "deprecated") foot.append(deps.button("휴지통으로", "ghost danger", null, () => deps.confirmBatch([sk], () => deps.trashSkills([sk]))));
    if (foot.childNodes.length) { const manage = skFold("개선·내보내기·삭제"); manage.append(foot); parts.push(manage); }
    body.append(...parts);
    const g = deps.generation;
    async function loadVersion() {
      const [v, parent] = await Promise.all([
        deps.request(`/v1/skill_versions/${encodeURIComponent(sk.version_id)}?${deps.query()}`).catch(() => null),
        deps.request(`/v1/skills/${encodeURIComponent(sk.id)}?${deps.query()}`).catch(() => null)
      ]);
      if (g !== deps.generation || deps.state.selected !== `skill:${sk.id}` || !when.isConnected) return;
      if (!v) {
        const retry = deps.button("다시 시도", "small", null, () => {
          retry.disabled = true;
          return loadVersion();
        });
        when.replaceChildren(when.firstChild, deps.el("p", "meta", "불러오지 못했어요. 연결과 접근 권한을 확인하고 다시 조회하세요."), retry);
        return;
      }
      // A palette hit may not be in any page whose versions were prefetched.
      // The selected detail's version read must still surface security findings.
      if (!deps.state.versions.get(v.id) && v.id === sk.version_id && v.skill_id === sk.id) {
        deps.state.versions.set(v.id, v);
        paintChecks();
      }
      renderVersion(v, parent);
    }
    // No scan has read this skill's folder: let the server check the files it keeps. Without an answer it stays 아직 검사 안 함.
    async function loadFileCheck() {
      if (!sk.version_id || fileChecks.has(sk.version_id) || hostChecks(sk).some((x) => x.verdict in VERDICTS && sameScanFolder(sk, x))) return;
      const check = await deps.request(`/v1/skill_versions/${encodeURIComponent(sk.version_id)}/check?${deps.query()}`).catch(() => null);
      if (!(check?.verdict in VERDICTS) || check.version_id !== sk.version_id) return;
      fileChecks.set(sk.version_id, check);
      if (g === deps.generation && when.isConnected) { paintChecks(); repaintBadge(sk); }
    }
    await Promise.all([loadVersion(), loadFileCheck()]);
    function renderVersion(v, parent) {
      const a = v?.analysis || {};
      const digest = v?.analysis?.content_hash || sk.content_hash;
      const receipt = matchingInstallReceipt(deps.state.data.tools?.skill_install_receipts || [], sk.source_path, digest);
      const recorded = v?.skill_origin;
      const origin = recorded?.repository || (recorded?.commit && recorded.commit !== receipt?.commit) ? recorded : receipt || recorded;
      showOrigin(origin, !!receipt && origin === receipt, approvedNumber(parent, v, sk, deps.state.scope), v.id === sk.version_id && v.skill_id === sk.id ? a : {});
      if (v.approved_by && v.id === sk.version_id && v.skill_id === sk.id) {
        const area = deps.el("div", "");
        const list = deps.el("ul", "");
        const owner = () => JSON.stringify([deps.generation,deps.state.server,deps.state.token,deps.state.scope,deps.state.selected]);
        const initialOwner = owner();
        const current = () => area.isConnected && owner() === initialOwner;
        let loaded = false, pageTicket = 0;
        const show = link("승인 버전의 보조 파일", async () => {
          if (!current()) return;
          if (loaded) {
            pageTicket++;
            list.hidden = !list.hidden;
            if (list.hidden) for (const preview of list.querySelectorAll("details[open]")) preview.open = false;
            show.setAttribute("aria-expanded", String(!list.hidden));
            return;
          }
          if (show.disabled) return;
          show.disabled = true;
          try {
            const first = await approvedCompanionFiles(deps, sk, v, 0);
            const { files } = first;
            if (!current()) return;
            list.replaceChildren();
            for (const [name, file] of files || []) {
              if (name === "SKILL.md") continue;
              const row = deps.el("li", "");
              const path = deps.el("code", "", name); path.translate = false;
              if (file.omitted) {
                const availability = deps.el("small", "meta", "해시만 보관");
                availability.append(" · ", deps.el("span", "", omissionReason[file.omitted]));
                row.append(path, availability);
              } else row.append(companionPreview(deps, sk, v, name, file.sha256, path));
              list.append(row);
            }
            if (!list.childNodes.length) list.append(deps.el("li", "meta", "이 승인 버전에 보관된 보조 파일이 없어요."));
            if (first.missing.length) {
              const repair = deps.el("li", "");
              const renderPage = ({missing,excerpts,total}, offset) => {
                repair.replaceChildren();
                const title = total === null ? "본문에서 참조하지만 승인 버전에 없는 경로 (최대 32개)" : "본문에서 참조하지만 승인 버전에 없는 경로";
                repair.append(deps.el("strong", "", title));
                if (total !== null) repair.append(" · ", deps.raw(deps.el("span","mono",(offset+1)+"–"+(offset+missing.length)+" / "+total)));
                const pageLink = (label, next) => link(label, async () => {
                  const serial = ++pageTicket;
                  const live = () => current() && !list.hidden && serial === pageTicket;
                  try {
                    const page = await approvedCompanionFiles(deps,sk,v,next);
                    if (!live()) return;
                    if (page.total !== first.total) throw Error();
                    renderPage(page,next);
                  } catch {
                    if (live()) {
                      repair.replaceChildren(deps.el("small","meta","불러오지 못했어요. 연결과 접근 권한을 확인하고 다시 조회하세요."));
                      loaded=false;
                    }
                  }
                });
                if (offset) repair.append(pageLink("이전",offset-32));
                if (total !== null && offset+missing.length<total) repair.append(pageLink("다음",offset+missing.length));
                for (const name of missing) {
                  const mentions = excerpts.get(name) || [];
                  if (mentions.length) {
                    repair.append(referenceContext(deps,name,mentions,live=>readReferenceBody(deps,sk,v,name,live,offset || undefined)));
                  } else repair.append(deps.raw(deps.el("div", "mono", name)));
                }
                repair.append(historyFileSearch(deps, sk, v, missing, offset || undefined));
                repair.append(deps.el("p", "meta", "실제 필요한 파일인지 출처를 확인한 뒤, 설치된 SKILL.md 옆에 위 상대 경로로 복원하세요. 기존 파일은 덮어쓰지 마세요."));
                if (sk.source_path) repair.append(deps.raw(deps.el("div", "mono", sk.source_path)));
                repair.append(deps.el("p", "meta", "앱은 시작할 때와 약 10분마다 관리 대상 폴더의 변경을 확인해요. 같은 스킬의 새 버전 후보가 생기면 파일 차이와 독립 평가를 검토하세요. 승인·적용 전까지 기존 버전이 유지돼요."));
                const review = () => openSkillPage({ kind: "improve", id: sk.id, step: 2 });
                const zip = skillZipRepair(deps, sk, v, missing, review, files);
                if (zip) repair.append(zip);
                repair.append(link("버전 후보 검토", review));
              };
              renderPage(first,0);
              list.append(repair);
            }
            loaded = true;
          } catch {
            if (current()) list.replaceChildren(deps.el("li", "meta", "불러오지 못했어요. 연결과 접근 권한을 확인하고 다시 조회하세요."));
          } finally {
            show.disabled = false;
            list.hidden = false;
            show.setAttribute("aria-expanded", "true");
          }
        });
        show.setAttribute("aria-expanded", "false");
        list.hidden = true;
        area.append(show, list);
        rec.append(area);
      }
      if (/^[a-f0-9]{64}$/i.test(digest || "")) {
        const check = deps.el("details", "");
        check.append(deps.el("summary", "v4s-link", "GitHub의 SKILL.md와 비교"));
        const input = deps.el("input");
        input.placeholder = "GitHub 파일 주소 또는 소유자/저장소/폴더/SKILL.md";
        input.setAttribute("aria-label", "비교할 GitHub 파일");
        const repo = githubOrigin(origin?.repository || r?.remote);
        const relative = repo && repo.toLowerCase() === githubOrigin(r?.remote).toLowerCase() && relativeSkillPath(sk.source_path, r.repo);
        const receiptMatches = receipt && repo === githubOrigin(receipt.repository) && (!origin.commit || origin.commit === receipt.commit);
        const upstreamFile = receiptMatches ? receipt.upstream_file : relative;
        const commit = receiptMatches ? receipt.commit : origin?.commit;
        let unpinned = "";
        if (upstreamFile) {
          unpinned = repo + "/" + upstreamFile;
          input.value = /^[a-f0-9]{40}$/i.test(commit || "")
            ? "https://github.com/" + repo + "/blob/" + commit + "/" + upstreamFile.split("/").map(encodeURIComponent).join("/")
            : unpinned;
        }
        const shared = sharedSkillReference(deps, sk, digest, originBox);
        if (shared.savedPath) input.value = shared.savedPath;
        const scope = deps.state.scope;
        const storageKey = JSON.stringify(["skill-file-check", scope.workspace_id, scope.project_id, scope.user_id, sk.id, sk.version_id, digest]);
        const saved = deps.readKey(storageKey, null);
        const status = deps.el("p", "meta", "");
        status.setAttribute("role", "status");
        let checked;
        const currentStatus = deps.el("p", "meta", "");
        currentStatus.setAttribute("role", "status");
        const current = deps.button("기본 브랜치와 비교", "small", null, async () => {
          current.disabled = true; compare.disabled = true; input.disabled = true;
          currentStatus.textContent = "확인 중…";
          try {
            const result = await compareDefaultSkillFile(checked.path, digest);
            checked = { ...checked, latest: { ...result, at: new Date().toISOString() } };
            display(checked);
            deps.writeKey(storageKey, checked);
          } catch (e) {
            checked = { ...checked, latest: null };
            deps.writeKey(storageKey, checked);
            currentStatus.textContent = e.message;
          }
          finally { current.disabled = false; compare.disabled = false; input.disabled = false; }
        });
        const folderStatus = deps.el("div", "meta", "");
        folderStatus.setAttribute("role", "status");
        const folder = deps.button("GitHub 원본 폴더 변경 확인", "small", null, async () => {
          const selected = checked.path;
          folder.disabled = true;
          folderStatus.textContent = "확인 중…";
          try {
            const result = await compareUpstreamFolder(selected);
            if (folder.hidden || input.value !== selected) return;
            if (!result.changes.length) folderStatus.textContent = "비교한 커밋 이후 원본 폴더의 파일 변경이 없어요.";
            else {
              const list = deps.el("ul", "");
              for (const change of result.changes) {
                const name = deps.el("code", "", change.path);
                name.translate = false;
                const row = deps.el("li", "", change.status);
                row.append(" · ", name);
                list.append(row);
              }
              folderStatus.replaceChildren(list);
            }
          } catch (e) {
            if (!folder.hidden && input.value === selected) folderStatus.textContent = e.message;
          } finally { folder.disabled = false; }
        });
        folder.hidden = true;
        current.hidden = true;
        function display(result) {
          checked = result;
          input.value = result.path;
          status.textContent = `${result.path} · ${result.same ? "내용 일치" : "내용 다름"} · ${deps.ago(result.at)} 확인`;
          current.hidden = !result.same || !defaultBranchComparison(result.path);
          folder.hidden = current.hidden;
          shared.select(result.same ? result.path : "");
          const latest = result.latest;
          currentStatus.textContent = !current.hidden && typeof latest?.same === "boolean"
            ? `기본 브랜치 · ${latest.same ? "내용 일치" : "내용 다름"} · ${deps.ago(latest.at)} 확인` : "";
          if (!current.hidden && latest?.relocated) {
            currentStatus.append(" · ", deps.el("span", "", "기본 브랜치의 새 경로"), " ", deps.el("code", "", latest.relocated));
          }
        }
        input.addEventListener("input", () => {
          shared.select("");
          folder.hidden = true; folderStatus.textContent = "";
          current.hidden = true; currentStatus.textContent = ""; status.textContent = "";
        });
        const superseded = saved?.path === unpinned && input.value !== unpinned;
        if (!superseded && saved && typeof saved.path === "string" && typeof saved.same === "boolean" && (!shared.savedPath || saved.path === shared.savedPath)) display(saved);
        const compare = deps.button("파일 버전 확인", "small", null, async () => {
          shared.select("");
          folder.hidden = true; folderStatus.textContent = "";
          current.hidden = true; currentStatus.textContent = ""; compare.disabled = true; input.disabled = true; status.textContent = "확인 중…";
          try {
            const path = input.value.trim();
            const same = await compareSkillFile(path, digest);
            const result = { path, same, at: new Date().toISOString() };
            display(result);
            deps.writeKey(storageKey, result);
          } catch (e) { status.textContent = e.message; }
          finally { compare.disabled = false; input.disabled = false; }
        });
        check.append(input, compare, current, folder);
        originBox.append(check, status, currentStatus, folderStatus);
      }
      const join = (x) => (Array.isArray(x) ? x.join(" · ") : x || "");
      const rows = [["이럴 때", join(a.use_when)], ["쓰지 마세요", join(a.avoid_when)], ["쓰는 도구", join(a.tools)]];
      when.replaceChildren(when.firstChild, ...(rows.some(([, x]) => x) ? [skFacts(rows, true)] : [deps.el("p", "meta", "스킬 설명에 쓰는 때가 적혀 있지 않아요.")]));
    }
  }


  // SKILL.md와 번들 파일을 zip으로 받는다. 앱의 API 다리는 JSON 글만 읽어서 base64로 받는다.
  async function exportSkillZip(sk) {
    let url;
    try {
      const z = await deps.request(`/v1/skill_versions/${encodeURIComponent(sk.version_id)}/zip?${deps.query({ format: "json" })}`);
      const bytes = Uint8Array.from(atob(z.content_base64), (c) => c.charCodeAt(0));
      url = URL.createObjectURL(new Blob([bytes], { type: "application/zip" }));
      const link = deps.el("a"); link.href = url; link.download = z.filename; link.click();
      deps.notice(`${z.filename} 다운로드를 시작했어요.`); // a link click cannot tell whether the save went through
    } catch (_) { deps.notice("zip을 만들지 못했어요. 잠시 뒤 다시 시도해 주세요."); }
    finally { if (url) setTimeout(() => URL.revokeObjectURL(url), 1000); }
  }


  // ---------------------------------------------------------------- 스킬 안의 페이지: 개선하기 · 설치
  function renderSkillPage() {
    const p = deps.state.skillPage;
    ["#controls", "#chips", "#stats"].forEach((q) => deps.$(q).replaceChildren());
    deps.$("#chips").classList.remove("v4s-cats");
    const table = deps.$("#table");
    table.className = "v4s-wrap v4s-page";
    deps.pageBack(p.from === "todo" ? "검토" : "스킬", () => deps.go(p.from || "skills"));
    const key = skillPageKey();
    const fresh = !skillPageCache || skillPageCache.key !== key;
    if (p.kind === "improve" || p.kind === "better") {
      const sk = deps.catalogQuery.record(`skill:${p.id}`) || deps.state.data.skills.find((x) => x.id === p.id) || p.skill;
      if (!sk) { deps.state.skillPage = null; return renderSkills(); }
      if (fresh) {
        const side = deps.el("div", "v4s-side");
        const main = p.kind === "improve" ? improveMain(sk, p, side)
          : deps.skillImprove.page(sk, { box: side, section: skSection, facts: skFacts, table: improveTable }, (step, version) => openSkillPage(improvePage(sk.id, step, version)));
        skillPageCache = { key, side, main };
      }
    } else if (p.kind === "install") {
      if (fresh) { const side = deps.el("div", "v4s-side"); skillPageCache = { key, side, main: deps.catalog.installPage(side, () => skillPageCache?.key === key && deps.state.view === "skills") }; }
    }
    table.replaceChildren(skillPageCache.main);
  }

  // The step's module fills the right panel (side.box) with its live status and actions, and may add a second card (side.extra).
  // version: the version the page is about; without it the steps take the newest one.
  const improvePage = (id, step, version) => ({ kind: "improve", id, step, ...(version && { version }) });
  // Which steps the version of a page has been through: there is a proposal, its comparison passed, a person approved it.
  // Without a version the page is about the newest one, and only while that one is still open.
  async function stepsDone(id, version) {
    const read = (path) => deps.request(`${path}?${deps.query()}`);
    const v = await read(`/v1/skill_versions/${encodeURIComponent(version || (await read(`/v1/skills/${encodeURIComponent(id)}`)).version_history.at(-1))}`);
    if (!["candidate", "approved"].includes(v.status) && !(version && v.base_version)) return [];
    const approved = ["approved", "active", "superseded"].includes(v.status);
    // Only a version with a comparison plan is ever compared, and it is not approved before it passed.
    const compared = v.comparison_plan && (approved || (await deps.request("/v1/evaluations/summary", { method: "POST",
      body: JSON.stringify({ scope: deps.state.scope, target: { collection: "skill_versions", id: v.id, revision: v.revision } }) })).eligible_validation_ids?.length);
    return [true, !!compared, approved];
  }
  function improveMain(sk, page, box) {
    const { step, version } = page, open = (i) => openSkillPage({ ...page, step: i });
    const wrap = deps.el("div", "v4s-improve");
    const steps = deps.el("ol", "v4s-steps");
    IMPROVE_STEPS.forEach(([label], i) => {
      const li = deps.el("li", i === step ? "current" : "");
      const b = deps.el("button", "", ""); b.type = "button";
      b.append(deps.el("i", "", String(i + 1)), deps.el("span", "", label));
      if (i === step) b.setAttribute("aria-current", "step");
      b.addEventListener("click", () => { if (i !== step) open(i); });
      li.append(b);
      steps.append(li);
    });
    // ✓ only on a step that is really done, once that is known; the step on screen keeps its number.
    void stepsDone(sk.id, version).then((done) => steps.querySelectorAll("li").forEach((li, i) => {
      if (done[i] && i !== step) { li.classList.add("done"); li.querySelector("i").textContent = "✓"; }
    }), () => {});
    const [, title, lead] = IMPROVE_STEPS[step];
    const card = deps.el("section", "v4s-card");
    card.append(deps.el("h3", "", title), ...(step === 2 ? [] : [deps.el("p", "v4s-card-lead", lead)])); // 검토·승인 has no lead (Figma 198:4070)
    const [, sideTitle, sideLead] = IMPROVE_SIDE[step];
    box.replaceChildren(deps.el("h2", "", sideTitle), deps.el("p", "v4s-lead", sideLead));
    const side = { box, version, extra: deps.el("div", "v4s-improve-extra"), go: open, section: skSection, facts: skFacts, table: improveTable };
    const part = step === 0 ? deps.skillGenerate(sk, side) : deps.skillReview(sk, ["compare", "review", "trial"][step - 1], side);
    part.open = true;
    card.append(part);
    wrap.append(steps, card, side.extra); // the step tabs move between steps (Figma 198:4328 has no 이전/다음 buttons)
    return wrap;
  }

  // The step cards' read-only grid (실행 기록 · 평가 결과 · 시험 기록): rows are [cells, onPick?, on?]; a cell is text, [text, cls] or a node.
  // A row with onPick is a button; the picked one gets a light background, not an accent bar.
  function improveTable(head, rows) {
    const t = deps.el("div", "v4s-table"), top = deps.el("div", "v4s-tr head");
    head.forEach((h) => top.append(deps.el("span", "", h)));
    t.append(top);
    for (const [cells, onPick, on] of rows) {
      const row = deps.el(onPick ? "button" : "div", `v4s-tr${on ? " on" : ""}`);
      if (onPick) { row.type = "button"; row.setAttribute("aria-pressed", on ? "true" : "false"); row.addEventListener("click", onPick); }
      cells.forEach((c) => { const [text, cls] = Array.isArray(c) ? c : [c, ""]; row.append(text?.nodeType ? text : deps.el("span", cls, text)); });
      t.append(row);
    }
    return t;
  }

  // Shown until the step's module paints its live status (Figma 198:4328 · 198:4242 · 198:4070 · 198:4156).
  const IMPROVE_SIDE = [
    ["개선 목표", "이만큼 좋아지면 통과예요", "통과 기준은 평가 서버의 기본값으로 채워요. 바꾸려면 고급 설정을 여세요."],
    ["지금 상태", "평가 서버에서 비교해요", "앱의 API 연결과 같은 평가 서버에서, 등록된 고정 과제와 실행 조건만 써요. 실행만으로 승인·적용되지는 않아요."],
    ["결정", "후보 버전을 승인할까요?", "바뀐 내용과 자동 검사 결과를 보고 결정해요."],
    ["시험 상태", "정한 기간만 시험해요", "기본 버전은 그대로 두고, 고른 프로그램에서만 승인된 후보를 써요. 끝나는 시각이 지나면 기본 버전으로 돌아가요."]];

  function skillPageDetail() {
    const p = deps.state.skillPage;
    const body = deps.detailShell(p.kind === "install" ? "설치" : p.kind === "better" ? "개선하기" : IMPROVE_SIDE[p.step][0]);
    body.parentNode?.querySelector(".detail-close")?.remove(); // part of the page, not a drawer: ← 스킬 leaves it
    body.append(skillPageCache?.side || "");
  }

  const firstSentence = (t) => (t || "").split(/(?<=[.다요])\s/)[0];
  // One line for the list and the detail head, without a bracket of quoted phrases.
  const shortLine = (sk) => firstSentence((sk.description || "").replace(/\s*\(["“][^)]*\)/g, ""));

  function renderChangeBar() {
    const bar = deps.$("#change-bar");
    const changes = [...deps.state.pending.entries()];
    bar.hidden = deps.state.view !== "skills" || !changes.length;
    if (bar.hidden) return;
    const [[k, want]] = changes;
    const [id, agent] = k.split("|");
    const sk = deps.catalogQuery.record(`skill:${id}`) || deps.state.data.skills.find((x) => x.id === id);
    deps.$("#change-count").textContent = `바뀐 칸 ${changes.length}개`;
    const what = `${sk?.name || id} → ${deps.agentName(agent)}${want === "allow" ? "에 추가" : "에서 빼기"}`;
    deps.$("#change-text").textContent = changes.length > 1 ? `${what} 외 ${changes.length - 1}개` : what;
  }

  // One availability call per skill: the owner's labels are replaced as a whole, so
  // read the current ones first and change only the staged agents.
  // only: the one skill to apply (its detail); without it, all of them (the change bar). One run at a time: a second click
  // would send a revision that the first one is about to change.
  let applying = false;
  async function applyChanges(only = "") {
    if (applying) return;
    applying = true;
    const generation = deps.generation;
    const scope = deps.state.scope;
    const current = () => generation === deps.generation && scope === deps.state.scope;
    const bySkill = new Map();
    for (const [k, want] of deps.state.pending) {
      const [id, agent] = k.split("|");
      if (only && id !== only) continue;
      if (!bySkill.has(id)) bySkill.set(id, []);
      bySkill.get(id).push([agent, want]);
    }
    const btn = deps.$("#change-apply");
    btn.disabled = true;
    let done = 0;
    try {
      for (const [id, changes] of bySkill) {
        const path = `/v1/skills/${encodeURIComponent(id)}`;
        const sk = await deps.request(`${path}?${deps.query()}`);
        if (!current()) return;
        const compat = { ...sk.skill_compatibility };
        for (const [agent, want] of changes) compat[agent] = want === "allow" ? "supported" : "unsupported";
        await deps.request(`${path}/availability`, { method: "POST", body: JSON.stringify({ scope, expected_revision: sk.revision, status: sk.status, compatibility: compat }) });
        if (!current()) return;
        changes.forEach(([agent, want]) => {
          const key = `${id}|${agent}`;
          if (deps.state.pending.get(key) === want) deps.state.pending.delete(key);
        });
        done++;
      }
      deps.notice(`스킬 ${done}개에 적용했어요. 에이전트가 바로 받아요.`);
    } catch (e) {
      if (current()) deps.notice(`적용하지 못했어요 (${globalThis.ArkismFailure.words(e)}). 남은 칸은 그대로 둘게요.`);
    } finally {
      btn.disabled = applying = false;
      if (current()) {
        const skills = await deps.collectionPaging.read("skills", true).catch(() => deps.state.data.skills);
        if (current()) {
          deps.state.data.skills = skills;
          await deps.catalogQuery.refreshVisible();
          deps.render(false);
          deps.renderDetail();
        }
      }
    }
  }

  function dropChanges(only = "") {
    for (const k of [...deps.state.pending.keys()]) if (!only || k.split("|")[0] === only) deps.state.pending.delete(k);
    deps.render(false);
    deps.renderDetail();
  }

  deps.$("#change-apply").addEventListener("click", () => applyChanges());

  deps.$("#change-revert").addEventListener("click", () => dropChanges());

  return {
    get draftsTodo() { return draftsTodo; },
    get findingText() { return findingText; },
    get loadDrafts() { return loadDrafts; },
    get openDraft() { return openDraft; },
    get allowed() { return allowed; },
    get compatOf() { return compatOf; },
    get openSkillPage() { return openSkillPage; },
    get renderChangeBar() { return renderChangeBar; },
    get restoreSkills() { return restoreSkills; },
    get renderSkills() { return renderSkills; },
    get skillChecks() { return skillChecks; },
    get skillDetailV4() { return skillDetailV4; },
    get skillPageDetail() { return skillPageDetail; },
    get filterChip() { return filterChip; },
    get filterMenu() { return filterMenu; },
    get keepFocus() { return keepFocus; },
    get stage() { return stage; }
  };
}
