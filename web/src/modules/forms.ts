// Forms (internal/forms): forms people fill in signed in or through a
// link, whose answers are rows of a table, as Google Forms and Microsoft
// Forms; in the launcher's Work group after Tables, so the grid's first
// apps stay the everyday ones. Its screen's code loads only when it
// opens; the fill page is the server's own (/p/f/<token>).
import { lazyScreen, type HearthModule } from '../shell/modules'

export const forms: HearthModule = {
  id: 'forms', name: 'Forms', icon: 'forms', route: '/forms', order: 69, kind: 'app', group: 'work', reach: '/forms/answer/',
  screen: lazyScreen(() => import('../screens/forms/Forms')),
}
