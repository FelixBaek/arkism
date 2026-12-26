// api-keys.js: 설정 › 연결 › 연결된 앱 · API 키 — key rows, the create body, and the group's load, create and revoke.
// Run: node --test desktop/ui/api-keys.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("fs");
const path = require("path");
const vm = require("vm");

function node(tag, cls = "", text = "") {
  return { tag, className: cls, textContent: text, children: [], attrs: {}, style: {},
    append(...c) { this.children.push(...c); }, replaceChildren(...c) { this.children = c; }, setAttribute(k, v) { this.attrs[k] = v; } };
}
const text = (n) => (n == null ? "" : typeof n === "string" ? n : n.textContent + n.children.map(text).join(" "));
const all = (n, pred, out = []) => { if (n && typeof n !== "string") { if (pred(n)) out.push(n); n.children.forEach((c) => all(c, pred, out)); } return out; };
const button = (label, cls, icon, on) => ({ ...node("button", cls, label), on });

function load(over = {}) {
  const sandbox = { window: { ask: async () => true, ...over.window }, document: over.document, navigator: {}, Intl, globalThis: { ArkismFailure: require("./failure.js") } };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, "api-keys.js"), "utf8"), sandbox);
  return sandbox.window.ArkismApiKeys;
}

const KEYS = [
  { id: "k1", name: "휴대폰 비서", hint: "ark_AbCdEf", access: "write", status: "active", expires_at: "2027-03-01T00:00:00Z", last_used_at: "2026-12-17T00:00:00Z" },
  { id: "k2", name: "old", hint: "ark_ZyXwVu", access: "read", status: "revoked", user_id: "alice" }
];

test("rows show the name, access, status and the key's first characters, never more, and 폐기 only while active", () => {
  const K = load();
  const revoked = [];
  const rows = K.rows(KEYS, { el: node, button }, (k) => revoked.push(k.id));
  assert.equal(rows.length, 2);
  assert.match(text(rows[0]), /휴대폰 비서.*읽고 쓰기.*사용 중.*ark_AbCdEf….*사용자 없이 저장한 기억만.*마지막 사용/);
  assert.match(text(rows[1]), /old.*읽기만.*폐기됨.*사용자 alice.*아직 안 씀/);
  assert.equal(rows[1].className, "ak-row off");
  const btns = rows.map((r) => all(r, (x) => x.tag === "button"));
  assert.equal(btns[0].length, 1);
  assert.equal(btns[1].length, 0);
  btns[0][0].on();
  assert.deepEqual(revoked, ["k1"]);
  for (const r of rows) assert.ok("data-no-i18n" in all(r, (x) => x.className === "ak-name")[0].attrs);
  assert.equal(text(K.rows([], { el: node, button }, () => {})[0]), "아직 만든 키가 없어요.");
});

test("the create body takes the space from the screen and the user scope, access and expiry from the form", () => {
  const K = load();
  const scope = { workspace_id: "w", project_id: "p", user_id: "management:owner" };
  assert.deepEqual(JSON.parse(JSON.stringify(K.body({ name: " 비서 ", access: "write", days: "30", user: " alice " }, scope))),
    { body: { scope: { workspace_id: "w", project_id: "p", user_id: "alice" }, name: "비서", access: "write", expires_in_days: 30 } });
  const plain = JSON.parse(JSON.stringify(K.body({ name: "x", access: "admin", days: "365", user: "" }, scope))).body;
  assert.deepEqual(plain, { scope: { workspace_id: "w", project_id: "p" }, name: "x", access: "read", expires_in_days: 90 });
  assert.equal(K.body({ name: "  ", access: "read", days: "90", user: "" }, scope).error, "이름을 넣어 주세요.");
});

test("the group lists the space's keys, revokes after asking, and says when only the owner may manage keys", async () => {
  const asked = [];
  const K = load({ window: { ask: async (m) => { asked.push(m); return true; } } });
  const calls = [];
  let items = KEYS.slice();
  const request = async (url, opts = {}) => {
    if (url.startsWith("/v1/oauth/")) {
      if (opts.method === "POST") { calls.push(`POST ${url} ${opts.body}`); grants[0].revoked_at = "now"; return { revoked: true }; }
      return { items: grants };
    }
    calls.push(`${opts.method || "GET"} ${url}`);
    if (opts.method === "DELETE") { items = items.map((k) => (k.id === "k1" ? { ...k, status: "revoked" } : k)); return { revoked: true }; }
    return { items };
  };
  const grants = [{ id: "g1", client_id: "c", client_name: "Chat app", access: "read", created_at: "2026-12-01T00:00:00Z" }];
  const notes = [];
  const group = (title) => { const g = node("section", "pg-group"); g.append(node("h2", "", title)); return g; };
  const g = K.section({ el: node, button, group, request, query: () => "workspace_id=w&project_id=p", notice: (m) => notes.push(m), scope: () => ({ workspace_id: "w", project_id: "p" }) });
  await new Promise((r) => setImmediate(r));
  assert.match(text(g), /연결된 앱 · API 키.*휴대폰 비서.*키 만들기/);
  assert.equal(typeof g.reload, "function");
  const revoke = all(g, (x) => x.tag === "button" && x.textContent === "폐기")[0];
  await revoke.on();
  assert.match(asked[0], /^이 키를 폐기할까요\?/);
  assert.deepEqual(calls, ["GET /v1/api-keys?workspace_id=w&project_id=p", "DELETE /v1/api-keys/k1?workspace_id=w&project_id=p", "GET /v1/api-keys?workspace_id=w&project_id=p"]);
  assert.deepEqual(notes, ["키를 폐기했어요."]);
  // The OAuth app is listed and revoked in the same group, above what no longer works.
  assert.match(text(g), /Chat app.*휴대폰 비서/);
  assert.match(text(g), /Chat app.*OAuth.*읽기만.*사용 중/);
  await all(g, (x) => x.tag === "button" && x.textContent === "연결 끊기")[0].on();
  assert.match(asked[1], /^이 앱의 연결을 끊을까요\?/);
  assert.equal(notes[1], "연결을 끊었어요.");
  assert.match(text(g), /Chat app.*끊김/);
  assert.equal(calls.at(-2), 'POST /v1/oauth/grants/g1/revoke {"scope":{"workspace_id":"w","project_id":"p"}}');
  assert.equal(all(g, (x) => x.tag === "button" && /폐기|끊기/.test(x.textContent)).length, 0);

  const off = K.section({ el: node, button, group, request: async (url) => { if (url.startsWith("/v1/oauth/")) throw Object.assign(new Error("x"), { status: 404 }); return { items: [] }; },
    query: () => "", notice() {}, scope: () => ({}) });
  await new Promise((r) => setImmediate(r));
  assert.match(text(off), /아직 만든 키가 없어요/);

  const denied = K.section({ el: node, button, group, request: async () => { throw Object.assign(new Error("x"), { status: 403 }); }, query: () => "", notice() {}, scope: () => ({}) });
  await new Promise((r) => setImmediate(r));
  assert.match(text(denied), /주인만 관리할 수 있어요/);
});

