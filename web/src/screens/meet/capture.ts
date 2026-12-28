// The microphone and camera before a meeting's call (Ready.tsx): what is
// on, the browser's leave for it, the devices there are, and what went
// wrong. Opening the page never makes the browser ask: a device opens by
// itself only when leave was given before; otherwise a press opens it.
// What is open here goes to the call as it is (take), so joining neither
// opens the camera a second time nor asks again. Everything else is let
// go of at once, so the camera's light tells the truth.
import { keep, picks } from '../talk/call/picks'
import type { Start } from '../talk/call/live'
import { chosen } from '../talk/call/background/choice'
import type { Cover } from '../talk/call/background/cover'

export type Kind = 'mic' | 'camera'
// Problem: refused by the person or the browser, no such device, held by
// another app, or pulled out; or the chosen background could not start.
export type Problem = 'blocked' | 'missing' | 'busy' | 'gone' | 'background'
// on: the call starts with it. An open one has its track; one that is on
// without a track (leave not given yet) is asked for on joining. picture
// is the camera as others will see it, with the chosen background.
export type Device = { on: boolean; asking: boolean; track?: MediaStreamTrack; problem?: Problem }
export type State = { mic: Device; camera: Device; list: MediaDeviceInfo[]; speaker: string; picture?: MediaStreamTrack }

const KINDS: Kind[] = ['mic', 'camera']
export const inputOf = { mic: 'audioinput', camera: 'videoinput' } as const

// constraints are the call's own (live.ts, roomOptions), so its track is
// as if it had opened it. exact: the person just chose this one.
function constraints(kind: Kind, exact: boolean): MediaTrackConstraints {
  const id = picks()[inputOf[kind]]
  const deviceId = id && id !== 'default' ? { deviceId: exact ? { exact: id } : { ideal: id } } : {}
  return kind === 'mic'
    ? { echoCancellation: true, noiseSuppression: true, autoGainControl: true, ...deviceId }
    : { width: 1280, height: 720, frameRate: 30, aspectRatio: 16 / 9, ...('deviceId' in deviceId ? deviceId : { facingMode: 'user' }) }
}

function problemOf(e: unknown): Problem {
  const name = e instanceof DOMException ? e.name : ''
  // A page without https has no devices at all.
  if (!navigator.mediaDevices || name === 'NotAllowedError' || name === 'SecurityError') return 'blocked'
  if (name === 'NotFoundError' || name === 'OverconstrainedError') return 'missing'
  return 'busy'
}

// leave is what the browser says of a device before it is asked for.
// Firefox before 131 knows neither name: a press then finds out.
async function leave(kind: Kind): Promise<PermissionState> {
  try {
    return (await navigator.permissions.query({ name: (kind === 'mic' ? 'microphone' : 'camera') as PermissionName })).state
  } catch {
    return 'prompt'
  }
}

export class Capture {
  state: State = { mic: { on: picks().mic ?? true, asking: false }, camera: { on: false, asking: false }, list: [], speaker: picks().audiooutput ?? '' }
  private listeners = new Set<() => void>()
  private closed = true
  private cover?: Cover
  // The latest opening of each device; an older answer is let go of.
  private turn = { mic: 0, camera: 0 }

  subscribe = (l: () => void) => {
    this.listeners.add(l)
    return () => void this.listeners.delete(l)
  }
  get = () => this.state

  private set(p: Partial<State>) {
    this.state = { ...this.state, ...p }
    for (const l of this.listeners) l()
  }
  private put(kind: Kind, p: Partial<Device>) {
    this.set({ [kind]: { ...this.state[kind], ...p } })
  }

  // start opens what was on last time and already has leave. quiet: opens
  // nothing (the person just left the call, or is coming back into it).
  async start(quiet: boolean) {
    this.closed = false
    navigator.mediaDevices?.addEventListener('devicechange', this.changed)
    addEventListener('pagehide', this.release)
    if (quiet) return this.read()
    const [mic, camera] = await Promise.all(KINDS.map(leave))
    if (this.closed) return
    const kinds: Kind[] = []
    if (mic === 'granted' && this.state.mic.on) kinds.push('mic')
    if (camera === 'granted' && (picks().camera ?? true) && !this.state.camera.asking && !this.state.camera.track) {
      this.put('camera', { on: true })
      kinds.push('camera')
    }
    await (kinds.length ? this.open(kinds) : this.read())
  }

  // toggle is the person's press. Turning the camera on asks for the
  // microphone in the same question when it is on and has no leave yet.
  toggle(kind: Kind) {
    const on = !this.state[kind].on
    keep({ [kind]: on })
    if (!on) {
      this.turn[kind]++
      this.state[kind].track?.stop()
      if (kind === 'camera') this.uncover()
      this.put(kind, { on: false, asking: false, track: undefined, problem: undefined })
      return
    }
    this.put(kind, { on: true })
    const { mic } = this.state
    void this.open(kind === 'camera' && mic.on && !mic.track && !mic.asking ? KINDS : [kind])
  }

