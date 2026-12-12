// Teams: one's teams and their members, the Teams section of Home's
// Overview, and the header search's People: teams and people of the
// directory, then the person's contacts (when they have Contacts).
import { type HearthModule, lazyRemote, lazyScreen } from '../shell/modules'
import { inOverview } from '../home/views'

export const teams: HearthModule = {
  id: 'teams', name: 'Teams', icon: 'users', route: '/teams', order: 90, kind: 'app', group: 'organise',
  screen: lazyScreen(() => import('../screens/Teams')),
  sections: [{ id: 'teams', title: 'Teams', icon: 'users', views: { overview: inOverview(70, 'Teams') } }],
  search: [{
    id: 'people', name: 'People', order: 28,
    remote: lazyRemote(() => import('../screens/search/contents'), 'people'),
  }],
}
