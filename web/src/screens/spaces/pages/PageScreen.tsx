// One page of a space (its home, a page or a news post), as SharePoint's
// modern pages: readers see the published version; editors see the latest
// and edit it in place (?edit=1): add blocks, set their width and
// settings, move and remove them, then save a draft (a minor version) or
// publish (a major one), or submit it for approval where the space asks
// for it. Version history, permissions and "make home page" are here too,
// and the comments under the page (comments.tsx).
import { offered } from '../../../lib/boot'
import { useCallback, useEffect, useRef, useState } from 'react'
import { api } from '../../../api/client'
import { Link, navigate, useSearch } from '../../../lib/router'
import { holdPage } from '../../../lib/stale'
import { see, useSeen } from '../../../lib/seen'
import { useUsable } from '../../../lib/usable'
import { Icon } from '../../../ui/icons'
import { AppSidebar } from '../../../ui/layout'
import { useLeaveGuard } from '../../../ui/leave'
import { NoAccess } from '../../../shell/noaccess'
import { ask, Badge, Button, Dialog, ErrorText, Field, IconButton, Loading, toast, useAction } from '../../../ui/ui'
import { SpacePermissionsDialog } from '../perms'
import { PublishDialog, mayPublish } from '../publish'
import { can, pageHref, spaceHref, type Block, type Page } from '../sapi'
import { SpacePage, type SpaceCtx } from '../SpacesScreen'
import { NotNow, refused, steady } from '../steady'
import { BlockSettings, blockKinds, blockName, BlockView, newBlock } from './blocks'
import { gone, PageChanged, pageChanged } from './changed'
import { PageComments } from './comments'
import { VersionsPanel } from './versions'
import './pages.css'

const when = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

export default function PageScreen({ ctx, pageId }: { ctx: SpaceCtx; pageId: number }) {
  const search = useSearch()
  const [page, setPage] = useSeen<Page | null>(`spaces:page:${pageId}`, null)
  // fresh: the page the server has answered for. Editing starts from that
  // answer, never from what the tab remembers.
  const [fresh, setFresh] = useState(0)
  const [error, setError] = useState<unknown>(null)
  const load = useCallback(async () => {
    if (!pageId) return
    try {
      setPage(await steady(() => api<Page>('GET', `/spaces/${ctx.space.id}/pages/${pageId}`)))
      setFresh(pageId)
      setError(null)
    } catch (e) {
      if (refused(e)) see(`spaces:page:${pageId}`, null)
      setError(e)
    }
  }, [ctx.space.id, pageId, setPage])
  useEffect(() => { void load() }, [load])
  useUsable(page !== null || !!error || !pageId)
  // A wiki page has its own screen.
  useEffect(() => {
    if (page?.kind === 'wiki') navigate(spaceHref(ctx.space.slug, `/wiki/${page.id}`), true)
  }, [page, ctx.space.slug])
  if (error && !refused(error)) return <NotNow retry={load} />
  if (error) return <NoAccess what="page"><Link href={spaceHref(ctx.space.slug)} className="btn btn-secondary">Home</Link></NoAccess>
  const editing = page && new URLSearchParams(search).get('edit') === '1' && can(page.level, 'edit')
  if (!page || (editing && fresh !== pageId)) return <Loading />
  return editing
    ? <PageEditor key={`e${page.id}`} ctx={ctx} page={page} onSaved={setPage} />
    : <PageView key={`v${page.id}`} ctx={ctx} page={page} onChanged={setPage} />
}

// here is a page's address; the space's home page lives at the space's.
const here = (p: Page, slug: string, edit = false) => `${p.isHome ? spaceHref(slug) : pageHref(slug, p.id)}${edit ? '?edit=1' : ''}`

// PageState shows where a page is: SharePoint's draft, waiting and
// published marks, the version and who changed it last.
function PageState({ page }: { page: Page }) {
  return (
    <div className="pg-state">
      {page.kind === 'news' && <Badge tone="accent">News</Badge>}
      {page.state === 'pending' && <Badge tone="warn">Waiting for approval</Badge>}
      {page.state === 'draft' && <Badge tone="warn">{page.published ? 'Draft' : 'Draft, not published'}</Badge>}
      {page.state === 'published' && page.level !== 'read' && <Badge tone="ok">Published</Badge>}
      <span className="muted">
        {page.level !== 'read' && `Version ${page.version} · `}
        {page.modifiedBy && `${page.modifiedBy} · `}
        {when.format(new Date(page.kind === 'news' && page.publishedAt ? page.publishedAt : page.modifiedAt))}
      </span>
    </div>
  )
}

