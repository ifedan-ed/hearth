// Members (sharing step S5): who is in the space, for everyone in it: the
// one place that says who is in. It lists people, each once with their
// role (a team's or group's grant opened into its members by the server),
// then how they are in: the grants, which managers change with Manage
// access (the shared permissions dialog). Managers see first who asks to
// join (a link's page, shell/NoAccess.tsx). Listing only the grants showed a
// team space as two rows naming the team, and nobody in it.
import { useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { useRows } from '../../ui/find'
import { Avatar, Button, ErrorText, toast, useAction } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import { SpacePermissionsDialog } from './perms'
import { can } from './sapi'
import { SpacePage, type SpaceCtx } from './SpacesScreen'

type Grant = { kind: string; id: number; name?: string; level: string }
type Person = { id: number; username: string; name: string; level: string }

const role: Record<string, string> = { read: 'Can view', edit: 'Can edit', full: 'Can manage' }
const kind: Record<string, string> = { group: 'Group', team: 'Team', team_admins: "Team's owners and admins", everyone: 'Everyone' }

export default function Members({ ctx }: { ctx: SpaceCtx }) {
  const { space, user } = ctx
  const [manage, setManage] = useState(false)
  const { data, error, reload } = useData(() => api<{ people: Person[]; members: Grant[] }>('GET', `/spaces/${space.id}/members`), [space.id], `spaces:members:${space.id}`)
  useUsable(data !== null || !!error)
  const pages = useRows(data?.people, (p) => `${p.name} ${p.username}`, 'Search members')
  // Grants to a person are already in the people above; the rest say how
  // the others are in, and "everyone" is the one that is no list of people.
  const via = data?.members.filter((g) => g.kind !== 'user') ?? []
  return (
    <SpacePage title="Members" actions={can(space.level, 'full') && <Button icon="shield" onClick={() => setManage(true)}>Manage access</Button>}>
      {can(space.level, 'full') && <Requests space={space.id} onLetIn={() => void reload()} />}
      {!data ? <Waiting error={error} retry={reload} /> : (
        <>
          {pages.find}
          <ul className="list space-members" aria-label="People">
            {pages.rows.map((p) => (
              <li key={p.id}>
                <span className="list-main">
                  <Avatar name={p.name} />
                  <span className="list-text">
                    <span className="list-title">{p.name}{p.id === user.id && <span className="muted"> (you)</span>}</span>
                    {p.name !== p.username && <span className="muted">{p.username}</span>}
                  </span>
                </span>
                <span className="muted list-meta">{role[p.level]}</span>
              </li>
            ))}
          </ul>
          {pages.pager}
          {via.length > 0 && (
            <>
              <h3 className="space-section">Access through</h3>
              <ul className="list space-members" aria-label="Access through">
                {via.map((g) => (
                  <li key={`${g.kind}${g.id}`}>
                    <span className="list-main">
                      <span className="list-text">
                        <span className="list-title">{g.kind === 'everyone' ? 'Everyone in Hearth' : g.name}</span>
                        <span className="muted">{kind[g.kind]}</span>
                      </span>
                    </span>
                    <span className="muted list-meta">{role[g.level]}</span>
                  </li>
                ))}
              </ul>
            </>
          )}
        </>
      )}
      <SpacePermissionsDialog open={manage} onClose={() => { setManage(false); void reload() }} space={space.id} object={{ kind: 'space', id: space.id }} title={space.title} />
    </SpacePage>
  )
}

type Request = Schemas['JoinRequest']

// Requests are the people who asked to join, for the managers to let in
// with a role or decline. A decline says nothing to them.
function Requests({ space, onLetIn }: { space: number; onLetIn: () => void }) {
  const { data, error, reload } = useData(() => api<Schemas['JoinRequestList']>('GET', `/spaces/${space}/join-requests`), [space])
  if (!data?.requests.length) return <ErrorText error={error} />
  const answered = () => { void reload(); onLetIn() }
  return (
    <>
      <h3 className="space-section">Asking to join</h3>
      <ul className="list space-members" aria-label="Asking to join">
        {data.requests.map((r) => <RequestRow key={r.id} r={r} space={space} onDone={answered} />)}
      </ul>
      <h3 className="space-section">In the space</h3>
    </>
  )
}

function RequestRow({ r, space, onDone }: { r: Request; space: number; onDone: () => void }) {
  const [level, setLevel] = useState('read')
  const decide = useAction(async (approve: boolean) => {
    await api('POST', `/spaces/${space}/join-requests/${r.id}`, approve ? { approve, level } : {})
    toast(approve ? `${r.name} is in the space` : 'Declined')
    onDone()
  })
  return (
    <li className="space-request">
      <span className="list-main">
        <Avatar name={r.name} />
        <span className="list-text">
          <span className="list-title">{r.name}</span>
          {r.name !== r.username && <span className="muted">{r.username}</span>}
          <ErrorText error={decide.error} />
        </span>
      </span>
      <span className="actions">
        <select aria-label={`Role for ${r.name}`} value={level} onChange={(e) => setLevel(e.target.value)}>
          <option value="read">{role.read}</option>
          <option value="edit">{role.edit}</option>
        </select>
        <Button busy={decide.busy} onClick={() => void decide.run(false)}>Decline</Button>
        <Button kind="primary" busy={decide.busy} onClick={() => void decide.run(true)}>Approve</Button>
      </span>
    </li>
  )
}
