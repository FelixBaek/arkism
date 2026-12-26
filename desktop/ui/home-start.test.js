// 홈 › 시작하기 and the memory extractor card (home-start.js): the words for each extractor state and the install record.
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const { extractorIssue, setupSummary, retryText, inventoryStatus, EXTRACTOR_CODES } = require("./home-start.js");

test("each extractor state and failure code turns into a plain sentence with the right fix", () => {
  assert.equal(extractorIssue(null), null, "nothing reported yet");
  assert.equal(extractorIssue({ extractor: { cli: "claude", state: "ready" } }), null);
  const cases = [
    [{ extractor: { cli: "claude", state: "login_needed" } }, /로그인이 필요해요/, "login", /Claude Code에 로그인/],
    [{ extractor: { cli: "codex", state: "missing" } }, /프로그램이 없어요/, "login", /Codex를 찾지 못해/],
    [{ extractor: { cli: "codex", state: "ready" }, analysis_run: { reason: "extractor_exit_1" } }, /답하지 않았어요/, "login", /Codex 로그인이 끝났거나/],
    [{ extractor: { cli: "codex", state: "ready" }, analysis_run: { reason: "extractor_missing" } }, /프로그램이 없어요/, "login", /Codex/],
    [{ extractor: { cli: "agy", state: "login_needed" } }, /로그인이 필요해요/, "login", /^Antigravity에 로그인하면/],
    [{ extractor: { cli: "claude", state: "missing" }, analysis_run: { reason: "extractor_region" } }, /Google이 Gemini를 막고 있어요$/, "model", /^다른 회사의 모델을 고르면/],
    [{ analysis_run: { error: "extractor_no_json" } }, /답을 읽지 못했어요/, "model", /다른 모델/],
    [{ analysis_run: { error: "extractor_no_key" } }, /API 키가 없어요/, "model", /구독으로 고르세요/],
    [{ analysis_run: { reason: "TimeoutExpired" } }, /너무 오래 걸렸어요/, "retry", /더 빠른 모델/],
    // an API model's address comes from the server's client.env, its key from 설정 › 에이전트 or the key file
    [{ extractor: { cli: "api", state: "not_configured" } }, /API 설정이 맞지 않아요/, "server", /ARKISM_REVIEW_BASE_URL.*설정 › 에이전트에 같은 주소로 저장.*ARKISM_REVIEW_API_KEY_FILE/],
    [{ analysis_run: { reason: "review_api_http_401" } }, /API 키를 거부했어요/, "server", /ARKISM_REVIEW_API_KEY_FILE.*설정 › 에이전트에 그 주소로 저장한 키/],
    [{ analysis_run: { reason: "review_api_http_429" } }, /사용 한도에 걸렸어요/, "server", /저절로 다시 해요/],
    [{ analysis_run: { reason: "review_api_http_503" } }, /연결하지 못했어요/, "server", /저절로 다시 해요/],
    [{ analysis_run: { reason: "review_api_http_404" } }, /받아들이지 않았어요/, "server", /모델 이름/]
  ];
  for (const [tools, title, action, text] of cases) {
    const r = extractorIssue(tools);
    assert.match(r.title, title); assert.equal(r.action, action); assert.match(r.text, text);
    assert.doesNotMatch(r.title + r.text, /extractor_|review_api_|TimeoutExpired/, "no raw code in the words");
  }
  assert.equal(extractorIssue({ analysis_run: { reason: "session_batch_wait" } }), null, "an ordinary wait is not an extractor problem");
});

test("every extractor failure code has a short sentence and exactly one of the four fixes", () => {
  assert.equal(EXTRACTOR_CODES.length, 13);
  for (const code of EXTRACTOR_CODES) {
    const tools = code === "login_needed" ? { extractor: { cli: "gemini", state: code } } : { extractor: { cli: "gemini", state: "ready" }, analysis_run: { error: code.endsWith("_") ? code + "137" : code } };
    const r = extractorIssue(tools);
    assert.ok(r, code);
    assert.ok(r.title && r.text && r.short, code);
    assert.ok(["login", "model", "retry", "server"].includes(r.action), code);
    assert.doesNotMatch(r.title + r.text + r.short, /extractor_|review_api_|TimeoutExpired|login_needed/, code);
  }
});

test("the install record names every connected agent, also when the last run changed no file, and keeps the backup path", () => {
  assert.equal(setupSummary(null), null);
  const ok = setupSummary({ ok: true, at: 1, summary: { installed: true, backup: "C:\\Users\\a\\.arkism\\backup\\1", agents: ["claude_code", "codex", "gemini", "antigravity"], files: ["C:\\Users\\a\\.codex\\config.toml"] } });
  assert.deepEqual(ok.agents, ["Claude Code", "Codex", "Gemini CLI", "Antigravity"]);
  assert.match(ok.backup, /backup/);
  assert.deepEqual(setupSummary({ ok: true, summary: { agents: ["cursor"], files: [], backup: "" } }).agents, ["Cursor"]);
  assert.deepEqual(setupSummary({ ok: false, error: "boom" }), { ok: false, agents: [], connected: [], skipped: [], backup: "", error: "boom" });
});

test("a settings file the installer could not edit is named, whether or not other agents were connected", () => {
  const some = setupSummary({ ok: true, summary: { files: ["/home/a/.codex/config.toml"], agents: ["codex"], skipped: ["/home/a/.claude/settings.json"] } });
  assert.deepEqual([some.connected, some.skipped], [["codex"], ["/home/a/.claude/settings.json"]]);
  const none = setupSummary({ ok: false, error: "agents_setup_failed: arkism install-arkism: skipped C:\\Users\\a\\.claude.json: not valid JSON: invalid character\narkism install-arkism: no agent was connected." });
  assert.deepEqual(none.skipped, ["C:\\Users\\a\\.claude.json"]);
});

test("stale or unreadable inventory cannot indicate a live agent connection", () => {
  const now = Date.parse("2026-11-01T12:00:00Z");
  const state = {data: {tools: {collected_at: "2026-11-01T11:59:00Z", agents: [{enabled:true}]}}};
  assert.equal(inventoryStatus(state, now), null);
  assert.equal(inventoryStatus({...state, loadError:true}, now)[1], "알 수 없음");
  assert.equal(inventoryStatus(state, now + 16 * 60000)[1], "끊김");
  state.data.tools.collected_at = "invalid";
  assert.equal(inventoryStatus({...state, loading:true}, now)[1], "확인 중");
});

test("다시 연결 reports a failure that comes back as an answer, not as an error", () => {
  assert.match(retryText({ ok: true, summary: { files: [] } }), /다시 연결했어요/);
  assert.match(retryText({ ok: true, summary: { agents: ["codex"], skipped: ["/home/a/.claude/settings.json"] } }), /아직 연결하지 못한 에이전트가 있어요/);
  for (const failed of [{ ok: false, error: "install failed" }, null]) assert.match(retryText(failed), /다시 연결하지 못했어요/);
});
