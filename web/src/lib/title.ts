// The page's title: the browser tab's name, and the name in the phone apps'
// own bar (lib/inApp.ts). A screen or a file open over it says its name with
// useTitle for as long as it is there, and the innermost name shows. A file
// closed, or one that never came, leaves the name of what is under it: its
// folder, or the app the Shell names. The unread mail's count stands in front:
// "(3) Inbox - Hearth Suite".
import { useEffect, useState } from 'react'
import { inApp } from './inApp'

// The apps take " - Hearth" off for their bar, and show nothing new for
// "Hearth" alone.
const suite = inApp ? 'Hearth' : 'Hearth Suite'
const names = new Map<number, string>()
let last = 0
let unread = 0

function draw() {
  document.title = (unread > 0 ? `(${unread > 999 ? '999+' : unread}) ` : '') + (names.get(Math.max(...names.keys())) ?? suite)
}

export function setUnreadTitle(n: number) {
  unread = n
  draw()
}

/** useTitle names the page while the component is there; without a name yet,
 *  what is around it keeps its own. site: what the title ends in. */
export function useTitle(name?: string | null | false, site = suite): void {
  // Numbered as it is first drawn: what is inside comes after what is around it.
  const [n] = useState(() => ++last)
  useEffect(() => {
    if (!name) return
    names.set(n, `${name} - ${site}`)
    draw()
    return () => {
      names.delete(n)
      draw()
    }
  }, [n, name, site])
}
