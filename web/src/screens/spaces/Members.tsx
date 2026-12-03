// Members (sharing step S5): who is in the space, for everyone in it: the
// one place that says who is in. It lists people, each once with their
// role (a team's or group's grant opened into its members by the server),
// then how they are in: the grants, which managers change with Manage
// access (the shared permissions dialog). Listing only the grants showed a
// team space as two rows naming the team, and nobody in it.
import { useState } from 'react'
import { api } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { Avatar, Button, ErrorText, Loading } from '../../ui/ui'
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
  const { data, error, reload } = useData(() => api<{ people: Person[]; members: Grant[] }>('GET', `/spaces/${space.id}/members`), [space.id])
  useUsable(data !== null || !!error)
  // Grants to a person are already in the people above; the rest say how
  // the others are in, and "everyone" is the one that is no list of people.
  const via = data?.members.filter((g) => g.kind !== 'user') ?? []
  return (
    <SpacePage title="Members" actions={can(space.level, 'full') && <Button icon="shield" onClick={() => setManage(true)}>Manage access</Button>}>
      <ErrorText error={error} />
      {!data ? !error && <Loading /> : (
        <>
          <ul className="list space-members" aria-label="People">
            {data.people.map((p) => (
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
