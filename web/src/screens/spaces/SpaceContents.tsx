// Space contents, as SharePoint's: every library, list and page of the
// space one may see, and the New menu that makes them (libraries and
// lists need full control; pages, news posts and wiki pages need edit).
// One New button with a menu, as Files' and SharePoint's: five buttons
// in a row took three rows of a phone before the contents.
import { useState, type FormEvent } from 'react'
import { api } from '../../api/client'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { RowMenu } from '../../ui/rowmenu'
import { Badge, Button, Dialog, ErrorText, Field, useAction } from '../../ui/ui'
import { can, libraryHref, listHref, pageHref, spaceHref, type Library, type ListInfo, type Page } from './sapi'
import { SpacePage, type SpaceCtx } from './SpacesScreen'

const when = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' })
const listTemplates = [
  { id: 'custom', name: 'Blank list' }, { id: 'tasks', name: 'Tasks' }, { id: 'issues', name: 'Issue tracker' },
  { id: 'links', name: 'Links' }, { id: 'contacts', name: 'Contacts' }, { id: 'events', name: 'Events' }, { id: 'form', name: 'Form' },
]
const pageKinds = { page: 'Page', news: 'News post', wiki: 'Wiki page' } as const

export default function SpaceContents({ ctx }: { ctx: SpaceCtx }) {
  const { space, contents } = ctx
  const [making, setMaking] = useState<'' | 'library' | 'list' | 'page' | 'news' | 'wiki'>('')
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  useUsable(true)
  const full = can(space.level, 'full')
  const edit = can(space.level, 'edit')
  return (
    <SpacePage title="Contents" actions={edit && (
      <Button kind="primary" icon="plus" aria-haspopup="menu"
        onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setMenu({ x: r.right - 220, y: r.bottom + 4 }) }}>New</Button>
    )}>
      {menu && (
        <RowMenu at={menu} close={() => setMenu(null)} actions={[
          { label: 'Page', icon: 'pageEdit', run: () => setMaking('page') },
          { label: 'News post', icon: 'news', run: () => setMaking('news') },
          { label: 'Wiki page', icon: 'wiki', run: () => setMaking('wiki') },
          { label: 'Document library', icon: 'library', run: () => setMaking('library'), hidden: !full },
          { label: 'List', icon: 'table', run: () => setMaking('list'), hidden: !full },
        ]} />
      )}
      <div className="space-table-wrap">
        <table className="space-table" aria-label="Contents">
          <thead><tr><th>Name</th><th>Type</th><th className="num">Items</th><th>Modified</th></tr></thead>
          <tbody>
            {contents.libraries.map((l) => (
              <tr key={`l${l.id}`}>
                <td><Link href={libraryHref(space.slug, l.id)} className="row"><Icon name="library" />{l.title}</Link></td>
                <td>Document library {l.unique && <Badge>Own permissions</Badge>}</td><td className="num" /><td>{when.format(new Date(l.createdAt))}</td>
              </tr>
            ))}
            {contents.lists.map((l) => (
              <tr key={`t${l.id}`}>
                <td><Link href={listHref(space.slug, l.id)} className="row"><Icon name={l.template === 'form' ? 'form' : 'table'} />{l.title}</Link></td>
                <td>List {l.unique && <Badge>Own permissions</Badge>}</td><td className="num">{l.items}</td><td>{when.format(new Date(l.createdAt))}</td>
              </tr>
            ))}
            {contents.pages.map((p) => (
              <tr key={`p${p.id}`}>
                <td><Link href={p.kind === 'wiki' ? spaceHref(space.slug, `/wiki/${p.id}`) : pageHref(space.slug, p.id)} className="row">
                  <Icon name={p.kind === 'news' ? 'news' : p.kind === 'wiki' ? 'wiki' : 'pageEdit'} />{p.title}</Link></td>
                <td>{pageKinds[p.kind]} {p.state !== 'published' && <Badge tone="warn">{p.state === 'pending' ? 'Waiting for approval' : 'Draft'}</Badge>}</td>
                <td className="num">{p.version}</td><td>{when.format(new Date(p.modifiedAt))}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <NewLibrary open={making === 'library'} ctx={ctx} onClose={() => setMaking('')} />
      <NewList open={making === 'list'} ctx={ctx} onClose={() => setMaking('')} />
      {(making === 'page' || making === 'news' || making === 'wiki') && <NewPage kind={making} ctx={ctx} onClose={() => setMaking('')} />}
    </SpacePage>
  )
}

function NewLibrary({ open, ctx, onClose }: { open: boolean; ctx: SpaceCtx; onClose: () => void }) {
  const [title, setTitle] = useState('')
  const [description, setDescription] = useState('')
  const make = useAction(async () => {
    const l = await api<Library>('POST', `/spaces/${ctx.space.id}/libraries`, { title, description, showInFiles: true })
    await ctx.reloadContents()
    onClose()
    navigate(libraryHref(ctx.space.slug, l.id))
  })
  return (
    <Dialog open={open} title="New document library" onClose={onClose}>
      <form className="stack" onSubmit={(e: FormEvent) => { e.preventDefault(); void make.run() }}>
        <Field label="Name" required maxLength={100} value={title} onChange={(e) => setTitle(e.target.value)} autoFocus />
        <Field label="Description" maxLength={1000} value={description} onChange={(e) => setDescription(e.target.value)} />
        <ErrorText error={make.error} />
        <div className="actions"><Button kind="primary" type="submit" busy={make.busy}>Create</Button></div>
      </form>
    </Dialog>
  )
}

function NewList({ open, ctx, onClose }: { open: boolean; ctx: SpaceCtx; onClose: () => void }) {
  const [title, setTitle] = useState('')
  const [template, setTemplate] = useState('custom')
  const make = useAction(async () => {
    const form = template === 'form'
    const l = await api<ListInfo>('POST', `/spaces/${ctx.space.id}/lists`, { title, template, allowSubmit: form, itemRead: form ? 'own' : 'all' })
    await ctx.reloadContents()
    onClose()
    navigate(listHref(ctx.space.slug, l.id))
  })
  return (
    <Dialog open={open} title="New list" onClose={onClose}>
      <form className="stack" onSubmit={(e: FormEvent) => { e.preventDefault(); void make.run() }}>
        <Field label="Name" required maxLength={100} value={title} onChange={(e) => setTitle(e.target.value)} autoFocus />
        <div className="field">
          <label htmlFor="list-template">Template</label>
          <select id="list-template" value={template} onChange={(e) => setTemplate(e.target.value)}>
            {listTemplates.map((t) => <option key={t.id} value={t.id}>{t.name}</option>)}
          </select>
        </div>
        <ErrorText error={make.error} />
        <div className="actions"><Button kind="primary" type="submit" busy={make.busy}>Create</Button></div>
      </form>
    </Dialog>
  )
}

// NewPage asks for a title, makes the page and opens it for editing.
export function NewPage({ kind, ctx, onClose, parentId }: { kind: 'page' | 'news' | 'wiki'; ctx: SpaceCtx; onClose: () => void; parentId?: number }) {
  const [title, setTitle] = useState('')
  const make = useAction(async () => {
    const p = await api<Page>('POST', `/spaces/${ctx.space.id}/pages`, { kind, title, parentId, content: { blocks: kind === 'wiki' ? [] : [{ id: 'b1', kind: 'text', span: 3, text: '' }] } })
    await ctx.reloadContents()
    onClose()
    navigate(kind === 'wiki' ? spaceHref(ctx.space.slug, `/wiki/${p.id}?edit=1`) : `${pageHref(ctx.space.slug, p.id)}?edit=1`)
  })
  return (
    <Dialog open title={`New ${pageKinds[kind].toLowerCase()}`} onClose={onClose}>
      <form className="stack" onSubmit={(e: FormEvent) => { e.preventDefault(); void make.run() }}>
        <Field label="Title" required maxLength={200} value={title} onChange={(e) => setTitle(e.target.value)} autoFocus />
        <ErrorText error={make.error} />
        <div className="actions"><Button kind="primary" type="submit" busy={make.busy}>Create</Button></div>
      </form>
    </Dialog>
  )
}
