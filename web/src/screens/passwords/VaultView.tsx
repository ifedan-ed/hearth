// The unlocked vault in Hearth's frame: the navigation (all items,
// favourites, types, folders, organisations and their collections,
// trash), the list with its instant search, and the open item or editor
// beside it. Addresses: /passwords/<view>[/item/<id> | /edit/<id> |
// /new/<type>], and the pages /passwords/generator, /settings, /org/<id>.
import { useRef, useState } from 'react'
import { wordsOf } from '../../api/client'
import { Link, navigate } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { AppFrame, AppNavigation, NavCaption, NavItem, NavSettings, NavToggle } from '../../ui/layout'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { useScrollWindow } from '../../ui/scrollwindow'
import { ask, Button, Dialog, Empty, ErrorText, Field, IconButton, toast, useAction } from '../../ui/ui'
import { closePanel } from '../../ui/leave'
import { blankItem, subtitle, TYPE_NAMES, type CipherType, type Item } from './bw/model'
import { search } from './bw/search'
import type { Vault } from './bw/vault'
import { GeneratorPage } from './Generator'
import { ItemEditor } from './ItemEditor'
import { ItemView, mayEdit } from './ItemView'
import { OrgPage } from './OrgPage'
import { copy, ItemPicture, TYPE_ICON } from './parts'
import { changed, lock } from './session'
import { SettingsPage } from './SettingsPage'

const TYPES: { slug: string; type: CipherType; plural: string }[] = [
  { slug: 'login', type: 1, plural: 'Logins' },
  { slug: 'card', type: 3, plural: 'Cards' },
  { slug: 'identity', type: 4, plural: 'Identities' },
  { slug: 'note', type: 2, plural: 'Secure notes' },
  { slug: 'ssh', type: 5, plural: 'SSH keys' },
  { slug: 'bank', type: 6, plural: 'Bank accounts' },
  { slug: 'licence', type: 7, plural: 'Driving licences' },
  { slug: 'passport', type: 8, plural: 'Passports' },
]
// Kinds made here; the others come from Bitwarden's apps, and show among
// the types when there are any.
const MADE_HERE = TYPES.filter((t) => t.type <= 4)

// Route is what an address under /passwords shows.
type Route = {
  // The list's filter, as its address part ('' for all items).
  view: string
  page: 'list' | 'generator' | 'settings' | 'org'
  pane: { kind: 'item' | 'edit'; id: string } | { kind: 'new'; type: CipherType } | null
  orgId?: string
}

export function parseRoute(path: string): Route {
  const rest = path.replace(/^\/passwords\/?/, '')
  if (rest === 'generator') return { view: '', page: 'generator', pane: null }
  if (rest === 'settings') return { view: '', page: 'settings', pane: null }
  const org = /^org\/([^/]+)$/.exec(rest)
  if (org) return { view: '', page: 'org', pane: null, orgId: org[1] }
  const m = /^(.*?)\/?(item|edit|new)\/([^/]+)$/.exec(rest)
  if (!m) return { view: rest, page: 'list', pane: null }
  if (m[2] === 'new') return { view: m[1], page: 'list', pane: { kind: 'new', type: (TYPES.find((t) => t.slug === m[3])?.type ?? 1) } }
  return { view: m[1], page: 'list', pane: { kind: m[2] as 'item' | 'edit', id: m[3] } }
}

const at = (view: string, tail = '') => '/passwords' + (view ? `/${view}` : '') + (tail ? `/${tail}` : '')

