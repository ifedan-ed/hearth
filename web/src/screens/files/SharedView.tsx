// Files' Shared view, in three tabs as OneDrive's (docs/plans/
// sharing-and-sites.md, section 4): With you (what people share with you,
// by name or through a group or team, newest first, with who and when;
// on top what people on other servers offer, to accept or decline),
// By you (everything you share with people, with Remove) and Links (your
// public links and links sent by mail, with their downloads, end dates
// and Remove). Each tab is its own address (/files/shared, /by-you,
// /links), so Back and a bookmark land on the same tab.
import { useMemo } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { ago, endDate, when } from '../../lib/format'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { useTitle } from '../../lib/title'
import { Icon, type IconName } from '../../ui/icons'
import { NavToggle } from '../../ui/layout'
import { useRows } from '../../ui/find'
import { ask, Button, Empty, ErrorText, IconButton, Loading, toast, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { useFileMenu, useRowMenu, type FileMenu, type FileRef } from './filemenu'
import { basename, iconOf, kindOf, parent, routeOf } from './paths'
import { signature, usePlace } from './place'

type Incoming = Schemas['Incoming']
type Share = Schemas['Share']
type Remote = Schemas['RemoteShare']
export type SharedTab = 'with-you' | 'by-you' | 'links'

const tabs: [SharedTab, string, string][] = [
  ['with-you', 'With you', '/files/shared'],
  ['by-you', 'By you', '/files/shared/by-you'],
  ['links', 'Links', '/files/shared/links'],
]

// The role words, as the Sharing section's.
const roleName: Record<string, string> = { view: 'Can view', edit: 'Can edit', custom: 'Custom', upload: 'Upload only' }
const P = { update: 2, create: 4, delete: 8 }
function roleOf(s: Share): string {
  if (s.type === 'link' || s.type === 'email') {
    if (s.permissions === P.create) return 'upload'
    return s.permissions & P.update ? 'edit' : 'view'
  }
  const w = s.permissions & (P.update | P.create | P.delete)
  const all = s.isDir ? P.update | P.create | P.delete : P.update
  return w === 0 ? 'view' : w === all ? 'edit' : 'custom'
}

// tabOf reads the tab from the address's third part.
export function tabOf(seg: string | undefined): SharedTab {
  return seg === 'by-you' || seg === 'links' ? seg : 'with-you'
}

// guest: only With you (a guest shares nothing).
export function SharedView({ tab, guest = false }: { tab: SharedTab; guest?: boolean }) {
  useTitle('Shared')
  return (
    <div className="files-main shared-view">
      <div className="files-head"><NavToggle /><div className="crumbs"><span aria-current="page">Shared</span></div></div>
      <nav className="tabs shared-tabs" aria-label="Shared">
        {tabs.filter(([id]) => !guest || id === 'with-you').map(([id, label, href]) => (
          <Link key={id} href={href} className={tab === id ? 'active' : undefined} aria-current={tab === id ? 'page' : undefined}>{label}</Link>
        ))}
      </nav>
      {tab === 'with-you' ? <WithYou /> : <ByYou links={tab === 'links'} />}
    </div>
  )
}

// Row is one line of a tab: the item's icon, its name over a second line,
// when, and the row's buttons.
// stack: the row's action is a labelled button (Add to My files), which
// on a phone goes under the text instead of squeezing it (files.css).
// id marks the row for the tab's place (place.ts). href: where the
// item opens, its name a link there (a new tab opens it too); onOpen
// runs before a plain click goes there. file: what Files' own menu is
// about (filemenu.tsx), when the item has a place in one's tree.
// icon: instead of the kind's own, where the kind is not known.
function Row({ id, name, icon, isDir, mime, sub, at, href, onOpen, stack, menu, file, children }: {
  id: number; name: string; icon?: IconName; isDir: boolean; mime: string; sub: string; at: string; href?: string; onOpen?: () => void; stack?: boolean; menu: FileMenu; file?: FileRef; children?: React.ReactNode
}) {
  const ways = useRowMenu(menu, file ?? { name })
  return (
    <li {...(file && ways.props)} className={stack ? 'shared-row shared-row-stack' : 'shared-row'} data-place={id}>
      <span className={`ficon ${kindOf(mime, isDir)}`}><Icon name={icon ?? iconOf(mime, isDir)} /></span>
      <span className="shared-text">
        {href ? <Link className="shared-name" href={href} onClick={onOpen}>{name}</Link> : <span className="shared-name">{name}</span>}
        <span className="shared-sub">{sub}</span>
      </span>
      <span className="shared-when" title={when(at)}>{ago(at)}</span>
      {(children || file) && (
        <span className="shared-actions">
          {children}
          {file && <IconButton icon="more" label={`Actions for ${name}`} aria-haspopup="menu" onClick={(e) => { const b = e.currentTarget.getBoundingClientRect(); ways.show({ x: b.left, y: b.bottom + 4 }) }} />}
        </span>
      )}
    </li>
  )
}

// useTabPlace keeps a tab's place: coming back from an item opened in it
// (Back, an editor's back arrow) puts the tab where it was, the item's
// name focused (place.ts). ids: the rows' in order, null while loading.
function useTabPlace(ids: number[] | null) {
  const sig = useMemo(() => signature(ids ?? []), [ids])
  return usePlace({ list: 'view:' + location.pathname, sig, ready: ids !== null, version: ids })
}

// A file opens by id within the granted folder. This also handles a
// share at its own place under SHARED, before it is added to My files.
const hrefAt = (p: string, s: { isDir: boolean; fileId: number }) => (s.isDir ? routeOf(p)
  : `${routeOf(parent(p))}?open=${s.fileId}&name=${encodeURIComponent(basename(p))}`)

const openAt = (it: { path: string; isDir: boolean; id: number }) => navigate(hrefAt(it.path, { isDir: it.isDir, fileId: it.id }))

const sharedAt = (s: Incoming | Remote) => ('accepted' in s ? s.createdAt : s.sharedAt)
const placeOf = (s: Incoming | Remote) => ('accepted' in s ? -s.id : s.shareId)

// WithYou lists what reaches one. Something not in one's files (removed
// from them, or waiting because one adds shares by hand: Settings, Files)
// has Add to My files, which puts it
// at the top of one's files, where it opens and syncs, under a numbered
// name when something there has its own.
//
// What comes from another server is offered first (Accept, Decline); once
// accepted it is in one's files, and a row here with Leave share. Its row
// opens by its path (Browser opens a path that is a file), as its kind is
// known only to the other server. Its place mark is its id below zero,
// apart from the shares of this server.
function WithYou() {
  const { data, error, reload } = useData(async () => {
    const [here, there] = await Promise.all([
      api<Schemas['IncomingOutputBody']>('GET', '/shares/with-me'),
      api<Schemas['RemoteSharesOutputBody']>('GET', '/shares/remote'),
    ])
    return { shares: here.shares, remote: there.shares }
  })
  useUsable(data !== null || !!error)
  const offers = data?.remote.filter((r) => !r.accepted) ?? []
  // Both kinds in one list, newest first.
  const list = useMemo<(Incoming | Remote)[] | null>(() => data && [...data.shares, ...data.remote.filter((r) => r.accepted)]
    .sort((a, b) => Date.parse(sharedAt(b)) - Date.parse(sharedAt(a))), [data])
  const menu = useFileMenu(() => void reload(), openAt)
  const pages = useRows(list, (s) => ('accepted' in s ? `${s.path ? basename(s.path) : s.name} ${s.sender} ${s.owner}` : `${s.name} ${s.ownerName}`), 'Search Shared with you')
  const tabPlace = useTabPlace(useMemo(() => list && pages.rows.map(placeOf), [list, pages.rows]))
  const place = useAction(async (s: Incoming) => {
    const it = await api<Schemas['FileItem']>('POST', `/shares/${s.shareId}/place`)
    await reload()
    // A name one's own files already have is not shadowed: the share
    // arrives as "Team (2)", and the toast says so.
    toast(it.name === s.name ? `${it.name} added to My files` : `${s.name} added to My files as ${it.name}`, { label: 'Open', run: () => navigate(hrefAt(it.path, { isDir: it.isDir, fileId: it.id })) })
  })
  const answer = useAction(async (r: Remote, accept: boolean) => {
    await api('POST', `/shares/remote/${r.id}/${accept ? 'accept' : 'decline'}`)
    await reload()
    toast(accept ? `${r.name} added to My files` : `${r.name} declined`)
  })
  const leave = useAction(async (r: Remote) => {
    if (!(await ask(`Leave ${r.name}?`, 'Leave share'))) return
    await api('DELETE', `/shares/remote/${r.id}`)
    await reload()
  })
  if (error) return <NotNow error={error} retry={reload} />
  if (!list) return <Loading />
  if (!list.length && !offers.length) return <Empty icon="people" text="Nothing shared with you" />
  return (
    <>
      <ErrorText error={place.error ?? answer.error ?? leave.error} />
      {offers.length > 0 && (
        <ul className="shared-list shared-offers" aria-label="Offered from other servers">
          {offers.map((r) => (
            <Row key={r.id} id={-r.id} name={`${r.sender} shared ${r.name}`} icon="globe" isDir={false} mime="" at={r.createdAt} sub={r.owner} stack menu={menu}>
              <Button kind="primary" disabled={answer.busy} aria-label={`Accept ${r.name}`} onClick={() => void answer.run(r, true)}>Accept</Button>
              <Button disabled={answer.busy} aria-label={`Decline ${r.name}`} onClick={() => void answer.run(r, false)}>Decline</Button>
            </Row>
          ))}
        </ul>
      )}
      {pages.find}
      {list.length > 0 && <ul className="shared-list" aria-label="Shared with you">
        {pages.rows.map((s) => 'accepted' in s ? (
          <Row key={placeOf(s)} id={placeOf(s)} name={s.path ? basename(s.path) : s.name} icon="globe" isDir={false} mime="" at={s.createdAt}
            sub={s.sender === s.owner ? s.owner : `${s.sender} · ${s.owner}`} stack menu={menu}
            href={s.path ? routeOf(s.path) : undefined} onOpen={() => tabPlace.leave(placeOf(s))}>
            <Button disabled={leave.busy} aria-label={`Leave share ${s.name}`} onClick={() => void leave.run(s)}>Leave share</Button>
          </Row>
        ) : (
          <Row key={s.shareId} id={s.shareId} name={s.name} isDir={s.isDir} mime={s.mime} at={s.sharedAt}
            sub={`${s.ownerName} · ${roleName[s.role]}`} stack={!s.path}
            menu={menu} file={s.path || s.open ? { id: s.fileId, name: s.name, path: s.path || s.open } : undefined}
            href={s.path || s.open ? hrefAt(s.path || s.open!, s) : undefined} onOpen={() => tabPlace.leave(s.shareId)}>
            {!s.path && <Button icon="plus" busy={place.busy} onClick={() => void place.run(s)}>Add to My files</Button>}
          </Row>
        ))}
      </ul>}
      {pages.pager}
      {menu.element}
    </>
  )
}

// ByYou lists one's shares with people, or (links) one's public links and
// links sent by mail.
function ByYou({ links }: { links: boolean }) {
  const { data, error, reload } = useData(() => api<Schemas['SharesOutputBody']>('GET', '/shares/mine'))
  useUsable(data !== null || !!error)
  // The tab's rows: links (public and mailed) or shares with people.
  const list = useMemo(() => data?.shares.filter((s) => (s.type === 'link' || s.type === 'email') === links) ?? null, [data, links])
  const pages = useRows(list, (s) => `${s.name} ${s.withName} ${s.label ?? ''}`, links ? 'Search links' : 'Search Shared by you', { of: String(links) })
  const tabPlace = useTabPlace(useMemo(() => list && pages.rows.map((s) => s.id), [list, pages.rows]))
  const menu = useFileMenu(() => void reload(), openAt)
  const remove = useAction(async (s: Share) => {
    const what = s.type === 'link' ? 'Delete this link? It stops working at once.' : `Stop sharing ${s.name} with ${s.withName}?`
    if (!(await ask(what, s.type === 'link' ? 'Delete link' : 'Stop sharing'))) return
    await api('DELETE', `/shares/${s.id}`)
    toast(s.type === 'link' ? 'Link deleted' : 'Stopped sharing')
    await reload()
  })
  if (error) return <NotNow error={error} retry={reload} />
  if (!list) return <Loading />
  if (!list.length) return <Empty icon={links ? 'link' : 'people'} text={links ? 'No links' : 'Nothing shared by you'} />
  const subOf = (s: Share) => {
    const parts = [s.type === 'link' ? (s.label || 'Link') : s.type === 'email' ? `Mail to ${s.withName}` : s.withName, roleName[roleOf(s)]]
    if (links) parts.push(s.downloadLimit ? `${s.downloadCount} of ${s.downloadLimit} downloads` : `${s.downloadCount} downloads`)
    if (s.expiresAt) parts.push(`Ends ${endDate(s.expiresAt)}`)
    return parts.join(' · ')
  }
  return (
    <>
      <ErrorText error={remove.error} />
      {pages.find}
      <ul className="shared-list" aria-label={links ? 'Links' : 'Shared by you'}>
        {pages.rows.map((s) => (
          <Row key={s.id} id={s.id} name={s.name} isDir={s.isDir} mime="" at={s.createdAt} sub={subOf(s)} href={s.path ? hrefAt(s.path, s) : undefined} onOpen={() => tabPlace.leave(s.id)}
            menu={menu} file={s.path ? { id: s.fileId, name: s.name, path: s.path } : undefined}>
            {s.url && <IconButton icon="copy" label={`Copy link to ${s.name}`} onClick={() => {
              void navigator.clipboard?.writeText(s.url!).then(() => toast('Link copied'), () => {})
            }} />}
            <IconButton icon={s.type === 'link' ? 'trash' : 'x'} label={s.type === 'link' ? `Delete link to ${s.name}` : `Stop sharing ${s.name} with ${s.withName}`}
              onClick={() => void remove.run(s)} />
          </Row>
        ))}
      </ul>
      {pages.pager}
      {menu.element}
    </>
  )
}
