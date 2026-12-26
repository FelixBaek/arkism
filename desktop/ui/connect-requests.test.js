// connect-requests.js: 설정 › 연결 › 연결 요청 — what the owner compares, the two answers, and the polling.
// Run: node --test desktop/ui/connect-requests.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("fs");
const path = require("path");
const vm = require("vm");

const ASK = { id: "r1", number: "482 913", client_name: "Chat app", redirect_host: "chat.example", redirect_uri: "https://chat.example/api/callback",
  loopback: false, access: "write", workspace_id: "", project_id: "", created_at: "2026-12-26T01:00:00Z", expires_at: "2026-12-26T01:10:00Z" };

// A group on a page of the DOM stand-in, with a clock and a timer the test moves by hand.
function open(over = {}, items = [ASK]) {
  const dom = require("./testdata/fake-dom.cjs"), { document } = dom.install();
  const el = (tag, cls = "", text = "") => { const n = document.createElement(tag); if (cls) n.className = cls; n.textContent = text; return n; };
  const button = (label, cls, _icon, on) => { const b = el("button", cls, label); b.addEventListener("click", on); return b; };
  const s = { items: structuredClone(items), calls: [], notes: [], timers: [], told: [], now: 5000, changed: 0, fail: null, refuse: null };
  const sandbox = { window: { dispatchEvent: (e) => s.told.push(e.detail.length) }, CustomEvent: class { constructor(_, o) { this.detail = o.detail; } }, document, Intl, performance: { now: () => s.now }, setTimeout: (f) => s.timers.push(f), globalThis: { ArkismFailure: require("./failure.js") } };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, "connect-requests.js"), "utf8"), sandbox);
  const request = async (url, opts = {}) => {
    s.calls.push([opts.method || "GET", url, opts.body && JSON.parse(opts.body)]);
    const e = opts.method === "POST" ? s.refuse : s.fail;
    if (e) throw Object.assign(new Error(e.code || "x"), e);
    if (opts.method === "POST") { s.items = s.items.filter((r) => !url.includes(r.id)); return {}; }
    return { items: structuredClone(s.items) };
  };
  const g = sandbox.window.ArkismConnectRequests.section({ el, button, group: (t) => { const n = el("section"); n.append(el("h2", "", t)); return n; }, request, query: () => "workspace_id=w&project_id=p",
    notice: (m) => s.notes.push(m), scope: () => ({ workspace_id: "w", project_id: "p", user_id: "me" }), generation: () => 1, changed: () => s.changed++, ...over });
  document.body.append(g);
  const press = async (label, at = g) => { at.querySelectorAll("button").find((b) => b.textContent === label).click(); await dom.flush(); };
  const tick = async () => { const due = s.timers.splice(0); for (const f of due) f(); await dom.flush(); };
  return { dom, document, g, s, press, tick, api: sandbox.window.ArkismConnectRequests, request };
}

test("a waiting request shows the number, the address and the space, and reading is what it gets unless the owner says more", async () => {
  const { dom, g, s, press } = open();
  assert.equal(g.hidden, true, "nothing is shown before something waits");
  await dom.flush();
  assert.equal(g.hidden, false);
  assert.equal(g.querySelector(".cr-number").textContent, "482 913");
  assert.equal(g.querySelector(".cr-host").textContent, "chat.example");
  assert.match(g.textContent, /https:\/\/chat\.example\/api\/callback/);
  assert.match(g.textContent, /w \/ p/);
  assert.match(g.textContent, /직접 시작한 연결이 아니면 거절하세요/);
  const name = g.querySelector("bdi");
  assert.equal(name.textContent, "Chat app");
  assert.ok(name.hasAttribute("data-no-i18n"));
  await press("허용하기");
  assert.deepEqual(s.calls.find(([m]) => m === "POST"), ["POST", "/v1/oauth/requests/r1/decide", { scope: { workspace_id: "w", project_id: "p" }, decision: "approve", access: "read" }]);
  assert.match(s.notes[0], /^연결을 허용했어요/);
  assert.deepEqual(s.told, [1, 0], "the count of 검토 follows");
  assert.equal(g.hidden, true);
});

test("읽고 쓰기 is offered only when the assistant asked for it, and is sent when picked", async () => {
  const { dom, g, s, press, tick } = open();
  await dom.flush();
  const write = g.querySelectorAll("input")[1];
  assert.equal(g.querySelectorAll("input")[0].checked, true);
  g.querySelectorAll("input")[0].checked = false; write.checked = true;
  await tick();
  assert.equal(g.querySelectorAll("input")[1], write, "a poll keeps the card and the choice in it");
  await press("허용하기");
  assert.equal(s.calls.find(([m]) => m === "POST")[2].access, "write");
  s.items = [{ ...ASK, id: "r2", access: "read", loopback: true }];
  await tick();
  assert.equal(g.querySelectorAll("input").length, 0);
  assert.match(g.textContent, /읽기만/);
  assert.match(g.textContent, /연결을 시작한 컴퓨터의 프로그램이에요/);
});

