// Run with: node --test desktop/ui/*.test.js
// TOOLS › 지식 (knowledge.js): sources, document chunks, test search and wiki pages against a fake server.
const test = require("node:test");
const assert = require("node:assert/strict");
require("./keep.js"); // the shared stale-reply and redraw guards the screens use
const { create: createPager } = require("./memory-pages.js");
const dom = require("./testdata/fake-dom.cjs");

const T = "2026-10-20T00:00:00Z";
const bind = (id, profile, status) => ({ id, specialist_profile_id: profile, lifecycle_status: status, revision: 3 });
const sources = () => [
  { id: "s1", display_name: "a.md", format: ".md", lifecycle_status: "draft", trust_level: "user", document_count: 2, chunk_count: 4, revision: 1, updated_at: T, created_at: T, bindings: [bind("b1", "design_consultant", "candidate")] },
  { id: "s2", display_name: "b.txt", format: ".txt", lifecycle_status: "active", trust_level: "reviewed", approved_by: "owner", document_count: 1, chunk_count: 2, revision: 2, updated_at: T, created_at: T,
    bindings: [bind("b2", "illustrator", "active_synthetic"), bind("b3", "listing_reviewer", "suspended"), bind("b4", "design_consultant", "candidate")] },
  { id: "s3", display_name: "c.json", lifecycle_status: "failed", trust_level: "user", document_count: 1, chunk_count: 0, revision: 1, updated_at: T, created_at: T, bindings: [] }
];
const documents = () => ({
  s1: [{ id: "d1", current: true, sections: ["A › B / C", "Intro", "Third", "Fourth"], chunk_count: 4, indexed_chunks: 2, chunker_version: "h1", parser_version: "p1", filename: "a.md",
    source_version: "abcdef123456", created_at: T, extraction_status: "ok", mime_type: "text/markdown", content_hash: "hash" },
  { id: "d0", current: false, sections: [], extraction_status: "failed", error_code: "bad_utf8", filename: "a-old.md", source_version: "0000000011", created_at: T }],
  s2: [{ id: "d2", current: true, sections: [], chunk_count: 2, indexed_chunks: 2, chunker_version: "h1", parser_version: "p1", filename: "b.txt", source_version: "bbbbbbbbbb", created_at: T, extraction_status: "ok" }],
  s3: [{ id: "d3", current: true, sections: [], error_code: "parse", extraction_status: "failed", filename: "c.json", source_version: "cccccccccc", created_at: T }]
});
const pages = () => [
  { id: "p1", slug: "first", type: "entity", review_state: "draft", revision: 1, updated_at: "2026-10-22", knowledge_source_ids: ["s1", "lost"], last_merge: "create",
    draft: { title: "First", text: "see [[Page Two]] and [[Ghost]]\n\npara two", links: ["Page Two", "Ghost"] } },
  { id: "p2", slug: "page-two", type: "concept", review_state: "draft", revision: 2, updated_at: "2026-10-21", knowledge_source_ids: ["s1"], last_merge: "rewrite",
    reviewed: { title: "Page Two", text: "old body", links: [] }, draft: { title: "Page Two", text: "new [[First]]", links: [] } },
  { id: "p3", slug: "locked", type: "concept", review_state: "reviewed", locked: true, revision: 1, updated_at: "2026-10-19", knowledge_source_ids: [], reviewed: { title: "Locked", text: "kept", links: [] } },
  { id: "p4", slug: "stale", type: "other", review_state: "reviewed", stale_sources: ["gone"], revision: 1, updated_at: "2026-10-18", reviewed: { title: "Stale", text: "zzz", links: [] } },
  { id: "p5", slug: "nope", review_state: "rejected", revision: 1, updated_at: "2026-10-17" },
  { id: "p6", slug: "dead", review_state: "deleted", revision: 1, updated_at: "2026-10-16", knowledge_source_ids: ["s1"] }
];
const jobs = () => [{ id: "j1", status: "failed", updated_at: "2026-10-22", job: { knowledge_source_id: "s1", calls: 2, tokens: 100, generator: { model: "wiki-model" }, error: "wiki_budget_exceeded",
  result: { created: ["x"], updated: [], rejected: [{ path: "w/x", reason: "secret_detected" }, { path: "w/y", reason: "odd_reason" }, { path: "w/z", reason: "bad_body" }] } } },
{ id: "j0", status: "done", updated_at: "2026-10-01", job: { knowledge_source_id: "s1" } }];

// Fake Arkism server: answers by path, records every call, and lets a test override any route.
function server(over = {}) {
  const calls = [], db = { sources: sources(), documents: documents(), pages: pages(), jobs: jobs() };
  async function request(path, opts = {}) {
    // a multipart upload is recorded as its metadata plus the file's name and size
    const file = opts.form?.get("file");
    const body = opts.form ? { ...JSON.parse(opts.form.get("metadata")), file: { name: file.name, size: file.size } } : opts.body ? JSON.parse(opts.body) : undefined;
    calls.push({ path, method: opts.method || "GET", body });
    const route = Object.keys(over).find((k) => path.startsWith(k));
    if (route) return over[route](path, body);
    if (path.startsWith("/v1/knowledge/sources/query")) {
      const items = db.sources.filter((s) => !body.q || s.display_name.includes(body.q));
      return { items, next_cursor: "", authority: "data_only_untrusted", total: items.length, facets: { kinds: { ".md": 1, ".txt": 1, ".json": 1 } } };
    }
    if (path.startsWith("/v1/knowledge/documents")) return { items: db.documents[new URLSearchParams(path.split("?")[1]).get("source")] || [] };
    if (path.startsWith("/v1/wiki/pages?")) return { items: db.pages };
    if (path.startsWith("/v1/wiki/graph")) return { links: [{ to_id: "p1" }, { to_id: "p2" }] };
    if (path.startsWith("/v1/wiki/jobs?")) return { items: db.jobs };
    if (path.includes("/remove?dry_run=1")) return { dry_run: true, deleted: ["p6"], detached: ["p1", "p2"], unlinked: [] };
    if (path.endsWith("/remove")) return { deleted: ["p6"], detached: [], unlinked: ["l"], jobs_ended: [] };
    if (path === "/v1/knowledge/search") return { authority: "data_only_untrusted", receipt: { candidate_count: 5, selected_count: 1, excluded_count: 2, retrieval_log_id: "log1",
      exclusion_summary: { duplicate_chunk: 1, mystery: 1 }, context: { items: [{ section_path: "", source_id: "s1", token_estimate: 12, content: "chunk text", citation: "a.md#1" }] } } };
    if (path === "/v1/knowledge/index") return { embedded: 3 };
    if (path === "/v1/wiki/jobs") return { duplicate: false };
    if (path === "/v1/knowledge/ingest") return {};
    if (path === "/v1/knowledge/bindings") return { id: "nb", revision: 1, status: "candidate" };
    return { ok: true };
  }
  return { calls, db, request };
}

// File inputs the view opens with input.click(): the test hands them a file and fires change.
const picked = [];
const click = dom.Element.prototype.click;
dom.Element.prototype.click = function () { if (this.type === "file") picked.push(this); return click.call(this); };

async function setup(over, stateOver = {}) {
  const { document } = dom.install();
  require("./memory-time.js"); // the shared day helpers
  const h = dom.helpers(document);
  for (const id of ["table", "detail", "stats", "chips", "controls", "title-count", "title"]) { const n = h.el("div"); n.id = id; document.body.append(n); }
  const head = h.el("div", "page-head"); document.body.append(head);
  const { createRemoteCollection } = await import("./modules/remoteCollection.mjs");
  const { createVirtualList } = await import("./modules/virtualList.mjs");
  const state = { view: "knowledge", server: "local", scope: { workspace_id: "w" }, connection: { generation: 1 }, ...stateOver };
  const srv = server(over);
  const heads = [];
  const confirms = [], gone = [], opened = [], saved = [];
  let view;
  const ctx = {
    ...h, query: (o = {}) => h.query(o), state, request: srv.request, ago: (v) => (v ? `ago(${v})` : "—"),
    render: () => (state.view === "memories" ? view.documents.draw() : view.views.knowledge.render()),
    detailShell: (label) => { const body = h.el("div", "detail-body"); body.dataset.label = label; h.$("#detail").replaceChildren(body); return body; },
    headExtras: (o) => heads.push(o), go: (...a) => gone.push(a), openMemory: (id) => opened.push(id), saveFile: (...a) => saved.push(a),
    confirmPop: async (...a) => { confirms.push(a); return confirms.answer ?? true; },
    remoteCollection: (read) => createRemoteCollection({ state, read, createPager }),
    virtualList: createVirtualList()
  };
  require("./catalog.js");
  ctx.fileSize = window.ArkismCatalog.fileSize;
  require("./spaces.js"); require("./knowledge.js");
  view = window.ArkismKnowledge(ctx);
  const files = (picked.length = 0, picked);
  const k = {
    view, state, ctx, srv, heads, confirms, gone, opened, saved, files, h, document,
    table: () => h.$("#table"), detail: () => h.$("#detail"),
    btn(root, label) { const b = dom.buttons(root, label)[0]; assert.ok(b, `button ${label}`); return b; },
    async press(root, label) { k.btn(root, label).click(); await dom.flush(); },
    // the screen opens at a waiting wiki draft when there is one (its own tests at the end); the other tests start at the files
    async start(tab = "자료") {
      view.views.knowledge.render(); await dom.flush();
      const b = h.$("#table").querySelectorAll(".v4k-seg button").find((x) => tab && x.textContent.startsWith(tab));
      if (b && !b.classList.contains("on")) { b.click(); await dom.flush(); }
    },
    posted: (path) => srv.calls.filter((c) => c.path === path && c.method === "POST")
  };
  return k;
}
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
// 기억 후보 만들기 window → 파일 tab: pick these files, then send them.
async function sendFiles(k, files, label = "기억 후보 만들기") {
  require("./crew-popup.js");
  k.view.views.knowledge.head()[0].click(); await dom.flush();
  const dlg = k.document.body.querySelector("dialog.v4k-add");
  assert.ok(dlg, "the add window opens");
  await k.press(dlg, "파일"); await k.press(dlg, "파일 고르기");
  const input = k.files.at(-1); input.files = files; dom.fire(input, "change"); await dom.flush();
  await k.press(dlg, label); await dom.flush();
}
const file = (name, content, size = content.length) => ({ name, size, text: async () => content });

