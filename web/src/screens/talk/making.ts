// AI pictures being made for a chat (the smart picker's AI image): one at a
// time per chat, kept here rather than in the picker's dialog, so the
// dialog can be minimised and the picture goes on being made while the
// person reads, writes or leaves for another chat; the chat shows a small
// chip that opens it again (Talk.tsx, PictureChip). Nothing is kept past
// the page: the picture comes back to the device and is sealed into the
// chat only when the person sends it (picker.tsx).
import { api } from '../../api/client'
import { pictureJob, setPictureJob, type Job } from './pictureJobs'

// How many dialogs show each chat's job: a picture that comes while none
// does is announced.
const watching = new Map<number, number>()

// make starts a picture for a chat, in place of one it already has.
export function make(room: number, thread: number, prompt: string, onReady: () => void) {
  drop(room)
  const job: Job = { room, thread, prompt, state: 'making', ctl: new AbortController() }
  setPictureJob(room, job)
  void api<{ data: string; mime: string; width: number; height: number }>('POST', `/talk/rooms/${room}/make-picture`, { prompt }, { signal: job.ctl.signal }).then(
    (r) => {
      if (pictureJob(room) !== job) return
      const bytes = Uint8Array.from(atob(r.data), (c) => c.charCodeAt(0))
      setPictureJob(room, { ...job, state: 'made', made: { bytes, mime: r.mime, w: r.width, h: r.height, url: URL.createObjectURL(new Blob([bytes], { type: r.mime })) } })
      if (!watching.get(room)) onReady()
    },
  ).catch((e) => {
    // Malformed image data or a failed Blob allocation must also let
    // the person retry. A late reply cannot replace a newer request.
    if (pictureJob(room) !== job || job.ctl.signal.aborted) return
    setPictureJob(room, { ...job, state: 'failed', error: e })
  })
}

// drop cancels a chat's picture (a request still out is aborted) and lets
// go of what it made.
export function drop(room: number) {
  const j = pictureJob(room)
  if (!j) return
  j.ctl.abort()
  if (j.made) URL.revokeObjectURL(j.made.url)
  setPictureJob(room)
}

// watch says a dialog shows the chat's job, until the function it returns
// is called.
export function watch(room: number): () => void {
  watching.set(room, (watching.get(room) ?? 0) + 1)
  return () => {
    const n = watching.get(room) ?? 0
    if (n > 1) watching.set(room, n - 1)
    else watching.delete(room)
  }
}