export function VaultView({ vault: v, path }: { vault: Vault; path: string }) {
  const r = parseRoute(path)
  const [term, setTerm] = useState('')
  const editing = useRef('')
  const leaving = useRef<() => Promise<boolean> | true>(() => true)
  const [dialog, setDialog] = useState<null | { kind: 'folder'; id?: string; name: string } | { kind: 'org' }>(null)
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; actions: MenuAction[] } | null>(null)

  const live = v.items.filter((i) => !i.deletedDate)
  const trash = v.items.filter((i) => i.deletedDate)
  // Filtering and searching a few thousand items in memory takes well
  // under a frame; nothing to keep between renders.
  const { title, items, place } = filterFor(r.view, v, live, trash)
  const shown = search(items, term)

  const names = new Set(v.folders.map((f) => f.name))
  const nested = (name: string) => names.has(name.slice(0, Math.max(0, name.lastIndexOf('/'))))

  const nav = (
    <AppNavigation label="Passwords"
      top={<NewButton onPick={async (t) => { if (await leaving.current()) navigate(at(r.view, `new/${TYPES.find((x) => x.type === t)!.slug}`)) }} />}
      footer={<>
        <NavItem name="Generator" icon="dice" href="/passwords/generator" active={r.page === 'generator'} />
        <NavItem name="Lock" icon="lock" onClick={() => { lock(); navigate('/passwords') }} />
        <NavSettings name="Passwords settings" href="/passwords/settings" active={r.page === 'settings'} />
      </>}>
      <NavItem name="All items" icon="vault" href="/passwords" active={r.page === 'list' && r.view === ''} count={live.length} />
      <NavItem name="Favourites" icon="star" href="/passwords/favourites" active={r.view === 'favourites'} count={live.filter((i) => i.favorite).length} />
      <NavCaption title="Types" />
      {TYPES.filter((t) => t.type <= 4 || live.some((i) => i.type === t.type)).map((t) => (
        <NavItem key={t.slug} name={t.plural} icon={TYPE_ICON[t.type]} href={`/passwords/type/${t.slug}`} active={r.view === `type/${t.slug}`}
          count={live.filter((i) => i.type === t.type).length} />
      ))}
      <NavCaption title="Folders" action={<IconButton icon="plus" label="New folder" onClick={() => setDialog({ kind: 'folder', name: '' })} />} />
      {v.folders.map((f) => (
        // Bitwarden nests folders by name ("Bank/Cards"): drawn as a tree,
        // each under its parent (they sort together by name); one whose
        // parent is not there keeps its whole name.
        <NavItem key={f.id} name={nested(f.name) ? f.name.split('/').pop() : f.name} icon="folder" title={f.name}
          className={nested(f.name) ? `pw-nav-depth-${Math.min(3, f.name.split('/').length - 1)}` : undefined} href={`/passwords/folder/${f.id}`} active={r.view === `folder/${f.id}`}
          count={live.filter((i) => i.folderId === f.id).length}
          actions={<IconButton icon="more" label={`Folder ${f.name}`} onClick={(e) => {
            const b = (e.currentTarget as HTMLElement).getBoundingClientRect()
            setMenu({ at: { x: b.right, y: b.bottom }, actions: [
              { label: 'Rename', icon: 'pencil', run: () => setDialog({ kind: 'folder', id: f.id, name: f.name }) },
              { label: 'Delete folder', icon: 'trash', danger: true, run: () => void deleteFolder(v, f.id, f.name, r.view) },
            ] })
          }} />} />
      ))}
      <NavItem name="No folder" icon="folder" dim href="/passwords/folder/none" active={r.view === 'folder/none'}
        count={live.filter((i) => !i.folderId && !i.orgId).length} />
      <NavCaption title="Organisations" action={<IconButton icon="plus" label="New organisation" onClick={() => setDialog({ kind: 'org' })} />} />
      {v.orgs.map((o) => (
        <div key={o.id} className="pw-org-group">
          <NavItem name={o.name} icon="users" href={`/passwords/org/${o.id}`} active={r.page === 'org' && r.orgId === o.id} />
          {v.collections.filter((c) => c.orgId === o.id).map((c) => (
            <NavItem key={c.id} name={c.name} icon="folderInput" className="pw-nav-collection" href={`/passwords/collection/${c.id}`}
              active={r.view === `collection/${c.id}`} count={live.filter((i) => i.collectionIds.includes(c.id)).length} />
          ))}
        </div>
      ))}
      <NavItem name="Trash" icon="trash" href="/passwords/trash" active={r.view === 'trash'} count={trash.length || undefined} />
    </AppNavigation>
  )

  if (r.page !== 'list') {
    return (
      <AppFrame navigation={nav} className="pw">
        {r.page === 'generator' && <GeneratorPage />}
        {r.page === 'settings' && <SettingsPage vault={v} />}
        {/* Keyed: one organisation's members are never another's. */}
        {r.page === 'org' && <OrgPage key={r.orgId} vault={v} orgId={r.orgId!} />}
        {menu && <RowMenu at={menu.at} actions={menu.actions} close={() => setMenu(null)} />}
        <Dialogs vault={v} dialog={dialog} close={() => setDialog(null)} />
      </AppFrame>
    )
  }

  const open = r.pane && r.pane.kind !== 'new' ? v.items.find((i) => i.id === (r.pane as { id: string }).id) : undefined
  // An editor already open stays when the right, or the item, goes: what
  // is typed in it is not thrown away.
  editing.current = open && r.pane?.kind === 'edit' && (mayEdit(open) || editing.current === open.id) ? open.id : ''
  const pane = r.pane?.kind === 'new'
    ? <ItemEditor key={`new-${r.pane.type}`} vault={v} item={blankItem(r.pane.type, place)} leaving={leaving} to={(it) => at(r.view, it ? `item/${it.id}` : '')} />
    : open && editing.current
      ? <ItemEditor key={`edit-${open.id}`} vault={v} item={open} leaving={leaving} to={(it) => at(r.view, `item/${(it ?? open).id}`)} />
      : open
        ? <ItemView key={open.id} vault={v} item={open} onEdit={() => navigate(at(r.view, `edit/${open.id}`))} onClose={() => closePanel(at(r.view))} />
        : null

  return (
    <AppFrame navigation={nav} className={`pw${pane ? ' has-pane' : ''}`}>
      <div className="pw-body">
        <section className="pw-list-col" aria-label={title}>
          <div className="pw-list-head">
            <NavToggle />
            <div className="search-field">
              <Icon name="search" size={18} />
              <input type="search" value={term} onChange={(e) => setTerm(e.target.value)} placeholder={`Search ${title.toLowerCase()}`} aria-label="Search the vault" />
            </div>
          </div>
          <div className="pw-list-title"><h1>{title}</h1><span className="muted">{shown.length}</span></div>
          {v.damaged > 0 && <p className="pw-warn" role="status">{v.damaged} item{v.damaged === 1 ? '' : 's'} could not be decrypted</p>}
          {shown.length === 0
            ? <div className="pw-empty"><Empty icon={r.view === 'trash' ? 'trash' : 'vault'} text={term ? 'Nothing matches' : r.view === 'trash' ? 'Trash is empty' : 'No items'} /></div>
            : <ItemList items={shown} selected={open?.id} view={r.view} />}
        </section>
        {/* Keyed: what opens starts at its top. */}
        {pane && <section key={path} className="pw-pane">{pane}</section>}
      </div>
      {menu && <RowMenu at={menu.at} actions={menu.actions} close={() => setMenu(null)} />}
      <Dialogs vault={v} dialog={dialog} close={() => setDialog(null)} />
    </AppFrame>
  )
}

