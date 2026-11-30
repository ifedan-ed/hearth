// The header's search box: one field over every module's search
// providers, the results grouped by what they are. "/" puts the cursor in
// it from anywhere.
import { useEffect, useRef, useState } from 'react'
import type { Boot } from '../api/client'
import { navigate } from '../lib/router'
import { useBackCloses } from '../lib/viewport'
import { registry } from '../modules'
import { Icon, useMoreIcons } from '../ui/icons'
import { IconButton } from '../ui/ui'
import type { SearchResult, Snippet } from './modules'

// marked is a passage with its matched words in <mark>.
function marked({ text, marks }: Snippet) {
  const out: React.ReactNode[] = []
  let at = 0
  for (const [a, b] of marks) {
    out.push(text.slice(at, a), <mark key={a}>{text.slice(a, b)}</mark>)
    at = b
  }
  out.push(text.slice(at))
  return out
}

// A group of results under its provider's name (Files, Mail, Events).
type Group = { name: string; items: SearchResult[] }

// Search asks every module's search providers (modules/*.ts): the local
// ones at each key, the remote ones together after a pause in typing.
export function Search({ boot }: { boot: Boot }) {
  const [q, setQ] = useState('')
  const [groups, setGroups] = useState<Group[]>([])
  const [open, setOpen] = useState(false)
  const [sel, setSel] = useState(0)
  const [expanded, setExpanded] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  // The phone's search covers the header: back closes it.
  useBackCloses(expanded, () => { setQ(''); setExpanded(false) })
  const results = groups.flatMap((g) => g.items)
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
    const local: Group[] = providers.filter((p) => p.local).map((p) => ({ name: p.name, items: p.local!(term, ctx) }))
    setGroups(local.filter((g) => g.items.length))
    // Wait for a pause in typing, then ask every remote provider at once;
    // one that fails is left out, the others still show.
    const t = setTimeout(async () => {
      const found = await Promise.all(providers.map(async (p): Promise<Group> => {
        if (p.local) return { name: p.name, items: p.local(term, ctx) }
        try {
          return { name: p.name, items: (await p.remote?.(term, ctx)) ?? [] }
        } catch {
          return { name: p.name, items: [] }
        }
      }))
      setGroups(found.filter((g) => g.items.length))
      setSel(0)
    }, 150)
    return () => clearTimeout(t)
  }, [q, boot])

  const go = (r: SearchResult) => {
    setQ('')
    setOpen(false)
    setExpanded(false)
    navigate(r.href)
  }
  const key = (e: React.KeyboardEvent) => {
    if (e.key === 'ArrowDown') { e.preventDefault(); setSel((s) => Math.min(s + 1, results.length - 1)) }
    else if (e.key === 'ArrowUp') { e.preventDefault(); setSel((s) => Math.max(s - 1, 0)) }
    else if (e.key === 'Enter' && results[sel]) { e.preventDefault(); go(results[sel]) }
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
          onFocus={() => setOpen(true)} onBlur={() => setTimeout(() => { setOpen(false); if (!q) setExpanded(false) }, 150)} onKeyDown={key}
          role="combobox" aria-expanded={open && results.length > 0} aria-controls="search-results" autoComplete="off" />
        <span className="kbd hide-phone" aria-hidden>/</span>
      </label>
      {expanded && <span className="only-phone"><IconButton icon="x" label="Close search" onClick={() => { setQ(''); setExpanded(false) }} /></span>}
      {open && q.trim() && (
        <ul className="popover search-results" id="search-results" role="listbox" aria-label="Search results">
          {results.length === 0 ? <li className="muted">No results</li> : groups.map((g) => (
            <li key={'g' + g.name} role="group" aria-label={g.name}>
              <span className="group" aria-hidden>{g.name}</span>
              <ul role="none">
                {g.items.map((r) => {
                  const i = ++n
                  return (
                    <li key={g.name + r.href + r.title} role="option" aria-selected={i === sel} onMouseDown={(e) => { e.preventDefault(); go(r) }}>
                      <span className="list-icon"><Icon name={r.icon} size={20} /></span>
                      <span className="result-text">
                        <span className="result-title">{r.title}</span>
                        {r.sub && <span className="muted">{r.sub}</span>}
                        {r.snippet && <span className="result-snippet">{marked(r.snippet)}</span>}
                      </span>
                    </li>
                  )
                })}
              </ul>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
