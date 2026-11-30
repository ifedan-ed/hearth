// Home (/): the first page after signing in. Its frame is the one eager
// screen; the layout a person chose (Appearance; the admins' default in
// Theming) is a chunk the server links in the page, and its sections are
// the other modules' registrations (web/src/home). The Overview layout is
// also Settings, Account.
import { Account, Home } from '../home/Home'
import type { HearthModule } from '../shell/modules'

export const home: HearthModule = {
  id: 'home', name: 'Dashboard', icon: 'dashboard', route: '/', order: 0, kind: 'app',
  screen: Home,
  settings: [{ id: 'account', title: 'Account', icon: 'user', order: 5, component: Account }],
}
