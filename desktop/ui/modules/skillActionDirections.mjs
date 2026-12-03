// A lexical or embedding match can be high even when an instruction is reversed.
// Compare the clause containing a changed operator; ignore unrelated negations.
const opposites = [
  [/\b(?:include|including)\b/gi, /\b(?:exclude|excluding)\b/gi],
  [/\benabl(?:e|ed)\b/gi, /\bdisabl(?:e|ed)\b/gi],
  [/\b(?:accept|allow)\b/gi, /\b(?:reject|deny)\b/gi],
  [/\b(?:ascending|fastest to slowest|lowest to highest|smallest to largest|oldest to newest)\b/gi, /\b(?:descending|slowest to fastest|highest to lowest|largest to smallest|newest to oldest)\b/gi],
  [/공개(?:한다|하다)?/g, /비공개(?:한다|하다)?|(?:숨기|가리)[다기]|(?:숨긴|가린)다|익명화(?:한다|하다)?/g],
  [/허용|승인/g, /거부|차단|반려/g],
  [/포함/g, /제외/g],
  [/오름차순/g, /내림차순/g],
];
const englishNegation = /\b(?:do(?:es)? not|don't|doesn't|never|must not|cannot)\s+(?!only\b)/gi;
const koreanNot = /(?<=[가-힣])지\s*않(?:는다|습니다|아요|아야|도록|고|음|기)/gu;
const koreanProhibition = /(?<=[가-힣])지\s*말(?:아야|도록|고|라|기)/gu;
const koreanShortNegation = /(?:^|\s)안\s+(?=[가-힣])/gu;

// Normalize the final verb alone. A final ㄴ before 다 can be attached to
// the preceding vowel in the present tense (e.g. 보낸다).
function canonicalClause(text) {
  const trimmed = text.trim();
  const ending = /는?다$/u.exec(trimmed);
  if (!ending) return trimmed;
  const stem = trimmed.slice(0, ending.index);
  const last = stem.charCodeAt(stem.length - 1);
  if (!(last >= 0xAC00 && last <= 0xD7A3)) return trimmed;
  return (last - 0xAC00) % 28 === 4 ? stem.slice(0, -1) + String.fromCharCode(last - 4) : stem;
}
const declarative = String.fromCodePoint(0xB2E4); // 다, the dictionary ending of a Korean verb.
const key = value => value.toLowerCase().replace(/[^\p{L}\p{N}]+/gu,"");
export function actionAnchors(value) {
  const found = new Map();
  function add(family, clause, sign) {
    const anchor = key(clause);
    if (anchor.length >= 5) found.set(family+":"+anchor, sign);
  }
  for (const clause of value.normalize("NFC").toLowerCase().split(/[.;!?\n]+/u)) {
    if (!clause.trim()) continue;
    // An English command or a regular Korean declarative verb with a negated suffix.
    const bare = clause.replace(englishNegation, " ")
      .replace(koreanNot, declarative).replace(koreanProhibition, declarative).replace(koreanShortNegation, " ");
    add("negation", canonicalClause(bare), bare===clause ? 1 : -1);
    for (const [family, [yes,no]] of opposites.entries()) {
      // Replace negative spelling first (비공개 contains 공개).
      const negative = clause.replace(no," @ ");
      const positive = negative.replace(yes," @ ");
      if ((negative!==clause) !== (positive!==negative)) add(family,positive,negative!==clause ? -1 : 1);
    }
  }
  return found;
}
export function opposedActions(a,b) {
  for (const [clause,sign] of a) if (b.has(clause) && b.get(clause)!==sign) return true;
  return false;
}
