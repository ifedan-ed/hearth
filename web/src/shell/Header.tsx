// The header over every signed-in screen: the launcher's button (nine
// dots), the instance's name and the open app's beside it, search in the
// middle, then the panel buttons (the Copilot), notifications, Settings
// and the account. It has no colour of its own and no row of app icons:
// every app is behind the launcher, which Ctrl+K (Cmd+K on a Mac) opens
// from anywhere. Nothing here names an app; the registry lists them.
//
// The header itself is on the first page; what its buttons open (the
// launcher, notifications, the account card: shell/menus.ts) is a chunk
// of its own, fetched when the page is idle, so a menu is on screen in
// the frame after the press and the first page does not carry it.
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { Boot } from '../api/client'
import { useDismiss } from '../lib/dismiss'
import { whenIdle } from '../lib/idle'
import { Link, usePath } from '../lib/router'
import { theming, useTheming } from '../lib/theming'
import { setBarTone, useBackCloses } from '../lib/viewport'
import { registry } from '../modules'
import { Brand } from '../screens/Brand'
import { Icon } from '../ui/icons'
import { Avatar } from '../ui/ui'
import { readRecent, recentApps, remember, writeRecent } from './launcher'
import type { HearthModule } from './modules'
import { startRecentFiles, wantRecentFiles } from './recentFiles'
import { Search } from './Search'

export type HeaderProps = {
  boot: Boot; current?: HearthModule; unread: number; setUnread: (n: number) => void; signOut: () => void; mailUnread: number
  panel: string | null; setPanel: (id: string | null) => void
}

// The menus' code, once it has arrived (kept outside the component: it
// is loaded once for the page).
type Menus = typeof import('./menus')
let menus: Menus | null = null
let loading: Promise<Menus> | null = null
// A load that failed (the connection dropped) is tried again at the next
// press.
const loadMenus = () => (loading ??= import('./menus').then((m) => (menus = m), (e) => { loading = null; throw e }))

// Where the launcher is a full-screen sheet (menus.css has the same
// width).
const phone = () => matchMedia('(max-width: 720px)').matches

