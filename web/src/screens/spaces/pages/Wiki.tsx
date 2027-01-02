// The space's wiki (docs/plans/spaces-collectives.md). A tree of pages in the writers' own
// order (dragged on a computer, or Move anywhere), each Markdown with an
// emoji, [[Title]] links to the others and the list of pages that link to
// it. New pages can start from a template (built in, or a page marked as
// one); deleted pages wait in the trash for 30 days; a page, with its
// subpages, downloads as PDF or Markdown and can be published to the web.
// Saving publishes at once (a new major version), as a wiki should.
import { lazy, Suspense, useEffect, useMemo, useRef, useState, type DragEvent, type FormEvent, type ReactNode } from 'react'
import { api } from '../../../api/client'
import { useData } from '../../../lib/data'
import { Link, navigate, useSearch } from '../../../lib/router'
import { holdPage } from '../../../lib/stale'
import { useUsable } from '../../../lib/usable'
import { Icon } from '../../../ui/icons'
import { useLeaveGuard } from '../../../ui/leave'
import { RowMenu, type MenuAction } from '../../../ui/rowmenu'
import { NoAccess } from '../../../shell/noaccess'
import { ask, Button, Dialog, Empty, ErrorText, Field, IconButton, Loading, toast, useAction } from '../../../ui/ui'
import { Waiting } from '../../../ui/waiting'
import { SpacePermissionsDialog } from '../perms'
import { PublishDialog, mayPublish } from '../publish'
import { can, spaceHref, type Page, type PageInfo } from '../sapi'
import { SpacePage, type SpaceCtx } from '../SpacesScreen'
import { Markdown, wikiResolver } from '../../../ui/markdown'
import { gone, PageChanged, pageChanged } from './changed'
import { PageComments } from './comments'
import { VersionsPanel } from './versions'
import { WikiTrash } from './WikiTrash'
import { NotNow, refused, steady } from '../steady'
import './pages.css'
import '../../../ui/shared.css'

// The emoji picker loads on first use only.
const EmojiPicker = lazy(() => import('../../../ui/emoji/Picker'))

const when = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })
const wikiHref = (slug: string, id: number, edit = false) => spaceHref(slug, `/wiki/${id}${edit ? '?edit=1' : ''}`)

// textOf is a wiki page's Markdown: its one text block.
const textOf = (p: Page) => p.content.blocks?.find((b) => b.kind === 'text')?.text ?? ''

// The built-in templates (internal/spaces wiki.go holds their text).
const BUILT_IN: { key: string; name: string }[] = [
  { key: 'meeting', name: 'Meeting notes' }, { key: 'decision', name: 'Decision' },
  { key: 'howto', name: 'How-to' }, { key: 'project', name: 'Project brief' },
]

// byOrder sorts siblings as the server keeps them: their place, then title.
const byOrder = (a: PageInfo, b: PageInfo) => (a.order - b.order) || a.title.localeCompare(b.title)

// childrenOf groups the tree's pages (templates apart) under their parents.
function childrenOf(pages: PageInfo[]) {
  const kids = new Map<number, PageInfo[]>()
  for (const p of pages) {
    if (p.isTemplate) continue
    const k = p.parentId ?? 0
    kids.set(k, [...(kids.get(k) ?? []), p])
  }
  for (const list of kids.values()) list.sort(byOrder)
  return kids
}

