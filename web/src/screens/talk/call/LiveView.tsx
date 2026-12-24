// The call on screen: everyone's tile (a speaker view, the one speaking or
// sharing large, or a grid), the controls, and the small call that stays
// in a corner while the person reads other chats. Draws what live.ts and
// LiveKit's room hold; redraws on their changes only.
import { lazy, Suspense, useEffect, useRef, useState, useSyncExternalStore, type ReactNode } from 'react'
import { ConnectionQuality, Track, type Participant, type RemoteTrack, type VideoTrack as LkVideo } from 'livekit-client'
import { handheld } from '../../../lib/viewport'
import type { IconName } from '../../../ui/icons'
import { LineIcon as Icon } from '../../../ui/lineIcons'
import { Avatar } from '../../../ui/ui'
import * as live from './live'
import { guestMark } from './names'
import './live.css'

// Devices: choosing the microphone, camera and speaker, its own chunk
// loaded on the first press. The large grid's pages are one too.
const Devices = lazy(() => import('./Devices'))
const Pages = lazy(() => import('./Pages'))
// Mini: the call in a corner, for a chat's call that was made small.
const Mini = lazy(() => import('./Mini'))
// Extras: the whiteboard and breakout rooms (Extras.tsx), their own chunk
// once the call is on.
const Extras = lazy(() => import('./Extras'))

// Whiteboard is in every call. Keep its place while connecting and
// loading Extras so Leave cannot wrap to another row during a press.
const waitingBoard = <Ctl big icon="sketch" label="Whiteboard" disabled />

// screenShare: this browser can share a screen (computers; phones cannot).
const screenShare = () => typeof navigator.mediaDevices?.getDisplayMedia === 'function' && !handheld()

// tools are a page's own controls among the call's (a meeting's Chat),
// and aside what it shows over the call (the meeting's chat): passed in,
// so the call's view carries nothing of them. So does what may be done
// with one person, on their tile (the meeting's Remove).
type OnTile = (who: number, name: string) => ReactNode

