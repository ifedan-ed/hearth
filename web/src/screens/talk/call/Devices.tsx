// The call's Devices dialog (LiveView.tsx): the microphone, the camera
// and (where the browser lets a page choose) the speaker. Its own chunk,
// loaded on the first press of Devices.
import { useEffect, useState } from 'react'
import { RoomEvent } from 'livekit-client'
import { Dialog } from '../../../ui/ui'
import * as live from './live'

// Devices picks the microphone, the camera and (where the browser lets a
// page choose) the speaker.
export default function Devices({ onClose }: { onClose: () => void }) {
  const [list, setList] = useState<Record<string, MediaDeviceInfo[]>>({})
  // Listed on opening, and again while open when a device comes or goes
  // (a headset plugged in or out).
  useEffect(() => {
    const read = () => void Promise.all((['audioinput', 'videoinput', 'audiooutput'] as const)
      .map((k) => live.devices(k).then((d) => [k, d] as const).catch(() => [k, []] as const)))
      .then((all) => setList(Object.fromEntries(all)))
    read()
    const room = live.lkRoom()
    room?.on(RoomEvent.MediaDevicesChanged, read)
    return () => {
      room?.off(RoomEvent.MediaDevicesChanged, read)
    }
  }, [])
  const room = live.lkRoom()
  const rows: Array<[MediaDeviceKind, string]> = [['audioinput', 'Microphone'], ['videoinput', 'Camera'], ['audiooutput', 'Speaker']]
  return (
    <Dialog open title="Devices" onClose={onClose}>
      <div className="stack">
        {rows.filter(([k]) => (list[k]?.length ?? 0) > 0).map(([k, label]) => (
          <label key={k} className="field">
            <span>{label}</span>
            <select value={room?.getActiveDevice(k) ?? ''} onChange={(e) => void live.useDevice(k, e.target.value)}>
              {list[k].map((d, i) => <option key={d.deviceId || i} value={d.deviceId}>{d.label || `${label} ${i + 1}`}</option>)}
            </select>
          </label>
        ))}
      </div>
    </Dialog>
  )
}
