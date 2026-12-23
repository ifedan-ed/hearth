// The call's Devices dialog (LiveView.tsx): the microphone with its level,
// the camera and (where the browser lets a page choose) the speaker with a
// test sound. Its own chunk, loaded on the first press of Devices or of an
// arrow beside the microphone or the camera.
import { useEffect, useState, useSyncExternalStore } from 'react'
import { RoomEvent, supportsAudioOutputSelection, Track } from 'livekit-client'
import { Button, Dialog } from '../../../ui/ui'
import { testSound } from './hear'
import Level from './Level'
import * as live from './live'
import { keep } from './picks'

// first is the row whose arrow was pressed ('microphone', 'camera'); it
// has the focus.
export default function Devices({ first, onClose }: { first: string; onClose: () => void }) {
  const [list, setList] = useState<Record<string, MediaDeviceInfo[]>>({})
  // Enumeration can list outputs even when the SDK cannot route to
  // one. Show the system route in that case, and keep inputs selectable.
  const speaker = supportsAudioOutputSelection()
  const [unavailable, setUnavailable] = useState('')
  const [trying, setTrying] = useState(false)
  // Drawn again as the call is: a device changed, the microphone muted.
  const l = useSyncExternalStore(live.subscribe, live.getLive)
  // Listed on opening, and again while open when a device comes or goes
  // (a headset plugged in or out).
  useEffect(() => {
    const kinds: MediaDeviceKind[] = ['audioinput', 'videoinput']
    if (speaker) kinds.push('audiooutput')
    let latest = 0
    const read = async () => {
      const n = ++latest
      const all = await Promise.all(kinds.map((k) =>
        live.devices(k).then((d) => [k, d] as const).catch(() => [k, []] as const)))
      if (n === latest) setList(Object.fromEntries(all))
    }
    void read()
    const room = live.lkRoom()
    room?.on(RoomEvent.MediaDevicesChanged, read)
    return () => {
      ++latest
      room?.off(RoomEvent.MediaDevicesChanged, read)
    }
  }, [speaker])
  const room = live.lkRoom()
  const mic = l?.mic ? room?.localParticipant.getTrackPublication(Track.Source.Microphone)?.track?.mediaStreamTrack : undefined
  const rows: Array<[MediaDeviceKind, string]> = [['audioinput', 'Microphone'], ['videoinput', 'Camera'], ['audiooutput', 'Speaker']]
  const test = async () => {
    setUnavailable('')
    setTrying(true)
    await testSound(room?.getActiveDevice('audiooutput')).catch(() => setUnavailable('Speaker'))
    setTrying(false)
  }
  return (
    <Dialog open title="Devices" onClose={onClose}>
      <div className="stack">
        {rows.filter(([k]) => (list[k]?.length ?? 0) > 0).map(([k, label]) => (
          <div key={k} className="field">
            <label htmlFor={`call-${k}`}>{label}</label>
            <div className="call-device">
              <select id={`call-${k}`} autoFocus={label.toLowerCase() === first} value={room?.getActiveDevice(k) ?? ''} onChange={async (e) => {
                const id = e.target.value
                setUnavailable('')
                const ok = await live.useDevice(k, id)
                if (ok) keep({ [k]: id })
                else if (ok === false) setUnavailable(label)
              }}>
                {list[k].map((d, i) => <option key={d.deviceId || i} value={d.deviceId}>{d.label || `${label} ${i + 1}`}</option>)}
              </select>
              {k === 'audiooutput' && <Button onClick={() => void test()} disabled={trying}>Test</Button>}
            </div>
            {k === 'audioinput' && <Level track={mic} />}
          </div>
        ))}
        {!speaker && <p className="muted">Use your device’s audio controls to switch speakers.</p>}
        {unavailable && <p role="status">{unavailable} unavailable. Check the connection or choose another device.</p>}
      </div>
    </Dialog>
  )
}
