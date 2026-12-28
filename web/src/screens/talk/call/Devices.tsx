// Choosing a call's devices (DevicesButton.tsx), its own chunk, loaded on the
// first press: the menu over the arrow beside the microphone (microphones
// and speakers) or the camera, and the Devices window, with the
// microphone's level and the speaker's test sound, which a phone opens
// from its bar and a computer from the microphone's menu.
import { lazy, Suspense, useEffect, useRef, useState, useSyncExternalStore, type KeyboardEvent } from 'react'
import { RoomEvent, supportsAudioOutputSelection, Track } from 'livekit-client'
import { useDismiss } from '../../../lib/dismiss'
import { Icon } from '../../../ui/icons'
import { Button, Dialog } from '../../../ui/ui'
import { offered } from './background/choice'
import { testSound } from './hear'
import Level from './Level'
import * as live from './live'
import { keep } from './picks'
import '../../../ui/rowmenu.css'
import './devices.css'

const InCall = lazy(() => import('./background/InCall'))
const Background = lazy(() => import('./background/Background'))

const NAMES = { audioinput: 'Microphone', videoinput: 'Camera', audiooutput: 'Speaker' } satisfies Record<MediaDeviceKind, string>

// first is whose arrow was pressed ('microphone', 'camera'), or nothing for
// the window at once; from the button pressed, which has the focus again
// at the end.
export default function Devices({ first = '', from, onClose }: { first?: string; from: HTMLElement; onClose: () => void }) {
  const [open, setOpen] = useState(!first)
  return open ? <Panel first={first} from={from} onClose={onClose} />
    : <Menu kinds={first === 'camera' ? ['videoinput'] : ['audioinput', 'audiooutput']} from={from} onClose={onClose} onMore={() => setOpen(true)} />
}

// useDevices is the devices to choose from (null until they are read) and
// what choosing one does: used at once, and kept for the next call.
function useDevices() {
  const [list, setList] = useState<Partial<Record<MediaDeviceKind, MediaDeviceInfo[]>> | null>(null)
  // Enumeration can list outputs even when the SDK cannot route to
  // one. Show the system route in that case, and keep inputs selectable.
  const speaker = supportsAudioOutputSelection()
  // unavailable: what could not be used, in words.
  const [unavailable, setUnavailable] = useState('')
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
  const choose = async (k: MediaDeviceKind, id: string) => {
    setUnavailable('')
    const ok = await live.useDevice(k, id)
    if (ok) keep({ [k]: id })
    else if (ok === false) setUnavailable(NAMES[k])
    return ok
  }
  const room = live.lkRoom()
  // The one in use; a browser that names none uses its first.
  const used = (k: MediaDeviceKind) => {
    const id = room?.getActiveDevice(k)
    return list?.[k]?.some((d) => d.deviceId === id) ? id : list?.[k]?.[0]?.deviceId
  }
  return { l, room, list, speaker, unavailable, setUnavailable, choose, used }
}

const nameOf = (d: MediaDeviceInfo, k: MediaDeviceKind, i: number) => d.label || `${NAMES[k]} ${i + 1}`

