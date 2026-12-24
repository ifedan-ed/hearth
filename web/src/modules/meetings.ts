// Meetings (internal/meetings): the person's coming and past meetings,
// whichever service holds them, in one place to look them up; in the
// launcher after Appointments, so the grid's first apps stay the everyday
// ones (after Calendar it pushed the Copilot out of the first eight).
// Making an event stays in Calendar and booking pages in Appointments.
import { lazyScreen, type HearthModule } from '../shell/modules'

export const meetings: HearthModule = {
  id: 'meetings', name: 'Meetings', icon: 'video', route: '/meetings', order: 67, kind: 'app', group: 'organise',
  screen: lazyScreen(() => import('../screens/meetings/Meetings')),
}
