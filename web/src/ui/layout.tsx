// The frame every app screen is drawn in:
// the left app navigation (a "New" button at the top, the app's views and
// collections, its settings at the foot), the content beside it, and an
// optional right sidebar for the open item's details. At phone width the
// navigation slides in over the content from the toggle button and the
// sidebar covers the screen. Screens build from these pieces only, so they
// all look and behave the same (docs/design.md).
//
// Each piece names its surface kind in data-surface (nav, sidebar;
// ui.tsx's dialog, rowmenu's menu, the shell's panel, Home's cards; the
// shared .popover and .card classes count as well): e2e/surfaces.ts finds
// them by it and checks each stands on a
// solid neutral colour, so a screen built from these is checked as well.
import { createContext, useContext, useEffect, useState, type MouseEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { useEscape } from '../lib/dismiss'
import { useBackCloses } from '../lib/viewport'
import { Link, usePath } from '../lib/router'
import { Icon, type IconName } from './icons'
import { IconButton } from './ui'

// PHONE is the width below which the navigation is an overlay (1024px).
const PHONE = '(max-width: 1023px)'

const phone = () => typeof matchMedia === 'function' && matchMedia(PHONE).matches

// framed: inside an AppFrame with a navigation, so a toggle has something
// to open (Page draws one only then).
type NavState = { open: boolean; setOpen: (open: boolean) => void; framed: boolean }
const NavContext = createContext<NavState>({ open: true, setOpen: () => {}, framed: false })

// An automatic route change closes the drawer. Let a screen wait for
// the person using it without waiting on the wide navigation column.
export function useNavigationDrawerOpen() {
  const { open, framed } = useContext(NavContext)
  return framed && open && phone()
}

// The frame's right column: an AppSidebar drawn anywhere inside the frame
// (deep in a list, beside the item it describes) is moved here by a portal,
// so screens keep the sidebar's state next to the item and the layout
// stays the frame's business.
const SidebarSlot = createContext<HTMLElement | null>(null)

// AppFrame holds the navigation, the content and the sidebar column. The
// navigation starts open on a wide screen and closed on a phone, and on a
// phone closes again whenever the route changes (a view was picked).
export function AppFrame({ navigation, children, className }: { navigation?: ReactNode; children: ReactNode; className?: string }) {
  const [open, setOpen] = useState(() => !phone())
  const [slot, setSlot] = useState<HTMLElement | null>(null)
  const path = usePath()
  useEffect(() => {
    if (phone()) setOpen(false)
  }, [path])
  // The overlay navigation closes with a phone's back gesture.
  useBackCloses(open && phone(), () => setOpen(false))
  // Escape closes the overlay navigation on a phone.
  useEffect(() => {
    if (!open) return
    const esc = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && phone()) setOpen(false)
    }
    addEventListener('keydown', esc)
    return () => removeEventListener('keydown', esc)
  }, [open])
  return (
    <NavContext.Provider value={{ open, setOpen, framed: !!navigation }}>
      <SidebarSlot.Provider value={slot}>
        <div className={`app-frame${navigation ? '' : ' no-nav'}${open ? ' nav-open' : ' nav-closed'}${className ? ' ' + className : ''}`}>
          {navigation}
          {navigation && open && <div className="app-navigation-scrim" onClick={() => setOpen(false)} aria-hidden />}
          <main className="app-content">{children}</main>
          <div className="app-sidebar-slot" ref={setSlot} />
        </div>
      </SidebarSlot.Provider>
    </NavContext.Provider>
  )
}

// NavToggle opens and closes the navigation; screens put it first in
// their content's top row.
export function NavToggle() {
  const { open, setOpen, framed } = useContext(NavContext)
  if (!framed) return null
  return (
    <button className="icon-btn nav-toggle" aria-label={open ? 'Close navigation' : 'Open navigation'} title={open ? 'Close navigation' : 'Open navigation'}
      aria-expanded={open} onClick={() => setOpen(!open)}>
      <Icon name="panel" />
    </button>
  )
}

export function AppNavigation({ label, children, footer, top }: { label: string; children: ReactNode; footer?: ReactNode; top?: ReactNode }) {
  return (
    <nav className="app-navigation" aria-label={label} data-surface="nav">
      {top && <div className="app-navigation-top">{top}</div>}
      <div className="app-navigation-list">{children}</div>
      {footer && <div className="app-navigation-footer">{footer}</div>}
    </nav>
  )
}

type NavItemProps = {
  name: ReactNode
  icon?: IconName
  // A leading mark in place of an icon (a calendar's colour dot).
  lead?: ReactNode
  href?: string
  onClick?: (e: MouseEvent) => void
  onContextMenu?: (e: MouseEvent) => void
  active?: boolean
  count?: number | string
  // Buttons shown at the row's end (the "..." menu of a collection).
  actions?: ReactNode
  dim?: boolean
  disabled?: boolean
  title?: string
  className?: string
  // stay: the pick changes the navigation itself, so on a phone the
  // drawer stays open; expanded: whether the rows under this one show.
  stay?: boolean
  expanded?: boolean
}

