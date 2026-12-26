// UI language coverage: re-extracts every Korean string in desktop/ui and checks each dictionary (i18n-<code>.js).
// English is the reference; every other language must have exactly its keys, the same placeholders and no Korean left.
// Run: node --test desktop/ui/*.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const { extract, stale } = require("./i18n-extract.js");
const { makeTranslator, HANGUL, DICTIONARIES } = require("./i18n.js");

// look.js owns the language list; run it with just enough of a page around it.
function languages() {
  const page = { navigator: { language: "ko-KR" }, localStorage: { getItem: () => null, setItem() {} }, CustomEvent: class {},
    document: { addEventListener() {}, documentElement: { removeAttribute() {}, setAttribute() {}, style: { setProperty() {} } } } };
  page.window = page;
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, "look.js"), "utf8"), page);
  return page.ArkismLook.languages.map(([code]) => code);
}
const codes = languages().filter((c) => c !== "ko");
function loadDicts() {
  const sandbox = { window: {} };
  for (const c of codes) vm.runInNewContext(fs.readFileSync(path.join(__dirname, `i18n-${c}.js`), "utf8"), sandbox);
  return sandbox.window.ArkismI18nDicts;
}
const dicts = loadDicts();
const dict = dicts.en;
const { translate } = makeTranslator(dict);
const { statics, templates } = extract(__dirname);
const placeholders = (s) => [...s.matchAll(/\{(\d+)\}/g)].map((m) => m[1]).sort().join(",");

test("each language in the picker has one dictionary file, and no file is left without a language", () => {
  assert.ok(codes.length >= 10, "Korean plus at least ten languages");
  const files = fs.readdirSync(__dirname).filter((f) => /^i18n-.+\.js$/.test(f) && !/^i18n-extract\.js$|\.test\.js$/.test(f)).map((f) => f.slice(5, -3));
  assert.deepEqual(files.sort(), [...codes].sort());
  for (const c of codes) assert.ok(dicts[c]?.strings && dicts[c]?.patterns, `${c}: registers { strings, patterns }`);
  assert.deepEqual([...DICTIONARIES].sort(), [...codes].sort(), "i18n.js DICTIONARIES loads exactly the picker's languages");
});

test("every static string has its own English entry", () => {
  // an exact entry, not a lucky pattern match: "{0}건" would otherwise turn "조건" into "조 req"
  const missing = [...statics.keys()].filter((s) => !Object.hasOwn(dict.strings, s));
  const pct = (100 * (statics.size - missing.length)) / statics.size;
  console.log(`i18n: ${statics.size} static strings, ${missing.length} untranslated (${pct.toFixed(1)}% covered)`);
  if (missing.length) console.log("  untranslated:\n" + missing.slice(0, 40).map((s) => `   - ${s} (${statics.get(s)[0]})`).join("\n"));
  assert.equal(missing.length, 0, `${missing.length} of ${statics.size} static strings have no English`);
});

test("every template string has a pattern", () => {
  const missing = [...templates.keys()].filter((k) => !Object.hasOwn(dict.patterns, k));
  console.log(`i18n: ${templates.size} template strings, ${missing.length} without a pattern`);
  if (missing.length) console.log("  no pattern:\n" + missing.slice(0, 40).map((s) => `   - ${s} (${templates.get(s)[0]})`).join("\n"));
  assert.equal(missing.length, 0, `${missing.length} of ${templates.size} templates have no pattern`);
});

test("no English entry outlives its Korean", () => {
  // Keys are the Korean sentences themselves: rewording one in the code leaves its old entry behind and the new text
  // untranslated. The test above catches the new text; this one catches the old entry, so the two move together.
  const old = stale(dict, __dirname);
  console.log(`i18n: ${Object.keys(dict.strings).length} strings, ${old.strings.length} stale; ${Object.keys(dict.patterns).length} patterns, ${old.patterns.length} stale`);
  for (const [kind, keys] of Object.entries(old)) if (keys.length) console.log(`  stale ${kind}:\n` + keys.slice(0, 40).map((k) => `   - ${k}`).join("\n"));
  assert.deepEqual(old, { strings: [], patterns: [] }, "remove these from i18n-en.js, or put the English on the reworded Korean");
});

