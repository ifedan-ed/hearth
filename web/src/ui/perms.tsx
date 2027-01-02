// The permissions dialog of Hearth's one rights model (internal/acl):
// who has which role (Can view, Can edit, Can manage: the levels read,
// edit and full; docs/plans/sharing-and-sites.md, "Roles"), whether the
// thing inherits from what it is in, breaking and restoring that. Spaces
// uses it for a space and its parts, Tables, Forms and Collectives for
// theirs: each passes how to load and save its own permissions.
import { useEffect, useRef, useState } from 'react'
import { api, type Schemas } from '../api/client'
import { Badge, Button, Dialog, ErrorText, IconButton, useAction } from './ui'
import { Waiting } from './waiting'
import './perms.css'

export type Grant = Schemas['Grant']

/** What the dialog shows and saves: the grants that decide now, and
 *  whether they are inherited. */
export type Perms = { inherits: boolean; grants: Grant[] }

export const roleName: Record<Grant['level'], string> = { read: 'Can view', edit: 'Can edit', full: 'Can manage' }
const kindName: Record<string, string> = { user: '', group: 'Group', team: 'Team', team_admins: "Team's owners and admins", everyone: '' }

// who names a grant's holder for the list.
function who(g: Grant) {
  if (g.kind === 'everyone') return 'Everyone (not guests)'
  return g.name || `#${g.id}`
}

type Props = {
  open: boolean
  onClose: () => void
  title: string
  load: () => Promise<Perms>
  /** before is the list shown until now: the server keeps what others
   *  changed in it meanwhile. */
  save: (inherits: boolean, grants: Grant[], before: Grant[]) => Promise<Perms>
  /** Inheriting: what the thing is ("list", "item") and what it inherits
   *  from ("the space", "its list"); absent for a thing that inherits from
   *  nothing (a space, a person's table). */
  inherit?: { thing: string; from: string }
  /** The roles offered and their names, when not the three: a scope that
   *  says who may do one thing (who may answer a form: { read: 'Can
   *  answer' }) has one role, and then no role to choose. */
  roles?: Partial<Record<Grant['level'], string>>
}

export function PermissionsDialog({ open, onClose, title, load, save, inherit, roles = roleName }: Props) {
  const [perms, setPerms] = useState<Perms | null>(null)
  const [draft, setDraft] = useState<Grant[]>([])
  const [adding, setAdding] = useState(false)
  const shown = (p: Perms) => {
    setPerms(p)
    setDraft(p.grants)
  }
  // Each opening begins empty: until its own answer comes, the permissions
  // of what it was open on before are not shown under this title, and a
  // late answer about that is dropped.
  const opening = useRef(0)
  const current = async (ask: () => Promise<Perms>) => {
    const mine = opening.current
    const p = await ask()
    if (mine === opening.current) shown(p)
  }
  const loading = useAction(() => current(load))
  useEffect(() => {
    if (!open) return
    opening.current++
    setPerms(null)
    void loading.run()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, title])
  const send = useAction(async (inherits: boolean, grants: Grant[]) => current(() => save(inherits, grants, perms?.grants ?? [])))
  const editable = !!perms && (!inherit || !perms.inherits)
  const changed = JSON.stringify(draft) !== JSON.stringify(perms?.grants ?? [])
  return (
    <Dialog open={open} title={`Permissions: ${title}`} onClose={onClose} wide>
      {!perms ? <Waiting error={loading.error} retry={loading.run} /> : (
        <div className="stack">
          {inherit && (
            <div className="perm-inherit">
              {perms.inherits ? (
                <>
                  <p>This {inherit.thing} inherits its permissions from {inherit.from}.</p>
                  <Button onClick={() => void send.run(false, perms.grants)} busy={send.busy}>Stop inheriting permissions</Button>
                </>
              ) : (
                <>
                  <p>This {inherit.thing} has its own permissions.</p>
                  <Button onClick={() => void send.run(true, [])} busy={send.busy}>Inherit permissions again</Button>
                </>
              )}
            </div>
          )}
          <ul className="list compact perm-grants" aria-label="Who has access">
            {draft.map((g, i) => (
              <li key={`${g.kind}:${g.id}`}>
                <span className="list-main"><span className="list-text"><span className="list-title">{who(g)}</span>
                  {kindName[g.kind] && <span className="muted">{kindName[g.kind]}</span>}</span></span>
                {editable ? (
                  <>
                    {Object.keys(roles).length > 1 ? (
                      <select aria-label={`Role of ${who(g)}`} value={g.level} onChange={(e) => setDraft((d) => d.map((x, j) => j === i ? { ...x, level: e.target.value as Grant['level'] } : x))}>
                        {Object.entries(roles).map(([k, n]) => <option key={k} value={k}>{n}</option>)}
                      </select>
                    ) : <Badge>{roles[g.level] ?? roleName[g.level]}</Badge>}
                    <IconButton icon="x" label={`Remove ${who(g)}`} onClick={() => setDraft((d) => d.filter((_, j) => j !== i))} />
                  </>
                ) : <Badge>{roles[g.level] ?? roleName[g.level]}</Badge>}
              </li>
            ))}
          </ul>
          <ErrorText error={loading.error ?? send.error} />
          {editable && (
            <div className="actions">
              <Button icon="plus" onClick={() => setAdding(true)}>Grant access</Button>
              <Button kind="primary" disabled={!changed} busy={send.busy} onClick={() => void send.run(false, draft)}>Save</Button>
            </div>
          )}
          <GrantDialog open={adding} roles={roles} onClose={() => setAdding(false)} onPick={(g) => setDraft((d) => [...d.filter((x) => !(x.kind === g.kind && x.id === g.id)), g])} />
        </div>
      )}
    </Dialog>
  )
}

