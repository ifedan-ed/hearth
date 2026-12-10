// Raising a new-mail notification (the shell's mailNotify.ts decides when
// and fetches this on the first one: it is not in the first page).
import { navigate } from '../lib/router'
import { asked, type InView, type NewMailEvent } from './mailNotify'

/** Up to this many arrive as separate notifications; more become one. */
const GROUP_OVER = 3

const open = (account: number, id: string) => navigate(`/mail?open=${account}:${encodeURIComponent(id)}`)

export function announce(d: NewMailEvent, inView: InView, onOffer: (() => void) | null) {
  const front = document.visibilityState === 'visible' && document.hasFocus()
  const fresh = d.emails.filter((e) => !(front && inView && inView.account === String(d.account) && inView.mailbox === e.mailbox))
  if (fresh.length === 0) return
  if (Notification.permission === 'default') {
    if (!asked()) onOffer?.()
    return
  }
  if (Notification.permission !== 'granted') return
  const total = fresh.length + (d.more ?? 0)
  if (total <= GROUP_OVER) {
    for (const e of fresh) {
      // Two open tabs show one notification, not two (the tag).
      show(e.from?.name || e.from?.email || 'New message', [e.subject || '(no subject)', e.preview].filter(Boolean).join('\n').slice(0, 240),
        `hearth-mail:${d.account}:${e.id}`, () => open(d.account, e.id))
    }
    return
  }
  const senders = [...new Set(fresh.map((e) => e.from?.name || e.from?.email || ''))].filter(Boolean).slice(0, 4)
  show(`${total} new messages`, senders.join(', '), `hearth-mail:group:${d.account}`, () => navigate('/mail'))
}

// show raises one notification, asked to stay until it is pressed or
// dismissed (Maintainer, 2026-12-10: Firefox put them away too fast to
// read). Chrome, Edge and Firefox on Windows honour that; the others
// keep their own few seconds. A press brings the tab forward and goes
// where `go` says.
function show(title: string, body: string, tag: string, go: () => void) {
  const n = new Notification(title, { body, tag, requireInteraction: true })
  n.onclick = () => {
    window.focus()
    go()
    n.close()
  }
}
