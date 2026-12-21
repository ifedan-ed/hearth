// Unhandled errors go to Hearth, which forwards them to the error tracker
// (POST /api/v1/client-errors). A tiny reporter, not a tracker's SDK: it is
// all the app needs, at a few hundred bytes.
import { csrfToken } from '../api/client'

let sent = 0

// report sends one error; the shell's Guard reports what it caught with it.
export function report(message: string, stack?: string) {
  if (sent++ > 10) return // one broken page must not flood
  const body = JSON.stringify({ message: message.slice(0, 1000), stack: stack?.slice(0, 8000), path: location.pathname.split('/', 2).join('/') })
  // keepalive: the report still goes if the page is closing. The CSRF token
  // goes along because a signed-in browser's cookie does.
  fetch('/api/v1/client-errors', {
    method: 'POST', body, keepalive: true, credentials: 'same-origin', referrerPolicy: 'no-referrer',
    headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrfToken() },
  }).catch(() => {})
}

export function installErrorReporting() {
  window.addEventListener('error', (e) => report(e.message, e.error?.stack))
  window.addEventListener('unhandledrejection', (e) => {
    const r = e.reason
    // ApiErrors are answers, shown on screen; not bugs.
    if (r && typeof r === 'object' && 'status' in r) return
    report(String(r?.message ?? r), r?.stack)
  })
}
