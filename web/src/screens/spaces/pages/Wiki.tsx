// The space's wiki (Nextcloud's Collectives, inside Spaces): a tree of
// pages, each one Markdown with [[Title]] links to the others and the
// list of pages that link to it. Saving publishes at once (a new major
// version), as a wiki should; history and restore as for other pages.
import { useEffect, useMemo, useState, type FormEvent, type ReactNode } from 'react'
import { api, ApiError } from '../../../api/client'
import { useData } from '../../../lib/data'
import { Link, navigate, useSearch } from '../../../lib/router'
import { useUsable } from '../../../lib/usable'
import { ask, Button, Dialog, Empty, ErrorText, Field, IconButton, Loading, toast, useAction } from '../../../ui/ui'
import { SpacePermissionsDialog } from '../perms'
import { can, spaceHref, type Page, type PageInfo } from '../sapi'
import { SpacePage, type SpaceCtx } from '../SpacesScreen'
import { Markdown, wikiResolver } from '../../../ui/markdown'
import { VersionsPanel } from './versions'
import './pages.css'
import '../../../ui/shared.css'

const when = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })
const wikiHref = (slug: string, id: number, edit = false) => spaceHref(slug, `/wiki/${id}${edit ? '?edit=1' : ''}`)

// textOf is a wiki page's Markdown: its one text block.
const textOf = (p: Page) => p.content.blocks?.find((b) => b.kind === 'text')?.text ?? ''

export default function Wiki({ ctx, pageId }: { ctx: SpaceCtx; pageId: number }) {
  const { space } = ctx
  const search = new URLSearchParams(useSearch())
  const list = useData(() => api<{ pages: PageInfo[] }>('GET', `/spaces/${space.id}/pages?kind=wiki`))
  const pages = useMemo(() => list.data?.pages ?? [], [list.data])
  // With no page named, the first page at the top of the tree.
  const first = useMemo(() => [...pages].filter((p) => !p.parentId).sort((a, b) => a.title.localeCompare(b.title))[0], [pages])
  const id = pageId || first?.id || 0
  const [making, setMaking] = useState<{ title: string; parentId?: number } | null>(null)
  const asked = search.get('new')
  useEffect(() => {
    if (asked !== null) setMaking({ title: asked })
  }, [asked])
  useUsable(list.data !== null)
  const edit = can(space.level, 'edit')
  const tree = <WikiTree slug={space.slug} pages={pages} current={id} />
  return (
    <SpacePage title="Wiki" actions={edit && <Button kind="primary" icon="plus" onClick={() => setMaking({ title: '' })}>New wiki page</Button>} wide>
      {!list.data ? <Loading /> : pages.length === 0 ? <Empty icon="wiki" text="No wiki pages yet" /> : (
        <div className="wiki-layout">
          <nav className="wiki-tree" aria-label="Wiki pages">{tree}</nav>
          {id ? <WikiPage key={id} ctx={ctx} id={id} pages={pages} editing={search.get('edit') === '1'}
            onChanged={() => void list.reload()} onSubpage={(parentId) => setMaking({ title: '', parentId })} /> : null}
        </div>
      )}
      {making && <NewWikiPage ctx={ctx} title={making.title} parentId={making.parentId} pages={pages} onClose={() => setMaking(null)} />}
    </SpacePage>
  )
}

// WikiTree draws the pages nested under their parents, sorted by title.
function WikiTree({ slug, pages, current }: { slug: string; pages: PageInfo[]; current: number }) {
  const children = new Map<number, PageInfo[]>()
  for (const p of pages) {
    const k = p.parentId ?? 0
    children.set(k, [...(children.get(k) ?? []), p])
  }
  const level = (parent: number): ReactNode => {
    const kids = (children.get(parent) ?? []).sort((a, b) => a.title.localeCompare(b.title))
    if (kids.length === 0) return null
    return (
      <ul>
        {kids.map((p) => (
          <li key={p.id}>
            <Link href={wikiHref(slug, p.id)} aria-current={p.id === current ? 'page' : undefined} className={p.id === current ? 'active' : undefined}>{p.title}</Link>
            {level(p.id)}
          </li>
        ))}
      </ul>
    )
  }
  return level(0)
}

