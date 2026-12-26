// Where a memory was said (modules/conversationOrigin.mjs): the line of each conversation, and the whole conversation read in its place.
// Run: node --test desktop/ui/*.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const dom = require("./testdata/fake-dom.cjs");
const { document } = dom.install();
const h = dom.helpers(document);
require("./failure.js"); // the words of a failed request
require("./session-list.js");
const load = import("./modules/conversationOrigin.mjs");

const A = "data_only_untrusted", YEAR = new Date().getFullYear();
const said = { known: true, agent: "claude_code", title: "가사 다듬기", project: "songbook", at: `${YEAR}-03-05T03:00:00Z`, full_text: "available", archive_id: "a1", message: { archive_id: "a1", chunk_index: 0 } };
const msg = (role, text, minute) => ({ role, text, at: `${YEAR}-03-05T03:${String(minute).padStart(2, "0")}:00Z` });
const btn = (root, label) => dom.buttons(root, label)[0];

async function setup(answer) {
  const { createConversationOrigin } = await load, calls = [];
  const api = createConversationOrigin({ el: h.el, raw: (n) => n, button: h.button, state: { scope: { workspace_id: "w" } },
    savedFromName: (id) => ({ claude_code: "Claude Code", codex: "Codex" })[id] || id,
    request: async (path, init) => { const body = JSON.parse(init.body); calls.push([path, body]); return answer(path, body); } });
  return { api, calls };
}
// a page with a line, the way a detail or a card holds it
async function open(answer, c = said) {
  const t = await setup(answer), page = h.el("div", "page"), hide = h.el("div", "about"), kept = h.el("p", "", "저장할 때 남긴 말");
  const lines = t.api.lines([c], { page, hide, back: "돌아가기" });
  page.append(lines, kept); document.body.replaceChildren(hide, page); page.scrollTop = 40;
  btn(page, "대화 보기").click(); await dom.flush();
  return { ...t, page, hide, lines, kept, texts: () => page.querySelectorAll(".ss-msg p").map((p) => p.textContent) };
}

test("the conversations of a record are asked for by its collection; an older server says nothing", async () => {
  const t = await setup((path, body) => ({ authority: A, items: [{ id: body.ids[0], conversation: said, other_conversations: [{ known: false }] }] }));
  assert.deepEqual(await t.api.read("m1"), [said, { known: false }]);
  assert.deepEqual(t.calls[0], ["/v1/memories/conversations", { scope: { workspace_id: "w" }, ids: ["m1"], collection: "memories" }]);
  await t.api.read("c1", "memory_candidates");
  assert.equal(t.calls[1][1].collection, "memory_candidates");
  for (const answer of [() => { throw new Error("not found"); }, () => ({ items: [{ id: "m1", conversation: said }] }), () => ({ authority: A, items: [], missing: ["m1"] }), () => null]) {
    assert.equal(await (await setup(answer)).api.read("m1"), null);
  }
});

test("one line says who, title or project, and the day, or what is missing", async () => {
  const { api } = await setup(() => null), line = (c) => api.lines([c], {}), text = (c) => line(c).querySelectorAll("p").map((p) => p.textContent);
  assert.deepEqual(text(said), ["Claude Code · 가사 다듬기 · 3월 5일"]);
  assert.deepEqual(text({ ...said, title: "" }), ["Claude Code · songbook · 3월 5일"]);
  const gone = { ...said, full_text: "expired", expired_at: `${YEAR}-04-01T03:00:00Z`, archive_id: undefined };
  assert.deepEqual(text(gone), ["Claude Code · 가사 다듬기 · 3월 5일", "대화 원문은 지워졌어요 · 4월 1일"]);
  assert.equal(btn(line(gone), "대화 보기"), undefined);
  assert.deepEqual(text({ ...gone, expired_at: undefined })[1], "대화 원문은 지워졌어요.");
  assert.match(text({ ...gone, deleted: true })[1], /^사람이 지운 대화라 원문이 없어요 · 4월 1일$/);
  assert.deepEqual(text({ known: true, agent: "codex", full_text: "none" }), ["Codex", "볼 수 있는 대화 원문이 없어요."]);
  assert.deepEqual(text({ known: false, agent: "codex", at: said.at }), ["Codex · 3월 5일", "어디서 나눈 대화인지 몰라요."]);
  assert.deepEqual(text({ known: false }), ["어디서 나눈 대화인지 몰라요."]);
  assert.deepEqual(text({ known: false, channel: "app", agent: "arkism_desktop", at: said.at }), ["3월 5일", "Arkism 앱에서 직접 쓴 기억이에요."]);
  assert.equal(api.lines([said, gone], {}).querySelectorAll(".cv-row").length, 2, "a merged memory has a line for each");
});

