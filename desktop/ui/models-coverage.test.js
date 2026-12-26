// 설정 › 에이전트's provider parts (models.js): accounts, keys, models and the key dialog against a stand-in server.
const test = require("node:test");
const assert = require("node:assert/strict");
require("./keep.js"); // the shared stale-reply and redraw guards the screens use
require("./failure.js"); // the words of a failed request
require("./model-pick.js"); // the shared model picker rule
const { install, byText, text, flush } = require("./testdata/router-dom.js");

const dom = install();
// The runner is polled every 1.5 s: a fake clock lets a poll that never settles reach its time limit at once.
let clock = 0;
const immediate = setImmediate;
globalThis.setTimeout = (fn, ms = 0) => { clock += ms; immediate(fn); return 0; };
Date.now = () => clock;
globalThis.requestAnimationFrame = (fn) => fn();
require("./models.js");

const at = "2026-10-02T10:00:00Z";
function serverDoc() {
  return {
    collected_at: at,
    providers: [
      { id: "openai", name: "OpenAI", kind: "subscription", models: ["gpt-5", "antigravity-x"],
        accounts: [
          { id: "acc1", cli: "codex", label: "Codex", status: "connected", quotas: [{ window: "5h", left_pct: 40, resets_at: at }, { window: "week-fable", left_pct: null }], cli_info: { version: "1.0", via: "npm", update: true, latest: "1.1" } },
          { id: "acc2", cli: "gemini", status: "expired", quota: { window: "day-gemini-2.5", left_pct: 90 } },
          { id: "acc3", cli: "zz", label: "Z", status: "missing" },
          { id: "acc4", cli: "claude", status: "connected", cli_info: { version: "2", update: true, via: "odd" } },
          { id: "acc5", status: "weird" },
        ],
        keys: [{ id: "k1", name: "업무", last4: "abcd", monthly_budget_usd: 30, base_url: "https://x/v1", created_at: at }, { id: "k0", name: "옛", last4: "0000" }] },
      { id: "anthropic", name: "Anthropic", kind: "subscription", accounts: [{ id: "a1", cli: "claude", status: "connected", cli_info: { version: "3", via: "self", update: true } }], keys: [], models: ["opus"] },
      { id: "xai", name: "xAI", accounts: [], models: ["grok"] },
      { id: "custom-abc", name: "Custom", custom: true, accounts: [], keys: [{ id: "k2", name: "c", last4: "1111" }], models: ["m1", "m2"] },
    ],
    requests: [
      { id: "r1", kind: "model_test", provider: "openai", model: "gpt-5", status: "done", note: "1.2초" },
      { id: "r2", kind: "model_test", provider: "openai", model: "antigravity-x", status: "pending" },
      { id: "r3", kind: "model_test", provider: "anthropic", model: "opus", status: "done" },
      { id: "r4", kind: "model_test", provider: "xai", model: "grok", status: "failed" },
      { id: "r5", kind: "cli_update", cli: "claude", status: "failed", error: "e" },
      { id: "r6", kind: "cli_update", cli: "claude", status: "failed" },
      { kind: "key_add", provider: "openai", status: "pending", name: "n", last4: "9999" },
      { kind: "key_add", provider: "openai", status: "failed", name: "n", last4: "8888" },
      { kind: "key_add", provider: "openai", status: "expired", name: "n", last4: "7777", error: "x" },
    ],
    disabled: ["openai/antigravity-x"], extra: ["openai/hand", "custom-abc/m1"], labels: { "model:openai/gpt-5": "GPT 5", "account:openai/acc1": "내 계정" },
    assist_model: "gpt-5", assist_provider: "openai",
  };
}

function mk({ mode = "server", fail = {}, outcome = "done" } = {}) {
  const server = serverDoc();
  const state = { data: {}, scope: { project_id: "p" }, mode };
  const main = dom.el("div");
  const nodes = { main, side: main }; // keys sit in the same column as accounts and models now
  const notes = [], calls = [], went = [];
  let n = 0;
  const v = { state, nodes, notes, calls, went, server, outcome, fail };
  const ctx = {
    state, el: dom.el, icon: dom.icon, button: dom.button, agentLogo: dom.agentLogo, ago: () => "방금", go: (x) => went.push(x), notice: (m) => notes.push(m),
    query: () => "",
    request: async (path, opt) => {
      const body = opt?.body && JSON.parse(opt.body); // a read passes only its abort signal
      calls.push([path, body]);
      const f = v.fail[path];
      if (f) throw f instanceof Error ? f : new Error(f);
      if (path.startsWith("/v1/providers?")) {
        for (const q of server.requests) if (q.id?.startsWith("q") && q.status === "pending" && v.outcome !== "stay") { q.status = v.outcome; q.models = ["m-a", "m-b"]; q.error = v.outcome === "failed" ? "" : undefined; }
        return { providers: server };
      }
      server.requests.push({ id: `q${++n}`, kind: body.cli ? "cli_update" : path === "/v1/providers/models_refresh" ? "models_refresh" : "x", cli: body.cli, provider: body.provider, model: body.model, status: "pending", requested_at: new Date().toISOString(), key_id: "key_ABCDEF1234567890" });
      if (path === "/v1/providers/cli_update" && v.noProviders) return {};
      return { providers: v.server };
    },
    render: () => draw(),
  };
  // pages.js draws one provider's parts in 설정 › 에이전트; v.pick stands in for choosing its row.
  v.sel = "openai";
  const draw = () => { const list = v.m.providers(); const p = list.find((x) => x.id === v.sel) || list[0]; nodes.main.replaceChildren(...v.m.notices(), ...(state.data.providers === null ? [] : v.m.providerDetail(p))); };
  v.pick = (id) => { v.sel = id; draw(); };
  v.m = window.ArkismModels(ctx);
  v.draw = draw; v.ctx = ctx;
  return v;
}
const settle = async (k = 40) => { for (let i = 0; i < k; i++) await flush(); };
const click = (root, t) => { const all = byText(root, t), n = all.find((x) => x.tagName === "BUTTON") || all[0]; assert.ok(n, `no node with text ${t}`); n.click(); return n; };
const label = (root, l) => root.all((x) => x.getAttribute("aria-label") === l)[0];
const dialog = () => document.body.children.at(-1);

