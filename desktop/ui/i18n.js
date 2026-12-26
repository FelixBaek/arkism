// 화면 언어: 한국어 원문 그대로 두거나 다른 언어로 바꿔 보여 준다.
// 화면 코드는 한국어 문구를 그대로 쓰고, 다른 언어일 때만 이 파일이 DOM에 들어간 글자를 그 언어 사전(i18n-<code>.js, 언어마다 한 파일)으로 바꾼다.
// 사전은 모두 같은 모양 { strings, patterns }(복수형이 있는 언어는 숫자 1 뒤에 쓸 말 one도)이고 window.ArkismI18nDicts[code]에 들어간다. 언어 목록은 look.js가 가진다.
//   - 정확한 문장 사전 + `{0}` 자리 표시가 있는 패턴(템플릿 문자열에서 뽑음)
//   - MutationObserver가 새로 그려진 글자·title·placeholder·aria-label을 한 번씩 바꾸고 원문을 기억해 한국어로 되돌릴 수 있다
//   - data-no-i18n이 붙은 요소 아래(기억 본문·스킬 설명 같은 사용자 데이터)와 code·textarea·편집 칸은 건드리지 않는다
//   - confirm·alert·prompt 문구도 바꾼다
// 언어 선택은 look.js(설정 › 일반)가 저장한다. 저장한 값이 없으면 시스템 언어, 지원하지 않는 언어면 한국어.
(function (root) {
  "use strict";
  const HANGUL = /[가-힣ㄱ-ㆎ]/;
  const collapse = (s) => s.replace(/\s+/g, " ").trim();
  const PARTICLE = /[을를이가은는에의로으와과도만까께한처보부랑예요]/;
  const escapeRe = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

  function compile(dict) {
    const exact = new Map();
    const loose = new Map();
    for (const [k, v] of Object.entries(dict.strings || {})) {
      if (typeof v !== "string" || !v) continue;
      exact.set(k, v);
      const c = collapse(k);
      if (!loose.has(c)) loose.set(c, v);
      // "· 지원 안 함"처럼 구분자로 시작하는 문구는 구분자 없이도 찾는다 (줄을 " · "로 나눠 번역할 때).
      const bare = /^[·—]\s+/;
      if (bare.test(c) && bare.test(v) && !loose.has(c.replace(bare, ""))) loose.set(c.replace(bare, ""), v.replace(bare, ""));
    }
    const patterns = [];
    const entries = Object.entries(dict.patterns || {});
    for (const [k, v] of [...entries]) if (/^[·—] /.test(k) && /^[·—] /.test(v) && !(dict.patterns || {})[k.slice(2)]) entries.push([k.slice(2), v.slice(2)]);
    for (const [k, v] of entries) {
      if (typeof v !== "string" || !v) continue;
      const parts = k.split(/\{(\d+)\}/);
      let src = "^";
      const order = [];
      const edges = []; // per capture: [Hangul right before it, Hangul right after it] in the pattern (no space between)
      let literal = 0;
      let need = "";
      parts.forEach((p, n) => {
        if (n % 2) {
          src += "([\\s\\S]*?)"; order.push(Number(p));
          const before = parts[n - 1].slice(-1), after = (parts[n + 1] || "").slice(0, 1);
          edges.push([HANGUL.test(before), HANGUL.test(after) && !PARTICLE.test(after)]);
          return;
        }
        const lit = collapse(p);
        literal += lit.replace(/\s/g, "").length;
        if (lit.length > need.length) need = lit;
        src += p.split(/\s+/).map(escapeRe).join("\\s+");
      });
      if (!HANGUL.test(k)) continue;
      // 패턴에 " · "가 있으면 자리 표시에는 " · "가 들어가지 않는다: "{0} · {1}명"이 "A · 6단계 · 협업 워커 5명"을 엉뚱하게 자르지 않게.
      const lits = parts.filter((_, n) => n % 2 === 0).join("\u0000");
      const seps = [" · ", " — ", " / "].filter((x) => lits.includes(x));
      const hl = (lits.match(/[가-힣]/g) || []).length;
      const sentence = parts.some((x, n) => n % 2 === 0 && /[.!?]|요(?=$|\s)/.test(x));
      patterns.push({ re: new RegExp(src + "$"), order, edges, seps, hl, sentence, en: v, literal, need });
    }
    // 글자가 많이 고정된 패턴부터: "{0}개"보다 "스킬 {0}개를 옮길까요?"가 먼저.
    patterns.sort((a, b) => b.literal - a.literal);
    return { exact, loose, patterns };
  }

  // A capture must hold a whole word: "{0}건" may match "3건" but not "조건", "{0}개{1}" not "개선".
  // Before a Korean particle (를·에서·로…) a word may end in Hangul ("디자이너를"); before a unit (개·번·시…) it may not.
  // Empty captures are fine ("{0} 빠짐{1}" for "code-review 빠짐").
  function fits(p, m) {
    return p.edges.every(([before, unit], n) => {
      const c = m[n + 1];
      if (!c) return true;
      if (p.seps.some((x) => c.includes(x))) return false;
      // a one-letter unit ("{0}회") belongs to the last " · " piece only: "개인 · 교훈 · 쓰임 3회" is translated piece by piece
      if (p.hl < 2 && c.includes(" · ")) return false;
      if (before && HANGUL.test(c[0])) return false;
      if (unit && /[\s가-힣ㄱ-ㆎ]/.test(c[c.length - 1])) return false;
      return true;
    });
  }

  const SEPARATORS = ["\n", " · ", " → ", " — ", " - ", " / ", ": ", " ("];
  const LONGEST = 8; // pieces read as one phrase; trying every run of a text with hundreds of lines froze the page

  function makeTranslator(dict) {
    const { exact, loose, patterns } = compile(dict);
    const cache = new Map();
    // "Referenced 1 times": after a lone 1 the words take the form listed in the dictionary's `one`, up to the first word
    // the list does not know ("1 of these skills" stays).
    const forms = dict.one || {};
    const agree = (words) => {
      let known = true;
      return words.replace(/[^\s]+/g, (w) => { known = known && Object.hasOwn(forms, w); return known ? forms[w] : w; });
    };
    const fill = (text, caps) => text.replace(/\{(\d+)\}((?: [\p{L}-]+)*)/gu, (_, i, words) => {
      const value = caps[Number(i)] ?? "";
      return value + (value === "1" ? agree(words) : words);
    });
    // A label pattern that takes several " · " pieces into one place ("작업 {0}" for "작업 규칙 · 5시간 전") only counts
    // when neither another pattern nor the pieces on their own say it. A sentence may hold a name with " · " in it.
    const swallows = (p, m) => !p.sentence && !p.seps.includes(" · ") && m.slice(1).some((c) => c.includes(" · "));
    function fromPattern(core, depth) {
      const flat = collapse(core);
      let first = null, loosely = null;
      for (const p of patterns) {
        if (p.need && !flat.includes(p.need)) continue;
        const m = p.re.exec(core);
        if (!m || !fits(p, m)) continue;
        const caps = [];
        p.order.forEach((idx, n) => { caps[idx] = depth < 3 ? whole(m[n + 1], depth + 1) : m[n + 1]; });
        // 번역 못 한 한국어 자리 표시가 남으면: 한 글자짜리 패턴("{0}건")이거나 자리 표시가 " · "로 이어진 여러 말이면 버린다.
        if (caps.some((c) => HANGUL.test(c) && (p.hl < 2 || /\s[·—/]\s|: /.test(c)))) continue;
        const r = fill(p.en, caps);
        // 한글이 남으면 다음 패턴도 본다: "{0} · {1}명"보다 조각마다 맞는 패턴이 나을 수 있다.
        if (!HANGUL.test(r)) {
          if (!swallows(p, m)) return r;
          loosely ??= r;
        }
        if (first === null) first = r;
      }
      if (loosely === null) return first;
      const bits = core.split(" · ").map((b) => (HANGUL.test(b) && depth < 3 ? tr(b, depth + 1) : ""));
      return bits.every((b) => b && !HANGUL.test(b)) ? bits.join(" · ") : loosely;
    }
    // "빠진 곳 있음 10"처럼 끝에 숫자만 붙은 말
    function fromNumber(core, depth) {
      const m = /^(.*?[^\s\d.,])\s+(\d[\d.,]*[%KkM]?)$/.exec(core);
      if (!m || depth >= 3) return null;
      const head = whole(m[1], depth + 1);
      return head === m[1] ? null : head + " " + m[2];
    }
    // 자리 표시·조각은 끝까지 번역될 때만 바꾼다. 반쯤 바뀐 문장(대개 사용자 데이터)은 원문 그대로 둔다.
    const whole = (x, depth) => { const t = tr(x, depth); return HANGUL.test(t) ? x : t; };
    const hangulCount = (x) => (x == null ? Infinity : (x.match(/[가-힣ㄱ-ㆎ]/g) || []).length);
    function fromParts(core, depth) {
      if (depth >= 3) return null;
      for (const sep of SEPARATORS) {
        if (!core.includes(sep)) continue;
        const bits = core.split(sep);
        // " (" 뒤의 닫는 괄호는 마지막 조각과 함께 다룬다.
        const one = (b, n) => (sep === " (" && n > 0 && b.endsWith(")") ? "(" + whole(b.slice(0, -1), depth + 1) + ")" : whole(b, depth + 1));
        const out = [];
        // 조각을 앞에서부터 가장 길게 묶어 번역한다: "A에서 써요 · 누르면 뺄 예정 · PC 연결 안 됨"은 앞 두 조각이 한 문장.
        // 한 조각으로 안 되는 것만 뒤 조각과 묶어 본다.
        for (let i = 0; i < bits.length;) {
          const single = one(bits[i], i);
          let j = i + 1;
          if (HANGUL.test(single)) {
            for (j = Math.min(bits.length - (i === 0 ? 1 : 0), i + LONGEST); j > i + 1; j--) {
              const run = bits.slice(i, j).join(sep);
              const t = tr(run, depth + 1);
              if (t !== run && !HANGUL.test(t)) { out.push(t); break; }
            }
          }
          if (j === i + 1) out.push(single);
          i = j;
        }
        const joined = out.map((b, n) => (sep === " (" && n > 0 && b.startsWith("(") ? b.slice(1) : b)).join(sep);
        if (joined !== core) return joined;
      }
      return null;
    }
    function tr(s, depth = 0) {
      if (typeof s !== "string" || !HANGUL.test(s)) return s;
      const key = depth + "\u0000" + s; // 깊이마다 따로: 깊은 곳에서는 덜 번역된다
      const hit = cache.get(key);
      if (hit !== undefined) return hit;
      const lead = /^\s*/.exec(s)[0];
      const rest = s.slice(lead.length), trail = rest.slice(rest.trimEnd().length);
      const core = s.slice(lead.length, s.length - trail.length);
      let r = exact.get(core) ?? loose.get(collapse(core));
      if (r == null) {
        const a = fromPattern(core, depth);
        const b = a != null && !HANGUL.test(a) ? null : fromParts(core, depth) ?? fromNumber(core, depth);
        r = b != null && hangulCount(b) <= hangulCount(a) ? b : a;
      }
      r = r == null ? s : lead + r + trail;
      if (cache.size > 20000) cache.clear();
      cache.set(key, r);
      return r;
    }
    return { translate: (s) => tr(s, 0), patterns, exact };
  }

  // One literal import per language: the bundler makes each a lazy chunk, and only these files can ever load
  // (a template path would pull every i18n-*.js, Node helpers included, into the bundle). Same codes as look.js (i18n.test.js).
  const DICTIONARIES = {
    en: () => import("./i18n-en.js"), ja: () => import("./i18n-ja.js"), "zh-CN": () => import("./i18n-zh-CN.js"), "zh-TW": () => import("./i18n-zh-TW.js"),
    es: () => import("./i18n-es.js"), de: () => import("./i18n-de.js"), fr: () => import("./i18n-fr.js"), pt: () => import("./i18n-pt.js"),
    vi: () => import("./i18n-vi.js"), id: () => import("./i18n-id.js")
  };

  // Node(테스트)에서는 번역기만 쓴다.
  if (typeof window === "undefined" && typeof module !== "undefined" && module.exports) {
    module.exports = { makeTranslator, compile, HANGUL, DICTIONARIES: Object.keys(DICTIONARIES) };
    if (typeof document === "undefined") return;
  }

  let translator = makeTranslator({});
  const translate = (text) => translator.translate(text);
  const dictionaryTasks = new Map(); // code → Promise<translator>; a failed load is tried again next time
  const switches = globalThis.ArkismKeep.latest(); // the last language picked wins over a dictionary still loading
  function dictionary(code) {
    if (!dictionaryTasks.has(code)) dictionaryTasks.set(code, DICTIONARIES[code]().then(() => makeTranslator(root.ArkismI18nDicts[code]))
      .catch((error) => { dictionaryTasks.delete(code); throw error; }));
    return dictionaryTasks.get(code);
  }
  const LOCALES = { ko: "ko-KR", en: "en-US" }; // date formats; other codes are already locale tags
  const ATTRS = ["title", "placeholder", "aria-label"];
  const FIELD = /^(INPUT|TEXTAREA|SELECT)$/;
  const SKIP = "[data-i18n-id],[data-no-i18n],script,style,code,textarea,[contenteditable=''],[contenteditable='true']";
  const textOrig = new WeakMap(); // Text → { o: 원문, t: 번역 }
  const attrOrig = new WeakMap(); // Element → { [attr]: { o, t } }
  let lang = "ko";

  const skipped = (el) => !el || !!el.closest(SKIP);

  function doText(node) {
    const cur = node.data;
    const rec = textOrig.get(node);
    if (rec && cur === rec.t) return;
    if (!HANGUL.test(cur) || skipped(node.parentElement)) return;
    const t = translate(cur);
    textOrig.set(node, { o: cur, t });
    if (t !== cur) node.data = t;
  }
  function doAttr(el, name) {
    const cur = el.getAttribute(name);
    if (cur == null) return;
    let recs = attrOrig.get(el);
    const rec = recs && recs[name];
    if (rec && cur === rec.t) return;
    // textarea·code의 placeholder·title은 번역한다. 사용자 값이 든 입력 칸(raw)도 값만 그대로 두고 placeholder·aria-label은 화면 문구다.
    if (!HANGUL.test(cur) || (el.closest("[data-no-i18n]") && !FIELD.test(el.tagName))) return;
    const t = translate(cur);
    if (!recs) attrOrig.set(el, (recs = {}));
    recs[name] = { o: cur, t };
    if (t !== cur) el.setAttribute(name, t);
  }
  function walk(start, fn) {
    if (start.nodeType === 3) { fn(start); return; }
    if (start.nodeType !== 1 && start.nodeType !== 9 && start.nodeType !== 11) return;
    if (start.nodeType === 1) fn(start);
    if (start.nodeType === 1 && start.matches(SKIP)) return;
    const w = (start.ownerDocument || start).createTreeWalker(start, 5 /* ELEMENT | TEXT */, {
      // 건너뛸 요소는 자기 속성만 다루고 안쪽 글자는 그대로 둔다.
      acceptNode: (n) => (n.nodeType === 1 && n.matches(SKIP) ? (fn(n), 2 /* REJECT */) : 1)
    });
    for (let n = w.nextNode(); n; n = w.nextNode()) fn(n);
  }
  function apply(node) {
    if (node.nodeType === 3) doText(node);
    else for (const a of ATTRS) if (node.hasAttribute(a)) doAttr(node, a);
  }
  function restore(node) {
    if (node.nodeType === 3) {
      const rec = textOrig.get(node);
      if (rec && node.data === rec.t) node.data = rec.o;
      textOrig.delete(node);
      return;
    }
    const recs = attrOrig.get(node);
    if (!recs) return;
    for (const [a, rec] of Object.entries(recs)) if (node.getAttribute(a) === rec.t) node.setAttribute(a, rec.o);
    attrOrig.delete(node);
  }

  const observer = new MutationObserver((records) => {
    for (const r of records) {
      if (r.type === "childList") for (const n of r.addedNodes) walk(n, apply);
      else if (r.type === "characterData") doText(r.target);
      else if (r.type === "attributes") doAttr(r.target, r.attributeName);
    }
  });

  // Stable message IDs are used by the shell; legacy screens retain the DOM adapter.
  const messages = new Map();
  function registerMessages(entries) {
    for (const [id, original] of Object.entries(entries)) {
      if (messages.has(id) && messages.get(id) !== original) throw new Error("Duplicate message ID: " + id);
      messages.set(id, original);
    }
  }
  function bindMessage(node, id) {
    if (!messages.has(id)) throw new Error("Unknown message ID: " + id);
    node.setAttribute("data-i18n-id", id);
    node.textContent = lang !== "ko" ? translate(messages.get(id)) : messages.get(id);
    return node;
  }
  function updateMessages() {
    for (const node of document.querySelectorAll("[data-i18n-id]")) bindMessage(node, node.getAttribute("data-i18n-id"));
  }

  let titleOrig = null;
  async function setLang(next) {
    next = Object.hasOwn(DICTIONARIES, next) ? next : "ko";
    const sequence = switches.begin();
    let loaded = null;
    if (next !== "ko") {
      try { loaded = await dictionary(next); }
      catch (error) { if (sequence.live()) document.documentElement.lang = lang; console.warn(`Dictionary for ${next} unavailable`, error); return false; }
      if (!sequence.live()) return false;
    }
    if (next === lang) return true;
    const docs = root.ArkismPopout?.docs() || [];
    if (lang !== "ko") { // back to the Korean source first: a text keeps only its original, not every translation
      observer.disconnect();
      walk(document.documentElement, restore);
      if (titleOrig) { document.title = titleOrig; titleOrig = null; }
      for (const d of docs) popout(d, restore);
    }
    lang = next;
    document.documentElement.lang = lang;
    if (loaded) {
      translator = loaded;
      walk(document.documentElement, apply);
      if (HANGUL.test(document.title)) { titleOrig = document.title; document.title = translate(document.title); }
      observer.observe(document.documentElement, OBSERVE);
      for (const d of docs) popout(d, apply);
    } else for (const d of docs) d.documentElement.lang = lang;
    updateMessages();
    return true;
  }
  // A popout window (popup-drag.js) is its own document: translate it the same way and watch it while another language is on.
  // Its <title> is a text node in the walk. A closed window's document takes its registration with it.
  const OBSERVE = { subtree: true, childList: true, characterData: true, attributes: true, attributeFilter: ATTRS };
  function popout(d, fn) {
    d.documentElement.lang = lang;
    walk(d.documentElement, fn);
    if (fn === apply) observer.observe(d.documentElement, OBSERVE);
  }
  (root.ArkismPopoutSetup ||= {}).translate = (d) => { if (lang !== "ko") popout(d, apply); };

  // 대화 상자 문구
  for (const name of ["confirm", "alert", "prompt"]) {
    const native = root[name];
    if (typeof native !== "function") continue;
    root[name] = function (message, ...rest) {
      return native.call(root, lang !== "ko" && typeof message === "string" ? translate(message) : message, ...rest);
    };
  }

  // 입력 칸 아래에 브라우저가 띄우는 안내(setCustomValidity)는 DOM에 없어서 위의 관찰로는 번역되지 않는다.
  for (const name of ["HTMLInputElement", "HTMLTextAreaElement", "HTMLSelectElement"]) {
    const proto = root[name]?.prototype, native = proto?.setCustomValidity;
    if (typeof native === "function") proto.setCustomValidity = function (message) { native.call(this, lang !== "ko" ? translate(String(message)) : message); };
  }

  const wanted = () => (root.ArkismLook && root.ArkismLook.get().lang) || "ko";
  root.addEventListener("arkism-look", () => { void setLang(wanted()); });
  const initialLanguage = setLang(wanted());

  // 화면 코드가 직접 쓰는 것: translate(s)는 data-no-i18n 안에 넣을 화면 문구용, locale()은 날짜·시각 형식용.
  root.ArkismI18n = { ready: () => initialLanguage, registerMessages, bindMessage, translate: (s) => (lang !== "ko" ? translate(s) : s), lang: () => lang, locale: () => LOCALES[lang] || lang, setLang };
})(typeof window !== "undefined" ? window : globalThis);
