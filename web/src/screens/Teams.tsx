// Teams: the teams one is in, making one, and one team's members. The
// navigation lists one's teams; the content is the list or one team.
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas, type User } from '../api/client'
import { useData } from '../lib/data'
import { Link, match, navigate } from '../lib/router'
import type { ScreenProps } from '../shell/modules'
import { AppFrame, AppNavigation, NavCaption, NavItem } from '../ui/layout'
import { useUsable } from '../lib/usable'
import { Icon } from '../ui/icons'
import { NoAccess } from '../shell/noaccess'
import { ask, Avatar, Badge, Button, Dialog, Empty, ErrorText, Field, IconButton, Loading, Page, toast, useAction } from '../ui/ui'
import { Waiting } from '../ui/waiting'
import { BackButton } from '../ui/BackButton'
import { refused } from './spaces/steady'

type Team = Schemas['Team']
type Member = Schemas['MemberInfo']
const roleName: Record<string, string> = { owner: 'Owner', admin: 'Admin', member: 'Member' }

// TeamsScreen is the Teams module's screen (/teams and /teams/<id>).
export default function TeamsScreen({ boot, path }: ScreenProps) {
  const user = boot.user!
  const list = useData(() => api<Schemas['TeamsOutputBody']>('GET', '/teams'), [], 'teams:all')
  const m = match('/teams/:id', path)
  const open = m ? Number(m.id) : null
  const nav = (
    <AppNavigation label="Teams">
      <NavItem name="All teams" icon="users" href="/teams" active={open === null} />
      {(list.data?.teams ?? []).length > 0 && <NavCaption title="Your teams" />}
      {(list.data?.teams ?? []).map((t) => (
        <NavItem key={t.id} name={t.name} icon="people" href={`/teams/${t.id}`} active={open === t.id} count={t.members} />
      ))}
    </AppNavigation>
  )
  return (
    <AppFrame navigation={nav}>
      {open === null ? <Teams user={user} data={list.data} error={list.error} reload={list.reload} /> : <TeamView key={open} id={open} user={user} onChanged={list.reload} />}
    </AppFrame>
  )
}

function Teams({ user, data, error, reload }: { user: User; data: Schemas['TeamsOutputBody'] | null; error: unknown; reload: () => Promise<unknown> }) {
  const [creating, setCreating] = useState(false)
  useUsable(data !== null || !!error)
  const teams = data?.teams ?? []
  return (
    <Page title="Teams" action={user.kind !== 'guest' && <Button kind="primary" icon="plus" onClick={() => setCreating(true)}>New team</Button>}>
      {data === null ? <Waiting error={error} retry={reload} /> : teams.length === 0 ? <Empty icon="users" text="No teams" /> : (
        <ul className="list">
          {teams.map((t) => (
            <li key={t.id}>
              <Link href={`/teams/${t.id}`} className="list-main">
                <span className="list-icon"><Icon name="users" /></span>
                <span className="list-text">
                  <span className="list-title">{t.name}</span>
                  {t.description && <span className="muted">{t.description}</span>}
                </span>
              </Link>
              <span className="muted list-meta">{t.members}</span>
              <Badge>{roleName[t.role]}</Badge>
            </li>
          ))}
        </ul>
      )}
      <TeamDialog open={creating} onClose={() => setCreating(false)} onSaved={(t) => { void reload(); navigate(`/teams/${t.id}`) }} />
    </Page>
  )
}

