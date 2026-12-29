// Settings, Devices: the computers and phones that sync with Hearth
// (docs/sync-api.md 3.6). Each shows its name, system, when and from where
// it was last seen; removing one ends its sign-in at once (the server asks
// for the password first when the last confirmation is old).
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { ago } from '../../lib/format'
import { useUsable } from '../../lib/usable'
import { SettingRow, SettingsGroup } from '../../shell/Sections'
import { ask, Button, Empty, ErrorText, useAction } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import { iso, systemIcon, systemName } from './devices'

type Device = Schemas['SyncDeviceInfo']

export function Devices() {
  const { data, error, reload } = useData(() => api<Schemas['DevicesOutputBody']>('GET', '/security/devices'))
  const remove = useAction(async (d: Device) => {
    if (!(await ask(`Remove ${d.name}? It stops syncing.`, 'Remove'))) return
    await api('DELETE', `/security/devices/${encodeURIComponent(d.id)}`)
    await reload()
  })
  useUsable(data !== null)
  if (!data) return <Waiting error={error} retry={reload} />
  const list = data.devices ?? []
  return (
    <div className="stack">
      <ErrorText error={remove.error} />
      <SettingsGroup label="Devices" list={list.length > 0}>
        {list.length === 0 ? <Empty icon="monitor" text="No devices" /> : list.map((d) => (
          <SettingRow item key={d.id} icon={systemIcon(d.platform)} title={d.name} detail={seen(d)}>
            <Button kind="ghost" onClick={() => remove.run(d)}>Remove</Button>
          </SettingRow>
        ))}
      </SettingsGroup>
    </div>
  )
}

// seen is the line under a device's name: its system, then when and from
// where it was last seen.
function seen(d: Device): string {
  const parts = [systemName(d.platform)]
  parts.push(d.lastSeen == null ? 'Not used yet' : ago(iso(d.lastSeen)))
  if (d.lastAddress) parts.push(d.lastAddress)
  return parts.join(' · ')
}
