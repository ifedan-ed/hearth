// Photos: the timeline of all of a person's pictures and videos, with
// their Immich beside it (screens/photos/Photos.tsx). A folder's own
// timeline is a view of the folder in Files, with the same code.
import { lazyScreen, type HearthModule } from '../shell/modules'

export const photos: HearthModule = {
  id: 'photos', name: 'Photos', icon: 'photos', route: '/photos', order: 55, kind: 'app', group: 'media',
  screen: lazyScreen(() => import('../screens/photos/Photos')),
}