test("the tab lists providers, accounts, quotas, CLI versions, keys and models", async () => {
  globalThis.ask = async () => true;
  const v = mk();
  await v.m.load();
  v.draw();
  const t = text(v.nodes.main);
  assert.match(t, /5시간 한도/); assert.match(t, /주간 한도 · fable/); assert.match(t, /일일 한도 · gemini-2\.5/);
  assert.match(t, /Codex 1\.0 · npm/); assert.match(t, /새 버전 1\.1/); assert.match(t, /Claude Code 2 · odd/); assert.match(t, /지난 업데이트 실패: 알 수 없음/);
  assert.match(t, /Gemini CLI를 한 번 실행하면/); assert.match(t, /zz 로그인을 다시/); assert.match(t, /CLI 로그인을 다시/);
  assert.match(t, /GPT 5/); assert.match(t, /직접 추가/); assert.match(t, /시험 중/); assert.match(t, /1\.2초/); assert.match(t, /3개 중 2개 켜짐/);
  const side = text(v.nodes.side);
  assert.match(side, /••••abcd {2}· {2}\$30\/월/); assert.match(side, /x\/v1 · 방금/); assert.match(side, /서버에 저장하는 중/); assert.match(side, /저장 실패: 알 수 없음/); assert.match(side, /다시 넣어 주세요/);
  // AI 도구 기본 모델 moved from this title row to the top of 설정 › 에이전트 (pages.js, 29ace25); the tab only hands out the picker.
  assert.doesNotMatch(t, /AI 도구 기본 모델/);
  const pick = v.m.assistPicker();
  assert.equal(pick.getAttribute("aria-label"), "AI 도구 기본 모델");
  // xAI has no login or key: its model waits behind 「연결 안 된 모델도 보기」 (model-pick.js), then shows greyed with a way to connect
  assert.deepEqual([...pick.options].map((o) => o.value), ["", "\u0000sub", "anthropic|opus", "openai|gpt-5", "openai|hand", "\u0000api", "openai|api|gpt-5", "openai|api|hand", "custom-abc|m1", window.ArkismModelPick.MORE]);
  assert.equal(pick.value, "openai|gpt-5");
  pick.value = window.ArkismModelPick.MORE; pick.fire("change");
  assert.equal(pick.value, "openai|gpt-5");
  assert.deepEqual([...pick.options].map((o) => o.value), ["", "\u0000sub", "anthropic|opus", "openai|gpt-5", "openai|hand", "\u0000api", "openai|api|gpt-5", "openai|api|hand", "custom-abc|m1", "xai|grok", window.ArkismModelPick.CONNECT]);
  assert.equal(pick.options.find((o) => o.value === "xai|grok").disabled, true);
  assert.deepEqual(v.m.enabledModels(), ["opus", "gpt-5", "hand", "grok", "m1"]);
  assert.deepEqual(v.m.enabledByProvider().map((p) => p.id), ["anthropic", "openai", "xai", "custom-abc"]);
  // each provider heading carries its 모델 설정 chip logo: the brand tile, or the stack fallback for xAI and custom ones
  const heads = pick.children.filter((c) => c.tagName === "OPTGROUP");
  assert.deepEqual(heads.map((g) => g.logo.className), ["agent-tile", "agent-tile", "agent-tile", "agent-tile mono-logo", "agent-tile mono-logo"]); // OpenAI twice: its login, its key
  // every provider draws its parts
  for (const id of ["anthropic", "google", "zai", "xai", "custom-abc"]) { v.pick(id); assert.match(text(v.nodes.main), /계정/); }
  assert.match(text(v.nodes.main), /직접 추가한 제공자는 키로만 연결해요/);
  v.pick("xai");
  assert.match(text(v.nodes.side), /저장된 키가 없어요\./);
  v.pick("anthropic");
  assert.match(text(v.nodes.side), /구독 로그인만 쓰면/);
  assert.match(text(v.nodes.main), /Claude Code 3 · 자체 업데이트/);
});

test("a program update nobody answers says so and gives the button back, which goes on with the same request", async () => {
  const quiet = "서버 실행기가 아직 답하지 않았어요. 잠시 뒤 다시 눌러 주세요.";
  const busy = (v) => /업데이트 중…/.test(text(v.nodes.main)), offered = (v) => v.nodes.main.all((x) => x.tagName === "BUTTON" && x.textContent === "CLI 업데이트").length > 0;
  const v = mk({ outcome: "stay" });
  await v.m.load(); v.draw();
  click(v.nodes.main, "CLI 업데이트"); await flush();
  assert.ok(busy(v) && !offered(v));
  await settle(400);
  assert.equal(v.notes.at(-1), quiet);
  assert.ok(!busy(v) && offered(v), "after the wait the row offers the update again");
  // the server still holds the first request and refuses a second one: the press waits for the first one
  v.fail["/v1/providers/cli_update"] = "revision_conflict";
  click(v.nodes.main, "CLI 업데이트"); await flush(); await flush(); await flush();
  assert.match(v.notes.at(-1), /Codex 업데이트를 요청했어요/);
  assert.ok(busy(v));
  v.outcome = "done"; await settle();
  assert.equal(v.notes.at(-1), "Codex를 업데이트했어요.");
  assert.equal(v.server.requests.filter((q) => q.kind === "cli_update" && q.cli === "codex").length, 1);
  // the page is loaded again: an old request without an answer does not hold the row, a fresh one is waited for
  for (const [age, fresh] of [[600000, false], [30000, true]]) {
    const w = mk({ outcome: "stay" });
    w.server.requests.push({ id: "q1", kind: "cli_update", cli: "codex", status: "pending", requested_at: new Date(Date.now() - age).toISOString() });
    await w.m.load(); w.draw();
    assert.equal(busy(w), fresh); assert.equal(offered(w), !fresh);
    await settle(400);
    assert.ok(!busy(w) && offered(w));
    assert.deepEqual(w.notes, fresh ? [quiet] : []);
  }
});