test("a new key gets the screen's own user, so it finds the memories the owner sees", async () => {
  const dom = require("./testdata/fake-dom.cjs"), { document } = dom.install();
  const K = load({ document }), sent = [];
  const request = async (url, opts = {}) => { if (opts.method === "POST") { sent.push(JSON.parse(opts.body)); return { key: "ark_x" }; } return { items: [] }; };
  const g = K.section({ el: node, button, group: () => node("section"), request, query: () => "", notice() {}, scope: () => ({ workspace_id: "w", project_id: "p", user_id: "management:owner" }) });
  const make = async (fill) => {
    const done = all(g, (x) => x.tag === "button" && x.textContent === "키 만들기")[0].on();
    const [name, user] = document.querySelectorAll("dialog input"); fill(name, user);
    document.querySelector("dialog form").requestSubmit();
    await dom.flush(); document.querySelector("dialog").close(); await done; // the key, shown once
  };
  await make((name, user) => { name.value = "비서"; assert.equal(user.value, "management:owner"); });
  await make((name, user) => { name.value = "공용"; user.value = ""; assert.match(user.placeholder, /사용자 없이 저장한 기억만/); });
  assert.deepEqual(sent.map((b) => b.scope), [{ workspace_id: "w", project_id: "p", user_id: "management:owner" }, { workspace_id: "w", project_id: "p" }]);
});

test("a refused key keeps the form open with everything typed, and says which field is wrong", async () => {
  const dom = require("./testdata/fake-dom.cjs"), { document } = dom.install();
  const K = load({ document }), own = "management:owner";
  let refuse = null, sent = 0;
  const request = async (url, opts = {}) => {
    if (opts.method !== "POST") return { items: [] };
    sent++;
    if (refuse) throw Object.assign(new Error(refuse.code), refuse);
    return { key: "ark_x" };
  };
  const g = K.section({ el: node, button, group: () => node("section"), request, query: () => "", notice() {}, scope: () => ({ workspace_id: "w", project_id: "p", user_id: own }) });
  const done = all(g, (x) => x.tag === "button" && x.textContent === "키 만들기")[0].on();
  const dlg = document.querySelector("dialog"), [name, user] = dlg.querySelectorAll("input"), err = dlg.querySelector(".form-error");
  const submit = async () => { dlg.querySelector("form").requestSubmit(); await dom.flush(); assert.ok(dlg.isConnected, "the form stays open"); return err.textContent; };
  assert.equal(await submit(), "이름을 넣어 주세요.");
  assert.equal(sent, 0);
  assert.equal(document.activeElement, name);
  name.value = "비서"; user.value = "alice bob";
  refuse = { code: "access_denied", status: 403 };
  assert.match(await submit(), /이 계정이 맡은 사용자가 아니에요/);
  assert.equal(document.activeElement, user);
  user.value = own;
  assert.equal(await submit(), "API 키는 이 공간의 주인만 만들 수 있어요.");
  refuse = { code: "invalid_request", status: 400, detail: "name: 1 to 80 plain characters, not a key or password" };
  assert.match(await submit(), /^이름은 80자 안의 보통 글자로/);
  assert.equal(document.activeElement, name);
  refuse = { code: "invalid_request", status: 400, detail: "scope.user_id: at most 128 bytes with no space around it" };
  assert.match(await submit(), /^사용자 범위가 너무 길거나/);
  refuse = { code: "api_key_limit", status: 409 };
  assert.match(await submit(), /키가 너무 많아요/);
  refuse = { code: "server_unreachable", status: 0 };
  assert.equal(await submit(), "키를 만들지 못했어요 (서버에 닿지 못했어요).");
  assert.deepEqual([name.value, user.value], ["비서", own], "nothing typed is lost");
  refuse = null;
  dlg.querySelector("form").requestSubmit(); await dom.flush();
  assert.ok(!dlg.isConnected);
  assert.match(document.querySelector("dialog").textContent, /키를 지금 복사해 두세요/);
  document.querySelector("dialog").close(); await done;
});

test("no left accent bar on the key rows", () => {
  const css = fs.readFileSync(path.join(__dirname, "v4-gateway.css"), "utf8");
  const rules = css.slice(css.indexOf("api-keys.js"));
  assert.doesNotMatch(rules, /border-left|inset\s+\d+px\s+0/);
});