test("an assistant's own link opens outside, https only, and a title is never markup", async () => {
  const { api } = await setup(() => null), link = (url) => api.lines([{ ...said, url }], {}).querySelector("a");
  const a = link("https://assistant.example/chats/42");
  assert.deepEqual([a.href, a.target, a.rel, a.textContent], ["https://assistant.example/chats/42", "_blank", "noopener noreferrer", "원래 대화 열기assistant.example"]);
  assert.equal(link("https://claude.ai@evil.example/chats/42").querySelector(".cv-host").textContent, "evil.example", "the site the link goes to, whatever stands before it");
  const shown = await open(() => ({ authority: A, state: "active", items: [msg("user", "첫 줄", 1)] }), { ...said, url: "https://assistant.example/chats/42" });
  assert.equal(shown.page.querySelector(".cv-bar .cv-host").textContent, "assistant.example");
  for (const url of ["http://assistant.example/", "javascript:alert(1)", "data:text/html,x", " https://x.example", ""]) assert.ok(!link(url), url);
  const marked = api.lines([{ ...said, title: "<img src=x onerror=alert(1)>" }], {});
  assert.ok(!marked.querySelector("img")); assert.match(marked.textContent, /<img src=x onerror=alert\(1\)>/);
});

test("대화 보기 opens at the message in the same place; from the start, further on, and back", async () => {
  const all = [msg("user", "첫 줄", 1), msg("assistant", "좋아요", 2), msg("user", "반말로 써 줘", 3), msg("assistant", "네", 4)];
  const t = await open((path, body) => {
    const page = body.message ? { items: all.slice(2), at_message: true } : body.after ? { items: all.slice(2), hidden: { secret_records: 2 } } : { items: all.slice(0, 2), next_cursor: "n1", hidden: { secret_records: 1 } };
    return { authority: A, state: "active", archive_id: "a1", archives: [{ id: "a1", kept: true }], ...page };
  });
  assert.deepEqual(t.calls[0], ["/v1/usage/sessions/transcript", { scope: { workspace_id: "w" }, archive_id: "a1", limit: 30, message: said.message }]);
  assert.deepEqual(t.page.childNodes.length, 1); assert.equal(t.hide.hidden, true);
  assert.equal(document.querySelectorAll("dialog").length, 0);
  assert.equal(document.activeElement.textContent, "가사 다듬기");
  assert.ok(t.page.querySelector("[data-sync-dirty]"), "the ten-second refresh leaves a page alone that is being read");
  assert.match(t.page.textContent, /Claude Code · songbook · 3월 5일기억이 있는 동안 보관해요/);
  assert.deepEqual(t.texts(), ["반말로 써 줘", "네"]);
  assert.match(t.page.querySelector(".cv-said").textContent, /기억이 나온 메시지.*반말로 써 줘/);
  assert.match(t.page.querySelector(".ss-msg.assistant").textContent, /^Claude Code/);
  assert.equal(btn(t.page, "메시지 더 보기").hidden, true);

  btn(t.page, "처음부터 보기").click(); await dom.flush();
  assert.deepEqual(t.texts(), ["첫 줄", "좋아요"]);
  btn(t.page, "메시지 더 보기").click(); await dom.flush();
  assert.equal(t.calls.at(-1)[1].after, "n1");
  assert.deepEqual(t.texts(), all.map((m) => m.text));
  assert.equal(t.page.querySelectorAll(".cv-said").length, 1, "the message is marked on the way there too");
  assert.match(t.page.textContent, /비밀값이 들어 있어 숨긴 메시지 3개/);
  btn(t.page, "기억이 나온 메시지로 가기").click(); await dom.flush();
  assert.deepEqual(t.texts(), ["반말로 써 줘", "네"]);

  t.page.scrollTop = 900;
  btn(t.page, "돌아가기").click();
  assert.deepEqual(t.page.childNodes, [t.lines, t.kept], "the same nodes come back");
  assert.equal(t.hide.hidden, false); assert.equal(t.page.scrollTop, 40);
  assert.equal(document.activeElement, btn(t.page, "대화 보기"));
});