test("the runner's codes are said in words", async () => {
  const v = mk({ outcome: "stay" });
  Object.assign(v.server.requests.find((q) => q.id === "r5"), { error: "x" });
  Object.assign(v.server.requests.find((q) => q.id === "r6"), { error: "command_failed" });
  await v.m.load(); v.draw();
  assert.match(text(v.nodes.main), /지난 업데이트 실패: 설치 명령이 실패했어요/);
  click(v.nodes.main, "CLI 업데이트"); await flush();
  Object.assign(v.server.requests.at(-1), { status: "failed", error: "timeout" });
  await settle();
  assert.equal(v.notes.at(-1), "업데이트하지 못했어요: 제시간에 끝나지 않았어요");
});

test("an old server says the tab is unsupported; a missing report says the runner has not reported", async () => {
  const v = mk();
  v.fail["/v1/providers?"] = Object.assign(new Error("HTTP 404"), { status: 404 });
  assert.equal(await v.m.load(), null);
  v.draw();
  assert.match(text(v.nodes.main), /아직 계정·모델 정보를 보내지 않아요/);
  const w = mk();
  w.state.data.providers = { providers: [{ id: "zz", name: "ZZ" }] };
  w.draw();
  assert.match(text(w.nodes.main), /아직 보고하지 않았어요/);
  assert.match(text(w.nodes.main), /서버 실행기가 알려 준 모델이 없어요/);
  const fresh = mk();
  fresh.state.data.providers = undefined;
  assert.deepEqual(fresh.m.enabledModels(), []);
});

test("a server that is away for a moment is not called old and takes no account off the screen", async () => {
  const away = new Error("server_unreachable");
  const v = mk({ fail: { "/v1/providers?": away } });
  await v.m.load(); v.draw(); // nothing was read yet
  assert.match(text(v.nodes.main), /계정·모델 정보를 불러오지 못했어요 \(서버에 닿지 못했어요\)\./);
  assert.doesNotMatch(text(v.nodes.main), /새 버전으로 바꾸면/);
  delete v.fail["/v1/providers?"];
  await v.m.load(); v.draw();
  assert.match(text(v.nodes.main), /Codex 1\.0/);
  v.fail["/v1/providers?"] = away;
  await v.m.load(); v.draw();
  assert.match(text(v.nodes.main), /Codex 1\.0/);
  assert.doesNotMatch(text(v.nodes.main), /새 버전으로 바꾸면|불러오지 못했어요/);
  v.state.server = "https://other.example"; // the accounts of one server are never shown for another
  await v.m.load(); v.draw();
  assert.doesNotMatch(text(v.nodes.main), /Codex 1\.0/);
});

test("models: test a connection, switch, add, remove, rename and filter", async () => {
  const v = mk();
  await v.m.load(); v.draw();
  const main = () => v.nodes.main;
  // connection test: done, failed, no answer, error
  label(main(), "gpt-5 연결 시험").click(); await settle();
  assert.match(v.notes.at(-1), /gpt-5 연결 정상 · 응답 받음/);
  v.outcome = "failed"; label(main(), "gpt-5 연결 시험").click(); await settle();
  assert.match(v.notes.at(-1), /gpt-5 시험 실패: 알 수 없음/);
  v.outcome = "stay"; label(main(), "gpt-5 연결 시험").click(); await settle(1000);
  assert.match(v.notes.at(-1), /아직 답하지 않았어요/);
  v.outcome = "done";
  v.fail["/v1/providers/test"] = "access_denied"; label(main(), "gpt-5 연결 시험").click(); await settle();
  assert.equal(v.notes.at(-1), "이 계정은 모델·키 설정을 바꿀 수 없어요.");
  delete v.fail["/v1/providers/test"];
  click(main(), "연결 시험"); await settle(); // the account's own test button
  // switches
  label(main(), "gpt-5 켜기").click(); await settle();
  assert.equal(v.calls.at(-1)[1].enabled, false);
  v.fail["/v1/providers/models"] = "odd"; label(main(), "gpt-5 켜기").click(); await settle();
  assert.equal(v.notes.at(-1), "처리하지 못했어요 (알 수 없는 문제가 생겼어요).");
  delete v.fail["/v1/providers/models"];
  // models come from 새로고침 only: no hand-typed 모델 추가
  assert.equal(main().all((x) => x.tagName === "BUTTON" && x.textContent === "모델 추가").length, 0);
  // remove a hand-added model, asked first
  globalThis.ask = async () => false; label(main(), "hand 빼기").click(); await settle();
  globalThis.ask = async () => true; label(main(), "hand 빼기").click(); await settle();
  assert.deepEqual(v.calls.at(-1)[1].remove, true);
  // rename a model: cancel, save, fail
  globalThis.askText = async () => null; label(main(), "gpt-5 이름 고치기").click(); await settle();
  globalThis.askText = async () => " 새 이름 "; label(main(), "gpt-5 이름 고치기").click(); await settle();
  assert.equal(v.calls.at(-1)[1].label, "새 이름");
  v.fail["/v1/providers/labels"] = "secret_detected"; label(main(), "gpt-5 이름 고치기").click(); await settle();
  assert.equal(v.notes.at(-1), "이름이나 주소에 키처럼 보이는 값이 있어요.");
  // account name: save, fail
  const nameIn = label(main(), "계정 이름"); nameIn.value = "회사"; click(main(), "이름 저장"); await settle();
  assert.equal(v.notes.at(-1), "secret_detected" === v.fail["/v1/providers/labels"] ? "이름이나 주소에 키처럼 보이는 값이 있어요." : "이름을 저장했어요.");
  delete v.fail["/v1/providers/labels"];
  click(main(), "이름 저장"); await settle();
  assert.equal(v.notes.at(-1), "이름을 저장했어요.");
  // the filter hides rows, keeps its text over a redraw and refocuses
  const f = label(main(), "모델 찾기");
  f.fire("focus"); f.value = "GPT"; f.fire("input");
  assert.equal(main().all((x) => x.classList.contains("mp-model-row")).filter((r) => !r.hidden).length, 1);
  f.fire("blur", { relatedTarget: null });
  v.draw();
  assert.equal(label(main(), "모델 찾기").focused, true);
  document.activeElement = dom.el("input"); v.draw(); document.activeElement = null;
  label(main(), "모델 찾기").fire("blur", { relatedTarget: {} });
  label(main(), "모델 찾기").value = ""; label(main(), "모델 찾기").fire("input");
});