export default function Wiki({ ctx, pageId }: { ctx: SpaceCtx; pageId: number }) {
  const { space } = ctx
  const search = new URLSearchParams(useSearch())
  const list = useData(() => steady(() => api<{ pages: PageInfo[] }>('GET', `/spaces/${space.id}/pages?kind=wiki`)), [space.id], `spaces:pages:${space.id}:wiki`)
  const [pages, setPages] = useState<PageInfo[]>(list.data?.pages ?? [])
  useEffect(() => { if (list.data) setPages(list.data.pages) }, [list.data])
  const kids = useMemo(() => childrenOf(pages), [pages])
  // With no page named, the first page at the top of the tree.
  const id = pageId || kids.get(0)?.[0]?.id || 0
  const [making, setMaking] = useState<{ title: string; parentId?: number } | null>(null)
  const [trash, setTrash] = useState(false)
  const asked = search.get('new')
  useEffect(() => {
    if (asked !== null) setMaking({ title: asked })
  }, [asked])
  useUsable(list.data !== null)
  // Going to another page keeps the window still (the tree's links keep
  // the scroll); only when the page's top has gone up out of sight is the
  // window brought back to it, so the new page is read from its start.
  // The tree is sticky on a computer at that same line, so it stays put.
  const pane = useRef<HTMLDivElement>(null)
  const shown = useRef(id)
  useEffect(() => {
    if (shown.current === id) return
    shown.current = id
    const el = pane.current
    if (!el) return
    const margin = parseFloat(getComputedStyle(el).scrollMarginTop) || 0
    const top = el.getBoundingClientRect().top
    // Rounded up, so the page's top ends at or above the tree's sticky line
    // and the tree stays stuck to it, never half a pixel below.
    if (top < margin) window.scrollBy(0, Math.ceil(top - margin))
  }, [id])
  const edit = can(space.level, 'edit')
  const reload = () => void list.reload()
  return (
    <SpacePage title="Wiki" actions={edit && <Button kind="primary" icon="plus" onClick={() => setMaking({ title: '' })}>New wiki page</Button>} wide>
      {!list.data ? <Waiting error={list.error} retry={list.reload} /> : pages.length === 0 ? (
        <Empty icon="wiki" text="No wiki pages yet">
          {edit && <Button kind="ghost" icon="trash" onClick={() => setTrash(true)}>Trash</Button>}
        </Empty>
      ) : (
        <div className="wiki-layout">
          <WikiTree ctx={ctx} pages={pages} kids={kids} current={id} editable={edit} onMoved={setPages} onTrash={() => setTrash(true)} />
          <div className="wiki-pane" ref={pane}>
            {id ? <WikiPage ctx={ctx} id={id} pages={pages} editing={search.get('edit') === '1'}
              onChanged={reload} onMoved={setPages} onSubpage={(parentId) => setMaking({ title: '', parentId })} /> : null}
          </div>
        </div>
      )}
      {making && <NewWikiPage ctx={ctx} title={making.title} parentId={making.parentId} pages={pages} onClose={() => setMaking(null)} onMade={list.reload} />}
      {trash && <WikiTrash ctx={ctx} onClose={() => setTrash(false)} onRestored={reload} />}
    </SpacePage>
  )
}

// A drop on a row: before it, after it, or into it (a subpage).
type Drop = { id: number; zone: 'before' | 'after' | 'inside' }

