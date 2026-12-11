// This browser's notifications, by Web Push (internal/push web.go): the
// service worker (public/sw.js) registered, the browser subscribed with
// the Push API and the subscription given to Hearth, which sends the
// bell's notifications, new mail and Talk's calls to it. The worker shows
// them; no page raises a notification itself. Loaded only when the switch
// is on and the browser allows notifications (shell/mailNotify.ts), or
// when the person turns them on: never with the first page.
import { api } from '../api/client'
import { navigate } from '../lib/router'
import type { BellChange } from './bellChange'

const SW = '/sw.js'

// The worker's script goes through a Trusted Types policy of its own
// (hearth-sw, named in the page's CSP) that accepts exactly it; made once,
// as the CSP refuses a second policy of the same name.
type TT = { createPolicy: (name: string, rules: { createScriptURL: (u: string) => string }) => { createScriptURL: (u: string) => unknown } }
let policy: { createScriptURL: (u: string) => unknown } | undefined
let registering: Promise<ServiceWorkerRegistration> | null = null

/** The worker's registration, once it is active (registered once per page). */
export function registration(): Promise<ServiceWorkerRegistration> {
  registering ??= (async () => {
    const sw = navigator.serviceWorker
    const tt = (globalThis as { trustedTypes?: TT }).trustedTypes
    policy ??= tt?.createPolicy('hearth-sw', {
      createScriptURL: (u) => {
        if (u !== SW) throw new TypeError('hearth-sw: only Hearth’s service worker')
        return u
      },
    })
    sw.addEventListener('message', followPress)
    await sw.register((policy ? policy.createScriptURL(SW) : SW) as string, { scope: '/' })
    return sw.ready
  })()
  // A failure is not kept: the next try registers again.
  registering.catch(() => { registering = null })
  return registering
}

/**
 * Turn on from a press: the browser's question first (it must come
 * straight from the press), then subscribing. Says what the browser
 * answered.
 */
export async function subscribe(): Promise<NotificationPermission> {
  // Asked only when the browser has not answered yet.
  const answer = Notification.permission === 'default' ? await Notification.requestPermission() : Notification.permission
  if (answer === 'granted') await keep()
  return answer
}

/**
 * Keep this browser subscribed, on each page load while the switch is on
 * and notifications are allowed: a subscription the browser still holds
 * is given again (bound to this sign-in: one from before a sign-out was
 * forgotten by the server); one it lost (expired, or the push service
 * dropped it) is made anew. Asking nothing, as the browser allowed it.
 */
export async function keep(): Promise<void> {
  const reg = await registration()
  let sub = await reg.pushManager.getSubscription()
  if (!sub) {
    const { publicKey } = await api<{ publicKey: string }>('GET', '/push/web/key')
    sub = await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: bytes(publicKey) })
  }
  // The endpoint and keys alone: toJSON() also carries expirationTime,
  // which the API does not take.
  const { endpoint, keys } = sub.toJSON()
  await api('PUT', '/push/web', { endpoint, keys })
}

/** Turn off: Hearth forgets this browser and the browser its subscription. */
export async function unsubscribe(): Promise<void> {
  const reg = await registration()
  const sub = await reg.pushManager.getSubscription()
  if (!sub) return
  await api('DELETE', '/push/web', { endpoint: sub.endpoint }).catch(() => {})
  await sub.unsubscribe()
}

/**
 * The bell's notifications read or removed somewhere (the event stream's
 * "notifications") leave the system's notification centre too. Those not
 * shown here are simply not found.
 */
export async function closeFor(c: BellChange): Promise<void> {
  const reg = await registration()
  for (const n of await reg.getNotifications()) {
    const m = /^hearth-n:(\d+)$/.exec(n.tag)
    if (!m) continue
    const id = Number(m[1])
    const gone = c.t === 'cleared' ? !c.through || id <= c.through : !c.id || id === c.id
    if (gone) n.close()
  }
}

// followPress is the tab's side of a press on a notification: the worker
// names the place and this tab goes there with the router (no reload),
// then says so.
function followPress(e: MessageEvent<{ type?: string; url?: string }>) {
  if (e.data?.type !== 'hearth-notification-open' || typeof e.data.url !== 'string') return
  const u = new URL(e.data.url, location.origin)
  if (u.origin !== location.origin) return
  window.focus()
  navigate(u.pathname + u.search)
  e.ports[0]?.postMessage(true)
}

// bytes is the base64url key as the Push API takes it.
function bytes(b64url: string): Uint8Array<ArrayBuffer> {
  const s = atob(b64url.replace(/-/g, '+').replace(/_/g, '/'))
  return Uint8Array.from(s, (c) => c.charCodeAt(0))
}
