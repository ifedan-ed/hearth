// The part of an answer being written that can already be drawn as it
// will look once finished.
//
// Half of a Markdown construct is not that construct: a table header
// without its rule is a line of pipes, "**bold" without its closing
// stars is two asterisks, "[a link](" is brackets, an open code fence
// turns everything after it into code. Drawn as they arrive they flash
// as raw syntax and then snap into shape. So the unfinished end of the
// text is held back until it is finished, and appears already formatted:
//
//   - a code fence (``` or ~~~, any language) until its closing fence;
//   - a $$ or \[ formula until it closes;
//   - a table until its header, its rule and its first body row are
//     whole, then one whole row at a time;
//   - in the block being written: inline `code`, $maths$ and \(maths\),
//     emphasis (*, **, ***, _, __, ~~), links and pictures until their
//     ")" (and "[...]" until the next character shows it is not a link),
//     citation marks "[3]", footnote marks "[^1]", autolinks and tags;
//   - citation marks side by side ("[3] [1]") until the run is over;
//   - a last line that is only a block's marker ("-", "1.", "##", ">");
//   - a footnote mark until its definition is written (left out until then).
//
// Nothing before the unfinished end is ever held (footnote marks aside),
// so what is drawn only grows, and the full text replaces it when the answer is done. Plain
// words are never held: the first word of an answer shows at once.
//
// One pass over the text, a few allocations: it runs on every frame an
// answer grows (screens/copilot/Thread.tsx), so it must cost far less
// than the Markdown it feeds.

// A fence: up to three spaces, then three or more ` or ~.
const FENCE = /^ {0,3}(`{3,}|~{3,})/
// A table's rule row: | --- | :-: | ---: | (pipes at the ends optional).
const TABLE_RULE = /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/
// What a rule row may look like while still being written.
const RULE_SO_FAR = /^\s*\|?[\s:|-]*$/
// A line that is only the start of a block: a marker with nothing after.
const BARE_MARK = /^\s*(?:[-*+]|-{2,}|\*{2,}|_{2,}|\d{1,9}[.)]?|#{1,6}|>|=+|`{1,2}|~{1,2}|\$)\s*$/
// Citation marks at the end of what is drawn ("[3] [1, 4]"), and what
// may still continue them: spaces and a mark being written.
const CITE_RUN = /(?:\[\d{1,3}(?:[ \t]*,[ \t]*\d{1,3})*\][ \t]*)+$/
const RUN_MAY_GO_ON = /^[ \t]*(?:\[[\d, \t]*\]?)?$/
// A line that begins a block of its own: inline runs never cross it.
// The start of a tag or autolink, or as much of one as has come.
const TAG_START = /^<\/?[A-Za-z][A-Za-z0-9+.-]*(?:[\s>/:]|$)/
const BLOCK_START = /^\s*(?:[-*+]\s|\d{1,9}[.)]\s|#{1,6}\s|>|\|)/

/** readyMarkdown is the part of text that is ready to be drawn. */
export function readyMarkdown(text: string): string {
  // Trailing blank lines say nothing yet (and hid a table from the
  // backward scan in the version this replaces): drop them, remembering
  // that the last line before them is whole.
  let end = text.length
  while (end > 0 && (text[end - 1] === '\n' || text[end - 1] === ' ' || text[end - 1] === '\t' || text[end - 1] === '\r')) end--
  const whole = end < text.length && text.slice(end).includes('\n')
  // Lines by their start offsets, up to end.
  const starts = lineStarts(text, end)

  // 1. Code fences and block formulas: everything from an open one waits.
  //    safe is where the last closed one ended: inline runs are looked
  //    for only after it (code may hold any stars and brackets).
  const blocks = openBlocks(text, starts, end)
  let cut = blocks.cut
  let lines = cut < end ? starts.filter((s) => s < cut) : starts
  if (cut < end) cut = trimRight(text, cut)

  // 2. A table at the end: from its first body row, a whole row at a time.
  const table = tableCut(text, lines, cut, whole || cut < end)
  if (table < cut) {
    cut = trimRight(text, table)
    lines = lines.filter((s) => s < cut)
  }

  // 3. The block being written: its unfinished inline run.
  const from = Math.max(blocks.safe, lastBlockStart(text, lines, cut))
  cut = Math.min(cut, inlineCut(text, from, cut, lines))
  cut = trimRight(text, cut)

  // 3b. Citation marks side by side are drawn together, once the run is
  //     over: the chat numbers them in reading order and a run reads
  //     upwards (citeorder.ts), so "[3]" alone could show as [2] and
  //     then move behind the [1] that follows it.
  if (text[cut - 1] === ']' && RUN_MAY_GO_ON.test(text.slice(cut))) {
    const run = CITE_RUN.exec(text.slice(Math.max(from, cut - 200), cut))
    if (run) cut = trimRight(text, cut - run[0].length)
  }

  // 4. A last line that is only a marker would draw as an empty item, a
  //    heading underline or a rule.
  for (;;) {
    const ls = text.lastIndexOf('\n', cut - 1) + 1
    if (cut <= ls || !BARE_MARK.test(text.slice(ls, cut))) break
    cut = trimRight(text, ls)
  }
  return withoutLoneFootnotes(cut === text.length ? text : text.slice(0, cut), text)
}

