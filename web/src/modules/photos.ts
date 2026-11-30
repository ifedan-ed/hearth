// Photos (docs/photos.md, roadmap phase 8b): a timeline over the pictures
// and videos already in Files, in its own app-menu group, Media (Maintainer,
// 2026-11-24). The server lists it for people who use it (a Photos folder,
// or Photos opened once: internal/httpapi auth.go). Everything it draws
// loads when /photos is first opened; nothing is added to the first page
// but this registration and its icon.
import { lazyScreen, type HearthModule } from '../shell/modules'

export const photos: HearthModule = {
  id: 'photos', name: 'Photos', icon: 'photos', route: '/photos', order: 55, kind: 'app', group: 'media',
  screen: lazyScreen(() => import('../screens/photos/Screen')),
  describe: (path) => (path.startsWith('/photos/') ? 'Photos, ' + path.slice(8) : 'Photos, the timeline'),
}
