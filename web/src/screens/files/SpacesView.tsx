// Files' Spaces view (sharing step S5, docs/plans/sharing-and-sites.md
// section 4): the libraries of every space one is in, for viewers as well
// as editors, each opening its folder in Files (where it syncs as any
// folder at the top does). A row's button opens the space itself. Loaded
// only when the view is opened: the navigation costs no request.
import { useEffect } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { NavToggle } from '../../ui/layout'
import { Empty, ErrorText, IconButton, Loading } from '../../ui/ui'
import { routeOf } from './paths'

const roleName: Record<string, string> = { read: 'Can view', edit: 'Can edit', full: 'Can manage' }

export function SpacesView() {
  useEffect(() => {
    document.title = 'Spaces - Hearth'
  }, [])
  const { data, error } = useData(() => api<{ spaces: Schemas['InFiles'][] }>('GET', '/spaces/in-files'))
  useUsable(data !== null || !!error)
  let body
  if (error) body = <ErrorText error={error} />
  else if (!data) body = <Loading />
  else if (!data.spaces.length) body = <Empty icon="spaces" text="No spaces" />
  else body = (
    <ul className="shared-list" aria-label="Spaces">
      {data.spaces.flatMap(({ space, libraries }) => libraries.map((l) => {
        const name = l.path.slice(1)
        return (
          <li key={l.id} className="shared-row">
            <span className="ficon folder"><Icon name={space.kind === 'team' ? 'users' : 'spaces'} /></span>
            <span className="shared-text">
              <button className="link shared-name" onClick={() => navigate(routeOf(l.path))}>{name}</button>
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
    </div>
  )
}
