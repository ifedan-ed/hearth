// The Copilot: a panel beside every app (the header's sparkles button),
// its full screen (/copilot: the history and the chats, shared chats),
// opened from the panel or as an app of its own from the launcher
// (Maintainer, 2026-11-26), and its settings. The server lists the app, and
// says the panel is there, exactly when it is available to the person
// (set up, on, and not a guest). Its place is right after Files (Maintainer,
// 2026-11-29: "Copilot not in menu as app yet"): among the launcher's
// first eight for everyone who follows Hearth's order, and beside Files
// in an order of one's own that does not name it (shell/appOrder.ts).
import type { Boot } from '../api/client'
import { lazyNamed, lazyScreen, type HearthModule } from '../shell/modules'

const sections = () => import('../screens/copilot/Settings')
const on = (b: Boot) => b.copilot

export const copilot: HearthModule = {
  id: 'copilot', name: 'Copilot', icon: 'sparkles', route: '/copilot', order: 52, kind: 'app', group: 'work',
  screen: lazyScreen(() => import('../screens/copilot/Copilot')),
  panels: [{
    id: 'copilot', label: 'Copilot', icon: 'sparkles', order: 10,
    component: lazyScreen(() => import('../screens/copilot/Panel')),
    visible: on,
  }],
  settings: [
    { id: 'copilot', title: 'Copilot', icon: 'sparkles', order: 28, component: lazyNamed(sections, 'Personal'), visible: (u) => u.kind !== 'guest' },
  ],
  admin: [
    { id: 'copilot', title: 'Copilot', icon: 'sparkles', order: 16, component: lazyNamed(sections, 'Admin') },
  ],
}