test("직접 추가 providers list the turned-on models first and toggle by adding or removing", async () => {
  const v = mk();
  await v.m.load(); v.draw();
  v.pick("custom-abc");
  const rows = v.nodes.main.all((x) => x.classList.contains("mp-model-row")).map((r) => r.dataset.model);
  assert.deepEqual(rows, ["m1", "m2"]);
  label(v.nodes.main, "m1 켜기").click(); await settle();
  assert.equal(v.calls.at(-1)[1].remove, true);
  label(v.nodes.main, "m2 켜기").click(); await settle();
  assert.equal(v.calls.at(-1)[1].add, true);
  const many = mk();
  many.state.data.providers = { ...serverDoc(), providers: [{ id: "custom-zz", name: "Many", models: Array.from({ length: 25 }, (_, i) => `x${i}`) }] };
  many.pick("custom-zz");
  assert.equal(label(many.nodes.main, "모델 찾기").placeholder, "모델 25개에서 찾기");
  // a keyless endpoint reads 키 없음 from its empty last4, and its extra headers show by name only
  const bare = mk();
  bare.state.data.providers = { ...serverDoc(), providers: [{ id: "custom-zz", name: "집", custom: true, accounts: [], models: [],
    keys: [{ id: "k3", name: "집", last4: "", header_names: ["X-Gateway-Token"] }] }] };
  bare.pick("custom-zz");
  assert.match(text(bare.nodes.main), /키 없음 · 헤더 X-Gateway-Token/);
});

test("accounts: refresh, CLI update, account help and key removal", async () => {
  const v = mk({ mode: "local" });
  await v.m.load(); v.draw();
  const main = () => v.nodes.main;
  assert.match(main().all((x) => x.textContent === "새로고침")[0].title, /이 PC에서 방금 확인/);
  window.__TAURI__ = { core: { invoke: async () => { throw new Error("x"); } } };
  click(main(), "새로고침"); await settle();
  assert.match(v.notes.at(-1), /한도와 모델 목록을 새로 받지 못했어요/);
  window.__TAURI__ = { core: { invoke: async () => ({}) } };
  assert.ok(main().all((x) => x.tagName === "BUTTON" && x.textContent === "새로고침").length >= 2, "the 모델 card's button says 새로고침 too");
  click(main(), "새로고침"); await settle();
  delete window.__TAURI__;
  click(main(), "새로고침"); await settle();
  // CLI update: done, failed, conflict, other error, a reply without providers
  click(main(), "CLI 업데이트"); await settle();
  assert.equal(v.notes.at(-1), "Codex를 업데이트했어요.");
  v.outcome = "failed"; click(main(), "CLI 업데이트"); await settle();
  assert.equal(v.notes.at(-1), "업데이트하지 못했어요: 알 수 없음");
  v.outcome = "done";
  for (const [err, re] of [["revision_conflict", /이미 업데이트 중/], ["boom", /처리하지 못했어요/]]) {
    v.fail["/v1/providers/cli_update"] = err; click(main(), "CLI 업데이트"); await settle();
    assert.match(v.notes.at(-1), re);
  }
  delete v.fail["/v1/providers/cli_update"];
  v.noProviders = true; v.outcome = "stay"; click(main(), "CLI 업데이트"); await flush();
  assert.match(v.notes.at(-1), /이 PC에서 설치하면/);
  v.noProviders = false;
  assert.match(text(main()), /업데이트 중…/); // the queued request is waited for
  v.outcome = "done"; await settle();
  // account help: with CLIs, then 키 넣기 opens the key dialog
  click(main(), "계정 추가");
  assert.match(text(dialog()), /Codex CLI/); assert.match(text(dialog()), /zz login/);
  click(dialog(), "키 넣기");
  assert.match(text(dialog()), /OpenAI API 키 추가/);
  dialog().close();
  v.pick("xai"); click(main(), "계정 추가");
  assert.match(text(dialog()), /xAI는 API 키로 연결해요/);
  dialog().close();
  // key removal: asked, done, failed, error
  v.pick("openai");
  globalThis.ask = async () => false; label(v.nodes.side, "업무 키 지우기").click(); await settle();
  globalThis.ask = async () => true;
  label(v.nodes.side, "업무 키 지우기").click(); await settle();
  v.outcome = "failed"; label(v.nodes.side, "업무 키 지우기").click(); await settle();
  assert.equal(v.notes.at(-1), "지우지 못했어요: 알 수 없음");
  v.fail["/v1/providers/keys/remove"] = "invalid_request"; label(v.nodes.side, "업무 키 지우기").click(); await settle();
  assert.match(v.notes.at(-1), /^서버가 받지 않는 값이 있어요/);
  const plain = mk(); plain.state.data.providers = { ...serverDoc(), collected_at: "" }; plain.draw();
  assert.equal(plain.nodes.main.all((x) => x.textContent === "새로고침")[0].title, "지금 확인");
  const srv = mk(); await srv.m.load(); srv.draw();
  assert.match(srv.nodes.main.all((x) => x.textContent === "새로고침")[0].title, /서버에서 방금 확인/);
  // On a server 새로고침 queues models_refresh for the runner and waits for its answer.
  const btn = () => srv.nodes.main.all((x) => x.tagName === "BUTTON" && x.textContent === "새로고침")[0];
  srv.outcome = "done"; btn().click(); await settle();
  assert.equal(srv.calls.filter(([p]) => p === "/v1/providers/models_refresh").length, 1);
  const before = srv.notes.length;
  srv.outcome = "failed"; btn().click(); await settle();
  assert.equal(srv.notes.at(-1), "모델 목록을 새로 받지 못했어요: 알 수 없음");
  srv.outcome = "stay"; btn().click(); await settle(400);
  assert.match(srv.notes.at(-1), /서버 실행기가 아직 답하지 않았어요/);
  // One already waiting is not an error: the button follows that request instead.
  srv.fail["/v1/providers/models_refresh"] = "revision_conflict";
  const shown = srv.notes.length; btn().click(); await settle(400);
  assert.equal(srv.notes.length, shown + 1, "the waiting refresh is followed");
  assert.match(srv.notes.at(-1), /서버 실행기가 아직/);
  // The stand-in settles on every read: keep it pending through the lookup, then let the first poll see it fail.
  btn().click(); await flush(); srv.outcome = "failed"; await settle();
  assert.equal(srv.notes.at(-1), "모델 목록을 새로 받지 못했어요: 알 수 없음", "the waiting refresh's outcome is shown");
  // A conflict with nothing pending (full list, write clash) does not follow an old finished refresh.
  const settled = srv.notes.length; btn().click(); await settle();
  assert.deepEqual(srv.notes.slice(settled), ["서버가 새로고침 요청을 받지 않았어요. 잠시 뒤 다시 눌러 주세요."]);
  assert.ok(srv.notes.length > before);
});

