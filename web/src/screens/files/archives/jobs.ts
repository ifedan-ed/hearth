// The archive jobs a tab follows: those started here (track) and any of
// the person's that the event stream reports (files.archive), for the
// transfers panel. Kept here, outside the dialogs' chunks, so the panel
// in Files sees what a dialog started.
import { useEffect, useState } from 'react'
import { on, onCatchUp } from '../../../lib/events'
import { archivesApi, type ArchiveJob } from './api'

export type { ArchiveJob } from './api'

const jobs = new Map<number, ArchiveJob>()
const listeners = new Set<() => void>()
const tell = () => listeners.forEach((f) => f())

// active: still to end.
export const active = (j: ArchiveJob) => j.state === 'queued' || j.state === 'running' || j.state === 'cancelling'

// track shows a job just started (its answer arrives before its events).
export function track(j: ArchiveJob) {
  put(j)
}

// put keeps the newest word on a job: an event never takes an ended job
// back to running.
function put(j: ArchiveJob) {
  const had = jobs.get(j.id)
  if (had && !active(had) && active(j)) return
  jobs.set(j.id, j)
  tell()
}

// forget drops the ended jobs (the panel's Close).
export function forget() {
  for (const [id, j] of jobs) if (!active(j)) jobs.delete(id)
  tell()
}

// useArchiveJobs is the jobs, oldest first; ended runs onEnded once each
// (the folder reloads: what a job made is there).
export function useArchiveJobs(onEnded: (j: ArchiveJob) => void): ArchiveJob[] {
  const [list, setList] = useState<ArchiveJob[]>(() => [...jobs.values()])
  useEffect(() => {
    const draw = () => setList([...jobs.values()].sort((a, b) => a.id - b.id))
    listeners.add(draw)
    const offs = [
      on('files.archive', (j: ArchiveJob) => {
        const was = jobs.get(j.id)
        put(j)
        if (!active(j) && (!was || active(was))) onEnded(j)
      }),
      // A stream that was down may have missed an end: read them again.
      onCatchUp(() => {
        if (![...jobs.values()].some(active)) return
        void archivesApi.jobs().then((r) => r.jobs.forEach((j) => { if (jobs.has(j.id)) put(j) }), () => {})
      }),
    ]
    draw()
    return () => {
      listeners.delete(draw)
      offs.forEach((f) => f())
    }
  }, [onEnded])
  return list
}