for (const code of codes.filter((c) => c !== "en")) {
  test(`${code}: exactly the English keys, translated, with the same placeholders`, () => {
    const d = dicts[code], bad = [];
    // An English fallback (tools/i18n_sync.mjs --fallback) is allowed only where it is listed, and only while it is the English.
    for (const ko of d.fallback || []) {
      const kind = Object.hasOwn(dict.strings, ko) ? "strings" : "patterns";
      if (d[kind][ko] !== dict[kind][ko]) bad.push(`fallback is not the English: ${ko}`);
    }
    if (d.fallback?.length) console.log(`  ${code}: ${d.fallback.length} entries still show English (fallback)`);
    for (const kind of ["strings", "patterns"]) {
      const want = Object.keys(dict[kind]), have = new Set(Object.keys(d[kind]));
      const missing = want.filter((k) => !have.has(k)), extra = [...have].filter((k) => !Object.hasOwn(dict[kind], k));
      if (missing.length) bad.push(`${missing.length} ${kind} missing, e.g. ${missing.slice(0, 5).join(" | ")}`);
      if (extra.length) bad.push(`${extra.length} ${kind} not in English, e.g. ${extra.slice(0, 5).join(" | ")}`);
      for (const [k, v] of Object.entries(d[kind])) {
        if (typeof v !== "string" || !v.trim() || HANGUL.test(v)) bad.push(`untranslated: ${k} → ${v}`);
        else if (placeholders(k) !== placeholders(v)) bad.push(`placeholders differ: ${k} → ${v}`);
      }
    }
    if (bad.length) console.log(`  ${code}:\n` + bad.slice(0, 40).map((b) => `   - ${b}`).join("\n"));
    assert.equal(bad.length, 0, `${code}: ${bad.length} problems; run node tools/i18n_sync.mjs (see guide/development.md)`);
  });
}

test("the rail names its menus in the reader's language", () => {
  // Written in Korean like every other word of the page, so each dictionary names them.
  const html = fs.readFileSync(path.join(__dirname, "index.html"), "utf8"), shell = fs.readFileSync(path.join(__dirname, "shell.js"), "utf8");
  for (const [menu, name] of [["home", "검토"], ["memory", "기억"], ["skills", "스킬"], ["plugin", "플러그인"]]) {
    const rail = new RegExp(`data-menu="${menu}"[^>]*>.*?<span>([^<]*)</span>`).exec(html)?.[1];
    assert.equal(rail, name, `rail ${menu}`);
    for (const code of codes) assert.ok(dicts[code].strings[name], `${code}: ${name}`);
    if (menu !== "home") assert.match(new RegExp(`${menu}: \\{ label: "([^"]+)"`).exec(shell)?.[1] || "", /^(MEMORY|SKILLS|PLUGINS)$/, `shell ${menu}`);
  }
  // FLOW left the rail (workflows move to n8n): its button stays, hidden, like GALLERY. TOOLS split into Skills and Plugins.
  assert.match(html, /data-menu="agent" type="button" hidden>/);
  assert.doesNotMatch(html, /data-menu="connect"/);
  // Korean words that name a menu elsewhere (the Home tab, flow and tool mentions) map to the English menu name.
  for (const code of codes) for (const [ko, en] of [["홈", "Home"], ["흐름", "Flow"], ["도구", "Tools"]]) assert.equal(dicts[code].strings[ko], en, `${code}: ${ko}`);
});

test("each pattern keeps its placeholders and translates a sample, in every language", () => {
  const bad = [];
  for (const code of codes) {
    const t = makeTranslator(dicts[code]).translate;
    for (const [k, out0] of Object.entries(dicts[code].patterns)) {
      if (placeholders(k) !== placeholders(out0)) { bad.push(`${code} placeholders differ: ${k} → ${out0}`); continue; }
      const sample = k.replace(/\{(\d+)\}/g, (_, n) => `Q${n}x`);
      const out = t(sample);
      if (out === sample || (HANGUL.test(out) && !HANGUL.test(out0))) bad.push(`${code} no match: ${sample} → ${out}`);
    }
  }
  assert.deepEqual(bad, []);
});

