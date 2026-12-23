// Writing Markdown in a plain field (docs/talk-markdown.md, "Writing"):
// Talk's composer and the comment box (ui/comments). The field stays
// plain text, and the bar's buttons, the keyboard's shortcuts, Enter in a
// list and a paste of formatted text only put Markdown's marks into it.
// What is typed is what is sent and stored, so every app, bot and export
// reads the same text. Its own chunk; Talk fetches it when the bar is
// first shown or the field first takes the focus.
import { useState, type KeyboardEvent, type RefObject } from 'react'
import type { IconName } from '../../icons'
import { IconButton } from '../../ui'
import './format.css'

export type Kind = 'bold' | 'italic' | 'code' | 'list' | 'quote' | 'link'

// Edit is one change to the field: the range replaced, the text put
// there, and the selection after it.
export type Edit = { from: number; to: number; text: string; a: number; b: number }

// wrap puts a mark on both sides of the selection, or takes it off when
// it is already there (just outside the selection, or selected with it).
// Spaces at the selection's ends stay outside the marks: "**word **" is
// not bold. Nothing selected: the marks with the caret between them.
function wrap(v: string, a: number, b: number, mark: string): Edit {
  const n = mark.length
  const sel = v.slice(a, b)
  // "*" beside the selection may be half of bold's "**": then it is not
  // italic's own mark, and italic is added inside the bold.
  const half = mark === '*' && (/(^|[^*])\*\*$/.test(v.slice(0, a)) || /^\*\*([^*]|$)/.test(v.slice(b)))
  if (!half && v.slice(a - n, a) === mark && v.slice(b, b + n) === mark) return { from: a - n, to: b + n, text: sel, a: a - n, b: b - n }
  if (!half && sel.length > 2 * n && sel.startsWith(mark) && sel.endsWith(mark)) return { from: a, to: b, text: sel.slice(n, -n), a, b: b - 2 * n }
  const lead = /^\s*/.exec(sel)![0].length
  const core = sel.trim()
  if (!core) return { from: a, to: b, text: mark + mark, a: a + n, b: a + n }
  const at = a + lead + n
  return { from: a, to: b, text: sel.slice(0, lead) + mark + core + mark + sel.slice(lead + core.length), a: at, b: at + core.length }
}

// lines puts a mark before each of the selection's lines (a list's "- ",
// a quote's "> "), or takes it off when every line has it.
function lines(v: string, a: number, b: number, mark: string): Edit {
  const from = v.lastIndexOf('\n', a - 1) + 1
  const end = v.indexOf('\n', b)
  const to = end < 0 ? v.length : end
  const rows = v.slice(from, to).split('\n')
  const marked = rows.every((r) => r.startsWith(mark))
  const text = rows.map((r) => (marked ? r.slice(mark.length) : mark + r)).join('\n')
  const moved = marked ? -mark.length : mark.length
  // A caret stays where it was in its line; a selection covers the lines.
  return a === b ? { from, to, text, a: Math.max(from, a + moved), b: Math.max(from, a + moved) } : { from, to, text, a: from, b: from + text.length }
}

// format is what a button does to the field's text with [a, b) selected.
export function format(v: string, a: number, b: number, kind: Kind): Edit {
  const sel = v.slice(a, b)
  switch (kind) {
    case 'bold': return wrap(v, a, b, '**')
    case 'italic': return wrap(v, a, b, '*')
    case 'list': return lines(v, a, b, '- ')
    case 'quote': return lines(v, a, b, '> ')
    case 'code': {
      if (!sel.includes('\n')) return wrap(v, a, b, '`')
      // Several lines: a fenced block, its fences on lines of their own.
      const before = a > 0 && v[a - 1] !== '\n' ? '\n' : ''
      const after = b < v.length && v[b] !== '\n' ? '\n' : ''
      const at = a + before.length + 4
      return { from: a, to: b, text: `${before}\`\`\`\n${sel}\n\`\`\`${after}`, a: at, b: at + sel.length }
    }
    case 'link': {
      // An address selected becomes the link's address, words its words;
      // the caret goes to the part still to write.
      const address = /^(https?:\/\/|www\.|mailto:)\S+$/i.test(sel)
      const text = address ? `[](${sel})` : `[${sel}]()`
      const at = address || !sel ? a + 1 : a + sel.length + 3
      return { from: a, to: b, text, a: at, b: at }
    }
  }
}

