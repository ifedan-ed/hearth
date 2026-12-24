// Meetings (internal/meetings): the person's coming and past meetings,
// whichever service holds them, in one place to look them up; in the
// launcher beside Calendar. Making an event stays in Calendar and booking
// pages in Appointments.
import { lazyScreen, type HearthModule } from '../shell/modules'

export const meetings: HearthModule = {
  id: 'meetings', name: 'Meetings', icon: 'video', route: '/meetings', order: 21, kind: 'app', group: 'organise',
  screen: lazyScreen(() => import('../screens/meetings/Meetings')),
}