test("provider rows and AI 도구 headings show the LobeHub mark by id, name or key base URL, else the generic logo", async () => {
  window.ArkismBrand = { kindLabel: () => "", mark: (n) => (/^(anthropic|xai|deepseek)/.test(String(n).toLowerCase()) ? dom.el("i", `mark-${n}`) : null) };
  try {
    const v = mk();
    v.server.providers.find((p) => p.id === "custom-abc").keys[0].base_url = "https://api.deepseek.com/v1";
    await v.m.load(); v.draw();
    const marks = v.m.providers().map((p) => v.m.logo(p).children[0]?.className).filter((c) => /^mark-/.test(c || ""));
    assert.deepEqual(marks, ["mark-anthropic", "mark-xai", "mark-deepseek.com"]); // OpenAI and Google: no mark here, their KNOWN logo
    const pick = v.m.assistPicker();
    pick.value = window.ArkismModelPick.MORE; pick.fire("change"); // xAI is not connected: shown after the toggle
    const heads = pick.children.filter((c) => c.tagName === "OPTGROUP");
    assert.deepEqual(heads.map((g) => g.logo.children[0]?.className || g.logo.className), ["mark-anthropic", "agent-tile", "agent-tile", "mark-deepseek.com", "mark-xai"]); // OpenAI twice: its login, its key
  } finally { delete window.ArkismBrand; }
});

test("AI 도구 기본 모델 saves the provider and model, falls back to the server default, and keeps an old pick", async () => {
  const v = mk();
  await v.m.load(); v.draw();
  // 설정 › 에이전트 mounts the picker (pages.js); a fresh one stands in for each redraw there.
  const host = dom.el("div"), mount = () => host.replaceChildren(v.m.assistPicker());
  const sel = () => label(host, "AI 도구 기본 모델");
  for (const [value, re] of [["anthropic|opus", /Anthropic의 opus로/], ["", /서버 기본 모델로/], ["nobody|zz", /이제 zz로/]]) {
    mount(); sel().value = value; sel().fire("change"); await settle();
    assert.match(v.notes.at(-1), re);
  }
  mount(); v.fail["/v1/providers/assist_model"] = "odd"; sel().value = ""; sel().fire("change"); await settle();
  assert.equal(sel().value, "openai|gpt-5");
  v.server.assist_model = "gone"; v.server.assist_provider = ""; mount();
  assert.ok(sel().options.some((o) => o.value === "|gone"));
});

test("a provider with a login and a key is two picker groups, subscription and API, and the pick saves its billing", async () => {
  const v = mk();
  v.server.providers[0].accounts[0].plan = "pro";
  v.server.role_defaults = { extract: "haiku" };
  await v.m.load();
  const sel = v.m.assistPicker();
  const heads = sel.children.filter((c) => c.tagName === "OPTGROUP" && c.label === "OpenAI");
  assert.deepEqual(heads.map((g) => g.dataset.badges), ["Pro", "API"]);
  const vals = sel.options.map((o) => o.value).filter(Boolean);
  assert.equal(new Set(vals).size, vals.length, "every option saves its own value");
  assert.equal(sel.value, "openai|gpt-5"); // a pick saved before the choice reads as the subscription
  // the POST answer leaves out role_defaults (the server adds them only on a read): the last read's stay
  v.server = { ...v.server }; delete v.server.role_defaults; // mk's stand-in answers every POST with v.server
  sel.value = "openai|api|hand"; sel.fire("change"); await settle();
  assert.deepEqual(v.calls.at(-1), ["/v1/providers/assist_model", { scope: { project_id: "p" }, model: "hand", provider: "openai", via: "api" }]);
  assert.deepEqual(v.state.data.providers.role_defaults, { extract: "haiku" });
  const again = v.m.assistPicker();
  again.value = "openai|hand"; again.fire("change"); await settle();
  assert.deepEqual(v.calls.at(-1), ["/v1/providers/assist_model", { scope: { project_id: "p" }, model: "hand", provider: "openai", via: "subscription" }]);
  v.m.publish({ ...v.server, assist_model: "gpt-5", assist_provider: "openai", assist_via: "api" });
  assert.equal(v.m.assistPicker().value, "openai|api|gpt-5"); // a key pick reads back on the API group
});

