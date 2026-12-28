// The calls' own workers: LiveKit's frame encryption, one per call (LiveKit
// holds a room's encryption state in it), and what draws the background of
// the person's camera (background/cover.ts). The page enforces Trusted
// Types: a worker's script URL comes from the policy
// "hearth-livekit-worker" (named in the page's CSP, internal/httpapi
// middleware.go), which accepts these two and nothing else.
import background from './background/cover.worker.ts?worker&url'
import e2ee from 'livekit-client/e2ee-worker?worker&url'

const scripts = { background, e2ee }

type TT = { createPolicy: (name: string, rules: { createScriptURL: (u: string) => string }) => { createScriptURL: (u: string) => unknown } }
const tt = (globalThis as { trustedTypes?: TT }).trustedTypes

let policy: { createScriptURL: (u: string) => unknown } | undefined

function start(which: keyof typeof scripts): Worker {
  policy ??= tt?.createPolicy('hearth-livekit-worker', {
    createScriptURL: (u) => {
      if (!Object.values(scripts).includes(u)) throw new TypeError('hearth-livekit-worker: only the calls\' workers')
      return u
    },
  })
  return new Worker((policy ? policy.createScriptURL(scripts[which]) : scripts[which]) as string, { type: 'module', name: `hearth-call-${which}` })
}

export const e2eeWorker = () => start('e2ee')
export const backgroundWorker = () => start('background')
