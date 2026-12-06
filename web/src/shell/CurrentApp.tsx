// The open app's name in the header on a phone (Header.tsx loads it
// there, off the first page's script).
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Link } from '../lib/router'
import { Icon } from '../ui/icons'
import type { HearthModule } from './modules'

// The ways to name the app, from the whole name at the title's size to
// the app's icon alone.
type Fit = 'whole' | 'small' | 'short' | 'icon'

// CurrentApp is the open app's name beside the launcher's button. On a
// phone the header's left part is only what its buttons leave (search,
// the Copilot, the bell and the account): 84 px on a 320 px iPhone, where
// "Settings" was cut to "Setting" and "Administration" to "Administra".
// A name is never cut: the whole name at the title's size, else at body
// size, else the app's short name (HearthModule's `short`), else its icon,
// the whole name staying the link's accessible name. Each new width
// starts again from the whole name, and each step is measured before the
// frame is painted, so no cut name flickers. The header's buttons are
// sized by themselves, never by this name, so a step cannot change the
// room it is measured in.
export default function CurrentApp({ app }: { app: HearthModule }) {
  const ref = useRef<HTMLAnchorElement>(null)
  const [width, setWidth] = useState(0)
  const [fit, setFit] = useState<Fit>('whole')
  useEffect(() => {
    const box = ref.current?.parentElement
    if (!box) return
    const seen = new ResizeObserver(([e]) => setWidth(Math.round(e.contentRect.width)))
    seen.observe(box)
    return () => seen.disconnect()
  }, [])
  useLayoutEffect(() => setFit('whole'), [width, app.id])
  useLayoutEffect(() => {
    const el = ref.current
    if (!el || fit === 'icon' || el.scrollWidth <= el.clientWidth + 1) return
    setFit(fit === 'whole' ? 'small' : fit === 'small' && app.short ? 'short' : 'icon')
  }, [fit, width, app])
  const cls = `topbar-current${fit === 'whole' ? '' : fit === 'icon' ? ' topbar-current-icon' : ' topbar-current-small'}`
  return (
    <Link ref={ref} href={app.route!} className={cls} aria-label={fit === 'short' || fit === 'icon' ? app.name : undefined}>
      {fit === 'icon' ? <Icon name={app.icon} size={24} /> : fit === 'short' ? app.short : app.name}
    </Link>
  )
}
