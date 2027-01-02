// An organisation: sharing as Bitwarden does it. Its members (Hearth
// people who have a vault, added one by one or a whole team at once),
// their role and which collections each may use (edit, view, or view
// without passwords); its collections; renaming, leaving and deleting it.
// Adding someone wraps the organisation's key for their public key here.
import { useEffect, useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { navigate } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { NoAccess } from '../../shell/noaccess'
import { Avatar, Badge, Button, Dialog, ErrorText, Field, IconButton, Page, ask, toast, useAction } from '../../ui/ui'
import { ORG_ADMIN, ORG_MANAGER, ORG_OWNER, ORG_USER } from './bw/model'
import type { Access, Member, Vault } from './bw/vault'
import { current, deriveFor } from './session'
import '../../ui/shared.css'

const ROLES = [
  { value: ORG_USER, label: 'User' },
  { value: ORG_MANAGER, label: 'Manager' },
  { value: ORG_ADMIN, label: 'Admin' },
  { value: ORG_OWNER, label: 'Owner' },
]
const roleName = (t: number) => ROLES.find((r) => r.value === t)?.label ?? 'User'

// A collection's access in one word, both ways.
type Level = 'edit' | 'view' | 'viewNoPasswords'
const levelOf = (a: Access): Level => (!a.readOnly ? 'edit' : a.hidePasswords ? 'viewNoPasswords' : 'view')
const accessOf = (id: string, l: Level): Access => ({ id, readOnly: l !== 'edit', hidePasswords: l === 'viewNoPasswords', manage: false })
const LEVELS: { value: Level; label: string }[] = [
  { value: 'edit', label: 'Can edit' },
  { value: 'view', label: 'Can view' },
  { value: 'viewNoPasswords', label: 'Can view, not passwords' },
]

type Person = { id: number; username: string; displayName: string; email: string }

export function OrgPage({ vault: v, orgId }: { vault: Vault; orgId: string }) {
  const org = v.orgs.find((o) => o.id === orgId)
  const [members, setMembers] = useState<Member[] | null>(null)
  const [tab, setTab] = useState<'members' | 'collections'>('members')
  const [dialog, setDialog] = useState<null | 'add' | 'rename' | 'delete' | { member: Member } | { collection?: string; name: string }>(null)
  const manage = org?.type === ORG_OWNER || org?.type === ORG_ADMIN
  // Vaultwarden tells a User nothing of the members, and a Manager only
  // with every collection: they see the collections alone.
  const load = useAction(async () => {
    if (manage) setMembers(await v.members(orgId))
    else if (org?.type === ORG_MANAGER) setMembers(await v.members(orgId).catch(() => null))
  })
  const act = useAction(async (f: () => Promise<unknown>) => f())
  useEffect(() => { void load.run() }, [orgId])
  if (!org) return <NoAccess what="organisation" />
  const colls = v.collections.filter((c) => c.orgId === orgId)
  const listed = manage || !!members
  const at = listed ? tab : 'collections'

  return (
    <Page title={org.name} action={manage ? <Button icon="pencil" onClick={() => setDialog('rename')}>Rename</Button> : undefined}>
      <div className="pw-page pw-org">
        <div className="tabs" role="tablist">
          {listed && <button role="tab" aria-selected={at === 'members'} onClick={() => setTab('members')}>Members</button>}
          <button role="tab" aria-selected={at === 'collections'} onClick={() => setTab('collections')}>Collections</button>
        </div>
        <ErrorText error={load.error || act.error} />
        {at === 'members' && (
          <>
            {manage && <div className="pw-org-actions"><Button kind="primary" icon="userPlus" onClick={() => setDialog('add')}>Add people</Button></div>}
            <ul className="pw-members">
              {(members ?? []).map((m) => (
                <li key={m.id} className="pw-member">
                  <Avatar name={m.name || m.email} size={36} />
                  <div className="pw-member-text">
                    <span className="pw-member-name">{m.name || m.email}{m.userId === v.userId && <span className="muted"> (you)</span>}</span>
                    <span className="muted pw-member-sub">{m.email}</span>
                  </div>
                  <Badge tone={m.type === ORG_OWNER ? 'accent' : 'neutral'}>{roleName(m.type)}</Badge>
                  {m.status !== 2 && <Badge tone="warn">Waiting</Badge>}
                  {manage && m.userId !== v.userId && <IconButton icon="pencil" label={`Change ${m.name || m.email}`} onClick={() => setDialog({ member: m })} />}
                </li>
              ))}
            </ul>
          </>
        )}
        {at === 'collections' && (
          <>
            {manage && <div className="pw-org-actions"><Button kind="primary" icon="plus" onClick={() => setDialog({ name: '' })}>New collection</Button></div>}
            <ul className="pw-members">
              {colls.map((c) => (
                <li key={c.id} className="pw-member">
                  <span className="pw-pic" style={{ width: 36, height: 36 }} aria-hidden><Icon name="folderInput" size={20} /></span>
                  <div className="pw-member-text">
                    <span className="pw-member-name">{c.name}</span>
                    <span className="muted pw-member-sub">{v.items.filter((i) => !i.deletedDate && i.collectionIds.includes(c.id)).length} items</span>
                  </div>
                  {manage && <IconButton icon="pencil" label={`Rename ${c.name}`} onClick={() => setDialog({ collection: c.id, name: c.name })} />}
                  {manage && <IconButton icon="trash" label={`Delete ${c.name}`} onClick={() => void act.run(async () => {
                    if (await ask(`"${c.name}" and the items only it holds are deleted for everyone.`, 'Delete collection')) await v.deleteCollection(orgId, c.id)
                  })} />}
                </li>
              ))}
            </ul>
          </>
        )}
        <div className="pw-danger">
          {org.type !== ORG_OWNER && <Button kind="danger" icon="logout" busy={act.busy} onClick={() => void act.run(async () => {
            if (!(await ask(`You lose access to "${org.name}" and its items.`, 'Leave organisation'))) return
            await v.leaveOrg(org)
            navigate('/passwords')
          })}>Leave organisation</Button>}
          {org.type === ORG_OWNER && <Button kind="danger" icon="trash" onClick={() => setDialog('delete')}>Delete organisation</Button>}
        </div>
      </div>

      <Dialog open={dialog === 'add'} title="Add people" onClose={() => setDialog(null)} wide>
        {dialog === 'add' && <AddPeople vault={v} orgId={orgId} members={members ?? []} close={() => { setDialog(null); void load.run() }} />}
      </Dialog>
      <Dialog open={!!dialog && typeof dialog === 'object' && 'member' in dialog} title="Member" onClose={() => setDialog(null)}>
        {dialog && typeof dialog === 'object' && 'member' in dialog && <EditMember vault={v} orgId={orgId} member={dialog.member} close={() => { setDialog(null); void load.run() }} />}
      </Dialog>
      <Dialog open={!!dialog && typeof dialog === 'object' && 'name' in dialog} title={dialog && typeof dialog === 'object' && 'collection' in dialog && dialog.collection ? 'Rename collection' : 'New collection'} onClose={() => setDialog(null)}>
        {dialog && typeof dialog === 'object' && 'name' in dialog && <CollectionForm vault={v} orgId={orgId} id={dialog.collection} name={dialog.name} close={() => setDialog(null)} />}
      </Dialog>
      <Dialog open={dialog === 'rename'} title="Rename organisation" onClose={() => setDialog(null)}>
        {dialog === 'rename' && <NameForm value={org.name} save={(n) => v.renameOrg(org, n)} close={() => setDialog(null)} />}
      </Dialog>
      <Dialog open={dialog === 'delete'} title="Delete organisation" onClose={() => setDialog(null)}>
        {dialog === 'delete' && <DeleteOrg vault={v} orgId={orgId} close={() => setDialog(null)} />}
      </Dialog>
    </Page>
  )
}

function AccessPicker({ vault: v, orgId, value, onChange }: { vault: Vault; orgId: string; value: Access[]; onChange: (a: Access[]) => void }) {
  const colls = v.collections.filter((c) => c.orgId === orgId)
  return (
    <fieldset className="pw-access">
      <legend>Collections</legend>
      {colls.map((c) => {
        const a = value.find((x) => x.id === c.id)
        return (
          <div key={c.id} className="pw-access-row">
            <label className="check-row">
              <input type="checkbox" checked={!!a} onChange={(e) => onChange(e.target.checked ? [...value, accessOf(c.id, 'edit')] : value.filter((x) => x.id !== c.id))} />
              {c.name}
            </label>
            <select aria-label={`Access to ${c.name}`} value={a ? levelOf(a) : 'edit'} disabled={!a}
              onChange={(e) => onChange(value.map((x) => (x.id === c.id ? accessOf(c.id, e.target.value as Level) : x)))}>
              {LEVELS.map((l) => <option key={l.value} value={l.value}>{l.label}</option>)}
            </select>
          </div>
        )
      })}
    </fieldset>
  )
}

// AddPeople finds Hearth people who have a vault (by name, or a whole
// team), and adds them with a role and collections.
function AddPeople({ vault: v, orgId, members, close }: { vault: Vault; orgId: string; members: Member[]; close: () => void }) {
  const [q, setQ] = useState('')
  const [found, setFound] = useState<Person[]>([])
  const [picked, setPicked] = useState<Person[]>([])
  const [teams, setTeams] = useState<Schemas['Team'][]>([])
  const [role, setRole] = useState(ORG_USER)
  const [access, setAccess] = useState<Access[]>(() => v.collections.filter((c) => c.orgId === orgId).slice(0, 1).map((c) => accessOf(c.id, 'edit')))
  const inOrg = new Set(members.map((m) => m.email.toLowerCase()))
  const mine = current().state?.email
  useEffect(() => {
    void api<Schemas['TeamsOutputBody']>('GET', '/teams').then((r) => setTeams(r.teams ?? []), () => setTeams([]))
  }, [])
  useEffect(() => {
    if (!q.trim()) return setFound([])
    const t = setTimeout(() => void api<{ people: Person[] }>('GET', `/passwords/people?q=${encodeURIComponent(q.trim())}`).then((r) => setFound(r.people), () => setFound([])), 200)
    return () => clearTimeout(t)
  }, [q])
  const add = (ps: Person[]) => setPicked((cur) => [...cur, ...ps.filter((p) => !cur.some((c) => c.id === p.id) && !inOrg.has(p.email) && p.email !== mine)])
  const team = useAction(async (id: number) => add((await api<{ people: Person[] }>('GET', `/passwords/teams/${id}`)).people))
  const act = useAction(async () => {
    await v.addMembers(orgId, picked.map((p) => p.email), role, access)
    toast(picked.length === 1 ? 'Added' : `${picked.length} added`)
    close()
  })
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); if (picked.length) void act.run() }}>
      <Field label="Find people" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Name or user name" autoFocus />
      {found.length > 0 && (
        <ul className="pw-found">
          {found.filter((p) => p.email !== mine).map((p) => (
            <li key={p.id}>
              <button type="button" disabled={inOrg.has(p.email) || picked.some((x) => x.id === p.id)} onClick={() => { add([p]); setQ('') }}>
                <Avatar name={p.displayName || p.username} size={28} /><span>{p.displayName || p.username}</span><span className="muted">{p.username}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
      {q.trim() && found.length === 0 && <p className="muted">Nobody with a vault matches</p>}
      {teams.length > 0 && (
        <div className="pw-team-pick">
          <span className="muted">Whole team</span>
          {teams.map((t) => (
            <Button key={t.id} type="button" kind="ghost" icon="users" onClick={() => void team.run(t.id)}>{t.name}</Button>
          ))}
        </div>
      )}
      {picked.length > 0 && (
        <div className="pw-chips">
          {picked.map((p) => (
            <span key={p.id} className="chip">{p.displayName || p.username}
              <button type="button" aria-label={`Remove ${p.displayName || p.username}`} onClick={() => setPicked(picked.filter((x) => x.id !== p.id))}>×</button>
            </span>
          ))}
        </div>
      )}
      <div className="field">
        <label htmlFor="pw-role">Role</label>
        <select id="pw-role" value={role} onChange={(e) => setRole(Number(e.target.value))}>
          {ROLES.map((r) => <option key={r.value} value={r.value}>{r.label}</option>)}
        </select>
      </div>
      {role !== ORG_OWNER && role !== ORG_ADMIN && <AccessPicker vault={v} orgId={orgId} value={access} onChange={setAccess} />}
      <ErrorText error={act.error || team.error} />
      <div className="actions"><Button type="button" onClick={close}>Cancel</Button><Button kind="primary" type="submit" busy={act.busy} disabled={!picked.length}>Add</Button></div>
    </form>
  )
}

function EditMember({ vault: v, orgId, member: m, close }: { vault: Vault; orgId: string; member: Member; close: () => void }) {
  const [role, setRole] = useState(m.type)
  const [access, setAccess] = useState<Access[]>(m.collections)
  const save = useAction(async () => {
    await v.editMember(orgId, m, role, access)
    close()
  })
  const remove = useAction(async () => {
    if (!(await ask(`${m.name || m.email} loses access to this organisation.`, 'Remove'))) return
    await v.removeMember(orgId, m)
    close()
  })
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); void save.run() }}>
      <p><strong>{m.name || m.email}</strong><br /><span className="muted">{m.email}</span></p>
      <div className="field">
        <label htmlFor="pw-member-role">Role</label>
        <select id="pw-member-role" value={role} onChange={(e) => setRole(Number(e.target.value))}>
          {ROLES.map((r) => <option key={r.value} value={r.value}>{r.label}</option>)}
        </select>
      </div>
      {role !== ORG_OWNER && role !== ORG_ADMIN && <AccessPicker vault={v} orgId={orgId} value={access} onChange={setAccess} />}
      <ErrorText error={save.error || remove.error} />
      <div className="actions">
        <Button type="button" kind="danger" busy={remove.busy} onClick={() => void remove.run()}>Remove</Button>
        <span className="pw-spacer" />
        <Button type="button" onClick={close}>Cancel</Button>
        <Button kind="primary" type="submit" busy={save.busy}>Save</Button>
      </div>
    </form>
  )
}