test("the host's sentence about a place without Gemini reads in every language, also inside a longer line", () => {
  const said = "이 컴퓨터가 있는 지역에서는 Google이 Gemini를 막고 있어요."; // host.GeminiRefused
  for (const code of codes) {
    const t = makeTranslator(dicts[code]).translate;
    for (const s of [said, `agy CLI: ${said}`, `gemini-x 시험 실패: ${said}`, `${said} 지금은 기본값으로 일해요.`]) assert.doesNotMatch(t(s), HANGUL, `${code}: ${s}`);
  }
});

test("translator details", () => {
  // exact, surrounding whitespace kept, collapsed whitespace, captures translated recursively, unknown text untouched
  const t = makeTranslator({ strings: { "저장": "Save", "기억": "Memory" }, patterns: { "{0}개 지웠어요": "Deleted {0}", "{0} 화면": "{0} screen" } }).translate;
  assert.equal(t("저장"), "Save");
  assert.equal(t("  저장\n"), "  Save\n");
  assert.equal(t("3개 지웠어요"), "Deleted 3");
  assert.equal(t("기억 화면"), "Memory screen");
  assert.equal(t("저장 · 기억"), "Save · Memory");
  assert.equal(t("모르는 문장"), "모르는 문장");
  assert.equal(t("plain English"), "plain English");
});

test("translator keeps words whole and leaves half-translated data alone", () => {
  const t = makeTranslator({
    strings: { "조건": "Condition", "지원 안 함": "Not supported", "· 이번 달 한도": "· this month's limit", "빠진 곳 있음": "Missing", "실패": "Failed" },
    patterns: { "{0}건": "{0} req", "{0}개{1}": "{0}{1}", "{0} 빠짐{1}": "{0} missing{1}", "{0} 실행": "Run {0}", "{0} · {1}명": "{0} · {1} people", "협업 워커 {0}명": "{0} workers", "{0}단계": "{0} steps", "{0}요일": "{0}day" }
  }).translate;
  assert.equal(t("3건"), "3 req");
  assert.equal(t("조건"), "Condition"); // exact wins; "조" is not a number
  assert.equal(t("개선"), "개선"); // "{0}개{1}" must not cut a word
  assert.equal(t("code-review 빠짐"), "code-review missing"); // empty capture
  assert.equal(t("git diff · 테스트 실행"), "git diff · 테스트 실행");
  assert.equal(t("$리서치 · 6단계 · 협업 워커 5명"), "$리서치 · 6 steps · 5 workers");
  assert.equal(t("Codex · 지원 안 함"), "Codex · Not supported");
  assert.equal(t("빠진 곳 있음 10"), "Missing 10");
  assert.equal(t("금요일"), "금day"); // a particle-like unit after a one-letter word is allowed
});

test("a one-letter unit stays with the last piece", () => {
  const t = makeTranslator({ strings: { "개인": "Personal", "교훈": "Lesson", "쓰임": "Usage" }, patterns: { "{0}회": "{0} times", "쓰임 {0}회": "Used {0} times", "교훈 · {0}": "Lesson · {0}" } }).translate;
  assert.equal(t("교훈 · 쓰임 3회"), "Lesson · Used 3 times");
  assert.equal(t("개인 · 교훈 · 쓰임 3회"), "Personal · Lesson · Used 3 times"); // not "{0}회" over the whole line
});

