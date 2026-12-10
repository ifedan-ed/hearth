// Teams: one's teams and their members, the Teams section of Home's
// Overview, and teams and people in the header's search.
import { lazyScreen, type HearthModule } from '../shell/modules'
import { inOverview } from '../home/views'

export const teams: HearthModule = {
  id: 'teams', name: 'Teams', icon: 'users', route: '/teams', order: 90, kind: 'app', group: 'organise',
  screen: lazyScreen(() => import('../screens/Teams')),
  sections: [{ id: 'teams', title: 'Teams', icon: 'users', views: { overview: inOverview(70, 'Teams') } }],
  search: [{
    id: 'directory', name: 'Teams and people', order: 30,
    remote: async (term, { user }, ask) => (await import('../screens/search/remotes')).directory(term, user, ask),
  }],
}
