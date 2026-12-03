// Spaces (phase 4, docs/spaces.md): SharePoint's part, a team feature. The
// server lists it in the launcher only for people in a team with a space or
// given one (internal/httpapi, apps()), and for them it is an everyday app
// (among the launcher's first) with Your spaces on Home; the header's
// search finds spaces by name.
import { inFiles, inOverview, inToday } from '../home/views'
import { lazyNamed, lazyScreen, type HearthModule } from '../shell/modules'

export const spaces: HearthModule = {
  id: 'spaces', name: 'Spaces', icon: 'spaces', route: '/spaces', order: 100, kind: 'app', group: 'work',
  // Maintainer (2026-12-02): "Spaces only show up in settings?". For anyone
  // in a space (the only people the server lists it for) it is among the
  // launcher's first apps, and Home lists their spaces.
  everyday: true,
  sections: [{ id: 'spaces', title: 'Your spaces', icon: 'spaces', views: { files: inFiles('side', 55, 'Spaces'), overview: inOverview(75, 'Spaces'), today: inToday('side', 30, 'Spaces') } }],
  screen: lazyScreen(() => import('../screens/spaces/SpacesScreen')),
  // Administration, Spaces: every space, its managers, size and quota.
  admin: [{ id: 'spaces', title: 'Spaces', icon: 'spaces', order: 30, component: lazyNamed(() => import('../screens/admin/Admin'), 'Spaces') }],
  search: [{
    id: 'spaces', name: 'Spaces', order: 35,
    remote: async (term, _ctx, ask) => (await import('../screens/search/remotes')).spaces(term, ask),
  }],
}