// WikiTree draws the pages nested under their parents in their order,
// with a filter by title, the templates and the trash at its foot. On a
// computer an editor drags a page before, after or into another.
function WikiTree({ ctx, pages, kids, current, editable, onMoved, onTrash }: {
  ctx: SpaceCtx; pages: PageInfo[]; kids: Map<number, PageInfo[]>; current: number; editable: boolean
  onMoved: (p: PageInfo[]) => void; onTrash: () => void
}) {
  const { space } = ctx
  const [filter, setFilter] = useState('')
  const [closed, setClosed] = useState<Set<number>>(new Set())
  const [dragging, setDragging] = useState(0)
  const [drop, setDrop] = useState<Drop | null>(null)
  const move = useAction(async (pageId: number, parentId: number, index: number) => {
    const r = await api<{ pages: PageInfo[] }>('POST', `/spaces/${space.id}/pages/${pageId}/move`, { parentId, index })
    onMoved(r.pages)
  })
  const templates = pages.filter((p) => p.isTemplate).sort(byOrder)
  const words = filter.trim().toLowerCase()
  const found = words ? pages.filter((p) => !p.isTemplate && p.title.toLowerCase().includes(words)) : null
  const blocked = useMemo(() => (dragging ? below(pages, dragging) : new Set<number>()), [pages, dragging])

  const onDragOver = (e: DragEvent, p: PageInfo) => {
    if (!dragging || blocked.has(p.id)) return
    e.preventDefault()
    const r = (e.currentTarget as HTMLElement).getBoundingClientRect()
    const y = (e.clientY - r.top) / r.height
    setDrop({ id: p.id, zone: y < 0.25 ? 'before' : y > 0.75 ? 'after' : 'inside' })
  }
  const onDrop = (e: DragEvent, p: PageInfo) => {
    e.preventDefault()
    const d = drop
    const from = dragging
    setDrop(null)
    setDragging(0)
    if (!d || d.id !== p.id || !from || blocked.has(p.id)) return
    if (d.zone === 'inside') return void move.run(from, p.id, -1)
    const parent = p.parentId ?? 0
    const siblings = (kids.get(parent) ?? []).filter((x) => x.id !== from)
    const at = siblings.findIndex((x) => x.id === p.id)
    void move.run(from, parent, d.zone === 'before' ? at : at + 1)
  }

  const row = (p: PageInfo, nested: boolean): ReactNode => {
    const children = nested ? kids.get(p.id) ?? [] : []
    const open = !closed.has(p.id)
    const mark = drop?.id === p.id ? ` drop-${drop.zone}` : ''
    return (
      <li key={p.id}>
        <div className={`wiki-row${p.id === current ? ' active' : ''}${mark}`} draggable={editable && !found}
          onDragStart={(e) => { setDragging(p.id); e.dataTransfer.effectAllowed = 'move'; e.dataTransfer.setData('text/plain', p.title) }}
          onDragEnd={() => { setDragging(0); setDrop(null) }}
          onDragOver={(e) => onDragOver(e, p)} onDragLeave={() => setDrop((d) => (d?.id === p.id ? null : d))} onDrop={(e) => onDrop(e, p)}>
          {children.length > 0 ? (
            <button type="button" className="wiki-twisty" aria-expanded={open} aria-label={open ? `Collapse ${p.title}` : `Expand ${p.title}`}
              onClick={() => setClosed((c) => { const n = new Set(c); if (open) n.add(p.id); else n.delete(p.id); return n })}>
              <Icon name="chevron" size={16} />
            </button>
          ) : <span className="wiki-twisty" aria-hidden="true" />}
          <Link href={wikiHref(space.slug, p.id)} keepScroll title={p.title} aria-current={p.id === current ? 'page' : undefined}>
            {p.icon && <span className="wiki-icon" aria-hidden="true">{p.icon}</span>}
            <span className="wiki-title">{p.title}</span>
          </Link>
        </div>
        {children.length > 0 && open && <ul>{children.map((c) => row(c, true))}</ul>}
      </li>
    )
  }
  return (
    <nav className="wiki-tree" aria-label="Wiki pages">
      <input type="search" className="wiki-find" aria-label="Find a page" placeholder="Find a page" value={filter} onChange={(e) => setFilter(e.target.value)} />
      {found ? (found.length ? <ul>{found.map((p) => row(p, false))}</ul> : <p className="muted wiki-none">Nothing found</p>)
        : <ul>{(kids.get(0) ?? []).map((p) => row(p, true))}</ul>}
      <ErrorText error={move.error} />
      {editable && templates.length > 0 && !found && (
        <>
          <h4 className="wiki-tree-h">Templates</h4>
          <ul>{templates.map((p) => row(p, false))}</ul>
        </>
      )}
      {editable && <button type="button" className="wiki-trash-btn" onClick={onTrash}><Icon name="trash" size={16} />Trash</button>}
    </nav>
  )
}

