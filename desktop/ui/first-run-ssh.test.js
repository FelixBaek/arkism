// The start card on a server connection: the server's report lists the server's own agents, so what the app connected
// on this PC comes from its install record. The app looks for new agents every minute here too.
// Run: node --test desktop/ui/*.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const { boot } = require("./testdata/app-harness.js");

const ok = (body) => ({ status: 200, body: JSON.stringify(body) });
const EMPTY = ["/v1/memories", "/v1/memory_candidates"];
let app, t;
test.before(async () => {
  app = await boot({
    remote: true,
    invoke: { agents_setup: null, ssh_host_key_check: { state: "trusted" } },
    beforeEntry(env) {
      env.window.apiOverride = (a) => {
        if (a.path.startsWith("/v1/agent_tools")) return ok({ agent_tools: { collected_at: new Date().toISOString(), servers: [], plugins: [], requests: [], agents: [], extractor: { cli: "claude", state: "ready" } } });
        return EMPTY.some((p) => a.path.startsWith(p)) ? ok({ items: [], next_cursor: "", total: 0, authority: "data_only_untrusted" }) : null;
      };
    }
  });
  t = app.dom.text;
  await app.settle(2000);
  for (let i = 0; i < 20 && !/시작하기/.test(t(app.$("#table"))); i++) await app.settle(500);
});
test.after(() => app?.stop());

test("over SSH: the card promises a later agent, names the ones of this PC and the file that needs a fix", async () => {
  assert.match(t(app.$("#table")), /Claude Code나 Codex를 설치하면 1분 안에 이어져요/);
  assert.ok(!app.calls.some(([c]) => c === "import_agent_memories"), "the instruction files are read only for 이 PC");
  app.fake.agents_setup = { ok: true, at: 1, summary: { installed: true, backup: "", files: [], agents: ["claude_code"] } };
  await app.settle(60000);
  assert.match(t(app.$("#table")), /Claude Code에 Arkism을 이었어요/);
  assert.match(t(app.$("#table")), /연결됨/);
  app.fake.agents_setup.summary.skipped = ["/home/me/.codex/config.toml"];
  await app.settle(60000);
  assert.match(t(app.$("#table")), /일부만 연결됨/);
  assert.match(t(app.$("#table")), /\/home\/me\/\.codex\/config\.toml/);
});