// nextLine is what Enter does at a caret in a list or a quote: a new
// line with the same mark (a number one higher), or, on a line that holds
// nothing but its mark, the mark taken away, which ends the list. Null
// elsewhere and inside a fenced block of code: a plain new line.
export function nextLine(v: string, at: number): Edit | null {
  const from = v.slice(0, at).lastIndexOf('\n') + 1
  const line = v.slice(from, at)
  const m = /^(\s*(?:> ?)*)(?:([-*+] +)|(\d{1,9})([.)] +))?/.exec(line)!
  if (!m[0].trim() || (v.slice(0, from).match(/^ {0,3}```/gm)?.length ?? 0) % 2) return null
  if (m[0] === line && /^(\n|$)/.test(v.slice(at))) return { from, to: at, text: '', a: from, b: from }
  const text = '\n' + m[1] + (m[2] ?? (m[3] ? Number(m[3]) + 1 + m[4] : ''))
  return { from: at, to: at, text, a: at + text.length, b: at + text.length }
}

// put makes a change in the field as typing would: through the
// browser's own editing, so its undo takes it back, and with the input
// event the field's owner listens for. Where the browser has no such command,
// the text is set directly.
export function put(el: HTMLTextAreaElement, e: Edit) {
  el.focus()
  el.setSelectionRange(e.from, e.to)
  const done = e.text ? document.execCommand?.('insertText', false, e.text) : e.from === e.to || document.execCommand?.('delete')
  if (!done) {
    el.setRangeText(e.text, e.from, e.to, 'end')
    el.dispatchEvent(new Event('input', { bubbles: true }))
  }
  el.setSelectionRange(e.a, e.b)
}

// apply formats the field's selection.
export function apply(el: HTMLTextAreaElement, kind: Kind) {
  put(el, format(el.value, el.selectionStart, el.selectionEnd, kind))
}

// The shortcuts: Ctrl or Cmd with B (bold), I (italic) or E (code), and
// in a comment K (link; in a chat it opens the launcher, as elsewhere).
const KEYS: Record<string, Kind> = { b: 'bold', i: 'italic', e: 'code', k: 'link' }

// paste puts what was copied into the field: formatted text as Markdown
// (paste.ts, fetched then), anything else as its plain text.
async function paste(el: HTMLTextAreaElement, html: string, text: string) {
  const md = (await import('./paste').then((p) => p.fromHtml(html), () => null)) ?? text
  const a = el.selectionStart
  put(el, { from: a, to: el.selectionEnd, text: md, a: a + md.length, b: a + md.length })
}

// attach gives a field its shortcuts and its reading of pasted
// formatting, once (called when the field takes the focus). The field's
// own handlers stay as they are: Enter still sends a message, and files
// on the clipboard are still sent as files. links: Ctrl or Cmd+K too.
const attached = new WeakSet<HTMLTextAreaElement>()
export function attach(el: HTMLTextAreaElement, links = false) {
  if (attached.has(el)) return
  attached.add(el)
  el.addEventListener('keydown', (e) => {
    const kind = (e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey ? KEYS[e.key.toLowerCase()] : undefined
    if (!kind || (kind === 'link' && !links)) return
    e.preventDefault()
    e.stopPropagation()
    apply(el, kind)
  })
  el.addEventListener('paste', (e) => {
    const html = e.clipboardData?.getData('text/html')
    if (!html || e.clipboardData!.files.length) return
    e.preventDefault()
    void paste(el, html, e.clipboardData!.getData('text/plain'))
  })
}

const buttons: Array<{ kind: Kind; icon: IconName; label: string }> = [
  { kind: 'bold', icon: 'bold', label: 'Bold' },
  { kind: 'italic', icon: 'italic', label: 'Italic' },
  { kind: 'code', icon: 'embed', label: 'Code' },
  { kind: 'list', icon: 'list', label: 'List' },
  { kind: 'quote', icon: 'quote', label: 'Quote' },
  { kind: 'link', icon: 'link', label: 'Link' },
]

// FormatBar is the row of buttons beside the field. A press never takes
// the focus from the field (its default is stopped), so the selection
// and a phone's keyboard stay as they are. With the keyboard the bar is
// one stop, and the arrows go through it.
export function FormatBar({ field }: { field: RefObject<HTMLTextAreaElement | null> }) {
  const [at, setAt] = useState(0)
  const move = (e: KeyboardEvent<HTMLDivElement>) => {
    const to = ({ ArrowRight: at + 1, ArrowLeft: at - 1, Home: 0, End: -1 } as Record<string, number | undefined>)[e.key]
    if (to === undefined) return
    e.preventDefault()
    const n = (to + buttons.length) % buttons.length
    setAt(n)
    e.currentTarget.querySelectorAll('button')[n].focus()
  }
  return (
    <div className="format-bar" role="toolbar" aria-label="Formatting" onKeyDown={move}>
      {buttons.map((b, i) => (
        <IconButton key={b.kind} tabIndex={i === at ? 0 : -1} type="button" icon={b.icon} label={b.label} onMouseDown={(e) => e.preventDefault()} onClick={() => field.current && apply(field.current, b.kind)} />
      ))}
    </div>
  )
}