function PageView({ ctx, page, onChanged }: { ctx: SpaceCtx; page: Page; onChanged: (p: Page) => void }) {
  const [versions, setVersions] = useState(false)
  const [perms, setPerms] = useState(false)
  const [webOpen, setWebOpen] = useState(false)
  const edit = can(page.level, 'edit')
  const full = can(page.level, 'full')
  const act = useAction(async (fn: () => Promise<unknown>) => { await fn() })
  const publish = () => act.run(async () => {
    const p = await api<Page>('POST', `/spaces/${ctx.space.id}/pages/${page.id}/publish`, {})
    onChanged(p)
    toast(p.state === 'pending' ? 'Submitted for approval' : 'Published')
  })
  const makeHome = () => act.run(async () => {
    await api('POST', `/spaces/${ctx.space.id}/pages/${page.id}/home`)
    await ctx.reloadSpace()
    toast('This is now the home page')
  })
  const del = () => act.run(async () => {
    if (!(await ask(`Delete ${page.title}?`, 'Delete page'))) return
    await api('DELETE', `/spaces/${ctx.space.id}/pages/${page.id}`)
    await ctx.reloadContents()
    navigate(spaceHref(ctx.space.slug, page.kind === 'news' ? '/news' : '/pages'))
  })
  const submitting = ctx.space.pageApproval && !full
  // The space's home, published, reads as the space itself: no "Home"
  // title and version line over it (the space header names it; editors
  // see the version in Version history). A draft or a page waiting for
  // approval still says so.
  const quiet = page.isHome && page.state === 'published'
  return (
    <SpacePage title={page.title} quiet={quiet} actions={edit && (
      <>
        <Button kind="primary" icon="pencil" onClick={() => navigate(here(page, ctx.space.slug, true))}>Edit</Button>
        {page.state === 'draft' && <Button icon="send" busy={act.busy} onClick={() => void publish()}>{submitting ? 'Submit for approval' : 'Publish'}</Button>}
        <IconButton icon="history" label="Version history" onClick={() => setVersions(true)} />
        {full && <IconButton icon="shield" label="Page permissions" onClick={() => setPerms(true)} />}
        {page.published && mayPublish(ctx.space, page.level) && <IconButton icon="globe" label="Publish to web" onClick={() => setWebOpen(true)} />}
        {full && !page.isHome && page.kind === 'page' && page.published && <IconButton icon="home" label="Make home page" onClick={() => void makeHome()} />}
        {!page.isHome && <IconButton icon="trash" label="Delete page" onClick={() => void del()} />}
      </>
    )}>
      {!quiet && <PageState page={page} />}
      {page.state === 'pending' && full && <p className="pg-note"><Link href="/spaces/approvals">Approvals</Link></p>}
      <ErrorText error={act.error} />
      <div className="pg-grid">
        {(page.content.blocks ?? []).map((b) => <div key={b.id} className={`pg-blk span-${b.span || 3} kind-${b.kind}`}><BlockView block={b} ctx={ctx} /></div>)}
      </div>
      {!page.isHome && <PageComments space={ctx.space.id} page={page.id} />}
      {versions && <VersionsPanel ctx={ctx} page={page} onClose={() => setVersions(false)}
        onRestored={(p) => { onChanged(p); setVersions(false); toast(`Restored as version ${p.version}`) }} />}
      <SpacePermissionsDialog open={perms} onClose={() => setPerms(false)} space={ctx.space.id} object={{ kind: 'page', id: page.id }} title={page.title} />
      <PublishDialog space={ctx.space} kind="page" pageId={page.id} title={page.title} open={webOpen} onClose={() => setWebOpen(false)} />
    </SpacePage>
  )
}

