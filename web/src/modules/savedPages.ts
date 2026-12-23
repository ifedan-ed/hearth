// Saved pages (internal/savedpages): a person's own page archive
// (ArchiveBox), connected in Settings with their own key, and then a view
// of Files. The administrators only offer its address.
import { lazyNamed, lazyScreen, type HearthModule } from '../shell/modules'

const sections = () => import('../screens/saved/Settings')

export const savedPages: HearthModule = {
  id: 'saved', name: 'Saved pages', icon: 'archive', order: 52, kind: 'part',
  available: (b) => !!b.savedPages,
  hosted: {
    host: 'files', path: '/files/saved', view: lazyScreen(() => import('../screens/saved/SavedPages')),
    nav: [{ id: 'saved', title: 'Saved pages', icon: 'archive', href: '/files/saved' }],
  },
  settings: [{ id: 'saved-pages', title: 'Saved pages', icon: 'archive', order: 28.5, component: lazyNamed(sections, 'Personal'), visible: (u) => u.kind !== 'guest' }],
  admin: [{ id: 'saved-pages', title: 'Saved pages', icon: 'archive', order: 18.5, component: lazyNamed(sections, 'Admin') }],
}
