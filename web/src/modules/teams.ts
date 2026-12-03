// Teams: one's teams and their members, the Teams section of Home's
// Overview, and teams and people in the header's search.
import { api, type Schemas } from '../api/client'
import { lazyScreen, pageQuery, type HearthModule, type SearchResult } from '../shell/modules'
import { inOverview } from '../home/views'

export const teams: HearthModule = {
  id: 'teams', name: 'Teams', icon: 'users', route: '/teams', order: 90, kind: 'app', group: 'organise',
  screen: lazyScreen(() => import('../screens/Teams')),
  sections: [{ id: 'teams', title: 'Teams', icon: 'users', views: { overview: inOverview(70, 'Teams') } }],
  search: [{
    id: 'directory', name: 'Teams and people', order: 30,
    remote: async (term, { user }, ask) => {
      const r = await api<Schemas['SearchOutputBody']>('GET', `/search?q=${encodeURIComponent(term)}${pageQuery(ask)}`)
      // One's teams come with the first page only.
      const teams: SearchResult[] = (r.teams ?? []).map((t) => ({ href: `/teams/${t.id}`, title: t.name, sub: 'Team', icon: 'users' }))
      // Guests cannot look people up.
      const people: SearchResult[] = user.kind === 'guest' ? [] : (r.people ?? []).map((p) => ({ href: '/teams', title: p.displayName || p.username, sub: p.username, icon: 'user' }))
      return { items: [...teams, ...people], next: r.next }
    },
  }],
}