export default function LiveView({ full, tools, aside, onTile }: { full: boolean; tools?: ReactNode; aside?: ReactNode; onTile?: OnTile }) {
  const l = useSyncExternalStore(live.subscribe, live.getLive)
  // devices: the kind whose arrow, or '' when Devices itself, was pressed.
  const [devices, setDevices] = useState<string | null>(null)
  if (!l) return null
  const room = live.lkRoom()
  const title = l.title
  const tiles = live.tiles()
  const waiting = l.phase === 'in' && room && room.remoteParticipants.size === 0 && !l.split
  const off = l.phase !== 'in'
  // What the call says above the tiles: the connection being mended
  // first, then the other of a direct call cut off (not hung up: that
  // ends the call, "Call ended"), then the ring.
  const status = l.phase === 'connecting' ? 'Connecting' : l.phase === 'over' ? l.note || 'Call ended' : l.reconnecting || l.stalled ? 'Reconnecting'
    : l.waitingFor ? `Waiting for ${l.waitingFor} to reconnect` : waiting ? 'Calling' : ''
  // The arrow beside the microphone and the camera, on computers.
  const arrow = (kind: string) => !handheld() && <Ctl icon="chevronDown" label={`Choose ${kind}`} onClick={() => setDevices(kind)} />
  // The others' sound goes on whichever view is shown, from the same
  // elements: only the full view had it, and a call made small was silent.
  const sounds = room && [...room.remoteParticipants.values()].map((p) => <Sounds key={p.identity} p={p} />)
  if (!full) return <>{sounds}<Suspense><Mini l={l} status={status} /></Suspense></>
  return <>{sounds}
    <div className="call-full" role="dialog" aria-modal="true" aria-label={`Call: ${title}`}>
      <header className="call-top">
        <span className="call-title">{title}</span>
        {l.encrypted && <span className="call-lock" title="Encrypted end to end" aria-label="Encrypted end to end"><Icon name="lock" size={16} /></span>}
        <span className="call-top-gap" />
        {room && room.remoteParticipants.size > 1 && <Ctl icon={l.grid ? 'speakerView' : 'gridView'} label={l.grid ? 'Speaker view' : 'Grid view'} onClick={live.toggleGrid} />}
        {l.mini && <Ctl icon="shrink" label="Minimise the call" onClick={() => live.setFull(false)} />}
      </header>
      {(status || l.weak) && <div className={status ? 'call-status' : 'call-status call-weak'} role="status">{status || 'Your connection is weak'}</div>}
      {l.muteAudio && <button type="button" className="btn btn-primary call-sound" onClick={() => void live.hearSound()}>Turn on sound</button>}
      <Stage tiles={tiles} grid={l.grid} onTile={onTile} />
      <footer className="call-controls" role="toolbar" aria-label="Call controls">
        <Ctl big icon={l.mic ? 'micOn' : 'micOff'} label={l.mic ? 'Mute' : 'Unmute'} on={!l.mic} onClick={live.toggleMic} disabled={off} />
        {arrow('microphone')}
        <Ctl big icon={l.camera ? 'video' : 'videoOff'} label={l.camera ? 'Turn camera off' : 'Turn camera on'} on={!l.camera} onClick={live.toggleCamera} disabled={off} />
        {arrow('camera')}
        {handheld() && l.camera && <Ctl big icon="cameraFlip" label="Switch camera" onClick={live.flipCamera} />}
        {screenShare() && <Ctl big icon="screenShare" label={l.screen ? 'Stop sharing' : 'Share screen'} active={l.screen} onClick={live.toggleScreen} disabled={off} />}
        <Ctl big icon="hand" label={l.hand ? 'Lower hand' : 'Raise hand'} active={l.hand} onClick={live.toggleHand} disabled={off} />
        {tools}
        {off ? waitingBoard : <Suspense fallback={waitingBoard}><Extras /></Suspense>}
        <Ctl big icon="devices" label="Devices" onClick={() => setDevices('')} />
        <Ctl big icon="hangUp" label="Leave" danger onClick={live.hangUp} />
      </footer>
      {aside}
      {devices !== null && <Suspense><Devices first={devices} onClose={() => setDevices(null)} /></Suspense>}
    </div>
  </>
}

// Ctl is one round control. Its action may be async (live.ts's): the
// press does not wait on it.
export function Ctl({ icon, label, onClick, on, active, danger, big, disabled }: {
  icon: IconName; label: string; on?: boolean; active?: boolean; danger?: boolean; big?: boolean
} & ({ onClick: () => unknown; disabled?: boolean } | { disabled: true; onClick?: never })) {
  return (
    <button type="button" className={`call-ctl${big ? ' big' : ''}${on ? ' off' : ''}${active ? ' active' : ''}${danger ? ' danger' : ''}`}
      aria-label={label} title={label} aria-pressed={active ?? on} onClick={onClick} disabled={disabled}>
      <Icon name={icon} size={big ? 24 : 20} />
    </button>
  )
}

// A tile: a camera or a shared screen (live.ts).
type Tile = live.Tile

// Stage lays out the tiles: a grid, or the speaker (whoever shares a
// screen, else the latest to speak, else the first other person) large
// and the rest in a strip. A grid larger than a page goes in pages, the
// one speaking always on the first (live.gridPage).
export function Stage({ tiles, grid, mini, onTile }: { tiles: Tile[]; grid: boolean; mini?: boolean; onTile?: OnTile }) {
  const main = live.mainOf(tiles)
  if (!main) return <div className="call-stage" />
  if (mini) return <div className="call-stage mini"><TileView t={main} /></div>
  if (grid || tiles.length <= 1) {
    const { shown, at, pages } = live.gridPage(tiles, handheld() ? 4 : 9)
    const cols = Math.ceil(Math.sqrt(shown.length))
    return (
      <>
        <div className="call-stage grid" style={{ ['--cols' as string]: cols }}>{shown.map((t) => <TileView key={t.key} t={t} onTile={onTile} />)}</div>
        {pages > 1 && <Suspense><Pages at={at} pages={pages} /></Suspense>}
      </>
    )
  }
  return (
    <div className="call-stage speaker">
      <div className="call-main"><TileView t={main} onTile={onTile} /></div>
      <div className="call-strip">{tiles.filter((t) => t !== main).map((t) => <TileView key={t.key} t={t} small onTile={onTile} />)}</div>
    </div>
  )
}