// filterFor is the list's title, its items and where a new item goes.
function filterFor(view: string, v: Vault, live: Item[], trash: Item[]) {
  const t = TYPES.find((x) => view === `type/${x.slug}`)
  if (t) return { title: t.plural, items: live.filter((i) => i.type === t.type), place: {} }
  if (view === 'favourites') return { title: 'Favourites', items: live.filter((i) => i.favorite), place: {} }
  if (view === 'trash') return { title: 'Trash', items: trash, place: {} }
  if (view === 'folder/none') return { title: 'No folder', items: live.filter((i) => !i.folderId && !i.orgId), place: {} }
  if (view.startsWith('folder/')) {
    const f = v.folders.find((x) => `folder/${x.id}` === view)
    return { title: f?.name ?? 'Folder', items: live.filter((i) => f && i.folderId === f.id), place: { folderId: f?.id } }
  }
  if (view.startsWith('collection/')) {
    const c = v.collections.find((x) => `collection/${x.id}` === view)
    return { title: c?.name ?? 'Collection', items: live.filter((i) => c && i.collectionIds.includes(c.id)), place: { orgId: c?.orgId, collectionIds: c ? [c.id] : [] } }
  }
  return { title: 'All items', items: live, place: {} }
}

const ROW = 56

function ItemList({ items, selected, view }: { items: Item[]; selected?: string; view: string }) {
  const box = useRef<HTMLDivElement>(null)
  const w = useScrollWindow(box, items.length, ROW)
  return (
    <div ref={box} className="pw-list" role="list" aria-label="Items">
      <div style={{ height: w.padTop }} />
      {items.slice(w.start, w.end).map((it) => (
        <div key={it.id} role="listitem" className={`pw-item${it.id === selected ? ' active' : ''}`}>
          <Link href={at(view, `item/${it.id}`)} className="pw-item-link" aria-current={it.id === selected ? 'true' : undefined}>
            <ItemPicture item={it} />
            <span className="pw-item-text">
              <span className="pw-item-name">{it.name}{it.favorite && <span className="pw-fav"><Icon name="star" size={14} filled label="Favourite" /></span>}</span>
              <span className="pw-item-sub">{subtitle(it) || TYPE_NAMES[it.type]}</span>
            </span>
            {it.orgId && <span className="pw-shared"><Icon name="users" size={16} label="Shared" /></span>}
          </Link>
          {it.login && !it.deletedDate && (
            <span className="pw-item-quick">
              {it.login.username && <IconButton icon="user" label={`Copy user name of ${it.name}`} onClick={() => void copy(it.login!.username, 'User name')} />}
              {it.login.password && it.viewPassword && <IconButton icon="key" label={`Copy password of ${it.name}`} onClick={() => void copy(it.login!.password, 'Password')} />}
            </span>
          )}
        </div>
      ))}
      <div style={{ height: w.padBottom }} />
    </div>
  )
}

