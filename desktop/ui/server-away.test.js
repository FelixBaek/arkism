// The server stops and comes back while the app is open (modules/serverWatch.mjs): the status card and the banner say so,
// no message shows a raw code, and the app goes on by itself. One boot for this file (testdata/app-harness.js).
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const { boot } = require("./testdata/app-harness.js");

// ---- the watch alone
async function watch(over = {}) {
  const { createServerWatch } = await import("./modules/serverWatch.mjs");
  const log = [], state = { token: "t", connection: { generation: 1 }, away: false, ready: true, loadError: null, loading: false, ...over };
  let answer = async () => ({}), busy = false;
  const w = createServerWatch({ state, request: (path) => { log.push(path); return answer(); }, changed: () => log.push("changed"), back: () => log.push("back"), busy: () => busy, reload: () => log.push("reload") });
  const away = async () => { throw Object.assign(new Error("gone"), { status: 0 }); }, refuse = (status) => async () => { throw Object.assign(new Error("no"), { status }); };
  return { w, state, log: () => log.splice(0), up: () => { answer = async () => ({}); }, down: () => { answer = away; }, sick: () => { answer = refuse(503); }, busy: (v) => { busy = v; } };
}
const loadError = { reached: false, retry: true };

test("a healthy server costs one cheap question a tick and draws nothing", async () => {
  const t = await watch();
  await t.w.look();
  assert.deepEqual(t.log(), ["/healthz"]);
  t.w.heard(true, 200); // a call that went well changes nothing
  assert.deepEqual(t.log(), []);
});

test("one failed call is checked before the app believes it; the server coming back is told once", async () => {
  const t = await watch();
  t.w.heard(false);
  await new Promise(setImmediate);
  assert.deepEqual([t.state.away, t.log()], [false, ["/healthz"]], "the server answered the check: only that call was lost");
  t.down(); t.w.heard(false);
  await new Promise(setImmediate);
  assert.deepEqual([t.state.away, t.log()], [true, ["/healthz", "changed"]]);
  await t.w.look();
  assert.deepEqual(t.log(), ["/readyz"], "still away: nothing to draw again");
  t.up(); await t.w.look();
  assert.deepEqual([t.state.away, t.state.ready, t.log()], [false, true, ["/readyz", "changed", "back"]]);
});

test("a server that answers but cannot use its database is not called away", async () => {
  const t = await watch();
  t.sick(); t.w.heard(true, 503);
  await new Promise(setImmediate);
  assert.deepEqual([t.state.away, t.state.ready, t.log()], [false, false, ["/readyz", "changed"]]);
});

test("what failed to load loads again once the server is back, not in the middle of typing, and ever later while it keeps failing", async (ctx) => {
  ctx.mock.timers.enable({ apis: ["Date"], now: 1e12 });
  const t = await watch({ away: true, loadError });
  const reloaded = async () => { await t.w.look(); return t.log().includes("reload"); };
  t.down(); assert.equal(await reloaded(), false);
  t.up(); t.busy(true); assert.equal(await reloaded(), false, "the person is typing");
  t.busy(false); assert.equal(await reloaded(), true);
  const waits = [];
  for (let i = 0, last = 0; i < 90; i++) { ctx.mock.timers.tick(10000); last += 10; if (await reloaded()) { waits.push(last); last = 0; } }
  assert.deepEqual(waits, [10, 20, 40, 80, 160, 300], "seconds between tries");
  t.state.loadError = { reached: true, retry: false }; ctx.mock.timers.tick(3e6);
  assert.equal(await reloaded(), false, "a refusal does not go away by itself");
});

// ---- the booted app
let app, down = false;
test.before(async () => {
  app = await boot({ beforeEntry(env) { env.window.apiOverride = () => { if (down) throw "server_unreachable: error sending request for url"; return null; }; } });
  await app.settle(300);
});
test.after(() => app?.stop());
const text = (s) => app.dom.text(app.$(s));
const until = async (pred) => { for (let i = 0; i < 60 && !pred(); i++) await app.settle(1000); };
const reds = () => app.$$("#status-card .warn, #status-card .bad, #status-card .off").length;
const RAW = /server_unreachable|Failed to fetch|HTTP \d|undefined|error sending/;

test("while the server is away the status card and the banner say so, and it goes on by itself when it is back", async () => {
  app.$('.nav-item[data-menu="settings"]').click(); await app.settle(200);
  assert.match(text("#status-card"), /메모리 DB\s*Postgres/);
  assert.equal(app.$("#server-banner").hidden, true);
  const before = reds();
  down = true;
  await until(() => !app.$("#server-banner").hidden);
  assert.match(text("#server-banner"), /서버 연결이 끊겼어요\. 서버가 돌아오면 저절로 다시 이어져요\./);
  assert.match(text("#status-card"), /메모리 DB\s*알 수 없음/);
  assert.match(text("#status-card"), /응답 없음/);
  assert.ok(reds() > before, "the rows turn to a warning");
  down = false;
  await until(() => app.$("#server-banner").hidden);
  assert.equal(app.$("#server-banner").hidden, true);
  assert.match(text("#status-card"), /메모리 DB\s*Postgres/);
  assert.doesNotMatch(text("#status-card"), /응답 없음/);
});

test("lists that failed while the server was away load by themselves, and no screen prints a raw code", async () => {
  down = true;
  app.dom.fire(app.window, "storage", { key: "arkism.popout-saved" }); // what makes the app load its lists again
  await until(() => /연결하지 못했어요/.test(text("#table")) || !app.$("#server-banner").hidden);
  app.$('.nav-item[data-menu="home"]').click(); await app.settle(200);
  assert.match(text("#table"), /연결하지 못했어요\./);
  assert.doesNotMatch(app.dom.text(app.document.body), RAW);
  down = false;
  await until(() => !/연결하지 못했어요/.test(text("#table")));
  assert.doesNotMatch(text("#table"), /연결하지 못했어요/);
  assert.equal(app.$("#notice").hidden, true, "nothing left to dismiss");
});

test("a memory page with its own list loads it again when the server is back", async () => {
  for (const [name, failed] of [["규칙", /불러오지 못했어요/], ["대화", /원문을 불러오지 못했어요/], ["기억 문서", /잠시 문제가 생겼어요/]]) {
    app.$('.nav-item[data-menu="memory"]').click(); await app.settle(200);
    down = true;
    [...app.$$(".mem-more-pop .cat-menu-item")].find((b) => app.dom.text(b) === name).click();
    await until(() => failed.test(text("#table")) && !app.$("#server-banner").hidden);
    assert.match(text("#table"), failed, name);
    down = false;
    await until(() => app.$("#server-banner").hidden && !failed.test(text("#table")));
    assert.doesNotMatch(text("#table"), failed, name);
  }
});
