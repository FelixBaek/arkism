// Execute the actual dialog and restore handlers with a small DOM/API stand-in.
const test = require("node:test");
const assert = require("node:assert/strict");
const moduleTask = import("./modules/memoryDetail.mjs");

async function setup(item, reviewFails = "", held = {}, extra = {}) {
  const notices = [], captures = [], reviews = [], gone = [];
  let reloads = 0;
  function el(tag, className, text) {
    return {tag, className, text, children: [], listeners: {},
      append(...children) { this.children.push(...children); },
      addEventListener(name, fn) { this.listeners[name] = fn; },
      setCustomValidity(message) { this.validity = message; }, reportValidity() {},
      close() { this.closed = true; }, showModal() {}, remove() {}};
  }
  const body = el("body");
  const context = { state: {selected: "before", scope: {}, caps: {actions: {review_decide: true}}, data: {conflicted: [], candidates: []}},
    el, button: (text, cls, icon, onClick) => Object.assign(el("button", cls, text), {onClick}), kindLabel: kind => kind,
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
    go: (...to) => gone.push(to), ...extra
  };
  globalThis.document = {body, querySelectorAll: () => []};
  const asked = [];
  globalThis.window = {ArkismMemoryEvaluation: {reviewPayload: (id, payload) => ({...payload, operation_id: "op"})}};
  globalThis.ask = async (question) => { asked.push(question); return extra.answer ?? true; };
  const { createMemoryDetail } = await moduleTask, { createMemoryList } = await import("./modules/memoryList.mjs");
  context.reviewConflict = createMemoryList(context).reviewConflict;
  Object.assign(context, createMemoryDetail(context));
  return {context, body, notices, captures, reviews, gone, asked, reloads: () => reloads};
}
// The open 고치기 · 직접 추가 window: its text, its kind and its 저장.
function open(h, m = null) {
  h.context.openMemoryFix(m);
  const dialog = h.body.children.at(-1), form = dialog.children[0], [text, kind] = form.children[1].children.map(label => label.children[0]);
  let kept = false;
  const submit = async (value) => { if (value !== undefined) text.value = value; kept = false; await form.listeners.submit({submitter: {value: "ok"}, preventDefault() { kept = true; }}); return kept; };
  const escape = async () => { kept = false; dialog.listeners.cancel({preventDefault() { kept = true; }}); await new Promise(setImmediate); return kept; };
  return {dialog, form, text, kind, submit, escape};
}

for (const [name, item, expected] of [
  ["accepted", {status: "accepted", memory_id: "m1"}, "saved"],
  ["candidate", {status: "candidate", candidate_id: "c1"}, "approved"],
  ["merged candidate", {status: "merged", candidate_id: "c1"}, "duplicate"],
  ["merged source without candidate", {status: "merged", reason: "duplicate_source"}, "duplicate"]
]) {
  test("manual Add reports " + name + " accurately", async () => {
    const h = await setup(item), {dialog, kind, submit} = open(h);
    kind.value = "user";
    await submit("a lasting preference");
    assert.equal(h.captures.length, 1);
    assert.equal(h.captures[0].claims[0].text, "a lasting preference");
    assert.equal(dialog.closed, true);
    assert.equal(h.reloads(), 1);
    assert.equal(h.context.state.selected, null);
    const notice = h.notices[0];
    if (expected === "saved" || expected === "approved") assert.equal(notice, "저장했어요.");
    if (expected === "approved") assert.deepEqual(h.reviews, [{scope: {}, expected_revision: 3, action: "approve"}]);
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
    if (expected === "duplicate") assert.match(notice, /^이미 수집한/);
  });
}

test("a refused approval leaves the fix waiting and says so", async () => {
  const h = await setup({status: "candidate", candidate_id: "c1"}, "access_denied");
  await h.context.revertMemory({id: "m1", revision: 2, text: "current", kind: "user"}, "previous", {});
  assert.equal(h.notices[0], "검토에 올렸어요. 거기서 저장해야 반영돼요.");
  const failed = await setup({status: "candidate", candidate_id: "c1"}, "database_unavailable");
  await failed.context.revertMemory({id: "m1", revision: 2, text: "current", kind: "user"}, "previous", {});
  assert.match(failed.notices[0], /^바로 저장하지 못했어요 \(database_unavailable\)\. 쓴 글은 검토에 있어요/);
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
    assert.equal(await h.context.fixMemory({id: "m1", revision: 2, text: "old", kind: "user"}, "new"), want === 1, "고치기 on a review card is told the same");
  }
});

