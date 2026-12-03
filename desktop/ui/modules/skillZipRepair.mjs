import { manifest, omissionReason } from "./skillSelectionView.mjs";

// The archive stays on the managed local server. Selecting it is read-only.
// A second action binds the candidate to this exact preview and approved base.
export function skillZipRepair(deps, skill, version, missing, review, existing) {
  const { state, el } = deps;
  const server = state.server;
  if (state.mode !== "local" || !/^http:\/\/127\.0\.0\.1:\d+\/?$/.test(server) ||
      version.kind !== "imported_skill_baseline" || !version.analysis) return null;
  const generation = deps.generation, scope = JSON.stringify(state.scope);
  const area = el("div", ""), picker = el("input", ""), result = el("div", "");
  const label = el("label", "", "로컬 ZIP 미리보기 (2 MiB 이하)");
  picker.type = "file";
  picker.accept = ".zip";
  label.append(picker);
  area.append(el("p", "meta", "승인본과 동일한 SKILL.md와 누락 파일을 담은 ZIP을 선택하세요. 추가할 모든 파일의 출처와 내용을 확인하세요. 후보만 저장하며 실행하지 않아요."), label, result);
  if (existing?.size) label.prepend(el("p", "meta", `기존 보조 파일 ${existing.size}개는 후보에 함께 보관됩니다. ZIP에는 승인된 SKILL.md와 복구할 파일만 넣어도 됩니다.`));
  let sequence = 0;
  const current = seq => area.isConnected && seq === sequence && state.mode === "local" &&
    state.server === server && deps.generation === generation && JSON.stringify(state.scope) === scope;
  picker.addEventListener("change", async () => {
    const seq = ++sequence, file = picker.files?.[0];
    result.replaceChildren();
    if (!file || !current(seq)) return;
    const report = error => {
      if (error?.code === "zip_repair_non_text") {
        result.replaceChildren(el("p", "meta", "ZIP에 UTF-8 텍스트로 읽을 수 없는 파일이 있어요. 이미지 등 바이너리 파일을 빼고 텍스트 문서는 UTF-8로 저장한 뒤 ZIP을 다시 선택하세요."));
        if (/^[\p{L}\p{N} _./-]{1,128}$/u.test(error.entry || "") && error.entry.split("/").every(part => part && !part.startsWith("."))) {
          result.append(deps.raw(el("code", "", error.entry)));
        }
      } else {
        result.replaceChildren(el("p", "meta", "ZIP을 확인하지 못했어요. 원문·경로·크기와 현재 버전 기록을 확인하세요."));
      }
    };
    try {
      if (file.size > 2 * 1024 * 1024) {
        result.replaceChildren(el("p", "meta", "선택한 ZIP이 2 MiB를 초과해요. 2 MiB 이하인 ZIP을 선택하세요."));
        return;
      }
      const bytes = new Uint8Array(await file.arrayBuffer());
      if (!current(seq)) return;
      let raw = "";
      for (let i = 0; i < bytes.length; i += 8192) raw += String.fromCharCode(...bytes.subarray(i, i + 8192));
      const archive = btoa(raw);
      const post = reviewed_sha256 => deps.request("/v1/skills/import", {method:"POST", body:JSON.stringify({
        scope:JSON.parse(scope), skill_id:skill.id, path:"", content:"", analysis:version.analysis,
        zip_repair:{base_version:version.id, archive, reviewed_sha256}
      })});
      const preview = await post();
      const bundle = preview.repair_preview;
      const files = await manifest(bundle);
      if (!current(seq)) return;
      if (preview.skill?.id !== skill.id || preview.record?.id !== version.id ||
          !missing.some(path => files?.get(path)?.omitted === "")) throw Error();
      for (const [name, previous] of existing || []) {
        const next = files.get(name);
        if (!next || next.sha256 !== previous.sha256 || next.omitted !== previous.omitted || next.size !== previous.size) throw Error();
      }
      for (const f of bundle.files) {
        if (f.omitted) {
          const row = el("p", "meta");
          row.append(deps.raw(el("code", "", f.path)), " · ", el("span", "", "해시만 보관"),
            " · ", el("span", "", omissionReason[f.omitted]), " · ", deps.raw(el("code", "", f.sha256)));
          result.append(row);
          continue;
        }
        const details = el("details", "");
        details.append(deps.raw(el("summary", "mono", f.path)), deps.raw(el("p", "mono", f.sha256)), deps.raw(el("pre", "", f.content)));
        result.append(details);
      }
      const absent = missing.filter(path => !files.has(path));
      if (absent.length) result.append(el("p", "meta", "ZIP에도 없는 경로"), deps.raw(el("pre", "", absent.join("\n"))));
      const submit = deps.button("확인한 파일로 새 후보 만들기", "small", null, async () => {
        if (!current(seq) || submit.disabled) return;
        submit.disabled = picker.disabled = true;
        try {
          const made = await post(bundle.sha256);
          if (!current(seq)) return;
          if (made.skill?.id !== skill.id || made.skill.active_version !== version.id ||
              made.record?.skill_id !== skill.id || made.record.status !== "candidate" ||
              made.record.base_version !== version.id || made.record.skill_bundle_sha256 !== bundle.sha256) throw Error();
          review();
        } catch (error) {
          if (current(seq)) report(error);
        } finally {
          picker.disabled = false;
          picker.value = "";
        }
      });
      result.append(submit);
    } catch (error) {
      if (current(seq)) { picker.value = ""; report(error); }
    }
  });
  return area;
}
