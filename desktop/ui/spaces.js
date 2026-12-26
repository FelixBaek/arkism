// @ts-check
// 설정 › 더 보기 › 기억 설정, below the space's own settings: moving a space (bundle export/import, also as a template), its name
// and aliases, its project id (rename, preview first), cloning it, and every space of the workspace (GET /v1/spaces),
// searchable, where a person opens another one or deletes one or several (POST /v1/spaces/delete, after typing a confirm). Over /v1/spaces/{workspace}/{project}/…:
// export · import · clone answer with a job read until done; aliases and the name are a person's own config writes.
// Nothing imported or cloned is saved directly: memories land as candidates, a template's rules and outlines as proposals.
// A finished export says what its file holds and what it does not (exportLines): people delete a space on the strength of it.
(function (root) {
  "use strict";
  // ------------------------------------------------------------ pure helpers (node tests require them)
  const ALIAS = /^[a-z0-9][a-z0-9_.-]{0,62}$/;
  // what a person may pick to clone (spaces.go spaceParts); config and data are the server's default
  const PARTS = [["config", "설정"], ["data", "기억"], ["history", "이력"]], MORE_PARTS = [["observations", "정리된 관찰"], ["knowledge", "자료"], ["attachments", "첨부 파일"]];
  // what an imported document does when the space already has one of that name (space_documents.go docConflict*)
  const DOC_CONFLICT = [["replace", "새 내용으로 바꾸기"], ["skip", "건너뛰기"], ["new_id", "둘 다 두기"]];
  const SECTION = { config: "설정", directives: "규칙", mental_models: "주제 요약", memories: "기억", observations: "정리된 관찰" };
  // The settings of a file by the heading they stand under in 설정 › 더 보기 › 기억 설정, in that order; a key without one is 그 밖의 설정.
  /** @type {[string, RegExp][]} */
  const AREAS = [["이름과 별칭", /^(display_name|aliases)$/], ["기억 뽑기", /^(extract|capture_|default_timezone$|memory_language$|work_state_|store_document_)/], ["막을 내용", /^defense_rules$/],
    ["에이전트가 쓸 도구", /^mcp_tools$/], ["활동 기록", /^audit$/], ["이름 정리", /^(entity|entities)_/], ["질문에 답하는 방식", /^(reflect_|recall_budget$)/],
    ["기억 찾기", /^(lanes|rerank|recall_)/], ["자동 정리 제안", /^(auto_derive|consolidation|decision_models|mental_model)/], ["그 밖의 설정", /./]];
  const settingAreas = (keys) => { const has = new Set(keys.map((k) => AREAS.findIndex(([, re]) => re.test(k)))); return AREAS.filter((_, i) => has.has(i)).map(([name]) => name); };
  // The first alias is the one shown first (대표). The server moves an alias that is added again to the end, so
  // making one the first adds the ones in front of it again. Never out and back in: an old one may be refused by now.
  function primaryMoves(aliases, pick) {
    const at = aliases.indexOf(pick);
    return at > 0 ? aliases.slice(0, at) : [];
  }
  // What a bundle file holds, read before it is sent: its manifest line (format checked against the server's
  // template schema), each section's count, the settings keys and the names of rules and outlines.
  function bundlePreview(text, schema) {
    const lines = String(text || "").split("\n").filter((l) => l.trim());
    let manifest;
    try { manifest = JSON.parse(lines[0] || "")?.manifest; } catch (_) { manifest = null; }
    if (!manifest || typeof manifest !== "object") return { error: "not_bundle" };
    if (schema?.["x-format"] && manifest.format !== schema["x-format"]) return { error: "not_bundle" };
    if (schema?.["x-format-version"] && manifest.format_version > schema["x-format-version"]) return { error: "newer" };
    const out = { template: !!manifest.template, sections: (manifest.sections || []).filter((s) => s && typeof s.name === "string").map((s) => ({ name: s.name, count: Number(s.count) || 0 })), settings: [], names: [] };
    for (const l of lines.slice(1)) {
      let v; try { v = JSON.parse(l); } catch (_) { continue; }
      if (v?.config && typeof v.config === "object") out.settings = Object.keys(v.config).filter((k) => { const x = v.config[k]; return x !== "" && x !== null && !(Array.isArray(x) && !x.length); });
      const r = v?.record;
      const name = r?.directive?.title || r?.mental_model?.title;
      if (typeof name === "string" && out.names.length < 20) out.names.push(name);
    }
    return out;
  }
  // the list filter: project id, shown name or an alias contains the words typed (any case)
  function matchSpace(s, q) {
    const words = String(q || "").toLowerCase().split(/\s+/).filter(Boolean);
    const hay = [s.project_id, s.config?.display_name, ...(s.config?.aliases || []).map((a) => `@${a}`)].join(" ").toLowerCase();
    return words.every((w) => hay.includes(w));
  }
  // What stayed out of a file, a copy or an import, in the person's words (reasons: space_stream.go, space_files.go). A refused or
  // approved candidate and a deleted rule are no loss worth a line; an approved one is counted as the memory it became.
  const QUIET = new Set(["inactive", "erased", "label"]);
  const LEFT = { privacy_excluded: "private", private: "private", other_user: "other", too_large: "big", too_many: "big", personal_history: "history", history_archive_only: "history", secret_detected: "unsafe", defense_blocked: "unsafe" };
  const LEFT_LINE = { private: (n) => `비공개로 표시한 것 ${n}개`, other: (n) => `다른 사람의 것 ${n}개`, old: (n) => `만료되거나 바뀐 기억 ${n}개`, big: (n) => `너무 큰 것 ${n}개`,
    unsafe: (n) => `안전 검사에 걸린 것 ${n}개`, rest: (n) => `그 밖의 것 ${n}개`, history: () => "사람마다의 활동 기록" };
  function leftOut(skipped, report) {
    const n = {}, why = report?.rejected_reasons || [{ reason: "secret_detected", count: report?.rejected }]; // a server before the reasons sends only the number
    for (const { section, reason, count } of [...(skipped || []), ...why]) {
      const kind = section === "memories" && QUIET.has(reason) ? "old" : QUIET.has(reason) ? "" : LEFT[reason] || "rest";
      if (kind) n[kind] = (n[kind] || 0) + (Number(count) || 0);
    }
    return Object.keys(LEFT_LINE).filter((k) => n[k]).map((k) => LEFT_LINE[k](n[k]));
  }
  // What an export's file holds and what it does not, from its manifest, so nobody deletes a space on the strength of a file that lacks
  // part of it. A server before format version 3 (no covers) writes only what everyone in the project shares.
  function exportLines(m) {
    if (!m?.covers) return ["이 서버는 모두가 함께 쓰는 기억만 내보내요. 내 기억은 이 파일에 없어요. 서버를 먼저 업데이트해 주세요."];
    const count = (name) => Number((m.sections || []).find((x) => x?.name === name)?.count) || 0, rules = count("directives"), docs = count("documents");
    const left = leftOut(m.skipped);
    if (m.covers === "own" && !(m.skipped || []).some((x) => x.reason === "other_user")) left.push("이 계정이 볼 수 없는 다른 사람의 것");
    return [`들어 있는 것: ${[`기억 ${count("memories")}개`, `승인을 기다리는 기억 ${count("memory_candidates")}개`, ...(rules ? [`규칙 ${rules}개`] : []), ...(docs ? [`문서 ${docs}개`] : [])].join(" · ")}`,
      `들어 있지 않은 것: ${[...left, "자료·첨부 파일·위키·스킬·대화 기록"].join(" · ")}`];
  }
  // a bulk delete answer → the ids that went and the ones that did not, with their error codes
  function deleteOutcome(batch) {
    const done = [], failed = [];
    for (const r of batch?.results || []) (r.error ? failed : done).push(r.error ? [r.project_id, r.error] : r.project_id);
    return { done, failed };
  }
  const lib = { ALIAS, PARTS, MORE_PARTS, DOC_CONFLICT, primaryMoves, bundlePreview, settingAreas, matchSpace, leftOut, exportLines, deleteOutcome };

  function create(ctx) {
    const { state, el, button, request, query, notice, render, go, pickFile, saveFile, spaceJob, openSpace, tauri } = ctx;
    // The import route takes 8 MB as JSON and 1 GB as the body itself; the desktop shell hands over 64 MB either way.
    const JSON_MAX = 8 << 20, [FILE_MAX, FILE_MAX_NAME] = tauri ? [64 << 20, "64MB"] : [1 << 30, "1GB"];
    const ask = (m, ok) => globalThis.ask(m, ok), askText = (m, v, o) => globalThis.askText(m, v, o), askTyped = (m, match, ok) => globalThis.askTyped(m, match, ok);
    const human = () => state.caps?.actions?.review_decide !== false; // these writes take people only; an agent token never sees them
    const S = { busy: false, line: "", warn: false, review: [], key: "", view: null, list: null, listErr: "", next: "", preview: null, parts: new Set(["config", "data"]), target: "", find: "", picked: new Set(), newID: "", plan: null,
      docs: null, pickedDocs: new Set(), conflict: "replace" };
    const scopeKey = () => JSON.stringify([state.server, state.scope?.workspace_id, state.scope?.project_id]);
    const enc = encodeURIComponent, data = (node) => { node.dataset.noI18n = ""; return node; }; // server text and ids stay as they are
    const spacePath = (p = state.scope?.project_id) => {
      const w = state.scope?.workspace_id;
      if (!w || !p) throw new Error("no_space");
      return `/v1/spaces/${enc(w)}/${enc(p)}`;
    };
    // the answer line of the last action and where it leads, in the group that the action belongs to
    function answer(at) {
      if (!S.line || (S.at || "move") !== at) return [];
      const line = el("p", `pg-hint sp-answer${S.warn ? " warn" : ""}`, S.line), row = el("div", "v4s-actions");
      row.append(...S.review.map(([label, act], i) => button(label, i ? "" : "primary", null, act)));
      return S.review.length ? [line, row] : [line];
    }
    const redraw = () => { if (state.view === "settings" && state.settingsTab === "space") render(false); };
    const show = (line, warn = false, review = []) => { if (!S.busy) S.at = "move"; Object.assign(S, { line, warn, review }); redraw(); };
    const ERR = { access_denied: "이 계정에는 이 일을 할 권한이 없어요. 서버 관리자에게 물어봐 주세요.",
      invalid_request: "Arkism에서 내보낸 기억 공간 파일인지 확인해 주세요.", payload_too_large: "파일이 너무 커서 서버가 받지 않았어요. 서버 관리자에게 물어봐 주세요.",
      download_failed: "파일을 내려받지 못했어요. 64MB가 넘는 파일은 웹 브라우저로 연 Arkism에서 내보내 주세요.",
      no_space: "작업 공간과 프로젝트가 정해지지 않았어요. 설정 › 연결에서 범위를 먼저 정해 주세요.",
      conflict: "설정을 저장한 적 있는 공간에는 템플릿을 넣을 수 없어요. 새 공간에 가져와 주세요.", handle_taken: "다른 공간이 ID나 별칭으로 쓰고 있어요. 다른 별칭을 적어 주세요.",
      revision_conflict: "그사이 다른 곳에서 바뀌었어요. 새로 불러왔어요.", not_found: "찾을 수 없는 공간이에요.",
      space_busy: "작업이 돌고 있거나 법적 보존 중인 공간이에요. 작업이 끝난 뒤 다시 지워 주세요." };
    // The same codes where they mean something else. What touches everyone's memories takes an administrator of the space.
    const MANAGE = { access_denied: "이 공간의 모든 기억을 관리하는 계정만 할 수 있어요. 서버 관리자에게 이 공간의 'as_user:*' 권한을 받아 주세요." };
    const EXPORT = { access_denied: "이 계정에는 기억을 밖으로 내보낼 권한이 없어요. 서버 관리자에게 'external:space_bundle' 권한을 받아 주세요." };
    const NAME = { access_denied: "이 계정에는 공간 설정을 바꿀 권한이 없어요. 서버 관리자에게 공간 설정 권한을 받아 주세요." };
    const COPY = { ...MANAGE, handle_taken: "쓰고 있거나 전에 쓴 ID예요. 다른 ID를 적어 주세요.", invalid_request: "쓸 수 없는 ID예요. 다른 ID를 적어 주세요." };
    const MOVE = { ...COPY, revision_conflict: "이 공간에서 작업이 돌고 있어요. 끝난 뒤 다시 해 주세요.",
      space_too_large: "기록이 많아서 서버를 켜 둔 채로는 바꿀 수 없어요. 서버 관리자가 서버를 멈추고 memoryd --space-rename 으로 바꿀 수 있어요.",
      space_sealed: "암호화해 둔 내용을 서버가 열지 못했어요. 서버 관리자에게 암호화 키 설정을 확인해 달라고 해 주세요.",
      dependency_unavailable: "이 서버에서는 지금 할 수 없어요. 서버 관리자에게 물어봐 주세요." };
    // An import or a copy that stops keeps what it stored, and doing it again adds only the rest.
    const errText = (e, own) => {
      const r = e?.job?.report, n = (r?.imported || 0) + (r?.merged || 0), code = e?.status === 413 ? "payload_too_large" : e?.message;
      return [own[code] || ERR[code] || `처리하지 못했어요 (${globalThis.ArkismFailure.words(e)}).`, ...(n ? [`지금까지 ${n}개를 넣고 멈췄어요. 같은 일을 다시 하면 남은 것만 이어서 넣어요.`] : [])].join("\n");
    };
    // at: the group that shows the answer line (move, name, copy or list); own: what an error code means here
    async function run(work, at = "move", own = {}) {
      if (S.busy) return;
      S.busy = true; S.at = at;
      try { await work(); } catch (e) { show(errText(e, own), true); }
      S.busy = false;
      redraw();
    }
    // the current space's stored settings (revision, name, aliases) and the workspace's spaces, read once per scope
    async function load() {
      const key = scopeKey(); S.key = key;
      const [view, list] = await Promise.allSettled([request(`${spacePath()}/config`), request(`/v1/spaces?${query({ limit: 50 })}`)]);
      if (key !== scopeKey()) return;
      S.view = view.status === "fulfilled" ? view.value : false;
      if (S.view) state.spaceStored = { key, ...S.view }; // for the settings card above, which writes the same record
      S.list = list.status === "fulfilled" ? list.value.items || [] : []; S.next = list.status === "fulfilled" ? list.value.next || "" : "";
      S.listErr = list.status === "rejected" ? "공간 목록을 불러오지 못했어요. 이 계정의 읽기 권한을 확인해 주세요." : "";
      redraw();
    }
    const reload = () => { S.key = ""; S.view = null; return load().catch(() => {}); };

    // ---------------------------------------------------------- 기억 공간 옮기기 (also as a template)
    // docs: the space's memories and settings plus only the picked documents (the documents part takes people only)
    const exportSpace = (template, docs) => run(async () => {
      show("내보낼 파일을 만드는 중…");
      const body = template ? { template: true } : docs ? { parts: ["config", "data", "documents"], document_ids: [...S.pickedDocs] } : {};
      const job = await spaceJob("exports", await request(`${spacePath()}/export`, { method: "POST", body: JSON.stringify(body) }));
      // binary: the desktop shell cuts a text answer off at 10 MB
      const file = await request(`/v1/spaces/exports/${enc(job.id)}/download?${query()}`, { binary: true }).catch((e) => { throw tauri && !e?.status ? new Error("download_failed") : e; });
      saveFile(`arkism-${template ? "template" : "space"}-${state.scope.project_id}.jsonl`, file, "application/x-ndjson");
      show(template ? "템플릿 파일 다운로드를 시작했어요. 기억은 빠지고 설정·규칙·주제 요약만 들어 있어요."
        : ["파일 다운로드를 시작했어요. 다른 Arkism의 설정 › 더 보기 › 기억 설정에서 가져오세요. 기억 내용이 들어 있으니 안전한 곳에 두세요.", ...exportLines(job.manifest)].join("\n"), !template && !job.manifest?.covers);
    }, "move", EXPORT);
    // a bundle to import: text up to the JSON size, above it the file itself (the shell sends text only)
    const pickBundle = (text) => pickFile(".jsonl,application/x-ndjson", FILE_MAX, () => show(`파일이 너무 커요. ${FILE_MAX_NAME}까지 가져올 수 있어요.`, true), (f) => (text || tauri || f.size <= JSON_MAX ? f.text() : f));
    function sendBundle(bundle, opts) {
      const path = `${spacePath()}/import`, body = typeof bundle === "string" ? JSON.stringify({ bundle, ...opts }) : "";
      if (body && new Blob([body]).size <= JSON_MAX) return request(path, { method: "POST", body });
      return request(`${path}?${new URLSearchParams({ ...opts, raw: "true" })}`, { method: "POST", body: bundle, type: "application/x-ndjson" });
    }
    // An imported rule stays off until a person turns it on; the screen says so and leads there.
    const rulesOff = (r) => (r.directives ? [`새 규칙 ${r.directives}개는 꺼 두었어요. 기억 › 더 보기 › 규칙에서 읽어 보고 켜 주세요.`] : []);
    const candidates = (r) => r.candidates ?? r.imported ?? 0; // a server before this count sends only the total
    const others = (r) => (r.others ? [`이 중 ${r.others}개는 다른 사람의 기억이라 그 사람만 확인할 수 있어요.`] : []);
    // people this server does not know under the name in the file: their memories are stored and wait for them
    const strangers = (r) => (r.unknown_users?.length ? [`이 공간에 등록되지 않은 사용자의 기억도 있어요: ${r.unknown_users.join(", ")}. 서버 관리자가 같은 이름으로 등록해야 볼 수 있어요.`] : []);
    const toReview = (r) => [...(candidates(r) ? [["후보 확인하러 가기", () => go("todo", "new")]] : []), ...(r.directives ? [["규칙 보러 가기", () => go("memories", "rules")]] : [])];
    const importSpace = async () => {
      const bundle = await pickBundle(false);
      if (!bundle) return;
      void run(async () => {
        spacePath();
        if (!(await ask("이 파일의 기억을 가져올까요?\n기억은 검토에 올라가고, 규칙은 꺼진 채로 들어가요.", "가져오기"))) return;
        show("가져오는 중…");
        const job = await spaceJob("imports", await sendBundle(bundle, { import_as: "candidate", document_conflict: S.conflict }));
        const r = job.report || {}, left = leftOut(r.skipped, r);
        show([`후보 ${candidates(r)}개를 가져왔어요. 이미 있는 것 ${r.merged || 0}개는 건너뛰었어요.`, ...others(r), ...strangers(r), ...(left.length ? [`받지 않은 것: ${left.join(" · ")}`] : []), ...rulesOff(r)].join("\n"), false, toReview(r));
      });
    };
    // 템플릿 가져오기: pick any bundle, see what it holds, then take only its settings and definitions (as_template)
    const browseTemplate = async () => {
      const bundle = await pickBundle(true);
      if (!bundle) return;
      const schema = await request(`/v1/spaces/template-schema?${query()}`).catch(() => null); // an older server: the file is still read, unchecked
      const p = bundlePreview(bundle, schema);
      if (p.error) { show(p.error === "newer" ? "더 새 버전의 Arkism에서 만든 파일이에요. 서버를 먼저 업데이트해 주세요." : ERR.invalid_request, true); return; }
      S.preview = { ...p, bundle }; show("");
    };
    const importTemplate = () => run(async () => {
      const bundle = S.preview?.bundle;
      if (!bundle) return;
      show("가져오는 중…");
      const start = await sendBundle(bundle, { as_template: true, import_as: "candidate" })
        .catch((e) => { throw e?.message === "revision_conflict" ? new Error("conflict") : e; }); // a space with stored settings refuses a template
      const job = await spaceJob("imports", start);
      S.preview = null; void reload();
      const r = job.report || {};
      show(["템플릿을 넣었어요.", ...rulesOff(r)].join("\n"), false, toReview(r));
    });
    function previewCard() {
      const p = S.preview, card = el("div", "d-action sp-preview");
      card.append(el("strong", "", p.template ? "템플릿 파일이에요" : "기억 공간 파일이에요. 기억은 빼고 설정·규칙·주제 요약만 가져와요."));
      const counts = p.sections.filter((s) => s.name in SECTION && (p.template || s.name !== "memories"));
      if (counts.length) card.append(el("p", "meta", counts.map((s) => `${SECTION[s.name]} ${s.count}`).join(" · ")));
      if (p.settings.length) card.append(el("small", "", "들어 있는 설정"), el("p", "meta", settingAreas(p.settings).join(" · ")));
      if (p.names.length) card.append(el("small", "", "규칙·주제 요약"), data(el("p", "meta", p.names.join(", "))));
      const row = el("div", "v4s-actions"), ok = button("이 공간에 템플릿으로 넣기", "primary", null, importTemplate);
      ok.disabled = S.busy || (S.view?.revision || 0) > 0;
      row.append(ok, button("취소", "ghost", null, () => { S.preview = null; redraw(); }));
      card.append(row);
      if ((S.view?.revision || 0) > 0) card.append(el("p", "pg-hint warn", ERR.conflict));
      return card;
    }
    // the space's documents, read when 자세히 · 문서 opens the first time (one page: an export picks at most 200)
    async function loadDocs() {
      S.docs = "loading";
      try { S.docs = (await request(`/v1/files/memories/documents?${query({ limit: 50 })}`)).items || []; } catch (_) { S.docs = false; }
      redraw();
    }
    function docMoves() {
      if (S.docs === null) void loadDocs();
      const list = el("div", "v4s-actions");
      if (S.docs === false) list.append(el("p", "pg-hint warn", "문서 목록을 불러오지 못했어요."));
      else if (Array.isArray(S.docs) && !S.docs.length) list.append(el("p", "pg-hint", "이 공간에는 파일에서 읽은 문서가 없어요."));
      for (const d of Array.isArray(S.docs) ? S.docs : []) {
        const lab = el("label", "sp-check"), c = el("input"); c.type = "checkbox"; c.checked = S.pickedDocs.has(d.id);
        c.addEventListener("change", () => { if (c.checked) S.pickedDocs.add(d.id); else S.pickedDocs.delete(d.id); redraw(); });
        lab.append(c, data(el("span", "", d.label || d.id))); list.append(lab);
      }
      const go = button(S.pickedDocs.size ? `기억과 고른 문서 ${S.pickedDocs.size}개 내보내기` : "내보낼 문서를 골라 주세요", "", null, () => exportSpace(false, true));
      go.disabled = S.busy || !S.pickedDocs.size;
      const sel = el("select", "ag-select"); sel.setAttribute("aria-label", "같은 이름의 문서가 있으면");
      for (const [k, name] of DOC_CONFLICT) { const o = el("option", "", name); o.value = k; o.selected = k === S.conflict; sel.append(o); }
      sel.addEventListener("change", () => { S.conflict = sel.value; });
      const f = el("label", "field wide", "가져올 때 같은 이름의 문서가 있으면"); f.append(sel);
      return [el("p", "pg-hint", "고른 문서는 기억·설정과 함께 한 파일로 나가요."), list, go, f];
    }
    function moveGroup(kit) {
      const g = kit.group("기억 공간 옮기기");
      const row = el("div", "v4s-actions");
      row.append(button("기억 내보내기", "", null, () => exportSpace(false)));
      if (human()) row.append(button("기억 가져오기", "", null, importSpace)); // the import route takes people only; an agent token never sees it
      for (const b of row.children) b.disabled = S.busy;
      g.append(row);
      if (human()) g.append(kit.more("자세히 · 문서", ...docMoves()));
      const t1 = button("템플릿으로 내보내기", "", null, () => exportSpace(true)), t2 = button("템플릿 가져오기", "", null, browseTemplate);
      t1.disabled = t2.disabled = S.busy;
      const tpl = [kit.line("템플릿으로 내보내기", "기억은 빼고 설정·규칙·주제 요약만 담아요. 다른 공간을 같은 방식으로 시작할 때 써요.", t1)];
      if (human()) tpl.push(kit.line("템플릿 가져오기", "파일을 고르면 무엇이 들어 있는지 먼저 보여 줘요. 설정을 저장한 적 없는 공간에만 넣을 수 있어요.", t2));
      if (S.preview) tpl.push(previewCard());
      g.append(kit.more("자세히 · 템플릿", ...tpl));
      if (S.preview) g.lastElementChild.open = true;
      g.append(...answer("move"));
      return g;
    }

    // ---------------------------------------------------------- 이름과 별칭 (this space)
    const writeConfig = (body, done) => run(async () => {
      try { await request(`${spacePath()}/config`, { method: "PATCH", body: JSON.stringify({ expected_revision: S.view?.revision || 0, ...body }) }); notice(done); }
      finally { await reload(); }
    }, "name", NAME);
    const rename = async () => {
      const now = S.view?.config?.display_name || "";
      const name = (await askText("보이는 이름\n프로젝트 ID는 그대로예요.", now, { okLabel: "바꾸기", primary: true }))?.trim();
      if (name != null && name !== now) void writeConfig({ display_name: name }, "이름을 바꿨어요.");
    };
    // one alias at a time, in order: each answer is the space with that change
    const aliasCall = (alias, add) => request(`${spacePath()}/aliases${add ? "" : `/${enc(alias)}`}`, add ? { method: "POST", body: JSON.stringify({ alias }) } : { method: "DELETE" });
    const aliasRun = (work, done) => run(async () => { try { await work(); notice(done); } finally { await reload(); } }, "name", NAME);
    const addAlias = async () => {
      const alias = (await askText("새 별칭\n영어 소문자·숫자·- _ . 로 63자까지. @별칭으로 이 공간을 부를 수 있어요.", "", { okLabel: "추가", primary: true }))?.trim().toLowerCase();
      if (!alias) return;
      if (!ALIAS.test(alias)) { show("별칭은 영어 소문자나 숫자로 시작하고, 영어 소문자·숫자·- _ . 만 쓸 수 있어요.", true); return; }
      void aliasRun(() => aliasCall(alias, true), "별칭을 추가했어요.");
    };
    const makePrimary = (aliases, a) => aliasRun(async () => { for (const x of primaryMoves(aliases, a)) await aliasCall(x, true); }, "대표 별칭을 바꿨어요.");
    const dropAlias = async (a) => { if (await ask(`별칭 ‘${a}’를 뺄까요?\n@${a}로 부르던 곳은 이 공간을 찾지 못해요.`, "빼기")) void aliasRun(() => aliasCall(a, false), "별칭을 뺐어요."); };
    function nameGroup(kit) {
      const g = kit.group("이름과 별칭");
      if (S.view === false) { g.append(el("p", "pg-hint", "이 계정으로는 공간 설정을 볼 수 없어요.")); return g; }
      const c = S.view?.config || {}, can = human() && !!S.view;
      const nb = button("이름 바꾸기", "small", null, rename), right = el("span", "v4s-actions"); nb.disabled = !can || S.busy;
      right.append(data(el("b", "", c.display_name || state.scope?.project_id || "—")), nb);
      g.append(kit.line("보이는 이름", "", right));
      const aliases = c.aliases || [], chips = el("div", "sp-chips");
      aliases.forEach((a, i) => {
        const chip = el("span", "chip sp-chip"); chip.append(data(el("span", "", `@${a}`)));
        if (i === 0 && aliases.length > 1) chip.append(el("b", "sp-here", "대표"));
        if (can) {
          if (i > 0) { const up = button("대표로", "link-btn", null, () => makePrimary(aliases, a)); up.setAttribute("aria-label", `${a} 대표로`); up.disabled = S.busy; chip.append(up); }
          const x = button("빼기", "link-btn", null, () => dropAlias(a)); x.setAttribute("aria-label", `${a} 빼기`); x.disabled = S.busy; chip.append(x);
        }
        chips.append(chip);
      });
      if (!aliases.length) chips.append(el("p", "meta", "별칭이 없어요."));
      const add = button("별칭 추가", "small", null, addAlias); add.disabled = !can || S.busy;
      g.append(kit.line("별칭", "", add), chips);
      g.append(...answer("name"));
      // the app's own server on this PC is always opened as this one project
      if (["local", "managed"].includes(state.mode) && state.scope?.project_id === "default") return g;
      const more = kit.more("자세히 · 프로젝트 ID 바꾸기", ...idChange(kit, can));
      if (S.plan) more.open = true;
      g.append(more);
      return g;
    }
    // 프로젝트 ID 바꾸기: POST …/rename, first execute=false (what would move), then the move itself after a confirm
    const renameCall = (to, execute) => request(`${spacePath()}/rename`, { method: "POST", body: JSON.stringify({ project_id: to, execute }) });
    const previewID = () => run(async () => {
      const to = S.newID.trim();
      if (!to || to === state.scope?.project_id || to.startsWith("@")) { show("새 프로젝트 ID를 적어 주세요. 지금 ID와 달라야 하고 @로 시작할 수 없어요.", true); return; }
      const r = await renameCall(to, false), { api_keys: keys, oauth_grants: apps } = r.tables || {};
      S.plan = { to, rows: Object.values(r.records || {}).reduce((n, x) => n + x, 0), ends: [...(keys ? [`API 키 ${keys}개는 새로 만들어야 해요.`] : []), ...(apps ? [`연결한 앱 ${apps}개는 다시 연결해야 해요.`] : [])] }; show("");
    }, "name", MOVE);
    const applyID = () => run(async () => {
      const { to } = S.plan, from = state.scope?.project_id;
      if (!(await ask(`프로젝트 ID를 ‘${from}’에서 ‘${to}’로 바꿀까요?\n이 공간의 기억과 설정, 사람들의 권한이 모두 새 ID로 옮겨져요. 에이전트와 다른 기기, 서버 설정(ARKISM_PROJECT)도 새 ID로 바꿔야 이 공간을 찾아요.`, "바꾸기"))) return;
      show("새 ID로 옮기는 중…");
      await renameCall(to, true);
      await openSpace(to, true).catch(() => {}); // the screens say themselves what they cannot load
      notice(`프로젝트 ID를 ‘${to}’로 바꿨어요. 에이전트와 다른 기기, 서버 설정(ARKISM_PROJECT)도 ‘${to}’로 바꿔 주세요.`); // the page starts again from the top
    }, "name", MOVE);
    function idChange(kit, can) {
      const input = el("input", "sp-newid"); input.value = S.newID; input.maxLength = 128; input.placeholder = "새 프로젝트 ID"; input.setAttribute("aria-label", "새 프로젝트 ID");
      input.addEventListener("input", () => { S.newID = input.value; if (S.plan) { S.plan = null; redraw(); } });
      const check = button("미리 보기", "small", null, previewID); check.disabled = S.busy;
      const out = [el("p", "pg-hint", "보이는 이름과 달리 프로젝트 ID는 에이전트와 다른 기기가 이 공간을 부르는 이름이에요. 먼저 무엇이 옮겨지는지 보여 줘요."), ...(can ? [kit.line("새 ID", "", input), check] : [])];
      if (S.plan) {
        const card = el("div", "d-action sp-preview");
        card.append(el("strong", "", `기록 ${S.plan.rows.toLocaleString()}개가 ‘${S.plan.to}’로 옮겨져요.`));
        card.append(...S.plan.ends.map((line) => el("p", "meta", line)));
        const row = el("div", "v4s-actions"), ok = button("ID 바꾸기", "primary", null, applyID); ok.disabled = S.busy;
        row.append(ok, button("취소", "ghost", null, () => { S.plan = null; redraw(); }));
        card.append(row); out.push(card);
      }
      return out;
    }

    // ---------------------------------------------------------- 공간 복제
    const cloneSpace = () => run(async () => {
      const target = S.target.trim();
      if (!target || target === state.scope?.project_id) { show("복제할 새 공간의 프로젝트 이름을 적어 주세요. 지금 공간과 달라야 해요.", true); return; }
      const parts = [...PARTS, ...MORE_PARTS].map(([k]) => k).filter((k) => S.parts.has(k));
      if (!parts.length) { show("복제할 것을 하나 이상 골라 주세요.", true); return; }
      if (!(await ask(`이 공간을 ‘${target}’에 복제할까요?\n기억은 그 공간의 검토에 올라가고, 규칙은 꺼진 채로 들어가요.`, "복제"))) return;
      show("복제하는 중…");
      const job = await spaceJob("exports", await request(`${spacePath()}/clone`, { method: "POST", body: JSON.stringify({ target: { workspace_id: state.scope.workspace_id, project_id: target }, parts }) }));
      const r = job.report || {}, left = leftOut([...(job.manifest?.skipped || []), ...(r.skipped || [])], r);
      show([`‘${target}’에 후보 ${candidates(r)}개를 넣었어요. 그 공간을 열고 검토에서 저장해 주세요.`, ...others(r), ...strangers(r), ...(left.length ? [`복제하지 않은 것: ${left.join(" · ")}`] : []), ...rulesOff(r),
        ...(job.new_target ? ["새 공간은 지금 이 계정만 쓸 수 있어요. 다른 사람과 에이전트에게는 서버 관리자가 권한을 줘야 해요."] : [])].join("\n"), false, [["복제한 공간 열기", () => useSpace(target)]]);
      void reload();
    }, "copy", COPY);
    function cloneGroup(kit) {
      const g = kit.group("공간 복제");
      const input = el("input"); input.value = S.target; input.maxLength = 128; input.placeholder = "새 프로젝트 이름"; input.setAttribute("aria-label", "새 프로젝트 이름");
      input.addEventListener("input", () => { S.target = input.value; });
      const box = (list) => { const row = el("div", "v4s-actions"); for (const [k, l] of list) { const lab = el("label", "sp-check"), c = el("input"); c.type = "checkbox"; c.checked = S.parts.has(k); c.addEventListener("change", () => { if (c.checked) S.parts.add(k); else S.parts.delete(k); }); lab.append(c, el("span", "", l)); row.append(lab); } return row; };
      const run = button("복제하기", "", null, cloneSpace), act = el("div", "v4s-actions"); run.disabled = S.busy || !human(); act.append(run);
      g.append(kit.line("새 공간", "", input), box(PARTS), kit.more("자세히 · 더 고르기", box(MORE_PARTS), el("p", "pg-hint", "이력은 모두가 함께 쓰는 모델 호출·활동 기록이에요. 사람 계정만 복제할 수 있어요.")), act, ...answer("copy"));
      return g;
    }

    // ---------------------------------------------------------- 모든 공간
    const useSpace = (id) => run(async () => { await openSpace(id); notice(`‘${id}’ 공간을 열었어요.`); }, "list");
    async function moreSpaces() {
      const page = await request(`/v1/spaces?${query({ limit: 50, after: S.next })}`).catch(() => null);
      if (!page) { S.listErr = "공간 목록을 더 불러오지 못했어요."; redraw(); return; }
      S.list = [...(S.list || []), ...(page.items || [])]; S.next = page.next || ""; redraw();
    }
    // 지우기: one space after typing its project id, several after typing how many; the server deletes each on its own
    const deleteSpaces = (ids) => run(async () => {
      const memories = (S.list || []).filter((s) => ids.includes(s.project_id)).reduce((n, s) => n + (s.counts?.memories || 0), 0);
      const ok = ids.length === 1
        ? await askTyped(`‘${ids[0]}’ 공간을 지울까요?\n기억 ${memories}개와 자료·첨부 파일·설정이 모두 지워지고 되돌릴 수 없어요. 남길 기억은 먼저 그 공간에서 내보내 주세요. 지우려면 프로젝트 ID를 그대로 적어 주세요.`, ids[0], "지우기")
        : await askTyped(`고른 공간 ${ids.length}개를 지울까요?\n${ids.join(", ")}\n기억 ${memories}개와 자료·첨부 파일·설정이 모두 지워지고 되돌릴 수 없어요. 남길 기억은 먼저 그 공간에서 내보내 주세요. 지우려면 공간 수(${ids.length})를 적어 주세요.`, String(ids.length), "모두 지우기");
      if (!ok) return;
      show("지우는 중…");
      const { done, failed } = deleteOutcome(await request(`/v1/spaces/delete?${query()}`, { method: "POST", body: JSON.stringify({ spaces: ids.map((id) => ({ project_id: id, confirm: id })) }) }));
      S.list = (S.list || []).filter((s) => !done.includes(s.project_id));
      for (const id of done) S.picked.delete(id);
      const why = (code) => MANAGE[code] || ERR[code === "revision_conflict" ? "space_busy" : code] || "처리하지 못했어요.";
      show([done.length ? `공간 ${done.length}개를 지웠어요.` : "", ...failed.map(([id, code]) => `‘${id}’: ${why(code)}`)].filter(Boolean).join(" "), failed.length > 0);
    }, "list", MANAGE);
    // 기억만 비우기: the space's memories, candidates and observations go after typing its project id; settings, documents, wiki and attachments stay
    const clearMemories = (id) => run(async () => {
      const n = (S.list || []).find((x) => x.project_id === id)?.counts?.memories || 0;
      if (!(await askTyped(`‘${id}’ 공간의 기억만 비울까요?\n기억 ${n}개와 후보·관찰이 모두 지워지고 되돌릴 수 없어요. 남길 기억은 먼저 그 공간에서 내보내 주세요. 설정·문서·위키·첨부 파일은 그대로 남아요. 비우려면 프로젝트 ID를 그대로 적어 주세요.`, id, "비우기"))) return;
      show("비우는 중…");
      const r = await request(`${spacePath(id)}/memories?confirm=${enc(id)}`, { method: "DELETE" });
      const gone = Object.values(r?.deleted || {}).reduce((a, b) => a + (Number(b) || 0), 0);
      const row = (S.list || []).find((x) => x.project_id === id);
      if (row) row.counts = { ...(row.counts || {}), memories: 0 };
      show(`‘${id}’ 공간에서 기록 ${gone}개를 지웠어요.`);
    }, "list", MANAGE);
    const day = (v) => window.ArkismMemoryTime.boundDay(v) || "—"; // in the UI language, the day the server wrote
    function spaceRow(s, can, canClear) {
      const here = s.project_id === state.scope?.project_id, name = s.config?.display_name || s.project_id;
      const t = el("div"), meta = el("small"), r = el("div", "setting sp-row");
      meta.append(data(el("span", "mono", s.project_id)), el("span", "", ` · 기억 ${(s.counts?.memories || 0).toLocaleString()}개`), ...(s.config?.aliases?.length ? [data(el("span", "", ` · ${s.config.aliases.map((a) => `@${a}`).join(" ")}`))] : []));
      const when = el("small", "sp-when"); when.append(el("span", "", "만든 날 "), data(el("span", "", day(s.created))), el("span", "", " · 마지막 활동 "), data(el("span", "", day(s.last_activity))));
      t.append(data(el("strong", here ? "sp-here" : "", name)), meta, when);
      if (can && !here) { // the space in use is not deleted from here: switch to another one first
        const lab = el("label", "sp-check"), c = el("input"); c.type = "checkbox"; c.checked = S.picked.has(s.project_id); c.setAttribute("aria-label", `${s.project_id} 고르기`);
        c.addEventListener("change", () => { if (c.checked) S.picked.add(s.project_id); else S.picked.delete(s.project_id); redraw(); });
        lab.append(c); r.append(lab);
      } else if (can) r.append(el("span", "sp-gap")); // keeps the names in one column
      const right = el("span", "v4s-actions");
      if (here) right.append(el("span", "sp-here", "지금 공간"));
      else { const o = button("열기", "small", null, () => useSpace(s.project_id)); o.setAttribute("aria-label", `${s.project_id} 열기`); o.disabled = S.busy; right.append(o); }
      if (canClear) { const c = button("기억만 비우기", "small ghost", null, () => clearMemories(s.project_id)); c.setAttribute("aria-label", `${s.project_id} 기억만 비우기`); c.disabled = S.busy; right.append(c); }
      if (!here && can) { const x = button("지우기", "small ghost", null, () => deleteSpaces([s.project_id])); x.setAttribute("aria-label", `${s.project_id} 지우기`); x.disabled = S.busy; right.append(x); }
      r.append(t, right);
      return r;
    }
    function listGroup(kit) {
      const g = kit.group("이 작업 공간의 공간");
      if (S.listErr) g.append(el("p", "pg-hint warn", S.listErr));
      if (!S.list) { g.append(el("p", "pg-hint", "불러오는 중…")); return g; }
      if (!S.list.length && !S.listErr) { g.append(el("p", "pg-hint", "아직 공간이 없어요.")); return g; }
      const can = human() && state.caps?.actions?.delete_spaces !== false, canClear = human() && state.caps?.actions?.delete_memories !== false;
      const find = el("input", "sp-find"); find.value = S.find; find.placeholder = "이름·ID·@별칭으로 찾기"; find.setAttribute("aria-label", "공간 찾기");
      const none = el("p", "pg-hint", "찾는 공간이 없어요."), rows = S.list.map((s) => [s, spaceRow(s, can, canClear)]);
      // rows hide in place while typing: a redraw would take the focus out of the box
      const filter = () => { let n = 0; for (const [s, r] of rows) { r.hidden = !matchSpace(s, S.find); n += r.hidden ? 0 : 1; } none.hidden = n > 0; };
      find.addEventListener("input", () => { S.find = find.value; filter(); });
      g.append(find, none, ...rows.map(([, r]) => r));
      filter();
      if (S.next) g.append(button("더 보기", "small", null, moreSpaces));
      g.append(...answer("list"));
      const picked = [...S.picked].filter((id) => S.list.some((s) => s.project_id === id));
      if (can && picked.length) {
        const bar = el("div", "v4s-actions"), go2 = button(`고른 공간 ${picked.length}개 지우기`, "danger", null, () => deleteSpaces(picked)); go2.disabled = S.busy;
        bar.append(go2, button("고르기 취소", "ghost", null, () => { S.picked.clear(); redraw(); }));
        g.append(bar);
      }
      return g;
    }

    function groups(kit) {
      if (S.key !== scopeKey()) { Object.assign(S, { view: null, list: null, preview: null, line: "", review: [], target: "", find: "", picked: new Set(), newID: "", plan: null, docs: null, pickedDocs: new Set() }); void load().catch(() => {}); }
      const last = state.spaceStored;
      if (S.view && last?.key === S.key && last.revision > S.view.revision) S.view = last; // the settings card saved since
      return [nameGroup(kit), moveGroup(kit), cloneGroup(kit), listGroup(kit)];
    }
    return { groups };
  }
  const api = Object.assign(create, lib);
  root.ArkismSpaces = api;
  if (typeof window === "undefined" && typeof module !== "undefined" && module.exports) module.exports = api;
})(typeof window !== "undefined" ? window : globalThis);