// Menu is what an arrow opens over itself. The arrow keys, Home and End
// move in it; Escape, Tab or a press elsewhere closes it, and so does a
// choice, once it is in use. One that cannot be used is said in place.
function Menu({ kinds, from, onClose, onMore }: { kinds: MediaDeviceKind[]; from: HTMLElement; onClose: () => void; onMore: () => void }) {
  const { list, speaker, unavailable, choose, used } = useDevices()
  const menu = useRef<HTMLDivElement>(null)
  useDismiss(true, onClose, useRef(from.parentElement), useRef(from))
  // The one in use has the focus as the menu opens, and again when the
  // devices change under it.
  useEffect(() => {
    const el = menu.current
    if (el && !el.contains(document.activeElement)) (el.querySelector<HTMLElement>('[aria-checked=true]') ?? el).focus()
  }, [list])
  const keys = (e: KeyboardEvent) => {
    if (e.key === 'Tab') {
      // From the arrow the browser goes on to the next control.
      from.focus()
      return onClose()
    }
    const items = [...menu.current!.querySelectorAll<HTMLElement>('[role^=menuitem]')]
    const i = items.indexOf(document.activeElement as HTMLElement)
    const to = { ArrowDown: (i + 1) % items.length, ArrowUp: i < 0 ? -1 : i - 1, Home: 0, End: -1 }[e.key]
    if (to === undefined) return
    e.preventDefault()
    items.at(to)?.focus()
  }
  const pick = async (k: MediaDeviceKind, id: string) => {
    // Gone from the page: closed meanwhile, and perhaps another is open.
    if (!await choose(k, id) || !menu.current) return
    from.focus()
    onClose()
  }
  if (!list) return null
  return (
    <div ref={menu} className="rowmenu call-menu" role="menu" tabIndex={-1} data-surface="menu" aria-label={kinds.map((k) => NAMES[k]).join(' and ')} onKeyDown={keys}>
      {kinds.map((k) => k in list && (
        <div key={k} role="group" aria-label={NAMES[k]}>
          <div className="call-menu-head" aria-hidden="true">{NAMES[k]}</div>
          {list[k]?.map((d, i) => (
            <button key={d.deviceId || i} type="button" role="menuitemradio" aria-checked={d.deviceId === used(k)} onClick={() => void pick(k, d.deviceId)}>
              <span className="call-menu-tick">{d.deviceId === used(k) && <Icon name="check" size={18} />}</span>
              <span className="call-menu-name">{nameOf(d, k, i)}</span>
            </button>
          ))}
          {!list[k]?.length && <p className="call-menu-none">None connected</p>}
        </div>
      ))}
      {unavailable && <p className="call-menu-none" role="status">{unavailable} unavailable. Check the connection or choose another device.</p>}
      {kinds[0] === 'audioinput' && <>
        <hr />
        <button type="button" role="menuitem" onClick={onMore}><span className="call-menu-tick" />{speaker ? 'Test microphone and speaker' : 'Test microphone'}</button>
      </>}
      {kinds[0] === 'videoinput' && offered() && <Suspense><InCall /></Suspense>}
    </div>
  )
}

// Panel is the Devices window. first: the row that has the focus.
function Panel({ first, from, onClose }: { first: string; from: HTMLElement; onClose: () => void }) {
  const { l, room, list, speaker, unavailable, setUnavailable, choose, used } = useDevices()
  const [trying, setTrying] = useState(false)
  // Once the window is gone from the page, which holds the focus until then.
  useEffect(() => () => from.focus(), [from])
  const mic = l?.mic ? room?.localParticipant.getTrackPublication(Track.Source.Microphone)?.track?.mediaStreamTrack : undefined
  const test = async () => {
    setUnavailable('')
    setTrying(true)
    await testSound(room?.getActiveDevice('audiooutput')).catch(() => setUnavailable('Speaker'))
    setTrying(false)
  }
  const kinds: MediaDeviceKind[] = ['audioinput', 'videoinput', 'audiooutput']
  return (
    <Dialog open title="Devices" onClose={onClose}>
      <div className="stack">
        {list && kinds.filter((k) => list[k]?.length).map((k) => (
          <div key={k} className="field">
            <label htmlFor={`call-${k}`}>{NAMES[k]}</label>
            <div className="call-device">
              <select id={`call-${k}`} autoFocus={NAMES[k].toLowerCase() === first} value={used(k)} onChange={(e) => void choose(k, e.target.value)}>
                {list[k]?.map((d, i) => <option key={d.deviceId || i} value={d.deviceId}>{nameOf(d, k, i)}</option>)}
              </select>
              {k === 'audiooutput' && <Button onClick={() => void test()} disabled={trying}>Test</Button>}
            </div>
            {k === 'audioinput' && <Level track={mic} />}
          </div>
        ))}
        {!first && list?.videoinput?.length && offered() ? (
          <Suspense><Background onChange={() => void import('./background/sending').then((m) => m.change())} /></Suspense>
        ) : null}
        {!speaker && <p className="muted">Use your device’s audio controls to switch speakers.</p>}
        {unavailable && <p role="status">{unavailable} unavailable. Check the connection or choose another device.</p>}
      </div>
    </Dialog>
  )
}