// WikiPage shows one page. It stays mounted from page to page: the page
// shown keeps its place until the next one has arrived (marked busy
// meanwhile), so the content never drops to a spinner's height and back.
function WikiPage({ ctx, id, pages, editing, onChanged, onMoved, onSubpage }: {
  ctx: SpaceCtx; id: number; pages: PageInfo[]; editing: boolean; onChanged: () => void; onMoved: (p: PageInfo[]) => void; onSubpage: (parentId: number) => void
}) {
  const { space } = ctx
  const [page, setPage] = useState<Page | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [again, setAgain] = useState(0)
  const [versions, setVersions] = useState(false)
  const [perms, setPerms] = useState(false)
  const [publish, setPublish] = useState(false)
  const [moving, setMoving] = useState(false)
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const [emojiAt, setEmojiAt] = useState<DOMRect | null>(null)
  useEffect(() => {
    // Only the latest page's answer counts when clicks come quickly.
    let latest = true
    setError(null)
    steady(() => api<Page>('GET', `/spaces/${space.id}/pages/${id}`)).then((p) => { if (latest) setPage(p) }, (e) => { if (latest) setError(e) })
    return () => { latest = false }
  }, [space.id, id, again])
  const resolve = useMemo(() => wikiResolver(space.slug, pages), [space.slug, pages])
  const del = useAction(async () => {
    if (!page || !(await ask(`Move ${page.title} and the pages under it to the trash?`, 'Delete page'))) return
    await api('DELETE', `/spaces/${space.id}/pages/${page.id}`)
    onChanged()
    toast('Moved to the trash')
    navigate(spaceHref(space.slug, '/wiki'))
  })
  const look = useAction(async (change: { icon?: string; isTemplate?: boolean }) => {
    if (!page) return
    const p = await api<Page>('PUT', `/spaces/${space.id}/pages/${page.id}/look`, { icon: page.icon ?? '', isTemplate: !!page.isTemplate, ...change })
    setPage((now) => (now?.id === p.id ? p : now))
    onChanged()
  })
  if (error && !refused(error)) return <NotNow retry={async () => setAgain((n) => n + 1)} />
  if (error) return <NoAccess what="page" />
  if (!page) return <Loading />
  const arriving = page.id !== id
  // Its place is the tree's: a move changes that alone.
  const at = pages.find((p) => p.id === page.id)
  const placed = at ? { ...page, parentId: at.parentId, order: at.order } : page
  const edit = can(page.level, 'edit')
  if (editing && arriving) return <Loading />
  if (editing && edit) return <WikiEditor key={page.id} ctx={ctx} page={placed} pages={pages} onSaved={(p) => { setPage((now) => (now?.id === p.id ? p : now)); onChanged() }} />
  const hasKids = pages.some((p) => p.parentId === page.id && !p.isTemplate)
  const exportURL = (format: 'pdf' | 'md', subpages = false) => `/api/v1/spaces/${space.id}/pages/${page.id}/export?format=${format}${subpages ? '&subpages=true' : ''}`
  const download = (href: string) => {
    const a = document.createElement('a')
    a.href = href
    a.download = ''
    a.click()
  }
  const actions: MenuAction[] = [
    { label: 'Download PDF', icon: 'pdf', run: () => download(exportURL('pdf')) },
    { label: 'Download PDF with subpages', icon: 'pdf', run: () => download(exportURL('pdf', true)), hidden: !hasKids },
    { label: 'Download Markdown', icon: 'download', run: () => download(exportURL('md', hasKids)) },
    'sep',
    { label: page.icon ? 'Change emoji' : 'Add emoji', icon: 'emoji', run: () => setEmojiAt(document.querySelector('.wiki-head')?.getBoundingClientRect() ?? new DOMRect()), hidden: !edit },
    { label: 'Remove emoji', icon: 'x', run: () => void look.run({ icon: '' }), hidden: !edit || !page.icon },
    { label: 'Move', icon: 'move', run: () => setMoving(true), hidden: !edit },
    { label: 'Template', icon: 'doc', checked: !!page.isTemplate, run: () => void look.run({ isTemplate: !page.isTemplate }), hidden: !edit },
    { label: 'Publish to web', icon: 'globe', run: () => setPublish(true), hidden: !edit || !!page.isTemplate || !mayPublish(space, page.level) },
    { label: 'Version history', icon: 'history', run: () => setVersions(true), hidden: !edit },
    { label: 'Page permissions', icon: 'shield', run: () => setPerms(true), hidden: !can(page.level, 'full') },
    'sep',
    { label: 'Delete', icon: 'trash', danger: true, run: () => void del.run(), hidden: !edit },
  ]
  return (
    <article className="wiki-page" aria-label={page.title} aria-busy={arriving || undefined}>
      <div className="wiki-head">
        <h3>{page.icon && <span className="wiki-icon" aria-hidden="true">{page.icon}</span>}{page.title}</h3>
        <div className="space-page-actions">
          {edit && <Button kind="primary" icon="pencil" onClick={() => navigate(wikiHref(space.slug, page.id, true))}>Edit</Button>}
          {edit && <IconButton icon="plus" label="New subpage" onClick={() => onSubpage(page.id)} />}
          <IconButton icon="more" label="More" onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setMenu({ x: r.left, y: r.bottom }) }} />
        </div>
      </div>
      <p className="muted pg-state">
        {page.isTemplate && 'Template · '}{page.modifiedBy && `${page.modifiedBy} · `}{when.format(new Date(page.modifiedAt))}{edit && ` · Version ${page.version}`}
      </p>
      <ErrorText error={del.error ?? look.error} />
      {textOf(page) ? <Markdown text={textOf(page)} wiki={resolve} /> : <p className="muted">Empty page</p>}
      <Subpages ctx={ctx} pages={pages} parent={page.id} />
      {(page.backlinks ?? []).length > 0 && (
        <aside className="wiki-backlinks" aria-label="Linked from">
          <h4>Linked from</h4>
          <ul>{page.backlinks!.map((b) => <li key={b.id}><Link href={wikiHref(space.slug, b.id)} keepScroll>{b.icon && `${b.icon} `}{b.title}</Link></li>)}</ul>
        </aside>
      )}
      {!page.isTemplate && <PageComments key={page.id} space={space.id} page={page.id} />}
      {menu && <RowMenu at={menu} actions={actions} close={() => setMenu(null)} />}
      {emojiAt && (
        <Suspense fallback={null}>
          <EmojiPicker anchor={emojiAt} label="Emoji" onPick={(e) => { setEmojiAt(null); void look.run({ icon: e }) }} onClose={() => setEmojiAt(null)} />
        </Suspense>
      )}
      {versions && <VersionsPanel ctx={ctx} page={page} onClose={() => setVersions(false)}
        onRestored={(p) => { setPage(p); setVersions(false); onChanged(); toast(`Restored as version ${p.version}`) }} />}
      <SpacePermissionsDialog open={perms} onClose={() => setPerms(false)} space={space.id} object={{ kind: 'page', id: page.id }} title={page.title} />
      <PublishDialog space={space} kind="page" pageId={page.id} title={page.title} open={publish} onClose={() => setPublish(false)} />
      {moving && <MovePage ctx={ctx} page={placed} pages={pages} onClose={() => setMoving(false)} onMoved={(p) => { setMoving(false); onMoved(p) }} />}
    </article>
  )
}

