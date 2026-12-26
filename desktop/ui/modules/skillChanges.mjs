// 검토·승인 › 무엇이 바뀌었나요: SKILL.md and the files that come with it, line by line against the version it replaces.
// A changed line the automatic check names says so right there.
import { lineDiff } from "./skillLineDiff.mjs";
import { compareUTF8, manifest } from "./skillSelectionView.mjs";

const ROWS = 60; // of one text; the rest folds away

// The files of one version by path, or null when they are not the ones on its record.
export async function versionFiles(bundle, sha256) {
  try {
    if ((bundle?.sha256 || "") !== (sha256 || "")) return null;
    await manifest(bundle);
    return new Map((bundle?.files || []).map((f) => [f.path, f]));
  } catch { return null; }
}

// rows of [removed line, added line, where the added line stands]; blank lines are left out. partial: a line that moved
// or stands there once more is not among them.
export function changedLines(before, after) {
  const ended = (text) => text && !text.endsWith("\n") ? text + "\n" : text, bare = (line) => line.replace(/\n$/, "").replace(/\r$/, "␍");
  const diff = lineDiff(ended(before), ended(after)), rows = [];
  let gone = [], added = [];
  const pair = () => {
    for (let i = 0; i < Math.max(gone.length, added.length); i++) rows.push([gone[i] || "", ...(added[i] || ["", 0])]);
    gone = []; added = [];
  };
  if (diff) for (const { type, left, right } of diff.rows) {
    if (type === "same") pair();
    else if (type === "remove") gone.push(bare(diff.a[left - 1]));
    else added.push([bare(diff.b[right - 1]), right]);
  } else { // too long, or too many changes, to follow the order: the lines only one of them has
    const a = before.split("\n").map(bare), b = after.split("\n").map(bare), inA = new Set(a), inB = new Set(b);
    gone = a.filter((line) => !inB.has(line)); added = b.map((line, i) => [line, i + 1]).filter(([line]) => !inA.has(line));
  }
  pair();
  return { rows: rows.filter(([x, y]) => x.trim() || y.trim()), partial: !diff && Boolean(before && after) };
}

// before and after are { text, files }; before is null for a skill's first version. table: the step cards' grid.
export const skillChanges = ({ el, raw, findingText }) => ({ before, after, heads, findings, table }) => {
  // One text; what only one version has needs one column.
  function lines(path, a, b) {
    const cols = a == null ? [1] : b == null ? [0] : [0, 1], font = path === "SKILL.md" ? "code" : "code mono";
    const found = changedLines(a ?? "", b ?? "");
    const rows = found.rows.map(([gone, added, at]) => {
      const said = findings.filter((f) => at && f.line === at && f.file === path), now = el("span", said.length ? "risk" : "");
      now.append(raw(el("span", font, added)), ...said.map((f) => el("small", "", findingText(`${f.category} · ${f.pattern} · ${f.severity}`))));
      return { risk: said.length > 0, cells: [raw(el("span", `${font} quiet`, gone)), now] };
    });
    const gap = found.partial ? [el("p", "v4s-notice", "바뀐 곳이 많아서 한쪽에만 있는 줄만 보여 줘요. 아래에서 전체 글도 읽어 주세요.")] : [];
    const part = (list) => table(cols.map((i) => heads[i]), list.map(({ cells }) => [cols.map((i) => cells[i])]));
    const risk = rows.some((r) => r.risk), rest = rows.slice(ROWS);
    if (!rows.length) return { risk, nodes: gap.length ? gap : [el("p", "meta", (b ?? a).trim() ? "빈 줄이나 줄 순서만 바뀌었어요." : "빈 파일이에요.")] };
    if (!rest.length) return { risk, nodes: [...gap, part(rows)] };
    const more = el("details");
    more.append(el("summary", "", `나머지 ${rest.length}줄 보기`), part(rest));
    more.open = rest.some((r) => r.risk);
    return { risk, nodes: [...gap, part(rows.slice(0, ROWS)), more] };
  }
  const out = [], old = before ? before.files : new Map(), files = after.files, known = Boolean(old && files);
  const changed = known ? [...new Set([...old.keys(), ...files.keys()])].filter((path) => old.get(path)?.sha256 !== files.get(path)?.sha256).sort(compareUTF8) : [];
  if (before && before.text !== after.text) out.push(...lines("SKILL.md", before.text, after.text).nodes);
  else if (before) out.push(el("p", "meta", known && !changed.length ? "기존 버전과 바뀐 줄이 없어요." : "SKILL.md는 바뀌지 않았어요."));
  if (!known) out.push(el("p", "v4s-notice", "함께 오는 파일이 바뀌었는지 확인하지 못했어요."));
  if (changed.length) out.push(el("h4", "", before ? `함께 오는 파일 ${changed.length}개가 바뀌었어요.` : `함께 오는 파일 ${changed.length}개`));
  for (const path of changed) {
    const x = old.get(path), y = files.get(path), fold = el("details", "v4s-file"), name = el("summary"), whole = el("details");
    name.append(raw(el("code", "", path)));
    if (before) name.append(" · ", el("span", "", !x ? "새 파일" : !y ? "지워짐" : "바뀜"));
    const { risk, nodes } = (y || x).omitted ? { risk: false, nodes: [el("p", "meta", "Arkism이 내용을 볼 수 없는 파일이에요.")] } : lines(path, x?.content, y?.content);
    fold.append(name, ...nodes);
    if (typeof x?.content === "string" && typeof y?.content === "string") { whole.append(el("summary", "", "파일 전체 보기"), raw(el("p", "original-text", y.content))); fold.append(whole); }
    fold.open = risk || changed.length <= 3;
    out.push(fold);
  }
  return out;
};
