// Tags across notebooks: the list under Tags in the navigation, and the
// pages of one tag in place of a section's pages. Its own chunk, loaded
// when Tags is opened.
import { useCallback, useEffect, useState, type FormEvent } from 'react'
import { on } from '../../lib/events'
import { Link, navigate } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { NavItem, NavToggle } from '../../ui/layout'
import { useWords } from '../../ui/find'
import { useSteps } from '../../ui/pager'
import { Button, Dialog, Empty, ErrorText, Field, IconButton, Loading, toast } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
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
  const [error, setError] = useState<unknown>(null)
  const load = useCallback(() => tagList().then((t) => { setTags(t); setError(null) }, setError), [])
  useEffect(() => { void load() }, [load])
  useOnPages(load)
  if (!tags) return error ? <NotNow error={error} retry={load} /> : <Loading />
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
  const [renaming, setRenaming] = useState(false)
  const { words, find } = useWords('Search pages')
  const { rows: pages, page, pager, error, reload } = useSteps<PageRef>(`tag:${tag}:${words}`, async (cursor) => {
    const r = await tagPages(tag, words, cursor)
    return { rows: r.pages, next: r.next }
  })
  useOnPages(useCallback(() => void reload(), [reload]))
  return (
    <>
      <div className="notes-list-head">
        <NavToggle />
        <h1>#{tag}</h1>
        {!!pages?.length && <IconButton icon="pencil" label="Rename tag" onClick={() => setRenaming(true)} />}
      </div>
      {(words || pages?.length || page > 1) ? <div className="toolbar">{find}</div> : null}
      {error ? <NotNow error={error} retry={reload} /> : !pages ? <Loading /> : !pages.length ? <Empty icon="tag" text={words ? 'Nothing found' : 'No pages have this tag'} /> : (
        <ul key={page} className="notes-pages" aria-label={`Pages tagged ${tag}`}>
          {pages.map((p) => (
            <li key={p.id} className={p.id === pageID ? 'active' : ''}>
              <span className="np-lead"><Icon name="doc" size={18} /></span>
              <Link href={`/notes/p/${p.id}?t=${encodeURIComponent(tag)}${page > 1 ? `&page=${page}` : ''}`} aria-current={p.id === pageID ? 'page' : undefined}>
                <span className="np-title"><span>{dayLabel(p.title)}</span></span>
                <span className="np-snippet">{p.snippet || 'No text'}</span>
                <span className="np-snippet">{p.notebook} › {p.section}</span>
              </Link>
            </li>
          ))}
        </ul>
      )}
      {pager}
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