function WikiPage({ ctx, id, pages, editing, onChanged, onSubpage }: {
  ctx: SpaceCtx; id: number; pages: PageInfo[]; editing: boolean; onChanged: () => void; onSubpage: (parentId: number) => void
}) {
  const { space } = ctx
  const [page, setPage] = useState<Page | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [versions, setVersions] = useState(false)
  const [perms, setPerms] = useState(false)
  useEffect(() => {
    api<Page>('GET', `/spaces/${space.id}/pages/${id}`).then(setPage, setError)
  }, [space.id, id])
  const resolve = useMemo(() => wikiResolver(space.slug, pages), [space.slug, pages])
  const del = useAction(async () => {
    if (!page || !(await ask(`Delete ${page.title} and the pages under it?`, 'Delete page'))) return
    await api('DELETE', `/spaces/${space.id}/pages/${page.id}`)
    onChanged()
    navigate(spaceHref(space.slug, '/wiki'))
  })
  if (error) return <Empty icon="wiki" text={error instanceof ApiError && error.status === 404 ? 'Page not found' : 'The page could not be opened'} />
  if (!page) return <Loading />
  const edit = can(page.level, 'edit')
  if (editing && edit) return <WikiEditor ctx={ctx} page={page} pages={pages} onSaved={(p) => { setPage(p); onChanged() }} />
  return (
    <article className="wiki-page" aria-label={page.title}>
      <div className="wiki-head">
        <h3>{page.title}</h3>
        {edit && (
          <div className="space-page-actions">
            <Button kind="primary" icon="pencil" onClick={() => navigate(wikiHref(space.slug, page.id, true))}>Edit</Button>
            <IconButton icon="plus" label="New subpage" onClick={() => onSubpage(page.id)} />
            <IconButton icon="history" label="Version history" onClick={() => setVersions(true)} />
            {can(page.level, 'full') && <IconButton icon="shield" label="Page permissions" onClick={() => setPerms(true)} />}
            <IconButton icon="trash" label="Delete page" onClick={() => void del.run()} />
          </div>
        )}
      </div>
      <p className="muted pg-state">{page.modifiedBy && `${page.modifiedBy} · `}{when.format(new Date(page.modifiedAt))}{edit && ` · Version ${page.version}`}</p>
      <ErrorText error={del.error} />
      {textOf(page) ? <Markdown text={textOf(page)} wiki={resolve} /> : <p className="muted">Empty page</p>}
      {(page.backlinks ?? []).length > 0 && (
        <aside className="wiki-backlinks" aria-label="Linked from">
          <h4>Linked from</h4>
          <ul>{page.backlinks!.map((b) => <li key={b.id}><Link href={wikiHref(space.slug, b.id)}>{b.title}</Link></li>)}</ul>
        </aside>
      )}
      {versions && <VersionsPanel ctx={ctx} page={page} onClose={() => setVersions(false)}
        onRestored={(p) => { setPage(p); setVersions(false); onChanged(); toast(`Restored as version ${p.version}`) }} />}
      <SpacePermissionsDialog open={perms} onClose={() => setPerms(false)} space={space.id} object={{ kind: 'page', id: page.id }} title={page.title} />
    </article>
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

function WikiEditor({ ctx, page, pages, onSaved }: { ctx: SpaceCtx; page: Page; pages: PageInfo[]; onSaved: (p: Page) => void }) {
  const { space } = ctx
  const [title, setTitle] = useState(page.title)
  const [parentId, setParentId] = useState(page.parentId ?? 0)
  const [text, setText] = useState(textOf(page))
  const [preview, setPreview] = useState(false)
  const excluded = below(pages, page.id)
  const resolve = useMemo(() => wikiResolver(space.slug, pages), [space.slug, pages])
  const save = useAction(async () => {
    const p = await api<Page>('PUT', `/spaces/${space.id}/pages/${page.id}`, { title, parentId, content: { blocks: [{ id: 'wiki', kind: 'text', span: 3, text }] } })
    onSaved(p)
    toast('Saved')
    navigate(wikiHref(space.slug, p.id), true)
  })
  const cancel = async () => {
    if ((text !== textOf(page) || title !== page.title) && !(await ask('Your changes will be lost.', 'Discard changes'))) return
    navigate(wikiHref(space.slug, page.id), true)
  }
  return (
    <form className="wiki-page stack" onSubmit={(e: FormEvent) => { e.preventDefault(); void save.run() }}>
      <div className="field-row wiki-edit-row">
        <Field label="Title" required maxLength={200} value={title} onChange={(e) => setTitle(e.target.value)} className="grow" />
        <div className="field">
          <label htmlFor="wiki-parent">Under</label>
          <select id="wiki-parent" value={parentId} onChange={(e) => setParentId(Number(e.target.value))}>
            <option value={0}>Top level</option>
            {pages.filter((p) => !excluded.has(p.id)).map((p) => <option key={p.id} value={p.id}>{p.title}</option>)}
          </select>
        </div>
      </div>
      <div className="segmented" role="tablist" aria-label="Editor">
        <button type="button" role="tab" aria-selected={!preview} onClick={() => setPreview(false)}>Write</button>
        <button type="button" role="tab" aria-selected={preview} onClick={() => setPreview(true)}>Preview</button>
      </div>
      {preview
        ? <div className="wiki-preview"><Markdown text={text} wiki={resolve} /></div>
        : <textarea aria-label="Text" className="space-textarea mono wiki-text" rows={18} value={text} onChange={(e) => setText(e.target.value)} />}
      <ErrorText error={save.error} />
      <div className="actions">
        <Button type="button" onClick={() => void cancel()}>Cancel</Button>
        <Button kind="primary" type="submit" busy={save.busy}>Save</Button>
      </div>
    </form>
  )
}

// NewWikiPage makes a wiki page (under a parent, or with a title a
// [[link]] asked for) and opens it in the editor.
function NewWikiPage({ ctx, title: initial, parentId: parent, pages, onClose }: {
  ctx: SpaceCtx; title: string; parentId?: number; pages: PageInfo[]; onClose: () => void
}) {
  const [title, setTitle] = useState(initial)
  const [parentId, setParentId] = useState(parent ?? 0)
  const make = useAction(async () => {
    const p = await api<Page>('POST', `/spaces/${ctx.space.id}/pages`, { kind: 'wiki', title, parentId, content: { blocks: [{ id: 'wiki', kind: 'text', span: 3, text: '' }] } })
    await ctx.reloadContents()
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
            {pages.map((p) => <option key={p.id} value={p.id}>{p.title}</option>)}
          </select>
        </div>
        <ErrorText error={make.error} />
        <div className="actions"><Button kind="primary" type="submit" busy={make.busy}>Create</Button></div>
      </form>
    </Dialog>
  )
}
