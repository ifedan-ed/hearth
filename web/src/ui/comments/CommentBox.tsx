// The box a comment is written in, the same under Spaces' pages, on a
// card and on a file: a plain field for Markdown (docs/spaces.md,
// "Comments"), with @mentions where the caller can find people. At rest
// it is the field alone; while one writes, a row under it holds the
// formatting buttons, dictation (writing.tsx) and the button that posts.
//
// Keys: Ctrl or Cmd with B, I, E and K format, with Enter post; Enter
// goes on with a list or a quote; in the list of people the arrows move,
// Enter or Tab picks and Escape closes.
import { useEffect, useId, useLayoutEffect, useRef, useState, type FormEvent, type KeyboardEvent } from 'react'
import { mentionAt, MentionList, namedIn, optionId, type MentionPerson } from '../mentions'
import { Button, ErrorText, useAction } from '../ui'
import './comments.css'

// The writing part once its chunk is in (writing.tsx); until then, or
// when it cannot be fetched, the box is a plain field that posts.
let writer: typeof import('./writing') | null = null
const loadWriter = () => import('./writing').then((m) => (writer = m))

type Props = {
  /** What the field is called; its placeholder too unless one is given. */
  label: string
  placeholder?: string
  /** The button that sends it. */
  action?: string
  /** An existing comment's text and the people it mentions, to edit. */
  text?: string
  mentioned?: MentionPerson[]
  autoFocus?: boolean
  /** The people a name typed after @ may mean; without it there are no
   * mentions here. */
  find?: (q: string) => Promise<MentionPerson[]> | MentionPerson[]
  /** Sends the text with the ids of the people it mentions; what it
   * throws is shown under the field, and the text stays. */
  onSend: (text: string, mentions: number[]) => Promise<unknown>
  onCancel?: () => void
}

