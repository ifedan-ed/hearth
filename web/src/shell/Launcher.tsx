// The launcher: what the header's nine dots (and Ctrl+K) open, and the
// one place apps are switched from. A find field, the apps opened last, the first apps of the person's own order as
// tiles (the rest one press away under "All apps", where the registry's
// groups are quiet captions), and the files changed last beside them.
// It draws only from what is already there (the registry, the page's own
// data, the recent files kept by shell/recentFiles.ts), so it is on
// screen at once and asks for nothing when it opens. On a phone it is a
// full-screen sheet.
//
// Nothing that can be made is offered here (Maintainer, 2026-11-25: making
// things is Files' own New menu, where every app's new things lead
// anyway). Every app is a module's registration: no app is named here.
import { useEffect, useMemo, useRef, useState } from 'react'
import type { Boot } from '../api/client'
import { ago } from '../lib/format'
import { Link, navigate } from '../lib/router'
import { placeOf } from '../screens/files/paths'
import { Icon, useMoreIcons } from '../ui/icons'
import { IconButton } from '../ui/ui'
import { find, recentApps, step, type Found } from './launcherNavigation'
import type { HearthModule, MenuGroup, SearchResult } from './modules'
import { fileHref, useRecentFiles, type RecentFile } from './recentFiles'
import { useRegistry } from './registry'

// The apps' grid is this many tiles to a row (header.css), which is also
// how far the up and down arrows move.
const COLS = 4
// The files search is asked this long after the last key.
const PAUSE_MS = 150
// REST is how long the pointer stays on an app before its code is fetched.
const REST = 60
// How many apps the launcher shows before "All apps": two rows. Enough
// for what is used every day; a short, calm panel however many apps an
// instance has.
const FIRST = COLS * 2

export type LauncherProps = {
  boot: Boot
  // The apps in the person's order, without the hidden ones.
  apps: HearthModule[]
  // The same apps by group, for "All apps".
  groups: MenuGroup[]
  // The last eight app ids remembered by the header.
  recentIds: string[]
  current?: HearthModule
  // Unread counts by app id.
  badges: Record<string, number>
  // A phone: a full-screen sheet with its own close button, and no
  // keyboard raised until the field is tapped.
  sheet: boolean
  close: () => void
  // The sheet's own Close button: closes and hands the focus back to
  // the header's button, as Escape does.
  dismiss: () => void
}