// Google's models run through two programs: each is a provider of its own here, with its own sign-in and models.
const google = (agy, keys = []) => ({ id: "google", name: "Google", kind: "subscription", keys, models: ["gemini-3-flash", "antigravity-gemini-x", "antigravity-claude-opus-5-5"],
  accounts: [{ id: "g1", cli: "gemini", label: "Gemini CLI", status: "expired" }, { id: "g2", cli: "agy", label: "Antigravity", status: "connected", ...agy }] });

test("Gemini CLI and Antigravity are two providers, and a key pays for Gemini CLI's models only", async () => {
  const v = mk();
  v.server.providers.push(google({}, [{ id: "k9", name: "g", last4: "2222" }]));
  await v.m.load();
  const mine = (list) => list.filter((p) => p.id === "google").map((p) => [v.m.rowKey(p), p.name, p.usable, p.billing, p.models]);
  const own = ["antigravity-gemini-x", "antigravity-claude-opus-5-5"];
  assert.deepEqual(mine(v.m.enabledByProvider()), [["google:gemini", "Google", true, undefined, ["gemini-3-flash"]], ["google:agy", "Antigravity", true, undefined, own]]);
  assert.deepEqual(mine(v.m.pickerGroups()), [["google:gemini", "Google", true, "api", ["gemini-3-flash"]], ["google:agy", "Antigravity", true, "subscription", own]]);
  const gemini = v.m.agentSource("gemini"), agy = v.m.agentSource("antigravity");
  assert.deepEqual([gemini.main.id, gemini.keys.length, agy.main.id, agy.keys.length], ["g1", 1, "g2", 0]);
  assert.deepEqual(v.m.looseProviders(new Set(["google:gemini"])).filter((p) => p.id === "google").map(v.m.rowKey), ["google:agy"]);
  // the models read without the prefix, and there is no place for a key
  v.nodes.main.replaceChildren(...v.m.providerDetail(agy.p));
  const t = text(v.nodes.main);
  assert.match(t, /Antigravity · 구독 계정이에요/); assert.match(t, /claude-opus-5-5/);
  assert.doesNotMatch(t, /antigravity-|gemini-3-flash|키 넣기|저장된 키/);
  v.ctx.render = () => {};
  label(v.nodes.main, "gemini-x 연결 시험").click(); await settle();
  assert.deepEqual(v.calls.find(([p]) => p === "/v1/providers/test")[1].model, "antigravity-gemini-x");
  assert.match(v.notes[0], /^gemini-x에 시험 문장을/);
  // each filter keeps its own text
  const filter = label(v.nodes.main, "모델 찾기");
  filter.value = "claude"; filter.fire("input");
  v.nodes.main.replaceChildren(...v.m.providerDetail(gemini.p));
  assert.equal(label(v.nodes.main, "모델 찾기").value, "");
});

test("the way to sign in to Antigravity: a command, on a server the one without a browser", async () => {
  for (const [mode, command, words] of [["server", "agy login --no-browser", /서버에서 한 번 해 두면/], ["local", "agy login", /터미널에서 아래 명령으로 로그인하세요/]]) {
    const v = mk({ mode });
    v.server.providers.push(google({ status: "missing" }));
    await v.m.load();
    window.__TAURI__ = { core: { invoke: async () => null } };
    try {
      const agy = v.m.agentSource("antigravity"), gemini = v.m.agentSource("gemini");
      const codes = (root) => root.all((x) => x.tagName === "CODE").map((x) => x.textContent);
      v.nodes.main.replaceChildren(...v.m.providerDetail(agy.p));
      assert.ok(codes(v.nodes.main).includes(command), mode); // under the account row
      assert.match(text(v.nodes.main), /로그인하면 이 모델들을 쓸 수 있어요/);
      v.m.openAccountHelp(agy.p);
      assert.deepEqual(codes(dialog()), [command]);
      assert.match(text(dialog()), words); assert.match(text(dialog()), /Antigravity 계정 추가.*Antigravity CLI/);
      assert.doesNotMatch(text(dialog()), /키 넣기|개인 Google 계정/);
      dialog().close();
      // whoever is sent to Gemini CLI reads that personal accounts moved
      v.nodes.main.replaceChildren(...v.m.providerDetail(gemini.p));
      assert.match(text(v.nodes.main), /Gemini CLI를 한 번 실행하면.*개인 Google 계정은 이제 Gemini CLI 대신 Antigravity에 로그인해요/);
      v.m.openAccountHelp(gemini.p);
      assert.match(text(dialog()), /개인 Google 계정은 이제/); assert.match(text(dialog()), /키 넣기/);
      dialog().close();
    } finally { delete window.__TAURI__; }
  }
});

test("where Google keeps Gemini from this computer, the account, its models and the pickers say so", async () => {
  const v = mk();
  v.server.providers.push(google({ blocked: "region" }));
  await v.m.load();
  const agy = v.m.agentSource("antigravity");
  for (const parts of [v.m.providerDetail(agy.p), [v.m.agentAccounts(agy, "Antigravity")], [v.m.modelsCard(agy.p, true)]]) {
    v.nodes.main.replaceChildren(...parts);
    assert.ok(text(v.nodes.main).includes(v.m.REGION));
    assert.doesNotMatch(text(v.nodes.main), /로그인 필요|사용 한도를 알려 주지 않아요/);
  }
  const group = v.m.pickerGroups().find((p) => v.m.rowKey(p) === "google:agy");
  assert.deepEqual([group.usable, group.why, group.badges], [false, v.m.REGION, []]);
  assert.equal(v.m.enabledByProvider().find((p) => v.m.rowKey(p) === "google:gemini").why, "", "Gemini CLI is only signed out");
  // a second, unblocked sign-in would still work
  agy.p.accounts.push({ id: "g3", cli: "agy", status: "connected" });
  assert.ok(v.m.usable(agy.p));
});

test("a login's tier reads from what the CLI reports, and an unknown tier says only 구독", () => {
  const v = mk();
  for (const [plan, name] of [["pro", "Pro"], ["max", "Max"], ["Claude Max", "Max"], ["default_claude_max_20x", "Max"], ["ultra", "Ultra"], ["ULTRA", "Ultra"], ["super_grok", "SuperGrok"], ["galaxy", ""], ["", ""], [null, ""]]) {
    assert.equal(v.m.planName(plan), name, String(plan));
    assert.equal(v.m.subscriptionLabel(plan), name || "구독", String(plan));
  }
});

