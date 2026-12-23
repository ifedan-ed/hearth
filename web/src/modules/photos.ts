// Photos: no app of its own any more (Maintainer, 2026-12-04). Its timeline is
// Files' Timeline view; the app-menu entry (for people who use it:
// internal/httpapi auth.go) and every old Photos address open that view
// over all of Files.
import { lazyScreen, type HearthModule } from '../shell/modules'

export const photos: HearthModule = {
  id: 'photos', name: 'Photos', icon: 'photos', route: '/photos', order: 55, kind: 'app', group: 'media', reach: '/photos',
  screen: lazyScreen(() => import('../screens/photos/Redirect')),
  describe: () => 'Files, the timeline',
}
