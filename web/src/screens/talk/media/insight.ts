// inSight tells a sticker when it comes into sight and when it leaves:
// one watcher for every sticker in the page (a chat's, the picker's). A
// sticker's picture is asked for only once it is in sight, and an
// animated one moves only while it is, so neither a long chat of
// stickers nor a pack of 120 costs more than what fits in the window,
// whatever a browser does with images out of sight. "In sight" reaches
// 200 pixels past the window's edge (and, where the browser can, past a
// scrolling box's: Chromium's scrollMargin), so a sticker is there as it
// scrolls in.
const told = new WeakMap<Element, (on: boolean) => void>()
let watcher: IntersectionObserver | null = null

export function inSight(el: Element, tell: (on: boolean) => void) {
  watcher ??= new IntersectionObserver((seen) => seen.forEach((e) => told.get(e.target)?.(e.isIntersecting)),
    { rootMargin: '200px', scrollMargin: '200px' } as IntersectionObserverInit)
  told.set(el, tell)
  watcher.observe(el)
  return () => {
    watcher?.unobserve(el)
    told.delete(el)
  }
}
