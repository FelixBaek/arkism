// @ts-check
import { actionAnchors, opposedActions } from "./skillActionDirections.mjs";
// Compare visible names and descriptions. A name can strengthen a description
// match; it cannot by itself override two unrelated descriptions.
function features(skill) {
  const chars = Array.from((skill.description || "").normalize("NFC").toLowerCase().replace(/[^\p{L}\p{M}\p{N}]/gu, ""));
  const desc = new Map();
  if (chars.length === 1) desc.set(chars[0], 1);
  for (let i = 1; i < chars.length; i++) {
    const pair = chars[i - 1] + chars[i];
    desc.set(pair, (desc.get(pair) || 0) + 1);
  }
  const words = skill.name.normalize("NFC").toLowerCase().split(/[-_]/).filter(word => word.length > 1);
  const sketch = skill.comparison;
  let bits = null;
  if (/^[a-f0-9]{64}$/.test(sketch?.bits || "") && /^[a-f0-9]{64}$/.test(sketch?.space || "")) {
    bits = Uint8Array.from(sketch.bits.match(/../g), byte => parseInt(byte, 16));
  }
  return { actions: actionAnchors(skill.description || ""), bits, space: sketch?.space, desc, size: chars.length === 1 ? 1 : Math.max(0, chars.length - 1), name: new Set(words) };
}

function combinedScore(description, name) {
  if (description >= name || !description) return description;
  return 2 * description * name / (description + name);
}

