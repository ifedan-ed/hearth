// Encryption (phase 4a): one's keys in Settings, the admin's overview, and
// the Encryption section of a folder's details. Screens in web/src/crypt.
import { lazyNamed, type HearthModule } from '../shell/modules'

const keys = () => import('../crypt/Settings')
const folder = () => import('../crypt/Folder')

export const encryption: HearthModule = {
  id: 'encryption', name: 'Encryption', icon: 'lock', order: 85, kind: 'part',
  settings: [{ id: 'encryption', title: 'Encryption', icon: 'lock', order: 35, component: lazyNamed(keys, 'EncryptionSettings'), visible: (u) => u.kind !== 'guest' }],
  admin: [{ id: 'encryption', title: 'Encryption', icon: 'lock', order: 50, component: lazyNamed(folder, 'AdminEncryption') }],
  fileActions: {
    details: [{ id: 'encryption', label: 'Encryption', order: 15, accepts: (it) => it.isDir, component: lazyNamed(folder, 'EncryptionSection') }],
  },
}