function NewButton({ onPick }: { onPick: (t: CipherType) => unknown }) {
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  return (
    <>
      <Button kind="primary" icon="plus" className="nav-new" onClick={(e) => {
        const b = (e.currentTarget as HTMLElement).getBoundingClientRect()
        setMenu({ x: b.left, y: b.bottom + 4 })
      }}>New item</Button>
      {menu && <RowMenu at={menu} close={() => setMenu(null)} actions={MADE_HERE.map((t) => ({ label: TYPE_NAMES[t.type], icon: TYPE_ICON[t.type], run: () => onPick(t.type) }))} />}
    </>
  )
}

async function deleteFolder(v: Vault, id: string, name: string, view: string) {
  if (!(await ask(`The items in "${name}" stay, without a folder.`, 'Delete folder'))) return
  try {
    await v.deleteFolder(id)
  } catch (e) {
    return toast(wordsOf(e))
  }
  changed()
  if (view === `folder/${id}`) navigate('/passwords')
}

function Dialogs({ vault: v, dialog, close }: { vault: Vault; dialog: null | { kind: 'folder'; id?: string; name: string } | { kind: 'org' }; close: () => void }) {
  return (
    <>
      <Dialog open={dialog?.kind === 'folder'} title={dialog?.kind === 'folder' && dialog.id ? 'Rename folder' : 'New folder'} onClose={close}>
        {dialog?.kind === 'folder' && <FolderForm vault={v} id={dialog.id} name={dialog.name} close={close} />}
      </Dialog>
      <Dialog open={dialog?.kind === 'org'} title="New organisation" onClose={close}>
        {dialog?.kind === 'org' && <OrgForm vault={v} close={close} />}
      </Dialog>
    </>
  )
}

function FolderForm({ vault: v, id, name: start, close }: { vault: Vault; id?: string; name: string; close: () => void }) {
  const [name, setName] = useState(start)
  const act = useAction(async () => {
    await v.saveFolder({ id, name })
    changed()
    close()
  })
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); if (name.trim()) void act.run() }}>
      <Field label="Name" value={name} onChange={(e) => setName(e.target.value)} autoFocus maxLength={200} />
      <ErrorText error={act.error} />
      <div className="actions"><Button type="button" onClick={close}>Cancel</Button><Button kind="primary" type="submit" busy={act.busy} disabled={!name.trim()}>Save</Button></div>
    </form>
  )
}

function OrgForm({ vault: v, close }: { vault: Vault; close: () => void }) {
  const [name, setName] = useState('')
  const [coll, setColl] = useState('Shared')
  const act = useAction(async () => {
    await v.createOrg(name, coll)
    changed()
    close()
    const made = v.orgs.find((o) => o.name === name.trim())
    if (made) navigate(`/passwords/org/${made.id}`)
  })
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); if (name.trim() && coll.trim()) void act.run() }}>
      <Field label="Name" value={name} onChange={(e) => setName(e.target.value)} autoFocus maxLength={50} />
      <Field label="First collection" value={coll} onChange={(e) => setColl(e.target.value)} maxLength={200} />
      <ErrorText error={act.error} />
      <div className="actions"><Button type="button" onClick={close}>Cancel</Button><Button kind="primary" type="submit" busy={act.busy} disabled={!name.trim() || !coll.trim()}>Create</Button></div>
    </form>
  )
}