// PageEditor edits a page in place; nothing reaches the server until Save
// as draft or Publish.
function PageEditor({ ctx, page, onSaved }: { ctx: SpaceCtx; page: Page; onSaved: (p: Page) => void }) {
  const editor = useRef<HTMLDivElement>(null)
  const [opened] = useState(page)
  const original = opened.content.blocks ?? []
  const [title, setTitle] = useState(opened.title)
  const [blocks, setBlocks] = useState<Block[]>(original)
  const [selected, setSelected] = useState<string | null>(null)
  const [adding, setAdding] = useState<number | null>(null)
  // Only compare the contents of changed blocks while typing.
  const dirty = title !== opened.title || blocks.length !== original.length ||
    blocks.some((b, i) => b !== original[i] && JSON.stringify(b) !== JSON.stringify(original[i]))
  const question = 'Discard your changes to this page?'
  const leave = useLeaveGuard(dirty, here(page, ctx.space.slug), question)
  useEffect(() => (dirty ? holdPage(() => true, true) : undefined), [dirty])
  const submitting = ctx.space.pageApproval && !can(page.level, 'full')
  const base = `/spaces/${ctx.space.id}/pages/${page.id}`
  // The version the editor's page is made from: its own saves move it on
  // (a page saved whose publishing then failed).
  const version = useRef<string | undefined>(opened.version)
  const save = async (replace: boolean) => {
    if (!dirty) return page
    const p = await api<Page>('PUT', base, { title, content: { blocks }, version: replace ? undefined : version.current }).catch(gone)
    version.current = p.version
    return p
  }
  const saveDraft = useAction(async (replace?: unknown) => {
    const p = await save(replace === true)
    if (!editor.current) return
    onSaved(p)
    toast('Draft saved')
    leave.go(here(p, ctx.space.slug))
  })
  const publish = useAction(async (replace?: unknown) => {
    let p = await save(replace === true)
    if (p.state === 'draft') p = await api<Page>('POST', `${base}/publish`, {})
    if (!editor.current) return
    onSaved(p)
    toast(p.state === 'pending' ? 'Submitted for approval' : 'Published')
    leave.go(here(p, ctx.space.slug))
  })
  const discard = useAction(async () => {
    const p = await api<Page>('GET', base)
    if (!editor.current) return
    onSaved(p)
    leave.go(here(p, ctx.space.slug))
  })
  const changed = pageChanged(saveDraft.error) ? saveDraft : pageChanged(publish.error) ? publish : null
  const update = (b: Block) => setBlocks((bs) => bs.map((x) => (x.id === b.id ? b : x)))
  const move = (i: number, by: number) => setBlocks((bs) => {
    const out = [...bs]
    const [x] = out.splice(i, 1)
    out.splice(i + by, 0, x)
    return out
  })
  const remove = (id: string) => {
    setBlocks((bs) => bs.filter((b) => b.id !== id))
    if (selected === id) setSelected(null)
  }
  const add = (kind: Block['kind']) => {
    const b = newBlock(kind, ctx)
    setBlocks((bs) => {
      const out = [...bs]
      out.splice(adding ?? bs.length, 0, b)
      return out
    })
    setAdding(null)
    if (kind !== 'divider') setSelected(b.id)
  }
  const currentIndex = blocks.findIndex((b) => b.id === selected)
  const current = blocks[currentIndex]
  const busy = saveDraft.busy || publish.busy || discard.busy
  return (
    <SpacePage title={`Editing ${page.title}`} actions={
      <>
        <Button disabled={busy} onClick={() => void leave.cancel()}>Discard changes</Button>
        <Button busy={busy} onClick={() => void saveDraft.run()}>Save as draft</Button>
        <Button kind="primary" icon="send" busy={busy} onClick={() => void publish.run()}>{submitting ? 'Submit for approval' : 'Publish'}</Button>
      </>
    }>
      <div ref={editor} className="pg-edit-head">
        <Field label="Title" disabled={busy} required maxLength={200} value={title} onChange={(e) => setTitle(e.target.value)} />
      </div>
      {changed
        ? <PageChanged busy={busy} onReplace={() => void changed.run(true)} onDiscard={() => void discard.run()} />
        : <ErrorText error={saveDraft.error ?? publish.error} />}
      <ErrorText error={discard.error} />
      <div className="pg-grid editing" aria-busy={busy}>
        {blocks.map((b, i) => (
          <div key={b.id} className={`pg-blk span-${b.span || 3} kind-${b.kind}${selected === b.id ? ' selected' : ''}`}>
            <div className="pg-blk-bar" role="toolbar" aria-label={`Block ${i + 1}: ${blockName(b.kind)}`}>
              <span className="pg-blk-name">{blockName(b.kind)}</span>
              <select disabled={busy} aria-label={`Width of block ${i + 1}`} value={b.span || 3} onChange={(e) => update({ ...b, span: Number(e.target.value) })}>
                <option value={1}>One third</option><option value={2}>Two thirds</option><option value={3}>Full width</option>
              </select>
              <IconButton icon="arrowUp" label={`Move block ${i + 1} up`} disabled={busy || i === 0} onClick={() => move(i, -1)} />
              <IconButton icon="arrowDown" label={`Move block ${i + 1} down`} disabled={busy || i === blocks.length - 1} onClick={() => move(i, 1)} />
              {b.kind !== 'divider' && <IconButton icon="pencil" disabled={busy} label={`Edit block ${i + 1}`} onClick={() => setSelected(b.id)} />}
              <IconButton icon="trash" disabled={busy} label={`Remove block ${i + 1}`} onClick={() => remove(b.id)} />
            </div>
            <div className="pg-blk-body">
              {b.kind === 'text' && !b.text ? <p className="muted">Empty text</p> : <BlockView block={b} ctx={ctx} />}
            </div>
          </div>
        ))}
      </div>
      <div className="pg-add"><Button icon="plus" disabled={busy} onClick={() => setAdding(blocks.length)}>Add a block</Button></div>
      {current && (
        <AppSidebar title={blockName(current.kind)} label="Block settings" onClose={() => setSelected(null)}>
          <fieldset disabled={busy} className="stack pg-settings" aria-label={`Settings for block ${currentIndex + 1}`}>
            <BlockSettings block={current} ctx={ctx} onChange={update} />
          </fieldset>
        </AppSidebar>
      )}
      <Dialog open={adding !== null} title="Add a block" onClose={() => setAdding(null)}>
        <div className="pg-kinds">
          {blockKinds.filter((k) => k.kind === 'events' ? offered('calendar') : k.kind !== 'form' || offered('forms')).map((k) => (
            <button key={k.kind} type="button" onClick={() => add(k.kind)}><Icon name={k.icon} size={24} /><span>{k.name}</span></button>
          ))}
        </div>
      </Dialog>
    </SpacePage>
  )
}
