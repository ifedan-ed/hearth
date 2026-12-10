// stickyHead is the ref of a Files view's top row (.files-head, which
// sticks under the app's bar): it gives the row's height to its view as
// --files-head, so what sticks under it (the selection bar, the list's
// column row; files.css) sits just below it, whatever the row's height
// (a long folder name wrapping, a phone's smaller padding).
export function stickyHead(el: HTMLElement | null) {
  const view = el?.closest<HTMLElement>('.files-main')
  if (!el || !view) return
  const set = () => view.style.setProperty('--files-head', `${el.offsetHeight}px`)
  set()
  const ro = new ResizeObserver(set)
  ro.observe(el)
  return () => {
    ro.disconnect()
    view.style.removeProperty('--files-head')
  }
}