export function Header({ boot, current, unread, setUnread, signOut, mailUnread, panel, setPanel }: HeaderProps) {
  const [menu, setMenu] = useState<'' | 'apps' | 'user' | 'bell'>('')
  const path = usePath()
  const user = boot.user!
  // The apps in the person's order, without the hidden ones: from the
  // live theming, so a change in Appearance shows at once.
  const live = useTheming()
  const apps = useMemo(() => registry.apps(boot, live.apps), [boot, live.apps])
  const groups = useMemo(() => registry.menu(boot, live.apps), [boot, live.apps])
  // Unread counts shown on an app's tile, by module id.
  const badges: Record<string, number> = { mail: mailUnread }
  // The menus are fetched ahead while the page is idle; a press that
  // comes sooner fetches them itself, and the menu shows when they are
  // there.
  const [, setLoaded] = useState(menus !== null)
  const fetchMenus = useCallback(() => void loadMenus().then(() => setLoaded(true), () => {}), [])
  useEffect(() => (menus ? undefined : whenIdle(fetchMenus)), [fetchMenus])
  const toggle = (m: typeof menu) => {
    fetchMenus()
    setMenu((cur) => (cur === m ? '' : m))
  }
  const close = useCallback(() => setMenu(''), [])
  useEffect(() => setMenu(''), [path])

  // Each menu closes on a press outside it and its button, or Escape
  // (which puts the focus back on the button); on a touch screen back
  // closes the launcher's sheet.
  const appsAnchor = useRef<HTMLDivElement>(null), appsButton = useRef<HTMLButtonElement>(null)
  const bellAnchor = useRef<HTMLDivElement>(null), bellButton = useRef<HTMLButtonElement>(null)
  const userAnchor = useRef<HTMLDivElement>(null), userButton = useRef<HTMLButtonElement>(null)
  useDismiss(menu === 'apps', close, appsAnchor, appsButton)
  useDismiss(menu === 'bell', close, bellAnchor, bellButton)
  useDismiss(menu === 'user', close, userAnchor, userButton)
  useBackCloses(menu === 'apps', close)

  // Ctrl+K (Cmd+K) opens the launcher with its find field ready, and
  // closes it again.
  useEffect(() => {
    const h = (e: KeyboardEvent) => {
      if (e.key.toLowerCase() !== 'k' || !(e.ctrlKey || e.metaKey) || e.altKey || e.shiftKey) return
      e.preventDefault()
      fetchMenus()
      wantRecentFiles()
      setMenu((cur) => (cur === 'apps' ? '' : 'apps'))
    }
    window.addEventListener('keydown', h)
    return () => window.removeEventListener('keydown', h)
  }, [fetchMenus])

  // The apps opened last, for the launcher's first row: remembered as
  // the open app changes.
  const [recentIds, setRecentIds] = useState(() => readRecent(user.id))
  const openId = current?.kind === 'app' ? current.id : undefined
  useEffect(() => {
    if (!openId) return
    setRecentIds((ids) => {
      const next = remember(ids, openId)
      writeRecent(user.id, next)
      return next
    })
  }, [openId, user.id])
  // The launcher's recent files are asked for on intent (the pointer over
  // its button, a press, the focus, Ctrl+K), before it draws; never in
  // the background (shell/recentFiles.ts).
  useEffect(() => startRecentFiles(), [])
  // The browser's own bar takes the header's neutral colour while the
  // header is there (the signed-out pages keep the primary colour).
  useEffect(() => {
    setBarTone('page')
    return () => setBarTone('brand')
  }, [])

  return (
    <header className="topbar" data-surface="header">
      <div className="topbar-left">
        <div className="pop-anchor" ref={appsAnchor}>
          <button ref={appsButton} className="icon-btn" aria-label="Apps" title="Apps" aria-keyshortcuts="Control+K Meta+K" aria-expanded={menu === 'apps'} aria-haspopup="dialog"
            onPointerEnter={wantRecentFiles} onPointerDown={wantRecentFiles} onFocus={wantRecentFiles} onClick={() => { wantRecentFiles(); toggle('apps') }}>
            <Icon name="grid" />
          </button>
          {menu === 'apps' && menus && <menus.Launcher boot={boot} apps={apps} groups={groups} recent={recentApps(apps, recentIds, openId)} current={current} badges={badges} sheet={phone()} close={close}
            dismiss={() => { close(); appsButton.current?.focus() }} />}
        </div>
        <Link href="/" className="topbar-brand" aria-label={`${theming().name} home`}><Brand small /></Link>
        {/* The open app beside the name, as "Hearth | Files". */}
        {current?.route && current.route !== '/' && <CurrentApp app={current} />}
      </div>
      <Search boot={boot} />
      <div className="topbar-right">
        {/* Panel buttons (the Copilot), from the modules; none for the
            app open full screen. */}
        {registry.panels(boot).filter((p) => p.id !== current?.id).map((p) => (
          <button key={p.id} className="icon-btn" aria-label={p.label} title={p.label} aria-expanded={panel === p.id}
            onClick={() => setPanel(panel === p.id ? null : p.id)}>
            <Icon name={p.icon} />
          </button>
        ))}
        <div className="pop-anchor" ref={bellAnchor}>
          <button ref={bellButton} className="icon-btn bell" aria-label={unread ? `Notifications, ${unread} unread` : 'Notifications'}
            aria-haspopup="dialog" aria-expanded={menu === 'bell'} onClick={() => toggle('bell')}>
            <Icon name="bell" />
            {unread > 0 && <span className="dot">{unread > 99 ? '99+' : unread}</span>}
          </button>
          {menu === 'bell' && menus && <menus.Notifications setUnread={setUnread} close={close} />}
        </div>
        <Link href="/settings" className="icon-btn hide-phone" aria-label="Settings" title="Settings"><Icon name="settings" /></Link>
        <div className="pop-anchor" ref={userAnchor}>
          <button ref={userButton} className="avatar-btn" aria-label="Account menu" aria-haspopup="dialog" aria-expanded={menu === 'user'} onClick={() => toggle('user')}>
            <Avatar name={user.displayName || user.username} size={32} />
          </button>
          {menu === 'user' && menus && <menus.AccountCard boot={boot} signOut={signOut} close={close} />}
        </div>
      </div>
    </header>
  )
}

// CurrentApp is the open app's name beside the launcher's button. On a
// phone the header's left part is what the buttons leave, so a long name
// can be cut mid-word ("Administra..." at 320 px): an app with a short
// name shows it when the whole one does not fit. Each new width tries the
// whole name again, and the check runs before the frame is painted, so
// neither name flickers. The header's buttons are sized by themselves,
// never by this name, so the swap cannot change the room it is measured in.
function CurrentApp({ app }: { app: HearthModule }) {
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
