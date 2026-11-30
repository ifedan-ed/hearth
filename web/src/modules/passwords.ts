// Passwords (roadmap phase 8, internal/passwords): Hearth's Bitwarden
// client in front of Vaultwarden. The registration gives the app and the
// header's search, which finds items only while the vault is unlocked in
// this tab (screens/passwords/live.ts; the vault's own code loads only
// when Passwords opens). No dashboard widget: secrets do not belong on it.
import { lazyScreen, type HearthModule } from '../shell/modules'
import { findItems } from '../screens/passwords/live'

export const passwords: HearthModule = {
  id: 'passwords', name: 'Passwords', icon: 'key', route: '/passwords', order: 120, kind: 'app', group: 'tools',
  screen: lazyScreen(() => import('../screens/passwords/PasswordsScreen')),
  search: [{ id: 'passwords', name: 'Passwords', order: 60, local: (term) => findItems(term) }],
}
