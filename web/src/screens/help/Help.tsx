// Help: the manual (docs/manual) inside Hearth, at /help. The user guide
// for everyone, the administration guide for Hearth's admins only, one
// search over the parts a person may read.
//
// The pages are packed at build time by scripts/help-docs.mjs (the
// virtual module below): the contents come with this screen's chunk,
// each page and each part's search index is a chunk fetched when it is
// opened, and nothing is on the first page. Pages are drawn by the one
// Markdown renderer (ui/markdown), so links between pages become Help's
// own addresses and pictures the built assets.
//
//   /help                  the user guide's contents page
//   /help/<part>           a part's contents page
//   /help/<part>/<page>    a page; #anchor scrolls to a heading
import { useEffect, useMemo, useState, type MouseEvent } from 'react'
import { parts, loadPage, loadSearch, type HelpPage, type HelpSection } from 'virtual:hearth-help'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { useTitle } from '../../lib/title'
import type { ScreenProps } from '../../shell/modules'
import { Icon } from '../../ui/icons'
import { AppFrame, AppNavigation, NavCaption, NavItem, NavToggle } from '../../ui/layout'
import { Markdown, type MarkdownOptions } from '../../ui/markdown'
import { NoAccess } from '../../shell/noaccess'
import { Empty, Loading } from '../../ui/ui'
import './help.css'

type Place = { part: string; slug: string }

// place reads the address; an unknown part, or the admin part for
// someone who is not an admin, is the user guide's contents.
function place(path: string, admin: boolean): Place {
  const [, , part = 'user', slug = 'index'] = path.split('/')
  if (!parts.some((p) => p.id === part) || (part === 'admin' && !admin)) return { part: 'user', slug: 'index' }
  return { part, slug }
}

const hrefOf = (p: Place) => `/help/${p.part}${p.slug === 'index' ? '' : '/' + p.slug}`

// docLink turns a link between the manual's pages ("files.md#versions",
// "../admin/storage.md") into Help's address, read from the page's part.
export function docLink(from: string, href: string): string | null {
  const [path, hash] = href.split('#')
  if (!path.endsWith('.md')) return null
  const segs = [from]
  for (const s of path.split('/')) {
    if (s === '..') segs.pop()
    else if (s && s !== '.') segs.push(s)
  }
  if (segs.length !== 2 || !parts.some((p) => p.id === segs[0])) return null
  return hrefOf({ part: segs[0], slug: segs[1].slice(0, -3) }) + (hash ? '#' + hash : '')
}

// toAnchor scrolls to the heading the address's #anchor names (the
// renderer gives headings the ids "user-content-<anchor>").
function toAnchor() {
  let id
  try { id = decodeURIComponent(location.hash.slice(1)) } catch { return }
  if (id) document.getElementById('user-content-' + id)?.scrollIntoView({ block: 'start' })
}

