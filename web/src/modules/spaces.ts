// Spaces (phase 4, docs/spaces.md): SharePoint's part, a team feature. The
// server lists it in the launcher only for people in a team with a space or
// given one (internal/httpapi, apps()); the header's search finds spaces by
// name.
import { lazyNamed, lazyScreen, type HearthModule } from '../shell/modules'

export const spaces: HearthModule = {
  id: 'spaces', name: 'Spaces', icon: 'spaces', route: '/spaces', order: 100, kind: 'app', group: 'work',
  screen: lazyScreen(() => import('../screens/spaces/SpacesScreen')),
  // Administration, Spaces: every space, its managers, size and quota.
  admin: [{ id: 'spaces', title: 'Spaces', icon: 'spaces', order: 30, component: lazyNamed(() => import('../screens/admin/Admin'), 'Spaces') }],
  search: [{
    id: 'spaces', name: 'Spaces', order: 35,
    remote: async (term, _ctx, ask) => (await import('../screens/search/remotes')).spaces(term, ask),
  }],
}