test("key dialog: peek, test, pick found models and save", async () => {
  const v = mk();
  await v.m.load(); v.draw();
  click(v.nodes.side, "키 추가");
  let d = dialog();
  const key = d.all((x) => x.placeholder === "키를 붙여 넣어요")[0], budget = d.all((x) => x.placeholder === "$30")[0];
  const err = () => d.all((x) => x.classList.contains("form-error"))[0].textContent;
  click(d, "보기"); assert.equal(key.type, "text"); click(d, "숨기기"); assert.equal(key.type, "password");
  click(d, "연결 테스트"); assert.equal(err(), "키를 먼저 넣어 주세요.");
  key.value = "sk-12345678"; budget.value = "10";
  click(d, "연결 테스트"); await settle();
  assert.match(text(d), /모델 2개를 찾았어요/);
  click(d, "m-a"); click(d, "m-a"); click(d, "m-b");
  v.outcome = "failed"; click(d, "연결 테스트"); await settle();
  assert.match(text(d), /연결하지 못했어요/);
  v.outcome = "stay"; click(d, "연결 테스트"); await settle(1000);
  assert.match(text(d), /답이 없어요/);
  v.outcome = "done";
  v.fail["/v1/providers/keys"] = "boom"; click(d, "연결 테스트"); await settle();
  assert.match(err(), /처리하지 못했어요 \(알 수 없는 문제가 생겼어요\)/);
  // submit: other buttons, empty key, a server error, then a save that turns off the unpicked model
  const form = d.all((x) => x.tagName === "FORM")[0];
  form.fire("submit", { submitter: { value: "cancel" } });
  key.value = ""; form.fire("submit", { submitter: { value: "save" } }); assert.equal(err(), "키를 넣어 주세요.");
  key.value = "sk-12345678"; form.fire("submit", { submitter: { value: "save" } }); await settle();
  assert.match(err(), /처리하지 못했어요 \(알 수 없는 문제가 생겼어요\)/);
  delete v.fail["/v1/providers/keys"];
  form.fire("submit", { submitter: { value: "save" } }); await settle();
  assert.equal(v.notes.at(-1), "키를 저장했어요.");
  assert.ok(v.calls.some(([p, b]) => p === "/v1/providers/models" && b.model === "m-b" && b.enabled === false));
  // saves that fail or never settle
  for (const [outcome, re] of [["failed", /저장하지 못했어요: 알 수 없음/], ["stay", /아직 저장되지 않았어요/]]) {
    click(v.nodes.side, "키 추가"); d = dialog();
    v.outcome = outcome;
    d.all((x) => x.placeholder === "키를 붙여 넣어요")[0].value = "sk-12345678";
    d.all((x) => x.tagName === "FORM")[0].fire("submit", { submitter: { value: "save" } }); await settle(1000);
    assert.match(v.notes.at(-1), re);
  }
  v.outcome = "done";
});

test("key dialog for Z.ai checks the https address; a new provider needs an address and starts with the picked models", async () => {
  const v = mk();
  await v.m.load(); v.draw();
  v.pick("zai"); click(v.nodes.side, "키 추가");
  let d = dialog();
  const field = (dd, p) => dd.all((x) => x.placeholder === p)[0];
  const err = (dd) => dd.all((x) => x.classList.contains("form-error"))[0].textContent;
  field(d, "키를 붙여 넣어요").value = "k"; field(d, "https://…/v1").value = "http://z.ai";
  click(d, "연결 테스트"); assert.match(err(d), /https:\/\/로 시작/);
  d.all((x) => x.tagName === "FORM")[0].fire("submit", { submitter: { value: "save" } }); assert.match(err(d), /https:\/\/로 시작/);
  d.close();
  // 제공자 추가: the way chooser. 구독요금제 hands over to the CLI picker, API 키 opens the picked provider's key dialog.
  let picked = null, subscribed = 0;
  const choose = (way, provider) => {
    v.m.addProvider((pid) => { picked = pid; }, () => { subscribed++; });
    const c = dialog();
    assert.match(text(c), /제공자 추가.*구독요금제.*API 키.*엔드포인트/);
    if (way) click(c, way);
    if (provider) click(c, provider);
    c.all((x) => x.tagName === "FORM")[0].fire("submit", { submitter: { value: "ok" } });
    return c;
  };
  choose(); assert.equal(subscribed, 1);
  v.m.addProvider(() => {}, () => { subscribed++; }); dialog().all((x) => x.tagName === "FORM")[0].fire("submit", { submitter: { value: "cancel" } });
  assert.equal(subscribed, 1);
  const c = choose("API 키", "Google");
  assert.ok(c.all((x) => x.classList?.contains("chip") && x.classList.contains("active")).some((x) => /Google/.test(text(x))));
  d = dialog(); assert.match(text(d), /Google API 키 추가/); d.close();
  // 엔드포인트 → a custom provider: the address is needed, the key is not, and 설정 › 에이전트 is told which row to open
  choose("엔드포인트");
  d = dialog();
  assert.match(text(d), /엔드포인트 추가/);
  assert.equal(field(d, "http://localhost:11434/v1").focused, true);
  // the only folded part is 고급 · 요청 헤더 (a gateway's sign-in), kept like the key
  assert.deepEqual(d.all((x) => x.tagName === "DETAILS").map((x) => text(x).slice(0, 13)), ["고급 · 요청 헤더 추가"]);
  assert.ok(!/월 예산/.test(text(d)));
  const form = d.all((x) => x.tagName === "FORM")[0];
  click(d, "연결 테스트"); assert.equal(err(d), "주소를 먼저 넣어 주세요.");
  form.fire("submit", { submitter: { value: "save" } }); assert.equal(err(d), "주소를 넣어 주세요.");
  field(d, "http://localhost:11434/v1").value = "http://my:11434/v1";
  field(d, "X-Gateway-Token").value = "Authorization"; field(d, "값").value = "Basic x";
  click(d, "연결 테스트"); assert.match(err(d), /헤더 이름은 영문·숫자·-로/);
  field(d, "X-Gateway-Token").value = "X-Gateway-Token"; field(d, "값").value = "gw-secret";
  click(d, "연결 테스트"); await settle();
  assert.match(text(d), /연결됐어요 · 모델 2개를 찾았어요.*쓸 모델을 눌러 켜요/);
  const headers = [{ name: "X-Gateway-Token", value: "gw-secret" }];
  assert.ok(v.calls.some(([p, b]) => p === "/v1/providers/keys" && b.test_only && b.key === "" && b.base_url === "http://my:11434/v1" && JSON.stringify(b.headers) === JSON.stringify(headers)));
  click(d, "m-a"); // turn one on
  form.fire("submit", { submitter: { value: "save" } }); await settle();
  assert.ok(v.calls.some(([p, b]) => p === "/v1/providers/keys" && !b.test_only && b.key === "" && b.name === "my:11434" && JSON.stringify(b.headers) === JSON.stringify(headers)));
  assert.equal(field(d, "값").value, ""); // the value does not stay in the closed dialog
  assert.ok(v.calls.some(([p, b]) => p === "/v1/providers/models" && b.provider === "custom-abcdef123456" && b.model === "m-a" && b.add));
  assert.ok(!v.calls.some(([, b]) => b?.model === "m-b" && b?.provider === "custom-abcdef123456"));
  assert.equal(picked, "custom-abcdef123456");
  // a custom key reply without a key id still names a provider
  v.server.requests.push({ id: "q-last", status: "done" });
  v.m.openKeyDialog({ id: "custom", name: "C", custom: true });
  d = dialog(); field(d, "sk-…").value = "k-12345678"; field(d, "http://localhost:11434/v1").value = "https://a";
  v.ctx.request = async (path) => (path.startsWith("/v1/providers?") ? { providers: v.server } : { providers: { ...v.server, requests: [{ id: "q-last" }] } });
  d.all((x) => x.tagName === "FORM")[0].fire("submit", { submitter: { value: "save" } }); await settle();
  assert.equal(v.notes.at(-1), "키를 저장했어요.");
});