// A footnote mark, or code where none is looked for (a closed fence, an
// inline code span: "[^a-z]" there is a pattern, not a mark).
const MARK_OR_CODE = /(```[\s\S]*?```|~~~[\s\S]*?~~~|`[^`\n]*`)|\[\^([^\]\s]{1,100})\](?!:)/g
const FOOTNOTE_DEF = /^ {0,3}\[\^([^\]\s]{1,100})\]:/gm

// withoutLoneFootnotes leaves out footnote marks whose definition has not
// been written yet (models put them at the end): the reader draws such a
// mark as its raw "[^name]", so it waits, and appears as its number when
// the definition comes. The only place the drawn text is not a beginning
// of the answer.
function withoutLoneFootnotes(out: string, text: string): string {
  if (!out.includes('[^')) return out
  const defined = new Set<string>()
  for (const m of text.matchAll(FOOTNOTE_DEF)) defined.add(m[1].toLowerCase())
  return out.replace(MARK_OR_CODE, (all, code: string | undefined, name: string | undefined) =>
    code !== undefined || defined.has(name!.toLowerCase()) ? all : '')
}

// lineStarts are the offsets where each line up to end begins.
function lineStarts(text: string, end: number): number[] {
  const out = [0]
  for (let i = text.indexOf('\n'); i >= 0 && i < end; i = text.indexOf('\n', i + 1)) out.push(i + 1)
  if (out.length > 1 && out[out.length - 1] >= end) out.pop()
  return out
}

// lineAt is the line beginning at starts[i], without its newline.
function lineAt(text: string, starts: number[], i: number, end: number): string {
  const e = i + 1 < starts.length ? starts[i + 1] - 1 : end
  return text.slice(starts[i], Math.max(starts[i], e))
}

function trimRight(text: string, cut: number): number {
  while (cut > 0 && /\s/.test(text[cut - 1])) cut--
  return cut
}

// openBlocks finds a code fence or block formula still open at the end
// (cut: where it begins, else end) and where the last closed one ends
// (safe).
function openBlocks(text: string, starts: number[], end: number): { cut: number; safe: number } {
  let fence: { ch: string; len: number; at: number } | null = null
  let math: { close: string; at: number } | null = null
  let safe = 0
  for (let i = 0; i < starts.length; i++) {
    const line = lineAt(text, starts, i, end)
    const lineEnd = starts[i] + line.length
    if (fence) {
      const m = FENCE.exec(line)
      // A closing fence: the same character, at least as long, nothing after.
      if (m && m[1][0] === fence.ch && m[1].length >= fence.len && line.slice(m[0].length).trim() === '') {
        fence = null
        safe = lineEnd
      }
      continue
    }
    if (math) {
      if (line.includes(math.close)) {
        math = null
        safe = lineEnd
      }
      continue
    }
    const m = FENCE.exec(line)
    if (m && !(m[1][0] === '`' && line.slice(m[0].length).includes('`'))) {
      fence = { ch: m[1][0], len: m[1].length, at: starts[i] }
      continue
    }
    // A formula block: $$ or \[ at the line's start, closed on the same
    // line or a later one. "$$" inside a paragraph pairs on its line.
    const t = line.trimStart()
    if (t.startsWith('$$') || t.startsWith('\\[')) {
      const close = t.startsWith('$$') ? '$$' : '\\]'
      if (!t.slice(2).includes(close)) math = { close, at: starts[i] }
      else safe = lineEnd
    }
  }
  const open = fence?.at ?? math?.at
  return { cut: open ?? end, safe }
}

// tableCut is where a table at the end of text[0, cut) must be cut so
// that only whole rows show, and none until the first body row is whole
// (cut itself when there is no table, or nothing to hold). lastWhole:
// the last line ends with a newline.
function tableCut(text: string, starts: number[], cut: number, lastWhole: boolean): number {
  // The run of lines with pipes at the end (a table is one, perhaps with
  // a paragraph line that has a pipe before it).
  let first = starts.length
  while (first > 0 && pipeRow(lineAt(text, starts, first - 1, cut))) first--
  const n = starts.length - first
  if (n === 0) return cut
  const at = (k: number) => lineAt(text, starts, first + k, cut)
  const done = (k: number) => first + k < starts.length - 1 || lastWhole
  // The rule row, whole: the line before it is the header.
  let rule = -1
  for (let k = 1; k < n && rule < 0; k++) if (TABLE_RULE.test(at(k)) && done(k)) rule = k
  if (rule < 0) {
    const last = at(n - 1)
    // The rule being written: hold it and its header.
    if (n >= 2 && RULE_SO_FAR.test(last)) return starts[first + n - 2]
    // A header being written (a pipe first; "a|b" in a sentence is text).
    return last.trimStart().startsWith('|') ? starts[first + n - 1] : cut
  }
  // Whole body rows; the one being written is held, and the whole table
  // until its first body row is whole.
  let keep = -1
  for (let k = rule + 1; k < n && done(k); k++) keep = k
  if (keep < 0) return starts[first + rule - 1]
  return first + keep + 1 < starts.length ? starts[first + keep + 1] : cut
}

function pipeRow(line: string): boolean {
  return line.includes('|') && line.trim() !== ''
}

// lastBlockStart is where the block being written begins: after the
// last blank line.
function lastBlockStart(text: string, starts: number[], cut: number): number {
  for (let i = starts.length - 1; i > 0; i--) {
    if (starts[i] >= cut) continue
    if (lineAt(text, starts, i - 1, cut).trim() === '') return starts[i]
  }
  return 0
}

type Open = { kind: string; at: number }

// inlineCut is where the unfinished inline run in text[from, to) begins
// (to when there is none). Runs never cross a line that starts a block
// (a list item, a heading, a quote, a table row) or the line after a
// heading or table row: emphasis left open there is plain text, not
// something still being written.
function inlineCut(text: string, from: number, to: number, starts: number[]): number {
  // The line starts inside [from, to), and which of them reset the runs.
  const resets = new Set<number>()
  let prevResets = false
  for (const s of starts) {
    if (s < from || s >= to) continue
    const e = text.indexOf('\n', s)
    const line = text.slice(s, e < 0 || e > to ? to : e)
    if (BLOCK_START.test(line) || prevResets) resets.add(s)
    prevResets = /^\s*(?:#{1,6}\s|\|)/.test(line)
  }
  let opens: Open[] = []
  // hold: an unfinished code span, formula, link or tag (-1: none).
  let hold = -1
  let lineStart = from
  let i = from
  while (i < to) {
    const c = text[i]
    if (c === '\n') {
      lineStart = i + 1
      if (resets.has(lineStart)) { opens = []; hold = -1 }
      i++
      continue
    }
    if (c === '\\') {
      // \( maths \) is a formula; any other backslash escapes one character.
      if (text[i + 1] === '(') {
        const close = text.indexOf('\\)', i + 2)
        if (close < 0 || close >= to) { if (hold < 0) hold = i; break }
        i = close + 2
        continue
      }
      i += 2
      continue
    }
    if (c === '`') {
      let n = 1
      while (text[i + n] === '`') n++
      const close = closingTicks(text, i + n, n, to)
      if (close < 0) { if (hold < 0) hold = i; break }
      i = close + n
      continue
    }
    if (c === '$') {
      const close = mathEnd(text, i, to)
      if (close === -1) { if (hold < 0) hold = i; break }
      i = close
      continue
    }
    if (c === '[' || (c === '!' && text[i + 1] === '[')) {
      const b = c === '!' ? i + 1 : i
      const close = linkEnd(text, b, to)
      if (close < 0) { if (hold < 0) hold = i; break }
      i = close
      continue
    }
    // A tag or an autolink ("<sup>", "<https://..."), not "a < b":
    // held while its line is the one being written and has no ">" yet.
    if (c === '<' && TAG_START.test(text.slice(i, i + 40))) {
      const close = text.indexOf('>', i + 1)
      const nl = text.indexOf('\n', i)
      if (close >= 0 && close < to && (nl < 0 || close < nl)) { i = close + 1; continue }
      if (nl < 0 || nl >= to) { if (hold < 0) hold = i; break }
      i++
      continue
    }
    if (c === '*' || c === '_' || c === '~') {
      let n = 1
      while (text[i + n] === c) n++
      emphasis(text, i, n, lineStart, to, opens)
      i += n
      continue
    }
    i++
  }
  const open = opens.length ? opens[0].at : to
  return Math.min(to, open, hold < 0 ? to : hold)
}

