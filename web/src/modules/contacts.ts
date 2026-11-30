// Contacts: address books, groups and cards.
import { lazyScreen, type HearthModule } from '../shell/modules'

export const contacts: HearthModule = {
  id: 'contacts', name: 'Contacts', icon: 'contacts', route: '/contacts', order: 30, kind: 'app', group: 'organise',
  screen: lazyScreen(() => import('../screens/contacts/Contacts')),
}
