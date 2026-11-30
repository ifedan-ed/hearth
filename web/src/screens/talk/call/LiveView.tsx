// The call on screen: everyone's tile (a speaker view, the one speaking or
// sharing large, or a grid), the controls, and the small call that stays
// in a corner while the person reads other chats. Draws what live.ts and
// LiveKit's room hold; redraws on their changes only.
import { useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { Track, type Participant, type RemoteTrack, type VideoTrack as LkVideo } from 'livekit-client'
import { handheld } from '../../../lib/viewport'
import { Icon, type IconName } from '../../../ui/icons'
import { Avatar, Dialog } from '../../../ui/ui'
import { roomOf } from '../store'
import { setState as setLayer } from './index'
import * as live from './live'
import './live.css'

// screenShare: this browser can share a screen (computers; phones cannot).
const screenShare = () => typeof navigator.mediaDevices?.getDisplayMedia === 'function' && !handheld()

export default function LiveView({ full }: { full: boolean }) {
  const l = useSyncExternalStore(live.subscribe, live.getLive)
  const [devicesOpen, setDevicesOpen] = useState(false)
  if (!l) return null
  const room = live.lkRoom()
  const chat = roomOf(l.room)
  const title = chat ? (chat.kind === 'direct' ? chat.peer?.displayName || chat.peer?.username || 'Call' : chat.name || 'Call') : 'Call'
  const people: Participant[] = room ? [...room.remoteParticipants.values(), room.localParticipant] : []
  const waiting = l.phase === 'in' && room && room.remoteParticipants.size === 0
  const status = l.phase === 'connecting' ? 'Connecting' : l.phase === 'over' ? l.note || 'Call ended' : waiting ? 'Calling' : ''
  if (!full) {
    return (
      <div className="call-mini" data-surface="card" role="region" aria-label={`Call: ${title}`}>
        <Stage people={people} grid={false} mini />
        <div className="call-mini-bar">
          <span className="call-mini-title">{status || title}</span>
          <Ctl icon={l.mic ? 'micOn' : 'micOff'} label={l.mic ? 'Mute' : 'Unmute'} on={!l.mic} onClick={() => void live.toggleMic()} />
          <Ctl icon="expand" label="Open the call" onClick={() => setLayer({ full: true })} />
          <Ctl icon="hangUp" label="Leave" danger onClick={() => void live.hangUp()} />
        </div>
      </div>
    )
  }
  return (
    <div className="call-full" role="dialog" aria-modal="true" aria-label={`Call: ${title}`}>
      <header className="call-top">
        <span className="call-title">{title}</span>
        {l.phase === 'in' && !waiting && <Timer since={l.since} />}
        {l.encrypted && <span className="call-lock" title="Encrypted end to end" aria-label="Encrypted end to end"><Icon name="lock" size={16} /></span>}
        <span className="call-top-gap" />
        {people.length > 2 && <Ctl icon={l.grid ? 'speakerView' : 'gridView'} label={l.grid ? 'Speaker view' : 'Grid view'} onClick={live.toggleGrid} />}
        <Ctl icon="shrink" label="Minimise the call" onClick={() => setLayer({ full: false })} />
      </header>
      {status && <div className="call-status" role="status">{status}</div>}
      <Stage people={people} grid={l.grid} />
      <footer className="call-controls" role="toolbar" aria-label="Call controls">
        <Ctl big icon={l.mic ? 'micOn' : 'micOff'} label={l.mic ? 'Mute' : 'Unmute'} on={!l.mic} onClick={() => void live.toggleMic()} disabled={l.phase !== 'in'} />
        <Ctl big icon={l.camera ? 'video' : 'videoOff'} label={l.camera ? 'Turn camera off' : 'Turn camera on'} on={!l.camera} onClick={() => void live.toggleCamera()} disabled={l.phase !== 'in'} />
        {handheld() && l.camera && <Ctl big icon="cameraFlip" label="Switch camera" onClick={() => void live.flipCamera()} />}
        {screenShare() && <Ctl big icon="screenShare" label={l.screen ? 'Stop sharing' : 'Share screen'} active={l.screen} onClick={() => void live.toggleScreen()} disabled={l.phase !== 'in'} />}
        <Ctl big icon="hand" label={l.hand ? 'Lower hand' : 'Raise hand'} active={l.hand} onClick={() => void live.toggleHand()} disabled={l.phase !== 'in'} />
        <Ctl big icon="devices" label="Devices" onClick={() => setDevicesOpen(true)} />
        <Ctl big icon="hangUp" label="Leave" danger onClick={() => void live.hangUp()} />
      </footer>
      {people.filter((p) => !p.isLocal).map((p) => <Sounds key={p.identity} p={p} />)}
      <Devices open={devicesOpen} onClose={() => setDevicesOpen(false)} />
    </div>
  )
}

// Ctl is one round control.
function Ctl({ icon, label, onClick, on, active, danger, big, disabled }: {
  icon: IconName; label: string; onClick: () => void; on?: boolean; active?: boolean; danger?: boolean; big?: boolean; disabled?: boolean
}) {
  return (
    <button type="button" className={`call-ctl${big ? ' big' : ''}${on ? ' off' : ''}${active ? ' active' : ''}${danger ? ' danger' : ''}`}
      aria-label={label} title={label} aria-pressed={on || active ? true : undefined} onClick={onClick} disabled={disabled}>
      <Icon name={icon} size={big ? 24 : 20} />
    </button>
  )
}

function Timer({ since }: { since: number }) {
  const [, tick] = useState(0)
  useEffect(() => {
    const t = setInterval(() => tick((n) => n + 1), 1000)
    return () => clearInterval(t)
  }, [])
  const s = Math.max(0, Math.floor((Date.now() - since) / 1000))
  const text = `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`
  return <time className="call-timer">{s >= 3600 ? `${Math.floor(s / 3600)}:${text.padStart(5, '0')}` : text}</time>
}

// A tile is a person's camera, or the screen they share.
type Tile = { key: string; p: Participant; screen: boolean }

// Stage lays out the tiles: a grid, or the speaker (whoever shares a
// screen, else the latest to speak, else the first other person) large
// and the rest in a strip.
function Stage({ people, grid, mini }: { people: Participant[]; grid: boolean; mini?: boolean }) {
  const tiles: Tile[] = []
  for (const p of people) {
    tiles.push({ key: `${p.identity}/c`, p, screen: false })
    if (p.getTrackPublication(Track.Source.ScreenShare)?.track) tiles.push({ key: `${p.identity}/s`, p, screen: true })
  }
  const others = tiles.filter((t) => !t.p.isLocal)
  const main = tiles.find((t) => t.screen) ?? others.find((t) => t.p.isSpeaking) ?? others[0] ?? tiles[0]
  if (!main) return <div className="call-stage" />
  if (mini) return <div className="call-stage mini"><TileView t={main} /></div>
  if (grid || tiles.length <= 1) {
    const cols = Math.ceil(Math.sqrt(tiles.length))
    return <div className="call-stage grid" style={{ ['--cols' as string]: cols }}>{tiles.map((t) => <TileView key={t.key} t={t} />)}</div>
  }
  return (
    <div className="call-stage speaker">
      <div className="call-main"><TileView t={main} /></div>
      <div className="call-strip">{tiles.filter((t) => t !== main).map((t) => <TileView key={t.key} t={t} small />)}</div>
    </div>
  )
}

function TileView({ t, small }: { t: Tile; small?: boolean }) {
  const pub = t.p.getTrackPublication(t.screen ? Track.Source.ScreenShare : Track.Source.Camera)
  const video = pub && !pub.isMuted ? (pub.track as LkVideo | undefined) : undefined
  const mic = t.p.getTrackPublication(Track.Source.Microphone)
  const muted = !mic || mic.isMuted
  const name = t.p.isLocal ? 'You' : t.p.name || t.p.identity
  return (
    <div className={`call-tile${t.p.isSpeaking && !t.screen ? ' speaking' : ''}${small ? ' small' : ''}`} data-identity={t.p.identity} data-screen={t.screen || undefined}>
      {video ? <Video track={video} mirror={t.p.isLocal && !t.screen} contain={t.screen} /> : <span className="call-tile-avatar"><Avatar name={name} size={small ? 40 : 72} /></span>}
      <span className="call-tile-name">
        {t.p.attributes.hand === '1' && <span className="call-hand" aria-label="Hand raised"><Icon name="hand" size={16} /></span>}
        {muted && !t.screen && <Icon name="micOff" size={16} label="Muted" />}
        {t.screen ? `${name}: screen` : name}
      </span>
    </div>
  )
}

// Video shows a track; LiveKit's adaptive stream sends what the element's
// size needs.
function Video({ track, mirror, contain }: { track: LkVideo; mirror: boolean; contain: boolean }) {
  const ref = useRef<HTMLVideoElement>(null)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    track.attach(el)
    return () => {
      track.detach(el)
    }
  }, [track])
  return <video ref={ref} className={`call-video${mirror ? ' mirror' : ''}${contain ? ' contain' : ''}`} autoPlay playsInline muted />
}