export default function Help({ boot, path }: ScreenProps) {
  const admin = !!boot.user?.isAdmin
  const here = place(path, admin)
  const readable = useMemo(() => parts.filter((p) => p.id !== 'admin' || admin), [admin])
  const [page, setPage] = useState<HelpPage | null | undefined>(undefined)
  const [failed, setFailed] = useState(false)
  const [q, setQ] = useState('')
  const key = `${here.part}/${here.slug}`
  const searching = !!q.trim()

  // Picking even the current page leaves the results. A modified click
  // opens a separate tab or window and keeps this one's search.
  const picked = (e: MouseEvent) => {
    if (!e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey) setQ('')
  }

  useEffect(() => {
    let live = true
    setQ('')
    setPage(undefined)
    setFailed(false)
    loadPage(here.part, here.slug).then((p) => {
      if (live) setPage(p)
    }, () => {
      if (!live) return
      setFailed(true)
      setPage(null)
    })
    return () => {
      live = false
    }
  }, [here.part, here.slug])
  useEffect(() => {
    // A hit on the current page remounts the article without fetching it.
    if (page && !searching) {
      toAnchor()
    }
  }, [page, searching])
  useTitle(page && `${page.title} - Help`)
  useUsable(page !== undefined)

  // Links: another page of the manual opens here, in Help; the same
  // page with an anchor only scrolls.
  const options = useMemo<MarkdownOptions>(() => ({
    top: 1,
    image: (src) => page?.images[src] ?? null,
    link: (href) => {
      const to = docLink(here.part, href)
      return to ? { href: to, open: () => { navigate(to); toAnchor() } } : null
    },
  }), [page, here.part])

  // The page's own "# Title" is the screen's heading.
  const body = page ? page.md.replace(/^#\s+.*\n/, '') : ''

  const nav = (
    <AppNavigation label="Help">
      {readable.map((p) => (
        <div key={p.id} role="group" aria-label={p.title}>
          <NavCaption title={p.title} />
          {/* A guide's index.md is its introduction; its pages are the
              items below (docs/manual/<part>/pages.txt). */}
          <NavItem name="Introduction" icon="info" href={hrefOf({ part: p.id, slug: 'index' })} onClick={picked} active={key === `${p.id}/index`} />
          {p.pages.map((pg) => <NavItem key={pg.slug} name={pg.title} icon="file" href={hrefOf({ part: p.id, slug: pg.slug })} onClick={picked} active={key === `${p.id}/${pg.slug}`} />)}
        </div>
      ))}
    </AppNavigation>
  )

  return (
    <AppFrame navigation={nav} className="help">
      <div className="app-page help-page">
        <div className="page-head">
          <NavToggle />
          <h1>{searching ? 'Search help' : page?.title ?? 'Help'}</h1>
        </div>
        {/* Above the page, not in the navigation: on a phone the
            navigation covers the page, and the results with it. */}
        <label className="search-box help-search">
          <Icon name="search" size={18} />
          <input type="search" placeholder="Search help" aria-label="Search help" value={q} onChange={(e) => setQ(e.target.value)} maxLength={200} />
        </label>
        {path.startsWith('/help/admin') && !admin && !searching ? <NoAccess what="admin" />
          : searching ? <Results q={q} parts={readable.map((p) => p.id)} picked={picked} />
          : page === undefined ? <Loading />
          : page === null ? <Empty icon="info" text={failed ? 'This page could not be loaded' : 'This page is not in the manual'} />
          : <article className="help-doc" key={key}><Markdown text={body} {...options} /></article>}
      </div>
    </AppFrame>
  )
}

type Hit = HelpSection & { part: string; score: number }

// Results searches the parts a person may read: every word must be in a
// section; a word in its heading or its page's title counts for more.
function Results({ q, parts: ids, picked }: { q: string; parts: string[]; picked: (e: MouseEvent) => void }) {
  const [index, setIndex] = useState<(HelpSection & { part: string })[] | 'failed' | null>(null)
  useEffect(() => {
    let live = true
    Promise.all(ids.map((id) => loadSearch(id).then((s) => s.map((x) => ({ ...x, part: id }))))).then((all) => live && setIndex(all.flat()), () => live && setIndex('failed'))
    return () => {
      live = false
    }
  }, [ids.join()]) // eslint-disable-line react-hooks/exhaustive-deps
  const words = q.toLowerCase().split(/\s+/).filter(Boolean)
  const hits = useMemo(() => {
    if (!index || index === 'failed') return []
    const out: Hit[] = []
    for (const s of index) {
      const head = (s.heading + ' ' + s.page).toLowerCase()
      const text = s.text.toLowerCase()
      let score = 0
      for (const w of words) {
        const inHead = head.includes(w)
        if (!inHead && !text.includes(w)) {
          score = -1
          break
        }
        score += inHead ? 5 : 1
      }
      if (score > 0) out.push({ ...s, score })
    }
    return out.sort((a, b) => b.score - a.score).slice(0, 40)
  }, [index, words.join(' ')]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!index) return <Loading />
  if (index === 'failed') return <Empty icon="info" text="The search could not be loaded" />
  if (!hits.length) return <Empty icon="search" text="No results" />
  return (
    <ul className="list help-results" aria-label="Results">
      {hits.map((h, i) => {
        const to = hrefOf({ part: h.part, slug: h.slug }) + (h.anchor ? '#' + h.anchor : '')
        return (
          <li key={to + i}>
            <Link className="list-main" href={to} onClick={picked}>
              <span className="list-text">
                <span className="list-title">{h.heading || h.page}</span>
                <span className="muted">{h.heading ? h.page : ''}{ids.length > 1 && h.part === 'admin' ? (h.heading ? ' · ' : '') + 'Administration manual' : ''}</span>
                <span className="help-snippet">{snippet(h.text, words)}</span>
              </span>
            </Link>
          </li>
        )
      })}
    </ul>
  )
}

// snippet is the part of a section's text around the first word found,
// about two lines long.
function snippet(text: string, words: string[]): string {
  const lower = text.toLowerCase()
  const at = Math.min(...words.map((w) => lower.indexOf(w)).filter((i) => i >= 0), text.length)
  const start = Math.max(0, at - 60)
  const s = text.slice(start, start + 180)
  return (start > 0 ? '... ' : '') + s + (start + 180 < text.length ? ' ...' : '')
}
