// The search page (/search?q=&group=): the header's search at full size,
// one group paged through (screens/search/SearchScreen.tsx). A part with a
// screen of its own: reached from the header's search box, never listed
// in the launcher.
import { lazyScreen, type HearthModule } from '../shell/modules'

export const search: HearthModule = {
  id: 'search', name: 'Search', icon: 'search', route: '/search', order: 97, kind: 'part',
  screen: lazyScreen(() => import('../screens/search/SearchScreen')),
}
