// Myers' line edit script. Bound both frontier depth and comparisons so even
// unrelated texts or thousands of repeated lines cannot stall a detail view.
const MAX_LINES = 8192, MAX_EDITS = 160, MAX_WORK = 250000;
function previous(front, k, depth) {
  return k === -depth || (k !== depth && front.get(k - 1) < front.get(k + 1)) ? k + 1 : k - 1;
}
function recover(trace, a, b) {
  const result = [];
  let x = a.length, y = b.length;
  for (let d = trace.length - 1; d >= 0; d--) {
    const front = trace[d], k = previous(front, x-y, d);
    const px = front.get(k), py = d ? px-k : 0;
    while (x > px && y > py) result.push({type:"same", left:x--, right:y--});
    if (d === 0) break;
    if (x === px) result.push({type:"add", right:y--});
    else result.push({type:"remove", left:x--});
  }
  return result.reverse();
}
// Keep physical line endings without treating a terminal LF as another line.
function splitLines(text) {
  const lines = [];
  let start = 0;
  while (start < text.length && lines.length <= MAX_LINES) {
    const end = text.indexOf("\n",start);
    const next = end === -1 ? text.length : end + 1;
    lines.push(text.slice(start,next));
    start = next;
  }
  return lines;
}
export function lineDiff(before, after) {
  if (before.length > 131072 || after.length > 131072) return null;
  const a = splitLines(before), b = splitLines(after);
  if (Math.max(a.length,b.length) > MAX_LINES || Math.abs(a.length-b.length) > MAX_EDITS) return null;
  let head=0, tail=0;
  const shared=Math.min(a.length,b.length);
  while(head<shared && a[head]===b[head]) head++;
  while(head+tail<shared && a[a.length-1-tail]===b[b.length-1-tail]) tail++;
  const left=a.slice(head,a.length-tail), right=b.slice(head,b.length-tail);
  const edits=boundedEdits(left,right);
  if (!edits) return null;
  const rows=Array.from({length:head},(_,i)=>({type:"same",left:i+1,right:i+1}));
  for (const row of edits) {
    if(row.left) row.left+=head;
    if(row.right) row.right+=head;
    rows.push(row);
  }
  for(let i=tail;i>0;i--) rows.push({type:"same",left:a.length-i+1,right:b.length-i+1});
  return {a,b,rows};
}
function boundedEdits(a,b) {
  const trace = [];
  let front = new Map([[1,0]]), work = 0;
  for (let d = 0; d <= MAX_EDITS; d++) {
    trace.push(front);
    const next = new Map();
    for (let k = -d; k <= d; k += 2) {
      const prev = previous(front,k,d);
      let x = front.get(prev) + (prev === k-1 ? 1 : 0), y = x-k;
      if (++work > MAX_WORK) return null;
      while (x < a.length && y < b.length && a[x] === b[y]) {
        if (++work > MAX_WORK) return null;
        x++; y++;
      }
      next.set(k,x);
      if (x >= a.length && y >= b.length) return recover(trace,a,b);
    }
    front = next;
  }
  return null;
}

export function renderLineDiff({el,raw}, pair) {
  const [a,b] = pair, panel = el("section","skill-line-diff");
  panel.append(el("h4","","줄별 변경"));
  const legend = el("p","meta");
  legend.append(el("span","","삭제")," (−) ",raw(el("code","",a.id+" @"+a.version)), " · ",
    el("span","","추가")," (+) ",raw(el("code","",b.id+" @"+b.version)));
  panel.append(legend);
  const diff = lineDiff(a.body,b.body);
  if (!diff) {
    panel.append(el("p","meta","문서가 길거나 변경이 많아 줄별 비교를 생략했어요. 아래에서 두 원문을 확인하세요."));
    return panel;
  }
  const lineText = s => s.replace(/\n$/, "").replace(/\r$/, "␍") || "↵";
  function line(row) {
    const {left,right,type} = row, node = el("div","skill-diff-line skill-diff-"+type);
    const content = left ? diff.a[left-1] : diff.b[right-1];
    const sign = {same:" ",remove:"−",add:"+"}[type];
    node.append(raw(el("code","skill-diff-numbers",(left ?? "·")+" / "+(right ?? "·")+" "+sign)),
      raw(el("code","",lineText(content))));
    if(type !== "same" && !content.endsWith("\n")) node.append(el("small","meta","마지막 줄바꿈 없음"));
    return node;
  }
  function unchanged(start,end) {
    if (end-start <= 4) {
      for (let i=start; i<end; i++) panel.append(line(diff.rows[i]));
      return;
    }
    panel.append(line(diff.rows[start]));
    const fold=el("details","skill-diff-fold"), summary=el("summary","");
    summary.append(el("span","","같은 줄")," · "+(end-start-2));
    fold.append(summary);
    // A single text node for a folded range keeps DOM size bounded.
    const text=raw(el("pre","skill-instructions",diff.a.slice(diff.rows[start+1].left-1,diff.rows[end-2].left).join("")));
    text.tabIndex=0;
    fold.append(text);
    panel.append(fold,line(diff.rows[end-1]));
  }
  for (let i=0;i<diff.rows.length;) {
    if (diff.rows[i].type!=="same") {panel.append(line(diff.rows[i++]));continue;}
    const start=i++;
    while(i<diff.rows.length && diff.rows[i].type==="same") i++;
    unchanged(start,i);
  }
  return panel;
}
