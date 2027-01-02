// Pulling a message to the right replies quoting it, as phones' chat apps
// have it. Its own chunk, fetched with the first touch on a message.

// SWIPE is how far a message is pulled to the right to reply quoting it.
const SWIPE = 64

// drop ends the pull before: one whose finger was lifted while this chunk
// was on its way never ended by itself.
let drop = () => {}

// pull follows a touch that began on a message's line: the line moves with
// the finger (a transform set on the element, no redraw per move), ready
// shows the reply mark once it is far enough, and on release there reply
// answers by quoting it. A mostly vertical move is the list's scroll and is
// left alone.
export function pull(el: HTMLElement, touches: number, from: { x: number; y: number }, ready: (far: boolean) => void, reply: () => void) {
  drop()
  // A second finger is no pull.
  if (touches !== 1) return
  let on: boolean | undefined
  let far = false
  // Following the finger with no easing; the way back eases (talk.css).
  const set = (dx: number) => {
    el.style.transition = dx ? 'none' : ''
    el.style.transform = dx ? `translateX(${dx}px)` : ''
    if (far !== dx >= SWIPE) ready(far = !far)
  }
  const move = (e: TouchEvent) => {
    const t = e.touches[0]
    const dx = t.clientX - from.x
    const dy = Math.abs(t.clientY - from.y)
    if (on === undefined && (Math.abs(dx) > 8 || dy > 8)) on = dx > dy * 1.5
    if (on) set(Math.min(Math.max(dx, 0), SWIPE * 1.4))
  }
  const end = () => {
    const quote = far
    drop()
    if (quote) reply()
  }
  const cancel = () => drop()
  drop = () => {
    drop = () => {}
    el.removeEventListener('touchmove', move)
    el.removeEventListener('touchend', end)
    el.removeEventListener('touchcancel', cancel)
    if (on) set(0)
  }
  el.addEventListener('touchmove', move, { passive: true })
  el.addEventListener('touchend', end)
  el.addEventListener('touchcancel', cancel)
}
