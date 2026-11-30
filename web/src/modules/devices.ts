// Sync devices: the "Connect a device" page a sync client opens in the
// browser (/connect/<grant>), and Settings, Devices. A part, not an app:
// it has no place in the launcher.
import { lazyNamed, lazyScreen, type HearthModule } from '../shell/modules'

export const devices: HearthModule = {
  id: 'devices', name: 'Devices', icon: 'monitor', route: '/connect', order: 95, kind: 'part',
  screen: lazyScreen(() => import('../screens/devices/Connect')),
  settings: [
    { id: 'devices', title: 'Devices', icon: 'monitor', order: 45, component: lazyNamed(() => import('../screens/devices/Devices'), 'Devices') },
  ],
}
