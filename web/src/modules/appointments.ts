// Appointments (internal/appointments): booking pages people book a time
// on without signing in, and date polls, as Microsoft Bookings and
// Calendly; in the launcher's Organise group after Deck, so the grid's
// first apps stay the everyday ones. Its screen's code loads only when it
// opens; the public pages are the server's own.
import { lazyScreen, type HearthModule } from '../shell/modules'

export const appointments: HearthModule = {
  id: 'appointments', name: 'Appointments', icon: 'appointments', route: '/appointments', order: 66, kind: 'app', group: 'organise',
  screen: lazyScreen(() => import('../screens/appointments/Appointments')),
}