test("first render loads sources, wiki, graph and jobs, then lists sources with review attention", async () => {
  const k = await setup();
  const v = k.view.views.knowledge;
  assert.equal(v.title(), "지식"); assert.match(v.sub(), /내 AI가 찾아 써요/); assert.equal(v.keepDetail, true);
  v.render();
  assert.match(k.table().textContent, /불러오는 중/);
  await dom.flush();
  const paths = k.srv.calls.map((c) => c.path.split("?")[0]);
  for (const p of ["/v1/knowledge/sources/query", "/v1/wiki/pages", "/v1/wiki/graph", "/v1/wiki/jobs"]) assert.ok(paths.includes(p), p);
  // the server keeps knowledge files under an agent name; the wiki pages stay in the person's own scope
  assert.deepEqual(k.srv.calls.find((c) => c.path === "/v1/knowledge/sources/query").body.scope, { workspace_id: "w", agent_id: "default" });
  assert.match(k.srv.calls.find((c) => c.path.startsWith("/v1/wiki/jobs")).path, /agent_id=default/);
  assert.doesNotMatch(k.srv.calls.find((c) => c.path.startsWith("/v1/wiki/pages")).path, /agent_id/);
  k.table().querySelectorAll(".v4k-seg button")[0].click(); await dom.flush();
  const t = k.table().textContent;
  assert.match(t, /확인 전 1 · 읽기 실패 1/);
  assert.match(t, /전체 3개 중 3개 표시/);
  assert.match(t, /Markdown/); assert.match(t, /JSON/);
  assert.equal(k.heads.at(-1).count, "자료 3 · 위키 5");
  // first source is selected and its detail asks for review
  assert.equal(k.detail().firstChild.dataset.label, "문서 · .md");
  assert.match(k.detail().textContent, /새 버전이 올라왔어요/);
  assert.match(k.detail().textContent, /#1A › B \/ C/);
  assert.match(k.detail().textContent, /오늘 쓸 수 있는 모델 호출을 다 썼어요/);
  assert.match(k.detail().textContent, /비밀값이 들어 있음/); assert.match(k.detail().textContent, /odd_reason/); assert.match(k.detail().textContent, /여러 번 거부했어요/);
  // review attention opens the first source needing review, then 나중에 goes to the next one
  await k.press(k.table(), "하나씩 확인하기");
  await k.press(k.detail(), "나중에");
  assert.equal(k.detail().firstChild.dataset.label, "문서 · 파일");
  assert.match(k.detail().textContent, /글을 읽지 못했어요/);
  assert.match(k.detail().textContent, /읽은 오류parse/); // the code only under 자세히
  assert.doesNotMatch(k.detail().textContent, /내 AI가 쓰기/);
  // a reviewed source shows bindings that turn off, on, and a disabled candidate is not the case here
  const rows = k.table().querySelectorAll(".v4k-row");
  rows[1].click(); await dom.flush();
  assert.match(k.detail().textContent, /확인한 사람owner/);
  await k.press(k.detail(), "끄기");
  assert.deepEqual(k.posted("/v1/knowledge/bindings/b2/state")[0].body, { scope: { workspace_id: "w", agent_id: "default" }, expected_revision: 3, status: "suspended" });
  assert.match(k.detail().textContent, /껐어요/);
  k.table().querySelectorAll(".v4k-row")[1].dispatchEvent(Object.assign(new dom.Event("keydown"), { key: "Enter" }));
  await dom.flush();
  await k.press(k.detail(), "켜기");
  assert.equal(k.posted("/v1/knowledge/bindings/b3/state")[0].body.status, "active_synthetic");
  // a reviewed source turns on for every agent with one switch, and off again
  k.table().querySelectorAll(".v4k-row")[1].click(); await dom.flush();
  assert.match(k.detail().textContent, /지금은 AI가 이 자료를 쓰지 않아요/);
  await k.press(k.detail(), "쓰게 하기");
  assert.equal(k.posted("/v1/knowledge/sources/s2/review").length, 0);
  assert.equal(k.posted("/v1/knowledge/bindings")[0].body.specialist_profile_id, "default");
  assert.equal(k.posted("/v1/knowledge/bindings/nb/state")[0].body.status, "active_synthetic");
  k.srv.db.sources[1].bindings.push(bind("b9", "default", "active_synthetic"));
  await k.press(k.detail(), "켜기");
  assert.match(k.detail().textContent, /내 모든 AI가 이 자료를 찾아 써요/);
  await k.press(k.detail(), "그만 쓰게 하기");
  assert.deepEqual(k.posted("/v1/knowledge/bindings/b9/state")[0].body, { scope: { workspace_id: "w", agent_id: "default" }, expected_revision: 3, status: "suspended" });
});

test("source actions: review, connect a specialist, index, wiki job, run now and section chips", async () => {
  const k = await setup();
  await k.start();
  const d = () => k.detail();
  // a draft source cannot turn a binding on
  const on = k.btn(d(), "켜기"); assert.equal(on.disabled, true); assert.equal(on.title, "확인한 자료만 켤 수 있어요");
  assert.equal(k.btn(d(), "위키 만들기").disabled, true);
  await k.press(d(), "확인했어요 · 내 AI가 쓰게 하기");
  assert.deepEqual(k.posted("/v1/knowledge/sources/s1/review")[0].body, { scope: { workspace_id: "w", agent_id: "default" }, expected_revision: 1, status: "active", trust_level: "reviewed" });
  assert.equal(k.posted("/v1/knowledge/bindings")[0].body.binding_key, "s1:default");
  assert.equal(k.posted("/v1/knowledge/bindings/nb/state")[0].body.status, "active_synthetic");
  assert.match(d().textContent, /이제 내 모든 AI가 이 자료를 찾아 써요/);
  d().querySelector("select").value = "listing_reviewer";
  await k.press(d(), "연결");
  assert.equal(k.posted("/v1/knowledge/bindings").at(-1).body.binding_key, "s1:listing_reviewer");
  await k.press(d(), "벡터 색인");
  assert.match(d().textContent, /색인했어요 \(새로 3 · 그대로 0 · 실패 0\)/);
  d().querySelector(".v4k-cap").value = "5000";
  k.btn(d(), "위키 만들기").disabled = false;
  assert.ok(![...d().querySelectorAll("button")].some((b) => b.textContent === "지금 실행")); // running a failed job again changes nothing: 위키 만들기 queues it anew
  Object.assign(k.srv.db.jobs[0], { status: "pending", job: { knowledge_source_id: "s1", error: "dependency_unavailable" } });
  await k.press(d(), "위키 만들기");
  assert.equal(k.posted("/v1/wiki/jobs")[0].body.max_total_tokens, 5000);
  assert.match(d().textContent, /위키를 만들고 있어요\. 다 되면 초안이 위키 탭에 나와요\./);
  assert.match(d().textContent, /아직 만들지 못했어요\. 잠시 뒤 서버가 다시 만들어요\./);
  await k.press(d(), "지금 실행"); // the job did not end as done
  assert.equal(k.posted("/v1/wiki/jobs/j1/run").length, 1);
  assert.match(d().textContent, /만들지 못했어요\. 다시 시도해 주세요\./);
  assert.doesNotMatch(d().textContent, /실행했어요/);
  // errors from the server become plain notices
  k.srv.db.sources[0].lifecycle_status = "active"; k.srv.db.sources[0].trust_level = "reviewed";
  for (const [msg, line] of [["revision_conflict", /그새 바뀌었어요/], ["nope", /다시 시도해 주세요/]]) {
    const k2 = await setup({ "/v1/knowledge/index": () => { throw new Error(msg); } });
    await k2.start();
    await k2.press(k2.detail(), "벡터 색인");
    assert.match(k2.detail().textContent, line);
  }
  // the third section chip opens the document view on that section
  d().querySelectorAll(".v4k-chunk")[2].click(); await dom.flush();
  assert.equal(k.view.views.knowledge.title(), "a.md");
  assert.match(k.view.views.knowledge.sub(), /부분 단위/);
  assert.match(k.detail().firstChild.dataset.label, /부분 #3/);
});

test("document view: sections with neighbours, versions and a test search with its receipt", async () => {
  const k = await setup();
  await k.start();
  await k.press(k.detail(), "내용 보기");
  const v = k.view.views.knowledge;
  const head = k.heads.at(-1); assert.equal(head.count, "부분 4개"); assert.equal(head.back[0], "자료 · a.md");
  assert.match(k.table().textContent, /목차4/);
  assert.match(k.table().textContent, /#1C/); // leaf of "A › B / C"
  assert.match(k.table().textContent, /부분 4개 · 제목 4개/);
  assert.equal(k.detail().firstChild.dataset.label, "부분 #1");
  assert.match(k.detail().textContent, /아직 확인 전이라/);
  assert.match(k.detail().textContent, /앞뒤 부분#2 · Intro/);
  k.detail().querySelector(".v4k-near button").click(); await dom.flush();
  assert.equal(k.detail().firstChild.dataset.label, "부분 #2");
  k.table().querySelectorAll(".v4k-row")[3].click(); await dom.flush();
  assert.equal(k.detail().firstChild.dataset.label, "부분 #4");
  await k.press(k.detail(), "확인했어요 · 내 AI가 쓰게 하기");
  assert.equal(k.posted("/v1/knowledge/sources/s1/review").length, 1);
  // versions
  k.table().querySelectorAll(".chip")[1].click(); await dom.flush();
  assert.match(k.table().textContent, /지금 버전/); assert.match(k.table().textContent, /읽기 실패/); assert.match(k.table().textContent, /00000000/);
  assert.equal(k.detail().firstChild.dataset.label, "버전 · 지금");
  assert.match(k.detail().textContent, /내용 해시hash/);
  k.table().querySelectorAll(".v4k-row")[1].click(); await dom.flush();
  assert.equal(k.detail().firstChild.dataset.label, "버전 · 예전");
  await k.press(k.detail(), "다시 올리기");
  assert.equal(k.files.length, 1);
  // search tab from a section title
  k.table().querySelectorAll(".chip")[0].click(); await dom.flush();
  await k.press(k.detail(), "이 제목으로 시험 검색");
  assert.deepEqual(k.posted("/v1/knowledge/search")[0].body, { scope: { workspace_id: "w", agent_id: "default" }, specialist_profile_id: "default", query: "Fourth", limit: 8 });
  assert.match(k.table().textContent, /chunk text/); assert.match(k.table().textContent, /a.md12 토큰/);
  assert.match(k.detail().textContent, /후보5/); assert.match(k.detail().textContent, /같은 부분1건/); assert.match(k.detail().textContent, /mystery/);
  // a typed search with another specialist
  const form = k.table().querySelector("form");
  form.querySelector("select").value = "illustrator"; dom.fire(form.querySelector("select"), "change");
  form.querySelector("input").value = "  hello ";
  dom.fire(form, "submit"); await dom.flush();
  assert.equal(k.posted("/v1/knowledge/search")[1].body.query, "hello");
  assert.equal(k.posted("/v1/knowledge/search")[1].body.specialist_profile_id, "illustrator");
  // empty query does not send
  k.table().querySelector("form input").value = ""; dom.fire(k.table().querySelector("form"), "submit"); await dom.flush();
  assert.equal(k.posted("/v1/knowledge/search").length, 2);
  assert.match(k.detail().textContent, /후보5/); // an empty query keeps the last receipt
  // head buttons in the document view
  const hb = v.head();
  assert.equal(hb.length, 1);
  hb[0].click(); assert.equal(k.files.length, 2);
  // back to sources
  k.heads.at(-1).back[1](); await dom.flush();
  assert.equal(v.title(), "지식");
  assert.equal(v.head().length, 2); // 기억 후보 만들기 · + 파일 올리기
});

test("search answers: no binding, empty receipt, invalid response and failure", async () => {
  for (const [answer, want] of [
    [{ authority: "data_only_untrusted", reason: "no_active_binding" }, /켠 자료가 없어요/],
    [{ authority: "data_only_untrusted", receipt: { candidate_count: 0, selected_count: 0, excluded_count: 0, retrieval_mode: "hybrid" } }, /맞는 부분이 없어요/],
    [{ receipt: {} }, /다시 시도해 주세요/],
    [new Error("access_denied"), /권한이 없어요/]
  ]) {
    const k = await setup({ "/v1/knowledge/search": () => { if (answer instanceof Error) throw answer; return answer; } });
    await k.start();
    await k.press(k.detail(), "내용 보기");
    k.table().querySelectorAll(".chip")[2].click(); await dom.flush();
    assert.match(k.detail().textContent, /검색하면 몇 개를/);
    const form = k.table().querySelector("form");
    form.querySelector("input").value = "q"; dom.fire(form, "submit"); await dom.flush();
    assert.match(k.table().textContent, want);
  }
});

test("document loading and errors, a source without sections and a source that vanished", async () => {
  let release;
  const k = await setup({ "/v1/knowledge/documents": (path) => (path.includes("s2") ? { items: "bad" } : new Promise((r) => { release = r; })) });
  await k.start();
  assert.match(k.detail().textContent, /불러오는 중…/);
  await k.press(k.detail(), "내용 보기");
  assert.match(k.table().textContent, /불러오는 중…/);
  assert.equal(k.detail().childNodes.length, 0);
  release({ items: [{ id: "d9", current: false, sections: [], chunk_count: 0, indexed_chunks: 0, filename: "a.md", source_version: "1234567890", created_at: T }] });
  await dom.flush();
  assert.match(k.table().textContent, /목차가 없어요. 제목 없는 글은/);
  assert.equal(k.detail().childNodes.length, 0);
  // s2: invalid documents answer
  k.heads.at(-1).back[1](); await dom.flush();
  k.table().querySelectorAll(".v4k-row")[1].click(); await dom.flush();
  assert.match(k.detail().textContent, /목차가 없어요/);
  await k.press(k.detail(), "검색에 쓰는 부분 2개 보기");
  assert.match(k.table().textContent, /문서를 불러오지 못했어요/);
  // the opened document disappears from the server list: back to sources
  k.srv.db.sources = k.srv.db.sources.filter((s) => s.id !== "s2");
  k.view.views.knowledge.head().at(-1).click();
  k.files.at(-1).files = [file("b2.txt", "x")]; dom.fire(k.files.at(-1), "change"); await dom.flush();
  k.document.body.querySelector("dialog").close("only"); await dom.flush();
  assert.equal(k.view.views.knowledge.title(), "지식");
  assert.match(k.table().textContent, /전체 2개 중 2개/);
});

test("upload: a format the server can't read (415), PDF, too large, Word, the uploader's check and a duplicate", async () => {
  const unsupported = Object.assign(new Error("unsupported_media_type"), { status: 415 });
  const k = await setup({ "/v1/knowledge/ingest": (_, body) => { if (body.filename === "x.hwp") throw unsupported;
    return body.content === "same" ? { duplicate: true, source: { id: "s2", revision: 2 } } : { source: { id: body.source_key === "a.md" ? "s1" : "new", revision: 4 } }; } });
  await k.start();
  const add = k.view.views.knowledge.head().at(-1);
  const pick = async (f, choice) => {
    add.click(); const input = k.files.at(-1); input.files = f ? [f] : []; dom.fire(input, "change"); await dom.flush();
    if (choice === undefined) return;
    const dlg = k.document.body.querySelector("dialog.v4k-ask"); assert.ok(dlg, "the uploader is asked");
    assert.match(dlg.textContent, /내 AI가 이 자료를 쓰게 할까요/);
    dlg.close(choice); await dom.flush();
  };
  await pick(null);
  assert.equal(k.posted("/v1/knowledge/ingest").length, 0);
  const bin = (name, size = 3) => ({ name, size, arrayBuffer: async () => new TextEncoder().encode("abc").buffer });
  await pick(file("big.json", "x".repeat(65 * 1024)));
  assert.match(k.table().textContent, /JSON 파일은 나누면 깨져서/);
  assert.equal(k.posted("/v1/knowledge/ingest").length, 0);
  // no size check here either: a file bigger than the old 4MB goes up whole and the server's limit decides
  await pick(bin("big.docx", 5 << 20), "only");
  assert.equal(k.posted("/v1/knowledge/ingest").at(-1).body.content_base64, "YWJj");
  // any other file goes up whole; a server without a converter answers 415, said in plain words
  await pick(bin("x.hwp"), "only");
  const hwp = k.posted("/v1/knowledge/ingest").at(-1).body;
  assert.equal(hwp.mime_type, "application/octet-stream"); assert.equal(hwp.content_base64, "YWJj");
  assert.match(k.table().textContent, /이 형식은 읽지 못해요. 서버에 변환기를 연결하지 않았어요/);
  await pick(bin("deck.pptx"), "only");
  assert.equal(k.posted("/v1/knowledge/ingest").at(-1).body.mime_type, "application/vnd.openxmlformats-officedocument.presentationml.presentation");
  await pick(bin("x.pdf"), "only");
  assert.equal(k.posted("/v1/knowledge/ingest").at(-1).body.mime_type, "application/pdf");
  const before = k.posted("/v1/knowledge/ingest").length;
  // 취소 sends nothing
  await pick(file("new.txt", "hello"), "no");
  assert.equal(k.posted("/v1/knowledge/ingest").length, before);
  // 올리기만: ingested, still waiting for a person
  await pick(file("new.txt", "hello"), "only");
  const first = k.posted("/v1/knowledge/ingest")[before].body;
  assert.equal(first.mime_type, "text/plain"); assert.equal(first.source_key, "new.txt"); assert.equal(first.expected_revision, undefined); assert.equal(first.content, "hello");
  assert.equal(k.posted("/v1/knowledge/bindings").length, 0);
  assert.match(k.table().textContent, /'쓰게 하기'를 눌러/);
  // the uploader's check: reviewed, shared with every agent and turned on
  await pick(file("a.md", "v2"), "use");
  const second = k.posted("/v1/knowledge/ingest")[before + 1].body;
  assert.equal(second.expected_revision, 1); assert.equal(second.mime_type, "text/markdown");
  assert.deepEqual(k.posted("/v1/knowledge/sources/s1/review")[0].body, { scope: { workspace_id: "w", agent_id: "default" }, expected_revision: 4, status: "active", trust_level: "reviewed" });
  assert.deepEqual(k.posted("/v1/knowledge/bindings")[0].body, { scope: { workspace_id: "w", agent_id: "default" }, binding_key: "s1:default", knowledge_source_id: "s1", specialist_profile_id: "default",
    specialist_profile_version_id: "v1", skill_id: "default.v1", trust_requirement: "reviewed", access_mode: "cite_required" });
  assert.deepEqual(k.posted("/v1/knowledge/bindings/nb/state")[0].body, { scope: { workspace_id: "w", agent_id: "default" }, expected_revision: 1, status: "active_synthetic" });
  assert.match(k.table().textContent, /이제 내 모든 AI가/);
  // a Word file travels as base64 with its own type
  await pick({ name: "guide.docx", size: 3, arrayBuffer: async () => new Uint8Array([80, 75, 3]).buffer }, "only");
  const word = k.posted("/v1/knowledge/ingest")[before + 2].body;
  assert.equal(word.mime_type, "application/vnd.openxmlformats-officedocument.wordprocessingml.document"); assert.equal(word.content_base64, "UEsD"); assert.equal(word.content, undefined);
  // the same text again on a reviewed source: no second review, only the shared switch
  await pick(file("b.txt", "same"), "use");
  assert.match(k.table().textContent, /같은 내용이에요/);
  assert.equal(k.posted("/v1/knowledge/sources/s2/review").length, 0);
  assert.equal(k.posted("/v1/knowledge/bindings")[1].body.knowledge_source_id, "s2");
  // one upload button: the side panel only says which files work
  assert.equal(dom.buttons(k.table(), "+ 파일 올리기").length, 0);
  assert.match(k.table().textContent, /올릴 수 있는 파일: Word/);
  await k.press(k.detail(), "새 버전 올리기");
  assert.equal(k.files.length, 12);
});

test("source filters, search typing, format groups and paging with a retry", async () => {
  let fail = false;
  const k = await setup({ "/v1/knowledge/sources/query": (_, body) => {
    if (fail) throw new Error("HTTP 500");
    const all = sources().filter((s) => !body.q || s.display_name.includes(body.q));
    const page = body.cursor ? all.slice(2) : all.slice(0, 2);
    return { items: page, next_cursor: body.cursor ? "" : "c2", authority: "data_only_untrusted", total: all.length };
  } });
  await k.start();
  // an older server sends no facets: 전체 falls back to the total
  assert.match(k.table().querySelector(".v4k-group").textContent, /전체모든 형식3/);
  assert.match(k.table().textContent, /전체 3개 중 2개 표시/);
  // a failing next page keeps the list and offers a retry
  fail = true;
  await k.press(k.table(), "자료 더 보기");
  assert.match(k.table().textContent, /자료를 더 불러오지 못했어요/);
  assert.match(k.table().textContent, /전체 3개 중 2개 표시/);
  fail = false;
  await k.press(k.table(), "다시 시도");
  assert.doesNotMatch(k.table().textContent, /불러오지 못했어요/);
  assert.match(k.table().textContent, /전체 3개 중 3개 표시/);
  const [status] = k.table().querySelectorAll("select");
  status.value = "실패"; dom.fire(status, "change"); await dom.flush();
  assert.equal(k.srv.calls.at(-1).body.state, "실패");
  k.table().querySelectorAll("select")[1].value = "name"; dom.fire(k.table().querySelectorAll("select")[1], "change"); await dom.flush();
  assert.equal(k.srv.calls.at(-1).body.sort, "name");
  k.table().querySelector(".v4k-group").click(); await dom.flush();
  assert.equal(k.srv.calls.at(-1).body.format, "");
  const input = k.table().querySelector("input[type=search]");
  input.value = " b. "; dom.fire(input, "input"); dom.fire(input, "input");
  await wait(300); await dom.flush();
  assert.equal(k.srv.calls.at(-1).body.q, "b.");
  assert.match(k.table().textContent, /전체 1개 중 1개/);
});

test("server states: off, error, wiki off and empty lists", async () => {
  for (const [msg, want] of [["HTTP 404", /이 서버에서는 자료 파일을 쓸 수 없어요/], ["boom", /자료를 불러오지 못했어요/]]) {
    const k = await setup({ "/v1/knowledge/sources/query": () => { throw new Error(msg); }, "/v1/wiki/pages": () => { throw new Error(msg); }, "/v1/wiki/graph": () => ({}), "/v1/wiki/jobs": () => { throw new Error("x"); } });
    await k.start();
    assert.match(k.table().textContent, want);
    assert.equal(k.heads.at(-1).count, "");
  }
  const k = await setup({ "/v1/knowledge/sources/query": () => ({ items: [], next_cursor: "", authority: "data_only_untrusted", total: 0 }), "/v1/wiki/pages": () => { throw new Error("access_denied"); } });
  await k.start();
  assert.match(k.table().textContent, /아직 올린 자료가 없어요/);
  assert.equal(k.detail().childNodes.length, 0);
  k.table().querySelectorAll(".v4k-seg button")[1].click(); await dom.flush();
  assert.match(k.table().textContent, /이 서버는 아직 위키를 지원하지 않아요/);
  const k2 = await setup({ "/v1/wiki/pages": () => ({ items: "x" }) });
  await k2.start();
  k2.table().querySelectorAll(".v4k-seg button")[1].click(); await dom.flush();
  assert.match(k2.table().textContent, /위키를 불러오지 못했어요/);
  const k3 = await setup({ "/v1/wiki/pages": () => ({ items: [] }) });
  await k3.start();
  k3.table().querySelectorAll(".v4k-seg button")[1].click(); await dom.flush();
  assert.match(k3.table().textContent, /아직 위키가 없어요/);
  // while loading the wiki tab says so; a view that is not shown does not paint
  const k4 = await setup({}, { view: "other" });
  k4.view.views.knowledge.render();
  assert.match(k4.table().textContent, /불러오는 중/);
  await dom.flush();
  assert.match(k4.table().textContent, /불러오는 중/);
});

test("remove from wiki: dry-run preview, plain confirm on an old server, error and cancel", async () => {
  const k = await setup();
  await k.start();
  await k.press(k.detail(), "위키에서 빼기");
  assert.equal(k.posted("/v1/wiki/sources/s1/remove?dry_run=1")[0].body.dry_run, true);
  assert.match(k.detail().textContent, /페이지 1쪽이 지워지고, 2쪽은 출처만/);
  await k.press(k.detail(), "취소");
  assert.doesNotMatch(k.detail().textContent, /되돌릴 수 없어요/);
  await k.press(k.detail(), "위키에서 빼기");
  dom.buttons(k.detail(), "빼기").find((b) => b.textContent === "빼기").click(); await dom.flush();
  assert.equal(k.posted("/v1/wiki/sources/s1/remove").length, 1);
  assert.match(k.detail().textContent, /뺐어요 · 지움 1 · 출처만 뺌 0 · 링크를 글자로 1 · 끝낸 작업 0/);

  let mode = "old";
  const k2 = await setup({ "/v1/wiki/sources/": (path) => {
    if (path.includes("dry_run")) { if (mode === "old") throw new Error("HTTP 404"); if (mode === "bad") return {}; throw new Error("HTTP 500"); }
    return {};
  } });
  await k2.start();
  await k2.press(k2.detail(), "위키에서 빼기");
  assert.match(k2.detail().textContent, /미리보기를 지원하지 않아요/);
  k2.confirms.answer = false;
  dom.buttons(k2.detail(), "빼기").find((b) => b.textContent === "빼기").click(); await dom.flush();
  assert.equal(k2.confirms.length, 1);
  assert.equal(k2.posted("/v1/wiki/sources/s1/remove").length, 0);
  k2.confirms.answer = true;
  dom.buttons(k2.detail(), "빼기").find((b) => b.textContent === "빼기").click(); await dom.flush();
  assert.equal(k2.posted("/v1/wiki/sources/s1/remove").length, 1);
  assert.match(k2.detail().textContent, /뺐어요 · 지움 0/);
  for (mode of ["bad", "err"]) {
    await k2.press(k2.detail(), "위키에서 빼기");
    assert.match(k2.detail().textContent, /미리 보지 못했어요/);
    await k2.press(k2.detail(), "닫기");
    assert.doesNotMatch(k2.detail().textContent, /미리 보지 못했어요/);
  }
  // while the preview is pending the card says it is counting
  let release;
  const k3 = await setup({ "/v1/wiki/sources/": () => new Promise((r) => { release = r; }) });
  await k3.start();
  await k3.press(k3.detail(), "위키에서 빼기");
  assert.match(k3.detail().textContent, /미리 세어 보는 중/);
  release({ dry_run: true }); await dom.flush();
  assert.match(k3.detail().textContent, /페이지 0쪽/);
  // switching tabs drops the pending removal
  k3.table().querySelectorAll(".v4k-seg button")[0].click(); await dom.flush();
  assert.doesNotMatch(k3.detail().textContent, /페이지 0쪽/);
});

test("wiki list: attention, chips, type and sort filters, typed search and page detail actions", async () => {
  const k = await setup();
  await k.start();
  k.table().querySelectorAll(".v4k-seg button")[1].click(); await dom.flush();
  const t = () => k.table().textContent;
  assert.match(t(), /초안 2 · 출처가 바뀐 페이지 1/);
  assert.match(t(), /거절됨/);
  assert.match(t(), /5개 중 5개 표시/);
  assert.match(t(), /AI가 만듦/); assert.match(t(), /AI가 고침/); assert.match(t(), /잠금/);
  // first page is a fresh draft
  const d = () => k.detail().textContent;
  assert.equal(k.detail().firstChild.dataset.label, "위키 · 초안");
  assert.match(d(), /AI가 새로 만든 초안이에요/);
  assert.match(d(), /개체/); assert.match(d(), /새로 만듦/);
  assert.match(d(), /나가는 2 · 들어오는 1/);
  assert.match(d(), /목록에 없는 자료/);
  // a missing [[link]] stays dim, a known one opens its page
  const ghost = k.detail().querySelector(".v4k-wlink.missing"); assert.equal(ghost.title, "아직 없는 페이지예요");
  assert.equal(k.detail().querySelector(".v4k-wchip.missing").title, "아직 없는 페이지예요");
  k.detail().querySelector(".v4k-wchip:not(.missing)").click(); await dom.flush();
  assert.match(d(), /AI가 고친 초안이에요/); assert.match(d(), /검토본 있음/);
  await k.press(k.detail(), "검토본과 비교");
  assert.match(d(), /지금 보이는 글old body/); assert.match(d(), /AI 제안new \[\[First\]\]/);
  k.detail().querySelector(".v4k-wlink").click(); await dom.flush();
  assert.match(d(), /AI가 새로 만든 초안이에요/);
  k.table().querySelectorAll(".v4k-row")[1].click(); await dom.flush();
  await k.press(k.detail(), "검토본과 비교");
  await k.press(k.detail(), "닫기");
  assert.doesNotMatch(d(), /AI 제안/);
  // approve and reject
  await k.press(k.detail(), "검토됨으로 표시");
  assert.deepEqual(k.posted("/v1/wiki/pages/p2/review")[0].body, { scope: { workspace_id: "w" }, expected_revision: 2, decision: "approve" });
  assert.match(t(), /검토됨으로 표시했어요/);
  await k.press(k.detail(), "버리기");
  assert.equal(k.posted("/v1/wiki/pages/p2/review")[1].body.decision, "reject");
  // edit, cancel, edit and save
  await k.press(k.detail(), "고치기");
  assert.equal(k.detail().querySelector("textarea").value, "new [[First]]");
  await k.press(k.detail(), "취소");
  assert.equal(k.detail().querySelector("textarea"), null);
  await k.press(k.detail(), "고치기");
  dom.input(k.detail().querySelector("input.v4s-input"), "  Renamed ");
  dom.input(k.detail().querySelector("textarea"), "fresh");
  await k.press(k.detail(), "저장하고 잠그기");
  assert.deepEqual(k.posted("/v1/wiki/pages/p2/edit")[0].body, { scope: { workspace_id: "w" }, expected_revision: 2, title: "Renamed", text: "fresh" });
  assert.match(t(), /저장했어요/);
  // lock toggle
  await k.press(k.detail(), "잠그기");
  assert.equal(k.posted("/v1/wiki/pages/p2/lock")[0].body.locked, true);
  // source button in the page detail goes back to that source
  k.detail().querySelector(".v4k-src").click(); await dom.flush();
  assert.equal(k.detail().firstChild.dataset.label, "문서 · .md");
  k.table().querySelectorAll(".v4k-seg button")[1].click(); await dom.flush();
  // chips
  const chip = (label) => dom.buttons(k.table(), label).find((b) => b.classList.contains("chip"));
  chip("잠금").click(); await dom.flush();
  assert.match(t(), /5개 중 1개 표시/);
  k.table().querySelector(".v4k-row").click(); await dom.flush();
  assert.match(d(), /잠겨 있어요/);
  await k.press(k.detail(), "잠금 풀기");
  assert.equal(k.posted("/v1/wiki/pages/p3/lock")[0].body.locked, false);
  chip("거절됨").click(); await dom.flush();
  assert.match(t(), /5개 중 1개 표시/);
  k.table().querySelector(".v4k-row").click(); await dom.flush();
  assert.equal(k.detail().firstChild.dataset.label, "위키 · 거절됨");
  assert.match(d(), /출처가 없어요/); assert.match(d(), /나가는 링크가 없어요/);
  chip("검토됨").click(); await dom.flush();
  assert.match(t(), /5개 중 2개 표시/);
  // stale page: attention row opens drafts first; a stale page asks for an edit
  const stale = k.table().querySelectorAll(".v4k-row")[1]; stale.click(); await dom.flush();
  assert.match(d(), /지워진 자료의 내용이 남아/); assert.match(d(), /지워진 자료 · gone/);
  await k.press(k.detail(), "고치기");
  assert.equal(k.detail().querySelector("textarea").value, "zzz");
  chip("전체").click(); await dom.flush();
  // type and sort selects, typed search
  const [type] = k.table().querySelectorAll("select");
  type.value = "concept"; dom.fire(type, "change"); await dom.flush();
  assert.match(t(), /5개 중 2개 표시/);
  k.table().querySelectorAll("select")[1].value = "title"; dom.fire(k.table().querySelectorAll("select")[1], "change"); await dom.flush();
  assert.deepEqual(k.table().querySelectorAll(".v4k-row .v4s-title").map((n) => n.textContent), ["Locked", "Page Two"]);
  k.table().querySelectorAll("select")[0].value = ""; dom.fire(k.table().querySelectorAll("select")[0], "change"); await dom.flush();
  const input = k.table().querySelector("input[type=search]");
  input.value = "ZZZ"; dom.fire(input, "input"); await wait(300); await dom.flush();
  assert.match(t(), /5개 중 1개 표시/);
  k.table().querySelector("input[type=search]").value = "nothing"; dom.fire(k.table().querySelector("input[type=search]"), "input"); await wait(300); await dom.flush();
  assert.match(t(), /조건에 맞는 페이지가 없어요/);
  assert.equal(k.detail().textContent.length > 0, true);
  // attention button opens a draft
  await k.press(k.table(), "하나씩 검토하기");
  assert.match(d(), /초안이에요/);
});

test("wiki attention without drafts opens a stale page; reset returns to idle and reloads", async () => {
  const k = await setup({ "/v1/wiki/pages": () => ({ items: pages().filter((p) => p.review_state !== "draft") }) });
  await k.start();
  k.table().querySelectorAll(".v4k-seg button")[1].click(); await dom.flush();
  assert.match(k.table().textContent, /출처가 바뀐 페이지 1/);
  await k.press(k.table(), "하나씩 검토하기");
  assert.match(k.detail().textContent, /지워진 자료/);
  // reset forgets the list and the next render reads the server again
  k.srv.db.sources = [];
  const before = k.srv.calls.length;
  k.view.reset();
  await k.start();
  assert.ok(k.srv.calls.length > before);
  assert.equal(k.heads.at(-1).count, "자료 0 · 위키 3");
});

test("selection is dropped when the selected source and page are gone after a reload", async () => {
  let empty = false;
  const k = await setup({
    "/v1/knowledge/sources/query": () => ({ items: empty ? [] : sources(), next_cursor: "", authority: "data_only_untrusted", total: empty ? 0 : 3 }),
    "/v1/wiki/pages": () => ({ items: empty ? [] : pages() })
  });
  await k.start();
  k.table().querySelectorAll(".v4k-seg button")[1].click(); await dom.flush();
  assert.match(k.detail().textContent, /초안이에요/);
  empty = true;
  await k.press(k.detail(), "검토됨으로 표시");
  assert.match(k.table().textContent, /아직 위키가 없어요/);
  assert.equal(k.detail().childNodes.length, 0);
  k.table().querySelectorAll(".v4k-seg button")[0].click(); await dom.flush();
  assert.match(k.table().textContent, /아직 올린 자료가 없어요/);
});

test("a busy action ignores a second click and job lines cover pending, done and result-less runs", async () => {
  let release;
  const k = await setup({
    "/v1/knowledge/index": () => new Promise((r) => { release = r; }),
    "/v1/wiki/jobs?": () => ({ items: [{ id: "j2", status: "pending", updated_at: T, job: { knowledge_source_id: "s1", error: "revision_conflict", result: { rejected: [] } } },
      { id: "j3", status: "weird", updated_at: T, job: { knowledge_source_id: "s2", error: "other" } }] }),
    "/v1/wiki/jobs/": () => { throw new Error("payload_too_large"); },
    "/v1/wiki/jobs": () => ({ duplicate: true })
  });
  await k.start();
  assert.match(k.detail().textContent, /자료가 바뀌어 멈췄어요/);
  await k.press(k.detail(), "지금 실행");
  assert.match(k.detail().textContent, /파일이 너무 커요/);
  k.btn(k.detail(), "벡터 색인").click(); await dom.flush();
  assert.equal(k.btn(k.detail(), "새 버전 올리기").disabled, true);
  const calls = k.posted("/v1/knowledge/index").length;
  // a second action while busy does nothing
  k.btn(k.detail(), "확인했어요 · 내 AI가 쓰게 하기").disabled = false;
  k.btn(k.detail(), "확인했어요 · 내 AI가 쓰게 하기").click(); await dom.flush();
  assert.equal(k.posted("/v1/knowledge/sources/s1/review").length, 0);
  release({}); await dom.flush();
  assert.equal(calls, 1);
  assert.match(k.detail().textContent, /색인했어요 \(새로 0 · 그대로 0 · 실패 0\)/);
  k.table().querySelectorAll(".v4k-row")[1].click(); await dom.flush();
  assert.match(k.detail().textContent, /weird/); assert.match(k.detail().textContent, /만들지 못했어요/);
  k.table().querySelectorAll(".v4k-row")[0].click(); await dom.flush();
  k.btn(k.detail(), "위키 만들기").disabled = false;
  await k.press(k.detail(), "위키 만들기");
  assert.match(k.detail().textContent, /이미 있어요/);
  // keyboard: space opens a row, other keys do not
  const row = k.table().querySelectorAll(".v4k-row")[2];
  row.dispatchEvent(Object.assign(new dom.Event("keydown"), { key: "x" }));
  row.dispatchEvent(Object.assign(new dom.Event("keydown"), { key: " " })); await dom.flush();
  assert.equal(k.detail().firstChild.dataset.label, "문서 · 파일");
});

test("splitText: parts stay under the byte cap, cut at blank lines, then lines, then characters", () => {
  require("./spaces.js"); require("./knowledge.js");
  const split = window.ArkismKnowledge.splitText, bytes = (x) => Buffer.byteLength(x);
  assert.deepEqual(split("short"), ["short"]);
  // paragraphs pack greedily and are never cut inside when they fit
  const para = (c) => c.repeat(40) + "\n\n";
  const parts = split(para("a") + para("b") + para("c"), 90);
  assert.deepEqual(parts, [para("a") + para("b"), para("c")]);
  // a paragraph too big for one part falls back to line ends
  const lines = "l1".repeat(20) + "\n" + "l2".repeat(20) + "\n";
  assert.deepEqual(split(lines, 50), ["l1".repeat(20) + "\n", "l2".repeat(20) + "\n"]);
  // one huge line is cut between characters, never inside a multi-byte one (한글 3 bytes, emoji 4)
  const wide = "가😀".repeat(30);
  const cut = split(wide, 20);
  assert.equal(cut.join(""), wide);
  for (const c of cut) { assert.ok(bytes(c) <= 20); assert.equal(Buffer.from(c).toString(), c); }
  // nothing is lost, only space-only parts are dropped; 64KB is the default cap
  const big = Array.from({ length: 300 }, (_, i) => `문단 ${i} ` + "내용".repeat(80)).join("\n\n");
  const def = split(big);
  assert.ok(def.length > 1);
  assert.equal(def.join(""), big);
  for (const c of def) assert.ok(bytes(c) <= 64 << 10);
  assert.deepEqual(split("a".repeat(10) + "\n\n   \n\n", 12), ["a".repeat(10) + "\n\n"]);
});

test("upload: text over 64KB goes up in parts with one progress line and a plain partial failure", async () => {
  const seen = [];
  const k = await setup({ "/v1/knowledge/ingest": (_, body) => {
    seen.push(k.table().textContent.match(/나눠서 올리는 중… \d\/\d/)?.[0]);
    if (body.content.startsWith("bad")) throw new Error("secret_detected");
    return { source: { id: "p" + body.filename, revision: 1 } };
  } });
  await k.start();
  const add = k.view.views.knowledge.head().at(-1);
  const para = (c) => c + "x".repeat((40 << 10) - c.length) + "\n\n";
  const pick = async (content, choice) => {
    add.click(); const input = k.files.at(-1); input.files = [file("big.md", content)]; dom.fire(input, "change"); await dom.flush();
    const dlg = k.document.body.querySelector("dialog.v4k-ask");
    assert.match(dlg.textContent, /64KB가 넘어서 문단 단위로 3개로 나눠 올려요/);
    dlg.close(choice); await dom.flush(); await dom.flush();
  };
  await pick(para("a") + para("b") + para("c"), "only");
  const sent = k.posted("/v1/knowledge/ingest").map((c) => c.body);
  assert.deepEqual(sent.map((b) => [b.source_key, b.filename, b.mime_type]), [1, 2, 3].map((i) => [`big (${i}／3).md`, `big (${i}／3).md`, "text/markdown"]));
  assert.deepEqual(seen, ["나눠서 올리는 중… 1/3", "나눠서 올리는 중… 2/3", "나눠서 올리는 중… 3/3"]);
  assert.match(k.table().textContent, /3개로 나눠 올렸어요. 자료를 열어 확인하고/);
  assert.equal(k.posted("/v1/knowledge/bindings").length, 0);
  // one part refused: the rest still go up and the end says which part and why
  await pick(para("a") + para("bad") + para("c"), "use");
  assert.equal(k.posted("/v1/knowledge/ingest").length, 6);
  assert.match(k.table().textContent, /3개 중 2개를 올렸어요. 못 올린 부분은 2번째예요. 비밀값이 들어 있어 받지 않았어요./);
  assert.equal(k.posted("/v1/knowledge/bindings").length, 2);
  // every part refused: one plain error, no count line
  await pick(para("bad") + para("bad") + para("bad"), "only");
  assert.match(k.table().textContent, /비밀값이 들어 있어 받지 않았어요/);
  assert.doesNotMatch(k.table().textContent, /개를 올렸어요/);
  // a new version of one source cannot be split
  await k.press(k.detail(), "새 버전 올리기");
  const input = k.files.at(-1); input.files = [file("big.md", para("a") + para("b"))]; dom.fire(input, "change"); await dom.flush();
  assert.match(k.table().textContent, /새 버전은 64KB까지/);
  assert.equal(k.document.body.querySelector("dialog.v4k-ask"), null);
});

test("file → memory candidates: upload, poll to done with delta counts, open the candidate review; stop asks first", async () => {
  let reads = 0;
  const refused = { "notes.exe": "unsupported_media_type", "slow.pdf": "upload_timeout" };
  const k = await setup({
    "/v1/files/memories/jobs/": () => (++reads < 2 ? { id: "fx", status: "running", revision: 1, job: { total: 4, next: 1 } }
      : { id: "fx", status: "done", revision: 2, job: { total: 4, next: 4, candidates_created: 3, skipped: [{}], delta: { chunks_total: 4, chunks_unchanged: 1, chunks_changed: 2, chunks_removed: 1, removed_sources: [{ locator: "chunk:4", candidate_ids: ["c9"] }] } } }),
    "/v1/files/memories/batch": (_, body) => ({ files: [Object.hasOwn(refused, body.file.name) ? { filename: body.file.name, error: refused[body.file.name] } : { filename: body.file.name, result: { job_id: "fx", status: "pending" } }] }),
    "/v1/operations/": () => ({ id: "fx", status: "cancelled" })
  });
  await k.start();
  const hb = k.view.views.knowledge.head();
  assert.equal(hb[0].textContent.trim(), "기억 후보 만들기");
  await sendFiles(k, [new File(["MZ!"], "notes.exe")]);
  assert.match(k.table().textContent, /이 형식은 읽지 못해요/, "the file's own error in plain words");
  assert.deepEqual(k.posted("/v1/files/memories/batch")[0].body.files, [{}], "an unknown type is left to the server");
  await sendFiles(k, [new File(["%PDF"], "slow.pdf")]);
  assert.match(k.table().textContent, /연결이 느리거나 끊겨서 파일을 끝까지 받지 못했어요/, "a file that did not arrive in time");
  // no size check here: a file bigger than the old 4MB goes up as bytes, and the server's limit decides
  const big = new File([new Uint8Array(5 << 20)], "plan.pdf");
  await sendFiles(k, [big]);
  assert.deepEqual(k.posted("/v1/files/memories/batch")[2].body, { scope: { workspace_id: "w" }, files: [{ mime: "application/pdf" }], file: { name: "plan.pdf", size: 5 << 20 } });
  assert.doesNotMatch(k.table().textContent, /이 형식은 읽지 못해요/, "a fresh start clears the old notice");
  await wait(1600); await dom.flush();
  assert.match(k.table().textContent, /4부분 중 1부분 읽음/);
  // stop: declined asks and sends nothing; accepted cancels at the read revision and reads the job again
  k.confirms.answer = false; await k.press(k.table(), "멈추기");
  assert.equal(k.confirms.length, 1); assert.equal(k.posted("/v1/operations/fx/cancel").length, 0);
  k.confirms.answer = true; await k.press(k.table(), "멈추기"); await dom.flush();
  assert.deepEqual(k.posted("/v1/operations/fx/cancel")[0].body, { scope: { workspace_id: "w" }, expected_revision: 1 });
  assert.match(k.table().textContent, /기억 후보 3개를 만들었어요/);
  assert.match(k.table().textContent, /전체 4 · 그대로 1 · 바뀜 2 · 빠짐 1/);
  assert.match(k.table().textContent, /빠진 부분에서 나온 기억 후보 1개는 그대로 남아 있어요/);
  await k.press(k.table(), "후보 확인하러 가기");
  assert.deepEqual(k.gone.at(-1), ["todo", "new"], "검토 opens on the new memories");
  k.view.views.knowledge.render?.(); // leaves no timer behind
});

test("file → memory candidates: a failed job resumes through its run route; an agent token gets no stop button", async () => {
  let runs = 0;
  const k = await setup({
    "/v1/files/memories/jobs/fx/run": () => { runs++; return { id: "fx", status: "done", revision: 4, job: { total: 2, next: 2, candidates_created: 2 } }; },
    "/v1/files/memories/jobs/": () => (runs ? { id: "fx", status: "done", revision: 4, job: { total: 2, next: 2, candidates_created: 2 } }
      : { id: "fx", status: "failed", revision: 2, job: { total: 2, next: 1, error: "model_budget_exceeded" } }),
    "/v1/files/memories/batch": () => ({ files: [{ filename: "plan.txt", result: { job_id: "fx", status: "running" } }] })
  }, { caps: { actions: { review_decide: false } } });
  await k.start();
  await sendFiles(k, [new File(["abc"], "plan.txt")]);
  assert.doesNotMatch(k.table().textContent, /멈추기/, "cancel is a people-only route");
  await wait(1600); await dom.flush();
  assert.match(k.table().textContent, /오늘 쓸 수 있는 모델 호출을 다 썼어요/);
  await k.press(k.table(), "이어서 하기"); await dom.flush();
  assert.equal(k.posted("/v1/files/memories/jobs/fx/run").length, 1);
  assert.match(k.table().textContent, /기억 후보 2개를 만들었어요/);
  assert.equal(dom.buttons(k.table(), "이어서 하기").length, 0);
  k.view.views.knowledge.render?.();
});

test("부분·이력 window: a source's chunks (withheld text hidden), its versions, then the extraction document's candidates and uploads", async () => {
  require("./crew-popup.js");
  const k = await setup({
    "/v1/knowledge/sources/s2/chunks": (path) => (path.includes("cursor=50") ? { items: [{ id: "c3", chunk_index: 2, hash: "h3", token_estimate: 4, status: "active", text: "third" }], total: 3, next_cursor: "" }
      : { items: [{ id: "c1", chunk_index: 0, section_path: "Intro", hash: "abcdef0123456789", token_estimate: 12, status: "active", text: "hello chunk" },
        { id: "c2", chunk_index: 1, hash: "h2", token_estimate: 8, status: "quarantined", text_withheld: true }], total: 3, next_cursor: "50", extract_document_id: "doc1" }),
    "/v1/knowledge/sources/s2/history": () => ({ items: [{ id: "d2", filename: "b.txt", current: true, chunk_count: 2, created_at: T }], total: 1, next_cursor: "" }),
    "/v1/files/memories/documents/doc1/chunks": () => ({ items: [{ locator: "chunk:1", hash: "x1", status: "extracted", candidates: [{ id: "k1", status: "candidate" }, { id: "k2", status: "approved", memory_id: "k2" }] },
      { locator: "page:2/chunk:2", hash: "x2", status: "unchanged", candidates: [] }], total: 2, next_cursor: "" }),
    "/v1/files/memories/documents/doc1/history": () => ({ items: [{ job_id: "j2", status: "done", label: "b.txt", candidates_created: 2, created_at: T,
      delta: { chunks_total: 2, chunks_unchanged: 1, chunks_changed: 1, chunks_removed: 1, removed_sources: [{ locator: "chunk:3", candidate_ids: ["k9"] }] } }], next_cursor: "" })
  });
  await k.start();
  const row = [...k.table().querySelectorAll(".v4s-row")].find((r) => r.dataset.id === "s2"); row.click(); await dom.flush();
  await k.press(k.detail(), "부분·이력 보기"); await dom.flush();
  const dlg = () => k.document.body.querySelector("dialog.v4k-parts");
  assert.ok(dlg(), "the window opens");
  let t = dlg().textContent;
  assert.match(t, /#1 · Intro/); assert.match(t, /hello chunk/); assert.match(t, /abcdef012345/); assert.doesNotMatch(t, /abcdef0123456/, "hash shortened");
  assert.match(t, /격리됨/); assert.match(t, /내용을 가렸어요/);
  assert.ok(k.srv.calls.some((c) => c.path.startsWith("/v1/knowledge/sources/s2/chunks?") && c.path.includes("limit=50")));
  await k.press(dlg(), "더 보기"); await dom.flush();
  assert.match(dlg().textContent, /third/);
  assert.equal(dom.buttons(dlg(), "더 보기").length, 0, "no next page left");
  await k.press(dlg(), "버전"); await dom.flush();
  assert.match(dlg().textContent, /지금 버전 · 부분 2개/);
  await k.press(dlg(), "부분");
  await k.press(dlg(), "이 자료로 만든 기억 후보 보기"); await dom.flush();
  t = dlg().textContent;
  assert.match(t, /#1/); assert.match(t, /2쪽/); assert.doesNotMatch(t, /chunk:/); assert.match(t, /후보 1 · 확인 대기/); assert.match(t, /후보 2 · 승인됨/); assert.match(t, /이 부분에서 만든 기억 후보가 없어요/);
  await k.press(dlg(), "올린 이력"); await dom.flush();
  t = dlg().textContent;
  assert.match(t, /끝남/); assert.match(t, /기억 후보 2개/); assert.match(t, /전체 2 · 그대로 1 · 바뀜 1 · 빠짐 1/); assert.match(t, /빠진 부분 1곳/);
  // nothing here writes: every call the window made was a GET
  assert.ok(k.srv.calls.filter((c) => c.path.includes("/chunks") || c.path.includes("/history")).every((c) => c.method === "GET"));
});

test("부분·이력 window from a finished extraction card; a failed page read can be retried", async () => {
  require("./crew-popup.js");
  let fail = true;
  const k = await setup({
    "/v1/files/memories/documents/": () => { if (fail) { fail = false; throw new Error("dependency_unavailable"); } return { items: [{ locator: "page:1", hash: "p1", status: "extracted", candidates: [] }], next_cursor: "" }; },
    "/v1/files/memories/batch": () => ({ files: [{ filename: "plan.pdf", result: { job_id: "fx", document_id: "docx1", status: "done", candidates_created: 0 } }] })
  });
  await k.start();
  await sendFiles(k, [new File(["abc"], "plan.pdf")]);
  await k.press(k.table(), "부분·이력 보기"); await dom.flush();
  const dlg = k.document.body.querySelector("dialog.v4k-parts");
  assert.match(dlg.textContent, /잠시 문제가 생겼어요/);
  await k.press(dlg, "다시 시도"); await dom.flush();
  assert.match(dlg.textContent, /page:1/);
  assert.ok(k.srv.calls.some((c) => c.path.startsWith("/v1/files/memories/documents/docx1/chunks?")));
});

test("delta: the server's counts in the screen's words", () => {
  assert.equal(window.ArkismKnowledge.delta(undefined), null);
  assert.deepEqual(window.ArkismKnowledge.delta({ chunks_total: 3, chunks_changed: 1, removed_sources: [{ candidate_ids: ["a", "b"] }, {}] }), { total: 3, unchanged: 0, changed: 1, removed: 0, left: 2 });
});

test("add window: pasted text goes to ingest with its 자세히 extras; several files go one by one with one notice", async () => {
  require("./crew-popup.js");
  let n = 0;
  const k = await setup({
    "/v1/spaces/": () => ({ config: { extraction_strategies: { meetings: {}, code: {} } } }),
    "/v1/memories/ingest": () => ({ items: [{ job_id: "ti", document_id: "dt", status: "done", candidates_created: 2 }] }),
    "/v1/files/memories/batch": (_, body) => { n++; return { files: [body.file.name === "b.txt" ? { filename: "b.txt", error: "artifact_too_large" } : { filename: body.file.name, result: { job_id: `f${n}`, status: "done", candidates_created: 1 } }] }; }
  }, { scope: { workspace_id: "w", project_id: "p" } });
  await k.start();
  k.view.views.knowledge.head()[0].click(); await dom.flush();
  const dlg = () => k.document.body.querySelector("dialog.v4k-add");
  assert.equal(k.btn(dlg(), "기억 후보 만들기").disabled, true, "nothing to send yet");
  const ta = dlg().querySelector("textarea.v4k-paste"); ta.value = "회의 메모\n둘째 줄"; dom.fire(ta, "input");
  const opts = dlg().querySelector("details.v4k-opts");
  const [tags, context] = opts.querySelectorAll("input");
  tags.value = "회의, 디자인, 회의"; dom.fire(tags, "input"); context.value = " 주간 회의 "; dom.fire(context, "input");
  const meta = opts.querySelector("textarea"); meta.value = "project=arkism\nbad line"; dom.fire(meta, "input");
  const strat = [...opts.querySelectorAll("select")].find((s) => [...s.options].some((o) => o.value === "meetings"));
  assert.ok(strat, "the space's strategies are offered"); strat.value = "meetings"; dom.fire(strat, "change");
  await k.press(dlg(), "기억 후보 만들기"); await dom.flush();
  assert.deepEqual(k.posted("/v1/memories/ingest")[0].body.items, [{ content: "회의 메모\n둘째 줄", tags: ["회의", "디자인"], context: "주간 회의", strategy: "meetings", metadata: { project: "arkism" } }]);
  assert.match(k.table().textContent, /기억 후보 2개를 만들었어요/);
  // files: two at once, a reader picked; one fails and the rest still go
  k.view.views.knowledge.head()[0].click(); await dom.flush();
  await k.press(dlg(), "파일"); await k.press(dlg(), "파일 고르기");
  const input = k.files.at(-1); assert.equal(input.multiple, true);
  input.files = [new File(["abc"], "a.md"), new File(["abc"], "b.txt")]; dom.fire(input, "change"); await dom.flush();
  const parser = [...dlg().querySelectorAll("select")].find((s) => [...s.options].some((o) => o.value === "vision"));
  parser.value = "converter"; dom.fire(parser, "change");
  await k.press(dlg(), "파일 2개로 기억 후보 만들기"); await dom.flush();
  const sent = k.posted("/v1/files/memories/batch").map((c) => c.body);
  assert.deepEqual(sent.map((b) => [b.file.name, b.parsers, b.files]), [["a.md", ["converter"], [{ mime: "text/markdown" }]], ["b.txt", ["converter"], [{ mime: "text/plain" }]]]);
  assert.match(k.table().textContent, /기억 후보 1개를 만들었어요.*2개 중 1개를 보냈어요\. 못 보낸 파일이 1개 있어요\.b\.txt · 파일이 너무 커요\./);
  await k.press(k.table(), "기억 문서 보기");
  assert.deepEqual(k.gone.at(-1), ["memories", "documents"], "each file's result is one tap away");
  await k.press(k.table(), "고쳐서 다시 하기");
  assert.deepEqual(dlg().querySelectorAll(".v4k-chunk span").map((n) => n.textContent), ["b.txt"], "only the file that did not go is offered again");
});

// A file of several parts is read as a job after it was sent; a small or refused file sent later must not hide it.
test("several files: the card follows every job to its end, tells which file stopped, and stops or resumes them", async (t) => {
  const jobs = { big: { status: "running", revision: 4, job: { total: 6, next: 1, candidates_created: 0 } }, mid: { status: "pending", revision: 1, job: {} } };
  let runs = 0, docs = 0;
  const k = await setup({ ...knowledgeOff,
    "/v1/files/memories/batch": (_, body) => { const id = body.file.name.split(".")[0]; return { files: [id === "bad" ? { error: "unsupported_media_type" } : { result: jobs[id] ? { job_id: id, status: "pending" } : { job_id: id, status: "done", candidates_created: 1 } }] }; },
    "/v1/files/memories/jobs/big/run": () => { runs++; jobs.big = { status: "done", revision: 8, job: { total: 6, next: 6, candidates_created: 5 } }; return { id: "big", ...jobs.big }; },
    "/v1/files/memories/jobs/": (path) => { const id = path.split("/").pop().split("?")[0]; return { id, ...jobs[id] }; },
    "/v1/files/memories/documents": () => { docs++; return { items: [], next_cursor: "" }; },
    "/v1/operations/mid/cancel": () => { jobs.mid = { status: "cancelled", revision: 3, job: {} }; return {}; },
    "/v1/operations/big/cancel": () => { throw new Error("revision_conflict"); } });
  t.after(() => k.view.reset()); // a failed check must not leave the poll running
  await k.start();
  const text = () => k.table().querySelector(".v4k-extract").textContent, next = async () => { await wait(1600); await dom.flush(); };
  await sendFiles(k, ["big.txt", "mid.txt", "good.txt", "bad.exe"].map((n) => new File(["abc"], n)), "파일 4개로 기억 후보 만들기");
  assert.match(text(), /big\.txt파일을 읽고 있어요….*파일 4개 중 1개를 다 읽었어요\.bad\.exe · 이 형식은 읽지 못해요/, "still reading, although the last files are through");
  assert.doesNotMatch(text(), /끝났어요|고쳐서 다시 하기|닫기/);
  assert.equal(k.table().querySelectorAll(".v4k-extract [role=alert]").length, 0, "a list drawn again by each poll is not read out each time");
  k.view.views.knowledge.head()[0].click(); await dom.flush();
  assert.match(k.document.body.querySelector("dialog.v4k-add").textContent, /끝나면 보낼 수 있어요/); k.document.body.querySelector("dialog.v4k-add").close();
  await next();
  assert.match(text(), /읽는 중.*6부분 중 1부분 읽음/);
  // stop asks every running job, each at the revision it has now; one that moved on says so and goes on
  jobs.big.revision = 5; k.confirms.answer = true; await k.press(k.table(), "멈추기"); await dom.flush();
  assert.equal(k.posted("/v1/operations/big/cancel")[0].body.expected_revision, 5);
  assert.match(text(), /mid\.txt · 멈췄어요.*그사이 작업이 바뀌었어요/);
  assert.match(text(), /멈추기/);
  // the first file fails after the last one was done
  Object.assign(k.state, { view: "memories", memTab: "documents" }); k.view.documents.draw(); await dom.flush(); const before = docs;
  jobs.big = { status: "failed", revision: 6, job: { total: 6, next: 1, candidates_created: 0, error: "model_budget_exceeded" } };
  await next();
  assert.match(text(), /끝났어요.*기억 후보 1개를 만들었어요.*4개 중 3개를 보냈어요.*big\.txt · 오늘 쓸 수 있는 모델 호출을 다 썼어요/);
  assert.ok(k.table().querySelector(".v4k-failed[role=alert]"), "a screen reader hears the end");
  assert.ok(docs > before, "기억 문서 is read again when a job ends");
  await k.press(k.table(), "이어서 하기"); await dom.flush();
  assert.equal(runs, 1); assert.match(text(), /기억 후보 6개를 만들었어요/);
  assert.doesNotMatch(text(), /big\.txt|이어서 하기/);
});

test("several files: a poll without an answer can be tried again, and a new space drops the card", async () => {
  let fail = true;
  const k = await setup({ ...knowledgeOff, "/v1/files/memories/batch": (_, body) => ({ files: [{ result: { job_id: body.file.name, status: "pending" } }] }),
    "/v1/files/memories/jobs/": (path) => { if (fail) throw new Error("dependency_unavailable"); return { id: path, status: "done", job: { candidates_created: 2 } }; } });
  await k.start();
  await sendFiles(k, [new File(["abc"], "a.txt"), new File(["abc"], "b.txt")], "파일 2개로 기억 후보 만들기");
  await wait(1600); await dom.flush();
  assert.match(k.table().textContent, /잠시 문제가 생겼어요/); assert.doesNotMatch(k.table().textContent, /기억 후보 \d개를 만들었어요/);
  fail = false; await k.press(k.table(), "다시 확인"); await dom.flush();
  assert.match(k.table().textContent, /끝났어요.*기억 후보 4개를 만들었어요.*2개 파일을 보냈어요/);
  k.state.scope = { workspace_id: "other" }; k.view.leave();
  assert.equal(k.view.importCard().hidden, true);
});

// The knowledge feature is off on a normal install; making memories from texts and files works without it.
const knowledgeOff = { "/v1/knowledge/": () => { throw new Error("access_denied"); }, "/v1/wiki/": () => { throw new Error("access_denied"); } };

test("knowledge off: the screen still shows what became of a file", async () => {
  const k = await setup({ ...knowledgeOff, "/v1/files/memories/batch": (_, body) => ({ files: [body.file.name === "bad.exe" ? { filename: "bad.exe", error: "unsupported_media_type" } : { filename: body.file.name, result: { job_id: "f1", status: "done", candidates_created: 2 } }] }) });
  await k.start();
  assert.match(k.table().textContent, /이 서버에서는 자료 파일을 쓸 수 없어요/);
  assert.deepEqual(k.view.views.knowledge.head().map((b) => b.textContent.trim()), ["기억 후보 만들기"], "no upload the server would refuse");
  await sendFiles(k, [new File(["MZ!"], "bad.exe")]);
  assert.match(k.table().textContent, /bad\.exe이 형식은 읽지 못해요/);
  assert.equal(k.table().querySelector(".v4k-extract [role=alert]")?.textContent.startsWith("이 형식은"), true, "a screen reader hears it");
  await sendFiles(k, [new File(["abc"], "good.txt")]);
  assert.match(k.table().textContent, /기억 후보 2개를 만들었어요/);
  await k.press(k.table(), "기억 문서 보기");
  assert.deepEqual(k.gone.at(-1), ["memories", "documents"]);
});

test("Memory list: the import card shows progress and errors there, and stays when the screen changes", async () => {
  require("./crew-popup.js");
  let answer = () => { throw new Error("model_not_configured"); }, reads = 0;
  const k = await setup({ ...knowledgeOff, "/v1/memories/ingest": () => answer(), "/v1/files/memories/batch": () => ({ files: [{ error: "invalid_request" }] }),
    "/v1/files/memories/jobs/": () => { if (++reads === 1) throw new Error("boom"); return { id: "j", status: "done", job: { total: 2, next: 2, candidates_created: 1 } }; } }, { view: "memories", memTab: "active" });
  const box = k.view.importCard(); k.document.body.append(box);
  assert.equal(box.hidden, true, "nothing to tell: no box over the list");
  const dlg = () => k.document.body.querySelector("dialog.v4k-add");
  k.view.openAdd(); await dom.flush();
  const paste = (text) => { const ta = dlg().querySelector("textarea.v4k-paste"); ta.value = text; dom.fire(ta, "input"); };
  paste("긴 회의 메모"); await k.press(dlg(), "기억 후보 만들기"); await dom.flush();
  assert.equal(box.hidden, false);
  assert.match(box.textContent, /긴 회의 메모서버에 기억을 뽑을 모델이 없어요/);
  // the refused text is not lost
  answer = () => { throw new Error("invalid_request"); };
  await k.press(box, "고쳐서 다시 하기");
  assert.equal(dlg().querySelector("textarea.v4k-paste").value, "긴 회의 메모");
  await k.press(dlg(), "기억 후보 만들기"); await dom.flush();
  assert.match(box.textContent, /글을 읽지 못했어요\. 너무 긴 글은 파일로 올려 주세요/, "a pasted text is not called a file");
  // files the server refuses with one code: the card says which it was
  for (const [name, bytes, want] of [["빈.txt", [], /빈 파일이에요/], ["old.txt", new Uint8Array([0xc8, 0xb8, 0xc0, 0xc7]), /UTF-8로 저장되지 않은 파일/], ["a.json", "{}", /파일을 읽지 못했어요/]]) {
    k.view.openAdd(); await dom.flush(); await k.press(dlg(), "파일"); await k.press(dlg(), "파일 고르기");
    const input = k.files.at(-1); input.files = [new File(bytes.length ? [bytes] : [], name)]; dom.fire(input, "change"); await dom.flush();
    await k.press(dlg(), "기억 후보 만들기"); await wait(20); await dom.flush();
    assert.match(box.textContent, want);
  }
  // a running job: the next text waits in its window, and leaving the screen keeps the card
  answer = () => ({ items: [{ job_id: "j", status: "running" }] });
  k.view.openAdd(); await dom.flush(); paste("다음 메모"); await k.press(dlg(), "기억 후보 만들기"); await dom.flush();
  k.view.openAdd(); await dom.flush(); paste("그다음 메모");
  assert.equal(k.btn(dlg(), "기억 후보 만들기").disabled, true);
  assert.match(dlg().textContent, /끝나면 보낼 수 있어요/);
  k.view.leave(); k.view.importCard();
  assert.match(box.textContent, /다음 메모파일을 읽고 있어요/);
  await wait(1600); await dom.flush();
  assert.match(box.textContent, /잠시 문제가 생겼어요/, "a lost poll says so");
  await k.press(box, "다시 확인"); await dom.flush();
  assert.match(box.textContent, /기억 후보 1개를 만들었어요/);
  assert.equal(k.btn(dlg(), "기억 후보 만들기").disabled, false, "the waiting window can send now");
  dlg().close?.();
  // another space, or signing out, takes the card away
  k.state.scope = { workspace_id: "other" }; k.view.leave(); k.view.importCard();
  assert.equal(box.hidden, true);
  assert.equal(k.srv.calls.some((c) => /\/v1\/(knowledge|wiki)\//.test(c.path)), false, "the Memory view asks nothing of the knowledge feature");
});

test("Memory › 기억 문서: the documents without the knowledge feature; a refused edit keeps the typed text", async () => {
  const doc = (o) => ({ id: "d1", label: "ingest", status: "done", job_id: "j1", tags: [], chunks: 1, candidates_created: 1, updated_at: T, created_at: T, ...o });
  let drawer = 0;
  const k = await setup({ ...knowledgeOff, "/v1/files/memories/documents/d1/text": (_, body) => { if (body) throw new Error("model_budget_exceeded"); return { text: "처음 글" }; }, "/v1/files/memories/documents": () => ({ items: [doc(), doc({ id: "d2", label: "a.txt" })], next_cursor: "" }) },
    { view: "memories", memTab: "documents", caps: { actions: { review_decide: true } } });
  k.ctx.openDetail = () => drawer++;
  k.view.documents.draw(); await dom.flush();
  assert.deepEqual(k.table().querySelectorAll(".v4k-row .v4s-title").map((n) => n.textContent), ["붙여넣은 글", "a.txt"], "the server's own word for a pasted text is not shown");
  k.table().querySelectorAll(".v4k-row")[0].click(); await dom.flush();
  assert.equal(drawer, 1, "a phone shows the picked document in the drawer");
  await k.press(k.detail(), "글 고치기");
  const area = k.detail().querySelector("textarea.v4k-edit"); area.value = "고친 글"; dom.fire(area, "input");
  await k.press(k.detail(), "저장하고 다시 읽기"); await dom.flush();
  assert.match(k.table().textContent, /오늘 쓸 수 있는 모델 호출을 다 썼어요/);
  assert.equal(k.detail().querySelector("textarea.v4k-edit")?.value, "고친 글");
  k.view.leave();
  assert.equal(k.srv.calls.some((c) => /\/v1\/(knowledge|wiki)\//.test(c.path)), false);
});

test("ingestExtras, docRange and deleteImpact", () => {
  const K = window.ArkismKnowledge;
  assert.deepEqual(K.ingestExtras({ tags: " ", context: "", meta: "", parser: "builtin" }, true), {});
  assert.deepEqual(K.ingestExtras({ tags: "a，b", parser: "builtin", meta: "x=1" }, false), { tags: ["a", "b"], parsers: ["builtin"] });
  assert.match(K.ingestExtras({ when: "2026-10-01T09:30" }, true).timestamp, /^2026-10-01T/);
  assert.deepEqual(K.ingestExtras({ when: "nope" }, true), {});
  assert.deepEqual(K.ingestExtras({ entities: "민수, Arkism，민수", doc: " notes ", append: true }, true), { entities: ["민수", "Arkism"], document_id: "notes", update_mode: "append" });
  assert.deepEqual(K.ingestExtras({ append: true, entities: " " }, true), {}, "append needs a document id");
  assert.deepEqual(K.ingestExtras({ doc: "d", entities: "x" }, false), {}, "the file routes take neither");
  assert.deepEqual(K.docRange({}), {});
  const r = K.docRange({ from: "2026-10-03", to: "2026-10-04" });
  assert.equal(new Date(r.from).getDate(), 3); assert.equal(new Date(r.to).getDate(), 5, "to covers the whole last day");
  assert.deepEqual(Object.keys(K.docRange({ from: "2026-10-05", to: "2026-10-01" })), ["from"], "a to before from is dropped");
  assert.equal(K.docRange({ from: "2026-10-03", by: "updated" }).time_field, "updated", "by update time");
  assert.deepEqual(K.docRange({ by: "updated" }), {}, "no date, no time field");
  assert.deepEqual(K.deleteImpact([{ candidates: [{ id: "a", status: "candidate" }, { id: "b", status: "approved" }] }, { candidates: [{ id: "a", status: "candidate" }, { id: "c", status: "rejected" }] }, {}]),
    { waiting: 1, kept: 1 });
});

test("기억 문서: list with filters, tag edits, reprocess asks first, delete counts before it deletes", async () => {
  require("./crew-popup.js");
  const docs = [{ id: "fd1", label: "plan.pdf", status: "done", job_id: "j1", tags: ["work"], chunks: 3, candidates_created: 4, updated_at: "2026-10-05T00:00:00Z", created_at: T },
    { id: "fd2", label: "memo", status: "failed", job_id: "j2", tags: [], chunks: 1, candidates_created: 0, updated_at: "2026-10-01T00:00:00Z", created_at: T }];
  const k = await setup({
    "/v1/files/memories/documents/fd1/chunks": () => ({ items: [{ candidates: [{ id: "a", status: "candidate" }, { id: "b", status: "approved", memory_id: "b" }] }], next_cursor: "", earlier_candidates: [{ id: "c", status: "candidate" }] }),
    "/v1/files/memories/documents/fd1/reprocess": () => ({ job_id: "j3", status: "done", candidates_created: 1 }),
    "/v1/files/memories/documents/fd1": (_, body) => (body.add || body.remove ? { candidates: 2, memories: 1, skipped: 0 } : { rejected: 1, kept: 1, jobs: 0 }),
    "/v1/files/memories/documents": (path) => ({ items: path.includes("tag=work") || path.includes("from=") ? [docs[0]] : docs, next_cursor: "" })
  });
  await k.start();
  k.table().querySelectorAll(".v4k-seg button")[2].click(); await dom.flush(); await dom.flush();
  const t = () => k.table().textContent, d = () => k.detail().textContent;
  assert.match(t(), /plan\.pdf/); assert.match(t(), /memo/);
  assert.equal(k.table().querySelector(".v4k-seg button.on output").textContent, "2", "the count sits on the open tab");
  // the period and the tag both ask the server
  let from = k.table().querySelector("input.v4k-date"); from.value = "2026-10-03"; dom.fire(from, "change"); await dom.flush(); await dom.flush();
  assert.ok(k.srv.calls.some((c) => c.path.startsWith("/v1/files/memories/documents?") && c.path.includes("from=")), "from goes to the server");
  assert.doesNotMatch(t(), /memo/); assert.match(t(), /문서 1개를 불러왔어요/);
  from = k.table().querySelector("input.v4k-date"); from.value = ""; dom.fire(from, "change"); await dom.flush(); await dom.flush();
  const tagSel = [...k.table().querySelectorAll("select")].find((s) => [...s.options].some((o) => o.value === "work"));
  tagSel.value = "work"; dom.fire(tagSel, "change"); await dom.flush(); await dom.flush();
  assert.ok(k.srv.calls.some((c) => c.path.startsWith("/v1/files/memories/documents?") && c.path.includes("tag=work")));
  assert.doesNotMatch(t(), /memo/);
  // the text search asks the server too (name, tags and content), with the tag still set
  const search = k.table().querySelector("input[type=search]"); search.value = "orange bar"; dom.fire(search, "input"); await wait(300); await dom.flush(); await dom.flush();
  assert.ok(k.srv.calls.some((c) => c.path.startsWith("/v1/files/memories/documents?") && c.path.includes("tag=work") && /q=orange(\+|%20)bar/.test(c.path)), "q goes to the server");
  assert.match(t(), /plan\.pdf/, "a server match shows even when its name does not contain q");
  search.value = ""; dom.fire(search, "input"); await wait(300); await dom.flush(); await dom.flush();
  // tags
  assert.equal(k.detail().firstChild.dataset.label, "기억 문서");
  k.detail().querySelector(".v4k-tag").click(); await dom.flush(); await dom.flush();
  let patch = k.srv.calls.filter((c) => c.method === "PATCH");
  assert.deepEqual(patch[0], { path: "/v1/files/memories/documents/fd1", method: "PATCH", body: { scope: { workspace_id: "w" }, remove: ["work"] } });
  const form = k.detail().querySelector("form.v4k-bind"); form.querySelector("input").value = "plan"; dom.fire(form, "submit"); await dom.flush(); await dom.flush();
  patch = k.srv.calls.filter((c) => c.method === "PATCH");
  assert.deepEqual(patch[1].body.add, ["plan"]);
  assert.match(t() + d(), /태그를 고쳤어요 · 후보 2개 · 기억 1개에도 반영/);
  // reprocess: declined sends nothing, accepted posts
  k.confirms.answer = false; await k.press(k.detail(), "다시 처리");
  assert.equal(k.posted("/v1/files/memories/documents/fd1/reprocess").length, 0);
  k.confirms.answer = true; await k.press(k.detail(), "다시 처리"); await dom.flush();
  assert.equal(k.posted("/v1/files/memories/documents/fd1/reprocess").length, 1);
  // delete: the card counts first and nothing is deleted until it is pressed
  await k.press(k.detail(), "지우기"); await dom.flush();
  assert.match(d(), /확인을 기다리는 후보 2개는 버려지고, 이미 승인한 기억 1개는 그대로 남아요/, "candidates of earlier uploads are counted");
  assert.equal(k.srv.calls.filter((c) => c.method === "DELETE").length, 0);
  k.btn(k.detail().querySelector(".v4k-card") || k.detail(), "지우기").click(); await dom.flush(); await dom.flush();
  const del = k.srv.calls.filter((c) => c.method === "DELETE");
  assert.deepEqual(del, [{ path: "/v1/files/memories/documents/fd1", method: "DELETE", body: { scope: { workspace_id: "w" } } }]);
  assert.match(t() + d(), /지웠어요 · 버린 후보 1개 · 남은 기억 1개/);
});

test("기억 문서: 글 고치기 reads the text and saves it back for a re-read; 자세히 · 문서 옮기기 sends the shown documents and a zip with the conflict choice", async () => {
  require("./crew-popup.js");
  const k = await setup({
    "/v1/files/memories/documents/fd1/text": (_, body) => (body ? { job_id: "j9", status: "done", candidates_created: 1, delta: { chunks_changed: 1 } } : { document_id: "fd1", label: "plan.pdf", text: "첫 글", chunks: 1 }),
    "/v1/files/memories/documents/export": () => ({ filename: "documents.zip", content_base64: btoa("PK") }),
    "/v1/files/memories/documents/import": () => ({ imported: 1, merged: 0, skipped: [] }),
    "/v1/files/memories/documents": () => ({ items: [{ id: "fd1", label: "plan.pdf", status: "done", tags: [], chunks: 1, candidates_created: 1, updated_at: T, created_at: T }], next_cursor: "" })
  });
  await k.start();
  k.table().querySelectorAll(".v4k-seg button")[2].click(); await dom.flush(); await dom.flush();
  await k.press(k.detail(), "글 고치기"); await dom.flush();
  const area = k.detail().querySelector("textarea.v4k-edit"); assert.equal(area.value, "첫 글");
  area.value = "고친 글"; dom.fire(area, "input");
  await k.press(k.detail(), "저장하고 다시 읽기"); await dom.flush();
  assert.deepEqual(k.srv.calls.find((c) => c.method === "PUT"), { path: "/v1/files/memories/documents/fd1/text", method: "PUT", body: { scope: { workspace_id: "w" }, text: "고친 글" } });
  await k.press(k.table(), "보이는 문서 1개 내보내기"); await dom.flush();
  assert.deepEqual(k.posted("/v1/files/memories/documents/export")[0].body.document_ids, ["fd1"]);
  assert.equal(k.saved.at(-1)[0], "documents.zip");
  const conflict = [...k.table().querySelectorAll("select")].find((s) => s.getAttribute("aria-label") === "같은 이름의 문서가 있으면");
  conflict.value = "skip"; dom.fire(conflict, "change");
  await k.press(k.table(), "zip 가져오기");
  const input = k.files.at(-1); input.files = [{ name: "d.zip", size: 2, arrayBuffer: async () => new TextEncoder().encode("PK").buffer }]; dom.fire(input, "change"); await dom.flush(); await dom.flush();
  const sent = k.posted("/v1/files/memories/documents/import")[0].body;
  assert.equal(sent.conflict, "skip"); assert.equal(sent.zip_base64, btoa("PK"));
  assert.match(k.table().textContent + k.detail().textContent, /가져왔어요 · 새 문서 1개/);
});

test("원본 파일 tab downloads a kept file; a candidate with a memory opens that memory", async () => {
  require("./crew-popup.js");
  const k = await setup({
    "/v1/files/memories/documents/fd1/chunks": () => ({ items: [{ locator: "page:1", hash: "x", status: "extracted", source: { id: "src1" }, candidates: [{ id: "c1", status: "approved", memory_id: "m1" }] }], next_cursor: "" }),
    "/v1/files/memories/documents": () => ({ items: [{ id: "fd1", label: "plan.pdf", status: "done", tags: [], chunks: 1, candidates_created: 1, updated_at: T }], next_cursor: "" }),
    "/v1/sources/src1/artifacts/a1": () => new Uint8Array([1, 2, 3]),
    "/v1/sources/src1/artifacts/a2": () => new Uint8Array([4]),
    "/v1/sources/src1/artifacts": () => ({ items: [{ id: "a1", kind: "pdf", mime: "application/pdf", bytes: 2048 }, { id: "a2", kind: "document", mime: "text/markdown", bytes: 10, filename: "회의 메모.md" }] })
  });
  await k.start();
  k.table().querySelectorAll(".v4k-seg button")[2].click(); await dom.flush(); await dom.flush();
  await k.press(k.detail(), "원본 파일"); await dom.flush(); await dom.flush();
  const dlg = () => k.document.body.querySelector("dialog.v4k-parts");
  assert.match(dlg().textContent, /application\/pdf/);
  await k.press(dlg(), "내려받기"); await dom.flush();
  assert.equal(k.saved.length, 1); assert.equal(k.saved[0][0], "a1.pdf"); assert.deepEqual([...k.saved[0][1]], [1, 2, 3]);
  assert.match(dlg().textContent, /내려받았어요/);
  // a server that knows the file's own name: shown and saved under it
  assert.match(dlg().textContent, /회의 메모\.md문서 · text\/markdown/);
  await k.press(dlg(), "내려받기"); await dom.flush(); // the one button that still says so
  assert.equal(k.saved[1][0], "회의 메모.md"); assert.deepEqual([...k.saved[1][1]], [4]);
  await k.press(dlg(), "부분"); await dom.flush();
  const chip = dlg().querySelector(".v4k-cand"); assert.ok(chip, "candidate chip");
  assert.equal(chip.title, "이 기억과 바뀐 이력 보기");
  chip.click(); await dom.flush();
  assert.deepEqual(k.opened, ["m1"], "per-fact history opens through the memory detail");
});

test("wiki folders: pick, create, move, delete with its pages; a page moves, saves as Markdown, deletes at its revision; export", async () => {
  const asked = [];
  window.askText = async (msg, value) => { asked.push([msg, value]); return asked.answer.shift(); };
  asked.answer = ["운영/배포", "운영/옛배포"];
  const k = await setup({
    "/v1/wiki/tree": () => ({ folders: [{ path: "운영", pages: 1 }, { path: "운영/배포", pages: 1 }], pages: [{ id: "p1", folder: "운영/배포" }, { id: "p2", folder: "" }] }),
    "/v1/wiki/folders": (path) => (path.includes("path=") ? { deleted: ["p1"] } : { ok: true }),
    "/v1/wiki/export": () => new Uint8Array([80, 75])
  });
  await k.start();
  k.table().querySelectorAll(".v4k-seg button")[1].click(); await dom.flush();
  const side = () => k.table().querySelector(".v4k-groups");
  assert.match(side().textContent, /전체/); assert.match(side().textContent, /운영\/배포/);
  // 운영 holds its inner folder's page too
  [...side().querySelectorAll(".v4k-group")].find((g) => g.textContent.startsWith("운영") && !g.textContent.includes("배포")).click(); await dom.flush();
  assert.equal(k.table().querySelectorAll(".v4k-row").length, 1);
  assert.equal(side().querySelector(".v4k-group.on output").textContent, "1");
  // create (pre-filled under the open folder) and move
  await k.press(side(), "+ 새 폴더"); await dom.flush();
  assert.equal(asked[0][1], "운영/");
  assert.deepEqual(k.posted("/v1/wiki/folders")[0].body, { scope: { workspace_id: "w" }, path: "운영/배포" });
  await k.press(side(), "이름 바꾸기·옮기기"); await dom.flush();
  assert.deepEqual(k.srv.calls.find((c) => c.method === "PATCH" && c.path === "/v1/wiki/folders").body, { scope: { workspace_id: "w" }, from: "운영/배포", to: "운영/옛배포" });
  // delete: a folder with pages asks with the count and goes recursive
  [...side().querySelectorAll(".v4k-group")].find((g) => g.textContent.includes("운영/배포")).click(); await dom.flush();
  await k.press(side(), "폴더 지우기"); await dom.flush();
  assert.match(k.confirms.at(-1)[1], /페이지 1쪽도 함께 지워지고/);
  const del = k.srv.calls.find((c) => c.method === "DELETE" && c.path.startsWith("/v1/wiki/folders?"));
  assert.match(del.path, /path=%EC%9A%B4%EC%98%81%2F%EB%B0%B0%ED%8F%AC/); assert.match(del.path, /recursive=true/);
  assert.match(k.table().textContent + k.detail().textContent, /지웠어요 · 페이지 1쪽/);
  // page tools on the first page
  k.table().querySelector(".v4k-row").click(); await dom.flush();
  const where = [...k.detail().querySelectorAll("select")].find((s) => [...s.options].some((o) => o.value === "운영"));
  where.value = "운영"; dom.fire(where, "change"); await dom.flush(); await dom.flush();
  const mv = k.srv.calls.find((c) => c.method === "PATCH" && c.path.startsWith("/v1/wiki/pages/"));
  assert.equal(mv.body.folder, "운영"); assert.equal(typeof mv.body.expected_revision, "number");
  await k.press(k.detail(), "Markdown으로 저장");
  assert.match(k.saved.at(-1)[0], /\.md$/); assert.equal(k.saved.at(-1)[2], "text/markdown");
  k.confirms.answer = false; await k.press(k.detail(), "페이지 지우기");
  assert.equal(k.srv.calls.filter((c) => c.method === "DELETE" && c.path.startsWith("/v1/wiki/pages/")).length, 0);
  k.confirms.answer = true; await k.press(k.detail(), "페이지 지우기"); await dom.flush();
  assert.match(k.srv.calls.find((c) => c.method === "DELETE" && c.path.startsWith("/v1/wiki/pages/")).path, /expected_revision=\d/);
  // export
  await k.press(side(), "위키 내보내기 (.zip)"); await dom.flush();
  assert.deepEqual(k.saved.at(-1).slice(0, 1), ["wiki.zip"]); assert.deepEqual([...k.saved.at(-1)[1]], [80, 75]);
  assert.match(k.table().textContent + k.detail().textContent, /위키를 내보냈어요/);
});

test("wiki: a topic placed in a folder is listed as a question page and opens its approved summary", async () => {
  const k = await setup({
    "/v1/wiki/tree": () => ({ folders: [{ path: "운영", pages: 1 }], pages: [{ id: "mm1", type: "query", title: "배포는 어떻게 해요?", folder: "운영", review_state: "approved", stale: true }] }),
    "/v1/mental-models/mm1": () => ({ id: "mm1", query: "배포는 어떻게 해요?", active: { text: "금요일엔 배포하지 않아요." } })
  });
  await k.start();
  k.table().querySelectorAll(".v4k-seg button")[1].click(); await dom.flush();
  const row = [...k.table().querySelectorAll(".v4k-row")].find((r) => r.textContent.includes("배포는 어떻게 해요?"));
  assert.ok(row, "question page row"); assert.match(row.textContent, /질문 페이지 · 근거가 바뀌었어요/);
  row.click(); await dom.flush(); await dom.flush();
  assert.match(k.detail().textContent, /금요일엔 배포하지 않아요/); assert.match(k.detail().textContent, /폴더 운영/);
  assert.equal(k.srv.calls.filter((c) => c.path.startsWith("/v1/mental-models/mm1")).length, 1);
  await k.press(k.detail(), "주제 요약에서 열기");
  assert.equal(k.state.openTopic, "mm1"); assert.deepEqual(k.gone.at(-1), ["memories", "digests"]);
});

test("add window: 자세히 builds text and picture cells in order and sends them as blocks with the document id", async () => {
  require("./crew-popup.js");
  const k = await setup({ "/v1/memories/ingest": () => ({ items: [{ job_id: "ti", status: "done", candidates_created: 1 }] }) }, { scope: { workspace_id: "w", project_id: "p" } });
  await k.start();
  k.view.views.knowledge.head()[0].click(); await dom.flush();
  const dlg = () => k.document.body.querySelector("dialog.v4k-add");
  const ta = dlg().querySelector("textarea.v4k-paste"); ta.value = "화이트보드 사진 설명"; dom.fire(ta, "input");
  const opts = () => dlg().querySelector("details.v4k-opts");
  opts().open = true; dom.fire(opts(), "toggle");
  const box = (label) => [...opts().querySelectorAll("label.v4k-field")].find((l) => l.textContent.includes(label)).querySelector("input");
  const ents = box("이 글에 나오는 이름"); ents.value = "민수"; dom.fire(ents, "input");
  const doc = box("문서 ID"); doc.value = "board"; dom.fire(doc, "input");
  const cb = opts().querySelector(".v4k-check input"); cb.checked = true; dom.fire(cb, "change");
  await k.press(opts(), "+ 그림");
  k.files.at(-1).files = [new File(["x"], "notes.gif")]; dom.fire(k.files.at(-1), "change"); await dom.flush();
  assert.match(opts().textContent, /PNG·JPEG·WebP 그림만/);
  await k.press(opts(), "+ 그림");
  k.files.at(-1).files = [new File(["abc"], "board.png")]; dom.fire(k.files.at(-1), "change"); await dom.flush();
  await k.press(opts(), "+ 글 칸");
  const cell = opts().querySelector(".v4k-block textarea"); cell.value = "사진 아래 메모"; dom.fire(cell, "input");
  await k.press(opts(), "+ 글 칸"); // an empty cell is left out
  assert.ok(opts().open, "자세히 stays open while cells are added");
  await k.press(dlg(), "기억 후보 만들기"); await dom.flush();
  assert.deepEqual(k.posted("/v1/memories/ingest")[0].body.items, [{ blocks: [{ type: "text", text: "화이트보드 사진 설명" }, { type: "image", mime: "image/png", content_base64: "YWJj" }, { type: "text", text: "사진 아래 메모" }],
    entities: ["민수"], document_id: "board", update_mode: "append" }]);
});

// The way in from 검토: a server that builds a wiki from memories has the knowledge files off, and its drafts still need a person.
const memoryPages = () => [
  { id: "w1", slug: "orbit", type: "entity", review_state: "reviewed", revision: 3, updated_at: "2026-10-23", knowledge_source_ids: [], memory_ids: ["m1"], reviewed: { title: "Orbit", text: "Orbit.", links: [], citations: ["m1"] } },
  { id: "w2", slug: "stripe", type: "entity", review_state: "draft", revision: 1, updated_at: "2026-10-22", knowledge_source_ids: [], memory_ids: ["m2", "m1"], last_merge: "create",
    draft: { title: "Stripe", text: "Stripe takes the payments of [[Orbit]]. [mem:m2] It is new. [mem:m1] [mem:other]", links: ["orbit"], citations: ["m2", "m1"] } }
];
const filesOff = { "/v1/knowledge/": () => { throw new Error("access_denied"); }, "/v1/wiki/pages?": () => ({ items: memoryPages() }), "/v1/wiki/graph": () => ({ links: [] }), "/v1/wiki/jobs?": () => { throw new Error("access_denied"); } };

test("a waiting wiki draft opens and is approved while knowledge files are off", async () => {
  const k = await setup(filesOff, { data: { memories: [{ id: "m1", text: "Orbit은 결제 서비스예요" }] } });
  await k.start("");
  assert.equal(k.table().querySelector(".v4k-seg button.on").textContent, "위키2");
  assert.equal(k.heads.at(-1).count, "위키 2");
  assert.equal(k.table().querySelector(".v4k-row.selected .v4s-title").textContent, "Stripe", "the draft, not the page changed last");
  assert.equal(k.detail().firstChild.dataset.label, "위키 · 초안");
  assert.deepEqual(k.view.views.knowledge.head().map((b) => b.textContent.trim()), ["기억 후보 만들기"], "no upload the server would refuse");
  // the memories a draft was built from are its sources: numbered in the text, listed and opened below it
  const d = () => k.detail().textContent;
  assert.match(d(), /payments of \[\[Orbit\]\]\. \[1\] It is new\. \[2\] \[mem:other\]/);
  assert.match(d(), /출처2/); assert.match(d(), /\[1\] m2기억\[2\] Orbit은 결제 서비스예요기억/); assert.doesNotMatch(d(), /출처가 없어요/);
  assert.match(k.table().textContent, /링크 1 · 출처 2/);
  k.btn(k.detail(), "[2]").click(); assert.deepEqual(k.opened, ["m1"]);
  await k.press(k.detail(), "검토됨으로 표시");
  assert.deepEqual(k.posted("/v1/wiki/pages/w2/review")[0].body, { scope: { workspace_id: "w" }, expected_revision: 1, decision: "approve" });
  assert.match(k.table().textContent, /검토됨으로 표시했어요/);
  assert.equal(k.state.knowledgeChanged, 1, "검토 counts what waits again");
  // only the files tab says that files are off, and it leads to what works
  k.table().querySelectorAll(".v4k-seg button")[0].click(); await dom.flush();
  assert.match(k.table().textContent, /이 서버에서는 자료 파일을 쓸 수 없어요/); assert.equal(k.detail().childNodes.length, 0);
  await k.press(k.table(), "기억 문서 보기");
  assert.deepEqual(k.gone.at(-1), ["memories", "documents"]);
});

test("the screen opens where something waits, also after an old filter and on the next visit", async () => {
  // nothing waits: the files, or the wiki where the server has no files
  const none = () => ({ items: memoryPages().slice(0, 1) });
  const k = await setup({ "/v1/wiki/pages?": none });
  await k.start("");
  assert.match(k.table().querySelector(".v4k-seg button.on").textContent, /^자료/);
  const k2 = await setup({ ...filesOff, "/v1/wiki/pages?": () => ({ items: [] }) });
  await k2.start("");
  assert.match(k2.table().querySelector(".v4k-seg button.on").textContent, /^위키/);
  assert.match(k2.table().textContent, /아직 위키가 없어요\./); assert.doesNotMatch(k2.table().textContent, /자료 상세에서/, "there are no files to build from");
  // a filter from the last visit does not hide the draft, and a chosen tab stays until the screen is left
  const k3 = await setup(filesOff);
  await k3.start("");
  dom.buttons(k3.table(), "잠금").find((b) => b.classList.contains("chip")).click(); await dom.flush();
  assert.match(k3.table().textContent, /조건에 맞는 페이지가 없어요/);
  k3.table().querySelectorAll(".v4k-seg button")[2].click(); await dom.flush();
  await k3.start(""); assert.match(k3.table().querySelector(".v4k-seg button.on").textContent, /^기억 문서/);
  k3.view.leave();
  await k3.start("");
  assert.equal(k3.table().querySelector(".v4k-row.selected .v4s-title").textContent, "Stripe");
  // a wiki that did not load can be asked again without losing the screen
  let fail = true;
  const k4 = await setup({ ...filesOff, "/v1/wiki/pages?": () => { if (fail) throw new Error("boom"); return { items: memoryPages() }; } });
  await k4.start("위키");
  assert.match(k4.table().textContent, /위키를 불러오지 못했어요/);
  fail = false; await k4.press(k4.table(), "다시 시도");
  assert.match(k4.table().textContent, /Stripe/);
});

test("검토: the 지식 row asks for the files under their agent name and counts again after a decision", async () => {
  dom.install(); require("./home-checks.js");
  const asked = [], state = { scope: { workspace_id: "w" }, data: {} };
  let drafts = 2;
  const checks = window.ArkismHomeChecks({ state, render: () => {}, count: (list) => ({ text: String(list.length), min: list.length }), query: (o = {}) => new URLSearchParams({ workspace_id: "w", ...o }).toString(),
    request: async (path) => { asked.push(path); return { items: path.startsWith("/v1/wiki/") ? Array.from({ length: drafts }, () => ({ review_state: "draft" })) : [{ lifecycle_status: "draft" }] }; } });
  const parts = async () => { checks.knowledgeRow(1); await dom.flush(); return checks.knowledgeRow(1)[2].map((p) => p.label); };
  assert.deepEqual(await parts(), ["위키 초안 2", "검토 대기 자료 1"]);
  assert.match(asked.find((p) => p.startsWith("/v1/knowledge/sources")), /agent_id=default/);
  drafts = 1;
  assert.deepEqual(await parts(), ["위키 초안 2", "검토 대기 자료 1"], "drawn again without asking again");
  state.knowledgeChanged = 1;
  assert.deepEqual(await parts(), ["위키 초안 1", "검토 대기 자료 1"]);
});

test("a wiki cannot be built on a server without a model, and the page says so", async () => {
  const k = await setup({ "/v1/wiki/jobs?": () => ({ items: [{ id: "j1", status: "pending", updated_at: T, job: { knowledge_source_id: "s1" } }] }), "/v1/wiki/jobs": () => { throw new Error("model_not_configured"); } });
  await k.start();
  for (const name of ["위키 만들기", "지금 실행"]) {
    k.btn(k.detail(), name).disabled = false;
    await k.press(k.detail(), name);
    assert.match(k.detail().textContent, /이 서버에는 글을 쓸 모델이 없어서 위키를 만들 수 없어요\./, name);
  }
});

test("a wiki page that could not be saved stays in the editor with what the person wrote and why", async () => {
  const list = memoryPages(), fails = [];
  let down = false;
  const k = await setup({ ...filesOff, "/v1/wiki/pages?": () => { if (down) throw new Error("Failed to fetch"); return { items: structuredClone(list) }; },
    "/v1/wiki/pages/w2/edit": () => { const e = fails.shift(); if (e) throw Object.assign(new Error(e.code), e); return {}; } });
  const d = () => k.detail().textContent, area = () => k.detail().querySelector("textarea"), title = () => k.detail().querySelector("input.v4s-input");
  const save = async (e) => { fails.push(e); await k.press(k.detail(), "저장하고 잠그기"); await dom.flush(); };
  const alerts = () => k.detail().querySelectorAll("p").filter((n) => n.getAttribute("role") === "alert").map((n) => n.textContent);
  await k.start("");
  await k.press(k.detail(), "고치기");
  assert.match(d(), /제목은 띄어쓰기·대소문자·문장 부호만 바꿀 수 있어요/); assert.deepEqual(alerts(), []);
  dom.input(title(), "Another name"); dom.input(area(), "내가 쓴 글");
  // the reason stands at its field, not above the list
  await save({ code: "invalid_request", detail: "title: only its spacing may change" });
  assert.equal(title().value, "Another name"); assert.equal(area().value, "내가 쓴 글");
  assert.deepEqual(alerts(), ["이 제목으로는 바꿀 수 없어요. 띄어쓰기·대소문자·문장 부호만 바꿀 수 있어요."]);
  assert.doesNotMatch(k.table().textContent, /파일을 읽지 못했어요/);
  await save({ code: "invalid_request", detail: "text: 1 to 16384 bytes" });
  assert.deepEqual(alerts(), ["글이 비어 있거나 너무 길어요 (16KB까지)."]);
  await save({ code: "secret_detected" });
  assert.deepEqual(alerts(), ["비밀값이 들어 있어 받지 않았어요."]);
  // a server that does not say why, and pressing 고치기 again
  await save({ code: "invalid_request" });
  assert.deepEqual(alerts(), ["저장하지 못했어요. 쓰던 글은 그대로 있어요. 다시 저장해 주세요."]);
  await k.press(k.detail(), "고치기");
  assert.equal(area().value, "내가 쓴 글");
  // a lost connection: neither the save nor the list arrives
  down = true; await save({ code: "Failed to fetch" }); down = false;
  assert.equal(area().value, "내가 쓴 글"); assert.equal(alerts().length, 1);
  // changed elsewhere: the page as it is now stands below, and only a save after seeing it replaces it
  Object.assign(list.find((p) => p.id === "w2"), { revision: 5, draft: { title: "Stripe", text: "newer words", links: [] } });
  await save({ code: "revision_conflict" });
  assert.equal(area().value, "내가 쓴 글");
  assert.deepEqual(alerts(), ["그새 이 페이지가 바뀌었어요. 쓰던 글은 그대로 있어요."]);
  assert.match(d(), /지금 저장된 글.*다시 저장하면 이 글이 내 글로 바뀌어요\.newer words/);
  await save(null);
  const sent = k.posted("/v1/wiki/pages/w2/edit").map((c) => c.body);
  assert.deepEqual(sent.map((b) => b.expected_revision), [1, 1, 1, 1, 1, 1, 5]);
  assert.equal(sent.at(-1).text, "내가 쓴 글");
  assert.ok(!area(), "the editor closes once the server has the text"); assert.match(k.table().textContent, /저장했어요/);
  // deleted meanwhile: the words can still be copied
  await k.press(k.detail(), "고치기"); dom.input(area(), "더 쓴 글");
  list.find((p) => p.id === "w2").review_state = "deleted";
  await save({ code: "revision_conflict" });
  assert.equal(area().value, "더 쓴 글"); assert.match(alerts()[0], /지워졌어요/);
  assert.equal(k.btn(k.detail(), "저장하고 잠그기").disabled, true); assert.equal(k.btn(k.detail(), "취소").disabled, false);
});
