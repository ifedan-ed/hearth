// Theming: the admins' Theming section (name, colours, background,
// images, links) and each person's Appearance (theme, dyslexia font,
// their own colour and background). It has no screen of its own: its
// sections live in Settings and Administration.
import { lazyNamed, type HearthModule } from '../shell/modules'

export const theming: HearthModule = {
  id: 'theming', name: 'Theming', icon: 'palette', order: 96, kind: 'part',
  settings: [
    { id: 'appearance', title: 'Appearance', icon: 'palette', order: 25, component: lazyNamed(() => import('../screens/settings/Appearance'), 'Appearance') },
  ],
  admin: [
    { id: 'theming', title: 'Theming', icon: 'palette', order: 15, component: lazyNamed(() => import('../screens/admin/Theming'), 'Theming') },
  ],
}
