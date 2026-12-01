// A highlight opened from Library (?mark=, Reader.tsx) flashes once on
// screen, so the eye finds which one it is at once. Its own small module:
// the reading screen loads it, and neither view's chunk.
// flashWhenSeen flashes highlight id's boxes once the first of them is on
// screen in the reading view (a book's chapter or a PDF's page may still
// be drawing): the reading view opened at a highlight shows which one it
// is. It gives up after a few seconds, and returns the function that
// stops it.
export function flashWhenSeen(id: number, scroller: () => HTMLElement | null): () => void {
  let frame = 0
  let clear = 0
  const until = performance.now() + 5000
  const look = () => {
    const sc = scroller()
    const els = sc ? [...sc.querySelectorAll<HTMLElement>(`[data-mark="${id}"]`)] : []
    const first = els[0]?.getBoundingClientRect()
    const box = sc?.getBoundingClientRect()
    if (first && box && first.height > 0 && first.top < box.bottom && first.bottom > box.top) {
      for (const el of els) el.classList.add('reader-flash')
      clear = window.setTimeout(() => els.forEach((el) => el.classList.remove('reader-flash')), 2000)
      return
    }
    if (performance.now() < until) frame = requestAnimationFrame(look)
  }
  frame = requestAnimationFrame(look)
  return () => {
    cancelAnimationFrame(frame)
    clearTimeout(clear)
  }
}
