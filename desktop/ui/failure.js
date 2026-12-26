// @ts-check
// A failed request in a person's words: never the browser's text ("Failed to fetch") nor the server's code.
//   load(error)   a page or list that did not load: { code, reached, retry, title, text }
//   words(error)  the reason, to end a sentence with: `저장하지 못했어요 (${words(e)}).`
//   plain(text)   a finished message that still ends in a raw code, said in words (notice() runs every message through it)
(() => {
  "use strict";
  /** @type {Record<string, string>} */
  const WORDS = {
    server_unreachable: "서버에 닿지 못했어요",
    server_timeout: "서버가 제때 답하지 않았어요",
    access_denied: "이 계정에는 권한이 없어요",
    authentication_required: "로그인이 풀려서 다시 연결해야 해요",
    not_found: "이미 지워졌거나 찾을 수 없어요",
    revision_conflict: "그사이 다른 곳에서 바뀌었어요",
    conflict: "그사이 다른 곳에서 바뀌었어요",
    invalid_request: "입력한 내용을 서버가 받지 않았어요",
    payload_too_large: "크기가 너무 커요",
    artifact_too_large: "크기가 너무 커요",
    secret_detected: "비밀번호나 키처럼 보이는 내용이 있어요",
    memory_not_active: "지금 쓰는 기억만 넣을 수 있어요",
    skill_id_taken: "다른 공간에 같은 이름의 스킬이 있어요",
    agent_host_outdated: "에이전트가 있는 컴퓨터의 Arkism이 오래됐어요. 그 컴퓨터에서 업데이트한 뒤 다시 눌러 주세요",
    rate_limited: "요청이 너무 잦아요",
    model_budget_exceeded: "오늘 쓸 수 있는 모델 호출을 다 썼어요",
    candidate_daily_limit: "오늘 받을 수 있는 새 기억 수를 다 썼어요",
    model_not_configured: "쓸 모델이 정해져 있지 않아요",
    dependency_unavailable: "서버가 지금 처리하지 못해요",
    api_context_changed: "그사이 연결이 바뀌었어요",
    // from the runner: a program update, a model's run
    timeout: "제시간에 끝나지 않았어요",
    busy: "다른 작업이 아직 끝나지 않았어요",
    cli_not_found: "실행할 프로그램이 설치돼 있지 않아요",
    quota_exhausted: "쓸 수 있는 한도를 다 썼어요",
    manager_unavailable: "npm이나 Homebrew를 찾지 못했어요",
    command_failed: "설치 명령이 실패했어요"
  };
  /** @type {Record<number, string>} */
  const STATUS = { 401: "authentication_required", 403: "access_denied", 409: "revision_conflict", 413: "payload_too_large", 429: "rate_limited" };
  const NAMED = /^(?!http_error$)[a-z][a-z0-9]*(?:_[a-z0-9]+)+$/; // the server's own code for a reason
  const HANGUL = /[가-힣]/;
  const NO_NETWORK = /failed to fetch|networkerror|load failed/i; // each browser's own text for a call that never arrived
  const ODD_REPLY = /(?:_invalid|_repeated|^invalid_response)$/; // what the app itself says about an answer it cannot use
  /** @param {any} error */
  const read = (error) => {
    const code = String(error?.code || error?.message || (typeof error === "string" ? error : "")).trim();
    return { code, status: Number(error?.status) || Number(/^HTTP (\d{3})$/.exec(code)?.[1]) || 0 };
  };

  // retry: the server may answer the same question later without anybody changing anything (it was away, or in trouble).
  /** @param {any} error */
  function load(error) {
    const { code, status } = read(error);
    if (ODD_REPLY.test(code)) return { code, reached: true, retry: false, title: "서버 답을 읽지 못했어요", text: "서버가 이 앱이 읽을 수 없는 형식으로 답했어요. 앱과 서버의 Arkism 버전을 맞춰 주세요." };
    if (status === 401 || status === 403 || code === "access_denied") return { code, reached: true, retry: false, title: "서버가 접속을 거절했어요", text: "접속 토큰이나 이 계정의 권한을 확인해 주세요. 토큰은 90일이 지나면 끝나서 새로 받아야 해요." };
    if (status >= 500) return { code, reached: true, retry: true, title: "서버에 문제가 생겼어요", text: "서버가 요청을 처리하지 못했어요. 잠시 뒤 다시 시도해 주세요." };
    if (status) return { code, reached: true, retry: false, title: "서버가 요청을 받지 않았어요", text: "앱과 서버의 Arkism 버전이 맞지 않을 수 있어요. 둘 다 업데이트해 주세요." };
    return { code, reached: false, retry: true, title: "서버 연결이 끊겼어요", text: "" };
  }

  /** @param {any} error */
  function words(error) {
    const said = typeof error === "string" ? error : String(error?.message || "");
    if (HANGUL.test(said)) return said.trim().replace(/\.$/, ""); // already a sentence
    const { code, status } = read(error);
    // 409 stands for a change elsewhere only when the server names no other reason (a full list, a taken name …)
    const known = WORDS[code] || (status === 409 && NAMED.test(code) ? "" : WORDS[STATUS[status]]);
    if (known) return known;
    if (NO_NETWORK.test(said)) return WORDS.server_unreachable;
    if (ODD_REPLY.test(code)) return "서버 답을 읽지 못했어요";
    if (status >= 500) return WORDS.dependency_unavailable;
    return status ? "서버가 요청을 받지 않았어요" : "알 수 없는 문제가 생겼어요";
  }

  const RAW = "HTTP \\d{3}|[a-z][a-z0-9]*(?:_[a-z0-9]+)+|conflict|forbidden|unauthorized|failed|undefined";
  const TAIL = new RegExp(/(못했어요)( \(|: )/.source + `(${RAW})(?=\\)|$)`), WHOLE = new RegExp(`^(?:${RAW})$`);
  /** @param {any} text */
  const plain = (text) => {
    const s = String(text ?? "");
    return WHOLE.test(s) ? words(s) : s.replace(TAIL, (_, head, open, code) => head + open + words(code));
  };

  const api = { load, words, plain };
  globalThis.ArkismFailure = api;
  if (typeof module !== "undefined") module.exports = api;
})();
