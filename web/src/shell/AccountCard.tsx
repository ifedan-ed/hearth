// The account card: what the picture at the header's right end opens.
// Who is signed in, one way to their settings, the space they use, the
// pages reached from here (Administration: the registry's `page`
// modules), the theme as a labelled switch, and Sign out.
//
// A small dialog of ordinary links and buttons, not an ARIA menu: it
// holds a switch and a figure besides the links, and a menu promises
// arrow keys over menu items only. The focus moves into it when it
// opens (Tab walks it in order); Escape and a press outside close it and
// hand the focus back to the picture (Header.tsx, useDismiss).
import { useEffect, useRef, useState } from 'react'
import type { Boot } from '../api/client'
import { Link } from '../lib/router'
import { currentTheme, setTheme, type Theme } from '../lib/theme'
import { size } from '../screens/files/paths'
import { Icon } from '../ui/icons'
import { Avatar } from '../ui/ui'
import { useRegistry } from './registry'

const themes: { id: Theme; label: string; icon: 'monitor' | 'sun' | 'moon' }[] = [
  { id: 'system', label: 'System', icon: 'monitor' },
  { id: 'light', label: 'Light', icon: 'sun' },
  { id: 'dark', label: 'Dark', icon: 'moon' },
]

export function AccountCard({ boot, signOut, close }: { boot: Boot; signOut: () => void; close: () => void }) {
  const user = boot.user!
  const registry = useRegistry()
  const name = user.displayName || user.username
  const [theme, setThemeState] = useState<Theme>(currentTheme())
  const pick = (t: Theme) => {
    void setTheme(t)
    setThemeState(t)
  }
  // Settings is the card's own button ("Manage account"); the other
  // pages (Administration, for admins) are rows.
  const pages = registry.modules.filter((m) => m.kind === 'page' && m.route && (!m.visible || m.visible(user)))
  const settings = pages.find((m) => m.id === 'settings')
  const q = boot.quota
  // A limit of zero is no limit: the figure alone, without a bar.
  const part = q && q.limit > 0 ? Math.min(100, Math.round((q.used / q.limit) * 100)) : null
  const card = useRef<HTMLDivElement>(null)
  useEffect(() => card.current?.querySelector<HTMLElement>('a, button')?.focus(), [])
  return (
    <div ref={card} className="popover account" data-surface="popover" role="dialog" aria-label="Account">
      <div className="account-head">
        <Avatar name={name} size={72} />
        <strong className="account-name">{name}</strong>
        <span className="muted account-address">{user.email || user.username}</span>
        {settings && <Link href={settings.route!} onClick={close} className="account-manage">Manage account</Link>}
      </div>
      {q && (
        <Link href="/files" onClick={close} className="account-storage" aria-label={part === null ? `Storage, ${size(q.used)} used` : `Storage, ${size(q.used)} of ${size(q.limit)} used`}>
          <span className="account-storage-line"><span>Storage</span><span className="muted">{part === null ? `${size(q.used)} used` : `${size(q.used)} of ${size(q.limit)}`}</span></span>
          {part !== null && <span className="account-storage-bar"><span style={{ width: `${Math.max(part, 2)}%` }} /></span>}
        </Link>
      )}
      <div className="account-rows">
        {pages.filter((m) => m !== settings).map((m) => (
          <Link key={m.id} href={m.route!} onClick={close}><Icon name={m.icon} size={20} />{m.name}</Link>
        ))}
      </div>
      <div className="account-theme" role="group" aria-label="Theme">
        {themes.map((t) => (
          <button key={t.id} aria-pressed={theme === t.id} onClick={() => pick(t.id)}><Icon name={t.icon} size={18} />{t.label}</button>
        ))}
      </div>
      <div className="account-rows">
        <button onClick={signOut}><Icon name="logout" size={20} />Sign out</button>
      </div>
    </div>
  )
}
