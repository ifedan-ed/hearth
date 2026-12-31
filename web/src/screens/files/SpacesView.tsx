// Files' Spaces view (sharing step S5, docs/plans/sharing-and-sites.md
// section 4): the libraries of every space one is in, for viewers as well
// as editors, each opening its folder in Files (where it syncs as any
// folder at the top does). A row's button opens the space itself. Loaded
// only when the view is opened: the navigation costs no request. In no
// space yet, people who may make one (not guests) get New space here; the
// menu is read again after, so the new space's app opens at once (Spaces
// is in the menu only for people in a space).
import { lazy, Suspense, useState } from 'react'
import { api, type Boot, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { useTitle } from '../../lib/title'
import { Icon } from '../../ui/icons'
import { NavToggle } from '../../ui/layout'
import { Button, Empty, IconButton, Loading } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { routeOf } from './paths'

const NewSpace = lazy(() => import('../spaces/NewSpace'))

const roleName: Record<string, string> = { read: 'Can view', edit: 'Can edit', full: 'Can manage' }

export function SpacesView({ canCreate, setBoot }: { canCreate: boolean; setBoot: (b: Boot) => void }) {
  const [creating, setCreating] = useState(false)
  useTitle('Spaces')
  const { data, error, reload } = useData(() => api<{ spaces: Schemas['InFiles'][] }>('GET', '/spaces/in-files'))
  useUsable(data !== null || !!error)
  let body
  if (error) body = <NotNow error={error} retry={reload} />
  else if (!data) body = <Loading />
  else if (!data.spaces.length) body = (
    <Empty icon="spaces" text="No spaces yet">
      {canCreate && <Button kind="primary" icon="plus" onClick={() => setCreating(true)}>New space</Button>}
    </Empty>
  )
  else body = (
    <ul className="shared-list" aria-label="Spaces">
      {data.spaces.flatMap(({ space, libraries }) => libraries.map((l) => {
        const name = l.path.slice(1)
        return (
          <li key={l.id} className="shared-row">
            <span className="ficon folder"><Icon name={space.kind === 'team' ? 'users' : 'spaces'} /></span>
            <span className="shared-text">
              <Link className="shared-name" href={routeOf(l.path)}>{name}</Link>
              <span className="shared-sub">{[name !== space.title ? space.title : '', roleName[space.level]].filter(Boolean).join(' · ')}</span>
            </span>
            <span className="shared-actions">
              <IconButton icon="spaces" label={`Open the space ${space.title}`} onClick={() => navigate(`/spaces/${space.slug}`)} />
            </span>
          </li>
        )
      }))}
    </ul>
  )
  return (
    <div className="files-main shared-view spaces-view">
      <div className="files-head"><NavToggle /><div className="crumbs"><span aria-current="page">Spaces</span></div></div>
      {body}
      {creating && (
        <Suspense fallback={null}>
          <NewSpace open onClose={() => setCreating(false)} onMade={(sp) => {
            void api<Boot>('GET', '/auth/me').then((b) => {
              setBoot(b)
              navigate(`/spaces/${sp.slug}`)
            })
          }} />
        </Suspense>
      )}
    </div>
  )
}