// GrantDialog picks who to give a role to: a person found by name, one of
// one's teams (all members, or its owners and admins), or everyone.
function GrantDialog({ open, roles, onClose, onPick }: { open: boolean; roles: Partial<Record<Grant['level'], string>>; onClose: () => void; onPick: (g: Grant) => void }) {
  const [q, setQ] = useState('')
  const [people, setPeople] = useState<Schemas['Person'][]>([])
  const [teams, setTeams] = useState<Schemas['Team'][]>([])
  const first = Object.keys(roles)[0] as Grant['level']
  const [level, setLevel] = useState<Grant['level']>(first)
  useEffect(() => {
    if (!open) return
    setQ('')
    api<Schemas['TeamsOutputBody']>('GET', '/teams').then((r) => setTeams(r.teams ?? []), () => setTeams([]))
  }, [open])
  useEffect(() => {
    if (!q.trim()) {
      setPeople([])
      return
    }
    // An answer to words typed before is dropped.
    let live = true
    const show = (found: Schemas['Person'][]) => { if (live) setPeople(found) }
    const t = setTimeout(() => api<Schemas['PeopleOutputBody']>('GET', `/people?q=${encodeURIComponent(q)}`).then((r) => show(r.people ?? []), () => show([])), 200)
    return () => { live = false; clearTimeout(t) }
  }, [q])
  const pick = (g: Omit<Grant, 'level'>) => {
    onPick({ ...g, level } as Grant)
    onClose()
  }
  return (
    <Dialog open={open} title="Grant access" onClose={onClose}>
      <div className="stack">
        {Object.keys(roles).length > 1 && (
          <div className="field">
            <label htmlFor="grant-level">Role</label>
            <select id="grant-level" value={level} onChange={(e) => setLevel(e.target.value as Grant['level'])}>
              {Object.entries(roles).map(([k, n]) => <option key={k} value={k}>{n}</option>)}
            </select>
          </div>
        )}
        <div className="field">
          <label htmlFor="grant-q">Person</label>
          <input id="grant-q" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Name or username" autoComplete="off" autoFocus />
        </div>
        {people.length > 0 && (
          <ul className="perm-picks" aria-label="People found">
            {people.map((p) => <li key={p.id}><button type="button" onClick={() => pick({ kind: 'user', id: p.id, name: p.displayName || p.username })}>{p.displayName || p.username} <span className="muted">{p.username}</span></button></li>)}
          </ul>
        )}
        {teams.length > 0 && (
          <div className="stack">
            <span className="setting-label">Your teams</span>
            {teams.map((t) => (
              <div key={t.id} className="row">
                <span className="grow">{t.name}</span>
                <Button type="button" kind="ghost" onClick={() => pick({ kind: 'team', id: t.id, name: t.name })}>Members</Button>
                <Button type="button" kind="ghost" onClick={() => pick({ kind: 'team_admins', id: t.id, name: t.name })}>Owners</Button>
              </div>
            ))}
          </div>
        )}
        <div className="actions"><Button type="button" onClick={() => pick({ kind: 'everyone', id: 0 })}>Everyone</Button></div>
      </div>
    </Dialog>
  )
}
