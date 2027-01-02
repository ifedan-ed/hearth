// The Sharing section of a file's details: everyone who reaches the item
// and why (the owner, its own shares, the shares of folders above it, a
// team folder's teams), adding people, the links with their access,
// expiry and password, and the internal link. Laid out as OneDrive's and
// Google Drive's sharing: one role per person (Can view, Can edit; may
// share on under More), a link's access in one choice, its rarer options
// folded away, never a column of single rights
// (docs/plans/sharing-and-sites.md, section 3). Everything shown that
// someone wrote (names, labels, notes) goes in as text, never as HTML.
import { useEffect, useId, useState, type ReactNode } from 'react'
import { api, ApiError, type Schemas } from '../../api/client'
import { addMember, groups, person, removeMember } from '../../crypt/e2ee'
import { KeysGate } from '../../crypt/Keys'
import { currentBoot } from '../../lib/boot'
import { endDay as day } from '../../lib/format'
import { RecipientSearch, type Recipient } from '../../people/RecipientSearch'
import { EndDate } from '../../ui/enddate'
import { Icon } from '../../ui/icons'
import { Copy } from '../../ui/copy'
import { ask, Avatar, Button, ErrorText, Field, IconButton, toast, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { ItemAction } from './ItemAction'
import './sharing.css'

// The node the details pane shows (the Files API's item).
type Item = Schemas['FileItem']
type Share = Schemas['Share']
type Access = Schemas['Access']

// Permission bits, as the server's (files.Perm).
const P = { read: 1, update: 2, create: 4, delete: 8, share: 16 } as const
const has = (p: number, bit: number) => (p & bit) === bit
// The bits that make up "edit": changing a file, and in a folder also
// adding and deleting what is in it.
const WRITE = P.update | P.create | P.delete
const editBits = (isDir: boolean) => (isDir ? WRITE : P.update)

// Rights is what one person or group may do, as the list shows it:
// viewing, editing, or a mix of single rights left from before the roles
// ("Custom", until someone picks a role).
type Rights = 'view' | 'edit' | 'custom'
function rightsOf(perms: number, isDir: boolean): Rights {
  const w = perms & WRITE
  if (w === 0) return 'view'
  return w === editBits(isDir) ? 'edit' : 'custom'
}
// The role words, one list for people and links (the server's
// shares.Role* names).
const roleName: Record<Access['role'], string> = { owner: 'Owner', view: 'Can view', edit: 'Can edit', manage: 'Can manage', custom: 'Custom', upload: 'Upload only' }

// why says where a row's access comes from, under its name. Who shared
// a folder above is named only when it is not the owner (a reshare).
function why(a: Access, owner: string): string {
  switch (a.reason) {
    case 'shared': return a.mine ? 'Shared by you' : `Shared by ${a.by}`
    case 'inherited': return `Through ${a.via}${a.by && a.by !== owner ? `, shared by ${a.mine ? 'you' : a.by}` : ''}`
    case 'space': return `Through the space ${a.via}`
    default: return ''
  }
}
const kindName: Partial<Record<Access['kind'], string>> = { group: 'Group', team: 'Team', team_admins: 'Team owners and admins', email: 'Mail', remote: 'Other server', link: 'Link' }
// sub is a row's second line: what kind of who, and why they have access.
const sub = (a: Access, owner: string) => [a.guest ? 'Guest' : kindName[a.kind], why(a, owner)].filter(Boolean).join(' · ')

// A link's access: what someone holding it may do.
type LinkAccess = 'view' | 'edit' | 'upload'
function linkAccessOf(perms: number): LinkAccess {
  if (perms === P.create) return 'upload'
  return has(perms, P.update) ? 'edit' : 'view'
}
function linkPerms(a: LinkAccess, isDir: boolean): number {
  if (a === 'upload') return P.create
  return a === 'edit' ? P.read | editBits(isDir) : P.read
}

// SharingSection is the section as the Files module registers it.
export function SharingSection({ item }: { item: Item }) {
  return <Sharing node={item} />
}

export function Sharing({ node }: { node: Item }) {
  // An end-to-end folder is shared by wrapping its key for each person,
  // which needs one's own keys unlocked; anything inside one is shared
  // only with the folder.
  if (node.crypt?.mode === 'e2ee') {
    if (!node.crypt.own) return <p className="muted">This is inside an end-to-end encrypted folder: share the whole folder instead.</p>
    return <KeysGate why="Sharing an end-to-end folder uses your keys.">{() => <SharingList node={node} e2ee />}</KeysGate>
  }
  return <SharingList node={node} e2ee={false} />
}

function SharingList({ node, e2ee }: { node: Item; e2ee: boolean }) {
  const [shares, setShares] = useState<Share[] | null>(null)
  const [access, setAccess] = useState<Access[] | null>(null)
  // A notebook or a section: its links give viewing only (the server's
  // rule, shares/notebooklinks.go), so they offer no other access.
  const [viewOnlyLinks, setViewOnlyLinks] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const canShare = has(node.permissions, P.share)
  // The organisation's sharing policy (O5): what is offered here; the
  // server judges every share and link by itself.
  const policy = currentBoot()?.sharing
  const q = `path=${encodeURIComponent(node.path)}`

  // The shares (what one may change) and who has access (what is shown)
  // come together, in parallel.
  const load = async () => {
    try {
      const [r, a] = await Promise.all([
        api<Schemas['SharesOutputBody']>('GET', `/shares?${q}`),
        api<Schemas['AccessOutputBody']>('GET', `/shares/access?${q}`),
      ])
      setShares(r.shares)
      setViewOnlyLinks(!!r.linksViewOnly)
      setAccess(a.access)
      setError(null)
    } catch (e) {
      setError(e)
    }
  }
  // After a change the reasons are read again (a new row, a role moved).
  const reloadAccess = () => api<Schemas['AccessOutputBody']>('GET', `/shares/access?${q}`).then((a) => setAccess(a.access), () => {})
  useEffect(() => {
    setShares(null)
    setAccess(null)
    void load()
    // A different node: start over.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [node.path])

  const create = async (body: Schemas['ShareBody']) => {
    setError(null)
    let s: Share | null = null
    try {
      s = await api<Share>('POST', '/shares', { ...body, path: node.path })
      if (e2ee) {
        // Their keys, or no share. The sharer compares the fingerprint
        // with what the other person's Settings show.
        const p = await person(s.with)
        if (!(await ask(`Share the encrypted folder with ${s.withName}? Their key fingerprint: ${groups(p.fingerprint)}`, 'Share', false))) {
          await api('DELETE', `/shares/${s.id}`)
          return null
        }
        await addMember(node.path, p, has(s.permissions, P.update))
      }
      setShares((xs) => [...(xs ?? []), s!])
      void reloadAccess()
      return s
    } catch (e) {
      // The key could not be given: the share goes again.
      if (s && e2ee) await api('DELETE', `/shares/${s.id}`).catch(() => {})
      setError(e)
      return null
    }
  }
  const link = useAction(() => create({ type: 'link', permissions: P.read }))
  // Answers whether the server took the change; the error is shown here.
  const update = async (s: Share, body: Schemas['ShareBody']) => {
    setError(null)
    // Optimistic for what is shown as is (permissions, switches): it
    // changes at once, and goes back if the server refuses.
    const guess: Share = { ...s }
    if (body.permissions !== undefined) guess.permissions = body.permissions
    if (body.hideDownload !== undefined) guess.hideDownload = body.hideDownload
    setShares((xs) => xs?.map((x) => (x.id === s.id ? guess : x)) ?? null)
    try {
      if (e2ee && has(guess.permissions, P.update) !== has(s.permissions, P.update)) {
        // Whether they may sign the folder's metadata goes with the share;
        // first, so that a failure leaves the share as it is shown and the
        // change can be made again.
        await addMember(node.path, await person(s.with), has(guess.permissions, P.update))
      }
      const next = await api<Share>('PATCH', `/shares/${s.id}`, body)
      setShares((xs) => xs?.map((x) => (x.id === s.id ? next : x)) ?? null)
      void reloadAccess()
      return true
    } catch (e) {
      setShares((xs) => xs?.map((x) => (x.id === s.id ? s : x)) ?? null)
      setError(e)
      return false
    }
  }
  const remove = async (s: Share) => {
    const prev = shares
    // Optimistic: it goes at once, and comes back if the server refuses.
    setShares((xs) => xs?.filter((x) => x.id !== s.id) ?? null)
    setAccess((xs) => xs?.filter((x) => x.shareId !== s.id || x.reason !== 'shared') ?? null)
    try {
      // A new folder key for what is written from now on, for those left.
      // First: should it fail, they are still listed and it can be tried
      // again; with the share ended, they no longer would be.
      if (e2ee && s.type === 'user') await removeMember(node.path, s.with)
      await api('DELETE', `/shares/${s.id}`)
      // Those they had shared it on to lost it too.
      void reloadAccess()
    } catch (e) {
      setShares(prev)
      void reloadAccess()
      setError(e)
    }
  }

  const byId = new Map((shares ?? []).map((x) => [x.id, x]))
  // People are every row but this item's own links, which are cards
  // below; a link of a folder above is a row like any other reason.
  const people = (access ?? []).filter((a) => !(a.reason === 'shared' && (a.kind === 'link' || a.kind === 'email')))
  // A share by mail is a link too, made for one address (the API, the
  // Copilot): it is a card like the others, so it can be ended here.
  const links = (shares ?? []).filter((s) => s.type === 'link' || s.type === 'email')
  const owner = (access ?? []).find((a) => a.reason === 'owner')?.name ?? ''
  return (
    <div className="sharing">
      {canShare && <ShareSearch onPick={create} peopleOnly={e2ee} policy={policy} />}
      <ErrorText error={shares && access && error} />
      {shares === null || access === null ? error ? <NotNow error={error} retry={load} /> : <div className="share-skeleton" aria-busy="true" /> : (
        <>
          <ul className="share-list" aria-label="People with access">
            {people.map((a, i) => {
              // Shares one may change: one's own, and on one's own file also
              // those others made (the server lists no other).
              const own = a.reason === 'shared' ? byId.get(a.shareId ?? 0) : undefined
              return own
                ? <PersonRow key={`s${own.id}`} share={own} access={a} owner={owner} node={node} onUpdate={update} onRemove={remove} />
                : <AccessRow key={`${a.reason}${a.shareId ?? ''}${a.kind}${a.id ?? ''}${i}`} access={a} owner={owner} />
            })}
          </ul>
          {canShare && !e2ee && !policy?.noLinks && (
            <section className="share-links" aria-label="Links">
              <div className="share-links-head">
                <h4>Links</h4>
                {!policy?.linkPassword && <Button icon="link" busy={link.busy} onClick={(e) => { if (e.detail < 2) void link.run() }}>Create link</Button>}
              </div>
              {/* The organisation's policy asks a password of every link
                  (O5; the server refuses one without). */}
              {policy?.linkPassword && <NewLinkWithPassword onCreate={(password) => create({ type: 'link', permissions: P.read, password })} />}
              {links.map((s) => <LinkCard key={s.id} share={s} node={node} viewOnly={viewOnlyLinks} onUpdate={update} onRemove={remove} />)}
            </section>
          )}
        </>
      )}
      {!e2ee && <div className="share-send"><ItemAction id="talk-send" item={node} text onDone={() => void load()} /></div>}
      <div className="share-internal">
        <span className="share-internal-label">Internal link</span>
        <Copy value={`${location.origin}/files/id/${node.id}`} label="Internal link" />
      </div>
    </div>
  )
}

// ShareSearch shares with whoever is picked from the people picker:
// people, groups and teams by id, an address typed in full by mail or
// federation (an end-to-end folder: people only).
function ShareSearch({ onPick, peopleOnly, policy }: { onPick: (b: Schemas['ShareBody']) => Promise<Share | null>; peopleOnly: boolean; policy?: Schemas['Sharing'] }) {
  const pick = async (r: Recipient) => {
    const body: Schemas['ShareBody'] = r.kind === 'guest' ? { type: 'guest', with: r.address }
      : r.kind === 'remote' ? { type: 'remote', with: r.address }
      : { type: r.kind as 'user' | 'group' | 'team', withId: r.id }
    const s = await onPick({ permissions: P.read, ...body })
    if (s) toast(s.withGuest ? 'Shared, and mailed' : 'Shared')
    return !!s
  }
  // An address makes a guest (or is the account with it); a link sent by
  // mail is under a link's More.
  return <RecipientSearch label="Share with" placeholder="Name, email or name@server" kinds={peopleOnly ? ['user'] : (['user', 'group', 'team', 'guest', 'remote'] as const).filter((k) => !(k === 'guest' && policy?.noGuests) && !(k === 'remote' && policy?.noFederation))} onPick={pick} />
}

// NewLinkWithPassword makes a link with its password at once, for an
// organisation whose policy asks one of every link.
function NewLinkWithPassword({ onCreate }: { onCreate: (password: string) => Promise<Share | null> }) {
  const [pw, setPw] = useState('')
  const act = useAction(async () => { if (await onCreate(pw)) setPw('') })
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); void act.run() }}>
      <Field label="Link password" type="password" autoComplete="new-password" value={pw} onChange={(e) => setPw(e.target.value)} required maxLength={200} />
      <div className="actions"><Button type="submit" icon="link" busy={act.busy}>Create link</Button></div>
    </form>
  )
}

