// What other modules add to a host module's navigation (the Library in
// Files, Signing in PDF): each guest's entries, under its caption when it
// has one. The host puts this after its own rows and draws the guest's
// view when hostedFor(path) names one, so it never names a guest.
import { Fragment } from 'react'
import { NavCaption, NavItem } from '../ui/layout'
import type { Boot } from '../api/client'
import type { NavEntry } from './modules'
import { useRegistry } from './registry'

// openEntry is the entry a path belongs to: the one whose address (or
// `also`, for pages reached from it) is the longest start of the path.
export function openEntry(entries: NavEntry[], path: string): NavEntry | undefined {
  let best: NavEntry | undefined, len = -1
  for (const e of entries) {
    for (const at of [e.href.split('?')[0], e.also]) {
      if (!at || !(path === at || path.startsWith(at + '/')) || at.length <= len) continue
      best = e
      len = at.length
    }
  }
  return best
}

export function HostedNav({ host, path, boot }: { host: string; path: string; boot: Boot }) {
  const hosted = useRegistry().hosted(host, boot)
  return (
    <>
      {hosted.map((h) => {
        const open = openEntry(h.nav, path)
        return (
          <Fragment key={h.path}>
            {h.caption && <NavCaption title={h.caption} />}
            {h.nav.filter((e) => e.visible?.(boot) ?? true).map((e) => <NavItem key={e.id} name={e.title} icon={e.icon} href={e.href} active={open === e} />)}
          </Fragment>
        )
      })}
    </>
  )
}