// CollectionForm makes or renames a collection, keeping who has it.
function CollectionForm({ vault: v, orgId, id, name: start, close }: { vault: Vault; orgId: string; id?: string; name: string; close: () => void }) {
  const [name, setName] = useState(start)
  const act = useAction(async () => {
    const users = id ? ((await v.collectionDetails(orgId)).find((c) => c.id === id)?.users ?? []) : []
    await v.saveCollection(orgId, { id, name }, users)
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

function NameForm({ value, save, close }: { value: string; save: (name: string) => Promise<void>; close: () => void }) {
  const [name, setName] = useState(value)
  const act = useAction(async () => {
    await save(name)
    close()
  })
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); if (name.trim()) void act.run() }}>
      <Field label="Name" value={name} onChange={(e) => setName(e.target.value)} autoFocus maxLength={50} />
      <ErrorText error={act.error} />
      <div className="actions"><Button type="button" onClick={close}>Cancel</Button><Button kind="primary" type="submit" busy={act.busy} disabled={!name.trim()}>Save</Button></div>
    </form>
  )
}

// DeleteOrg asks for the vault password: the server checks its hash.
function DeleteOrg({ vault: v, orgId, close }: { vault: Vault; orgId: string; close: () => void }) {
  const [pw, setPw] = useState('')
  const act = useAction(async () => {
    const { hash, stretched } = await deriveFor(pw, v.email, v.kdf)
    stretched.raw.fill(0)
    await v.deleteOrg(v.orgs.find((o) => o.id === orgId)!, hash)
    close()
    navigate('/passwords')
  })
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); if (pw) void act.run() }}>
      <p>Every item and collection of this organisation is deleted for everyone.</p>
      <Field label="Vault password" type="password" autoComplete="current-password" value={pw} onChange={(e) => setPw(e.target.value)} autoFocus />
      <ErrorText error={act.error} />
      <div className="actions"><Button type="button" onClick={close}>Cancel</Button><Button kind="danger" type="submit" busy={act.busy} disabled={!pw}>Delete organisation</Button></div>
    </form>
  )
}