// NavItem is one row of the navigation: a link to a view or a button that
// filters the screen, with an optional count and actions.
export function NavItem({ name, icon, lead, href, onClick: picked, onContextMenu, active, count, actions, dim, disabled, title, className, stay, expanded }: NavItemProps) {
  // On a phone the overlay navigation closes after a pick, whether it
  // changed the route or only the screen's filter.
  const { setOpen } = useContext(NavContext)
  const onClick = (e: MouseEvent) => {
    picked?.(e)
    if (!stay && phone()) setOpen(false)
  }
  const cls = `nav-item${active ? ' active' : ''}${dim ? ' dim' : ''}${className ? ' ' + className : ''}`
  const inner = (
    <>
      {lead ?? (icon && <Icon name={icon} size={20} />)}
      <span className="nav-item-name">{name}</span>
      {count !== undefined && count !== '' && count !== 0 && <span className="nav-count">{count}</span>}
    </>
  )
  return (
    <div className={`nav-row${actions ? ' with-actions' : ''}`}>
      {href !== undefined ? (
        <Link href={href} className={cls} onClick={onClick} onContextMenu={onContextMenu} aria-current={active ? 'page' : undefined} title={title}>{inner}</Link>
      ) : (
        <button type="button" className={cls} onClick={onClick} onContextMenu={onContextMenu} aria-current={active ? 'true' : undefined} aria-expanded={expanded} disabled={disabled} title={title}>{inner}</button>
      )}
      {actions && <span className="nav-actions" onClickCapture={() => { if (phone()) setOpen(false) }}>{actions}</span>}
    </div>
  )
}

// NavCaption heads a group of rows ("Calendars", "Address books"), with an
// optional button such as "New calendar".
// On a phone its button closes the overlay navigation, as a row's does:
// what it opens (a dialog, a menu) is shown over the content.
export function NavCaption({ title, action }: { title: string; action?: ReactNode }) {
  const { setOpen } = useContext(NavContext)
  return (
    <h3 className="nav-caption">
      <span>{title}</span>
      {action && <span onClickCapture={() => { if (phone()) setOpen(false) }}>{action}</span>}
    </h3>
  )
}

// NavSettings is the app's settings entry at the foot of its navigation.
export function NavSettings({ name, href, onClick, active }: { name: string; href?: string; onClick?: () => void; active?: boolean }) {
  return <NavItem name={name} icon="settings" href={href} onClick={onClick} active={active} />
}

type SidebarProps = {
  title: ReactNode
  subtitle?: ReactNode
  // A leading picture: the file's icon or preview, a contact's photo.
  figure?: ReactNode
  label: string
  closeLabel?: string
  onClose: () => void
  actions?: ReactNode
  tabs?: { id: string; label: string; icon: IconName }[]
  tab?: string
  onTab?: (id: string) => void
  children: ReactNode
}

// AppSidebar is the right-hand panel with an item's details, with tabs
// (icon over label, the open one underlined).
export function AppSidebar({ title, subtitle, figure, label, closeLabel = 'Close sidebar', onClose, actions, tabs, tab, onTab, children }: SidebarProps) {
  useEscape(onClose)
  const slot = useContext(SidebarSlot)
  const panel = (
    <aside className="app-sidebar" aria-label={label} data-surface="sidebar">
      <header className="app-sidebar-head">
        {figure && <span className="app-sidebar-figure">{figure}</span>}
        <div className="app-sidebar-titles">
          <h2>{title}</h2>
          {subtitle && <p className="app-sidebar-sub">{subtitle}</p>}
        </div>
        {actions}
        <IconButton icon="x" label={closeLabel} onClick={onClose} />
      </header>
      {tabs && tabs.length > 1 && (
        <div className="app-sidebar-tabs" role="tablist">
          {tabs.map((t) => (
            <button key={t.id} role="tab" aria-selected={tab === t.id} onClick={() => onTab?.(t.id)}>
              <Icon name={t.icon} size={20} /><span>{t.label}</span>
            </button>
          ))}
        </div>
      )}
      <div className="app-sidebar-body">{children}</div>
    </aside>
  )
  return slot ? createPortal(panel, slot) : panel
}

// InSidebar puts a screen's own panel (one with its own header, as the
// task panel) in the frame's sidebar column, without AppSidebar's head.
export function InSidebar({ label, children }: { label: string; children: ReactNode }) {
  const slot = useContext(SidebarSlot)
  const panel = <aside className="app-sidebar" aria-label={label} data-surface="sidebar">{children}</aside>
  return slot ? createPortal(panel, slot) : panel
}
