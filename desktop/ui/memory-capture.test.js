// Execute the actual dialog and restore handlers with a small DOM/API stand-in.
const test = require("node:test");
const assert = require("node:assert/strict");
const moduleTask = import("./modules/memoryDetail.mjs");

async function setup(item, reviewFails = "", held = {}) {
  const notices = [], captures = [], reviews = [], gone = [];
  let reloads = 0;
  function el(tag, className, text) {
    return {tag, className, text, children: [], listeners: {},
      append(...children) { this.children.push(...children); },
      addEventListener(name, fn) { this.listeners[name] = fn; },
      close() { this.closed = true; }, showModal() {}, remove() {}};
  }
  const body = el("body");
  const context = { state: {selected: "before", scope: {}},
    el, button: (text, cls) => el("button", cls, text),
    notice: text => notices.push(text),
    query: () => "q",
    request: async (route, options) => {
      if (route.endsWith("/review")) {
        const body = JSON.parse(options.body);
        if (reviewFails || held.conflict_id && !body.conflict) throw Object.assign(new Error(reviewFails || "revision_conflict"), {status: 409});
        reviews.push(body); return {};
      }
      if (route.startsWith("/v1/memory_relations/")) return {id: "k1", revision: 5, relations: [{collection: "memories", id: "m1", revision: 4}, {collection: "memory_candidates", id: "c1", revision: 3}]};
      if (!options) return {id: "c1", revision: 3, ...held};
      captures.push(JSON.parse(options.body)); return {items: [item]};
    },
    reloadMemories: async () => { reloads++; },
    go: (...to) => gone.push(to), render() {}, openDetail() {}
  };
  globalThis.document = {body, querySelectorAll: () => []};
  globalThis.window = {ArkismMemoryEvaluation: {reviewPayload: (id, payload) => ({...payload, operation_id: "op"})}};
  globalThis.ask = async () => true;
  const { createMemoryDetail } = await moduleTask, { createMemoryList } = await import("./modules/memoryList.mjs");
  context.reviewConflict = createMemoryList(context).reviewConflict;
  Object.assign(context, createMemoryDetail(context));
  return {context, body, notices, captures, reviews, gone, reloads: () => reloads};
}

for (const [name, item, expected] of [
  ["accepted", {status: "accepted", memory_id: "m1"}, "saved"],
  ["candidate", {status: "candidate", candidate_id: "c1"}, "approved"],
  ["merged candidate", {status: "merged", candidate_id: "c1"}, "duplicate"],
  ["merged source without candidate", {status: "merged", reason: "duplicate_source"}, "duplicate"]
]) {
  test("manual Add reports " + name + " accurately", async () => {
    const h = await setup(item);
    h.context.openMemoryFix(null);
    const dialog = h.body.children[0], form = dialog.children[0];
    form.children[1].children[0].children[0].value = "a lasting preference";
    form.children[1].children[1].children[0].value = "user";
    await form.listeners.submit({submitter: {value: "ok"}, preventDefault() {}});
    assert.equal(h.captures.length, 1);
    assert.equal(h.captures[0].claims[0].text, "a lasting preference");
    assert.equal(dialog.closed, true);
    assert.equal(h.reloads(), 1);
    assert.equal(h.context.state.selected, null);
    const notice = h.notices[0];
    if (expected === "saved" || expected === "approved") assert.equal(notice, "저장했어요.");
    if (expected === "approved") assert.deepEqual(h.reviews, [{scope: {}, expected_revision: 3, action: "approve"}]);
    if (expected === "pending") assert.match(notice, /^검토 대기에/);
    if (expected === "duplicate") assert.match(notice, /^이미 수집한/);
  });

  test("restore reports " + name + " accurately", async () => {
    const h = await setup(item), memory = {id: "m1", revision: 2, text: "current", kind: "user"};
    await h.context.revertMemory(memory, "previous", {});
    assert.equal(h.captures.length, 1);
    assert.deepEqual(h.captures[0].claims[0].supersedes, {collection: "memories", id: memory.id, revision: memory.revision});
    assert.equal(h.reloads(), 1);
    const notice = h.notices[0];
    if (expected === "saved" || expected === "approved") assert.equal(notice, "이전 내용으로 되돌렸어요.");
    if (expected === "pending") assert.match(notice, /^검토 대기에/);
    if (expected === "duplicate") assert.match(notice, /^이미 수집한/);
  });
}

test("a refused approval leaves the fix waiting and says so", async () => {
  const h = await setup({status: "candidate", candidate_id: "c1"}, "access_denied");
  await h.context.revertMemory({id: "m1", revision: 2, text: "current", kind: "user"}, "previous", {});
  assert.match(h.notices[0], /^검토 대기에/);
  const failed = await setup({status: "candidate", candidate_id: "c1"}, "database_unavailable");
  await failed.context.revertMemory({id: "m1", revision: 2, text: "current", kind: "user"}, "previous", {});
  assert.match(failed.notices[0], /^바로 저장하지 못했어요 \(database_unavailable\).*확인해 주세요/);
});

