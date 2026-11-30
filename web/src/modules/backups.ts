// Backups: the server's own backup in Administration (internal/backup),
// and each person's copies of their files to their own storage in
// Settings. Screens in web/src/screens/backups.
import { lazyNamed, type HearthModule } from '../shell/modules'

const admin = () => import('../screens/backups/Admin')
const personal = () => import('../screens/backups/Personal')

export const backups: HearthModule = {
  id: 'backups', name: 'Backups', icon: 'archive', order: 87, kind: 'part',
  settings: [{ id: 'backups', title: 'Backups', icon: 'archive', order: 65, component: lazyNamed(personal, 'PersonalBackups'), visible: (u) => u.kind !== 'guest' }],
  admin: [{ id: 'backups', title: 'Backups', icon: 'archive', order: 55, component: lazyNamed(admin, 'AdminBackups') }],
}
