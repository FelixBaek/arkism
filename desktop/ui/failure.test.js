// The words of a failed request (failure.js): a person never reads a browser's text or a server's code.
const test = require("node:test");
const assert = require("node:assert/strict");
const { words, plain, load } = require("./failure.js");

const coded = (code, status = 400) => Object.assign(new Error(code), { code, status });

test("words says a known code, an unknown code and a status, and keeps a sentence", () => {
  assert.equal(words(coded("access_denied", 403)), "이 계정에는 권한이 없어요");
  assert.equal(words(coded("revision_conflict", 409)), "그사이 다른 곳에서 바뀌었어요");
  assert.equal(words(Object.assign(new Error("HTTP 409"), { code: "http_error", status: 409 })), "그사이 다른 곳에서 바뀌었어요");
  assert.match(words(coded("agent_host_outdated", 409)), /에이전트가 있는 컴퓨터의 Arkism이 오래됐어요/);
  assert.equal(words("HTTP 429"), "요청이 너무 잦아요");
  assert.equal(words(coded("api_key_limit", 409)), "서버가 요청을 받지 않았어요", "a refusal with its own reason is not a change elsewhere");
  assert.equal(words(coded("skill_id_taken", 409)), "다른 공간에 같은 이름의 스킬이 있어요");
  assert.equal(words(new Error("memory_not_active")), "지금 쓰는 기억만 넣을 수 있어요");
  assert.equal(words("HTTP 401"), "로그인이 풀려서 다시 연결해야 해요");
  assert.equal(words({ code: "access_denied", message: "HTTP 403" }), "이 계정에는 권한이 없어요");
  for (const lost of ["Failed to fetch", "NetworkError when attempting to fetch resource.", "Load failed"]) assert.equal(words(new Error(lost)), "서버에 닿지 못했어요");
  assert.equal(words(coded("queue_depth_exceeded", 503)), "서버가 지금 처리하지 못해요");
  assert.equal(words(coded("brand_new_refusal", 422)), "서버가 요청을 받지 않았어요");
  for (const shape of ["memory_page_invalid", "invalid_response", "memory_cursor_repeated"]) assert.equal(words(new Error(shape)), "서버 답을 읽지 못했어요");
  assert.equal(words(new Error("파일이 너무 커요.")), "파일이 너무 커요");
  for (const odd of [undefined, null, "", new Error("Failed to fetch"), {}]) assert.match(words(odd), /[가-힣]/);
});

test("plain cleans the raw code at the end of a finished message and touches nothing else", () => {
  assert.equal(plain("저장하지 못했어요 (HTTP 500)."), "저장하지 못했어요 (서버가 지금 처리하지 못해요).");
  assert.equal(plain("처리하지 못했어요: revision_conflict"), "처리하지 못했어요: 그사이 다른 곳에서 바뀌었어요");
  assert.equal(plain("지우지 못했어요 (undefined)."), "지우지 못했어요 (알 수 없는 문제가 생겼어요).");
  assert.equal(plain("invalid_request"), "입력한 내용을 서버가 받지 않았어요");
  for (const fine of ["저장했어요.", "저장하지 못했어요 (이름이 비었어요).", "규칙 my_rule을 저장했어요.", "gpt_5에 시험 문장을 보냈어요.", ""]) assert.equal(plain(fine), fine);
});

test("load says which failures may pass without anybody changing anything", () => {
  assert.equal(load(new Error("Failed to fetch")).retry, true);
  assert.equal(load(coded("dependency_unavailable", 503)).retry, true);
  assert.equal(load(coded("access_denied", 403)).retry, false);
  assert.equal(load(coded("memory_list_invalid", 0)).retry, false);
});