// Subpages lists a page's children at its foot, as Collectives does.
function Subpages({ ctx, pages, parent }: { ctx: SpaceCtx; pages: PageInfo[]; parent: number }) {
  const kids = pages.filter((p) => p.parentId === parent && !p.isTemplate).sort(byOrder)
  if (kids.length === 0) return null
  return (
    <aside className="wiki-backlinks" aria-label="Subpages">
      <h4>Subpages</h4>
      <ul>{kids.map((k) => <li key={k.id}><Link href={wikiHref(ctx.space.slug, k.id)} keepScroll>{k.icon && `${k.icon} `}{k.title}</Link></li>)}</ul>
    </aside>
  )
}

// below lists a page and every page under it (never a parent for it).
function below(pages: PageInfo[], id: number): Set<number> {
  const out = new Set([id])
  let grew = true
  while (grew) {
    grew = false
    for (const p of pages) {
      if (p.parentId && out.has(p.parentId) && !out.has(p.id)) {
        out.add(p.id)
        grew = true
      }
    }
  }
  return out
}

// MovePage puts a page under another and at a place among its pages: the
// way to reorder on a phone or by keyboard.
function MovePage({ ctx, page, pages, onClose, onMoved }: { ctx: SpaceCtx; page: Page; pages: PageInfo[]; onClose: () => void; onMoved: (p: PageInfo[]) => void }) {
  const [parentId, setParentId] = useState(page.parentId ?? 0)
  const excluded = below(pages, page.id)
  const siblings = pages.filter((p) => (p.parentId ?? 0) === parentId && p.id !== page.id && !p.isTemplate).sort(byOrder)
  // Where it is now (or last under a new parent).
  const [index, setIndex] = useState(() => {
    const i = siblings.findIndex((p) => p.order > page.order)
    return i < 0 ? siblings.length : i
  })
  const save = useAction(async () => {
    const r = await api<{ pages: PageInfo[] }>('POST', `/spaces/${ctx.space.id}/pages/${page.id}/move`, { parentId, index: Math.min(index, siblings.length) })
    onMoved(r.pages)
    toast('Moved')
  })
  return (
    <Dialog open title={`Move ${page.title}`} onClose={onClose}>
      <form className="stack" onSubmit={(e: FormEvent) => { e.preventDefault(); void save.run() }}>
        <div className="field">
          <label htmlFor="wiki-move-parent">Under</label>
          <select id="wiki-move-parent" value={parentId} onChange={(e) => { setParentId(Number(e.target.value)); setIndex(Number.MAX_SAFE_INTEGER) }}>
            <option value={0}>Top level</option>
            {pages.filter((p) => !excluded.has(p.id) && !p.isTemplate).map((p) => <option key={p.id} value={p.id}>{p.title}</option>)}
          </select>
        </div>
        <div className="field">
          <label htmlFor="wiki-move-place">Place</label>
          <select id="wiki-move-place" value={Math.min(index, siblings.length)} onChange={(e) => setIndex(Number(e.target.value))}>
            <option value={0}>First</option>
            {siblings.map((s, i) => <option key={s.id} value={i + 1}>After {s.title}</option>)}
          </select>
        </div>
        <ErrorText error={save.error} />
        <div className="actions"><Button kind="primary" type="submit" busy={save.busy}>Move</Button></div>
      </form>
    </Dialog>
  )
}

