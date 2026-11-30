// Typst highlighting for the editor: a small stream tokenizer
// (CodeMirror's StreamLanguage) rather than a full grammar. It knows the
// three modes a reader tells apart at a glance: markup (headings,
// emphasis, lists, labels, references, raw text), code after "#" or
// inside {} (keywords, strings, numbers, function names) and math
// between dollars, plus comments everywhere. That is what highlighting
// is for here; errors come from the compiler itself, at their place.
// A parser bundle (a Lezer grammar or the compiler's own WebAssembly
// tokens) would cost a chunk for little a writer notices.
import { StreamLanguage, type StringStream } from '@codemirror/language'

type State = {
  // What the next characters are: markup, code (after #, one
  // expression), block code ({...} or a code line) or math.
  mode: 'markup' | 'code' | 'math'
  // Nesting of brackets in code: [...] returns to markup, {...} stays code.
  stack: ('code' | 'markup' | 'math')[]
  // Inside a block comment, a raw block, or a string.
  comment: number
  raw: string
  lineStart: boolean
  // An expression after "#" in markup (#name, #f(x)[...], #a.b): it ends
  // with the first character that cannot continue it, at the bracket
  // depth it began at (expr is that depth; -1 none).
  expr: number
  // A statement after "#" (#let, #set, #show, #import, #if...): it runs
  // to the end of its line at the depth it began at (-1 none).
  line: number
}

const statements = new Set(['let', 'set', 'show', 'import', 'include', 'if', 'for', 'while', 'context', 'return'])

const keywords = new Set(['let', 'set', 'show', 'if', 'else', 'for', 'in', 'while', 'break', 'continue', 'return',
  'import', 'include', 'as', 'not', 'and', 'or', 'none', 'auto', 'true', 'false', 'context'])

function comment(s: StringStream, st: State): string | null {
  if (st.comment > 0) {
    while (!s.eol()) {
      if (s.match('/*')) st.comment++
      else if (s.match('*/')) { st.comment--; if (st.comment === 0) break }
      else s.next()
    }
    return 'comment'
  }
  if (s.match('//')) {
    s.skipToEnd()
    return 'comment'
  }
  if (s.match('/*')) {
    st.comment = 1
    return comment(s, st)
  }
  return null
}

function code(s: StringStream, st: State): string | null {
  // An expression after "#" ends where it cannot continue: back to markup.
  if (st.expr === st.stack.length && !/[\w.([{-]/.test(s.peek() ?? '')) {
    st.expr = -1
    st.mode = 'markup'
    return markup(s, st)
  }
  if (s.match(/^"(?:[^"\\]|\\.)*"?/)) return 'string'
  if (s.match(/^\d+(\.\d+)?(pt|mm|cm|in|em|fr|%|deg|rad)?/)) return 'number'
  const id = s.match(/^[A-Za-z_][\w-]*/) as RegExpMatchArray | null
  if (id) {
    if (st.expr === st.stack.length && statements.has(id[0])) {
      st.line = st.expr
      st.expr = -1
    }
    if (keywords.has(id[0])) return 'keyword'
    return s.peek() === '(' || s.peek() === '[' ? 'function' : 'variableName'
  }
  const ch = s.next()
  if (ch === '[') { st.stack.push('code'); st.mode = 'markup'; return 'bracket' }
  if (ch === '{') { st.stack.push('code'); return 'brace' }
  if (ch === '(') { st.stack.push('code'); return 'paren' }
  if (ch === '}' || ch === ')' || ch === ']') { st.mode = st.stack.pop() ?? 'markup'; return ch === '}' ? 'brace' : ch === ')' ? 'paren' : 'bracket' }
  if (ch === '$') { st.stack.push('code'); st.mode = 'math'; return 'keyword' }
  if (ch === ' ' && st.stack.length === 0) st.mode = 'markup'
  return 'operator'
}

function markup(s: StringStream, st: State): string | null {
  if (st.lineStart && s.match(/^=+ /)) { s.skipToEnd(); return 'heading' }
  if (st.lineStart && s.match(/^(-|\+|\d+\.|\/) /)) return 'list'
  if (s.match('```')) {
    st.raw = '```'
    return 'monospace'
  }
  if (s.match(/^`[^`]*`?/)) return 'monospace'
  if (s.match(/^\\./)) return 'escape'
  if (s.match(/^<[\w:.-]+>/)) return 'labelName'
  if (s.match(/^@[\w:.-]+/)) return 'link'
  if (s.match(/^https?:\/\/\S+/)) return 'link'
  if (s.match(/^\*[^*\n]*\*?/)) return 'strong'
  if (s.match(/^_[^_\n]*_?/)) return 'emphasis'
  const ch = s.peek()
  if (ch === '#') {
    s.next()
    st.mode = 'code'
    st.expr = st.stack.length
    return 'keyword'
  }
  if (ch === '$') { s.next(); st.stack.push('markup'); st.mode = 'math'; return 'keyword' }
  if (ch === ']' && st.stack.length) {
    s.next()
    st.mode = st.stack.pop() ?? 'markup'
    // Back in the expression the bracket belonged to (#f[...]): it may
    // go on (#f[...][...]) or end here.
    return 'bracket'
  }
  s.next()
  // Plain text runs to the next character that may start something.
  s.eatWhile(/[^#$*_`\\<@\]\/]/)
  return null
}

function math(s: StringStream, st: State): string | null {
  if (s.match(/^"(?:[^"\\]|\\.)*"?/)) return 'string'
  if (s.match(/^\d+(\.\d+)?/)) return 'number'
  if (s.match(/^[A-Za-z][\w.]*/)) return 'variableName'
  const ch = s.next()
  if (ch === '$') { st.mode = st.stack.pop() ?? 'markup'; return 'keyword' }
  if (ch === '#') { st.stack.push('math'); st.mode = 'code'; return 'keyword' }
  return 'operator'
}

export const typst = StreamLanguage.define<State>({
  name: 'typst',
  startState: () => ({ mode: 'markup', stack: [], comment: 0, raw: '', lineStart: true, expr: -1, line: -1 }),
  copyState: (st) => ({ ...st, stack: [...st.stack] }),
  token(s, st) {
    // A "#expr" in markup ends with its line.
    if (s.sol() && st.mode === 'code' && (st.expr === st.stack.length || st.line === st.stack.length)) { st.mode = 'markup'; st.expr = -1; st.line = -1 }
    st.lineStart = s.sol() || (st.lineStart && /^\s*$/.test(s.string.slice(0, s.pos)))
    if (st.raw) {
      if (s.skipTo(st.raw)) { s.match(st.raw); st.raw = '' } else s.skipToEnd()
      return 'monospace'
    }
    if (s.eatSpace()) {
      // A space ends a "#expr" in markup.
      if (st.mode === 'code' && st.expr === st.stack.length) { st.mode = 'markup'; st.expr = -1 }
      return null
    }
    const c = comment(s, st)
    if (c) return c
    const out = st.mode === 'markup' ? markup(s, st) : st.mode === 'math' ? math(s, st) : code(s, st)
    st.lineStart = false
    return out
  },
  blankLine(st) {
    // An expression after "#" ends with its line.
    if (st.mode === 'code' && (st.expr === st.stack.length || st.line === st.stack.length)) { st.mode = 'markup'; st.expr = -1; st.line = -1 }
  },
  languageData: { commentTokens: { line: '//', block: { open: '/*', close: '*/' } } },
})
