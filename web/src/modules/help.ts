// Help: the manual (docs/manual) at /help, in the account menu. The user
// guide for everyone, the administration guide for admins only
// (screens/help/Help.tsx); its pages are chunks of their own, packed at
// build time (scripts/help-docs.mjs).
import { lazyScreen, type HearthModule } from '../shell/modules'

export const help: HearthModule = {
  id: 'help', name: 'Help', icon: 'info', route: '/help', order: 98, kind: 'page',
  screen: lazyScreen(() => import('../screens/help/Help')),
}