function WikiEditor({ ctx, page: now, pages, onSaved }: { ctx: SpaceCtx; page: Page; pages: PageInfo[]; onSaved: (p: Page) => void }) {
  const { space } = ctx
  const editor = useRef<HTMLFormElement>(null)
  const [page] = useState(now)
  const [title, setTitle] = useState(page.title)
  const [parentId, setParentId] = useState(page.parentId ?? 0)
  const [text, setText] = useState(textOf(page))
  const [preview, setPreview] = useState(false)
  const excluded = below(pages, page.id)
  const resolve = useMemo(() => wikiResolver(space.slug, pages), [space.slug, pages])
  const dirty = text !== textOf(page) || title !== page.title || parentId !== (page.parentId ?? 0)
  const question = 'Discard your changes to this page?'
  const leave = useLeaveGuard(dirty, wikiHref(space.slug, page.id), question)
  useEffect(() => (dirty ? holdPage(() => true, true) : undefined), [dirty])
  const leaveTo = async (to: string) => {
    if (!dirty || (await ask(question, 'Discard'))) leave.go(to)
  }
  // The tree, with its links, stands beside the editor.
  const save = useAction(async (replace?: unknown) => {
    const p = await api<Page>('PUT', `/spaces/${space.id}/pages/${page.id}`, {
      title, content: { blocks: [{ id: 'wiki', kind: 'text', span: 3, text }] },
      // Left alone, the page stays where it is now, moved meanwhile or not.
      parentId: parentId === (page.parentId ?? 0) ? undefined : parentId,
      version: replace === true ? undefined : page.version,
    }).catch(gone)
    const here = !!editor.current // not left while it saved
    onSaved(p)
    if (!here) return
    toast('Saved')
    leave.go(wikiHref(space.slug, p.id))
  })
  const discard = useAction(async () => {
    const p = await api<Page>('GET', `/spaces/${space.id}/pages/${page.id}`)
    const here = !!editor.current
    onSaved(p)
    if (here) leave.go(wikiHref(space.slug, page.id))
  })
  const busy = save.busy || discard.busy
  return (
    <form ref={editor} className="wiki-page stack" onSubmit={(e: FormEvent) => { e.preventDefault(); void save.run() }}>
      <div className="field-row wiki-edit-row">
        <Field label="Title" disabled={busy} required maxLength={200} value={title} onChange={(e) => setTitle(e.target.value)} className="grow" />
        <div className="field">
          <label htmlFor="wiki-parent">Under</label>
          <select id="wiki-parent" disabled={busy} value={parentId} onChange={(e) => setParentId(Number(e.target.value))}>
            <option value={0}>Top level</option>
            {pages.filter((p) => !excluded.has(p.id) && !p.isTemplate).map((p) => <option key={p.id} value={p.id}>{p.title}</option>)}
          </select>
        </div>
      </div>
      <div className="segmented" role="tablist" aria-label="Editor">
        <button type="button" role="tab" aria-selected={!preview} onClick={() => setPreview(false)}>Write</button>
        <button type="button" role="tab" aria-selected={preview} onClick={() => setPreview(true)}>Preview</button>
      </div>
      {preview
        ? <div className="wiki-preview"><Markdown text={text} wiki={resolve} /></div>
        : <textarea aria-label="Text" disabled={busy} className="space-textarea mono wiki-text" rows={18} value={text} onChange={(e) => setText(e.target.value)} />}
      {pageChanged(save.error)
        ? <PageChanged busy={discard.busy} onReplace={() => void save.run(true)} onDiscard={() => void discard.run()} />
        : <ErrorText error={save.error} />}
      <ErrorText error={discard.error} />
      <div className="actions">
        <Button type="button" onClick={() => void leaveTo(wikiHref(space.slug, page.id))}>Cancel</Button>
        <Button kind="primary" type="submit" busy={save.busy}>Save</Button>
      </div>
    </form>
  )
}

