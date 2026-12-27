// Personal settings: the core sections (profile, password, security, app
// passwords, sessions), the shared settings screen that lists every
// module's sections, and settings in search.
import { inOverview } from '../home/views'
import { lazyNamed, type HearthModule } from '../shell/modules'

const sections = () => import('../screens/settings/Settings')

export const settings: HearthModule = {
  id: 'settings', name: 'Settings', icon: 'settings', route: '/settings', order: 90, kind: 'page',
  screen: lazyNamed(() => import('../shell/Sections'), 'SettingsScreen'),
  settings: [
    { id: 'profile', title: 'Profile', icon: 'user', order: 10, component: lazyNamed(sections, 'Profile') },
    { id: 'password', title: 'Password', icon: 'lock', order: 20, component: lazyNamed(sections, 'Password') },
    { id: 'meetings', title: 'Meetings', icon: 'video', order: 26.5, component: lazyNamed(sections, 'Meetings'), visible: (u) => u.kind !== 'guest' },
    { id: 'servers', title: 'Other servers', icon: 'globe', order: 27, component: lazyNamed(sections, 'Servers'), visible: (u) => u.kind !== 'guest' },
    // Guests sign in with a mailed code only: no second steps, passkeys
    // or app passwords to set up.
    { id: 'security', title: 'Two-factor and passkeys', icon: 'shield', order: 30, component: lazyNamed(sections, 'Security'), visible: (u) => u.kind !== 'guest' },
    { id: 'app-passwords', title: 'App passwords', icon: 'key', order: 40, component: lazyNamed(sections, 'AppPasswords'), visible: (u) => u.kind !== 'guest' },
    { id: 'sessions', title: 'Sessions', icon: 'device', order: 50, component: lazyNamed(sections, 'Sessions') },
    // The works Hearth shows from others (the dictionaries), with their
    // licences.
    { id: 'about', title: 'About', icon: 'info', order: 95, component: lazyNamed(sections, 'About') },
  ],
  // Where one is signed in: a section of Home's Overview, which Sessions
  // manages (Settings, Account leaves it out and links to Sessions).
  sections: [{ id: 'devices', title: 'Devices', icon: 'monitor', views: { overview: inOverview(40, 'Devices') } }],
  search: [{
    id: 'settings', name: 'Settings', order: 90,
    // Every module's settings sections, found as one types.
    local: (term, { user, apps, registry }) => registry.settings(user, apps).filter((s) => s.title.toLowerCase().includes(term))
      .map((s) => ({ href: `/settings/${s.id}`, title: s.title, sub: 'Settings', icon: s.icon })),
  }],
}
