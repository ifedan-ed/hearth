// Administration: the system, users, groups, mail, jobs, the audit log, the weekly summary
// and the design system's catalogue (other modules add their own
// sections), for admins only.
// Its own sections are listed in screens/admin/sections.ts, which only
// Administration's lazy screen loads: they cost the first page nothing.
import { lazyNamed, type HearthModule } from '../shell/modules'

export const admin: HearthModule = {
  id: 'admin', name: 'Administration', short: 'Admin', icon: 'shield', route: '/admin', order: 95, kind: 'page',
  // A group's admins see Administration too, with Invitations alone.
  visible: (u) => u.isAdmin || u.groupAdmin,
  screen: lazyNamed(() => import('../shell/Sections'), 'AdminScreen'),
}
