// Home's uploader: Files' own (screens/files/uploads.tsx: the chunked,
// resumable queue, folders walked as they go up, one question about
// names already there, one row per folder), fetched on Home's first
// upload or drop. Home hands it what was picked or dropped and the
// folder it goes to (the upload folder, or the one chosen for once).
import { useEffect } from 'react'
import type { Captured, DirHandle } from '../screens/files/dropcapture'
import { fromDrop, fromHandle, fromInput, useUploader } from '../screens/files/uploads'

/** What Home calls once the chunk is here. */
export type Send = { files: (list: File[], dir: string) => Promise<void>; drop: (c: Captured[], dir: string) => Promise<void>; folder: (h: DirHandle, dir: string) => Promise<void> }

export function HomeUploader({ register, onDone, onCount }: { register: (s: Send) => void; onDone: () => void; onCount: (n: number) => void }) {
  const { send, elements, uploads } = useUploader(onDone)
  useEffect(() => {
    register({ files: (list, dir) => send(fromInput(list), dir), drop: (c, dir) => send(fromDrop(c), dir), folder: (h, dir) => send(fromHandle(h), dir) })
  }, [register, send])
  // The button's "Uploading n": files still going.
  const going = [...uploads.jobs.current.values()].filter((j) => j.state === 'waiting' || j.state === 'sending').length
  useEffect(() => onCount(going), [going, onCount])
  return elements
}