  // background follows the choice (background/choice.ts). A camera that
  // went off for want of it stays off until a press.
  async background() {
    const { track, problem } = this.state.camera
    const now = chosen()
    if (this.cover && now) return this.cover.change(now).catch(() => this.failed(track))
    this.uncover()
    if (track) return this.show(track)
    if (problem === 'background') this.put('camera', { problem: undefined })
  }
  // show makes the picture of an open camera.
  private async show(track: MediaStreamTrack) {
    if (!chosen()) return this.set({ picture: track })
    let cover: Cover | undefined
    try {
      const { Cover } = await import('../talk/call/background/cover')
      const background = chosen()
      if (this.closed || this.cover || !background || this.state.camera.track !== track) return
      cover = this.cover = new Cover(background, () => this.failed(track))
      await cover.start(track)
      if (this.cover === cover) this.set({ picture: cover.track })
    } catch {
      if (!cover || this.cover === cover) this.failed(track)
    }
  }
  private failed(track?: MediaStreamTrack) {
    if (this.closed || !track || this.state.camera.track !== track) return
    track.stop()
    this.uncover()
    this.fail('camera', 'background')
  }
  private uncover() {
    this.cover?.end()
    this.cover = undefined
    this.set({ picture: undefined })
  }

  // check opens the microphone to hear it, when it is on without leave.
  check() {
    void this.open(['mic'])
  }

  // pick changes to another device. The old one closes first: some
  // phones open only one camera at a time.
  async pick(kind: MediaDeviceKind, id: string) {
    keep({ [kind]: id })
    if (kind === 'audiooutput') return this.set({ speaker: id })
    const own = kind === 'audioinput' ? 'mic' : 'camera'
    const { track } = this.state[own]
    if (!track) return this.set({})
    track.stop()
    if (own === 'camera') this.uncover()
    await this.open([own], true)
  }

  private async open(kinds: Kind[], exact = false): Promise<void> {
    const turns = kinds.map((k) => ++this.turn[k])
    const mine = (k: Kind) => !this.closed && turns[kinds.indexOf(k)] === this.turn[k]
    for (const k of kinds) this.put(k, { asking: true, problem: undefined, track: undefined })
    try {
      const stream = await navigator.mediaDevices.getUserMedia({
        audio: kinds.includes('mic') && constraints('mic', exact), video: kinds.includes('camera') && constraints('camera', exact),
      })
      for (const track of stream.getTracks()) {
        const k = track.kind === 'audio' ? 'mic' : 'camera'
        if (!mine(k)) {
          track.stop()
          continue
        }
        track.addEventListener('ended', () => void this.ended(k, track))
        this.put(k, { asking: false, track })
        if (k === 'camera') void this.show(track)
      }
    } catch (e) {
      const left = kinds.filter(mine)
      if (!left.length) return
      const problem = problemOf(e)
      // The one chosen went meanwhile: the browser's own choice instead.
      if (exact) return this.open(left)
      if (left.length === 2) {
        // One question for both failed. Only one may be missing or in
        // use; after a refusal nothing is asked for a second time.
        if (problem !== 'blocked') return this.open(['mic']).then(() => this.state.camera.on ? this.open(['camera']) : undefined)
        this.fail('camera', problem)
        const mic = await leave('mic')
        if (!mine('mic')) return
        if (mic === 'granted') return this.open(['mic'])
        if (mic === 'denied') this.fail('mic', problem)
        else this.put('mic', { asking: false })
      } else this.fail(left[0], problem)
    }
    await this.read()
  }

  // fail: the call starts without it, and says so before that.
  private fail(kind: Kind, problem: Problem) {
    this.put(kind, { on: false, asking: false, track: undefined, problem })
  }

  // ended: pulled out, or its leave taken back. Another microphone takes
  // over by itself; another camera would show something else, so that
  // waits for a press.
  private async ended(kind: Kind, track: MediaStreamTrack) {
    if (this.closed || this.state[kind].track !== track) return
    if (kind === 'camera') {
      this.uncover()
      this.fail(kind, 'gone')
    } else {
      await this.open(['mic'])
      if (this.state.mic.problem === 'missing') this.fail('mic', 'gone')
    }
    await this.read()
  }

  // changed: a device came or went. A microphone that was missing is
  // tried again (there is leave: it was open, or none was there to ask).
  private changed = () => {
    void this.read()
    const { mic } = this.state
    if (mic.problem === 'gone') {
      this.put('mic', { on: true })
      void this.open(['mic'])
    }
  }

  // chosen is the device picked last time, while nothing is open.
  chosen = (kind: MediaDeviceKind) => picks()[kind] ?? ''

  // read lists the devices. Before leave the browser gives no names, and
  // nothing worth choosing from.
  private async read() {
    const list = await navigator.mediaDevices?.enumerateDevices().catch(() => []) ?? []
    if (!this.closed) this.set({ list: list.filter((d) => d.label) })
  }

  // take hands what is open to the call and ends this.
  take(): Start {
    const { mic, camera } = this.state
    this.closed = true
    this.uncover()
    this.stop()
    return { mic: mic.on, camera: camera.on, tracks: [mic.track, camera.track].filter((t) => !!t) }
  }

  // release lets go of both devices (the page goes, or the person leaves it).
  private release = () => {
    for (const k of KINDS) {
      this.turn[k]++
      this.state[k].track?.stop()
      this.put(k, { asking: false, track: undefined })
    }
    this.uncover()
    this.put('camera', { on: false })
  }
  close() {
    if (this.closed) return
    this.release()
    this.closed = true
    this.stop()
  }
  private stop() {
    navigator.mediaDevices?.removeEventListener('devicechange', this.changed)
    removeEventListener('pagehide', this.release)
  }
}