// emphasis reads one run of n * or _ or ~ at i: it closes the run open
// before it, opens one, or is plain (a list marker, "2 * 3", snake_case,
// a single ~ as in "~5 mg").
function emphasis(text: string, i: number, n: number, lineStart: number, to: number, opens: Open[]) {
  const c = text[i]
  const before = i > lineStart ? text[i - 1] : ' '
  const after = i + n < to ? text[i + n] : ''
  // Only ~~ strikes through; one ~ at the very end may become two.
  if (c === '~' && n !== 2) {
    if (n === 1 && after === '') opens.push({ kind: '~~', at: i })
    return
  }
  const space = (ch: string) => ch === '' || /\s/.test(ch)
  // "* item" at the line's start is a list item.
  if (c === '*' && n === 1 && text.slice(lineStart, i).trim() === '' && after === ' ') return
  // Between spaces: a times sign, a lone star.
  if (space(before) && after !== '' && space(after)) return
  // Inside a word, an underscore is a letter (snake_case, file_name).
  if (c === '_' && /[\p{L}\p{N}]/u.test(before) && (after === '' || /[\p{L}\p{N}]/u.test(after))) return
  const kind = c.repeat(Math.min(n, 3))
  const top = opens[opens.length - 1]
  if (top && top.kind[0] === c && !space(before)) {
    // Shorter than the run it would close, at the very end: it may still
    // grow into the closer ("**bold*" before its last "*").
    if (after === '' && n < top.kind.length) return
    // A closer: it closes the run open before it; a longer one ("***"
    // after "*" and "**") closes as many as it covers.
    let left = n
    while (left > 0 && opens.length && opens[opens.length - 1].kind[0] === c) {
      left -= opens.pop()!.kind.length
    }
    return
  }
  // At the very end, what follows has not arrived: it opens one.
  if (after === '' || !space(after)) opens.push({ kind, at: i })
}