test("a fix never replaces a memory other than the one it corrects", async () => {
  const h = await setup({status: "candidate", candidate_id: "c1"}, "", {status: "conflicted", conflict_id: "k1"});
  await h.context.revertMemory({id: "other", revision: 2, text: "current", kind: "user"}, "previous", {});
  assert.equal(h.reviews.length, 0);
  assert.match(h.notices[0], /^바로 저장하지 못했어요/);
  // a new memory that differs from an existing one waits for the person's choice
  const add = await setup({status: "candidate", candidate_id: "c1"}, "", {status: "conflicted", conflict_id: "k1"});
  await open(add).submit("new");
  assert.equal(add.reviews.length, 0);
  assert.match(add.notices[0], /^검토에 올렸어요/);
});

test("a memory with a waiting correction opens that choice instead of taking a second fix", async () => {
  const h = await setup({}), memory = {id: "m1", revision: 3, text: "current", kind: "user", conflict_id: "k1"};
  const waiting = {id: "c9", conflict_id: "k1"};
  h.context.state.data = {conflicted: [waiting], candidates: []};
  h.context.openMemoryFix(memory);
  await h.context.revertMemory(memory, "previous", {});
  assert.equal(await h.context.fixMemory(memory, "previous"), false);
  assert.equal(h.captures.length, 0); assert.equal(h.body.children.length, 0);
  assert.deepEqual(h.gone, Array(3).fill(["todo", "conflict", waiting]));
  assert.match(h.notices[0], /먼저 정할 내용이 있어요/);
});

test("a text over the server's size and a used-up daily limit are explained, and the typed text stays", async () => {
  const submit = async (h, text) => { const window = open(h); await window.submit(text); return window.dialog; };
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
    await open(h).submit("글");
    assert.equal(h.notices[0], said);
  }
});

test("직접 추가 offers every kind a person can save; a fix keeps the memory's own", async () => {
  const h = await setup({status: "accepted", memory_id: "m2"});
  const add = open(h);
  assert.deepEqual(add.kind.children.map(o => o.value), ["user", "procedural", "decision", "lesson", "semantic", "episodic"]);
  assert.equal(add.kind.disabled, false);
  const fix = open(h, {id: "m1", revision: 2, text: "old", kind: "semantic"});
  assert.equal(fix.kind.disabled, true);
  assert.equal(fix.kind.children.find(o => o.selected).value, "semantic");
  await fix.submit("new");
  assert.equal(h.captures[0].claims[0].kind, "semantic");
});

test("an empty box says what is missing; an unchanged one just closes", async () => {
  const h = await setup({status: "accepted", memory_id: "m2"});
  const add = open(h);
  assert.equal(await add.submit("  "), true, "the window stays");
  assert.equal(add.text.validity, "기억할 내용을 적어 주세요.");
  add.text.listeners.input();
  assert.equal(add.text.validity, "");
  const fix = open(h, {id: "m1", revision: 2, text: "old", kind: "user"});
  assert.equal(await fix.submit("old"), false);
  assert.equal(h.captures.length, 0);
});

test("Esc keeps what was typed until the person says to drop it", async () => {
  for (const answer of [false, true]) {
    const h = await setup({}, "", {}, {answer});
    const add = open(h);
    assert.equal(await add.escape(), false, "nothing typed: it closes at once");
    add.text.value = "half a thought";
    assert.equal(await add.escape(), true);
    assert.deepEqual(h.asked, ["저장하지 않은 변경이 있어요. 버리고 닫을까요?"]);
    assert.equal(!!add.dialog.closed, answer);
    const fix = open(h, {id: "m1", revision: 2, text: "old", kind: "user"});
    assert.equal(await fix.escape(), false, "an untouched fix has nothing to lose");
  }
});

test("without the right to decide, the window says a person still has to save it", async () => {
  const said = (h, m) => open(h, m).form.children[0].children[0].children[1].text;
  const agent = await setup({}, "", {}, {});
  agent.context.state.caps = {actions: {propose: true}};
  assert.equal(said(agent), "검토에 올라가요. 사람이 저장해야 기억이 돼요.");
  assert.equal(said(await setup({})), "바로 저장돼요. 모든 에이전트가 자료로 써요.");
  assert.match(said(await setup({}), {id: "m1", revision: 2, text: "old", kind: "user"}), /^고친 문장이 바로 새 기억이 돼요/);
});

test("a long text or a file goes through 가져오기, offered only when adding", async () => {
  let imports = 0;
  const h = await setup({}, "", {}, {openImport: () => { imports++; }});
  const add = open(h), button = add.form.children[1].children[2];
  assert.equal(button.text, "글·파일 가져오기");
  button.onClick();
  assert.equal(add.dialog.closed, true); assert.equal(imports, 1);
  assert.equal(open(h, {id: "m1", revision: 2, text: "old", kind: "user"}).form.children[1].children.length, 2);
});
