// Dictate, voice typing: no screen of its own. The microphone button
// (ui/dictate) sits in the text fields of other modules; this registers
// its settings: a person's language and model, and the admins' default
// model.
import { lazyNamed, type HearthModule } from '../shell/modules'

const sections = () => import('../screens/dictate/Settings')

export const dictate: HearthModule = {
  id: 'dictate', name: 'Dictate', icon: 'mic', order: 97, kind: 'part',
  settings: [
    { id: 'dictate', title: 'Dictate', icon: 'mic', order: 27, component: lazyNamed(sections, 'Personal') },
  ],
  admin: [
    { id: 'dictate', title: 'Dictate', icon: 'mic', order: 17, component: lazyNamed(sections, 'Admin') },
  ],
}
