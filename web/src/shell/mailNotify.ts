// New mail, on every Hearth screen: desktop notifications and the unread
// count in the tab title. Hearth's server follows every mailbox and sends
// "mail.new" and "mail.unread" on the one event stream, so this works on
// Files or Calendar as well as in Mail. It lives in the shell's bundle and
// stays small: the mail screen itself loads only when opened, and the
// code that raises a notification (mailAnnounce.ts) when one is due.
//
// Notifications are off until the browser grants permission; the switch
// is per browser (localStorage), as the permission is. Nothing is asked
// on page load: the mail screen offers a "Turn on" bar the first time new
// mail arrives, and its settings have the switch. Mail in the folder on
// screen, with the tab in front, raises none (it shows in the list).
import { on } from '../lib/events'

const KEY_ON = 'hearth-mail:notifications'
const KEY_ASKED = 'hearth-mail:notifications-asked'
export const supported = typeof window !== 'undefined' && 'Notification' in window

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
}
export function markAsked() {
  write(KEY_ASKED, '1')
}

/** Ask the browser (must run from a click). */
export async function askPermission(): Promise<NotificationPermission> {
  markAsked()
  if (!supported) return 'denied'
  try {
    return await Notification.requestPermission()
  } catch {
    return Notification.permission
  }
}

export type NewMail = { id: string, threadId: string, from?: { name?: string, email: string }, subject: string, preview: string, mailbox: string }
export type NewMailEvent = { account: number, emails: NewMail[], more?: number }
export type InView = { account: string, mailbox: string } | null

// What the mail screen shows right now: mail arriving there is not
// announced while the tab is in front.
let inView: InView = null
export function setMailInView(v: { account: string, mailbox: string } | null) {
  inView = v
}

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
  const offs = [
    // Raising the notification is its own small chunk (mailAnnounce.ts),
    // fetched when the first mail arrives with notifications on: the
    // first page does not carry it.
    on('mail.new', (d: NewMailEvent) => {
      if (supported && enabled()) void import('./mailAnnounce').then((m) => m.announce(d, inView, onOffer)).catch(() => {})
    }),
    on('mail.unread', (d: { total: number }) => setTotal(d.total)),
  ]
  return () => offs.forEach((f) => f())
}
