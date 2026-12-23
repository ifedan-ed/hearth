// Spaces (phase 4, docs/spaces.md): SharePoint's part, a team feature. The
// server lists it in the launcher only for people in a team with a space or
// given one (internal/httpapi, apps()), and opens by address for anyone:
// a space everyone may read, or one they can ask to join; the header's search finds spaces by
// name.
import { type HearthModule, lazyNamed, lazyRemote, lazyScreen } from '../shell/modules'

export const spaces: HearthModule = {
  id: 'spaces', name: 'Spaces', icon: 'spaces', route: '/spaces', order: 100, kind: 'app', group: 'work', reach: '/spaces',
  screen: lazyScreen(() => import('../screens/spaces/SpacesScreen')),
  // Administration, Spaces: every space, its managers, size and quota.
  admin: [{ id: 'spaces', title: 'Spaces', icon: 'spaces', order: 30, component: lazyNamed(() => import('../screens/admin/Admin'), 'Spaces') }],
  search: [{
    id: 'spaces', name: 'Spaces', order: 35,
    remote: lazyRemote(() => import('../screens/search/remotes'), 'spaces'),
  }],
}
