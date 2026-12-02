// AI pictures being made for a chat (the smart picker's AI image): one at a
// time per chat, kept here rather than in the picker's dialog, so the
// dialog can be minimised and the picture goes on being made while the
// person reads, writes or leaves for another chat; the chat shows a small
// chip that opens it again (Talk.tsx, PictureChip). Nothing is kept past
// the page: the picture comes back to the device and is sealed into the
// chat only when the person sends it (picker.tsx). Small and with no
// imports of weight, since the chat's own chunk carries it for the chip.
import { useSyncExternalStore } from 'react'
import { api } from '../../api/client'

// Made is the picture the model answered with, ready to look at.
export type Made = { bytes: Uint8Array; mime: string; w: number; h: number; url: string }

// Job is one chat's picture: the words it was asked with, the thread its
// message goes to, and where it stands.
export type Job = {
  room: number; thread: number; prompt: string
  state: 'making' | 'made' | 'failed'
  made?: Made; error?: unknown
  ctl: AbortController
}

const jobs = new Map<number, Job>()
const listeners = new Set<() => void>()
// How many dialogs show each chat's job: a picture that comes while none
// does is announced.
const watching = new Map<number, number>()

function changed() {
  listeners.forEach((l) => l())
}

function put(job: Job) {
  jobs.set(job.room, job)
  changed()
}

// make starts a picture for a chat, in place of one it already has.
export function make(room: number, thread: number, prompt: string, onReady: () => void) {
  drop(room)
  const job: Job = { room, thread, prompt, state: 'making', ctl: new AbortController() }
  put(job)
  void api<{ data: string; mime: string; width: number; height: number }>('POST', `/talk/rooms/${room}/make-picture`, { prompt }, { signal: job.ctl.signal }).then(
    (r) => {
      if (jobs.get(room) !== job) return
      const bytes = Uint8Array.from(atob(r.data), (c) => c.charCodeAt(0))
      put({ ...job, state: 'made', made: { bytes, mime: r.mime, w: r.width, h: r.height, url: URL.createObjectURL(new Blob([bytes], { type: r.mime })) } })
      if (!watching.get(room)) onReady()
    },
    (e) => {
      if (jobs.get(room) !== job || job.ctl.signal.aborted) return
      put({ ...job, state: 'failed', error: e })
    },
  )
}

// drop cancels a chat's picture (a request still out is aborted) and lets
// go of what it made.
export function drop(room: number) {
  const j = jobs.get(room)
  if (!j) return
  j.ctl.abort()
  if (j.made) URL.revokeObjectURL(j.made.url)
  jobs.delete(room)
  changed()
}

// watch says a dialog shows the chat's job, until the function it returns
// is called.
export function watch(room: number): () => void {
  watching.set(room, (watching.get(room) ?? 0) + 1)
  return () => watching.set(room, (watching.get(room) ?? 1) - 1)
}

function subscribe(l: () => void) {
  listeners.add(l)
  return () => {
    listeners.delete(l)
  }
}

// usePicture is a chat's picture job, redrawn as it changes.
export function usePicture(room: number): Job | undefined {
  return useSyncExternalStore(subscribe, () => jobs.get(room))
}
