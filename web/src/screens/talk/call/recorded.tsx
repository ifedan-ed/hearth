// Whether the call this tab is in is being recorded, as LiveKit says it of
// the room its recorder is in: everybody hears it from there, guests too,
// whoever started it (docs/decisions.md, "Recording Talk's calls").
import { useSyncExternalStore } from 'react'
import type { Room, RoomEvent } from 'livekit-client'
import * as live from './live'
import './recording.css'

// LiveKit's RoomEvent.RecordingStatusChanged, by its value, so this small
// module does not take LiveKit's client in.
const CHANGED = 'recordingStatusChanged' as RoomEvent.RecordingStatusChanged

// The tab's room changes with a rejoin and a move to a breakout room.
let room: Room | null = null
const listeners = new Set<() => void>()
const tell = () => listeners.forEach((l) => l())
function follow() {
  const now = live.lkRoom()
  if (now === room) return
  room?.off(CHANGED, tell)
  room = now
  room?.on(CHANGED, tell)
  tell()
}

function subscribe(l: () => void) {
  listeners.add(l)
  const off = live.subscribe(follow)
  follow()
  return () => {
    listeners.delete(l)
    off()
  }
}

export const useRecording = () => useSyncExternalStore(subscribe, () => !!live.lkRoom()?.isRecording)

// RecordingMark is the red dot that stands for it.
export const RecordingMark = () => <span className="call-rec-dot" role="img" aria-label="Recording" title="Recording" />