export function CommentBox({ label, placeholder = label, action = 'Post', text = '', mentioned = [], autoFocus, find, onSend, onCancel }: Props) {
  const [body, setBody] = useState(text)
  const [writing, setWriting] = useState(false)
  const [mention, setMention] = useState<{ start: number; q: string } | null>(null)
  const [found, setFound] = useState<MentionPerson[]>([])
  // The name found answers: while a longer one waits for its people, a key
  // picks no one from the list still shown.
  const [answered, setAnswered] = useState<string>()
  const [at, setAt] = useState(0)
  // picked: the people chosen from the list, by their user name; only
  // those still named in the text are sent.
  const picked = useRef(new Map(mentioned.map((p) => [nameOf(p).toLowerCase(), p.id])))
  const box = useRef<HTMLTextAreaElement>(null)
  const list = useId()
  const [, ready] = useState(!!writer)
  const start = () => {
    setWriting(true)
    void loadWriter().then((w) => {
      if (box.current) w.attach(box.current, true)
      ready(true)
    }, () => {})
  }
  // The row goes once the press or key that took the focus away is done:
  // gone at once, what is under it would move from under the pointer, and
  // a press on a Reply there would miss.
  const stop = (form: HTMLElement) => {
    const done = () => {
      window.removeEventListener('click', done)
      window.removeEventListener('keyup', done)
      if (!form.contains(document.activeElement)) setWriting(false)
    }
    window.addEventListener('click', done)
    window.addEventListener('keyup', done)
  }
  // The box is as tall as its text, to about ten lines.
  useLayoutEffect(() => {
    const el = box.current
    if (!el) return
    el.style.height = 'auto'
    el.style.height = `${Math.min(el.scrollHeight + 2, 240)}px`
  }, [body])
  // A box that opens with the focus (a reply, an edit) starts by itself.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => { if (document.activeElement === box.current) start() }, [])
  // The caller's search as it is now, without asking again at each of
  // the caller's drawings.
  const search = useRef(find)
  search.current = find
  const q = mention?.q
  useEffect(() => {
    if (q === undefined || !search.current) { setFound([]); return }
    let live = true
    const show = (people: MentionPerson[]) => { if (live) { setFound(people); setAnswered(q); setAt(0) } }
    void Promise.resolve(search.current(q)).then(show, () => show([]))
    return () => { live = false }
  }, [q])
  const open = !!mention && found.length > 0
  const send = useAction(async () => {
    const t = body.trim()
    if (!t) return
    await onSend(t, namedIn(t, picked.current))
    // What was typed while it went stays, with its people.
    if (box.current && box.current.value !== body) return setBody((now) => (now.startsWith(body) ? now.slice(body.length) : now))
    setBody('')
    setWriting(false)
    picked.current.clear()
    // On a touch screen the keyboard goes, to show the comment; with a
    // keyboard the field keeps the focus.
    if (matchMedia('(pointer: coarse)').matches) box.current?.blur()
    else box.current?.focus()
  })
  const pick = (p: MentionPerson) => {
    const el = box.current
    if (!el || !mention) return
    const to = el.selectionStart
    picked.current.set(nameOf(p).toLowerCase(), p.id)
    const name = `@${nameOf(p)} `
    const caret = mention.start + name.length
    void loadWriter().then((w) => w.put(el, { from: mention.start, to, text: name, a: caret, b: caret }), () => {})
    setMention(null)
  }
  const onKey = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    const el = e.currentTarget
    // An input method's own Enter and arrows (choosing a word).
    if (e.nativeEvent.isComposing) return
    if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) {
      e.preventDefault()
      if (!send.busy) void send.run()
    } else if (open && !e.shiftKey && ['ArrowDown', 'ArrowUp', 'Enter', 'Tab'].includes(e.key)) {
      e.preventDefault()
      if (e.key === 'ArrowDown') setAt((at + 1) % found.length)
      else if (e.key === 'ArrowUp') setAt((at + found.length - 1) % found.length)
      else if (answered === q) pick(found[at])
    } else if (e.key === 'Escape' && open) {
      e.stopPropagation()
      setMention(null)
    } else if (e.key === 'Enter' && !e.shiftKey && el.selectionStart === el.selectionEnd) {
      const next = writer?.nextLine(el.value, el.selectionStart)
      if (!next) return
      e.preventDefault()
      writer!.put(el, next)
    }
  }
  return (
    <form className="comment-box" onSubmit={(e: FormEvent) => { e.preventDefault(); void send.run() }}
      onFocus={start}
      onBlur={(e) => {
        // The window losing the focus (a question of the browser's) is
        // not the end of writing: the field is still the active one.
        if (!e.currentTarget.contains(e.relatedTarget as Node | null) && !e.currentTarget.contains(document.activeElement)) stop(e.currentTarget)
      }}>
      {/* .field: the shared look of a text box (styles.css). */}
      <div className="mention-wrap field">
        <textarea ref={box} aria-label={label} placeholder={placeholder} maxLength={10000} rows={text ? 4 : 2} value={body} autoFocus={autoFocus}
          aria-autocomplete={find && 'list'} aria-controls={open ? list : undefined} aria-activedescendant={open ? optionId(list, at) : undefined}
          onChange={(e) => { setBody(e.target.value); if (find) setMention(mentionAt(e.target.value, e.target.selectionStart)) }}
          onKeyDown={onKey} />
        {open && <MentionList id={list} people={found} at={at} onPick={pick} />}
      </div>
      <ErrorText error={send.error} />
      {(writing || body.trim() || onCancel) && (
        // A press here leaves the focus, and a phone's keyboard, with the field.
        <div className="comment-foot" onMouseDown={(e) => e.preventDefault()}>
          {writer && <writer.Tools field={box} />}
          <div className="actions">
            {onCancel && <Button type="button" onClick={onCancel}>Cancel</Button>}
            <Button kind="primary" type="submit" busy={send.busy} disabled={!body.trim()}>{action}</Button>
          </div>
        </div>
      )}
    </form>
  )
}

// nameOf is how a person is written after the @.
const nameOf = (p: MentionPerson) => p.username ?? p.name
