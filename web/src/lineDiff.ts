export type DiffLine = { op: " " | "-" | "+"; text: string };
export type DiffRow = DiffLine | { skipped: number };

// A unified line diff, with long unchanged runs folded to a few lines of context.
export function lineDiff(before: string, after: string, context = 3): DiffRow[] {
  const a = before.split("\n");
  const b = after.split("\n");
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) start++;
  let endA = a.length;
  let endB = b.length;
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) {
    endA--;
    endB--;
  }
  const x = a.slice(start, endA);
  const y = b.slice(start, endB);
  const lcs = Array.from({ length: x.length + 1 }, () => new Uint32Array(y.length + 1));
  for (let i = x.length - 1; i >= 0; i--) {
    for (let j = y.length - 1; j >= 0; j--) {
      lcs[i][j] = x[i] === y[j] ? lcs[i + 1][j + 1] + 1 : Math.max(lcs[i + 1][j], lcs[i][j + 1]);
    }
  }
  const lines: DiffLine[] = a.slice(0, start).map((text) => ({ op: " ", text }));
  let i = 0;
  let j = 0;
  while (i < x.length || j < y.length) {
    if (i < x.length && j < y.length && x[i] === y[j]) {
      lines.push({ op: " ", text: x[i++] });
      j++;
    } else if (i < x.length && (j === y.length || lcs[i + 1][j] >= lcs[i][j + 1])) {
      lines.push({ op: "-", text: x[i++] });
    } else {
      lines.push({ op: "+", text: y[j++] });
    }
  }
  for (const text of a.slice(endA)) lines.push({ op: " ", text });

  const rows: DiffRow[] = [];
  for (let k = 0; k < lines.length; ) {
    if (lines[k].op !== " ") {
      rows.push(lines[k++]);
      continue;
    }
    let end = k;
    while (end < lines.length && lines[end].op === " ") end++;
    const head = k === 0 ? 0 : context;
    const tail = end === lines.length ? 0 : context;
    if (end - k > head + tail + 1) {
      rows.push(...lines.slice(k, k + head), { skipped: end - k - head - tail }, ...lines.slice(end - tail, end));
    } else {
      rows.push(...lines.slice(k, end));
    }
    k = end;
  }
  return rows;
}