test("거절하기 sends no access, and an answer that came too late says so", async () => {
  const { dom, g, s, press, tick } = open();
  await dom.flush();
  await press("거절하기");
  assert.deepEqual(s.calls.find(([m]) => m === "POST")[2], { scope: { workspace_id: "w", project_id: "p" }, decision: "deny" });
  assert.equal(s.notes[0], "연결을 거절했어요.");
  s.items = [{ ...ASK, id: "r3" }]; s.now += 1000;
  await tick();
  for (const [refuse, words] of [[{ status: 404 }, /^이미 끝났거나 시간이 지난 요청이에요\.$/], [{ status: 403 }, /주인만 답할 수 있어요/], [{ status: 0, code: "server_unreachable" }, /^답을 보내지 못했어요/]]) {
    s.refuse = refuse;
    await press("거절하기");
    assert.match(s.notes.at(-1), words);
    assert.ok(!g.querySelectorAll("button")[0].disabled, "it can be tried again");
  }
});

test("a click right after a card above it went away is not taken for an answer", async () => {
  const { dom, g, s, press, tick } = open();
  s.items.push({ ...ASK, id: "r2", number: "111 222" });
  await dom.flush();
  await tick();
  assert.equal(g.querySelectorAll(".cr-card").length, 2);
  s.items.shift();
  await tick();
  await press("허용하기");
  assert.ok(!s.calls.some(([m]) => m === "POST"));
  s.now += 701;
  await press("허용하기");
  assert.match(s.calls.find(([m]) => m === "POST")[1], /\/r2\/decide$/);
});

test("the list of apps is read again while the new app finishes, and polling ends with the screen", async () => {
  const { dom, g, s, press, tick } = open();
  await dom.flush();
  await press("허용하기");
  for (let i = 0; i < 8; i++) await tick();
  assert.equal(s.changed, 6);
  g.remove();
  const before = s.calls.length;
  await tick();
  assert.equal(s.calls.length, before);
  assert.equal(s.timers.length, 0);
});

test("a server without the list is asked once per connection; a broken answer is asked again", async () => {
  const { api } = open();
  let g = 1, n = 0, error = { status: 404 };
  const read = api.reader({ request: async () => { n++; throw Object.assign(new Error("x"), error); }, query: () => "", generation: () => g });
  assert.equal(await read(), null); assert.equal(await read(), null);
  assert.equal(n, 1);
  g = 2; error = { status: 502 };
  await read(); await read();
  assert.equal(n, 3);
});

test("when other people may allow connections too, the number is typed from the page", async () => {
  const { dom, g, s, press } = open({}, [{ ...ASK, number: "" }]);
  await dom.flush();
  assert.ok(!g.querySelector(".cr-number"));
  assert.match(g.textContent, /모르는 요청은 그대로 두세요/);
  await press("허용하기");
  assert.ok(!s.calls.some(([m]) => m === "POST"), "nothing is sent without it");
  assert.equal(s.notes[0], "연결 화면에 나온 번호를 입력해 주세요.");
  g.querySelector(".cr-type").value = "482 913";
  s.refuse = { status: 400 };
  await press("허용하기");
  assert.equal(s.notes[1], "번호가 달라요. 연결 화면의 번호를 다시 확인해 주세요.");
  assert.equal(g.querySelector(".cr-type").value, "482 913", "it can be corrected");
  s.refuse = null;
  await press("허용하기");
  assert.equal(s.calls.findLast(([m]) => m === "POST")[2].number, "482913");
});

test("a flood of requests can be refused at once, and one that ended meanwhile does not stop it", async () => {
  const { dom, g, s, press, tick } = open();
  const crowd = () => g.querySelectorAll("button").find((b) => b.textContent === "모두 거절하기").parentNode;
  s.items = [1, 2, 3].map((n) => ({ ...ASK, id: `r${n}` }));
  await dom.flush();
  assert.equal(crowd().hidden, true, "one address can have three");
  s.items = [1, 2, 3, 4, 5].map((n) => ({ ...ASK, id: `r${n}` }));
  await tick();
  assert.equal(crowd().hidden, false);
  s.refuse = { status: 404 };
  await press("모두 거절하기");
  assert.deepEqual(s.calls.filter(([m]) => m === "POST").map(([, url, body]) => [url.split("/")[4], body.decision]), [1, 2, 3, 4, 5].map((n) => [`r${n}`, "deny"]));
  assert.equal(s.notes[0], "연결 요청을 모두 거절했어요.");
});

test("a request that ended before anybody answered leaves a line, and the count of 검토 goes down", async () => {
  const ended = /기다리던 연결 요청이 끝났어요/, shown = (g) => !g.hidden && ended.test(g.querySelector(".pg-hint").textContent) && !g.querySelector(".pg-hint").hidden;
  let o = open({ expected: true }, []);
  await o.dom.flush();
  assert.deepEqual(o.s.told, [0], "the first answer is told even when it is empty");
  assert.ok(shown(o.g), "검토 counted one");
  o.s.items = [ASK];
  await o.tick();
  assert.ok(!shown(o.g));
  o.s.items = [];
  await o.tick();
  assert.ok(shown(o.g), "it ended while its card was open");
  o = open({}, []);
  await o.dom.flush();
  assert.equal(o.g.hidden, true, "nothing was waiting");
  o.s.items = [ASK];
  await o.tick();
  await o.press("거절하기");
  assert.equal(o.g.hidden, true, "answered here");
});
