// The page's side of collage.worker.ts: one worker for one collage, ended
// with it or when the person leaves.
import workerUrl from './collage.worker.ts?worker&url'
import type { Answer } from './collage.worker'
import type { Job } from './layout'

// The page enforces Trusted Types: the worker's script URL comes from a
// policy that accepts exactly this worker ("hearth-picture-worker", named
// in the page's CSP, internal/httpapi/middleware.go).
type TT = { createPolicy: (name: string, rules: { createScriptURL: (u: string) => string }) => { createScriptURL: (u: string) => unknown } }
const policy = (globalThis as { trustedTypes?: TT }).trustedTypes?.createPolicy('hearth-picture-worker', {
  createScriptURL: (u) => {
    if (u !== workerUrl) throw new TypeError('hearth-picture-worker: only the collage worker')
    return u
  },
})

export function drawCollage(job: Job, onDone: (pictures: number) => void, signal: AbortSignal): Promise<Blob> {
  return new Promise((resolve, reject) => {
    const worker = new Worker((policy ? policy.createScriptURL(workerUrl) : workerUrl) as string, { type: 'module', name: 'hearth-collage' })
    const end = (settle: () => void) => { worker.terminate(); settle() }
    signal.addEventListener('abort', () => end(() => reject(signal.reason)))
    worker.onerror = () => end(() => reject(new Error('The collage could not be drawn')))
    worker.onmessage = ({ data }: MessageEvent<Answer>) => {
      if ('done' in data) onDone(data.done)
      else if ('blob' in data) end(() => resolve(data.blob))
      else end(() => reject(new Error(data.error)))
    }
    worker.postMessage(job)
  })
}
