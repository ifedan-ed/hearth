// Tables (internal/tables): one's own tables and those shared with one,
// as Microsoft Lists and Airtable; in the launcher's Work group, placed
// after Deck's neighbours so the grid's first apps stay the everyday
// ones. Its screen's code (the grid) loads only when it opens.
import { lazyScreen, type HearthModule } from '../shell/modules'

export const tables: HearthModule = {
  id: 'tables', name: 'Tables', icon: 'tables', route: '/tables', order: 68, kind: 'app', group: 'work',
  screen: lazyScreen(() => import('../screens/tables/Tables')),
}