function score(a, b) {
  let shared = 0;
  for (const word of a.name) if (b.name.has(word)) shared++;
  const union = a.name.size + b.name.size - shared, name = union ? shared / union : 0;
  if (!a.size || !b.size) return name;
  const size = a.size + b.size;
  const upper = 2 * Math.min(a.size, b.size) / size;
  if (combinedScore(upper, name) < 0.6) return 0;
  let intersection = 0;
  for (const [pair, count] of a.desc) intersection += Math.min(count, b.desc.get(pair) || 0);
  return combinedScore(2 * intersection / size, name);
}
function retain(top, pair) {
  if (top.length === 20) {
    const tail = top[19];
    if (tail.exactBody && !pair.exactBody || tail.exactBody === pair.exactBody && tail.score >= pair.score) return;
  }
  const rank = top.findIndex(item => pair.exactBody !== item.exactBody ? pair.exactBody : pair.score > item.score);
  top.splice(rank < 0 ? top.length : rank, 0, pair);
  if (top.length > 20) top.pop();
}
const bitCounts = Uint8Array.from({length: 256}, (_, byte) => {
  let count = 0;
  while (byte) { byte &= byte - 1; count++; }
  return count;
});
function agreement(left, right) {
  if (!left.bits || !right.bits || left.space !== right.space) return 0;
  let different = 0;
  for (let i=0; i<left.bits.length; i++) different += bitCounts[left.bits[i] ^ right.bits[i]];
  return 1 - different / 256;
}
function consider(nearest, index, value) {
  if (value > nearest.best) {
    nearest.second = nearest.best; nearest.best = value; nearest.index = index;
  } else if (value > nearest.second) {
    nearest.second = value;
  }
}
function* compare(skills, dismissed, top, bySkill) {
  const sets = [], neighbors = [];
  for (const skill of skills) {
    sets.push(features(skill)); neighbors.push({index:-1, best:0, second:0});
    if (sets.length % 64 === 0) yield;
  }
  const hidden = new Set(dismissed);
  let order = 0;
  function pairKey(a, b) {
    return a.id <= b.id ? a.id+"|"+b.id : b.id+"|"+a.id;
  }
  function add(i, j, score, exactBody, semantic) {
    const a=skills[i], b=skills[j];
    const key = pairKey(a,b);
    const pair = {a,b,key,score,exactBody,semantic,order:order++,nameOnly: !sets[i].size || !sets[j].size};
    retain(top,pair);
    retain(bySkill[i],pair);
    retain(bySkill[j],pair);
  }
  let checks = 0;
  for (let i=0; i<skills.length; i++) {
    for (let j=i+1; j<skills.length; j++) {
      if (++checks % 256 === 0) yield;
      const a=skills[i], b=skills[j];
      if (hidden.size && hidden.has(pairKey(a,b))) continue;
      if (a.content_hash===b.content_hash && hasFingerprint(a.content_hash)) {
        add(i,j,1,true,false); continue;
      }
      if (opposedActions(sets[i].actions,sets[j].actions)) continue;
      const lexical=score(sets[i],sets[j]);
      if (lexical>=0.6) add(i,j,lexical,false,false);
      const semantic=agreement(sets[i],sets[j]);
      if (semantic) { consider(neighbors[i],j,semantic); consider(neighbors[j],i,semantic); }
    }
  }
  // Bet on a distinct, reciprocal neighbor only. A dense group of similar
  // descriptions or ties is ambiguous; the first row must not win by order.
  for (let i=0; i<neighbors.length; i++) {
    const a=neighbors[i], j=a.index;
    if (j<=i || a.best<0.74 || a.best-a.second<0.025) continue;
    const b=neighbors[j];
    if (b.index!==i || b.best-b.second<0.025 || score(sets[i],sets[j])>=0.6) continue;
    add(i,j,a.best,false,true);
  }
}
export function createSkillSimilarity({ notify, pause = () => new Promise(resolve => setTimeout(resolve, 0)) }) {
  const runs = globalThis.ArkismKeep.latest(); // a newer catalog drops the comparison still yielding
  let key = "", items = [], busy = false, catalog = [], top = [], bySkill = [], lastSearch = null;
  async function finish(iterator, ticket) {
    let began = performance.now();
    while (!iterator.next().done) {
      if (!ticket.live()) return;
      if (performance.now() - began >= 6) { await pause(); began = performance.now(); }
    }
    if (ticket.live()) { busy = false; queueMicrotask(() => { if (ticket.live()) notify(); }); }
  }
  function read(records, dismissed, search = "") {
    const query = search.trim().normalize("NFC").toLowerCase();
    const live = records.filter(skill => skill.status !== "deprecated");
    const next = JSON.stringify([live.map(skill => [skill.id, skill.version_id, skill.name, skill.description, skill.content_hash, skill.skill_bundle_sha256, skill.comparison?.space, skill.comparison?.bits]), dismissed]);
    if (next !== key) {
      key = next; catalog = live; top = []; bySkill = live.map(() => []); items = []; lastSearch = null;
      const ticket = runs.begin(), iterator = compare(live, dismissed, top, bySkill);
      busy = live.length > 150;
      if (busy) void finish(iterator, ticket);
      else { while (!iterator.next().done) { /* small catalogs retain synchronous rendering */ } }
    }
    if (busy || query === lastSearch) return items;
    lastSearch = query;
    if (!query) { items = top; return items; }
    // Each qualifying pair has a matching endpoint. A pair below twentieth at
    // that endpoint cannot make the filtered top twenty. Keep at most 20 per skill.
    const selected = new Set();
    catalog.forEach((skill, i) => {
      if ([skill.id,skill.name,skill.description].some(value => value?.normalize("NFC").toLowerCase().includes(query))) {
        for (const pair of bySkill[i]) selected.add(pair);
      }
    });
    items = Array.from(selected).sort((a,b) => Number(b.exactBody)-Number(a.exactBody) || b.score-a.score || a.order-b.order).slice(0,20);
    return items;
  }
  return { read, get busy() { return busy; }, reset() { runs.cancel(); key = ""; items = []; catalog = []; top = []; bySkill = []; lastSearch = null; busy = false; } };
}

export function similarEvidence(pair) {
  if (pair.exactBody) return "SKILL.md 본문 일치";
  if (pair.semantic) return "의미 색인으로 찾은 비교 후보";
  const pct = Math.floor(pair.score * 100);
  if (pair.nameOnly) return `이름만 비교 · ${pct}%`;
  if (pct === 100 && fingerprintComparison(pair.a.content_hash, pair.b.content_hash) === "변경") {
    return "이름·설명 유사도 100% · 본문 다름";
  }
  return `이름·설명 유사도 ${pct}%`;
}

// An empty instruction file or manifest supplies no evidence of a match.
function hasFingerprint(hash) {
  return typeof hash === "string" &&
    hash !== "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" &&
    /^[0-9a-f]{64}$/.test(hash);
}

export function fingerprintComparison(a,b) {
  if (!hasFingerprint(a) || !hasFingerprint(b)) return "확인 불가";
  return a === b ? "같음" : "변경";
}

export function singleBundleSource(a, b) {
  const left = hasFingerprint(a.skill_bundle_sha256);
  const right = hasFingerprint(b.skill_bundle_sha256);
  if (left === right) return null;
  return left ? a : b;
}
