// This browser's notifications (all of Hearth's: the bell, new mail,
// calls) and the unread mail count in the tab title. Hearth's server
// follows every mailbox and sends "mail.unread" on the one event stream,
// so the count shows on Files or Calendar as well as in Mail. The
// notifications come by Web Push to the service worker, which shows them
// (shell/webPush.ts, public/sw.js): this file only keeps the switch and,
// with it on, has the subscription kept on each page load. It lives in
// the shell's bundle and stays small: webPush.ts loads only when needed.
//
// Notifications are off until the browser grants permission; the switch
// is per browser (localStorage), as the permission is. Nothing is asked
// on page load: the mail screen offers a "Turn on" bar the first time new
// mail arrives, and Settings and Mail's settings have the switch. Mail in
// the folder on screen, with the tab in front, shows only in the list:
// the worker asks the mail screen (mailInView).
import { on } from '../lib/events'
import { whenIdle } from '../lib/idle'
import type { BellChange } from './bellChange'

const KEY_ON = 'hearth-mail:notifications'
const KEY_ASKED = 'hearth-mail:notifications-asked'
export const supported = typeof window !== 'undefined' && 'Notification' in window && 'serviceWorker' in navigator && 'PushManager' in window

function read(key: string): string | null {
  try { return localStorage.getItem(key) } catch { return null }
}
function write(key: string, value: string) {
  try { localStorage.setItem(key, value) } catch { /* private mode */ }
}

export const permission = () => (supported ? Notification.permission : 'denied') as NotificationPermission
export const enabled = () => read(KEY_ON) !== 'off'
export const asked = () => read(KEY_ASKED) === '1'
export function setEnabled(on: boolean) {
  write(KEY_ON, on ? 'on' : 'off')
  if (!on && supported) void import('./webPush').then((m) => m.unsubscribe()).catch(() => {})
}
export function markAsked() {
  write(KEY_ASKED, '1')
}

/** Ask the browser and subscribe this browser (must run from a click). */
export async function askPermission(): Promise<NotificationPermission> {
  markAsked()
  if (!supported) return 'denied'
  try {
    return await (await import('./webPush')).subscribe()
  } catch {
    return Notification.permission
  }
}

// live is whether this browser gets notifications now.
const live = () => supported && enabled() && Notification.permission === 'granted'

/** A bell change made elsewhere: what it read or removed leaves the system's notification centre. */
export function closeNotifications(c: BellChange) {
  if (live()) void import('./webPush').then((m) => m.closeFor(c)).catch(() => {})
}

export type InView = { account: string, mailbox: string } | null

// What the mail screen shows right now: mail arriving there is not
// announced while the tab is in front.
let inView: InView = null
export function setMailInView(v: { account: string, mailbox: string } | null) {
  inView = v
}
/** What the mail screen shows (the service worker asks it: screens/mail/core/notifications.ts). */
export const mailInView = () => inView

// The mail screen's "Turn on" bar, raised when mail comes in and the
// browser has not been asked yet.
let onOffer: (() => void) | null = null
export function onNotificationOffer(f: (() => void) | null) {
  onOffer = f
}

// The tab title carries the unread count: "(3) Inbox - Hearth Suite". Screens
// set their own titles; the count is put in front of whatever they set.
let unread = 0
let observer: MutationObserver | null = null
function retitle() {
  const bare = document.title.replace(/^\(\d+\+?\) /, '')
  const next = unread > 0 ? `(${unread > 999 ? '999+' : unread}) ${bare}` : bare
  if (next !== document.title) document.title = next
}

export function setUnreadTitle(n: number) {
  unread = n
  if (!observer && typeof MutationObserver !== 'undefined') {
    const t = document.querySelector('title') ?? document.head.appendChild(document.createElement('title'))
    observer = new MutationObserver(retitle)
    observer.observe(t, { childList: true, characterData: true, subtree: true })
  }
  retitle()
}

/** Start listening (the shell, once per page); returns the way to stop. */
export function startMailNotifications(setTotal: (n: number) => void): () => void {
  // With the switch on and notifications allowed, the subscription is
  // kept (webPush.keep), once the page is idle.
  const stopKeep = live() ? whenIdle(() => void import('./webPush').then((m) => m.keep()).catch(() => {})) : () => {}
  const offs = [
    // New mail with the browser never asked: the mail screen's bar.
    on('mail.new', () => {
      if (supported && enabled() && Notification.permission === 'default' && !asked()) onOffer?.()
    }),
    on('mail.unread', (d: { total: number }) => setTotal(d.total)),
  ]
  return () => {
    stopKeep()
    offs.forEach((f) => f())
  }
}
