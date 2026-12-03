// Quotation explicitly requests a literal. Bare hyphenated prose needs no
// special treatment; recognize only code-shaped tokens with a numeric segment.
const codeToken = /[A-Za-z][A-Za-z0-9]*(?:[-_][A-Za-z0-9]+)+/g;
const quotes = /"([^"\r\n]+)"|“([^”\r\n]+)”|‘([^’\r\n]+)’|「([^」\r\n]+)」|`([^`\r\n]+)`|(?<![\p{L}\p{N}])'([^'\r\n]+)'(?![A-Za-z0-9])/gu;
const idCharacter = /[A-Za-z0-9_-]/;
function isCode(text) {
  if (!/^[A-Za-z][A-Za-z0-9_-]*$/.test(text)) return false;
  const segments = text.split(/[-_]/);
  return segments.length>1 && segments.some(s=>/^\d+$/.test(s)) &&
    segments.some(s=>/^[A-Z]{2,}$/.test(s) || /[a-z][A-Z]/.test(s));
}
export function purposeLiterals(query) {
  const named = new Map();
  const outside = query.replace(quotes,(all,...args)=>{
    const phrase = args.slice(0,6).find(value=>value!==undefined);
    if (phrase.trim()) named.set(phrase,isCode(phrase));
    // Keep quoted tokens out of the bare-ID pass without joining surrounding words.
    return " ";
  });
  for (const match of outside.matchAll(codeToken)) {
    const value=match[0];
    if (!idCharacter.test(outside[match.index-1] || "") && isCode(value)) named.set(value,true);
  }
  return [...named].map(([text,identifier])=>({text,identifier}));
}

export function literalLine(body,{text,identifier}) {
  if (!text) return 0;
  for (let start=0;start<body.length;) {
    const at=body.indexOf(text,start);
    if (at<0) break;
    if (!identifier || (!idCharacter.test(body[at-1] || "") && !idCharacter.test(body[at+text.length] || ""))) {
      return body.slice(0,at).split(/\r\n|\n|\r/).length;
    }
    start=at+text.length;
  }
  return 0;
}
export function showLiteralChecks({el,raw},version,terms) {
  const list=el("ul","skill-literal-checks");
  for (const term of terms) {
    const number=literalLine(version.body,term);
    const row=el("li");
    row.append(raw(el("code","",term.text))," · ",el("span","",number?"승인 SKILL.md에서 찾음":"승인 SKILL.md에 없음"));
    if (number) row.append(" · ",raw(el("code","","L"+number)));
    list.append(row);
  }
  return list;
}
