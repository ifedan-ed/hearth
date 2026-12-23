// Getting ready for a meeting's call (Meeting.tsx, before Join and while
// waiting to be let in): the person's own picture, the microphone and
// camera on or off, the microphone's level, and which devices to use, with
// a test sound for the speaker. What is open goes on into the call
// (capture.ts). A chunk of its own: Join is there before it and does not
// wait for it.
import { useEffect, useRef, useState, useSyncExternalStore, type RefObject } from 'react'
import { createPortal } from 'react-dom'
import type { IconName } from '../../ui/icons'
import { LineIcon as Icon } from '../../ui/lineIcons'
import { Avatar, Button } from '../../ui/ui'
import { testSound } from '../talk/call/hear'
import Level from '../talk/call/Level'
import { Capture, inputOf, type Kind, type Problem } from './capture'
import './ready.css'

// What is said when a device cannot be used. Joining works all the same.
const MIC: Record<Problem, string> = {
  blocked: 'The browser blocks the microphone. You can join and listen.',
  missing: 'No microphone was found. You can join and listen.',
  busy: 'The microphone could not start. Another app may be using it. You can join and listen.',
  gone: 'The microphone was disconnected. You can join and listen.',
}
const CAMERA: Record<Problem, string> = {
  blocked: 'The browser blocks the camera. You can join without it.',
  missing: 'No camera was found. You can join without one.',
  busy: 'The camera could not start. Another app may be using it. You can join without it.',
  gone: 'The camera was disconnected. You can join without it.',
}

// choosesSpeaker: Chrome, Edge and Firefox let a page choose; in Safari
// the sound follows the device's own settings (as in the call, LiveKit's
// supportsAudioOutputSelection).
const choosesSpeaker = () => 'setSinkId' in HTMLMediaElement.prototype && !/^((?!chrome|android|crios|fxios).)*safari/i.test(navigator.userAgent)

// name is shown while the camera is off; quiet: nothing opens by itself;
// hold is where the page finds what to join with; under is the place below
// Join where the devices go, so that they never move Join as they come;
// onCamera hears whether the camera is on.
export default function Ready({ name, quiet, hold, under, onCamera }: {
  name: string; quiet: boolean; hold: RefObject<Capture | null>; under: HTMLElement | null; onCamera: (on: boolean) => void
}) {
  const [capture] = useState(() => new Capture())
  const { mic, camera } = useSyncExternalStore(capture.subscribe, capture.get)
  const opening = useRef(quiet)
  useEffect(() => {
    hold.current = capture
    void capture.start(opening.current)
    return () => {
      if (hold.current === capture) hold.current = null
      capture.close()
    }
  }, [capture, hold])
  useEffect(() => {
    onCamera(camera.on)
    return () => onCamera(false)
  }, [camera.on, onCamera])
  const picture = useRef<HTMLVideoElement>(null)
  useEffect(() => {
    const el = picture.current
    if (!el || !camera.track) return
    el.srcObject = new MediaStream([camera.track])
    // Safari can leave a picture given to it later standing still.
    void el.play().catch(() => {})
  }, [camera.track])
  return (
    <>
      <section className="meet-preview" aria-label="Your camera">
        {camera.track
          ? <video ref={picture} autoPlay playsInline muted />
          : camera.problem
            ? <p role="status">{CAMERA[camera.problem]}</p>
            : <><Avatar name={name} size={56} /><p>{camera.asking ? 'Starting the camera' : 'Camera is off'}</p></>}
        <div className="ready-toggles">
          <Toggle icon={mic.on ? 'micOn' : 'micOff'} label={mic.on ? 'Mute' : 'Unmute'} on={mic.on} onClick={() => capture.toggle('mic')} />
          <Toggle icon={camera.on ? 'video' : 'videoOff'} label={camera.on ? 'Turn camera off' : 'Turn camera on'} on={camera.on} onClick={() => capture.toggle('camera')} />
        </div>
      </section>
      {under && createPortal(<Choices capture={capture} />, under)}
    </>
  )
}

function Toggle({ icon, label, on, onClick }: { icon: IconName; label: string; on: boolean; onClick: () => void }) {
  return (
    <button type="button" className={`ready-toggle${on ? '' : ' off'}`} aria-label={label} title={label} onClick={onClick}>
      <Icon name={icon} size={22} />
    </button>
  )
}

// Choices is a row for each kind of device: which one, and whether it works.
function Choices({ capture }: { capture: Capture }) {
  const { mic, camera, list, speaker } = useSyncExternalStore(capture.subscribe, capture.get)
  const [trying, setTrying] = useState(false)
  const [silent, setSilent] = useState(false)
  const of = (kind: MediaDeviceKind) => list.filter((d) => d.kind === kind)
  const now = (kind: Kind) => (kind === 'mic' ? mic : camera).track?.getSettings().deviceId ?? ''
  const pick = (kind: MediaDeviceKind, label: string, value: string) => (
    <select aria-label={label} value={value} onChange={(e) => {
      setSilent(false)
      void capture.pick(kind, e.target.value)
    }}>
      {/* Closed: the browser says which one only once it is open. */}
      {!of(kind).some((d) => d.deviceId === value) && <option value={value}>{label}</option>}
      {of(kind).map((d) => <option key={d.deviceId} value={d.deviceId}>{d.label}</option>)}
    </select>
  )
  const outputs = choosesSpeaker() ? of('audiooutput') : []
  const test = async () => {
    setTrying(true)
    setSilent(false)
    try {
      await testSound(speaker)
    } catch {
      setSilent(true)
    } finally {
      setTrying(false)
    }
  }
  return (
    <section className="ready-choices" aria-label="Devices">
      <div className="ready-choice">
        <Icon name="micOn" size={20} />
        {of('audioinput').length > 0 && pick('audioinput', 'Microphone', now('mic') || capture.chosen(inputOf.mic))}
        {mic.on && !mic.track && !mic.asking && <Button aria-label="Check microphone" onClick={() => capture.check()}>{of('audioinput').length ? 'Check' : 'Check microphone'}</Button>}
        {mic.track && <Level track={mic.track} />}
        {mic.problem ? <p role="status">{MIC[mic.problem]}</p> : !mic.on && <p>Microphone is off</p>}
      </div>
      {of('videoinput').length > 0 && (
        <div className="ready-choice">
          <Icon name="video" size={20} />
          {pick('videoinput', 'Camera', now('camera') || capture.chosen(inputOf.camera))}
        </div>
      )}
      {outputs.length > 0 && (
        <div className="ready-choice">
          <Icon name="shareSound" size={20} />
          {pick('audiooutput', 'Speaker', outputs.some((d) => d.deviceId === speaker) ? speaker : outputs[0].deviceId)}
          <Button onClick={() => void test()} disabled={trying}>Test</Button>
          {silent && <p role="status">The speaker could not play. Choose another one.</p>}
        </div>
      )}
    </section>
  )
}