// The server holds a correction against the memory it corrects and refuses a plain approval of it.
for (const [name, item] of [
  ["a fix", {status: "candidate", reason: "conflict_review", candidate_id: "c1"}],
  ["a fix an agent already proposed", {status: "merged", reason: "duplicate_claim", candidate_id: "c1"}]
]) test(name + " replaces the memory it corrects", async () => {
  const h = await setup(item, "", {status: "conflicted", conflict_id: "k1"});
  await h.context.revertMemory({id: "m1", revision: 2, text: "current", kind: "user"}, "previous", {});
  assert.equal(h.notices[0], "이전 내용으로 되돌렸어요.");
  assert.equal(h.reviews.length, 1);
  assert.equal(h.reviews[0].action, "approve"); assert.ok(h.reviews[0].operation_id);
  assert.deepEqual(h.reviews[0].conflict, {id: "k1", expected_revision: 5, memory: {collection: "memories", id: "m1", revision: 4}, resolution: "replace_old", reason: "Arkism 앱에서 사용자가 선택"});
});

test("the window that opened a fix is told once it is saved, not when it is refused", async () => {
  for (const [item, want] of [[{status: "accepted", memory_id: "m2"}, 1], [{status: "rejected", reason: "secret_detected"}, 0]]) {
    const h = await setup(item); let saved = 0;
    h.context.openMemoryFix({id: "m1", revision: 2, text: "old", kind: "user"}, () => { saved++; });
    const form = h.body.children[0].children[0];
    form.children[1].children[0].children[0].value = "new";
    await form.listeners.submit({submitter: {value: "ok"}, preventDefault() {}});
    assert.equal(saved, want);
  }
});

test("a fix never replaces a memory other than the one it corrects", async () => {
  const h = await setup({status: "candidate", candidate_id: "c1"}, "", {status: "conflicted", conflict_id: "k1"});
  await h.context.revertMemory({id: "other", revision: 2, text: "current", kind: "user"}, "previous", {});
  assert.equal(h.reviews.length, 0);
  assert.match(h.notices[0], /^바로 저장하지 못했어요/);
  // a new memory that differs from an existing one waits for the person's choice
  const add = await setup({status: "candidate", candidate_id: "c1"}, "", {status: "conflicted", conflict_id: "k1"});
  add.context.openMemoryFix(null);
  const form = add.body.children[0].children[0];
  form.children[1].children[0].children[0].value = "new"; form.children[1].children[1].children[0].value = "user";
  await form.listeners.submit({submitter: {value: "ok"}, preventDefault() {}});
  assert.equal(add.reviews.length, 0);
  assert.match(add.notices[0], /^검토 대기에/);
});

test("a memory with a waiting correction opens that choice instead of taking a second fix", async () => {
  const h = await setup({}), memory = {id: "m1", revision: 3, text: "current", kind: "user", conflict_id: "k1"};
  h.context.state.data = {conflicted: [{id: "c9", conflict_id: "k1"}]};
  h.context.openMemoryFix(memory);
  await h.context.revertMemory(memory, "previous", {});
  assert.equal(h.captures.length, 0); assert.equal(h.body.children.length, 0);
  assert.deepEqual(h.gone, [["memories", "conflicted"], ["memories", "conflicted"]]);
  assert.equal(h.context.state.selected, "c9");
  assert.match(h.notices[0], /먼저 정할 내용이 있어요/);
});

test("a text over the server's size and a used-up daily limit are explained, and the typed text stays", async () => {
  const submit = async (h, text) => {
    h.context.openMemoryFix(null);
    const dialog = h.body.children.at(-1), form = dialog.children[0];
    form.children[1].children[0].children[0].value = text; form.children[1].children[1].children[0].value = "user";
    await form.listeners.submit({submitter: {value: "ok"}, preventDefault() {}});
    return dialog;
  };
  const h = await setup({status: "rejected", reason: "candidate_daily_limit"});
  assert.equal((await submit(h, "가".repeat(4001))).closed, undefined);
  assert.equal(h.captures.length, 0);
  assert.match(h.notices[0], /^글이 너무 길어요\. 지금 4,001자인데 4,000자까지/);
  assert.equal((await submit(h, "가".repeat(4000))).closed, undefined, "the server counts characters, not bytes");
  assert.equal(h.captures.length, 1);
  assert.match(h.notices[1], /^오늘 받을 수 있는 새 기억 수를 다 썼어요\. .+부터 다시 저장할 수 있어요\.$/);
  await h.context.revertMemory({id: "m1", revision: 2, text: "current", kind: "user"}, "previous", {});
  assert.match(h.notices[2], /^오늘 받을 수 있는/);
});

test("a refused memory says why in words, or which field is wrong", async () => {
  for (const [item, said] of [[{reason: "private_content"}, "저장하지 못했어요 (<private> 표시가 들어 있어요)."], [{reason: "invalid_claim", detail: "text: empty"}, "저장하지 못했어요 (text: empty)."]]) {
    const h = await setup({status: "rejected", ...item});
    h.context.openMemoryFix(null);
    const form = h.body.children.at(-1).children[0];
    form.children[1].children[0].children[0].value = "글"; form.children[1].children[1].children[0].value = "user";
    await form.listeners.submit({submitter: {value: "ok"}, preventDefault() {}});
    assert.equal(h.notices[0], said);
  }
});