// closingTicks is where a run of exactly n backticks after from begins
// (-1: none yet).
function closingTicks(text: string, from: number, n: number, to: number): number {
  for (let j = text.indexOf('`', from); j >= 0 && j < to; j = text.indexOf('`', j + 1)) {
    let m = 1
    while (text[j + m] === '`') m++
    if (m === n && j + m <= to) return j
    j += m - 1
  }
  return -1
}

// mathEnd is the end of a $...$ or $$...$$ formula at i, the next
// position when this dollar opens nothing (pandoc's rule, as the reader's:
// lex.ts), or -1 when it is open still. A dollar before a digit is money
// ("$5 and $10"), never held.
function mathEnd(text: string, i: number, to: number): number {
  const two = text[i + 1] === '$'
  const open = two ? 2 : 1
  const next = text[i + open]
  if (i + open >= to) return -1
  if (/\s/.test(next) || (!two && /\d/.test(next))) return i + open
  const nl = text.indexOf('\n', i)
  const stop = nl < 0 || nl > to ? to : nl
  for (let j = i + open; j < stop; j++) {
    if (text[j] === '\\') { j++; continue }
    if (text[j] !== '$') continue
    if (two) {
      if (text[j + 1] === '$') return j + 2
      if (j + 1 >= to) return -1
      continue
    }
    if (!/\s/.test(text[j - 1])) return j + 1
  }
  // Not closed on its line: open while that line is the one being written.
  return stop === to ? -1 : i + open
}

// linkEnd is where a [text](address), [text][ref], [text], citation
// mark [3] or footnote mark [^1] beginning at i ends, or -1 while it may
// still become something else.
function linkEnd(text: string, i: number, to: number): number {
  let depth = 0
  let j = i
  for (; j < to; j++) {
    const c = text[j]
    if (c === '\\') { j++; continue }
    if (c === '\n' && text[j + 1] === '\n') return i + 1
    if (c === '[') depth++
    else if (c === ']' && --depth === 0) break
  }
  if (j >= to) return -1
  // Right after "]": a "(" or "[" may be coming.
  if (j + 1 >= to) return -1
  const next = text[j + 1]
  if (next === '(') {
    let d = 0
    for (let k = j + 1; k < to; k++) {
      if (text[k] === '(') d++
      else if (text[k] === ')' && --d === 0) return k + 1
      else if (text[k] === '\n') return j + 1
    }
    return -1
  }
  if (next === '[') {
    const close = text.indexOf(']', j + 2)
    return close < 0 || close >= to ? -1 : close + 1
  }
  return j + 1
}
