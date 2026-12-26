// @ts-check
// 홈의 시작 안내: 새로 설치한 뒤 빈 홈에 보이는 네 줄(에이전트 · 기억 뽑을 모델 · 대화 · 지침 가져오기)과,
// 기억을 뽑을 모델이 안 될 때 홈 맨 위와 상태 카드에 뜨는 쉬운 말 한 장.
(function (root) {
  "use strict";
  const CLI_NAME = { claude: "Claude Code", codex: "Codex", gemini: "Gemini CLI", agy: "Antigravity" };
  const cliName = (cli) => CLI_NAME[cli] || cli || "에이전트";

  // The extractor failures extractorIssue explains, as analysis_run.error/reason or extractor.state carries them;
  // action is the one button: login (로그인하기), model (다른 모델 고르기), retry (다시 시도) or server (자세히: an API
  // model's address, protocol and name come from the server's client.env; its key never does, client.go refuses it there).
  const EXTRACTOR_CODES = ["extractor_missing", "login_needed", "extractor_region", "extractor_exit_", "extractor_no_json", "extractor_no_key", "TimeoutExpired",
    "review_api_not_configured", "review_api_bad_base_url", "review_api_bad_protocol", "review_api_unreachable", "review_api_no_json", "review_api_http_"];
  /** @returns {[string, string, string]} */
  function apiIssue(why) {
    const status = Number(why.match(/^http_(\d+)$/)?.[1]);
    if (["not_configured", "bad_base_url", "bad_protocol"].includes(why))
      return ["기억을 뽑을 API 설정이 맞지 않아요", "서버의 client.env에서 주소(ARKISM_REVIEW_BASE_URL)와 방식(ARKISM_REVIEW_PROTOCOL)을 확인하세요. API 키는 설정 › 에이전트에 같은 주소로 저장하거나, client.env의 ARKISM_REVIEW_API_KEY_FILE에 키 파일 경로를 적으세요.", "설정 확인 필요"];
    if (status === 401 || status === 403)
      return ["모델 서버가 API 키를 거부했어요", "키가 틀렸거나 만료됐을 수 있어요. ARKISM_REVIEW_API_KEY_FILE이 가리키는 키 파일이나, 설정 › 에이전트에 그 주소로 저장한 키를 확인하세요.", "API 키 거부됨"];
    if (status === 402 || status === 429)
      return ["모델 서버의 사용 한도에 걸렸어요", "한도가 풀리면 다음 분석 때 저절로 다시 해요. 계속되면 그 서비스의 요금제나 잔액을 확인하세요.", "사용 한도"];
    if (why === "unreachable" || status === 408 || status >= 500)
      return ["모델 서버에 연결하지 못했어요", "다음 분석 때 저절로 다시 해요. 계속되면 서버의 인터넷 연결과 모델 서버 상태를 확인하세요.", "연결 안 됨"];
    if (why === "no_json")
      return ["기억을 뽑는 모델의 답을 읽지 못했어요", "모델이 정해진 모양으로 답하지 않았어요. 서버의 client.env에서 모델(ARKISM_CAPTURE_MODEL)을 바꾸면 나아질 수 있어요.", "답을 못 읽음"];
    return ["모델 서버가 요청을 받아들이지 않았어요", "서버의 client.env에서 모델 이름(ARKISM_CAPTURE_MODEL)과 주소(ARKISM_REVIEW_BASE_URL)를 확인하세요.", "요청 거절됨"];
  }

  // tools: agent_tools from the server. extractor is the host's pick (cli, state); analysis_run.reason/error carries
  // the last failure code. null: ready, or not reported yet (an older host sends no extractor).
  function extractorIssue(tools) {
    const x = tools?.extractor, run = tools?.analysis_run;
    const code = String(run?.error || run?.reason || "");
    const name = cliName(x?.cli);
    const fix = (title, text, short, action) => ({ title, text, short, action, code });
    if (code.startsWith("extractor_region")) // first: the state is then that of the model which answers instead, and it cannot either
      return fix("이 컴퓨터가 있는 지역에서는 Google이 Gemini를 막고 있어요", "다른 회사의 모델을 고르면 대화에서 기억 후보를 다시 뽑아요.", "이 지역에서 못 씀", "model");
    if (x?.state === "missing" || code.startsWith("extractor_missing"))
      return fix("기억을 뽑을 프로그램이 없어요", `${name}를 찾지 못해 대화에서 기억 후보를 뽑지 못해요. Claude Code나 Codex를 설치하고 로그인하거나, 다른 모델을 고르세요.`, "프로그램 없음", "login");
    if (x?.state === "login_needed")
      return fix("기억을 뽑으려면 로그인이 필요해요", `${name}에 로그인하면 대화에서 기억 후보를 뽑기 시작해요.`, "로그인 필요", "login");
    if (code.startsWith("extractor_exit"))
      return fix("기억을 뽑는 모델이 답하지 않았어요", `${name} 로그인이 끝났거나 사용 한도에 걸렸을 수 있어요. 다시 로그인하거나 다른 모델을 고르세요.`, "응답 없음", "login");
    if (code.startsWith("extractor_no_key")) // picked to run on an API key that is not stored: it never quietly bills the subscription
      return fix("기억을 뽑을 API 키가 없어요", "API 키로 쓰도록 고른 모델인데 이 서버에 그 키가 없어요. 설정 › 에이전트에서 키를 넣거나, 역할별 모델에서 구독으로 고르세요.", "API 키 없음", "model");
    if (code.startsWith("extractor_no_json"))
      return fix("기억을 뽑는 모델의 답을 읽지 못했어요", "모델이 정해진 모양으로 답하지 않았어요. 다른 모델을 고르면 나아질 수 있어요.", "답을 못 읽음", "model");
    const api = code.startsWith("review_api_") ? code.slice("review_api_".length) : x?.state === "not_configured" ? x.state : "";
    if (api) { const [title, text, short] = apiIssue(api); return fix(title, text, short, "server"); }
    if (code === "TimeoutExpired")
      return fix("기억을 뽑는 데 너무 오래 걸렸어요", "다음 분석 때 저절로 다시 해요. 계속되면 더 빠른 모델을 고르세요.", "너무 오래 걸림", "retry");
    return null;
  }

  // install-arkism's record (agents-setup.json): the ids of the agents that are linked now (connected), where the backup
  // of the changed files is, and the settings files it could not edit (skipped).
  const AGENT_NAME = { claude_code: "Claude Code", claude_desktop: "Claude Desktop", codex: "Codex", gemini: "Gemini CLI", antigravity: "Antigravity", grok: "Grok", zcode: "ZCode", opencode: "OpenCode", cursor: "Cursor", hermes: "Hermes Agent", deepseek: "DeepSeek" };
  function inventoryStatus(state, now = Date.now()) {
    const stamp = Date.parse(state.data.tools?.collected_at);
    if (state.loadError || !Number.isFinite(stamp) || stamp > now + 60000) {
      return state.loading ? ["", "확인 중", "서버 보고를 기다리는 중"] : ["", "알 수 없음", "서버 보고를 받지 못했어요"];
    }
    const age = Math.round((now - stamp) / 60000);
    return age > 15 ? ["bad", "끊김", `서버 보고가 ${age}분째 없어요`] : null;
  }

  // What 다시 연결 says: the command answers with the new result, and a failure is in that result, not an error.
  const retryText = (setup) => setupSummary(setup)?.ok ? "에이전트를 다시 연결했어요. 열려 있는 에이전트는 다시 시작하세요."
    : "다시 연결하지 못했어요. 설정 › 고급 › 진단에서 점검해 보세요.";
  function setupSummary(rec) {
    if (!rec || typeof rec !== "object") return null;
    const list = (v) => (Array.isArray(v) ? v.map(String) : []);
    if (rec.ok === false) {
      const error = String(rec.error || "");
      return { ok: false, agents: [], connected: [], skipped: [...error.matchAll(/: skipped (.+?): /g)].map((m) => m[1]), backup: "", error };
    }
    const connected = list(rec.summary?.agents);
    return { ok: true, agents: connected.map((id) => AGENT_NAME[id] || id), connected, skipped: list(rec.summary?.skipped), backup: String(rec.summary?.backup || "") };
  }

  function create(ctx) {
    const { state, el, button, render, notice, tauri, openSettings } = ctx;
    // One read per connection: the setup record, the import dry run and the autostart switch. The app also connects an
    // agent installed later within a minute, so the record is read again every minute while the card is on the screen.
    let G = { g: -1, setup: undefined, found: undefined, autostart: undefined }, timer = 0;
    function readSetup() {
      const g = G.g;
      const got = (v) => { if (G.g !== g || JSON.stringify(v) === JSON.stringify(G.setup)) return; G.setup = v; render(false); };
      tauri.invoke("agents_setup").then(got, () => got(null));
    }
    function load() {
      const g = state.connection.generation;
      if (G.g === g) return;
      G = { g, setup: undefined, found: undefined, autostart: undefined };
      if (!tauri || state.mode === "managed") return;
      readSetup();
      timer ||= setInterval(() => { if (state.view === "todo" && !state.selected && G.g === state.connection.generation && fresh()) readSetup(); }, 60000);
      if (state.mode !== "local") return;
      const got = (k) => (v) => { if (G.g !== g) return; G[k] = v; render(false); };
      tauri.invoke("import_agent_memories", { dryRun: true }).then(got("found"), () => got("found")(null));
      tauri.invoke("autostart_get").then(got("autostart"), () => got("autostart")(null));
    }
    const toAgents = () => openSettings("agents");
    const toRoles = () => openSettings("roles");

    // The plain card for a broken extractor: 홈 맨 위 (todo item) and the checklist row use the same words.
    function issueActions(issue) {
      if (issue.action === "server") return [button("자세히", "small", null, ctx.openAnalysis)];
      const login = button("로그인하기", issue.action === "login" ? "small primary" : "small", null, toAgents);
      const model = button("다른 모델 고르기", issue.action !== "login" ? "small primary" : "small", null, toRoles);
      return issue.action !== "login" ? [model, login] : [login, model];
    }
    function issueItem() {
      const issue = extractorIssue(state.data.tools);
      if (!issue) return null;
      if (issue.action === "retry") issue.action = "model"; // 홈 has no re-read of its own: a slow model is the fix there
      const [action, run] = issue.action === "server" ? ["자세히", ctx.openAnalysis] : issue.action === "model" ? ["다른 모델 고르기", toRoles] : ["로그인하기", toAgents];
      return { id: "extractor", n: 1, icon: "warning-circle", label: "기억 뽑을 모델", title: issue.title, sub: issue.text, warn: true, action, run, preview: [issue.text] };
    }

    // A fresh install: nothing saved, nothing waiting.
    const fresh = () => !state.data.memories.length && !state.data.candidates.length && !state.data.conflicted?.length;

    function row(list, title, sub, badge, actions = []) {
      const r = el("div", "start-row");
      const t = el("span", "start-agent-text");
      const s = el("small", "", "");
      if (Array.isArray(sub)) s.append(...sub); else s.textContent = sub;
      t.append(el("strong", "", title), s);
      const side = el("div", "start-row-side");
      side.append(...actions, el("output", `start-badge ${badge[0]}`.trim(), badge[1]));
      r.append(t, side);
      list.append(r);
      return r;
    }
    function agentsRow(list) {
      const t = state.data.tools;
      const linked = (t?.agents || []).filter((a) => a.found !== false && a.enabled);
      const setup = setupSummary(G.setup);
      const path = (text) => { const where = el("span", "mono", text); where.setAttribute("data-no-i18n", ""); return where; };
      if (setup && (!setup.ok || setup.skipped.length)) {
        const retry = button("다시 연결", "small primary", null, async (e) => {
          const b = e.currentTarget;
          b.disabled = true;
          try {
            G.setup = await tauri.invoke("agents_setup_retry");
            const now = setupSummary(G.setup);
            notice(now?.ok && !now.skipped.length ? "에이전트를 다시 연결했어요. 열려 있는 에이전트는 다시 시작하세요." : "아직 연결하지 못한 에이전트가 있어요.");
          }
          catch (_) { notice("다시 연결하지 못했어요. 설정 › 더 보기 › 정보에서 점검해 보세요."); }
          render(false);
        });
        const parts = [setup.connected.length ? "설정 파일을 고치지 못한 에이전트의 대화는 모으지 못해요." : "에이전트 설정 파일을 고치지 못해 대화를 모으지 못해요."];
        if (setup.skipped.length) parts.push(el("br"), "이 파일을 고치지 못했어요. 형식, 쓰기 권한, 같은 이름의 항목을 확인하고 다시 연결을 누르세요: ", path(setup.skipped.join(", ")));
        row(list, "에이전트 연결", parts, ["warn", setup.connected.length ? "일부만 연결됨" : "연결 안 됨"], [retry]);
        return;
      }
      const unavailable = inventoryStatus(state);
      const names = linked.map((a) => a.name);
      const words = setup?.agents.length ? setup.agents : unavailable ? [] : names;
      const none = tauri && state.mode !== "managed" ? "Claude Code나 Codex를 설치하면 1분 안에 이어져요." : "아직 연결된 에이전트가 없어요."; // only the app connects a new one
      const parts = [words.length ? `${words.join(" · ")}에 Arkism을 이었어요. 열려 있는 에이전트는 다시 시작하세요.` : unavailable?.[2] || none];
      if (unavailable && words.length) parts.push(el("br"), unavailable[2]);
      if (setup?.backup) parts.push(el("br"), "바꾸기 전 파일은 여기 있어요: ", path(setup.backup));
      // on a server the report lists the server's own agents; this PC's are in the record
      const on = linked.length > 0 || (state.mode !== "local" && !!setup?.connected.length);
      const badge = unavailable || (on ? ["ok", "연결됨"] : ["warn", "없음"]);
      row(list, "에이전트 연결", parts, badge, !unavailable && on ? [] : [button("에이전트 관리", "small", null, toAgents)]);
    }
    function extractorRow(list) {
      const issue = extractorIssue(state.data.tools), x = state.data.tools?.extractor;
      if (issue) { row(list, "기억 뽑을 모델", [issue.title, el("br"), issue.text], ["warn", issue.short], issueActions(issue)); return; }
      if (x?.state === "configured") {
        row(list, "기억 뽑을 모델", cliName(x.cli), ["", "설정됨"], [button("바꾸기", "small ghost", null, toRoles)]);
        return;
      }
      if (x?.state === "ready") { row(list, "기억 뽑을 모델", `${cliName(x.cli)}로 대화에서 기억 후보를 뽑아요.`, ["ok", "준비됨"], [button("바꾸기", "small ghost", null, toRoles)]); return; }
      row(list, "기억 뽑을 모델", "에이전트가 처음 보고하면 여기에 보여요.", ["", "확인 중"]);
    }
    function talkRow(list) {
      row(list, "평소처럼 대화하기", "에이전트와 평소처럼 대화하면, 대화가 끝나고 몇 분 뒤 기억 후보가 여기 와요. 위험하지 않은 것은 서버가 스스로 저장하고, 나머지는 내 확인을 기다려요.", ["", "기다리는 중"]);
    }
    function importRow(list) {
      if (!tauri || state.mode !== "local") return;
      const n = G.found?.statements || 0;
      if (G.found === undefined) { row(list, "기존 지침 파일 가져오기", "에이전트 지침 파일을 살펴보는 중이에요…", ["", "확인 중"]); return; }
      if (!n) { row(list, "기존 지침 파일 가져오기", "가져올 지침 파일이 없어요.", ["", "없음"]); return; }
      const run = button("가져오기", "small", null, () => window.ArkismAgentMemoryImport.run({ invoke: (cmd, args) => tauri.invoke(cmd, args), ask: ctx.ask, notice }).then(() => { G.found = { statements: 0 }; render(false); }));
      row(list, "기존 지침 파일 가져오기", `에이전트 지침 파일에서 기억 ${n}개를 찾았어요. 가져오면 검토 대기로 가요. 위험하지 않은 것은 서버가 스스로 저장하고, 나머지는 내 확인을 기다려요.`, ["", `${n}개`], [run]);
    }
    function autostartLine() {
      if (typeof G.autostart !== "boolean") return null;
      const p = el("p", "home-note start-autostart");
      const flip = el("button", "link-btn", G.autostart ? "끄기" : "켜기");
      flip.type = "button";
      flip.addEventListener("click", () => tauri.invoke("autostart_set", { on: !G.autostart }).then(() => { G.autostart = !G.autostart; render(false); }, () => notice("바꾸지 못했어요.")));
      p.append(G.autostart ? "PC에 로그인하면 Arkism이 트레이에서 자동으로 켜져요. 그래야 대화를 계속 모아요. " : "PC에 로그인해도 Arkism이 켜지지 않아요. 앱이 꺼져 있으면 대화를 모으지 않아요. ", flip);
      return p;
    }
    // The empty home on a fresh install; null when the usual empty panel fits better.
    function checklist() {
      if (!fresh()) return null;
      load();
      const card = el("div", "start-card home-start-list");
      const head = el("div", "start-card-head");
      head.append(el("strong", "", "시작하기"), el("small", "", "아래가 모두 준비되면 대화에서 기억 후보가 모여요."));
      card.append(head);
      agentsRow(card);
      extractorRow(card);
      talkRow(card);
      importRow(card);
      const wrap = el("div", "start-wrap");
      wrap.append(card);
      const auto = autostartLine();
      if (auto) wrap.append(auto);
      return wrap;
    }
    return { checklist, issueItem, fresh, extractorIssue: () => extractorIssue(state.data.tools) };
  }

  // The CLI that runs 기억 추출, as every screen names it; "" before the host reports one.
  const extractorName = (tools) => (tools?.extractor?.cli ? cliName(tools.extractor.cli) : "");
  const api = { create, extractorIssue, extractorName, setupSummary, retryText, inventoryStatus, EXTRACTOR_CODES };
  if (typeof window === "undefined" && typeof module === "object" && module.exports) module.exports = api;
  else root.ArkismHomeStart = api;
})(typeof window === "object" ? window : globalThis);
