// The picture tools' workers, made in one place. The page enforces
// Trusted Types: a worker's script URL comes from a policy that accepts
// exactly these ("hearth-picture-worker", named in the page's CSP,
// internal/httpapi/middleware.go), and a policy is made once a page.
import collage from './collage/collage.worker.ts?worker&url'
import trace from './trace/trace.worker.ts?worker&url'

const scripts = { collage, trace }

type TT = { createPolicy: (name: string, rules: { createScriptURL: (u: string) => string }) => { createScriptURL: (u: string) => unknown } }
const policy = (globalThis as { trustedTypes?: TT }).trustedTypes?.createPolicy('hearth-picture-worker', {
  createScriptURL: (u) => {
    if (!Object.values(scripts).includes(u)) throw new TypeError('hearth-picture-worker: only the picture tools\' workers')
    return u
  },
})

export const pictureWorker = (which: keyof typeof scripts): Worker =>
  new Worker((policy ? policy.createScriptURL(scripts[which]) : scripts[which]) as string, { type: 'module', name: `hearth-${which}` })
