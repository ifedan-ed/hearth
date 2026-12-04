// Immich: a person's own Immich, connected in Settings with their own API
// key (internal/immichlive). No screen of its own: its photos are offered
// in the attach and insert pickers (Talk, Mail, Notes, Spaces), and Files
// offers Send to Immich and Open in Immich on a picture. Nothing is
// mirrored or indexed.
import { lazyNamed, type HearthModule } from '../shell/modules'

const sections = () => import('../screens/immich/Settings')

export const immich: HearthModule = {
  id: 'immich', name: 'Immich', icon: 'photos', order: 98, kind: 'part',
  settings: [
    { id: 'immich', title: 'Immich', icon: 'photos', order: 28, component: lazyNamed(sections, 'Personal'), visible: (u) => u.kind !== 'guest' },
  ],
  admin: [
    { id: 'immich', title: 'Immich', icon: 'photos', order: 18, component: lazyNamed(sections, 'Admin') },
  ],
}