export function Launcher({ boot, apps, groups, recentIds, current, badges, sheet, close, dismiss }: LauncherProps) {
  const recent = useMemo(() => recentApps(apps, recentIds, current?.kind === 'app' ? current.id : undefined), [apps, recentIds, current])
  const [q, setQ] = useState('')
  const [sel, setSel] = useState(-1)
  // "All apps": every app under its group's caption, in place of the
  // first few. Each opening starts from the short view.
  const [all, setAll] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  const recentFiles = useRecentFiles()
  const term = q.trim()
  const remote = useFilesSearch(boot, term)
  // A found file may carry any icon: the rest of the icons come with the
  // first search.
  useMoreIcons(term !== '')

  const found: Found[] = useMemo(() => find(term, apps, [
    ...(recentFiles ?? []).map((f): SearchResult => ({ href: fileHref(f.path), title: f.name, sub: f.path.slice(0, f.path.lastIndexOf('/')) || '/', icon: f.isDir ? 'folder' : 'file' })),
    ...remote,
  ]), [term, apps, recentFiles, remote])
  // The apps as the grid shows them: the first of the person's order, or
  // (all) one group after another, the person's order inside each. The
  // open app is always among the first, in the last place if need be.
  const tiles = useMemo(() => {
    if (all) return [...apps.filter((a) => !a.group), ...groups.flatMap((g) => g.apps)]
    const first = apps.slice(0, FIRST)
    const open = apps.find((a) => a.id === current?.id)
    return open && !first.includes(open) ? [...first.slice(0, FIRST - 1), open] : first
  }, [all, apps, groups, current])

  // A panel: the find field takes the focus. A phone's sheet: its Close
  // button does, so a screen reader starts inside it and no keyboard
  // comes up over the apps until the field is tapped.
  const root = useRef<HTMLDivElement>(null)
  useEffect(() => {
    // preventScroll: the panel is fixed under the header, so there is
    // nothing to bring into view, and WebKit would lay the page out for it.
    if (sheet) root.current?.querySelector<HTMLElement>('.launcher-head button')?.focus({ preventScroll: true })
    else input.current?.focus({ preventScroll: true })
  }, [sheet])
  // Typing starts again from the first match, which Enter opens.
  useEffect(() => setSel(term ? 0 : -1), [term])

  const go = (href: string) => {
    close()
    navigate(href)
  }
  const onKeyDown = (e: React.KeyboardEvent) => {
    const arrows = ['ArrowDown', 'ArrowUp', 'ArrowLeft', 'ArrowRight']
    if (e.key === 'Enter') {
      const href = term ? found[sel]?.href : tiles[sel]?.route
      if (!href) return
      e.preventDefault()
      go(href)
    } else if (term && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
      e.preventDefault()
      setSel((s) => step(s, e.key, found.length, 1))
    } else if (!term && arrows.includes(e.key)) {
      // Left and right belong to the text while there is some.
      e.preventDefault()
      setSel((s) => step(s, e.key, tiles.length, COLS))
    }
  }
  const toggleAll = () => {
    setAll((v) => !v)
    setSel(-1)
  }

  // An app's code is on its way as the pointer rests on its tile, or a
  // finger touches it: most of the wait is over by the click.
  const resting = useRef<ReturnType<typeof setTimeout>>(undefined)
  useEffect(() => () => clearTimeout(resting.current), [])
  const rest = (a?: HearthModule) => {
    clearTimeout(resting.current)
    if (a) resting.current = setTimeout(() => a.screen?.ahead?.(), REST)
  }

  const tile = (a: HearthModule) => {
    const on = current?.id === a.id
    const n = badges[a.id] ?? 0
    return (
      <Link key={a.id} id={`launcher-app-${a.id}`} href={a.route!} onClick={close} aria-current={on ? 'page' : undefined}
        onPointerEnter={() => rest(a)} onPointerLeave={() => rest()} onPointerDown={() => a.screen?.ahead?.()}
        className={`launcher-tile${on ? ' active' : ''}${tiles[sel]?.id === a.id ? ' sel' : ''}`} aria-label={n > 0 ? `${a.name}, ${n} unread` : a.name}>
        <span className="launcher-tile-icon"><Icon name={a.icon} size={24} />{n > 0 && <span className="launcher-badge" aria-hidden>{n > 99 ? '99+' : n}</span>}</span>
        <span className="launcher-tile-name">{a.name}</span>
      </Link>
    )
  }
  const active = term ? (found[sel] ? `launcher-found-${sel}` : undefined) : (tiles[sel] ? `launcher-app-${tiles[sel].id}` : undefined)

  return (
    <div ref={root} className="popover launcher" data-surface={sheet ? 'dialog' : 'popover'} role="dialog" aria-label="Apps"
      aria-modal={sheet || undefined} onKeyDown={sheet ? (e) => keepTab(e, root.current) : undefined}>
      {sheet && (
        <div className="launcher-head">
          <h2>Apps</h2>
          <IconButton icon="x" label="Close" onClick={dismiss} />
        </div>
      )}
      <div className="launcher-top">
        <label className="launcher-find">
          <Icon name="search" size={20} />
          <input ref={input} type="search" placeholder="Find apps and files" aria-label="Find apps and files" value={q} onChange={(e) => setQ(e.target.value)} onKeyDown={onKeyDown}
            role="combobox" aria-expanded={term !== ''} aria-controls="launcher-list" aria-activedescendant={active} autoComplete="off" />
        </label>
      </div>
      {term ? (
        <ul className="launcher-found launcher-body" id="launcher-list" role="listbox" aria-label="Found">
          {found.length === 0 && <li className="muted launcher-none">Nothing by that name</li>}
          {found.map((f, i) => (
            <li key={f.key} role="none">
              {/* A link: the browser's own menu and a new tab work on it.
                  A press leaves the focus in the field. */}
              <a id={`launcher-found-${i}`} role="option" aria-selected={i === sel} href={f.href} tabIndex={-1} onMouseDown={(e) => e.preventDefault()} onClick={(e) => plain(e) && go(f.href)}>
                <span className="launcher-found-icon"><Icon name={f.icon} size={20} /></span>
                <span className="launcher-found-title">{f.title}</span>
                <span className="muted launcher-found-sub">{f.sub}</span>
              </a>
            </li>
          ))}
        </ul>
      ) : (
        <div className="launcher-body">
          {recent.length > 0 && (
            <nav className="launcher-recent" aria-label="Recent apps">
              <h3>Recent</h3>
              {recent.map((a) => <Link key={a.id} href={a.route!} onClick={close} className="launcher-chip"><Icon name={a.icon} size={18} />{a.name}</Link>)}
            </nav>
          )}
          <div className="launcher-cols">
            <nav aria-label="All apps" id="launcher-list">
              <div className="launcher-caption">
                <h3>Apps</h3>
                {apps.length > FIRST && <button className="launcher-toggle" aria-pressed={all} onClick={toggleAll}>All apps</button>}
              </div>
              {all ? groups.filter((g) => g.apps.length > 0).map((g, i) => (
                <section key={g.id} aria-labelledby={`launcher-group-${g.id}`}>
                  <h4 className="launcher-group" id={`launcher-group-${g.id}`}>{g.caption}</h4>
                  {/* The dashboard has no group: it leads the first. */}
                  <div className="launcher-grid">{i === 0 && apps.filter((a) => !a.group).map(tile)}{g.apps.map(tile)}</div>
                </section>
              )) : <div className="launcher-grid">{tiles.map(tile)}</div>}
            </nav>
            <section aria-labelledby="launcher-files" className="launcher-files">
              <div className="launcher-caption"><h3 id="launcher-files">Recent files</h3></div>
              {recentFiles && recentFiles.length === 0 && <p className="muted launcher-none">No recent files</p>}
              <ul>
                {(recentFiles ?? []).map((f) => (
                  <li key={f.id}>
                    <Link href={fileHref(f.path)} onClick={close}>
                      <FileFigure file={f} />
                      <span className="launcher-file-text">
                        <span className="launcher-file-name">{f.name}</span>
                        <span className="muted launcher-file-where">{placeOf(f.path)} · {ago(f.mtime)}</span>
                      </span>
                    </Link>
                  </li>
                ))}
              </ul>
            </section>
          </div>
        </div>
      )}
    </div>
  )
}

