// A page's tags, under its title: those of its own list (tags: in its
// file) and those written in its text as #tag, with a field to add one.
// It also marks the tags in the text and offers known ones while one is
// typed. Its own chunk, loaded beside an open page.
//
// Typing is not slowed: the text is read again only once typing pauses,
// nothing is drawn unless the tags changed, and the marks follow the
// changed block alone (tagtext.ts).
import { useCallback, useEffect, useId, useMemo, useRef, useState, type KeyboardEvent as RKey } from 'react'
import { createPortal } from 'react-dom'
import type { Editor } from '@tiptap/core'
import { ApiError } from '../../api/client'
import { Link, navigate } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { toast } from '../../ui/ui'
import type { Page } from './napi'
import { changeTags, tagHref, tagList, type Tag } from './tagapi'
import { tagKey } from './tagkey'
import { between, marksOf } from './tagtext'
import './tags.css'

const same = (a: string, b: string) => a.toLowerCase() === b.toLowerCase()

export default function TagBar({ page, editor }: { page: Page; editor: Editor }) {
  const [own, setOwn] = useState(page.tags)
  const [text, setText] = useState<string[]>([])
  const [known, setKnown] = useState<Tag[] | null>(null)
  const [typed, setTyped] = useState('')
  const listID = useId()
  // The tags there are, asked for once, when one is about to be added.
  const asked = useRef(false)
  const ask = useCallback(() => {
    if (asked.current) return
    asked.current = true
    void tagList().then(setKnown, () => { asked.current = false })
  }, [])

  useEffect(() => {
    let t: ReturnType<typeof setTimeout> | undefined
    const read = () => {
      const now: string[] = []
      for (const f of between(editor.state.doc)) if (!now.some((x) => same(x, f.tag))) now.push(f.tag)
      setText((cur) => (cur.length === now.length && cur.every((x, i) => x === now[i]) ? cur : now))
    }
    const later = () => { clearTimeout(t); t = setTimeout(read, 700) }
    read()
    editor.view.dispatch(editor.state.tr.setMeta(tagKey, marksOf(editor.state.doc)).setMeta('addToHistory', false))
    editor.on('update', later)
    return () => { clearTimeout(t); editor.off('update', later) }
  }, [editor])

  // A tag in the text opens as a link there does: at once on a page only
  // read, with Ctrl or Cmd on one being edited.
  useEffect(() => {
    const el = editor.view.dom
    const click = (e: MouseEvent) => {
      const at = (e.target as Element).closest?.('.note-tag')
      if (at && (e.ctrlKey || e.metaKey || !page.canEdit)) navigate(tagHref(at.textContent!.slice(1)))
    }
    el.addEventListener('click', click)
    return () => el.removeEventListener('click', click)
  }, [editor, page.canEdit])

  const all = [...own, ...text.filter((t) => !own.some((o) => same(o, t)))]
  const change = async (c: { addTag?: string; removeTag?: string }) => {
    try {
      setOwn((await changeTags(page.id, c)).tags)
      return true
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not change the tags')
      return false
    }
  }
  const add = async () => {
    const t = typed.trim().replace(/^#+/, '')
    if (!t || all.some((x) => same(x, t))) return setTyped('')
    if (await change({ addTag: t })) setTyped('')
  }
  // Out of the page's list, and out of its text: the '#' goes and the word
  // stays, as an edit that Undo brings back.
  const remove = async (tag: string) => {
    if (own.some((o) => same(o, tag)) && !(await change({ removeTag: tag }))) return
    const tr = editor.state.tr
    for (const f of between(tr.doc).reverse()) if (same(f.tag, tag)) tr.delete(f.from, f.from + 1)
    if (tr.docChanged) editor.view.dispatch(tr)
  }
  const key = (e: RKey) => {
    if (e.key !== 'Enter' && e.key !== ',') return
    e.preventDefault()
    void add()
  }
  // This page's own, new since the list was read, are known too.
  const mine = all.join(' ')
  const offered = useMemo(() => {
    const more = mine.split(' ').filter((t) => t && !known?.some((k) => same(k.tag, t)))
    return [...(known ?? []), ...more.map((tag) => ({ tag, count: 1 }))]
  }, [known, mine])
  if (!page.canEdit && !all.length) return null
  return (
    <div className="note-tags" role="group" aria-label="Tags">
      {all.map((t) => (
        <span key={t.toLowerCase()} className="note-tag-chip">
          <Link href={tagHref(t)}><span>#{t}</span></Link>
          {page.canEdit && <button type="button" aria-label={`Remove ${t}`} title={`Remove ${t}`} onClick={() => void remove(t)}><Icon name="x" size={14} /></button>}
        </span>
      ))}
      {page.canEdit && <>
        <input className="note-tag-add" aria-label="Add tag" placeholder="Add tag" list={listID} maxLength={100} value={typed} onFocus={ask} onChange={(e) => setTyped(e.target.value)} onKeyDown={key} onBlur={() => void add()} />
        <datalist id={listID}>{known?.filter((k) => !all.some((t) => same(t, k.tag))).map((k) => <option key={k.tag} value={k.tag} />)}</datalist>
        <Offer editor={editor} known={offered} ask={ask} />
      </>}
    </div>
  )
}

// Offer shows the known tags that begin with the one being typed in the
// text. Tab takes the first, the arrows and Enter another, Escape puts it
// away; Enter alone still makes a new line.
function Offer({ editor, known, ask }: { editor: Editor; known: Tag[]; ask: () => void }) {
  const [at, setAt] = useState<{ from: number; q: string; x: number; y: number } | null>(null)
  const [on, setOn] = useState(-1)
  const away = useRef(-1)
  useEffect(() => {
    const look = () => {
      const { $from, empty } = editor.state.selection
      const before = empty && !$from.parent.type.spec.code ? $from.parent.textBetween(Math.max(0, $from.parentOffset - 60), $from.parentOffset, '\n', '￼') : ''
      const m = /(?:^|[\s([])#([\p{L}\p{N}_/-]*)$/u.exec(before)
      if (!m || !editor.isFocused) return setAt(null)
      ask()
      const from = $from.pos - m[1].length - 1
      if (away.current === from) return
      away.current = -1
      const box = editor.view.coordsAtPos(from)
      setOn(-1)
      setAt({ from, q: m[1], x: box.left, y: box.bottom })
    }
    const hide = () => setAt(null)
    editor.on('selectionUpdate', look)
    editor.on('update', look)
    editor.on('blur', hide)
    addEventListener('scroll', hide, { capture: true, passive: true })
    return () => { editor.off('selectionUpdate', look); editor.off('update', look); editor.off('blur', hide); removeEventListener('scroll', hide, { capture: true }) }
  }, [editor, ask])
  const hits = useMemo(() => {
    const q = at?.q.toLowerCase()
    return q === undefined ? [] : known.filter((t) => t.tag.toLowerCase().startsWith(q) && t.tag.toLowerCase() !== q).slice(0, 6)
  }, [at?.q, known])
  const take = useCallback((tag: string) => {
    if (at) editor.view.dispatch(editor.state.tr.insertText(`#${tag} `, at.from, editor.state.selection.from))
    setAt(null)
  }, [at, editor])
  // The keys reach this before the editor (captured above it).
  useEffect(() => {
    const above = editor.view.dom.parentElement
    if (!above || !at || !hits.length) return
    const key = (e: KeyboardEvent) => {
      if (e.isComposing) return
      const n = hits.length
      if (e.key === 'ArrowDown') setOn((i) => (i + 1) % n)
      else if (e.key === 'ArrowUp') setOn((i) => (i <= 0 ? n : i) - 1)
      else if (e.key === 'Tab' && !e.shiftKey) take(hits[Math.max(on, 0)].tag)
      else if (e.key === 'Enter' && on >= 0) take(hits[on].tag)
      else if (e.key === 'Escape') { away.current = at.from; setAt(null) } else return
      e.preventDefault()
      e.stopPropagation()
    }
    above.addEventListener('keydown', key, true)
    return () => above.removeEventListener('keydown', key, true)
  }, [at, hits, on, take, editor])
  if (!at || !hits.length) return null
  return createPortal(
    <ul className="note-tag-offer" data-surface="menu" role="listbox" aria-label="Tags" style={{ left: Math.max(8, Math.min(at.x, innerWidth - 228)), top: at.y + 4 }}>
      {hits.map((h, i) => (
        <li key={h.tag} role="option" aria-selected={i === on} onPointerDown={(e) => { e.preventDefault(); take(h.tag) }}>#{h.tag}<span>{h.count}</span></li>
      ))}
    </ul>, document.body)
}
