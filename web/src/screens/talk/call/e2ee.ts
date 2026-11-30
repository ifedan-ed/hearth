// LiveKit's frame encryption worker, one per call (LiveKit holds a room's
// encryption state in it). The page enforces Trusted Types: the worker's
// script URL comes from the policy "hearth-livekit-worker" (named in the
// page's CSP, internal/httpapi middleware.go), which accepts this one
// worker and nothing else.
import workerUrl from 'livekit-client/e2ee-worker?worker&url'

type TT = { createPolicy: (name: string, rules: { createScriptURL: (u: string) => string }) => { createScriptURL: (u: string) => unknown } }
const tt = (globalThis as { trustedTypes?: TT }).trustedTypes

let policy: { createScriptURL: (u: string) => unknown } | undefined

export function e2eeWorker(): Worker {
  policy ??= tt?.createPolicy('hearth-livekit-worker', {
    createScriptURL: (u) => {
      if (u !== workerUrl) throw new TypeError('hearth-livekit-worker: only the call encryption worker')
      return u
    },
  })
  return new Worker((policy ? policy.createScriptURL(workerUrl) : workerUrl) as string, { type: 'module', name: 'hearth-call-e2ee' })
}
