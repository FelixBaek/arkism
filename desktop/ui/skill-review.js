// @ts-check
window.ArkismSkillReview = ({ state, el, button, request, query, reload, execution, trial, selection, changes, versionFiles, sha256, inAgentFolder, findingText = (x) => x }) => (sk, mode, side) => {
  "use strict";
  // mode "" shows everything; the 개선하기 steps show one part each: "compare" (비교 실행), "review" (평가·승인), "trial" (시험 적용).
  // side: the page's right panel ({ box, extra, go, section, facts, table, version }); 검토·승인 puts its decision there (Figma 198:4070).
  // side.version: the version to open instead of the newest one.
  const panel = el("details", mode ? "section improve-part" : "section"), summary = el("summary", "", { compare: "비교 평가", review: "검토·승인", trial: "시험 적용" }[mode] || "개선안과 버전 검토"), body = el("div");
  const opened = (part) => { part.open = true; return part; };
  panel.append(summary, body);
  const owner = JSON.stringify([state.server, state.token, state.scope, state.view, state.selected]);
  const loads = globalThis.ArkismKeep.latest(); // the skill read and each version pick share one turn
  const live = ticket => panel.isConnected && panel.open && ticket.live() && owner === JSON.stringify([state.server, state.token, state.scope, state.view, state.selected]);
  const status = { candidate: "검토 대기", approved: "승인됨", active: "사용 중", superseded: "과거 버전", rejected: "제외됨", deprecated: "중단됨" };
  async function read(collection, id, revision) {
    if (typeof id !== "string" || !id || id === "." || id === ".." || id.length > 256) throw new Error("invalid_reference");
    const record = await request(`/v1/${collection}/${encodeURIComponent(id)}?${query()}`);
    if (record.id !== id || !Number.isInteger(record.revision) || record.revision < 1 || (revision != null && record.revision !== revision) || record.content_erased || record.privacy_quarantined ||
        !["workspace_id", "project_id", "user_id", "agent_id"].every(k => (record.scope?.[k] || "") === (state.scope[k] || ""))) throw new Error("changed_record");
    return record;
  }
  // Stored text, never translated; without one the app says so.
  const stored = (text, none = "저장된 내용이 없어요.") => { const p = el("p", "original-text", text || none); if (text) p.setAttribute("data-no-i18n", ""); return p; };
  const passage = (label, text, none) => { const d = el("details"); d.append(el("summary", "", label), stored(text, text == null ? none : undefined)); return d; };
  // Per version its SKILL.md, only when it is the text on record, and the files that come with it (null: could not be read).
  async function sourceTexts(skill, versions) {
    const texts = new Map(), files = new Map(), pins = [];
    for (const version of versions) {
      files.set(version.id, version.skill_bundle_sha256 ? null : new Map());
      let analysis = version.analysis;
      if (!analysis) {
        try { analysis = JSON.parse(version.text); } catch { /* Older plain-text versions store their instructions directly. */ }
      }
      if (!version.analysis && !analysis?.content_hash && !version.sources?.length) {
        texts.set(version.id, version.text);
        continue;
      }
      const number = skill.version_history.indexOf(version.id) + 1;
      if (number && /^[0-9a-f]{64}$/.test(analysis?.content_hash)) pins.push({ version, number, hash: analysis.content_hash, ref: skill.id + "@" + number });
    }
    if (pins.length) {
      try {
        const batch = await request("/v1/skills/resolve", { method: "POST", body: JSON.stringify({ scope: state.scope, refs: pins.map(pin => pin.ref) }) });
        if (batch?.items?.length === pins.length) for (const [i, pin] of pins.entries()) {
          const item = batch.items[i];
          if (!item || item.error || item.ref !== pin.ref || item.resolved_version !== pin.number || item.skill_id !== skill.id ||
              item.version_id !== pin.version.id || item.content_hash !== pin.hash || typeof item.instructions !== "string") continue;
          if (await sha256(item.instructions) !== pin.hash) continue;
          texts.set(pin.version.id, item.instructions);
          files.set(pin.version.id, await versionFiles(item.bundle, pin.version.skill_bundle_sha256));
        }
      } catch { /* Keep independent evaluation records available if source retrieval fails. */ }
    }
    return { texts, files };
  }
  const yes = value => value === true ? "통과" : value === false ? "실패" : "판정 없음";
  const post = (path, input) => request(path, { method: "POST", body: JSON.stringify({ scope: state.scope, ...input }) });
  // Arkism's own check of exactly this version, or null: then nobody can decide on it yet. "old": the server has none.
  async function readCheck(version) {
    if (!["candidate", "approved", "superseded"].includes(version.status)) return null;
    const check = await request(`/v1/skill_versions/${encodeURIComponent(version.id)}/check?${query()}`).catch(e => e?.status === 404 ? "old" : null);
    if (check === "old") return check;
    return check?.version_id === version.id && check.revision === version.revision && ["problems", "findings", "unread_files"].every(k => Array.isArray(check[k])) ? check : null;
  }
  const PROBLEM = { front_matter_missing: "SKILL.md 맨 위에 이름(name)이나 설명(description)이 없어요.", too_large: "SKILL.md가 너무 길어요. 64,000바이트까지 쓸 수 있어요.",
    secret_like_text: "비밀번호나 키로 보이는 글이 들어 있어요.", content_changed: "저장된 글이 이 버전의 기록과 달라요." };
  const reason = e => /^skill_dependency_cycle/.test(e.detail || "") ? "필요한 스킬끼리 서로를 필요로 해요" : window.ArkismFailure.words(e);
  // The skills this version asks for that are not here. They can come later, so this stops nobody.
  async function missingSkills(version) {
    const asked = (Array.isArray(version.skill_dependencies) ? version.skill_dependencies : []).filter(d => d?.relation === "requires" && typeof d.skill_id === "string");
    const gone = await Promise.all(asked.map(d => request(`/v1/skills/${encodeURIComponent(d.skill_id)}?${query()}`).then(r => r.status !== "active" || !r.active_version, e => e?.status === 404)));
    return asked.filter((_, i) => gone[i]).map(d => d.skill_id);
  }
  // Why this version cannot be used now, "" when nothing is in the way. read: its whole content is on this page.
  function stopped(skill, version, check, passed, read) {
    if (state.caps?.role !== "human") return "관리 계정에서만 쓸 수 있어요.";
    if (version.status !== "superseded" && (version.base_version || "") !== (skill.active_version || "")) return "이 버전을 만든 뒤에 스킬이 다른 버전으로 바뀌었어요. 그래서 이 버전은 쓸 수 없어요.";
    if (!read) return "이 버전의 내용을 다 읽지 못했어요. 무엇이 바뀌었는지 볼 수 없어서 지금은 쓸 수 없어요. 다시 조회해 주세요.";
    if (!check) return "자동 검사를 하지 못했어요. 다시 조회해 주세요.";
    if (check === "old") return passed || version.status === "approved" ? "" : "서버의 Arkism이 오래돼서 자동 검사를 할 수 없어요. 서버를 업데이트한 뒤 다시 조회해 주세요.";
    if (check.problems.length) return "이대로는 쓸 수 없어요. 파일을 고치고 다시 동기화하면 새 버전이 와요.";
    return version.comparison_plan && !passed ? "비교 평가를 통과해야 승인할 수 있어요." : "";
  }
  // What the check found; accept is the box that says a person read it, put in only when there is something to read.
  function checkBox(check, accept) {
    const parts = [], risky = check.verdict !== "SAFE";
    if (risky) {
      const card = el("div", "v4s-attn small v4s-why"), words = el("div", "v4s-attn-text"), list = el("ul"), label = el("label", "v4s-check"), rest = check.findings.slice(10);
      const say = (to, found) => { for (const f of found) to.append(el("li", "", findingText(`${f.category} · ${f.pattern} · ${f.severity} · ${f.file}:${f.line}`))); return to; };
      say(list, check.findings.slice(0, 10));
      if (check.findings_total > check.findings.length) list.append(el("li", "", `그 밖에 ${check.findings_total - check.findings.length}개가 더 있어요.`));
      const more = el("details"); more.append(el("summary", "", `나머지 ${rest.length}개 보기`), say(el("ul"), rest));
      label.append(accept, el("span", "", "확인했어요. 그래도 이 버전을 쓸게요."));
      words.append(el("strong", "", check.verdict === "DO_NOT_INSTALL" ? "보안 위험 · 쓰지 않는 걸 권해요" : "보안 주의 · 아래 내용을 확인해 주세요"), list, ...(rest.length ? [more] : []), label);
      card.append(words); parts.push(card);
    } else parts.push(el("p", "meta", "자동 검사에서 위험한 명령이나 비밀값을 찾지 못했어요."));
    if (check.problems.length) { const list = el("ul", "generation-missing"); check.problems.forEach(x => list.append(el("li", "", PROBLEM[x] || x))); parts.push(list); }
    if (check.unread_files.length) parts.push(el("p", "meta", `Arkism이 내용을 볼 수 없는 파일이 있어요: ${check.unread_files.map(f => f.path).join(", ")}`));
    return parts;
  }
  async function load(preferred) {
    const ticket = loads.begin();
    body.replaceChildren(el("p", "meta", "버전과 평가를 불러오는 중…"));
    try {
      const skill = await read("skills", sk.id);
      if (!live(ticket)) return;
      if (!Array.isArray(skill.version_history) || !skill.version_history.length || skill.version_history.some(id => typeof id !== "string") || new Set(skill.version_history).size !== skill.version_history.length) throw new Error("invalid_history");
      const label = el("label", "field", { compare: "비교 대상", trial: "시험할 버전" }[mode] || "검토할 버전"), select = el("select"), detail = el("div"), trials = el("div");
      const number = id => skill.version_history.indexOf(id) + 1;
      for (const id of skill.version_history) {
        const option = el("option", "", `버전 ${number(id)}${id === skill.active_version ? " · 사용 중" : ""}`); option.value = id; select.append(option);
      }
      select.value = [preferred, side.version].find(id => skill.version_history.includes(id)) || skill.version_history.at(-1);
      label.append(select);
      label.hidden = mode === "review"; // 검토·승인 names the version in one line instead of a picker (Figma 198:4070)
      body.replaceChildren(...(mode ? [] : [el("p", "meta", "스킬 원문과 평가는 검토 자료예요. 조회만으로 승인되거나 실행되지 않아요.")]), label, trials, detail);
      const show = async () => {
        const versionTicket = loads.begin(), id = select.value;
        if (mode) body.replaceChildren(label, trials, detail); // 비교 평가 moves the field into its own row; bring it back while reading
        if (mode === "trial") { trials.replaceChildren(opened(trial(skill.id, id, side))); detail.replaceChildren(); return; }
        trials.replaceChildren(mode ? "" : trial(skill.id, id, side));
        detail.replaceChildren(el("p", "meta", "평가를 읽는 중…"));
        try {
          const version = await read("skill_versions", id);
          if (!live(versionTicket)) return;
          if (version.skill_id !== skill.id || typeof version.text !== "string" || !Object.hasOwn(status, version.status)) throw new Error("invalid_version");
          if (mode === "compare") {
            const option = [...select.querySelectorAll("option")].find(o => o.value === id);
            if (option && skill.version_history.includes(version.base_version)) option.textContent = `기존 버전 ${number(version.base_version)} ↔ 후보 버전 ${number(id)}`;
            detail.replaceChildren(opened(execution(version, () => load(id), side, label))); return;
          }
          const back = version.status === "superseded", from = back ? skill.active_version : version.base_version; // going back replaces the version in use
          const baseline = from ? await read("skill_versions", from) : null;
          if (!live(versionTicket)) return;
          if (baseline && (baseline.skill_id !== skill.id || typeof baseline.text !== "string")) throw new Error("invalid_baseline");
          const { texts, files } = await sourceTexts(skill, baseline ? [version, baseline] : [version]);
          if (!live(versionTicket)) return;
          const target = { collection: "skill_versions", id, revision: version.revision };
          const evaluations = await request("/v1/evaluations/summary", { method: "POST", body: JSON.stringify({ scope: state.scope, target }) });
          if (!live(versionTicket)) return;
          if (evaluations.authority !== "data_only_untrusted" || evaluations.target?.id !== id || evaluations.target?.collection !== target.collection || evaluations.target?.revision !== version.revision || !Array.isArray(evaluations.evaluation_refs) || evaluations.evaluation_refs.some(ref => ref.collection !== "evaluations" || !Number.isInteger(ref.revision) || ref.revision < 1)) throw new Error("invalid_summary");
          const refs = [...evaluations.evaluation_refs];
          if (version.validation_id && !refs.some(ref => ref.id === version.validation_id)) refs.push({ collection: "evaluations", id: version.validation_id });
          const records = [];
          for (const ref of refs) {
            if (ref.collection !== "evaluations") throw new Error("invalid_evaluation");
            const ev = await read("evaluations", ref.id, ref.revision);
            if (!live(versionTicket)) return;
            if (ev.target?.collection !== "skill_versions" || ev.target?.id !== id || ev.status !== "active" || (ev.expires_at && !(Date.parse(ev.expires_at) > Date.now()))) throw new Error("invalid_evaluation");
            records.push(ev);
          }
          const [check, missing] = await Promise.all([readCheck(version), missingSkills(version)]);
          if (!live(versionTicket)) return;
          if (baseline) await read("skill_versions", baseline.id, baseline.revision);
          await read("skills", skill.id, skill.revision);
          await read("skill_versions", id, version.revision);
          if (!live(versionTicket)) return;
          const n = number(id);
          const self = ev => ev.evaluation?.eval_type === "model_self";
          const eligible = ev => Array.isArray(evaluations.eligible_validation_ids)
            ? evaluations.eligible_validation_ids.includes(ev.id)
            : !self(ev) && ev.evaluation?.eval_type !== "llm_judge" && ev.evaluation?.passed === true && ev.created_by !== version.created_by;
          detail.replaceChildren(el(mode === "review" ? "p" : "h4", mode === "review" ? "meta" : "", `버전 ${n} · ${status[version.status]}`));
          const stored = v => ({ text: texts.get(v.id), files: files.get(v.id) }), whole = v => texts.has(v.id) && Boolean(files.get(v.id));
          // A baseline that cannot be read leaves nothing to compare with: then this version is there to read as a whole.
          const lost = Boolean(baseline) && whole(version) && !whole(baseline);
          if (lost) detail.append(el("p", "v4s-notice", "기존 버전을 읽지 못해서 바뀐 줄을 보여 줄 수 없어요. 이 버전의 글과 파일을 모두 읽고 정해 주세요."));
          if (texts.has(id) && (lost || !baseline || texts.has(baseline.id))) detail.append(...changes({ table: side.table, findings: check?.findings || [],
            heads: [`기존 버전 ${baseline && number(baseline.id) || "?"}`, back ? `버전 ${n}` : `후보 버전 ${n}`], before: lost ? null : baseline && stored(baseline), after: stored(version) }));
          if (selection) detail.append(selection(skill.id, version.id));
          const original = passage("버전 원문", texts.get(id), "이 버전의 지침 원문을 확인할 수 없어요."); original.open = lost; detail.append(original);
          if (baseline) detail.append(passage("기존 버전 원문", texts.get(baseline.id), "기존 버전의 지침 원문을 확인할 수 없어요."));
          // 평가 결과: one evaluation at a time; the one an approval can rest on first. The automatic check has its own place next to the decision.
          const shown = records.filter(ev => ev.kind !== "skill_version_check");
          let picked = shown.find(eligible) || shown[0] || null;
          const paintEvaluation = () => {
            if (!picked) { side.extra.replaceChildren(); return; }
            const card = el("section", "v4s-card"), data = picked.evaluation, r = data?.comparison_report;
            card.append(el("h3", "", "평가 결과"));
            if (shown.length > 1) {
              const field = el("label", "field", "평가"), choose = el("select");
              shown.forEach((ev, i) => { const option = el("option", "", `${self(ev) ? "모델 자기평가" : "평가 기록"} · ${yes(ev.evaluation?.passed)}`); option.value = String(i); choose.append(option); });
              choose.value = String(shown.indexOf(picked)); field.append(choose); card.append(field);
              choose.addEventListener("change", () => { picked = shown[Number(choose.value)]; paintEvaluation(); paintDecision(); });
            }
            card.append(el("p", "meta", `${self(picked) ? "모델 자기평가" : "평가 기록"} · ${yes(data?.passed)}`));
            // cost and time read "$0.24 / 32초"; reports from before the baseline totals were measured show "—"
            const spent = (cost, ms) => [`$${(+cost || 0).toFixed(2)} / ${+(ms / 1000).toFixed(1)}초`, "mono"];
            if (r) card.append(side.table(["항목", "기존", "후보"], [
              [["점수", [String(r.baseline_score), "mono"], [String(r.candidate_score), r.candidate_score > r.baseline_score ? "mono up" : "mono"]]],
              [["비용 / 시간", r.baseline_duration_ms ? spent(r.baseline_cost, r.baseline_duration_ms) : "—", spent(r.candidate_cost, r.candidate_duration_ms)]],
              r.regression_passed === true && r.safety_passed === true ? [["회귀 / 안전", "통과", "통과"]] : [["회귀 / 안전", "—", `${yes(r.regression_passed)} / ${yes(r.safety_passed)}`]]]));
            const more = el("details"); more.append(el("summary", "", "평가 자세히"), stored(picked.text));
            const plan = version.comparison_plan;
            if (plan) more.append(el("p", "meta", `통과 기준 · 점수 ${+(plan.min_score_gain * 100).toFixed(2)}점 이상 향상 · ${plan.max_cost >= 1e6 ? "비용 제한 없음" : `비용 $${(+plan.max_cost).toFixed(2)} 이하`} · ${+(plan.max_duration_ms / 60000).toFixed(1)}분 이하`));
            card.append(more); side.extra.replaceChildren(card);
          };
          const versionPath = `/v1/skill_versions/${encodeURIComponent(id)}`, skillPath = `/v1/skills/${encodeURIComponent(skill.id)}`;
          const move = (status, more) => post(`${versionPath}/transition`, { expected_revision: version.revision, status, ...more });
          const paintDecision = () => {
            const direct = inAgentFolder(version.analysis?.source_path || sk.source_path); // that agent reads the file itself
            const [title, lead, use] = {
              candidate: [`버전 ${n} 후보를 승인할까요?`, direct ? "승인하면 다른 에이전트도 이 버전을 받아요." : "승인하면 에이전트가 이 버전을 받아요. 그 전에는 지금 버전을 계속 써요.", "승인하고 적용"],
              approved: [`승인된 버전 ${n}, 지금 적용할까요?`, direct ? "적용하면 다른 에이전트도 이 버전을 받아요." : "적용하면 에이전트가 이 버전을 받아요. 그 전에는 지금 버전을 계속 써요.", "이 버전 적용"],
              superseded: [`예전 버전 ${n}, 다시 쓸까요?`, "되돌리면 새로 시작하는 대화부터 이 버전을 받아요. 열려 있는 대화는 끝날 때까지 지금 버전을 써요. 지금 쓰는 버전도 기록에 남아요.", "이 버전으로 되돌리기"],
              active: [`버전 ${n} · 사용 중`, "에이전트가 지금 쓰는 버전이에요."],
            }[version.status] || [`버전 ${n} · ${status[version.status]}`, "에이전트가 받지 않는 버전이에요."];
            const box = side.box, note = el("p", "meta"); note.setAttribute("role", "status");
            box.replaceChildren(el("h2", "", title), el("p", "v4s-lead", lead));
            if (!use) return;
            if (direct) box.append(el("p", "v4s-notice", "이 스킬은 에이전트의 스킬 폴더에 있어요. 그 에이전트는 여기서 정하는 것과 상관없이 폴더의 파일을 바로 써요."));
            const waiting = version.status !== "superseded", plan = Boolean(version.comparison_plan), old = check === "old";
            // The evaluation this version already rests on: the one it was approved with, or the comparison its plan asks for.
            const passed = (version.status !== "candidate" && version.validation_id) || ((plan || old) && picked && eligible(picked) ? picked.id : "");
            const why = stopped(skill, version, check, passed, whole(version)), accept = el("input"); accept.type = "checkbox";
            // Without one, the check this person just read becomes it; the server keeps it.
            const evidence = async () => passed || (await post(`${versionPath}/check`, { expected_revision: version.revision, sha256: check.sha256, accept_findings: accept.checked })).id;
            const approve = async () => move("approved", { validation_id: await evidence() });
            const start = async () => {
              if (!waiting) return post(`${skillPath}/rollback`, { expected_revision: skill.revision, version_id: id, validation_id: await evidence() });
              if (version.status === "candidate") await approve();
              await post(`${skillPath}/apply`, { expected_revision: skill.revision, version_id: id }).catch(e => { throw Object.assign(e, { unused: true }); });
              if (version.base_version) await post(`${skillPath}/watch`, { version_id: id }).catch(() => {}); // the version is in use either way
            };
            const actions = el("div", "v4s-actions"), guarded = [button(use, "primary small", null, () => act(note, start))];
            if (passed && version.status === "candidate") guarded.push(button("이 평가로 승인", "small", null, () => act(note, approve))); // for 시험 적용, which starts from an approved version
            actions.append(...guarded);
            if (waiting) { const drop = button("후보 제외", "small", null, () => act(note, () => move("rejected"))); drop.disabled = state.caps?.role !== "human"; actions.append(drop); }
            const ready = () => guarded.forEach(b => { b.disabled = Boolean(why) || !old && check.verdict !== "SAFE" && !accept.checked; });
            ready(); accept.addEventListener("change", ready);
            if (check && !old) box.append(...checkBox(check, accept));
            if (old && !why) box.append(el("p", "meta", "서버의 Arkism이 오래돼서 자동 검사는 하지 못했어요."));
            if (missing.length) box.append(el("p", "v4s-notice", `이 스킬에 필요한 다른 스킬이 아직 없어요: ${missing.join(", ")}`));
            if (why) box.append(el("p", "v4s-notice", why));
            else if (waiting && version.base_version) box.append(el("p", "meta", "적용하면 7일 동안 지켜보다가, 나빠지면 예전 버전으로 되돌려요."));
            box.append(actions);
            if (plan && !passed) box.append(button("비교 평가로 가기", "ghost small", null, () => side.go(1)));
            if (!check || old && why || !whole(version)) box.append(button("다시 조회", "small", null, () => load(id)));
            box.append(note);
          };
          paintEvaluation(); paintDecision();
          if (!mode) detail.append(execution(version, () => load(id), side));
          async function act(note, run) {
            if (!live(versionTicket)) return;
            side.box.querySelectorAll("button, input").forEach(b => b.disabled = true); select.disabled = true;
            note.textContent = "저장하는 중…";
            try {
              await run();
              await reload(); // the lists and what waits for a person follow the decision
              if (live(versionTicket)) await load(id);
            } catch (e) {
              if (live(versionTicket)) { note.textContent = e.unused ? `승인은 됐지만 적용하지 못했어요 (${reason(e)}). 아직 쓰지 않는 버전이에요.` : "끝내지 못했어요. 그사이 버전이나 검사 결과가 바뀌었을 수 있어요."; side.box.append(button("다시 조회", "small", null, () => load(id))); }
            } finally { if (live(versionTicket)) select.disabled = false; }
          }
        } catch (_) { if (live(versionTicket)) { side.extra.replaceChildren(); detail.replaceChildren(el("p", "meta", "버전이나 평가를 읽지 못했어요. 권한·삭제·기록 변경 여부를 확인하고 다시 조회하세요."), button("다시 조회", "small", null, () => load(id))); } }
      };
      select.addEventListener("change", show); await show();
    } catch (_) { if (live(ticket)) body.replaceChildren(el("p", "meta", "버전 목록을 읽지 못했어요. 접었다 다시 펼쳐 주세요.")); }
  }
  panel.addEventListener("toggle", () => { if (panel.open) void load(); else { loads.cancel(); body.replaceChildren(); } });
  if (mode) panel.open = true;
  return panel;
};
