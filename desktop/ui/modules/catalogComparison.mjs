import { createSkillSimilarity, similarEvidence } from "./skillSimilarity.mjs";

// Compare the whole authorized catalog on request. The normal Tools list keeps its own cursor.
export function openCatalogComparison({ el, button, request, scope, dismissed, detail }) {
  const abort = new AbortController();
  let includeIndex = true;
  const pager = window.ArkismMemoryPages.create(async (_, { limit, cursor }) => {
    const params = new URLSearchParams({ ...scope, limit, ...(cursor ? { cursor } : {}) });
    if (includeIndex) params.set("comparison", "1");
    let page;
    try {
      page = await request("/v1/skills?" + params, { signal: abort.signal });
    } catch (error) {
      // Older engines reject unknown list parameters. Keep their lexical comparison.
      if (!includeIndex || cursor || error.status !== 400 || abort.signal.aborted) throw error;
      includeIndex = false;
      params.delete("comparison");
      page = await request("/v1/skills?" + params, { signal: abort.signal });
    }
    return { ...page, next_cursor: Object.hasOwn(page, "next_cursor") ? page.next_cursor : "" };
  }, 100);
  let records = [];
  const similarity = createSkillSimilarity({ notify: showList });
  const pop = window.ArkismCrewPopup({ el, button }).open({
    title: "비슷한 스킬 비교",
    tabs: [{ key: "pairs", label: "스킬", render() {} }],
    onClose() { abort.abort(); pager.reset(); similarity.reset(); }
  });
  const form = el("form","compare-search");
  const label = el("label","","스킬 검색"), input = el("input");
  input.type = "search";
  input.maxLength = 256;
  label.append(input);
  const submit = el("button","btn","검색");
  submit.type = "submit";
  form.append(label,submit);
  const results = el("div");
  results.setAttribute("aria-live","polite");
  let query = "";
  form.addEventListener("submit", event => {
    event.preventDefault();
    query = input.value;
    showList();
  });
  function showList() {
    if (!pop.dialog.open) return;
    if (form.parentNode !== pop.body) pop.body.replaceChildren(form,results);
    const pairs = similarity.read(records, dismissed(), query);
    if (similarity.busy) {
      results.replaceChildren(el("p", "meta", "전체 목록에서 찾는 중…"));
      return;
    }
    const list = el("div", "install-list");
    const count = el("p", "meta", `스킬 ${records.length}개 비교 · 최대 20쌍 표시`);
    for (const pair of pairs) {
      const row = button("", "install-way", null, () => {
        pop.body.replaceChildren(button("목록으로", "link-btn", null, showList));
        detail(pop.body, pair, showList);
      });
      const names = el("strong", "", pair.a.name + " ↔ " + pair.b.name);
      names.setAttribute("data-no-i18n", "");
      names.title = pair.a.id + " ↔ " + pair.b.id;
      row.append(names, el("span", "", similarEvidence(pair)));
      if (pair.a.name === pair.b.name) {
        const sources = el("small", "", names.title);
        sources.setAttribute("data-no-i18n", "");
        row.append(sources);
      }
      list.append(row);
    }
    results.replaceChildren(count, pairs.length ? list : el("p", "meta", "찾는 결과가 없어요."));
  }
  async function load() {
    pop.body.replaceChildren(el("p", "meta", "전체 목록에서 찾는 중…"));
    try {
      do {
        records = await pager.load("catalog");
        if (!pop.dialog.open || abort.signal.aborted) return;
      } while (pager.snapshot().cursor);
      showList();
    } catch {
      if (pop.dialog.open) pop.body.replaceChildren(el("p", "warn-text", "전체 목록을 불러오지 못했어요. 다시 불러오기를 눌러 주세요."), button("다시 불러오기", "", null, load));
    }
  }
  void load();
  return pop.dialog;
}
