"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const { boot } = require("./testdata/app-harness.js");

test("palette runs explicit alternate wording only for memories and preserves the original query", async () => {
  const memoryCalls = [], skillCalls = [];
  const reply = items => ({ status: 200, body: JSON.stringify({ items }) });
  const app = await boot({ beforeEntry(env) {
    env.window.apiOverride = req => {
      if (req.path === "/v1/search") {
        const body = JSON.parse(req.body);
        memoryCalls.push(body);
        return reply(body.query === "bookbinder" ? [{ id:"qa-book", text:"The bookbinder uses linen thread." }] : []);
      }
      if (req.path === "/v1/skills/query") { skillCalls.push(JSON.parse(req.body).q); return reply([]); }
      return null;
    };
  }});
  try {
    app.dom.key(app.document.body,"k",{ctrlKey:true}); await app.settle();
    const palette = app.$("dialog.palette"), primary = palette.querySelector(".pal-input"), alt = palette.querySelector(".pal-alternate");
    const type = async (input,value) => { app.dom.type(input,value); await app.settle(320); };
    const query = "제본사는 무엇을 쓰나요?";
    await type(primary,query);
    assert.ok(alt.hidden);
    palette.querySelector('.pal-tab[data-tab="memory"]').click();
    assert.equal(alt.hidden,false);
    await type(alt,"bookbinder");
    assert.equal(primary.value,query);
    assert.match(app.dom.text(palette), /원문에 처음 질문의 답/);
    assert.ok(palette.querySelector(".pal-title").textContent.includes("linen"));
    assert.deepEqual(memoryCalls.at(-1),{...memoryCalls[0],query:"bookbinder"});
    assert.ok(!skillCalls.includes("bookbinder"));
    app.dom.type(alt,"unrelated empty wording"); await app.settle();
    assert.match(app.dom.text(palette), /서버에서도 찾는 중/);
    await app.settle(320);
    assert.doesNotMatch(app.dom.text(palette), /서버에서도 찾는 중/);
    assert.match(app.dom.text(palette), /검색 결과 없음/);
    await type(alt,"");
    assert.equal(memoryCalls.at(-1).query,query);
    assert.equal(palette.querySelector(".pal-title"),null);
    await type(alt,"bookbinder");
    await type(primary,"새로운 질문");
    assert.equal(alt.value,"");
    assert.equal(memoryCalls.at(-1).query,"새로운 질문");
  } finally { app.stop(); }
});
