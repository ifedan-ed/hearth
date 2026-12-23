// Tags across notebooks: the list under Tags in the navigation, and the
// pages of one tag in place of a section's pages. Its own chunk, loaded
// when Tags is opened.
import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react'
import { on } from '../../lib/events'
import { Link, navigate } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { NavItem, NavToggle } from '../../ui/layout'
import { Button, Dialog, Empty, ErrorText, Field, IconButton, Loading, toast } from '../../ui/ui'
import { dayLabel } from './diary'
import type { PageRef } from './napi'
import { renameTag, tagHref, tagList, tagPages, type Tag } from './tagapi'

// useOnPages calls f a moment after pages changed anywhere (a save, a
// sync client, another tab), and at once after a rename made here.
const shown = new Set<() => void>()
function useOnPages(f: () => void) {
  useEffect(() => {
    let t: ReturnType<typeof setTimeout> | undefined
    const off = on('files', () => { clearTimeout(t); t = setTimeout(f, 800) })
    shown.add(f)
    return () => { off(); clearTimeout(t); shown.delete(f) }
  }, [f])
}

export function TagsNav({ active }: { active: string }) {
  const [tags, setTags] = useState<Tag[] | null>(null)
  const load = useCallback(() => { void tagList().then(setTags, () => setTags((t) => t ?? [])) }, [])
  useEffect(load, [load])
  useOnPages(load)
  if (!tags) return <Loading />
  if (!tags.length) return <p className="muted note-no-tags">No tags yet</p>
  return tags.map((t) => (
    <NavItem key={t.tag} className="note-section-row" lead={<span className="note-hash" aria-hidden="true">#</span>} name={t.tag} count={t.count} href={tagHref(t.tag)} active={t.tag.toLowerCase() === active.toLowerCase()} />
  ))
}

// TagPages is the list's column: the pages of a tag, or with none every tag.
export function TagPages({ tag, pageID }: { tag: string; pageID: string }) {
  return tag ? <Pages tag={tag} pageID={pageID} /> : (
    <>
      <div className="notes-list-head"><NavToggle /><h1>Tags</h1></div>
      <div className="note-all-tags"><TagsNav active="" /></div>
    </>
  )
}

function Pages({ tag, pageID }: { tag: string; pageID: string }) {
  const [pages, setPages] = useState<PageRef[] | null>(null)
  const [next, setNext] = useState('')
  const [error, setError] = useState<unknown>(null)
  const [renaming, setRenaming] = useState(false)
  // Only the latest load's answer is kept.
  const loadNo = useRef(0)
  const load = useCallback(async (cursor = '') => {
    const n = ++loadNo.current
    try {
      const r = await tagPages(tag, cursor)
      if (n !== loadNo.current) return
      setPages((cur) => (cursor && cur ? [...cur, ...r.pages.filter((p) => !cur.some((x) => x.id === p.id))] : r.pages))
      setNext(r.next ?? '')
      setError(null)
    } catch (e) {
      if (n === loadNo.current) setError(e)
    }
  }, [tag])
  useEffect(() => { setPages(null); void load() }, [load])
  useOnPages(useCallback(() => void load(), [load]))
  return (
    <>
      <div className="notes-list-head">
        <NavToggle />
        <h1>#{tag}</h1>
        {!!pages?.length && <IconButton icon="pencil" label="Rename tag" onClick={() => setRenaming(true)} />}
      </div>
      <ErrorText error={error} />
      {!pages ? !error && <Loading /> : !pages.length ? <Empty icon="tag" text="No pages have this tag" /> : (
        <ul className="notes-pages" aria-label={`Pages tagged ${tag}`}>
          {pages.map((p) => (
            <li key={p.id} className={p.id === pageID ? 'active' : ''}>
              <span className="np-lead"><Icon name="doc" size={18} /></span>
              <Link href={`/notes/p/${p.id}?t=${encodeURIComponent(tag)}`} aria-current={p.id === pageID ? 'page' : undefined}>
                <span className="np-title"><span>{dayLabel(p.title)}</span></span>
                <span className="np-snippet">{p.snippet || 'No text'}</span>
                <span className="np-snippet">{p.notebook} › {p.section}</span>
              </Link>
            </li>
          ))}
          {next && <li><Button onClick={() => void load(next)}>More</Button></li>}
        </ul>
      )}
      {renaming && <RenameTag tag={tag} onClose={() => setRenaming(false)} />}
    </>
  )
}

// RenameTag asks once: the new name, with how many pages it is for.
function RenameTag({ tag, onClose }: { tag: string; onClose: () => void }) {
  const [name, setName] = useState(tag)
  const [tags, setTags] = useState<Tag[]>([])
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  useEffect(() => { void tagList().then(setTags, () => {}) }, [])
  const same = (a: string, b: string) => a.toLowerCase() === b.toLowerCase()
  const to = name.trim().replace(/^#+/, '')
  const pages = (n: number) => (n === 1 ? '1 page' : `${n} pages`)
  const here = tags.find((t) => same(t.tag, tag)), there = same(to, tag) ? undefined : tags.find((t) => same(t.tag, to))
  const save = async (e: FormEvent) => {
    e.preventDefault()
    if (!to || to === tag) return onClose()
    setBusy(true)
    try {
      const r = await renameTag(tag, to)
      shown.forEach((load) => load())
      toast(`${pages(r.changed)} changed${r.skipped ? `, ${pages(r.skipped)} kept #${tag}` : ''}`)
      onClose()
      navigate(tagHref(r.tag), true)
    } catch (err) {
      setError(err)
      setBusy(false)
    }
  }
  return (
    <Dialog open title={`Rename #${tag}`} onClose={onClose}>
      <form className="stack" onSubmit={save}>
        <Field label="Name" required maxLength={100} value={name} onChange={(e) => setName(e.target.value)} autoFocus />
        {here && <p className="muted">{`On ${pages(here.count)}${there ? `. #${there.tag} is already on ${pages(there.count)}: they become one tag` : ''}`}</p>}
        <ErrorText error={error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" busy={busy}>Rename</Button>
        </div>
      </form>
    </Dialog>
  )
}
