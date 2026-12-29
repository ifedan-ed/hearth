// The header's search box: the field, and how it opens and closes. What
// opens under it, the asking and the drawing of results, is a chunk of
// its own (screens/search/Box.tsx), fetched when the field takes the
// focus, so the first page carries none of it. "/" puts the cursor in it
// from anywhere; Enter with nothing chosen opens the search page.
import { useEffect, useRef, useState } from 'react'
import type { Boot } from '../api/client'
import { navigate } from '../lib/router'
import { useBackCloses } from '../lib/viewport'
import { Icon } from '../ui/icons'
import { IconButton } from '../ui/ui'
import { groupHref } from './searchAll'

const loadBox = () => import('../screens/search/Box')

export function Search({ boot }: { boot: Boot }) {
  const [q, setQ] = useState('')
  const term = q.trim()
  const [open, setOpen] = useState(false)
  const [expanded, setExpanded] = useState(false)
  // The row the arrow keys are on, by its element's id.
  const [chosen, setChosen] = useState<string>()
  const input = useRef<HTMLInputElement>(null)
  const keys = useRef<((e?: React.KeyboardEvent) => boolean) | null>(null)
  // Gone since a deploy (lib/stale.ts), the box shows nothing, and Enter
  // opens the search page, whose own missing code loads the page again.
  const [box, setBox] = useState<Awaited<ReturnType<typeof loadBox>>>()
  const warm = () => void loadBox().then(setBox, () => {})
  // The phone's search covers the header: back closes it.
  const leave = () => { setQ(''); setExpanded(false) }
  useBackCloses(expanded, leave)

  const go = (href: string) => {
    leave()
    setOpen(false)
    navigate(href)
  }
  const key = (e: React.KeyboardEvent) => {
    if (e.key === 'Escape') { setOpen(false); setExpanded(false); input.current?.blur() }
    else if (keys.current?.(e)) e.preventDefault()
    else if (e.key === 'Enter' && term) { e.preventDefault(); go(groupHref(term)) }
  }
  useEffect(() => {
    // "/" focuses the search box, as in most apps. Ctrl+K is the
    // launcher's (shell/Header.tsx): one key to look for something, one
    // to go somewhere.
    const h = (e: KeyboardEvent) => {
      // The key's real target, inside a shadow root too (the Typst
      // editor's): there e.target is only the root's host, and "/" typed
      // in a comment ("// note") opened search.
      const t = e.composedPath()[0] as HTMLElement
      const typing = t.matches?.('input, textarea') || t.isContentEditable
      if (e.key === '/' && !typing && !e.ctrlKey && !e.metaKey && !e.altKey) {
        e.preventDefault()
        setExpanded(true)
        input.current?.focus()
      }
    }
    window.addEventListener('keydown', h)
    return () => window.removeEventListener('keydown', h)
  }, [])

  return (
    <div className={`search${expanded ? ' expanded' : ''}`} role="search">
      <span className="only-phone search-toggle">
        <IconButton icon="search" label="Search" onClick={() => { setExpanded(true); setTimeout(() => input.current?.focus()) }} />
      </span>
      <label className="search-box">
        <Icon name="search" size={20} />
        <input ref={input} type="search" placeholder="Search" aria-label="Search" value={q} onChange={(e) => { setQ(e.target.value); setOpen(true) }}
          onFocus={() => { setOpen(true); warm() }} onBlur={() => setTimeout(() => { if (keys.current?.()) return; setOpen(false); if (!q) setExpanded(false) }, 150)} onKeyDown={key}
          role="combobox" aria-expanded={open && !!term} aria-controls="search-results" aria-activedescendant={open ? chosen : undefined} autoComplete="off" />
        <span className="kbd hide-phone" aria-hidden>/</span>
      </label>
      {expanded && <span className="only-phone"><IconButton icon="x" label="Close search" onClick={leave} /></span>}
      {open && box && <box.default boot={boot} text={q} keys={keys} say={setChosen} setText={setQ} go={go} />}
    </div>
  )
}