test("the key form names the field that is wrong, goes to it and sends nothing", async () => {
  const v = mk();
  await v.m.load(); v.draw();
  const check = (d, input, value, re, good = "") => {
    for (const press of [() => click(d, "연결 테스트"), () => d.all((x) => x.tagName === "FORM")[0].fire("submit", { submitter: { value: "save" } })]) {
      input.value = value; input.focused = false; press();
      assert.match(d.all((x) => x.classList.contains("form-error"))[0].textContent, re);
      assert.equal(input.focused, true, String(re));
    }
    input.value = good;
  };
  const field = (d, p) => d.all((x) => x.placeholder === p)[0];
  const before = v.calls.length;
  v.m.openKeyDialog({ id: "custom", name: "C", custom: true });
  let d = dialog();
  for (const bad of ["주소아님", "localhost:11434/v1", "ftp://x", "http://a b", "https://"]) check(d, field(d, "http://localhost:11434/v1"), bad, /^주소는 http:\/\/나 https:\/\/로 시작하고/, "http://a");
  check(d, field(d, "http://localhost:11434/v1"), `http://${"a".repeat(200)}`, /^주소가 너무 길어요/, "http://a");
  check(d, field(d, "sk-…"), "a b c d e f g", /^키를 다시 확인해 주세요/, "");
  check(d, field(d, "집 Ollama"), "우리 회사에서 함께 쓰는 아주 긴 이름의 서버예요", /^이름이 너무 길어요/, "집");
  d.close();
  v.pick("openai"); click(v.nodes.side, "키 추가"); d = dialog();
  check(d, field(d, "키를 붙여 넣어요"), "short", /^키를 다시 확인해 주세요/, "sk-12345678");
  check(d, field(d, "https://…/v1"), "주소아님", /^주소는 http/);
  assert.equal(d.all((x) => x.tagName === "DETAILS")[0].open, true, "the folded address opens");
  check(d, field(d, "$30"), "-1", /^월 예산은 0달러에서/);
  d.close();
  assert.deepEqual(v.calls.slice(before).filter(([p]) => p === "/v1/providers/keys"), []);
});

test("accounts: in-app login on this PC opens the CLI's sign-in, adds a second account and says what failed", async () => {
  const v = mk({ mode: "local" });
  await v.m.load(); v.draw();
  const calls = [];
  let reply = null;
  window.__TAURI__ = { core: { invoke: async (cmd, args) => { calls.push([cmd, args]); if (reply) throw new Error(reply); return null; } } };
  try {
    click(v.nodes.main, "계정 추가");
    assert.match(text(dialog()), /Codex로그인돼 있어요/);
    assert.match(text(dialog()), /Gemini CLI아직 로그인 안 됨/);
    click(dialog(), "다른 계정으로 로그인"); await settle();
    assert.deepEqual(calls.at(-1), ["agent_login", { cli: "codex", another: true, label: "Codex 2" }]);
    assert.match(text(dialog()), /Codex에 로그인했어요/);
    assert.equal(v.notes.at(-1), "Codex에 로그인했어요.");
    dialog().close();
    click(v.nodes.main, "계정 추가");
    reply = "login_terminal_missing";
    click(dialog(), "로그인"); await settle();
    assert.deepEqual(calls.at(-1)[1], { cli: "gemini", another: false, label: null });
    assert.match(text(dialog()), /터미널에서 아래 명령을 실행해 주세요/);
    reply = "login_timeout";
    click(dialog(), "로그인"); await settle();
    assert.match(text(dialog()), /10분 안에 로그인이 끝나지 않았어요/);
    assert.doesNotMatch(text(dialog()), /login_timeout/);
    dialog().close();
  } finally { delete window.__TAURI__; }
});
