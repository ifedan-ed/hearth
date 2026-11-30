// Line differences between two texts, for comparing a version of a file
// with the current one. Myers' O(ND) algorithm ("An O(ND) Difference
// Algorithm and Its Variations", 1986): fast when the two are alike,
// which versions of one file nearly always are. The common head and tail
// are cut off first, so a change in a long file costs little.

export type DiffLine = { kind: 'same' | 'added' | 'removed'; text: string; a?: number; b?: number }

// A hunk is a run of changed lines with a few unchanged ones around it;
// the unchanged lines between hunks are counted, not shown.
export type Hunk = { skipped: number; lines: DiffLine[] }

// MAX_EDITS bounds the work: two texts further apart than this are not
// compared line by line (the answer would be a wall of red and green,
// and the memory for walking back grows with the square of the edits:
// 2,000 is about 16 MB at most).
export const MAX_EDITS = 2000

export function splitLines(text: string): string[] {
  const lines = text.split(/\r\n|\r|\n/)
  // A final newline does not make an empty last line.
  if (lines.length > 1 && lines[lines.length - 1] === '') lines.pop()
  return lines
}

// diffLines is the line-by-line difference from a to b, or null when
// they are more than MAX_EDITS lines apart. Line numbers (a, b) count
// from 1.
export function diffLines(a: string[], b: string[]): DiffLine[] | null {
  let head = 0
  while (head < a.length && head < b.length && a[head] === b[head]) head++
  let tail = 0
  while (tail < a.length - head && tail < b.length - head && a[a.length - 1 - tail] === b[b.length - 1 - tail]) tail++
  const mid = middle(a.slice(head, a.length - tail), b.slice(head, b.length - tail), head)
  if (!mid) return null
  const out: DiffLine[] = []
  for (let i = 0; i < head; i++) out.push({ kind: 'same', text: a[i], a: i + 1, b: i + 1 })
  out.push(...mid)
  for (let i = tail; i > 0; i--) {
    const ai = a.length - i, bi = b.length - i
    out.push({ kind: 'same', text: a[ai], a: ai + 1, b: bi + 1 })
  }
  return out
}

// middle runs Myers' greedy forward search over what is left once the
// common ends are cut, keeping each round's furthest points to walk the
// path back. offset is the number of lines cut from the head, for the
// line numbers.
function middle(a: string[], b: string[], offset: number): DiffLine[] | null {
  const n = a.length, m = b.length
  const max = n + m
  if (max === 0) return []
  const v = new Int32Array(2 * max + 1)
  const trace: Int32Array[] = []
  let found = -1
  for (let d = 0; d <= Math.min(max, MAX_EDITS); d++) {
    // Only the diagonals this round can read (-d..d) are kept.
    trace.push(v.slice(max - d, max + d + 1))
    for (let k = -d; k <= d; k += 2) {
      let x = k === -d || (k !== d && v[max + k - 1] < v[max + k + 1]) ? v[max + k + 1] : v[max + k - 1] + 1
      let y = x - k
      while (x < n && y < m && a[x] === b[y]) { x++; y++ }
      v[max + k] = x
      if (x >= n && y >= m) { found = d; break }
    }
    if (found >= 0) break
  }
  if (found < 0) return null
  // Walk back from the end: each round's move was a step down (added)
  // or right (removed) followed by a diagonal of equal lines.
  const out: DiffLine[] = []
  let x = n, y = m
  for (let d = found; d > 0; d--) {
    // trace[d] holds diagonal k at k + d.
    const vd = trace[d]
    const k = x - y
    const prevK = k === -d || (k !== d && vd[d + k - 1] < vd[d + k + 1]) ? k + 1 : k - 1
    const px = vd[d + prevK], py = px - prevK
    while (x > px && y > py) { x--; y--; out.push({ kind: 'same', text: a[x], a: offset + x + 1, b: offset + y + 1 }) }
    if (x === px) { y--; out.push({ kind: 'added', text: b[y], b: offset + y + 1 }) }
    else { x--; out.push({ kind: 'removed', text: a[x], a: offset + x + 1 }) }
  }
  while (x > 0 && y > 0) { x--; y--; out.push({ kind: 'same', text: a[x], a: offset + x + 1, b: offset + y + 1 }) }
  return out.reverse()
}

// hunks groups a diff for showing: each change with up to context
// unchanged lines either side, and the count of those left out before it.
// The count of unchanged lines after the last hunk is the final entry's
// skipped, with no lines.
export function hunks(lines: DiffLine[], context = 3): Hunk[] {
  const keep = new Uint8Array(lines.length)
  lines.forEach((l, i) => {
    if (l.kind === 'same') return
    for (let j = Math.max(0, i - context); j <= Math.min(lines.length - 1, i + context); j++) keep[j] = 1
  })
  const out: Hunk[] = []
  let skipped = 0
  let cur: Hunk | null = null
  lines.forEach((l, i) => {
    if (!keep[i]) {
      skipped++
      cur = null
      return
    }
    if (!cur) {
      cur = { skipped, lines: [] }
      out.push(cur)
      skipped = 0
    }
    cur.lines.push(l)
  })
  if (skipped) out.push({ skipped, lines: [] })
  return out
}