// Sounds plays another person's microphone and shared-screen sound.
function Sounds({ p }: { p: Participant }) {
  const tracks = [Track.Source.Microphone, Track.Source.ScreenShareAudio]
    .map((s) => p.getTrackPublication(s)?.track as RemoteTrack | undefined).filter((x): x is RemoteTrack => !!x)
  return <>{tracks.map((t) => <Audio key={t.sid} track={t} />)}</>
}

function Audio({ track }: { track: RemoteTrack }) {
  const ref = useRef<HTMLAudioElement>(null)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    track.attach(el)
    return () => {
      track.detach(el)
    }
  }, [track])
  return <audio ref={ref} autoPlay data-call-audio="" />
}

// Devices picks the microphone, the camera and (where the browser lets a
// page choose) the speaker.
function Devices({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [list, setList] = useState<Record<string, MediaDeviceInfo[]>>({})
  useEffect(() => {
    if (!open) return
    void Promise.all((['audioinput', 'videoinput', 'audiooutput'] as const).map((k) => live.devices(k).then((d) => [k, d] as const).catch(() => [k, []] as const)))
      .then((all) => setList(Object.fromEntries(all)))
  }, [open])
  const room = live.lkRoom()
  const rows: Array<[MediaDeviceKind, string]> = [['audioinput', 'Microphone'], ['videoinput', 'Camera'], ['audiooutput', 'Speaker']]
  return (
    <Dialog open={open} title="Devices" onClose={onClose}>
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