// Toggle is a small labelled tick box, for the finer rights and options.
function Toggle({ label, on, onChange, disabled }: { label: string; on: boolean; onChange: (v: boolean) => void; disabled?: boolean }) {
  return (
    <label className="share-toggle">
      <input type="checkbox" checked={on} disabled={disabled} onChange={(e) => onChange(e.target.checked)} />
      <span>{label}</span>
    </label>
  )
}

// More is a fold for a row's rarer options: closed, only its button.
function More({ label, children }: { label: string; children: ReactNode }) {
  const [open, setOpen] = useState(false)
  const id = useId()
  return (
    <>
      <IconButton icon="tune" label={label} aria-expanded={open} aria-controls={id} onClick={() => setOpen(!open)} />
      <div id={id} className="share-more" hidden={!open}>{open && children}</div>
    </>
  )
}

type CardProps = { share: Share; node: Item; onUpdate: (s: Share, b: Schemas['ShareBody']) => Promise<boolean>; onRemove: (s: Share) => Promise<void> }

// Who is the picture of a row: a person's initials, or a mark for a
// link, a group or a team.
function Who({ a }: { a: Access }) {
  if (a.kind === 'link') return <span className="share-link-icon"><Icon name="globe" size={18} /></span>
  return <Avatar name={a.name || a.kind} size={32} />
}

