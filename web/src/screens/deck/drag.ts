// Dragging cards and stacks with a mouse, a pen or a finger, on Pointer
// Events (no library). A mouse drag starts after the pointer moves a few
// pixels, so a click still opens the card; a finger must rest for a
// moment first (long press), so a swipe still scrolls the board. While
// dragging, a picture of the item follows the pointer, the drop place is
// worked out from the stacks under it (each stack registers how to turn
// a height into an index, as its list may be windowed), and the board or
// stack scrolls when the pointer nears its edge. Keyboard moves live with
// the components (Space picks up, arrows move, Space drops).

// A place to drop: a stack and an index in it (cards), or an index among
// the stacks.
export type Drop = { stack: number; index: number } | { index: number }

// A stack's list, as the drag sees it.
export type Zone = {
  el: HTMLElement
  // indexAt turns a pointer's height into the index a card would land at.
  indexAt: (clientY: number) => number
}

// zones are the stacks' lists on screen, by stack id.
export const zones = new Map<number, Zone>()

type Options = {
  kind: 'card' | 'stack'
  el: HTMLElement
  // scroller: the board's sideways-scrolling row of stacks.
  scroller: HTMLElement | null
  onStart: () => void
  onOver: (d: Drop | null) => void
  onDrop: (d: Drop | null) => void
}

const MOUSE_SLOP = 5
const LONG_PRESS = 350
const EDGE = 48

// startDrag watches a pointer that went down on an item and turns it
// into a drag when it is one.
export function startDrag(e: PointerEvent | React.PointerEvent, o: Options) {
  if (e.button !== 0) return
  const touch = e.pointerType === 'touch'
  const x0 = e.clientX
  const y0 = e.clientY
  let x = x0
  let y = y0
  let dragging = false
  let ghost: HTMLElement | null = null
  let offset = { x: 0, y: 0 }
  let over: Drop | null = null
  let raf = 0
  const timer = touch ? window.setTimeout(() => begin(), LONG_PRESS) : 0

  const begin = () => {
    dragging = true
    const r = o.el.getBoundingClientRect()
    offset = { x: x - r.left, y: y - r.top }
    ghost = o.el.cloneNode(true) as HTMLElement
    ghost.classList.add('deck-ghost')
    ghost.removeAttribute('id')
    ghost.setAttribute('aria-hidden', 'true')
    Object.assign(ghost.style, { width: r.width + 'px', height: r.height + 'px', left: '0', top: '0' })
    document.body.appendChild(ghost)
    place()
    o.onStart()
    if (touch) navigator.vibrate?.(10)
    raf = requestAnimationFrame(tick)
  }

  const place = () => {
    if (ghost) ghost.style.transform = `translate(${x - offset.x}px, ${y - offset.y}px) rotate(2deg)`
  }

  // tick scrolls near an edge and works out the drop place each frame.
  const tick = () => {
    if (!dragging) return
    const sc = o.scroller
    if (sc) {
      const r = sc.getBoundingClientRect()
      if (x < r.left + EDGE) sc.scrollLeft -= 12
      else if (x > r.right - EDGE) sc.scrollLeft += 12
    }
    if (o.kind === 'card') {
      for (const z of zones.values()) {
        const r = z.el.getBoundingClientRect()
        if (x >= r.left && x <= r.right) {
          if (y < r.top + EDGE && y > r.top - EDGE) z.el.scrollTop -= 10
          else if (y > r.bottom - EDGE && y < r.bottom + EDGE) z.el.scrollTop += 10
        }
      }
    }
    const d = find()
    if (JSON.stringify(d) !== JSON.stringify(over)) {
      over = d
      o.onOver(d)
    }
    raf = requestAnimationFrame(tick)
  }

  // find is the drop place under the pointer: the stack whose column
  // holds it (or the nearest, sideways), the index by height.
  const find = (): Drop | null => {
    let best: { id: number; z: Zone; dist: number } | null = null
    for (const [id, z] of zones) {
      const r = z.el.getBoundingClientRect()
      const dist = x < r.left ? r.left - x : x > r.right ? x - r.right : 0
      if (!best || dist < best.dist) best = { id, z, dist }
    }
    if (!best || best.dist > 160) return null
    if (o.kind === 'card') return { stack: best.id, index: best.z.indexAt(y) }
    // Stacks: the index among the columns by their middles.
    const cols = [...zones.entries()].map(([id, z]) => ({ id, r: z.el.getBoundingClientRect() })).sort((a, b) => a.r.left - b.r.left)
    let index = 0
    for (const c of cols) if (x > c.r.left + c.r.width / 2) index++
    return { index }
  }

  const move = (ev: PointerEvent) => {
    if (ev.pointerId !== e.pointerId) return
    x = ev.clientX
    y = ev.clientY
    if (!dragging) {
      const far = Math.hypot(x - x0, y - y0)
      if (touch) {
        // Moving before the long press is a scroll, not a drag.
        if (far > 8) end(false)
        return
      }
      if (far < MOUSE_SLOP) return
      begin()
    }
    place()
  }
  // While a finger drags, the page must not scroll under it.
  const noScroll = (ev: TouchEvent) => {
    if (dragging) ev.preventDefault()
  }
  const up = (ev: PointerEvent) => {
    if (ev.pointerId === e.pointerId) end(true)
  }
  const cancel = (ev: PointerEvent) => {
    if (ev.pointerId === e.pointerId) end(false)
  }
  const key = (ev: KeyboardEvent) => {
    if (ev.key === 'Escape') end(false)
  }
  // A click right after a drag would open the card: swallow it.
  const swallow = (ev: MouseEvent) => {
    ev.stopPropagation()
    ev.preventDefault()
  }

  const end = (drop: boolean) => {
    clearTimeout(timer)
    cancelAnimationFrame(raf)
    removeEventListener('pointermove', move)
    removeEventListener('pointerup', up)
    removeEventListener('pointercancel', cancel)
    removeEventListener('keydown', key)
    document.removeEventListener('touchmove', noScroll)
    ghost?.remove()
    if (!dragging) return
    dragging = false
    if (drop) {
      addEventListener('click', swallow, { capture: true, once: true })
      setTimeout(() => removeEventListener('click', swallow, { capture: true }), 0)
    }
    o.onDrop(drop ? (over ?? find()) : null)
  }

  addEventListener('pointermove', move)
  addEventListener('pointerup', up)
  addEventListener('pointercancel', cancel)
  addEventListener('keydown', key)
  document.addEventListener('touchmove', noScroll, { passive: false })
}
