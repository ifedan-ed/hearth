// Spaces (phase 4, docs/spaces.md): SharePoint's part, a team feature. The
// server lists it in the launcher only for people in a team with a space or
// given one (internal/httpapi, apps()); the header's search finds spaces by
// name.
import { api } from '../api/client'
import { lazyNamed, lazyScreen, type HearthModule, type SearchResult } from '../shell/modules'

export const spaces: HearthModule = {
  id: 'spaces', name: 'Spaces', icon: 'spaces', route: '/spaces', order: 100, kind: 'app', group: 'work',
  screen: lazyScreen(() => import('../screens/spaces/SpacesScreen')),
  // Administration, Spaces: every space, its managers, size and quota.
  admin: [{ id: 'spaces', title: 'Spaces', icon: 'spaces', order: 30, component: lazyNamed(() => import('../screens/admin/Admin'), 'Spaces') }],
  search: [{
    id: 'spaces', name: 'Spaces', order: 35,
    // One's spaces are a short list the server filters whole: a page is
    // a slice of it, its cursor the place the next starts.
    remote: async (term, _ctx, { limit, cursor }) => {
      const r = await api<{ spaces: { slug: string; title: string; kind: string }[] }>('GET', `/spaces?q=${encodeURIComponent(term)}`)
      const at = Number(cursor ?? 0) || 0
      const all = r.spaces ?? []
      return {
        items: all.slice(at, at + limit).map((s): SearchResult => ({ href: `/spaces/${s.slug}`, title: s.title, sub: s.kind === 'team' ? 'Team space' : 'Space', icon: 'spaces' })),
        next: all.length > at + limit ? String(at + limit) : undefined,
      }
    },
  }],
}
