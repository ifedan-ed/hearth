// Keeping one's place in a file dependably: both readers hand every new
// place to a saver, which sends it a moment after scrolling stops, and at
// once when the tab is hidden (switching apps on a phone, locking it,
// another tab) or the page goes away (closing it, following a link),
// with a request that outlives the page (fetch's keepalive). Before, the
// place was sent only by a timer and on leaving the screen in the app, so
// closing the tab or putting a phone away within the second lost it.
import { useEffect, useRef } from 'react'
import { csrfToken } from '../../api/client'
import type { EpubPosition, PdfPosition } from './api'

// WAIT is how long after the last move the place is sent.
const WAIT = 800

type Place = { position: EpubPosition | PdfPosition; percent: number; title?: string }

// send PUTs a place; keepalive when the page may be going away. It goes
// by fetch here rather than api(): api() has no keepalive, and the first
// page's code stays as it is. True once the server has it.
function send(id: number, p: Place, keepalive: boolean): Promise<boolean> {
  const body = { position: p.position, percent: Math.max(0, Math.min(100, p.percent)), ...(p.title ? { title: p.title } : {}) }
  return fetch(`/api/v1/reader/${id}/progress`, {
    method: 'PUT', credentials: 'same-origin', keepalive,
    headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrfToken() },
    body: JSON.stringify(body),
  }).then((r) => r.ok, () => false)
}

// useProgress returns save(place): call it with every new place (a
// function, worked out only when it is sent: a book's place reads the
// page's layout); it sends the latest when scrolling stops, when the tab
// is hidden, when the page goes away and when the reader closes, and never
// the same place twice.
//
// waitForUser: opened by a link to a place (?page=, ?chapter=, ?mark=):
// nothing is saved until the person scrolls, taps, clicks or presses a
// key, so following a link never moves where they were reading.
export function useProgress(id: number, waitForUser = false): (p: () => Place) => void {
  const armed = useRef(!waitForUser)
  const pending = useRef<(() => Place) | null>(null)
  const sent = useRef('')
  // unsure is the place last sent until the server has it: a request
  // without keepalive is dropped when the page goes away, so a zoom or a
  // scroll followed at once by a reload or a link was lost (the next
  // flush found nothing new to send). Leaving sends it again.
  const unsure = useRef<Place | null>(null)
  const timer = useRef(0)
  const flush = useRef<(keepalive: boolean) => void>(() => {})
  flush.current = (keepalive) => {
    clearTimeout(timer.current)
    const p = pending.current?.()
    pending.current = null
    const key = p ? JSON.stringify(p.position) : ''
    // A scroll can report the same place again while its save is in
    // flight. Leaving still has to protect that unconfirmed save.
    if (!p || key === sent.current) {
      const again = unsure.current
      if (keepalive && again) {
        unsure.current = null
        void send(id, again, true)
      }
      return
    }
    sent.current = key
    unsure.current = keepalive ? null : p
    void send(id, p, keepalive).then((ok) => { if (ok && unsure.current === p) unsure.current = null })
  }
  useEffect(() => {
    if (armed.current) return
    const arm = () => {
      armed.current = true
      for (const k of kinds) window.removeEventListener(k, arm, true)
    }
    const kinds = ['wheel', 'touchstart', 'pointerdown', 'keydown'] as const
    for (const k of kinds) window.addEventListener(k, arm, { capture: true, passive: true })
    return () => { for (const k of kinds) window.removeEventListener(k, arm, true) }
  }, [])
  useEffect(() => {
    const hidden = () => { if (document.visibilityState === 'hidden') flush.current(true) }
    const gone = () => flush.current(true)
    document.addEventListener('visibilitychange', hidden)
    window.addEventListener('pagehide', gone)
    return () => {
      document.removeEventListener('visibilitychange', hidden)
      window.removeEventListener('pagehide', gone)
      flush.current(true)
    }
  }, [])
  const save = useRef((p: () => Place) => {
    if (!armed.current) return
    pending.current = p
    clearTimeout(timer.current)
    timer.current = window.setTimeout(() => flush.current(false), WAIT)
  })
  return save.current
}
