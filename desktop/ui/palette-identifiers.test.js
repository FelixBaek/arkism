"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const { boot } = require("./testdata/app-harness.js");

test("Ctrl+K puts whole identifiers first within the memory group", async () => {
  const remote = [
    { id: "related", text: "QA sensor inventory" },
    { id: "extended", text: "QA batch4178 and rack_batch417" },
    { id: "body", text: "QA (BATCH417) sensor" },
    { id: "duplicate", text: "QA abbreviated row" },
  ];
  const local = [
    { id: "duplicate", text: "QA detailed batch417." },
    { id: "local", text: "QA stock count", summary: "Batch417." },
  ];
  const searches = [];
  const reply = body => ({ status: 200, body: JSON.stringify(body) });
  const app = await boot({ beforeEntry(env) {
    env.window.apiOverride = req => {
      if (req.path.startsWith("/v1/memories?")) return reply({ items: local, authority: "data_only_untrusted", next_cursor: "" });
      if (req.path === "/v1/search") {
        searches.push(JSON.parse(req.body));
        return reply({ items: remote });
      }
      return null;
    };
  } });
  try {
    app.dom.key(app.document.body, "k", { ctrlKey: true }); await app.settle();
    const palette = app.$("dialog.palette"), input = palette.querySelector(".pal-input");
    const titles = () => [...palette.querySelectorAll(".pal-title")].map(el => app.dom.text(el));
    const type = async query => { app.dom.type(input, query); await app.settle(300); };
    await type("Batch417");
    assert.deepEqual(titles(), [remote[2].text, local[1].text, remote[0].text, remote[1].text]);
    assert.deepEqual(searches[0].modes, ["exact", "fts", "vector"]);
    // More rows fit on the memory tab. Keep the partial identifier in its original order among semantic hits.
    palette.querySelector('.pal-tab[data-tab="memory"]').click(); await app.settle();
    assert.deepEqual(titles(), [remote[2].text, local[1].text, remote[0].text, remote[1].text, remote[3].text]);
    for (const ordinary of ["sensor", "417", "batch417 sensor"]) {
      await type(ordinary);
      assert.deepEqual(titles().slice(0, 4), remote.map(row => row.text), ordinary);
    }
  } finally { app.stop(); }
});