// plain takes a plain click from the browser; any other (a new tab, a new
// window) is left to it.
function plain(e: React.MouseEvent): boolean {
  if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return false
  e.preventDefault()
  return true
}

/**
 * keepTab keeps Tab and Shift+Tab inside a full-screen sheet: from its
 * last control to its first and back, as a modal dialog does, so the
 * focus never goes to the page hidden under it.
 */
function keepTab(e: React.KeyboardEvent, root: HTMLElement | null) {
  if (e.key !== 'Tab' || !root) return
  const all = [...root.querySelectorAll<HTMLElement>('a[href], button:not([disabled]), input:not([disabled]), [tabindex]')].filter((el) => el.tabIndex >= 0)
  if (all.length === 0) return
  const first = all[0], last = all[all.length - 1]
  if (e.shiftKey && document.activeElement === first) {
    e.preventDefault()
    last.focus()
  } else if (!e.shiftKey && document.activeElement === last) {
    e.preventDefault()
    first.focus()
  }
}

/**
 * FileFigure is a recent file's picture: one framed tile for every file,
 * holding its thumbnail when it has one and it loads, and the file's
 * icon otherwise (the icon stays under the thumbnail until then, so the
 * tile is never an empty or unframed block).
 */
function FileFigure({ file }: { file: RecentFile }) {
  const [failed, setFailed] = useState(false)
  return (
    <span className="launcher-file-fig">
      <Icon name={file.isDir ? 'folder' : 'file'} size={22} />
      {file.preview && !failed && <img src={`/api/v1/files/preview?path=${encodeURIComponent(file.path)}&w=64&h=64&v=${file.etag}`} alt="" onError={() => setFailed(true)} />}
    </span>
  )
}

/**
 * useFilesSearch asks the search providers that serve the launcher
 * (Files') for a term, after a pause in typing; a provider that fails is
 * left out. The latest term's answer is the only one kept.
 */
function useFilesSearch(boot: Boot, term: string): SearchResult[] {
  const registry = useRegistry()
  const [results, setResults] = useState<SearchResult[]>([])
  useEffect(() => {
    setResults([])
    if (!term) return
    let live = true
    const ctx = { user: boot.user!, apps: boot.apps.map((a) => a.id), registry }
    const t = setTimeout(async () => {
      const lists = await Promise.all(registry.search(boot).filter((p) => p.launcher && p.remote).map((p) => p.remote!(term.toLowerCase(), ctx, { limit: p.few ?? 8 }).then((r) => r.items, () => [] as SearchResult[])))
      if (live) setResults(lists.flat())
    }, PAUSE_MS)
    return () => {
      live = false
      clearTimeout(t)
    }
  }, [boot, term, registry])
  return results
}
