// A text that sends someone to 설정 › X must name a page 설정 has (shell.js), in Korean and in every other language.
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("fs");
const path = require("path");

const ROOT = path.join(__dirname, "..", "..");
const read = (f) => fs.readFileSync(path.join(ROOT, f), "utf8");
const pairs = (src) => [...src.matchAll(/\["[a-z]+", "([^"]+)"\]/g)].map((m) => m[1]);
const shell = read("desktop/ui/shell.js");
const MORE = pairs(shell.match(/const SETTINGS_MORE = (\[\[.*\]\]);/)[1]);
const TABS = pairs(shell.match(/settings: \{ label: "Settings", tabs: \[([\s\S]*?)\]\.map/)[1]);
// 메신저 left the menu with the FLOW screens; only those, off the menu themselves, still name it.
const FLOW = ["crew-automation.js", "team.js", "modules/crewNodes.mjs", "modules/crewRunView.mjs", "modules/crewWorkers.mjs"].map((f) => "desktop/ui/" + f);

// The pages named after "설정 › " in text, longest first: ["더 보기", "정보"], or null when 설정 has no such page.
const named = (text) => {
  const at = (names, s) => [...names].sort((a, b) => b.length - a.length).find((n) => s.startsWith(n));
  return [...text.matchAll(/설정 › ([^\n]*)/g)].map(([, rest]) => {
    const tab = at(TABS, rest);
    if (tab !== "더 보기" || !rest.startsWith("더 보기 › ")) return tab ? [tab] : null;
    const page = at(MORE, rest.slice("더 보기 › ".length));
    return page ? [tab, page] : null;
  });
};

function sources(dir, keep) {
  return fs.readdirSync(path.join(ROOT, dir), { withFileTypes: true }).flatMap((e) =>
    e.isDirectory() ? sources(`${dir}/${e.name}`, keep) : keep(e.name) ? [`${dir}/${e.name}`] : []);
}

test("설정 has the pages this test reads from shell.js", () => {
  assert.deepEqual(TABS, ["화면", "에이전트", "연결", "더 보기"]);
  assert.ok(MORE.includes("역할별 모델") && MORE.includes("정보"));
  assert.deepEqual(named("설정 › 더 보기 › 정보 › 문제 해결"), [["더 보기", "정보"]]);
  assert.deepEqual(named("설정 › 정보에서"), [null]);
  assert.deepEqual(named("설정 › 더 보기 › 모델에서"), [null]);
});

test("every text that names 설정 › X names a page that exists", () => {
  const files = [
    ...sources("desktop/ui", (f) => /\.(m?js|html)$/.test(f) && !/\.test\.js$|^i18n-/.test(f)),
    ...["internal", "cmd"].flatMap((d) => sources(d, (f) => f.endsWith(".go") && !f.endsWith("_test.go"))),
    "README.ko.md", ...sources("guide", (f) => f.endsWith(".ko.md"))];
  let seen = 0;
  const wrong = [];
  for (const f of files) {
    read(f).split("\n").forEach((line, i) => {
      const text = f.endsWith(".md") ? line : line.replace(/(^|[^:])\/\/.*/, "$1"); // a comment is not a text
      for (const m of text.matchAll(/설정 › [^"`*]*/g)) {
        seen++;
        if (FLOW.includes(f) && m[0].startsWith("설정 › 메신저")) continue;
        if (!named(m[0])[0]) wrong.push(`${f}:${i + 1} ${m[0]}`);
      }
    });
  }
  assert.ok(seen > 30, `the texts were read (${seen})`);
  assert.deepEqual(wrong, []);
});

test("the translations name the same page by the label its tab shows", async () => {
  const { load } = await import("../../tools/i18n_sync.mjs");
  const wrong = [];
  for (const [code, d] of Object.entries(load())) {
    for (const [ko, text] of [...Object.entries(d.strings), ...Object.entries(d.patterns)]) {
      for (const way of named(ko)) {
        if (!way) continue;
        const want = ["설정", ...way].map((l) => d.strings[l]).join(" › ");
        if (!text.includes(want)) wrong.push(`${code} ${want} | ${text}`);
      }
    }
  }
  assert.deepEqual(wrong, []);
});
