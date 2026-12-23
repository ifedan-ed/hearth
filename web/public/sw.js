// Hearth's service worker: every notification a browser shows for Hearth
// (internal/push web.go; Maintainer, 2026-12-11: "use like another app notifs, let
// it not be fragmented, always use best web standards"). The server sends
// the bell's notifications, new mail and Talk's calls by Web Push (RFC
// 8030, encrypted for this browser: RFC 8291); the browser wakes this
// worker, which shows them with registration.showNotification, with the
// options another app's worker uses (its public/sw.js: body,
// icon, tag, data.url; Maintainer, 2026-12-11: "exactly like another app's"): the
// browser's own timed notification, kept in its notification centre
// after. No page raises one.
//
// Scoped to the whole site, it has no fetch handler: every request goes
// to the network as if it were not there. The end-to-end link pages keep
// their own relay (elink-sw.js, scoped to /e/).
'use strict'

/** A PNG: desktop notifications do not all draw SVG. */
const ICON = '/notification-icon.png'

self.addEventListener('install', () => self.skipWaiting())
self.addEventListener('activate', (e) => e.waitUntil(self.clients.claim()))

// A message is JSON {kind, title, body, tag, url, account, mailbox,
// state, room} (push.WebMessage). A newer one with the same tag replaces an
// older one still shown.
self.addEventListener('push', (e) => {
  let m = null
  try { m = e.data ? e.data.json() : null } catch { /* not Hearth's */ }
  if (!m || typeof m.tag !== 'string') return
  e.waitUntil(arrived(m))
})

async function arrived(m) {
  if (m.kind === 'call' && m.state !== 'ring') return callOver(m)
  // A Hearth tab in front already shows it: the bell's count, the call
  // ringing on the page, or the mailbox the mail arrived in.
  if (await shownInFront(m)) return
  return self.registration.showNotification(m.title || 'Hearth', {
    body: m.body || '',
    icon: ICON,
    tag: m.tag,
    data: { url: m.url },
  })
}

// callOver: a call answered elsewhere takes its ring away; one that ended
// unanswered becomes a missed call. A ring no longer shown (pressed,
// dismissed, or never shown because a tab was in front) is left alone.
async function callOver(m) {
  const ringing = await self.registration.getNotifications({ tag: m.tag })
  if (ringing.length === 0) return
  if (m.state === 'answered') {
    ringing.forEach((n) => n.close())
    return
  }
  // The ring was the call's own (its title the caller) or the bell's
  // "Call from Ada" under the instance's name.
  const was = ringing[0]
  const from = /^(?:Video call|Call) from (.+)$/.exec(was.body)
  return self.registration.showNotification(was.title, {
    body: from ? 'Missed call from ' + from[1] : 'Missed call',
    icon: ICON,
    tag: m.tag,
    data: { url: m.url },
  })
}

// front is the Hearth tab the person is looking at, if any (not a link
// page: those are a stranger's view of a shared folder).
async function front() {
  const tabs = await self.clients.matchAll({ type: 'window', includeUncontrolled: true })
  return tabs.find((c) => c.focused && c.visibilityState === 'visible' && own(c)) || null
}

function own(c) {
  const u = new URL(c.url)
  return u.origin === self.location.origin && !u.pathname.startsWith('/e/')
}

// shownInFront: with a Hearth tab in front, the bell and a ringing call
// show there; a chat's new message only when the tab shows that chat;
// new mail only when the tab's list is that mailbox, which only the mail
// screen knows (it answers; anything else, or no answer in a moment, is a
// no).
async function shownInFront(m) {
  const tab = await front()
  if (!tab) return false
  // A chat's new message: only that chat on screen shows it (its address
  // names the chat).
  if (m.kind === 'talk') return new URL(tab.url).pathname === '/talk/r/' + m.room
  if (m.kind !== 'mail') return true
  if (!new URL(tab.url).pathname.startsWith('/mail')) return false
  return ask(tab, { type: 'hearth-mail-in-view', account: m.account, mailbox: m.mailbox }, 500)
}

// A press opens what the notification names (data.url, a path on this
// site): in a Hearth tab already open if there is one, else a new tab.
// The tab is asked first to go there itself (its router, no reload); a
// tab that does not answer (its page has not loaded that code) is sent
// there as a page load.
self.addEventListener('notificationclick', (e) => {
  e.notification.close()
  e.waitUntil(openIn(sameSite(e.notification.data && e.notification.data.url)))
})

async function openIn(target) {
  const tabs = await self.clients.matchAll({ type: 'window', includeUncontrolled: true })
  // A tab already on that meeting's page is only brought forward: loading
  // it again would drop who is in it.
  const there = /^\/(meet|join)\//.test(new URL(target).pathname) && tabs.find((c) => c.url === target)
  if (there) {
    try { return await there.focus() } catch { /* not allowed: as any other */ }
  }
  const tab = tabs.find(own)
  if (!tab) return self.clients.openWindow(target)
  // Focusing needs the press's user activation; a browser that refuses it
  // still gets the tab sent to the message.
  try { await tab.focus() } catch { /* not allowed: carry on */ }
  if (await ask(tab, { type: 'hearth-notification-open', url: target }, 1500)) return
  try {
    await tab.navigate(target)
  } catch {
    // Not controlled by this worker (opened before it was installed).
    await self.clients.openWindow(target)
  }
}

// ask posts a question to a tab and waits up to ms for its yes.
function ask(tab, msg, ms) {
  return new Promise((resolve) => {
    const ch = new MessageChannel()
    const t = setTimeout(() => resolve(false), ms)
    ch.port1.onmessage = (r) => { clearTimeout(t); resolve(r.data === true) }
    tab.postMessage(msg, [ch.port2])
  })
}

// Only a path on this site is opened: a notification can never send a
// press anywhere else.
function sameSite(url) {
  const home = new URL('/', self.location.origin).href
  if (typeof url !== 'string' || !url.startsWith('/')) return home
  try {
    // "/\elsewhere" is read as "//elsewhere": the origin is checked
    // after parsing, not guessed from the text.
    const u = new URL(url, self.location.origin)
    return u.origin === self.location.origin ? u.href : home
  } catch {
    return home
  }
}