// AccessRow is a row one does not change here: the owner, a share someone
// else made of a file that is not one's own, a share of a folder above, a space's people, groups and
// teams.
function AccessRow({ access: a, owner }: { access: Access; owner: string }) {
  const name = a.kind === 'link' ? (a.name ? `Link: ${a.name}` : 'Anyone with the link') : a.name
  return (
    <li className="share-item">
      <Who a={a} />
      <span className="share-item-text">
        <span className="share-item-name">{name}</span>
        {sub(a, owner) && <span className="muted small">{sub(a, owner)}</span>}
      </span>
      <span className="share-rights-text">{roleName[a.role]}</span>
    </li>
  )
}

// PersonRow is one of this item's own shares that the viewer may change: who,
// why, their role in one list, and under More whether they may share it
// on.
function PersonRow({ share: s, access: a, owner, node, onUpdate, onRemove }: CardProps & { access: Access; owner: string }) {
  const mine = node.permissions
  const rights = rightsOf(s.permissions, node.isDir)
  // The role keeps sharing on as it was, and gives only what the sharer
  // has themselves.
  const setRights = (r: Rights) => void onUpdate(s, { permissions: (s.permissions & ~WRITE) | (r === 'edit' ? editBits(node.isDir) & mine : 0) })
  return (
    <li className="share-item">
      <Who a={a} />
      <span className="share-item-text">
        <span className="share-item-name">{s.withName}</span>
        <span className="muted small">{sub(a, owner)}</span>
      </span>
      <span className="share-item-controls">
        <select className="share-rights" aria-label={`Role of ${s.withName}`} value={rights} onChange={(e) => setRights(e.target.value as Rights)}>
          <option value="view">{roleName.view}</option>
          <option value="edit" disabled={!has(mine, P.update)}>{roleName.edit}</option>
          {rights === 'custom' && <option value="custom" disabled>{roleName.custom}</option>}
        </select>
        {s.type !== 'remote' && (
          <More label={`More for ${s.withName}`}>
            <div className="share-perms">
              <Toggle label="May share on" on={has(s.permissions, P.share)} onChange={(v) => void onUpdate(s, { permissions: v ? s.permissions | P.share : s.permissions & ~P.share })} />
            </div>
          </More>
        )}
      </span>
      <IconButton icon="x" label={`Stop sharing with ${s.withName}`} onClick={() => void onRemove(s)} />
    </li>
  )
}