function TileView({ t, small, onTile }: { t: Tile; small?: boolean; onTile?: OnTile }) {
  const pub = t.p.getTrackPublication(t.screen ? Track.Source.ScreenShare : Track.Source.Camera)
  const video = pub && !pub.isMuted ? (pub.track as LkVideo | undefined) : undefined
  const mic = t.p.getTrackPublication(Track.Source.Microphone)
  const muted = !mic || mic.isMuted
  const name = t.p.isLocal ? 'You' : t.p.name || t.p.identity
  // A connection in trouble shows on its tile (a good one shows nothing).
  const poor = !t.screen && (t.p.connectionQuality === ConnectionQuality.Poor || t.p.connectionQuality === ConnectionQuality.Lost)
  return (
    <div className={`call-tile${t.p.isSpeaking && !t.screen ? ' speaking' : ''}${small ? ' small' : ''}`} data-identity={t.p.identity} data-screen={t.screen || undefined}>
      {video ? <Video track={video} mirror={t.p.isLocal && !t.screen} contain={t.screen || !small} /> : <span className="call-tile-avatar"><Avatar name={name} size={small ? 40 : 72} /></span>}
      <span className="call-tile-name">
        {t.p.attributes.hand === '1' && <span className="call-hand" aria-label="Hand raised"><Icon name="hand" size={16} /></span>}
        {muted && !t.screen && <Icon name="micOff" size={16} label="Muted" />}
        {poor && <span className="call-poor" role="img" aria-label={t.p.connectionQuality === ConnectionQuality.Lost ? 'Connection lost' : 'Weak connection'} />}
        {name}{guestMark(t.p.identity)}{t.screen && ': screen'}
        {t.screen && t.p.getTrackPublication(Track.Source.ScreenShareAudio) && <Icon name="shareSound" size={16} label="With sound" />}
      </span>
      {!t.p.isLocal && !t.screen && onTile?.(Number(t.p.identity), name)}
    </div>
  )
}

// Video shows a track; LiveKit's adaptive stream sends what the element's
// size needs.
function Video({ track, mirror, contain }: { track: LkVideo; mirror: boolean; contain: boolean }) {
  const ref = useTrack<HTMLVideoElement>(track)
  return <video ref={ref} className={`call-video${mirror ? ' mirror' : ''}${contain ? ' contain' : ''}`} autoPlay playsInline muted />
}

// Sounds plays another person's microphone and shared-screen sound, each
// at its own level (this tab's own are never played back to it). Each
// element names its track's source (data-call-audio).
function Sounds({ p }: { p: Participant }) {
  const tracks = [Track.Source.Microphone, Track.Source.ScreenShareAudio]
    .flatMap((s) => p.getTrackPublication(s)?.track ?? []) as RemoteTrack[]
  return <>{tracks.map((t) => <Audio key={t.sid} track={t} />)}</>
}

function Audio({ track }: { track: RemoteTrack }) {
  const ref = useTrack<HTMLAudioElement>(track)
  return <audio ref={ref} autoPlay data-call-audio={track.source} />
}

// useTrack shows or plays a LiveKit track in the element it gives the ref
// for, while the element and the track last.
function useTrack<E extends HTMLMediaElement>(track: { attach(el: E): unknown; detach(el: E): unknown }) {
  const ref = useRef<E>(null)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    track.attach(el)
    return () => {
      track.detach(el)
    }
  }, [track])
  return ref
}
