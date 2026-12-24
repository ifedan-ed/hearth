// Administration's own sections (modules/admin.ts is the module). Only
// Administration's screen (shell/Sections.tsx) imports this list, so the
// entries and their loaders stay off the first page; other modules still
// add their sections through their module's admin list.
import { lazyNamed, type Section } from '../../shell/modules'

const sections = () => import('./Admin')
// System, Mail server and Meetings share one chunk (and its stylesheet).
const system = () => import('./System')

export const adminSections: Section[] = [
  // How the server and Hearth are doing (internal/sysinfo); after Users,
  // which stays the section Administration opens on.
  { id: 'system', title: 'System', icon: 'activity', order: 12, component: lazyNamed(system, 'System') },
  { id: 'users', title: 'Users', icon: 'user', order: 10, component: lazyNamed(sections, 'UsersSection') },
  { id: 'invites', title: 'Invitations', icon: 'mail', order: 15, groupAdmins: true, component: lazyNamed(sections, 'Invites') },
  { id: 'security', title: 'Security', icon: 'shield', order: 25, component: lazyNamed(sections, 'Security') },
  // The organisation's identity provider (docs/plans/organisations.md, O10a).
  { id: 'signin', title: 'Sign-in', icon: 'key', order: 26, component: lazyNamed(() => import('./SignInProvider'), 'SignInProvider') },
  // The outgoing mail's settings (read-only) and a test message.
  { id: 'mail-server', title: 'Mail server', icon: 'send', order: 26.5, component: lazyNamed(system, 'MailServer') },
  // Which of Hearth's apps this server offers (internal/appswitch).
  { id: 'apps', title: 'Apps', icon: 'gridView', order: 13, component: lazyNamed(() => import('./Offered'), 'Offered') },
  // The meeting services: set up or not, and a connection test.
  { id: 'meetings', title: 'Meetings', icon: 'video', order: 26.7, component: lazyNamed(system, 'Meetings') },
  // New members' Hearth Mail mailboxes (internal/mailprov).
  { id: 'mailboxes', title: 'Mailboxes', icon: 'mail', order: 27, component: lazyNamed(() => import('./Mailboxes'), 'Mailboxes') },
  // Legal holds (docs/plans/organisations.md, O7).
  { id: 'holds', title: 'Legal holds', icon: 'lock', order: 28, component: lazyNamed(() => import('./Holds'), 'Holds') },
  { id: 'groups', title: 'Groups', icon: 'users', order: 20, component: lazyNamed(sections, 'Groups') },
  // What people sent from the native apps (internal/appreports).
  { id: 'app-reports', title: 'Problem reports', icon: 'alert', order: 45.5, component: lazyNamed(() => import('./AppReports'), 'AppReports') },
  // Which certificate signs the contacts and calendars profile the
  // native apps install (the profile signer, cmd/hearth-signer).
  { id: 'profile-signing', title: 'Profile signing', icon: 'key', order: 46, component: lazyNamed(() => import('./ProfileSigning'), 'ProfileSigning') },
  { id: 'jobs', title: 'Jobs', icon: 'clock', order: 50, component: lazyNamed(sections, 'Jobs') },
  { id: 'audit', title: 'Audit log', icon: 'list', order: 60, component: lazyNamed(sections, 'Audit') },
  { id: 'digest', title: 'Weekly summary', icon: 'mail', order: 65, component: lazyNamed(() => import('./Digest'), 'Digest') },
  // The design system's catalogue (docs/design-system.md).
  { id: 'design', title: 'Design system', icon: 'palette', order: 99, component: lazyNamed(() => import('./Design'), 'Design') },
]
