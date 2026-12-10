// Mail: every mailbox's mail, and mail in the header's search.
import { lazyScreen, type HearthModule } from '../shell/modules'
import { inFiles, inToday } from '../home/views'

export const mail: HearthModule = {
  id: 'mail', name: 'Mail', icon: 'mail', route: '/mail', order: 10, kind: 'app', group: 'communicate',
  screen: lazyScreen(() => import('../screens/mail/Mail')),
  sections: [{ id: 'important-mail', title: 'Unread mail', icon: 'mail', views: { files: inFiles('side', 40, 'Unread'), today: inToday('side', 10, 'Unread') } }],
  firstSteps: [{ id: 'mail', label: 'Connect your mailbox', icon: 'mail', order: 20, href: '/mail', done: (s) => s.mail }],
  search: [{
    id: 'mail', name: 'Mail', order: 10,
    // Asks every mailbox's server, so it is the slowest provider; the
    // others show first.
    few: 6,
    remote: async (term, _ctx, ask) => (await import('../screens/search/remotes')).mail(term, ask),
  }],
}