// NewWikiPage makes a wiki page (under a parent, or with a title a
// [[link]] asked for), from a template if chosen, and opens it in the
// editor. onMade reads the wiki's list again before the page is opened:
// the wiki stays mounted from page to page, so the new page would not be
// in its list, and the first page of an empty wiki would never show.
function NewWikiPage({ ctx, title: initial, parentId: parent, pages, onClose, onMade }: {
  ctx: SpaceCtx; title: string; parentId?: number; pages: PageInfo[]; onClose: () => void; onMade: () => Promise<void>
}) {
  const [title, setTitle] = useState(initial)
  const [parentId, setParentId] = useState(parent ?? 0)
  const [from, setFrom] = useState('')
  const templates = pages.filter((p) => p.isTemplate)
  const make = useAction(async () => {
    const start = from.startsWith('page:') ? { fromId: Number(from.slice(5)) } : from ? { template: from } : { content: { blocks: [{ id: 'wiki', kind: 'text', span: 3, text: '' }] } }
    const p = await api<Page>('POST', `/spaces/${ctx.space.id}/pages`, { kind: 'wiki', title, parentId, ...start })
    await Promise.all([ctx.reloadContents(), onMade()])
    onClose()
    navigate(wikiHref(ctx.space.slug, p.id, true))
  })
  return (
    <Dialog open title="New wiki page" onClose={() => { onClose(); if (initial) navigate(spaceHref(ctx.space.slug, '/wiki'), true) }}>
      <form className="stack" onSubmit={(e: FormEvent) => { e.preventDefault(); void make.run() }}>
        <Field label="Title" required maxLength={200} value={title} onChange={(e) => setTitle(e.target.value)} autoFocus />
        <div className="field">
          <label htmlFor="wiki-new-parent">Under</label>
          <select id="wiki-new-parent" value={parentId} onChange={(e) => setParentId(Number(e.target.value))}>
            <option value={0}>Top level</option>
            {pages.filter((p) => !p.isTemplate).map((p) => <option key={p.id} value={p.id}>{p.title}</option>)}
          </select>
        </div>
        <div className="field">
          <label htmlFor="wiki-new-template">Template</label>
          <select id="wiki-new-template" value={from} onChange={(e) => setFrom(e.target.value)}>
            <option value="">Blank</option>
            {BUILT_IN.map((t) => <option key={t.key} value={t.key}>{t.name}</option>)}
            {templates.map((t) => <option key={t.id} value={`page:${t.id}`}>{t.title}</option>)}
          </select>
        </div>
        <ErrorText error={make.error} />
        <div className="actions"><Button kind="primary" type="submit" busy={make.busy}>Create</Button></div>
      </form>
    </Dialog>
  )
}
