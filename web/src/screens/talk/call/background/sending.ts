// The chosen background on the camera a call sends (live.ts calls cover
// before it sends one; InCall.tsx's choice calls change). Before the call
// it is screens/meet/capture.ts.
import { LocalVideoTrack, Track, type LocalTrack, type TrackProcessor, type VideoProcessorOptions } from 'livekit-client'
import { getLive, lkRoom, toggleCamera } from '../live'
import { chosen } from './choice'
import { Cover } from './cover'
import './sending.css'

// Covered is a Cover as LiveKit takes one: it starts it again when the
// camera comes back on or another one is chosen, and sends its track.
type Covered = TrackProcessor<Track.Kind.Video, VideoProcessorOptions> & { cover: Cover }
function covered(background: string): Covered {
  const cover = new Cover(background, failed)
  return {
    name: 'hearth-background', cover, processedTrack: cover.track,
    init: (o) => cover.start(o.track), restart: (o) => cover.start(o.track), destroy: async () => cover.end(),
  }
}

// failed turns the camera off, never the background, and says so.
function failed() {
  if (getLive()?.camera) void toggleCamera()
  const note = Object.assign(document.createElement('p'), { className: 'call-note', textContent: 'The background could not start, so the camera is off.' })
  note.setAttribute('role', 'status')
  note.dataset.surface = 'card'
  document.querySelector('.call-full')?.append(note)
  setTimeout(() => note.remove(), 8000)
}

// cover puts the chosen background on a camera that has none yet. One it
// cannot cover is stopped rather than sent.
export async function cover(track: LocalTrack) {
  const background = chosen()
  if (!background || track.getProcessor() || !(track instanceof LocalVideoTrack)) return
  try {
    await track.setProcessor(covered(background))
  } catch (e) {
    track.stop()
    throw e
  }
}

// change follows the choice in the call, one at a time.
let changing = Promise.resolve()
export function change() {
  changing = changing.then(follow).catch(() => {})
  return changing
}
async function follow() {
  const track = lkRoom()?.localParticipant.getTrackPublication(Track.Source.Camera)?.track
  // A camera that is off takes the choice when it comes on.
  if (!(track instanceof LocalVideoTrack)) return
  const now = track.getProcessor() as Covered | undefined
  const background = chosen()
  if (now && background) return now.cover.change(background)
  if (background) {
    // Nothing is sent from here until the first covered picture.
    await track.sender?.replaceTrack(null)
    return cover(track)
  }
  // LiveKit stops the track it takes away; the camera itself goes on.
  now?.cover.release()
  await track.stopProcessor()
}