// LinkCard is one public link: its address with Copy, its access, expiry
// and password in view, and its rarer options (hiding the download, a
// download limit, a label, sending it by mail) under More.
function LinkCard({ share: s, node, viewOnly, onUpdate, onRemove }: CardProps & { viewOnly: boolean }) {
  const [pw, setPw] = useState('')
  const [editingPw, setEditingPw] = useState(false)
  const access = linkAccessOf(s.permissions)
  const name = s.label || (s.type === 'email' ? `Mail to ${s.withName}` : 'Link')
  const row = (label: string, control: ReactNode) => (
    <div className="share-option-row"><span>{label}</span>{control}</div>
  )
  const removeLink = async () => {
    if (await ask('Delete this link? It stops working at once.', 'Delete link')) await onRemove(s)
  }
  return (
    <article className="share-link" aria-label={name}>
      <div className="share-link-top">
        <span className="share-link-icon"><Icon name="link" size={18} /></span>
        <span className="share-item-text">
          <span className="share-item-name">{name}</span>
          <span className="muted small">{s.downloadLimit ? `${s.downloadCount} of ${s.downloadLimit} downloads` : `${s.downloadCount} downloads`}</span>
        </span>
        <More label={`More options for ${name}`}>
          <div className="share-link-options">
            {access !== 'upload' && row('Hide download', <Toggle label="Hide download" on={s.hideDownload} onChange={(v) => void onUpdate(s, { hideDownload: v })} />)}
            {access !== 'upload' && row('Download limit', (
              <input type="number" min={0} max={100000} aria-label="Download limit" placeholder="None" defaultValue={s.downloadLimit ?? ''}
                onBlur={(e) => { const n = Number(e.target.value || 0); if (n !== (s.downloadLimit ?? 0)) void onUpdate(s, { downloadLimit: n }) }} />
            ))}
            {row('Label', (
              <input type="text" aria-label="Link label" maxLength={100} defaultValue={s.label}
                onBlur={(e) => { if (e.target.value !== s.label) void onUpdate(s, { label: e.target.value }) }} />
            ))}
            {s.type === 'link' && s.url && <MailLink share={s} />}
          </div>
        </More>
        <IconButton icon="trash" label="Delete link" onClick={() => void removeLink()} />
      </div>
      {s.url && <Copy value={s.url} label="Link address" />}
      <div className="share-link-options">
        {row('Access', viewOnly ? <span className="share-fixed">{roleName.view}</span> : (
          <select aria-label="Link access" value={access} onChange={(e) => void onUpdate(s, { permissions: linkPerms(e.target.value as LinkAccess, node.isDir) })}>
            <option value="view">{roleName.view}</option>
            {has(node.permissions, P.update) && <option value="edit">{roleName.edit}</option>}
            {node.isDir && <option value="upload">{roleName.upload}</option>}
          </select>
        ))}
        {row('Expires', (
          <span className="share-inline">
            <EndDate label="Expiry date" value={day(s.expiresAt)} min={day(new Date(Date.now() + 864e5).toISOString())}
              onSave={(expiresAt) => void onUpdate(s, { expiresAt })} />
            {s.expiresAt && <IconButton icon="x" label="No expiry" onClick={() => void onUpdate(s, { expiresAt: 'none' })} />}
          </span>
        ))}
        {row('Password', editingPw ? (
          <form className="share-inline" onSubmit={(e) => { e.preventDefault(); void onUpdate(s, { password: pw }).then((ok) => { if (ok) { setPw(''); setEditingPw(false); toast('Password set') } }) }}>
            <input type="password" aria-label="New link password" autoComplete="new-password" autoFocus value={pw} onChange={(e) => setPw(e.target.value)} required maxLength={200} />
            <Button type="submit" kind="primary">Set</Button>
          </form>
        ) : (
          <span className="share-inline">
            {s.hasPassword && <span className="badge badge-ok">On</span>}
            <Button onClick={() => setEditingPw(true)}>{s.hasPassword ? 'Change' : 'Add'}</Button>
            {s.hasPassword && <Button kind="ghost" onClick={() => void onUpdate(s, { password: '' })}>Remove</Button>}
          </span>
        ))}
      </div>
    </article>
  )
}

// MailLink mails this link's own address, so what is set on the link holds
// for whoever gets it.
function MailLink({ share: s }: { share: Share }) {
  const [open, setOpen] = useState(false)
  const [to, setTo] = useState('')
  const send = async () => {
    try {
      await api('POST', `/shares/${s.id}/mail`, { to })
      toast('Mail sent')
      setTo('')
      setOpen(false)
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Not sent')
    }
  }
  if (!open) return <Button kind="ghost" className="share-mail" icon="mail" onClick={() => setOpen(true)}>Send link by mail</Button>
  return (
    <form className="share-inline share-mail" onSubmit={(e) => { e.preventDefault(); void send() }}>
      <input type="email" required aria-label="Mail address" placeholder="name@example.org" value={to} onChange={(e) => setTo(e.target.value)} />
      <Button type="submit" kind="primary">Send</Button>
    </form>
  )
}
