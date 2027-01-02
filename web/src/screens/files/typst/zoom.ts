// The preview's zoom by hand, fetched once the preview stands (its
// buttons are there at once): Ctrl+wheel (a trackpad's pinch too) and a
// two-finger pinch, keeping the point under the fingers in place.
export function zoomByHand(el: HTMLElement, least: number, most: number, setZoom: (next: (z: number) => number) => void): () => void {
  const zoomBy = (k: number, cx: number, cy: number) => {
    setZoom((z) => {
      const nz = Math.min(most, Math.max(least, z * k))
      const r = el.getBoundingClientRect()
      const x = el.scrollLeft + cx - r.left
      const y = el.scrollTop + cy - r.top
      const f = nz / z
      requestAnimationFrame(() => {
        el.scrollLeft = x * f - (cx - r.left)
        el.scrollTop = y * f - (cy - r.top)
      })
      return nz
    })
  }
  const wheel = (e: WheelEvent) => {
    if (!e.ctrlKey) return
    e.preventDefault()
    zoomBy(Math.exp(-e.deltaY / 200), e.clientX, e.clientY)
  }
  const pts = new Map<number, { x: number; y: number }>()
  let last = 0
  const dist = () => {
    const [a, b] = [...pts.values()]
    return Math.hypot(a.x - b.x, a.y - b.y)
  }
  const down = (e: PointerEvent) => {
    if (e.pointerType !== 'touch') return
    pts.set(e.pointerId, { x: e.clientX, y: e.clientY })
    if (pts.size === 2) last = dist()
  }
  const move = (e: PointerEvent) => {
    if (!pts.has(e.pointerId)) return
    pts.set(e.pointerId, { x: e.clientX, y: e.clientY })
    if (pts.size !== 2 || !last) return
    const d = dist()
    const [a, b] = [...pts.values()]
    zoomBy(d / last, (a.x + b.x) / 2, (a.y + b.y) / 2)
    last = d
  }
  const up = (e: PointerEvent) => {
    pts.delete(e.pointerId)
    if (pts.size < 2) last = 0
  }
  el.addEventListener('wheel', wheel, { passive: false })
  el.addEventListener('pointerdown', down)
  el.addEventListener('pointermove', move)
  addEventListener('pointerup', up)
  addEventListener('pointercancel', up)
  return () => {
    el.removeEventListener('wheel', wheel)
    el.removeEventListener('pointerdown', down)
    el.removeEventListener('pointermove', move)
    removeEventListener('pointerup', up)
    removeEventListener('pointercancel', up)
  }
}
