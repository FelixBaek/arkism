// Owns MCP connections and login. Dependencies are explicit live ports, never a global scope.
export function createToolViews(deps) {


  // ---------------------------------------------------------------- MCP·플러그인
  // The host tool (arkism agents sync) applies a switch within a minute and reports back.
  const SWITCHABLE = { mcp: ["claude_code", "codex", "gemini", "antigravity", "zcode", "grok", "opencode", "cursor", "hermes"], plugin: ["claude_code"] };

  // What only an unused agent holds (not installed here, or switched off in 설정 › 에이전트) is left out: nobody can act on it.
  function inUse(entries, agents) {
    const unused = new Set([...deps.agentsOff, ...(agents || []).filter((a) => a.found === false).map((a) => a.id)]);
    const keep = (map, on) => Object.fromEntries(Object.entries(map || {}).filter(([k]) => !unused.has(k) || on.includes(k)));
    return entries.filter((e) => !Object.keys(e.agents || {}).length || Object.keys(keep(e.agents, [])).length).map((e) => {
      const all = Object.keys(e.agents || {}).filter((k) => e.agents[k] === "on");
      const on = all.every((k) => unused.has(k)) ? all : []; // else it would look off, and like one that can be removed
      const about = [...unused].some((k) => !on.includes(k) && e.note && e.note.startsWith(`${deps.agentName(k)} `));
      return { ...e, ...(e.agents ? { agents: keep(e.agents, on) } : {}), ...(e.login ? { login: keep(e.login, on) } : {}), ...(about ? { note: "" } : {}) };
    });
  }

  // The host's last try (server_checks): it starts the programs itself and asks Claude Code about addresses.
  // A server it could not reach carries that as its note, like a missing sign-in, so every list shows it.
  function withChecks(servers, checks) {
    const last = new Map((checks || []).map((c) => [c.name, c]));
    return servers.map((e) => { const check = last.get(e.name); return check ? { ...e, check, note: e.note || (check.ok ? "" : "연결 안 됨") } : e; });
  }

  // Arkism's own server; the installer names it after its program for some agents.
  const ours = (e) => ["arkism", "skill-router"].includes(e.name);

  // Why a server did not answer (the codes are in internal/host/skills/toolinfo.go).
  function checkWhy({ check, target }) {
    const program = (target || "").split(" ")[0];
    return {
      not_found: program ? `‘${program}’ 프로그램을 찾지 못했어요. 설치돼 있다면 MCP 설정에 전체 경로를 적어 주세요.` : "",
      not_allowed: "서버 프로그램을 실행할 권한이 없어요.",
      stopped: "켜자마자 꺼졌어요. 필요한 키나 설정이 빠졌는지 확인해 주세요.",
      refused: "서버가 연결 요청에 오류로 답했어요.",
      timeout: "20초 안에 답하지 않았어요. 처음 켤 때는 내려받느라 오래 걸릴 수 있어요.",
      unreachable: "Claude Code가 이 주소에 연결하지 못했어요. 주소가 맞는지 확인하거나, ‘다시 연결’을 눌러 다시 로그인해 주세요."
    }[check.reason] || "서버가 답하지 않았어요.";
  }

  async function loadTools() {
    try {
      const r = await deps.request(`/v1/agent_tools?${deps.query()}`);
      const t = r.agent_tools || {};
      return { servers: withChecks(inUse(t.servers || [], t.agents), t.server_checks), plugins: inUse(t.plugins || [], t.agents), requests: t.requests || [], collected_at: t.collected_at || "", skill_checks: t.skill_checks || [], skill_check_tools: t.skill_check_tools || "",
        agents: t.agents || null, shared_dirs: t.shared_dirs || null, memory_use: t.memory_use || null, skill_updates: t.skill_updates || [], pc_links: t.pc_links || [], skill_repos: t.skill_repos || [], skill_install_receipts: t.skill_install_receipts || [], analysis_run: t.analysis_run || null, extractor: t.extractor || null };
    } catch {
      // null tells renderTools to explain that the host sync has not reported (older server or stopped timer).
      console.warn("agent tools unavailable");
      return null;
    }
  }

  const pendingTool = (t) => (t?.requests || []).some((q) => q.status === "pending");

  const toolKind = (entry) => (entry.transport === "plugin" ? "plugin" : "mcp");

  function toolEntries() {
    const t = deps.state.data.tools;
    return t ? [...t.servers, ...t.plugins] : [];
  }

  function requestsFor(entry) {
    const kinds = toolKind(entry) === "plugin" ? ["plugin"] : ["mcp", "mcp_restart", "mcp_remove"];
    return (deps.state.data.tools?.requests || []).filter((q) => q.name === entry.name && kinds.includes(q.kind));
  }

  // The requests sent lately. What was asked, the agent, the server's name and the reason are texts of their own: each is
  // translated by itself, and a name never is.
  const ASKED = { mcp_add: "추가", mcp_login: "로그인", mcp_restart: "다시 연결", mcp_remove: "목록에서 지우기" };
  const ASK_STATE = { pending: ["적용 대기", "warn"], waiting: ["로그인 대기", "warn"], done: ["적용됨", ""], failed: ["실패", "warn"] };

  function requestRows(list, named) {
    const box = deps.el("div", "cn-sublist");
    const line = (tag, ...parts) => { const e = deps.el(tag, ""); e.append(...parts.filter(Boolean).flatMap((p, i) => (i ? [" · ", p] : [p]))); return e; };
    for (const q of list) {
      const r = deps.el("div", "cn-subrow"), t = deps.el("div", "cn-subrow-body"), agent = q.agent === "shared" ? "" : deps.agentName(q.agent);
      t.append(line("span", named ? deps.raw(deps.el("span", "", q.name)) : agent, ASKED[q.kind] || (q.enabled ? "켜기" : "끄기")), line("small", named && agent, deps.ago(q.requested_at), q.error));
      r.append(t, cnBadge(...(ASK_STATE[q.status] || [q.status])));
      box.append(r);
    }
    return box;
  }

  const needsLogin = (entry, agent) => entry.agents?.[agent] === "on" && entry.login?.[agent] === "needed";

  function toolState(entry) {
    const pending = requestsFor(entry).filter((q) => q.status === "pending");
    if (pending.length) return ["적용 대기", "warn"];
    const login = Object.keys(entry.login || {}).filter((k) => needsLogin(entry, k));
    if (login.length) return [`${login.map(value => deps.agentName(value)).join("·")} 로그인 필요`, "warn"];
    if (entry.note) return [entry.note, "warn"];
    if (!Object.values(entry.agents).includes("on")) return ["꺼짐", "off"];
    return [answered(entry) ? "정상" : "켜짐", "ok"]; // on, and nobody checked it
  }

  // A tool list is an answer too (a host that does not send its checks yet).
  const answered = (entry) => entry.check?.ok || !!entry.tools?.length;

  async function refreshTools() {
    const generation = deps.generation;
    const scope = deps.state.scope;
    const current = () => generation === deps.generation && scope === deps.state.scope;
    const tools = await loadTools();
    if (!current()) return;
    if (tools) deps.state.data.tools = tools;
    deps.renderStatusCard();
    deps.render(false);
    deps.renderDetail();
  }

  // 연결 상태 card: re-read the server's report every minute, so a host that stops reporting turns amber, then red.
  setInterval(async () => {
    if (!deps.state.token || document.hidden) return;
    const g = deps.generation; // a server or scope change while this was out makes the answer stale
    const t = await loadTools().catch(() => null);
    if (g !== deps.generation) return;
    if (t) deps.state.data.tools = t;
    deps.renderStatusCard();
  }, 60000);

  let toolPoll = null;

  function pollTools() {
    clearTimeout(toolPoll);
    let left = 14; // about two minutes
    const tick = async () => {
      await refreshTools();
      if (pendingTool(deps.state.data.tools) && --left > 0) toolPoll = setTimeout(tick, 9000);
    };
    toolPoll = setTimeout(tick, 9000);
  }

  async function switchTool(entry, agent, enabled) {
    try {
      const r = await deps.request("/v1/agent_tools/requests", { method: "POST", body: JSON.stringify({ scope: deps.state.scope, agent, kind: toolKind(entry), name: entry.name, enabled }) });
      deps.state.data.tools.requests = r.agent_tools?.requests || deps.state.data.tools.requests;
      deps.render(false);
      deps.renderDetail();
      deps.notice(`${deps.agentName(agent)}에서 ${entry.name} ${enabled ? "켜기" : "끄기"}를 요청했어요. 1분 안에 적용돼요.`);
      pollTools();
    } catch (err) {
      deps.notice(`요청하지 못했어요 (${globalThis.ArkismFailure.words(err)}).`);
    }
  }

  // 12 MCP 서버 추가: a program to run or an https address, added with each chosen agent's own CLI on the server.
  function splitArgs(line) {
    const out = [];
    const re = /"([^"]*)"|'([^']*)'|(\S+)/g;
    let m;
    while ((m = re.exec(line))) out.push(m[1] ?? m[2] ?? m[3]);
    return out;
  }

  // autoName: a server name from its address (the site's own word: mcp.example.com → example) or its program's last part.
  function autoName(raw, http) {
    let n;
    if (http) {
      const host = URL.canParse(raw.trim()) ? new URL(raw.trim()).hostname : "";
      if (/^[\d.]+$|^\[/.test(host)) n = host.replace(/[^0-9a-f]+/g, "-").replace(/^-|-$/g, ""); // numbers have no word to pick: all of them
      else n = host.replace(/(\.(co|com|or|ne|go|ac|net|org|gov|edu)(?=\.[a-z]{2}$))?\.[a-z]{2,}$/, "").split(".").findLast((p) => !["mcp", "www", "api"].includes(p)) || "";
    } else n = (splitArgs(raw.trim()).filter((a) => !a.startsWith("-")).at(-1) || "").split("/").at(-1).replace(/^server-/, "").replace(/^mcp-|-mcp$/g, "");
    return n.replace(/[^A-Za-z0-9@._-]/g, "").slice(0, 128);
  }

  function openAddServer() {
    const dlg = deps.el("dialog", "crew-dialog mcp-add");
    const form = deps.el("form");
    form.method = "dialog";
    const head = deps.el("div", "dialog-head");
    const t = deps.el("div", "");
    t.append(deps.el("h2", "", "MCP 서버 추가"), deps.el("p", "", "자주 쓰는 서버를 고르거나 주소를 붙여 넣어요. 로그인이 필요한 서버는 추가한 뒤 로그인해요."));
    head.append(t);
    const name = deps.el("input", "mono");
    name.placeholder = "비워 두면 주소에서 정해요";
    const how = deps.el("select");
    for (const [k, l] of [["stdio", "프로그램 실행 (stdio)"], ["http", "주소 (http)"]]) { const o = deps.el("option", "", l); o.value = k; how.append(o); }
    const cmd = deps.el("input", "mono");
    cmd.placeholder = "npx -y @modelcontextprotocol/server-memory";
    const url = deps.el("input", "mono");
    url.placeholder = "https://mcp.example.com/mcp";
    const f = (label, input, hint) => { const l = deps.el("label", "field", label); l.append(input); if (hint) l.append(deps.el("small", "", hint)); return l; };
    const cmdF = f("실행할 프로그램", cmd), urlF = f("주소", url, "HTTP 연결은 https 주소만 사용할 수 있어요.");
    // The server's key: a header for an address, an environment variable for a program. It goes to the agents' own
    // config files only; the request that is kept and shown carries its name.
    const key = deps.el("input", "mono"); key.type = "password"; key.autocomplete = "new-password"; key.spellcheck = false;
    const keyHeader = deps.el("input", "mono"); keyHeader.placeholder = "Authorization";
    const keyEnv = deps.el("input", "mono"); keyEnv.placeholder = "GITHUB_TOKEN";
    const keyF = f("키나 토큰 (선택)", key, "키가 필요한 서버만 넣어요. 에이전트의 설정 파일에만 저장하고, Arkism에는 남기지 않아요.");
    const keyHeaderF = f("키를 보낼 헤더 이름", keyHeader, "비워 두면 Authorization: Bearer로 보내요. 서버 안내에 다른 이름이 적혀 있으면 그 이름을 넣어요.");
    const keyEnvF = f("키를 넣을 환경 변수 이름", keyEnv, "서버 안내에 적힌 이름이에요. 예: GITHUB_TOKEN");
    // 연결 방식: two pill buttons drive the select (the preset picker sets the select and calls sync).
    const howSeg = deps.el("div", "segment mcp-how");
    const howBtns = [["stdio", "stdio", "프로그램 실행"], ["http", "http", "https 주소"]].map(([k, code, sub]) => {
      const b = deps.el("button", "tab"); b.type = "button"; b.dataset.how = k;
      b.append(deps.el("code", "", code), deps.el("small", "", sub));
      b.addEventListener("click", () => { how.value = k; sync(); });
      howSeg.append(b);
      return b;
    });
    how.value = "http"; // an address to paste is the plain start; a program to run sits behind 자세히
    const sync = () => { cmdF.hidden = how.value !== "stdio"; urlF.hidden = keyHeaderF.hidden = how.value !== "http"; keyEnvF.hidden = how.value !== "stdio"; howBtns.forEach((b) => b.classList.toggle("active", b.dataset.how === how.value)); };
    how.addEventListener("change", sync);
    sync();
    // Every agent in use that the app can add a server to starts picked; 자세히 narrows it. Once the host has reported
    // its agents, only those it found start picked: for one that is not installed it could only fail.
    const able = deps.shownAgents().filter(([k]) => SWITCHABLE.mcp.includes(k));
    const known = deps.state.data.tools?.agents || [], here = known.filter((a) => a.found).map((a) => a.id);
    const picked = new Set(able.map(([k]) => k).filter((k) => !known.length || here.includes(k)));
    const agents = deps.el("div", "mcp-agents");
    for (const [k, n, spec] of able) {
      const r = deps.el("div", "mcp-agent");
      const tt = deps.el("div", "");
      tt.append(deps.el("span", "", n));
      const sw = deps.el("button", "switch");
      sw.type = "button";
      sw.setAttribute("role", "switch");
      sw.setAttribute("aria-label", n);
      sw.append(deps.el("i"));
      const draw = () => sw.setAttribute("aria-checked", String(picked.has(k)));
      draw();
      sw.addEventListener("click", () => { picked.has(k) ? picked.delete(k) : picked.add(k); draw(); });
      r.append(deps.agentLogo(spec, n), tt, sw);
      agents.append(r);
    }
    // 빠른 선택: the catalog's presets as chips; picking one runs the catalog's own fill (name, method, program or address).
    const preset = deps.catalog.presetField({ name, how, cmd, url, sync });
    const pick = preset.querySelector("select");
    const chips = deps.el("div", "mcp-presets");
    for (const o of [...pick.options].filter((x) => x.value)) {
      const p = (window.ArkismCatalog.PRESETS || []).find((x) => x.id === o.value);
      const c = deps.el("button", "mcp-preset"); c.type = "button";
      c.append(deps.el("code", "", p?.name || o.value), deps.el("small", "", p?.how === "http" ? "주소" : "프로그램"));
      c.addEventListener("click", () => { pick.value = o.value; pick.dispatchEvent(new Event("change")); chips.querySelectorAll(".mcp-preset").forEach((x) => x.classList.toggle("on", x === c)); });
      chips.append(c);
    }
    pick.hidden = true;
    preset.firstChild.textContent = "빠른 선택";
    preset.insertBefore(chips, pick);
    preset.append(deps.el("small", "", "고르면 이름·방식·프로그램(또는 주소)이 한 번에 채워져요."));
    const howF = deps.el("div", "field");
    howF.append("연결 방식", howSeg);
    const agentsF = deps.el("div", "field");
    agentsF.append("넣을 에이전트", agents, deps.el("small", "", "각 에이전트의 프로그램으로 서버에 추가해요."));
    const more = deps.el("details", "mcp-more");
    more.append(deps.el("summary", "", "자세히 · 이름, 연결 방식, 넣을 에이전트"), f("이름", name, "영문·숫자·@._/- · 최대 128자"), howF, keyHeaderF, agentsF);
    const main = deps.el("div", "mcp-main");
    main.append(preset, urlF, cmdF, keyF, keyEnvF, more);
    // Right column: the add requests sent lately, and what the two methods mean.
    const side = deps.el("aside", "mcp-side");
    const reqs = (deps.state.data.tools?.requests || []).filter((q) => q.kind === "mcp" || ASKED[q.kind]).slice(-5).reverse();
    const sideHead = (title, aside) => { const h = deps.el("div", "cn-sec-head"); h.append(deps.el("h3", "", title)); if (aside) h.append(deps.el("small", "", aside)); return h; };
    side.append(sideHead("최근 요청", reqs.length ? `${reqs.length}건` : ""));
    if (reqs.length) side.append(requestRows(reqs, true), deps.el("p", "cn-note", "적용될 때까지 상태를 다시 읽어요."));
    else side.append(deps.el("p", "cn-note", "아직 보낸 요청이 없어요."));
    const ways = deps.el("dl", "mcp-ways");
    ways.append(deps.el("dt", "", "주소 (http)"), deps.el("dd", "", "원격 서버 주소로 연결해요. 로그인이 필요하면 추가한 뒤 로그인해요."),
      deps.el("dt", "", "프로그램 실행 (stdio)"), deps.el("dd", "", "서버 컴퓨터에서 프로그램을 실행해요. Node.js(npx)나 uv(uvx)가 필요할 수 있어요."));
    side.append(sideHead("방식 고르기"), ways);
    const body = deps.el("div", "dialog-body");
    body.append(main, side);
    const foot = deps.el("div", "dialog-foot");
    const cancel = deps.button("취소", "");
    cancel.type = "submit";
    cancel.value = "cancel";
    const ok = deps.button("추가 요청", "primary");
    ok.type = "submit";
    ok.value = "ok";
    foot.append(cancel, ok);
    form.append(head, body, foot);
    form.addEventListener("submit", async (e) => {
      if (e.submitter?.value !== "ok") return;
      e.preventDefault();
      const n = name.value.trim() || autoName(how.value === "http" ? url.value : cmd.value, how.value === "http");
      const extra = how.value === "http" ? { url: url.value.trim() } : { command: splitArgs(cmd.value.trim()) };
      if (!/^[A-Za-z0-9@._/-]{1,128}$/.test(n) || (how.value === "http" ? !extra.url.startsWith("https://") : !extra.command.length) || !picked.size) {
        deps.notice("이름, 프로그램이나 https 주소, 에이전트를 확인해 주세요.");
        return;
      }
      const secret = key.value.trim();
      if (secret) {
        const http = how.value === "http", kn = (http ? keyHeader : keyEnv).value.trim() || (http ? "Authorization" : "");
        if (!kn) { keyEnv.focus(); deps.notice("키를 넣을 환경 변수 이름을 넣어 주세요."); return; }
        // Authorization takes a scheme; a key pasted with its own (Bearer …, Basic …) stays as it is.
        extra.secrets = [{ name: kn, value: http && kn.toLowerCase() === "authorization" && !/^[A-Za-z]+ \S/.test(secret) ? `Bearer ${secret}` : secret }];
      }
      ok.disabled = true;
      try {
        let r;
        for (const agent of picked) r = await deps.request("/v1/agent_tools/requests", { method: "POST", body: JSON.stringify({ scope: deps.state.scope, agent, kind: "mcp_add", name: n, enabled: true, ...extra }) });
        deps.state.data.tools.requests = r.agent_tools?.requests || deps.state.data.tools.requests;
        dlg.close();
        deps.notice(`${n} 추가를 요청했어요. 서버가 1분 안에 추가해요.`);
        deps.render(false);
        pollTools();
        deps.catalog.watchAdd(r, n);
      } catch (error_) { deps.notice(error_.message === "secret_detected" ? "키나 토큰처럼 보이는 값이 있어요. 키는 '키나 토큰' 칸에만 넣어 주세요." : error_.message === "invalid_request" && extra.secrets ? "키 이름이나 값을 확인해 주세요. 이름은 영문·숫자로, 값은 한 줄로 넣어요." : `요청하지 못했어요 (${globalThis.ArkismFailure.words(error_)}).`); ok.disabled = false; }
    });
    dlg.append(form);
    dlg.addEventListener("close", () => dlg.remove());
    document.body.append(dlg);
    dlg.showModal();
  }

  // The file each agent keeps its MCP servers in (internal/host/skills/agents_mcpfiles.go).
  const CONFIG_FILES = { claude_code: "~/.claude.json", codex: "~/.codex/config.toml", gemini: "~/.gemini/settings.json", zcode: "~/.zcode/cli/config.json", grok: "~/.grok/config.toml",
    antigravity: "~/.gemini/config/mcp_config.json", opencode: "~/.config/opencode/opencode.json", cursor: "~/.cursor/mcp.json", hermes: "~/.hermes/config.yaml" };

  function toolLogos(entry) {
    const on = deps.AGENTS.filter(([k]) => entry.agents[k] === "on");
    const box = deps.el("span", "cn-logos");
    if (!on.length) box.append(deps.el("span", "cn-quiet", "에이전트 없음"));
    on.forEach(([, n, logo]) => box.append(deps.agentLogo(logo, n)));
    return box;
  }


  function cnBadge(text, cls = "") { return deps.el("span", `cn-badge ${cls}`.trim(), text); }

  // A list row: div (it can hold its own buttons), Enter/Space open it like a click.
  function cnRow(id, parts, onOpen) {
    const r = deps.el("div", `cn-row${deps.state.selected === id ? " selected" : ""}`);
    r.tabIndex = 0;
    r.setAttribute("role", "button");
    r.dataset.id = id;
    r.append(...parts);
    const open = () => { removing = ""; deps.state.selected = id; document.querySelectorAll(".cn-row[data-id]").forEach((x) => x.classList.toggle("selected", x.dataset.id === id)); onOpen(); deps.openDetail(); };
    r.addEventListener("click", (e) => { if (!e.target.closest(".cn-mini, .switch")) open(); });
    r.addEventListener("keydown", (e) => { if ((e.key === "Enter" || e.key === " ") && e.target === r) { e.preventDefault(); open(); } });
    return r;
  }

  function cnRowBody(title, meta, extra) {
    const b = deps.el("div", "cn-row-body");
    const t = deps.el("div", "cn-row-title");
    t.append(...[].concat(title));
    b.append(t);
    const line = (cls, v) => { const d = deps.el("div", cls); d.append(v); return d; };
    if (extra) b.append(line("cn-row-desc", extra));
    if (meta) b.append(line("cn-row-meta", meta));
    return b;
  }

  // What it does is the row's title and its name the small line under it; without a description the name is the title.
  function whatRow(e, facts) {
    const name = deps.raw(deps.el("span", "cn-name", e.name)), line = deps.el("span", "");
    const rest = facts.filter(Boolean).join(" · ");
    if (!e.desc) return cnRowBody(name, rest);
    line.append(name, ...(rest ? [" · ", deps.el("span", "", rest)] : []));
    return cnRowBody(deps.raw(deps.el("span", "", e.desc)), line);
  }
  // The row's own switch: off for every agent that has it on, on for every agent in use that can take it. Arkism itself
  // has none, since turning it off would cut the agents from their memory; its detail still can.
  function rowSwitch(e, kind) {
    const can = deps.shownAgents().map(([k]) => k).filter((k) => SWITCHABLE[kind].includes(k));
    const on = can.filter((k) => e.agents?.[k] === "on");
    if (ours(e) || !can.length || !on.length && Object.values(e.agents || {}).includes("on")) return null;
    const sw = deps.switchButton(!!on.length, e.name, async () => {
      sw.disabled = true;
      for (const k of on.length ? on : can) await switchTool(e, k, !on.length);
    });
    sw.disabled = requestsFor(e).some((q) => q.status === "pending");
    return sw;
  }

  function cnMini(label, onClick) {
    const b = deps.el("button", "cn-mini", label);
    b.type = "button";
    b.addEventListener("click", (e) => { e.stopPropagation(); onClick(); });
    return b;
  }

  const BADGE = { ok: "", warn: "warn", off: "off" };

  // Which summary tile a server counts under.
  function toolGroup(entry) {
    if (deps.AGENTS.some(([k]) => needsLogin(entry, k))) return "login";
    if (entry.note) return "broken";
    if (!Object.values(entry.agents || {}).includes("on")) return "off";
    return answered(entry) ? "ok" : "on";
  }

  const TOOL_STATES = [["all", "전체"], ["ok", "정상"], ["on", "켜짐"], ["login", "로그인 필요"], ["broken", "연결 안 됨"], ["off", "꺼짐"]];
  // 분류: the agent tool sync sends no category, so plugins group by what they hold and MCP servers by how they connect.
  const holds = (kind) => (e) => (e.contents || []).some((it) => it.kind === kind);
  const TOOL_CATS = {
    plugin: [["skill", "스킬 포함", holds("skill")], ["mcp", "MCP 포함", holds("mcp")], ["command", "명령 포함", holds("command")]],
    mcp: [["local", "이 서버에서 실행", (e) => e.transport === "stdio"], ["remote", "주소로 연결", (e) => e.transport !== "stdio"]],
  };

  function renderTools() {
    const t = deps.state.data.tools;
    const plugin = deps.state.toolTab === "plugin";
    const table = deps.$("#table"), restore = deps.keepFocus();
    ["#controls", "#chips"].forEach((sel) => deps.$(sel).replaceChildren());
    if (!t) {
      deps.headExtras();
      deps.$("#stats").replaceChildren();
      const box = deps.el("div", "empty", "MCP 목록을 불러오지 못했어요. 잠시 뒤 다시 불러와 주세요.");
      const why = deps.el("details", "meta"); why.append(deps.el("summary", "", "자세히"), deps.el("p", "", deps.state.mode === "local" ? "이 목록은 앱이 1분마다 새로 만들어요. 설정 › 더 보기 › 정보 › 문제 해결에서 점검해 주세요." : "이 목록은 서버에서 arkism agents sync가 1분마다 새로 만들어요. 서버에서 돌고 있는지 확인해 주세요."));
      box.append(why);
      table.replaceChildren(box);
      const bar = deps.el("div", "v4s-bar"); bar.append(deps.button("다시 불러오기", "", "arrows-clockwise", refreshTools), ...deps.barActions());
      deps.$("#head-actions").replaceChildren(bar);
      return;
    }
    deps.headExtras(); // each tab carries its own count
    const age = t.collected_at ? Date.now() - new Date(t.collected_at).getTime() : Infinity;
    const stopped = !!t.collected_at && age > 60 * 60000; // over an hour: the sync that makes this list and applies the switches is not running
    if (age > 5 * 60000 && !stopped) deps.notice("목록이 5분 넘게 새로 오지 않았어요. 곧 다시 확인할게요.");
    deps.$("#stats").replaceChildren(); // each row says its own state; 필터 counts them
    if (stopped) {
      const note = deps.el("p", "cn-stale", `${deps.ago(t.collected_at)}에 받은 목록이에요. 서버에서 목록을 맞추는 작업이 멈춰 있어서, 지금 켜거나 꺼도 적용되지 않아요.`);
      note.setAttribute("role", "status");
      deps.$("#stats").prepend(note);
    }
    // 에이전트: only what that agent has on.
    const keys = deps.shownAgents().map(([k]) => k);
    if (!keys.includes(deps.state.toolAgent)) deps.state.toolAgent = "";
    const who = deps.state.toolAgent;
    // 검색 · 필터 (분류 · 상태 · 에이전트) · 설치 in one row, the same parts as the 스킬 list.
    const all = plugin ? t.plugins : t.servers;
    const cats = (plugin ? TOOL_CATS.plugin : TOOL_CATS.mcp).filter(([, , test]) => all.some(test));
    if (!cats.some(([id]) => id === deps.state.toolCat)) deps.state.toolCat = "all";
    const has = (agent) => (e) => !agent || e.agents?.[agent] === "on", is = (group) => (e) => group === "all" || toolGroup(e) === group;
    const inCat = cats.find(([id]) => id === deps.state.toolCat)?.[2] || (() => true), inState = is(deps.state.toolStatus), inAgent = has(who);
    const count = (...tests) => all.filter((e) => tests.every((ok) => ok(e))).length; // a chip counts what picking it shows: the other two filters stay
    const pick = (field, v) => () => { deps.state[field] = v; deps.state.selected = null; deps.render(); };
    const bar = deps.el("div", "v4s-bar");
    bar.append(deps.filterMenu(plugin ? "plugin" : "mcp", [
      { title: "카테고리", set: deps.state.toolCat !== "all", chips: cats.length ? [["전체", count(inState, inAgent), deps.state.toolCat === "all", pick("toolCat", "all")], ...cats.map(([id, label, test]) => [label, count(test, inState, inAgent), deps.state.toolCat === id, pick("toolCat", id)])] : [] },
      { title: "상태", set: deps.state.toolStatus !== "all", chips: TOOL_STATES.map(([k, l]) => [l, k === "all" ? "" : count(is(k), inCat, inAgent), deps.state.toolStatus === k, pick("toolStatus", k)]) },
      { title: "에이전트", set: !!who, zero: true, chips: [["모든 에이전트", "", !who, pick("toolAgent", "")], ...keys.map((k) => [deps.agentName(k), count(has(k), inCat, inState), who === k, pick("toolAgent", k)])] }]),
    ...deps.barActions());
    deps.$("#head-actions").replaceChildren(bar);
    const list = all.filter((e) => inAgent(e) && inState(e) && inCat(e) && deps.matches(`${e.name} ${e.target || ""} ${e.desc || ""}`));
    table.className = "cn-list";
    table.replaceChildren(...list.map((e) => {
      const [label, cls] = toolState(e);
      const ic = deps.el("span", "cn-row-icon"); ic.append(deps.icon(plugin ? "puzzle-piece" : ours(e) ? "brain" : "plug"));
      const tools = (e.tools || []).length;
      const users = toolUsers(e).length;
      const parts = [ic];
      if (plugin) {
        const counts = {};
        (e.contents || []).forEach((it) => { const k = ITEM_KIND[it.kind] || it.kind; counts[k] = (counts[k] || 0) + 1; });
        parts.push(whatRow(e, Object.entries(counts).map(([k, c]) => `${k} ${c}`)));
      } else {
        parts.push(whatRow(e, [tools ? `도구 ${tools}개` : "", users && !flowOff() ? `워크플로우 ${users}개` : ""]));
      }
      parts.push(toolLogos(e));
      const loginFor = deps.AGENTS.map(([k]) => k).find((k) => needsLogin(e, k));
      if (loginFor) parts.push(cnMini("로그인", () => toolAgentPopup(e, toolKind(e), loginFor, true)));
      else if (!plugin && e.note && reconnectAgents(e).length) parts.push(cnMini("다시 연결", () => reconnectTool(e)));
      const sw = rowSwitch(e, toolKind(e));
      if (!sw || cls === "warn") parts.push(cnBadge(label, BADGE[cls]));
      if (sw) parts.push(sw);
      return cnRow(`tool:${e.name}`, parts, deps.renderDetail);
    }));
    if (!list.length && all.length) table.append(deps.el("div", "empty", "조건에 맞는 항목이 없어요."));
    else if (!list.length) {
      // Nothing yet: one next step. Plugins come from Claude Code itself (/plugin); a server can be added here.
      const box = deps.el("div", "empty", plugin ? "아직 플러그인이 없어요. 서버의 Claude Code에서 /plugin 으로 설치하면 1분 안에 여기에 보여요. " : "아직 MCP 서버가 없어요. ");
      if (!plugin) box.append(deps.button("MCP 서버 추가", "small", null, openAddServer));
      table.append(box);
    }
    restore();
  }

  // A styled yes/no box (Figma 확인 팝업 253:18954) in place of the browser's await ask().
  function confirmPop(title, text, okLabel) {
    return new Promise((resolve) => {
      const dlg = deps.el("dialog", "cn-confirm");
      const form = deps.el("form");
      form.method = "dialog";
      const row = deps.el("div", "cn-confirm-btns");
      const no = deps.button("취소", "");
      no.value = "no"; no.type = "submit";
      const ok = deps.button(okLabel, "danger");
      ok.value = "ok"; ok.type = "submit";
      row.append(no, ok);
      form.append(deps.el("h2", "", title), deps.el("p", "", text), row);
      dlg.append(form);
      dlg.addEventListener("close", () => { resolve(dlg.returnValue === "ok"); dlg.remove(); });
      document.body.append(dlg);
      dlg.showModal();
      no.focus();
    });
  }

  function switchNote(waiting, can, login) {
    if (waiting?.kind === "mcp_restart") return " · 다시 연결 중";
    if (waiting) return waiting.enabled ? " · 켜는 중" : " · 끄는 중";
    if (login) return " · 로그인 필요";
    return can ? "" : " · 지원 안 함";
  }

  function switchTitle(can, on) {
    if (!can) return "이 에이전트는 아직 켜고 끌 수 없어요";
    return on ? "누르면 꺼요" : "누르면 켜요";
  }

  function toolSwitches(entry, kind) {
    const pendingFor = (agent) => requestsFor(entry).find((q) => q.status === "pending" && q.agent === agent);
    const listed = deps.AGENTS.filter(([k]) => entry.agents[k] === "on" || deps.shownAgents().some(([x]) => x === k)); // one that is hidden, but has it on, too
    const ag = cnSection(kind === "plugin" ? "켜 둔 에이전트" : "에이전트", `${listed.filter(([k]) => entry.agents[k] === "on").length} / ${listed.length}`);
    const grid = deps.el("div", "cn-chips");
    for (const [k, n, logo] of listed) {
      const can = SWITCHABLE[kind].includes(k);
      const on = entry.agents[k] === "on";
      const waiting = pendingFor(k);
      const login = needsLogin(entry, k);
      const cls = ["cn-chip", on ? "on" : "off", (waiting || login) && "staged"].filter(Boolean);
      const a = deps.el("button", cls.join(" "));
      a.type = "button";
      a.disabled = !can;
      a.append(deps.agentLogo(logo, n), n + switchNote(waiting, can, login));
      a.title = can ? "누르면 어떻게 적용되는지 보여 줘요" : switchTitle(can, on);
      if (can) a.addEventListener("click", () => toolAgentPopup(entry, kind, k));
      grid.append(a);
    }
    ag.append(grid, deps.el("p", "cn-note", "에이전트를 누르면 켜기·끄기·로그인을 해요. 노란 칸은 할 일이 남았어요."));
    return ag;
  }

  // A small window that says what clicking an agent does, where it lands on the server, and does it.
  function applyPopup(title, lead, rows, actions) {
    const dlg = deps.el("dialog", "apply-pop");
    const form = deps.el("form");
    form.method = "dialog";
    const head = deps.el("div", "dialog-head");
    const ht = deps.el("div", "");
    ht.append(deps.el("h2", "", title), deps.el("p", "", lead));
    const close = deps.el("button", "icon-btn plain");
    close.value = "cancel";
    close.setAttribute("aria-label", "닫기");
    close.append(deps.icon("x"));
    head.append(ht, close);
    const body = deps.el("div", "dialog-body");
    const steps = deps.el("ol", "apply-steps");
    rows.forEach((r) => steps.append(deps.el("li", "", r)));
    const status = deps.el("p", "apply-status");
    status.setAttribute("role", "status");
    status.hidden = true;
    body.append(steps, status);
    const foot = deps.el("div", "dialog-foot");
    foot.append(...actions(dlg, (text, cls = "") => { status.hidden = !text; status.className = `apply-status ${cls}`; status.replaceChildren(...sentences(text)); }));
    form.append(head, body, foot);
    dlg.append(form);
    dlg.addEventListener("close", () => dlg.remove());
    document.body.append(dlg);
    dlg.showModal();
    return { dlg, status, body };
  }

  function toolAgentPopup(entry, kind, agent, startLogin = false) {
    const n = deps.agentName(agent);
    const on = entry.agents[agent] === "on";
    const login = needsLogin(entry, agent);
    const remote = kind === "mcp" && entry.transport !== "stdio";
    const file = kind === "plugin" ? "~/.claude/plugins" : CONFIG_FILES[agent];
    let now = `지금 ${n}에서 꺼져 있어요.`;
    if (on) now = login ? `지금 ${n}에서 켜져 있어요. 그런데 로그인이 안 돼서 아직 못 써요.` : `지금 ${n}에서 켜져 있어요.`;
    const rows = [
      now,
      `켜고 끄면 서버의 ${file}에 넣고 빼요. 1분 안에 적용되고, ${n} 창을 새로 열면 바로 써요.`,
      remote ? "이 서버는 로그인이 필요할 수 있어요. 로그인을 누르면 브라우저가 열리고, 허용하면 서버에 자동으로 적용돼요." : null
    ].filter(Boolean);
    let busy = false;
    const pop = applyPopup(`${n} · ${entry.name}`, kind === "plugin" ? "플러그인" : "MCP 서버", rows, (dlg, show) => {
      const out = [];
      const sw = deps.button(on ? "끄기" : "켜기", on ? "ghost" : "primary", null, async () => { dlg.close(); await switchTool(entry, agent, !on); });
      if (remote && on) {
        const lg = deps.button(login ? "로그인" : "다시 로그인", login ? "primary" : "", "lock-simple", async () => {
          if (busy) return;
          busy = true;
          lg.disabled = sw.disabled = true;
          try {
            await mcpLogin(entry, agent, show, pop);
            show(`${n}에 로그인했어요. 이제 ${entry.name} 도구를 쓸 수 있어요.`, "ok");
            await refreshTools();
            setTimeout(() => dlg.close(), 1500);
          } catch (e) {
            show(globalThis.ArkismFailure.plain(`로그인하지 못했어요: ${e.message}`), "error");
          } finally {
            busy = false;
            lg.disabled = sw.disabled = false;
          }
        });
        out.push(lg);
      }
      out.push(sw);
      return out;
    });
    if (startLogin && remote && on) pop.dlg.querySelector(".dialog-foot .btn")?.click();
  }

  async function waitRequest(id, done, seconds) {
    const end = Date.now() + seconds * 1000;
    while (Date.now() < end) {
      const t = await loadTools();
      const q = (t?.requests || []).find((x) => x.id === id);
      if (q && done(q)) return q;
      await new Promise((r) => setTimeout(r, 2000));
    }
    throw new Error("서버가 답하지 않아요. 잠시 뒤 다시 해 주세요.");
  }

  // MCP sign-in: the server runs "<agent> mcp login NAME --no-browser"; this app opens the sign-in page and
  // catches the redirect on the PC (the CLI's loopback port), then hands it back for the server to replay.
  async function mcpLogin(entry, agent, show, pop) {
    show("서버에 로그인 준비를 부탁했어요. 1분 안에 로그인 창이 열려요…");
    const r = await deps.request("/v1/agent_tools/requests", { method: "POST", body: JSON.stringify({ scope: deps.state.scope, agent, kind: "mcp_login", name: entry.name, enabled: true }) });
    const mine = (r.agent_tools?.requests || []).findLast((q) => q.kind === "mcp_login" && q.agent === agent && q.name === entry.name);
    if (!mine) throw new Error("요청을 찾지 못했어요");
    const ready = await waitRequest(mine.id, (q) => q.status !== "pending", 120);
    if (ready.status !== "waiting" || !URL.canParse(ready.auth_url)) throw new Error(ready.error || "로그인 창을 열지 못했어요");
    const site = new URL(ready.auth_url).host; // named so the person can check where they sign in
    let target;
    if (deps.tauri) {
      show(`브라우저에 ${site} 로그인 창을 열었어요. 주소가 맞는지 보고 허용을 눌러 주세요. 끝나면 이 창으로 돌아와요.`);
      target = await deps.tauri.invoke("mcp_login", { authUrl: ready.auth_url }).catch((e) => {
        const m = String(e);
        if (m.includes("port_busy")) throw new Error("이 PC에서 로그인 주소를 받을 칸이 이미 쓰이고 있어요");
        throw new Error(m.includes("timeout") ? "10분 안에 로그인하지 않았어요" : m);
      });
    } else {
      target = await pastedRedirect(pop, ready.auth_url, site, show);
    }
    show("로그인을 마무리하는 중이에요…");
    await deps.request(`/v1/agent_tools/requests/${encodeURIComponent(mine.id)}/login`, { method: "POST", body: JSON.stringify({ scope: deps.state.scope, callback: target }) });
    const end = await waitRequest(mine.id, (q) => q.status === "done" || q.status === "failed", 90);
    if (end.status === "failed") throw new Error(end.error || "실패");
  }

  // A plain browser (development) cannot listen on the PC: open the page, paste the address it ends on.
  function pastedRedirect(pop, authUrl, site, show) {
    return new Promise((resolve, reject) => {
      const a = deps.el("a", "", "로그인 창 열기");
      a.href = authUrl;
      a.target = "_blank";
      a.rel = "noreferrer";
      const input = deps.el("input");
      input.placeholder = "허용 후 주소창의 http://localhost:… 주소를 붙여 넣으세요";
      const go = deps.button("확인", "primary", null, () => {
        const u = URL.canParse(input.value.trim()) ? new URL(input.value.trim()) : null;
        if (!u || !["localhost", "127.0.0.1"].includes(u.hostname)) {
          show("http://localhost: 로 시작하는 주소를 붙여 넣어 주세요.", "error");
          return;
        }
        box.remove();
        resolve(u.pathname + u.search);
      });
      const box = deps.el("div", "apply-paste");
      box.append(a, input, go);
      pop.body.append(box);
      pop.dlg.addEventListener("close", () => reject(new Error("창을 닫았어요")));
      show(`${site} 로그인 창을 열고 허용한 뒤, 주소를 아래에 붙여 넣어 주세요.`);
    });
  }

  function cnSection(title, aside) {
    const s = deps.el("section", "cn-sec");
    const h = deps.el("div", "cn-sec-head");
    h.append(deps.el("h3", "", title));
    if (aside) h.append(deps.el("small", "", aside));
    s.append(h);
    return s;
  }

  function cnFacts(pairs) {
    const dl = deps.el("dl", "cn-facts");
    pairs.filter(([, v]) => v).forEach(([k, v, cls]) => dl.append(deps.el("dt", "", k), deps.el("dd", cls || "", v)));
    return dl;
  }

  // A sentence, or a list of them: each is translated on its own.
  const sentences = (text) => [].concat(text || []).flatMap((line, i) => (i ? [" ", line] : [line]));

  function cnCallout(title, text, buttons = []) {
    const c = deps.el("div", "cn-callout");
    const p = deps.el("p", "");
    if (title) p.append(deps.el("strong", "", title), " ");
    p.append(...sentences(text));
    c.append(p);
    if (buttons.length) { const b = deps.el("div", "cn-btns"); b.append(...buttons); c.append(b); }
    return c;
  }

  function toolHistory(entry) {
    const hist = requestsFor(entry).slice(-5).reverse();
    if (!hist.length) return null;
    const sec = cnSection("최근 요청", `${hist.length}건`);
    sec.append(requestRows(hist));
    return sec;
  }

  function toolDetail(entry) {
    const kind = toolKind(entry);
    const [label] = toolState(entry);
    const body = deps.detailShell(kind === "plugin" ? "플러그인" : "MCP 서버");
    const d = deps.el("div", "cn-detail");
    const head = deps.el("div", "cn-head");
    head.append(deps.el("p", "cn-kind", [kind === "plugin" ? "플러그인" : "MCP 서버", entry.version ? `v${entry.version}` : "", label].filter(Boolean).join(" · ")),
      deps.raw(deps.el("h2", `cn-title${kind === "plugin" ? "" : " mono"}`, entry.name)));
    if (entry.desc) head.append(deps.raw(deps.el("p", "cn-desc", entry.desc)));
    const parts = [head];
    const loginFor = deps.AGENTS.map(([k]) => k).filter((k) => needsLogin(entry, k));
    if (loginFor.length) {
      parts.push(cnCallout(`${loginFor.map(value => deps.agentName(value)).join("·")} 로그인 필요`, "누르면 로그인 창이 열려요. 로그인할 서비스에서 허용하면 서버의 에이전트에 자동으로 적용돼요.",
        loginFor.map((k) => deps.button(`${deps.agentName(k)} 로그인`, "primary", null, () => toolAgentPopup(entry, kind, k, true)))));
    } else if (entry.note) {
      const fix = kind === "plugin" ? "Claude Code에서 /plugin 으로 다시 확인해 주세요."
        : entry.check?.ok === false ? [checkWhy(entry), ...(entry.transport === "stdio" ? ["고친 뒤 ‘다시 연결’을 누르면 바로 다시 확인해요."] : [])]
        : "‘다시 연결’을 누르거나, 서버의 에이전트에서 /mcp 를 열어 다시 인증해 주세요. 끝나면 1분 안에 여기 반영돼요.";
      parts.push(cnCallout(entry.note, fix,
        kind === "mcp" && reconnectAgents(entry).length ? [deps.button("다시 연결", "primary", null, () => reconnectTool(entry))] : []));
    }
    const btns = deps.el("div", "cn-btns");
    const on = Object.entries(entry.agents || {}).filter(([, v]) => v === "on").map(([k]) => k);
    const files = kind === "plugin" ? ["~/.claude/plugins"] : on.map((k) => CONFIG_FILES[k]).filter(Boolean); // the ones that hold it now
    if (kind === "mcp" && reconnectAgents(entry).length && (loginFor.length || !entry.note)) btns.append(deps.button("다시 연결", "", null, () => reconnectTool(entry)));
    // The config sits on the server, so the app hands over its path (copy) rather than opening it here.
    if (files.length) { const cp = deps.copyButton(files.join("\n"), "설정 파일 경로 복사", ""); cp.title = files.join("\n"); btns.append(cp); }
    if (btns.childElementCount) parts.push(btns);
    const conn = cnSection("연결");
    const seen = entry.check?.at || (kind === "plugin" || answered(entry) ? deps.state.data.tools?.collected_at : "");
    conn.append(cnFacts([["방식", kind === "plugin" ? "Claude Code 플러그인" : [entry.transport, entry.target].filter(Boolean).join(" · "), "mono"],
      ["설정 파일", files.join(" · "), "mono"],
      ["마지막 확인", seen ? deps.ago(seen) : "확인 안 함"]]));
    if (kind === "plugin") parts.push(pluginContents(entry), toolSwitches(entry, kind));
    else parts.push(conn, toolSwitches(entry, kind), serverTools(entry), serverCalls(entry));
    if (kind === "plugin") parts.push(conn);
    parts.push(...toolSkillSections(entry), ...(flowOff() ? [] : [toolExperts(entry)]));
    const hist = toolHistory(entry);
    if (hist) parts.push(hist);
    const foot = deps.el("div", "cn-foot");
    if (on.length) foot.append(deps.button(kind === "plugin" ? "끄기" : "연결 끊기", "cn-link", null, async () => {
      if (!await confirmPop(kind === "plugin" ? "플러그인을 끌까요?" : "연결을 끊을까요?", `${entry.name}를 ${on.map(value => deps.agentName(value)).join("·")}에서 끌까요? 설정은 보관돼서 다시 켜면 그대로 돌아와요.`, kind === "plugin" ? "끄기" : "연결 끊기")) return;
      for (const k of on) await switchTool(entry, k, false);
    }));
    if (kind === "plugin") foot.append(deps.el("span", "cn-grow"), deps.button("제거", "cn-link", null, async () => {
      if (!await confirmPop("플러그인을 제거할까요?", `${entry.name} 플러그인을 Claude Code에서 지울까요? 다시 쓰려면 새로 설치해야 해요.`, "제거")) return;
      try {
        const r = await deps.request("/v1/agent_tools/requests", { method: "POST", body: JSON.stringify({ scope: deps.state.scope, agent: "claude_code", kind: "plugin_remove", name: entry.name, enabled: false }) });
        deps.state.data.tools.requests = r.agent_tools?.requests || deps.state.data.tools.requests;
        deps.notice(`${entry.name} 제거를 요청했어요. 1분 안에 지워져요.`);
        deps.render(false);
        pollTools();
      } catch (e) { deps.notice(`요청하지 못했어요 (${globalThis.ArkismFailure.words(e)}).`); }
    }));
    if (foot.childElementCount) parts.push(foot);
    else if (kind === "mcp" && !ours(entry) && !requestsFor(entry).some((q) => q.kind === "mcp_remove" && q.status === "pending")) parts.push(removeServer(entry));
    d.append(...parts);
    body.append(d);
  }

  // A server that is off everywhere stays in the list only for the settings kept to switch it on again. They go for good,
  // so the card asks once more, in its own place. What it asks about outlives a redraw of the card.
  let removing = "";
  function removeServer(entry) {
    const box = deps.el("div", "");
    const show = (name) => { removing = name; draw(); box.querySelector("button")?.focus(); box.scrollIntoView?.({ block: "nearest" }); };
    const draw = () => {
      if (removing !== entry.name) {
        const foot = deps.el("div", "cn-foot");
        foot.append(deps.button("목록에서 지우기", "cn-link", null, () => show(entry.name)));
        return box.replaceChildren(foot);
      }
      const yes = deps.button("목록에서 지우기", "danger", null, async () => {
        yes.disabled = true;
        try {
          await askHost({ agent: "shared", kind: "mcp_remove", name: entry.name, enabled: false });
          removing = "";
          deps.notice(`${entry.name} 제거를 요청했어요. 1분 안에 지워져요.`);
          deps.render(false);
          deps.renderDetail();
          pollTools();
        } catch (e) { yes.disabled = false; deps.notice(`요청하지 못했어요 (${globalThis.ArkismFailure.words(e)}).`); }
      });
      const ask = cnCallout("목록에서 지울까요?", "보관해 둔 설정도 함께 지워요. 다시 쓰려면 새로 추가해야 해요.", [deps.button("취소", "", null, () => show("")), yes]);
      ask.classList.add("ask");
      box.replaceChildren(ask);
    };
    draw();
    return box;
  }

  // One request the host carries out (POST /v1/agent_tools/requests). It answers with the requests it knows; the lists follow.
  async function askHost(body) {
    const r = await deps.request("/v1/agent_tools/requests", { method: "POST", body: JSON.stringify({ scope: deps.state.scope, ...body }) })
      .catch((e) => { throw e.status === 400 ? new Error("이 서버는 아직 이 방법을 지원하지 않아요. 서버를 새 버전으로 올려 주세요.") : e; });
    deps.state.data.tools.requests = r.agent_tools?.requests || deps.state.data.tools.requests;
    return r.agent_tools?.requests || [];
  }

  // 다시 연결: a server that signs in is signed in again (mcp_login). A program server is taken out of each agent's
  // config and put back by the host in one step (mcp_restart), so closing the app never leaves it out.
  const reconnectAgents = (entry) => Object.keys(entry.agents || {}).filter((k) => entry.agents[k] === "on" && SWITCHABLE.mcp.includes(k));

  async function askRestart(entry, agent) {
    const mine = (await askHost({ agent, kind: "mcp_restart", name: entry.name, enabled: true })).findLast((q) => q.kind === "mcp_restart" && q.agent === agent && q.name === entry.name);
    if (!mine) throw new Error("요청을 찾지 못했어요");
    return mine.id;
  }

  function reconnectTool(entry) {
    const on = reconnectAgents(entry);
    if (entry.transport !== "stdio") return toolAgentPopup(entry, "mcp", on.find((k) => needsLogin(entry, k)) || on[0], true);
    const names = on.map(value => deps.agentName(value)).join("·");
    let busy = false;
    applyPopup(`다시 연결 · ${entry.name}`, "MCP 서버", [
      `${names} 설정에서 ${entry.name} 항목을 뺐다가 다시 넣어요. 설정 내용은 그대로예요.`,
      "1분쯤 걸려요. 창을 닫아도 서버가 끝까지 해요. 끝나면 에이전트를 새로 열어야 다시 붙어요."
    ], (dlg, show) => {
      const go_ = deps.button("다시 연결", "primary", null, async () => {
        if (busy) return;
        busy = true;
        go_.disabled = true;
        try {
          show("서버에 부탁하는 중…");
          const asked = [];
          for (const k of on) asked.push([k, await askRestart(entry, k)]);
          show("서버가 다시 넣고 있어요. 1분쯤 걸려요…");
          const failed = [];
          for (const [k, id] of asked) {
            const end = await waitRequest(id, (q) => q.status === "done" || q.status === "failed", 120);
            if (end.status === "failed") failed.push(`${deps.agentName(k)}: ${end.error || "실패"}`);
          }
          await refreshTools();
          if (failed.length) throw new Error(failed.join(" · "));
          const now = toolEntries().find((e) => e.name === entry.name && toolKind(e) === "mcp");
          if (now?.check?.ok === false) show(["다시 넣었지만 아직 연결되지 않아요.", checkWhy(now)], "error");
          else {
            show(`다시 연결했어요. ${names} 창을 새로 열면 바로 써요.`, "ok");
            setTimeout(() => dlg.close(), 1500);
          }
        } catch (e) {
          show(globalThis.ArkismFailure.plain(`다시 연결하지 못했어요: ${e.message}`), "error");
          void refreshTools();
        } finally {
          busy = false;
          go_.disabled = false;
        }
      });
      return [go_];
    });
  }

  // 12b 들어 있는 것: the skills, MCP servers and commands a plugin bundles (read from its folder on the server).
  const ITEM_KIND = { skill: "스킬", mcp: "MCP", command: "명령" };

  function itemRows(list) {
    const box = deps.el("div", "cn-sublist");
    for (const it of list) {
      const r = deps.el("div", "cn-subrow");
      if (it.label) r.append(deps.el("span", "cn-kindtag", it.label));
      const t = deps.el("div", "cn-subrow-body");
      t.append(deps.raw(deps.el("code", "", it.name)));
      if (it.desc) t.append(deps.raw(deps.el("small", "", it.desc)));
      r.append(t);
      if (it.risky) r.append(cnBadge("확인", "warn"));
      box.append(r);
    }
    return box;
  }

  function pluginContents(entry) {
    const items = entry.contents || [];
    const s = cnSection("들어 있는 것", items.length ? `${items.length}개` : "");
    s.append(items.length ? itemRows(items.map((it) => ({ ...it, label: ITEM_KIND[it.kind] || it.kind })))
      : deps.el("p", "cn-note", "서버가 아직 이 플러그인 폴더를 읽지 않았어요."));
    return s;
  }

  // 12 도구: what the server lists, ones that change or send something first; 최근 호출: today's calls in the transcripts.
  function serverTools(entry) {
    const tools = [...(entry.tools || [])].sort((a, b) => Number(!!b.risky) - Number(!!a.risky));
    const risky = tools.filter((t) => t.risky).length;
    const s = cnSection("제공 도구", tools.length ? `${tools.length}개` : "");
    if (!tools.length) {
      const why = entry.transport !== "stdio" ? "주소로 연결하는 서버는 로그인이 필요해 도구 목록을 읽지 않아요."
        : entry.check?.ok === false ? "연결되지 않아 도구 목록을 읽지 못했어요."
        : entry.check && !entry.calls ? "이 서버는 도구를 제공하지 않아요." : "서버가 하루에 한 번 도구 목록을 물어봐요. 아직 답을 받지 못했어요.";
      s.append(deps.el("p", "cn-note", why));
      return s;
    }
    if (risky) s.append(deps.el("p", "cn-note", `‘확인’ 표시는 바꾸거나 보내는 도구예요 · ${risky}개`));
    const list = itemRows(tools.slice(0, 5));
    s.append(list);
    if (tools.length > 5) {
      const more = deps.button(`${tools.length - 5}개 더 보기`, "cn-link");
      more.addEventListener("click", () => { list.replaceWith(itemRows(tools)); more.remove(); });
      s.append(more);
    }
    return s;
  }

  function serverCalls(entry) {
    const c = entry.calls;
    const s = cnSection("최근 호출", c ? `오늘 ${c.today}번` : "");
    if (!c?.recent?.length) { s.append(deps.el("p", "cn-note", "오늘은 이 서버의 도구를 부르지 않았어요.")); return s; }
    for (const call of c.recent) {
      const r = deps.el("div", "cn-call");
      const who = deps.AGENTS.find(([k]) => k === call.agent);
      if (who) r.append(deps.agentLogo(who[2], who[1]));
      r.append(deps.el("code", "", call.tool), deps.el("span", "cn-grow"), deps.el("span", call.ok ? "cn-muted" : "cn-warn", call.ok ? "성공" : "실패"), deps.el("span", "cn-quiet", deps.ago(call.at)));
      s.append(r);
    }
    return s;
  }

  // 연결된 스킬·스크립트: hub skills whose name or description names this server; their scripts/ files come from the resolved bundle.
  const norm = (t) => String(t || "").toLowerCase().replace(/[^a-z0-9가-힣]+/g, "");
  function toolSkills(entry) {
    const key = norm(entry.name).replace(/mcp$/, "");
    if (key.length < 3) return [];
    return (deps.state.data.skills || []).filter((sk) => sk.status !== "deprecated" && (norm(sk.name).replace(/mcp$/, "") === key || norm(`${sk.name} ${sk.description}`).includes(key)));
  }
  const scriptCache = new Map();
  let scriptContext = "";
  const scriptContextKey = () => JSON.stringify([deps.state.server, deps.state.scope, deps.generation]);
  function skillScripts(sk) {
    const context = scriptContextKey();
    if (context !== scriptContext) { scriptCache.clear(); scriptContext = context; }
    if (!scriptCache.has(sk.id)) {
      scriptCache.set(sk.id, deps.request("/v1/skills/resolve", { method: "POST", body: JSON.stringify({ scope: deps.state.scope, refs: [`${sk.id}@latest-approved`] }) })
        .then((r) => (r.items || r.skills || r.resolved || [r]).flatMap((x) => x?.bundle?.files || []).map((f) => f.path).filter((f) => /(^|\/)scripts\//.test(f)))
        .catch(() => { scriptCache.delete(sk.id); return null; })); // null: failed, so the section says so (and the next opening asks again) instead of hiding (#465)
    }
    return scriptCache.get(sk.id).then(paths => context === scriptContextKey() ? paths : []);
  }
  function toolSkillSections(entry) {
    const list = toolSkills(entry);
    if (!list.length) return [];
    const s = cnSection("연결된 스킬", `${list.length}개`);
    s.append(itemRows(list.map((sk) => ({ name: sk.name, desc: sk.description, label: ITEM_KIND.skill }))));
    const sc = cnSection("스크립트");
    sc.hidden = true;
    void Promise.all(list.map((sk) => skillScripts(sk).then((fs) => fs && fs.map((f) => ({ name: f, desc: sk.name, label: "스크립트" }))))).then((rows) => {
      const all = rows.filter(Boolean).flat(), failed = rows.includes(null);
      if (!all.length && !failed) return;
      sc.querySelector("h3 small")?.remove();
      if (all.length) sc.append(itemRows(all));
      if (failed) sc.append(deps.el("div", "empty", "스크립트 목록을 불러오지 못했어요. 다시 열면 다시 불러와요."));
      sc.hidden = false;
    });
    return [s, sc];
  }
  // 쓰는 워크플로우: workflows with an AI step whose 울타리 or tools name this server or plugin.
  const flowOff = () => !!document.querySelector('.nav-item[data-menu="agent"]')?.hidden; // FLOW is off the menu: no links to it here
  function toolUsers(entry) {
    const uses = (n) => ["ai", "ai_once"].includes(n.type) && `${n.config?.tools || ""} ${n.config?.fence || ""}`.includes(entry.name);
    return (deps.state.data.crew || []).filter((r) => r.crew?.type === "workflow" && (r.crew.graph?.nodes || []).some(uses));
  }

  function toolExperts(entry) {
    const users = toolUsers(entry);
    const s = cnSection("쓰는 워크플로우");
    s.append(users.length ? deps.el("p", "cn-text", users.map((r) => `$${r.crew.handle}`).join(", ")) : deps.el("p", "cn-note", "아직 없어요 · AI 노드의 울타리에 도구 이름을 적으면 여기 보여요"));
    return s;
  }

  return {
    get confirmPop() { return confirmPop; },
    get loadTools() { return loadTools; },
    get openAddServer() { return openAddServer; },
    get pendingTool() { return pendingTool; },
    get pollTools() { return pollTools; },
    get refreshTools() { return refreshTools; },
    get renderTools() { return renderTools; },
    get toolDetail() { return toolDetail; },
    get toolEntries() { return toolEntries; }
  };
}
