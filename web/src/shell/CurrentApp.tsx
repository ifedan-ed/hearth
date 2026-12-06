// The open app's name in the header for an app with a short name
// (HearthModule's `short`), loaded with the first such app (Header.tsx).
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Link } from '../lib/router'
import type { HearthModule } from './modules'

// CurrentApp is the open app's name beside the launcher's button. On a
// phone the header's left part is what the buttons leave, so a long name
// can be cut mid-word ("Administra..." at 320 px): an app with a short
// name shows it when the whole one does not fit. Each new width tries the
// whole name again, and the check runs before the frame is painted, so
// neither name flickers. The header's buttons are sized by themselves,
// never by this name, so the swap cannot change the room it is measured in.
export default function CurrentApp({ app }: { app: HearthModule }) {
  const ref = useRef<HTMLAnchorElement>(null)
  const [width, setWidth] = useState(0)
  const [short, setShort] = useState(false)
  useEffect(() => {
    const box = ref.current?.parentElement
    if (!app.short || !box) return
    const seen = new ResizeObserver(([e]) => setWidth(Math.round(e.contentRect.width)))
    seen.observe(box)
    return () => seen.disconnect()
  }, [app.short])
  useLayoutEffect(() => setShort(false), [width, app.id])
  useLayoutEffect(() => {
    const el = ref.current
    if (app.short && !short && el && el.scrollWidth > el.clientWidth + 1) setShort(true)
  }, [short, width, app])
  return <Link ref={ref} href={app.route!} className="topbar-current" aria-label={short ? app.name : undefined}>{short ? app.short : app.name}</Link>
}
