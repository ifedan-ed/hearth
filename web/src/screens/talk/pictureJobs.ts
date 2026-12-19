// Talk's room chip watches these jobs. Making or cancelling a picture
// belongs to the smart picker and loads only when someone opens it.
import { useSyncExternalStore } from 'react'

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

export function pictureJob(room: number) {
  return jobs.get(room)
}

export function setPictureJob(room: number, job?: Job) {
  if (job) jobs.set(room, job)
  else jobs.delete(room)
  listeners.forEach((notify) => notify())
}

function subscribe(l: () => void) {
  listeners.add(l)
  return () => {
    listeners.delete(l)
  }
}

// usePicture is a chat's picture job, redrawn as it changes.
export function usePicture(room: number): Job | undefined {
  return useSyncExternalStore(subscribe, () => pictureJob(room))
}