function TeamDialog({ open, onClose, onSaved, team }: { open: boolean; onClose: () => void; onSaved: (t: Team) => void; team?: Team }) {
  const [name, setName] = useState(team?.name ?? '')
  const [description, setDescription] = useState(team?.description ?? '')
  useEffect(() => {
    if (open) {
      setName(team?.name ?? '')
      setDescription(team?.description ?? '')
    }
  }, [open, team])
  const save = useAction(async () => {
    const r = team
      ? await api<Schemas['TeamOutputBody']>('PATCH', `/teams/${team.id}`, { name, description })
      : await api<Schemas['TeamOutputBody']>('POST', '/teams', { name, description })
    onSaved(r.team)
    onClose()
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    void save.run()
  }
  return (
    <Dialog open={open} title={team ? 'Edit team' : 'New team'} onClose={onClose}>
      <form className="stack" onSubmit={submit}>
        <Field label="Name" required maxLength={64} value={name} onChange={(e) => setName(e.target.value)} autoFocus />
        <Field label="Description" maxLength={500} value={description} onChange={(e) => setDescription(e.target.value)} />
        <ErrorText error={save.error} />
        <div className="actions"><Button kind="primary" type="submit" busy={save.busy}>{team ? 'Save' : 'Create'}</Button></div>
      </form>
    </Dialog>
  )
}

function TeamView({ id, user, onChanged }: { id: number; user: User; onChanged: () => unknown }) {
  const { data, error, reload, setData } = useData(() => api<Schemas['TeamOutputBody']>('GET', `/teams/${id}`), [id], `teams:${id}`)
  // The team's space (Spaces, phase 4): each team has one.
  const space = useData(() => api<Schemas['Space']>('GET', `/space-of-team/${id}`).catch(() => null), [id], `teams:space:${id}`)
  const [editing, setEditing] = useState(false)
  const [adding, setAdding] = useState(false)
  const act = useAction(async (fn: () => Promise<unknown>) => { await fn() })
  useUsable(data !== null)
  if (error && (!data || refused(error))) return <NoAccess what="team" error={error}><Link href="/teams" className="btn btn-secondary">Teams</Link></NoAccess>
  if (!data) return <Loading />
  const { team, members } = data
  const manage = team.role === 'owner' || team.role === 'admin'
  const setRole = (m: Member, role: string) => act.run(async () => setData(await api('PUT', `/teams/${id}/members/${m.id}`, { role })))
  const remove = (m: Member) => act.run(async () => {
    await api('DELETE', `/teams/${id}/members/${m.id}`)
    if (m.id === user.id) {
      void onChanged()
      navigate('/teams', true)
    } else void reload()
  })
  const del = () => act.run(async () => {
    if (!(await ask(`Delete ${team.name} for everyone in it?`, 'Delete team'))) return
    await api('DELETE', `/teams/${id}`)
    toast('Team deleted')
    void onChanged()
    navigate('/teams', true)
  })
  const canChange = (m: Member) => team.role === 'owner' || (team.role === 'admin' && m.role === 'member')
  // The only owner cannot leave (the team needs one); they delete it instead.
  const soleOwner = team.role === 'owner' && members.filter((x) => x.role === 'owner').length === 1
  return (
    <Page title={team.name} back={<BackButton parent="/teams" />}
      action={
        <div className="row">
          {space.data && <Link href={`/spaces/${space.data.slug}`} className="btn btn-secondary"><Icon name="spaces" size={18} /><span>Space</span></Link>}
          {manage && <Button icon="plus" kind="primary" onClick={() => setAdding(true)}>Add</Button>}
          {manage && <IconButton icon="settings" label="Edit team" onClick={() => setEditing(true)} />}
        </div>
      }>
      {team.description && <p className="muted lead">{team.description}</p>}
      <ErrorText error={act.error} />
      <ul className="list">
        {members.map((m) => (
          <li key={m.id}>
            <span className="list-main">
              <Avatar name={m.displayName || m.username} />
              <span className="list-text">
                <span className="list-title">{m.displayName || m.username}{m.id === user.id && <span className="muted"> (you)</span>}</span>
                <span className="muted">{m.username}{m.guest ? ' · guest' : ''}</span>
              </span>
            </span>
            {canChange(m) && m.id !== user.id && !m.guest ? (
              <select aria-label={`Role of ${m.username}`} value={m.role} onChange={(e) => setRole(m, e.target.value)}>
                {(team.role === 'owner' ? ['owner', 'admin', 'member'] : ['member']).map((r) => <option key={r} value={r}>{roleName[r]}</option>)}
              </select>
            ) : <Badge>{roleName[m.role]}</Badge>}
            {(m.id === user.id ? !soleOwner : canChange(m)) && (
              <IconButton icon={m.id === user.id ? 'logout' : 'x'} label={m.id === user.id ? 'Leave' : `Remove ${m.username}`} onClick={() => remove(m)} />
            )}
          </li>
        ))}
      </ul>
      {team.role === 'owner' && <div className="danger-zone"><Button kind="danger" icon="trash" onClick={del}>Delete team</Button></div>}
      <TeamDialog open={editing} team={team} onClose={() => setEditing(false)} onSaved={() => { void reload(); void onChanged() }} />
      <AddMember open={adding} teamId={id} existing={members.map((m) => m.id)} onClose={() => setAdding(false)} onAdded={(d) => { setData(d); void onChanged() }} />
    </Page>
  )
}

function AddMember({ open, teamId, existing, onClose, onAdded }: { open: boolean; teamId: number; existing: number[]; onClose: () => void; onAdded: (d: Schemas['TeamOutputBody']) => void }) {
  const [q, setQ] = useState('')
  const [people, setPeople] = useState<Schemas['Person'][]>([])
  const add = useAction(async (p: Schemas['Person']) => {
    onAdded(await api('PUT', `/teams/${teamId}/members/${p.id}`, { role: 'member' }))
    toast(`${p.displayName || p.username} added`)
    setQ('')
    onClose()
  })
  useEffect(() => {
    if (!q.trim()) return setPeople([])
    let old = false
    const t = setTimeout(async () => {
      const r = await api<Schemas['PeopleOutputBody']>('GET', `/people?q=${encodeURIComponent(q.trim())}`).catch(() => null)
      if (!old) setPeople((r?.people ?? []).filter((p) => !existing.includes(p.id)))
    }, 150)
    return () => {
      old = true
      clearTimeout(t)
    }
  }, [q, existing])
  return (
    <Dialog open={open} title="Add to team" onClose={onClose}>
      <div className="stack">
        <Field label="Name or username" value={q} onChange={(e) => setQ(e.target.value)} autoFocus autoComplete="off" />
        <ErrorText error={add.error} />
        <ul className="list compact">
          {people.map((p) => (
            <li key={p.id}>
              <span className="list-main"><Avatar name={p.displayName || p.username} size={28} /><span className="list-text"><span className="list-title">{p.displayName || p.username}</span><span className="muted">{p.username}</span></span></span>
              <Button icon="plus" onClick={() => add.run(p)} busy={add.busy}>Add</Button>
            </li>
          ))}
        </ul>
      </div>
    </Dialog>
  )
}
