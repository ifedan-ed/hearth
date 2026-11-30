// Members (sharing step S5): who is in the space, with their roles, for
// everyone in it: the one place that says who is in. Managers change it
// with Manage access (the shared permissions dialog).
import { useState } from 'react'
import { api } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { Avatar, Button, ErrorText, Loading } from '../../ui/ui'
import { SpacePermissionsDialog } from './perms'
import { can } from './sapi'
import { SpacePage, type SpaceCtx } from './SpacesScreen'

type Grant = { kind: string; id: number; name?: string; level: string }

const role: Record<string, string> = { read: 'Can view', edit: 'Can edit', full: 'Can manage' }
const kind: Record<string, string> = { group: 'Group', team: 'Team', team_admins: 'Team owners and admins' }

export default function Members({ ctx }: { ctx: SpaceCtx }) {
  const { space } = ctx
  const [manage, setManage] = useState(false)
  const { data, error, reload } = useData(() => api<{ members: Grant[] }>('GET', `/spaces/${space.id}/members`), [space.id])
  useUsable(data !== null || !!error)
  return (
    <SpacePage title="Members" actions={can(space.level, 'full') && <Button icon="shield" onClick={() => setManage(true)}>Manage access</Button>}>
      <ErrorText error={error} />
      {!data ? !error && <Loading /> : (
        <ul className="list space-members" aria-label="Members">
          {data.members.map((g) => {
            const name = g.kind === 'everyone' ? 'Everyone in Hearth' : g.name || ''
            return (
              <li key={`${g.kind}${g.id}`}>
                <span className="list-main">
                  <Avatar name={name} />
                  <span className="list-text">
                    <span className="list-title">{name}</span>
                    {kind[g.kind] && <span className="muted">{kind[g.kind]}</span>}
                  </span>
                </span>
                <span className="muted list-meta">{role[g.level]}</span>
              </li>
            )
          })}
        </ul>
      )}
      <SpacePermissionsDialog open={manage} onClose={() => { setManage(false); void reload() }} space={space.id} object={{ kind: 'space', id: space.id }} title={space.title} />
    </SpacePage>
  )
}
