// Administration: the system, users, groups, mail, jobs, the audit log, the weekly summary
// and the design system's catalogue (other modules add their own
// sections), for admins only.
import { lazyNamed, type HearthModule } from '../shell/modules'

const sections = () => import('../screens/admin/Admin')
// System and Mail server share one chunk (and its stylesheet): one entry
// on the first page instead of two.
const system = () => import('../screens/admin/System')

export const admin: HearthModule = {
  id: 'admin', name: 'Administration', short: 'Admin', icon: 'shield', route: '/admin', order: 95, kind: 'page',
  // A group's admins see Administration too, with Invitations alone.
  visible: (u) => u.isAdmin || u.groupAdmin,
  screen: lazyNamed(() => import('../shell/Sections'), 'AdminScreen'),
  admin: [
    // How the server and Hearth are doing (internal/sysinfo); after Users,
    // which stays the section Administration opens on.
    { id: 'system', title: 'System', icon: 'activity', order: 12, component: lazyNamed(system, 'System') },
    { id: 'users', title: 'Users', icon: 'user', order: 10, component: lazyNamed(sections, 'UsersSection') },
    { id: 'invites', title: 'Invitations', icon: 'mail', order: 15, groupAdmins: true, component: lazyNamed(sections, 'Invites') },
    { id: 'security', title: 'Security', icon: 'shield', order: 25, component: lazyNamed(sections, 'Security') },
    // The organisation's identity provider (docs/plans/organisations.md, O10a).
    { id: 'signin', title: 'Sign-in', icon: 'key', order: 26, component: lazyNamed(() => import('../screens/admin/SignInProvider'), 'SignInProvider') },
    // The outgoing mail's settings (read-only) and a test message.
    { id: 'mail-server', title: 'Mail server', icon: 'send', order: 26.5, component: lazyNamed(system, 'MailServer') },
    // New members' Hearth Mail mailboxes (internal/mailprov).
    { id: 'mailboxes', title: 'Mailboxes', icon: 'mail', order: 27, component: lazyNamed(() => import('../screens/admin/Mailboxes'), 'Mailboxes') },
    // Legal holds (docs/plans/organisations.md, O7).
    { id: 'holds', title: 'Legal holds', icon: 'lock', order: 28, component: lazyNamed(() => import('../screens/admin/Holds'), 'Holds') },
    { id: 'groups', title: 'Groups', icon: 'users', order: 20, component: lazyNamed(sections, 'Groups') },
    // Hearth's own native app builds (internal/appreleases).
    { id: 'apps', title: 'Get the apps', icon: 'device', order: 45, component: lazyNamed(() => import('../screens/admin/Apps'), 'Apps') },
    // What people sent from the native apps (internal/appreports).
    { id: 'app-reports', title: 'Problem reports', icon: 'alert', order: 45.5, component: lazyNamed(() => import('../screens/admin/AppReports'), 'AppReports') },
    // Which certificate signs the contacts and calendars profile the
    // native apps install (the profile signer, cmd/hearth-signer).
    { id: 'profile-signing', title: 'Profile signing', icon: 'key', order: 46, component: lazyNamed(() => import('../screens/admin/ProfileSigning'), 'ProfileSigning') },
    { id: 'jobs', title: 'Jobs', icon: 'clock', order: 50, component: lazyNamed(sections, 'Jobs') },
    { id: 'audit', title: 'Audit log', icon: 'list', order: 60, component: lazyNamed(sections, 'Audit') },
    { id: 'digest', title: 'Weekly summary', icon: 'mail', order: 65, component: lazyNamed(() => import('../screens/admin/Digest'), 'Digest') },
    // The design system's catalogue (docs/design-system.md).
    { id: 'design', title: 'Design system', icon: 'palette', order: 99, component: lazyNamed(() => import('../screens/admin/Design'), 'Design') },
  ],
}