test("after a lone 1 the words are in the singular", () => {
  const say = (code, text) => makeTranslator(dicts[code]).translate(text);
  assert.equal(say("en", "1번 참고"), "Referenced 1 time");
  assert.equal(say("en", "12번 참고"), "Referenced 12 times");
  assert.equal(say("en", "작업 규칙 · 1일 전"), "Work rule · 1 day ago");
  assert.equal(say("en", "기억 1개"), "1 memory");
  assert.equal(say("de", "기억 1개"), "1 Erinnerung");
  assert.equal(say("es", "1번 참고"), "Consultado 1 vez");
  assert.equal(say("fr", "기억 1개"), "1 souvenir");
  assert.equal(say("pt", "1일 전"), "há 1 dia");
  // only the words right after the number, as far as the list knows them: "1 of these skills" stays
  const { translate } = makeTranslator({ strings: {}, patterns: { "이 스킬들 중 {0}개": "{0} of these skills", "새 스킬 {0}개": "{0} new skills" }, one: { new: "new", skills: "skill" } });
  assert.equal(translate("이 스킬들 중 1개"), "1 of these skills");
  assert.equal(translate("새 스킬 1개"), "1 new skill");
});

test("a line of joined labels is read label by label", () => {
  const dict = {
    strings: { "사실": "Fakt", "작업 규칙": "Arbeitsregel", "사용자 말": "Ihre Worte" },
    patterns: { "{0}시간 전": "vor {0} Std.", "작업 {0}": "Aufgabe {0}", "{0} 저장소에서만": "Nur in {0}", "{0} 저장소에서만 써요.": "Gilt nur in {0}.", "사실 · {0} · 끝": "Fakt: {0} (Ende)" }
  };
  const t = makeTranslator(dict).translate;
  assert.equal(t("사실 · 5시간 전"), "Fakt · vor 5 Std."); // not "vor Fakt · 5 Std."
  assert.equal(t("작업 규칙 · 5시간 전"), "Arbeitsregel · vor 5 Std.");
  assert.equal(t("사용자 말 · orbit-app 저장소에서만"), "Ihre Worte · Nur in orbit-app");
  assert.equal(t("orbit · app 저장소에서만"), "Nur in orbit · app"); // a name may hold the separator
  assert.equal(t("orbit · 사실 저장소에서만 써요."), "Gilt nur in orbit · Fakt."); // a sentence stays one sentence
  assert.equal(t("사실 · 1시간 전 · 끝"), "Fakt: vor 1 Std. (Ende)"); // a pattern that names the separator still counts
});

test("a text with hundreds of lines does not freeze the page", () => {
  const long = Array.from({ length: 60 }, (_, i) => `- 확인 ${i}: 문장 ${i}을 다시 읽어요.`).join("\n"), from = performance.now();
  translate(long);
  assert.ok(performance.now() - from < 3000, `${Math.round(performance.now() - from)} ms`);
});

test("one API key is singular", () => {
  assert.equal(translate("API 키"), "API key"); // #192: the key dialog labels a single key
});

test("each runner setting that was not applied is translated", () => {
  assert.equal(translate("외부 실행기 r · 실패 · 못 쓴 것: 고른 모델 / 도구 제한 · 비용 모름"), "Agent runner r · Failed · Not applied: chosen model / tool restriction · cost unknown");
});

test("the facts about a file of two skill versions are translated", () => {
  assert.equal(translate("선택판 · 지문만 제공 (바이너리) · 114바이트 · SHA-256 abc"), "Selected version · Fingerprint only (Binary file) · 114 bytes · SHA-256 abc");
});

test("a reworded Korean sentence leaves its old entry stale (8c845bab, e6adecdf)", () => {
  const os = require("os");
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "i18n-stale-"));
  try {
    fs.writeFileSync(path.join(dir, "a.js"), 'say("쓰임 확인 보기"); say("첫 줄\\n둘째 줄"); say(`${n}개를 지웠어요`);\n');
    const old = stale({
      strings: { "쓰임 확인 보기": "View use check", "검증 보기": "View verification", "첫 줄\n둘째 줄": "Line\nline" },
      patterns: { "{0}개를 지웠어요": "Deleted {0}", "{0}개 지웠어요": "Deleted {0}" }
    }, dir);
    assert.deepEqual(old, { strings: ["검증 보기"], patterns: ["{0}개 지웠어요"] });
  } finally { fs.rmSync(dir, { recursive: true, force: true }); }
});
