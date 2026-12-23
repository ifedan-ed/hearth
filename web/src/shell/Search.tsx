// The header's search box: one field over every module's search
// providers, the results grouped by what they are, a few of each. A group
// with more ends in "Show all", which opens its page of the search
// (/search?group=<id>, screens/search/SearchScreen.tsx); "All results"
// opens the search page itself. "/" puts the cursor in it from anywhere.
import { useEffect, useRef, useState } from 'react'
import type { Boot } from '../api/client'
import { navigate } from '../lib/router'
import { useBackCloses } from '../lib/viewport'
import { registry } from '../modules'
import { Icon, useMoreIcons } from '../ui/icons'
import { IconButton } from '../ui/ui'
import { marked } from './marked'
import { groupHref, localGroups, type Group } from './searchAll'


// warm fetches the asking chunk (screens/search/remotes.ts) when the box
// takes the focus, so the first search waits for no code.
const warm = () => void import('../screens/search/remotes').catch(() => {})

// Search asks every module's search providers (modules/*.ts): the local
// ones at each key, the remote ones together after a pause in typing.
export function Search({ boot }: { boot: Boot }) {
  const [q, setQ] = useState('')
  const [groups, setGroups] = useState<Group[]>([])
  const [asked, setAsked] = useState(false)
  const [open, setOpen] = useState(false)
  const [sel, setSel] = useState(0)
  const [expanded, setExpanded] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  // The phone's search covers the header: back closes it.
  useBackCloses(expanded, () => { setQ(''); setExpanded(false) })
  const term = q.trim()
  // What the arrow keys walk, by address: the results, each group's
  // Show all, and All results at the foot.
  const rows = groups.flatMap((g) => [...g.items.map((r) => r.href), ...(g.more ? [groupHref(term, g.id)] : [])])
  if (rows.length) rows.push(groupHref(term))
  // A result may carry any icon (a settings section's), so the rest of
  // the icons come when the box is first used.
  useMoreIcons(open)

  useEffect(() => {
    const term = q.trim().toLowerCase()
    if (!term) {
      setGroups([])
      return
    }
    const providers = registry.search(boot)
    const ctx = { user: boot.user!, apps: boot.apps.map((a) => a.id), registry }
    setGroups(localGroups(providers, term, ctx))
    setAsked(false)
    setSel(0)
    // Each provider's answer shows as it comes, and "No results" only when
    // all have answered; one for an older term is dropped.
    let now = true
    // Wait for a pause in typing, then ask every provider at once.
    const t = setTimeout(async () => {
      // The asking code is a chunk of its own, fetched with the first
      // search. Gone since a deploy (lib/stale.ts): the box keeps what it
      // found by itself, and Enter opens the search page, whose own
      // missing code loads the page again.
      const asking = await import('../screens/search/remotes').catch(() => null)
      await asking?.allGroups(providers, term, ctx, (all) => now && setGroups(all.filter((g) => g.items.length)))
      if (now) setAsked(true)
    }, 150)
    return () => { now = false; clearTimeout(t) }
  }, [q, boot])

  const go = (href: string) => {
    setQ('')
    setOpen(false)
    setExpanded(false)
    navigate(href)
  }
  const key = (e: React.KeyboardEvent) => {
    if (e.key === 'ArrowDown') { e.preventDefault(); setSel((s) => Math.min(s + 1, rows.length - 1)) }
    else if (e.key === 'ArrowUp') { e.preventDefault(); setSel((s) => Math.max(s - 1, 0)) }
    else if (e.key === 'Enter' && term) {
      // Enter with nothing to pick opens the search page.
      e.preventDefault()
      go(rows[sel] ?? groupHref(term))
    }
    else if (e.key === 'Escape') { setOpen(false); setExpanded(false); input.current?.blur() }
  }
  useEffect(() => {
    // "/" focuses the search box, as in most apps. Ctrl+K is the
    // launcher's (shell/Header.tsx): one key to look for something, one
    // to go somewhere.
    const h = (e: KeyboardEvent) => {
      // The key's real target, inside a shadow root too (the Typst
      // editor's): there e.target is only the root's host, and "/" typed
      // in a comment ("// note") opened search.
      const t = e.composedPath()[0] ?? e.target
      const typing = t instanceof HTMLInputElement || t instanceof HTMLTextAreaElement || (t instanceof HTMLElement && t.isContentEditable)
      if (e.key === '/' && !typing && !e.ctrlKey && !e.metaKey && !e.altKey) {
        e.preventDefault()
        setExpanded(true)
        input.current?.focus()
      }
    }
    window.addEventListener('keydown', h)
    return () => window.removeEventListener('keydown', h)
  }, [])

  let n = -1
  return (
    <div className={`search${expanded ? ' expanded' : ''}`} role="search">
      <span className="only-phone search-toggle">
        <IconButton icon="search" label="Search" onClick={() => { setExpanded(true); setTimeout(() => input.current?.focus(), 0) }} />
      </span>
      <label className="search-box">
        <Icon name="search" size={20} />
        <input ref={input} type="search" placeholder="Search" aria-label="Search" value={q} onChange={(e) => { setQ(e.target.value); setOpen(true) }}
          onFocus={() => { setOpen(true); warm() }} onBlur={() => setTimeout(() => { setOpen(false); if (!q) setExpanded(false) }, 150)} onKeyDown={key}
          role="combobox" aria-expanded={open && rows.length > 0} aria-controls="search-results" autoComplete="off" />
        <span className="kbd hide-phone" aria-hidden>/</span>
      </label>
      {expanded && <span className="only-phone"><IconButton icon="x" label="Close search" onClick={() => { setQ(''); setExpanded(false) }} /></span>}
      {open && q.trim() && (
        <ul className="popover search-results" id="search-results" role="listbox" aria-label="Search results">
          {rows.length === 0 ? <li className="muted">{asked ? 'No results' : 'Searching…'}</li> : groups.map((g) => (
            <li key={'g' + g.id} role="group" aria-label={g.name}>
              <span className="group" aria-hidden>{g.name}</span>
              <ul role="none">
                {g.items.map((r) => {
                  const i = ++n
                  return (
                    <li key={g.id + r.href + r.title} role="option" aria-selected={i === sel} onMouseDown={(e) => { e.preventDefault(); go(r.href) }}>
                      <span className="list-icon"><Icon name={r.icon} size={20} /></span>
                      <span className="result-text">
                        <span className="result-title">{r.title}</span>
                        {r.sub && <span className="muted">{r.sub}</span>}
                        {r.snippet && <span className="result-snippet">{marked(r.snippet)}</span>}
                      </span>
                    </li>
                  )
                })}
                {g.more && (() => {
                  const i = ++n
                  return (
                    <li role="option" className="result-more" aria-selected={i === sel} aria-label={`Show all ${g.name}`} onMouseDown={(e) => { e.preventDefault(); go(groupHref(term, g.id)) }}>
                      Show all
                    </li>
                  )
                })()}
              </ul>
            </li>
          ))}
          {rows.length > 0 && (() => {
            const i = ++n
            return (
              <li role="option" className="result-more result-all" aria-selected={i === sel} onMouseDown={(e) => { e.preventDefault(); go(groupHref(term)) }}>
                <Icon name="search" size={20} />
                All results
              </li>
            )
          })()}
        </ul>
      )}
    </div>
  )
}
