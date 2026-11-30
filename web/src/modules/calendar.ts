// Calendar: day, week, month and agenda, and the time zone setting.
import { lazyNamed, lazyScreen, type HearthModule } from '../shell/modules'
import { inFiles, inOverview, inToday } from '../home/views'

export const calendar: HearthModule = {
  id: 'calendar', name: 'Calendar', icon: 'calendar', route: '/calendar', order: 20, kind: 'app', group: 'organise',
  screen: lazyScreen(() => import('../screens/calendar/Calendar')),
  sections: [{ id: 'upcoming-events', title: 'Events', icon: 'calendar', views: { files: inFiles('side', 10, 'Agenda'), overview: inOverview(50, 'Calendar'), today: inToday('lead', 10, 'Next') } }],
  firstSteps: [{ id: 'event', label: 'Add an event', icon: 'calendar', order: 30, href: '/calendar', done: (s) => s.events }],
  settings: [
    { id: 'time-zone', title: 'Time zone', icon: 'clock', order: 70, component: lazyNamed(() => import('../screens/settings/Settings'), 'TimeZone') },
  ],
}