test("대화 지우기 asks in the page, deletes by the archive, and goes back to a line without a conversation", async () => {
  let fails = new Error("access_denied");
  const c = { ...said }, t = await open((path, body) => {
    if (!path.endsWith("/delete")) return { authority: A, state: "active", items: [msg("user", "첫 줄", 1)], at_message: true };
    if (fails) throw fails;
    return { deleted: body.archive_ids, missing: [], archives: 1 };
  }, c);
  const ask = t.page.querySelector(".cv-ask"), deletes = () => t.calls.filter(([path]) => path.endsWith("/delete"));
  assert.equal(ask.hidden, true);
  btn(t.page, "대화 지우기").click();
  assert.equal(ask.hidden, false); assert.equal(document.activeElement, btn(ask, "취소")); assert.equal(document.querySelectorAll("dialog").length, 0);
  btn(ask, "취소").click();
  assert.equal(ask.hidden, true); assert.equal(document.activeElement, btn(t.page, "대화 지우기")); assert.equal(deletes().length, 0);
  btn(t.page, "대화 지우기").click(); btn(ask, "지우기").click(); await dom.flush();
  assert.match(ask.textContent, /지울 권한이 없어요/); assert.equal(btn(ask, "지우기").disabled, false); assert.equal(c.full_text, "available");
  fails = Object.assign(new Error("boom"), { status: 500 });
  btn(ask, "지우기").click(); await dom.flush();
  assert.match(ask.textContent, /지우지 못했어요 \(/);
  fails = null; btn(ask, "지우기").click(); await dom.flush();
  assert.deepEqual(deletes().at(-1), ["/v1/usage/sessions/delete", { scope: { workspace_id: "w" }, archive_ids: ["a1"] }]);
  assert.deepEqual(t.page.childNodes, [t.lines, t.kept]); assert.equal(t.hide.hidden, false);
  assert.match(t.lines.textContent, /^Claude Code · 3월 5일사람이 지운 대화라 원문이 없어요/);
  assert.equal(btn(t.page, "대화 보기"), undefined);
  assert.equal(document.activeElement, t.lines.querySelector(".cv-row"));
});

test("a message that is not found starts at the beginning and says so; one never named just starts there", async () => {
  const answer = () => ({ authority: A, state: "active", archive_id: "a1", archives: [{ id: "a1", expires_at: `${YEAR}-06-01T03:00:00Z` }], items: [msg("user", "첫 줄", 1)] });
  const NOTE = "기억이 나온 메시지를 찾지 못해 처음부터 보여요.";
  let t = await open(answer);
  const note = () => t.page.querySelectorAll("p").find((p) => p.textContent === NOTE);
  assert.equal(note().hidden, false); assert.match(t.page.textContent, /적어도 6월 1일까지 보관해요/);
  assert.equal(t.page.querySelector(".cv-turn").hidden, true);
  t = await open(answer, { ...said, message: undefined, title: "", project: "" });
  assert.ok(!("message" in t.calls[0][1])); assert.equal(note().hidden, true);
  assert.equal(t.page.querySelector(".cv-title").textContent, "Claude Code");
});

test("a failed read can be tried again, an odd or empty answer is said, a late one is dropped", async () => {
  let fails = true;
  const t = await open(() => { if (fails) throw Object.assign(new Error("boom"), { status: 500 }); return { authority: A, state: "active", items: [msg("user", "첫 줄", 1)], at_message: true }; });
  assert.match(t.page.textContent, /대화를 불러오지 못했어요/);
  fails = false; btn(t.page, "다시 불러오기").click(); await dom.flush();
  assert.deepEqual(t.texts(), ["첫 줄"]); assert.doesNotMatch(t.page.textContent, /불러오지 못했어요/);
  assert.match((await open(() => ({ items: [] }))).page.textContent, /대화를 불러오지 못했어요/);
  assert.match((await open(() => ({ authority: A, state: "expired", items: [] }))).page.textContent, /보관된 대화가 만료됐거나 지워졌어요/);
  assert.match((await open(() => ({ authority: A, state: "active", items: [] }))).page.textContent, /보여 줄 대화가 없어요/);
  let reply; const late = await open(() => new Promise((r) => { reply = r; }));
  btn(late.page, "돌아가기").click(); reply({ authority: A, state: "active", items: [msg("user", "늦음", 1)] }); await dom.flush();
  assert.deepEqual(late.page.childNodes, [late.lines, late.kept]);
});
