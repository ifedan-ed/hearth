// Searching PubMed from References: PubMed's own search (its query
// language works: [au], [ti], [mh] ...), with its filters for years,
// publication types and free full text. Results already in one of the
// person's libraries are marked; one or many are added to a library, and
// to one of its collections, with their full PubMed records (abstract,
// MeSH); a paper already there joins the collection.
//
// Spelling: a search that finds fewer than five papers comes back with
// PubMed's own spelling of the terms when it has one (ESpell, asked by the
// server only then); "Did you mean ..." searches again with it.
//
// Abstracts: once a page of results shows, one request reads that page's
// abstracts (the results never wait for it). On a computer, pointing at a
// title (or the keyboard's focus on it) shows the first lines in a
// popover after a short pause; every result's Abstract button opens the
// whole abstract under it, which is how a phone reads it.
import { useEffect, useMemo, useRef, useState } from 'react'
import { useMedia } from '../../lib/media'
import { navigate } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { NavToggle } from '../../ui/layout'
import { Badge, Button, Empty, ErrorText, Loading, toast, useAction } from '../../ui/ui'
import { placePath } from './ReferencesScreen'
import { collectionTree, rapi, type Collection, type Library, type Paper, type PubMedQuery } from './rapi'

// How long a pointer rests on a title before its abstract shows.
const HOVER_MS = 350

const TYPES = ['Systematic Review', 'Meta-Analysis', 'Randomized Controlled Trial', 'Clinical Trial', 'Review', 'Guideline', 'Case Reports']
const PAGE = 20

export function PubMedView({ libs, onAdded }: { libs: Library[]; onAdded: () => void }) {
  const writable = libs.filter((l) => l.can !== 'read')
  const [lib, setLib] = useState(0)
  useEffect(() => { if (!lib && writable.length) setLib(writable[0].id) }, [lib, writable])
  const [terms, setTerms] = useState('')
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')
  const [types, setTypes] = useState<string[]>([])
  const [free, setFree] = useState(false)
  const [sort, setSort] = useState<'relevance' | 'date'>('relevance')
  const [asked, setAsked] = useState<PubMedQuery | null>(null)
  const [papers, setPapers] = useState<Paper[] | null>(null)
  const [total, setTotal] = useState(0)
  const [suggestion, setSuggestion] = useState('')
  const [picked, setPicked] = useState<Set<string>>(new Set())
  const [error, setError] = useState<unknown>(null)
  const [loading, setLoading] = useState(false)
  // Abstracts by PMID ("" when a paper has none), the results opened, the
  // popover's paper, and the chosen library's collections.
  const [abstracts, setAbstracts] = useState<Record<string, string>>({})
  const [opened, setOpened] = useState<Set<string>>(new Set())
  const [peek, setPeek] = useState<{ pmid: string; top: number; left: number } | null>(null)
  const hoverTimer = useRef<ReturnType<typeof setTimeout>>(undefined)
  const fine = useMedia('(hover: hover) and (pointer: fine)')
  const [cols, setCols] = useState<Collection[]>([])
  const [coll, setColl] = useState(0)
  useEffect(() => {
    setColl(0)
    if (!lib) return
    let live = true
    rapi.view(lib).then((v) => { if (live) setCols(v.collections) }, () => { if (live) setCols([]) })
    return () => { live = false }
  }, [lib])
  const tree = useMemo(() => collectionTree(cols), [cols])
  useEffect(() => () => clearTimeout(hoverTimer.current), [])

  // A page's abstracts, after the page shows.
  const readAbstracts = (pmids: string[]) => {
    const want = pmids.filter((p) => !(p in abstracts)).slice(0, 100)
    if (!want.length) return
    rapi.abstracts(want).then((got) => {
      setAbstracts((a) => ({ ...a, ...Object.fromEntries(want.map((p) => [p, got[p] ?? ''])) }))
    }, () => { /* the results stand without them */ })
  }

  const run = async (q: PubMedQuery, more = false) => {
    setLoading(true)
    setError(null)
    try {
      const r = await rapi.pubmed(q)
      setTotal(r.total)
      if (!more) setSuggestion(r.suggestion ?? '')
      setPapers(more ? [...(papers ?? []), ...r.papers] : r.papers)
      setAsked(q)
      if (!more) { setPicked(new Set()); setOpened(new Set()) }
      readAbstracts(r.papers.map((p) => p.pmid))
    } catch (e) {
      setError(e)
    } finally {
      setLoading(false)
    }
  }
  const search = () => {
    if (!terms.trim()) return
    void run({ q: terms.trim(), from: Number(from) || undefined, to: Number(to) || undefined, types, free, sort, limit: PAGE })
  }
  const add = useAction(async (pmids: string[]) => {
    const got = await rapi.addPubMed(lib, pmids, coll || undefined)
    const added = got.filter((g) => !g.exists).length
    const there = got.length - added
    setPapers((ps) => ps?.map((p) => {
      const g = got.find((x) => x.pmid === p.pmid)
      return g && !p.records.includes(g.id) ? { ...p, records: [...p.records, g.id] } : p
    }) ?? null)
    setPicked(new Set())
    const name = cols.find((c) => c.id === coll)?.name ?? libs.find((l) => l.id === lib)?.name ?? 'the library'
    toast(`${added === 1 ? '1 reference' : added + ' references'} added to ${name}${there ? `, ${there} already there` : ''}`,
      got.length === 1 ? { label: 'Open', run: () => navigate(placePath({ lib, record: got[0].id })) } : undefined)
    onAdded()
  })
  // The abstract under a result, opened and closed.
  const flipOpen = (pmid: string) => {
    const next = new Set(opened)
    if (next.has(pmid)) next.delete(pmid)
    else next.add(pmid)
    setOpened(next)
    setPeek(null)
  }
  // The popover under a title, after the pointer rests there.
  const showPeek = (pmid: string, el: HTMLElement, wait = HOVER_MS) => {
    clearTimeout(hoverTimer.current)
    hoverTimer.current = setTimeout(() => {
      const r = el.getBoundingClientRect()
      setPeek({ pmid, top: r.bottom + 6, left: Math.max(8, Math.min(r.left, innerWidth - 528)) })
    }, wait)
  }
  const hidePeek = () => { clearTimeout(hoverTimer.current); setPeek(null) }
  const flip = (pmid: string) => {
    const next = new Set(picked)
    if (next.has(pmid)) next.delete(pmid)
    else next.add(pmid)
    setPicked(next)
  }

  return (
    <div className="ref-page ref-pubmed">
      <div className="ref-head">
        <NavToggle />
        <h1 className="ref-title">PubMed</h1>
      </div>
      <form className="ref-pm-form" onSubmit={(e) => { e.preventDefault(); search() }} role="search" aria-label="PubMed">
        <div className="ref-pm-row">
          <label className="ref-search ref-pm-terms">
            <Icon name="search" size={18} />
            <input type="search" value={terms} onChange={(e) => setTerms(e.target.value)} placeholder="Search PubMed" aria-label="Search PubMed" autoFocus />
          </label>
          <Button kind="primary" type="submit" busy={loading} disabled={!terms.trim()}>Search</Button>
        </div>
        <div className="ref-pm-filters">
          <label className="ref-pm-year"><span>From</span><input inputMode="numeric" value={from} onChange={(e) => setFrom(e.target.value.replace(/\D/g, '').slice(0, 4))} aria-label="From year" placeholder="Year" /></label>
          <label className="ref-pm-year"><span>To</span><input inputMode="numeric" value={to} onChange={(e) => setTo(e.target.value.replace(/\D/g, '').slice(0, 4))} aria-label="To year" placeholder="Year" /></label>
          <select value={sort} onChange={(e) => setSort(e.target.value as 'relevance' | 'date')} aria-label="Sort">
            <option value="relevance">Best match</option>
            <option value="date">Most recent</option>
          </select>
          <label className="ref-pm-check"><input type="checkbox" checked={free} onChange={(e) => setFree(e.target.checked)} />Free full text</label>
        </div>
        <div className="ref-pm-types" role="group" aria-label="Publication types">
          {TYPES.map((t) => (
            <button key={t} type="button" className={`ref-tag${types.includes(t) ? ' on' : ''}`} aria-pressed={types.includes(t)}
              onClick={() => setTypes(types.includes(t) ? types.filter((x) => x !== t) : [...types, t])}>{t}</button>
          ))}
        </div>
      </form>
      <ErrorText error={error ?? add.error} />
      {suggestion && asked && !loading && (
        <p className="ref-pm-spell">Did you mean <button type="button" className="ref-link" onClick={() => {
          setTerms(suggestion)
          void run({ ...asked, q: suggestion, offset: 0 })
        }}>{suggestion}</button>?</p>
      )}
      {papers !== null && (
        <div className="ref-pm-bar">
          <span className="muted">{total === 1 ? '1 result' : `${total.toLocaleString()} results`}</span>
          <span className="grow" />
          {writable.length > 1 && (
            <select value={lib} onChange={(e) => setLib(Number(e.target.value))} aria-label="Add to library">
              {writable.map((l) => <option key={l.id} value={l.id}>{l.name}</option>)}
            </select>
          )}
          {tree.length > 0 && (
            <select value={coll} onChange={(e) => setColl(Number(e.target.value))} aria-label="Add to collection">
              <option value={0}>No collection</option>
              {tree.map(({ c, depth }) => <option key={c.id} value={c.id}>{'\u00a0\u00a0'.repeat(depth) + c.name}</option>)}
            </select>
          )}
          {picked.size > 0 && <Button kind="primary" icon="plus" busy={add.busy} disabled={!lib} onClick={() => void add.run([...picked])}>Add {picked.size}</Button>}
        </div>
      )}
      {papers === null ? (loading ? <Loading /> : null) : papers.length === 0 ? <Empty icon="search" text="Nothing found" /> : (
        <ul className="ref-pm-list">
          {papers.map((p) => (
            <li key={p.pmid} className={`ref-pm-item${picked.has(p.pmid) ? ' picked' : ''}`}>
              <label className="ref-check"><input type="checkbox" checked={picked.has(p.pmid)} onChange={() => flip(p.pmid)} aria-label={`Select ${p.title}`} /></label>
              <div className="ref-pm-text">
                <a className="ref-pm-title" href={`https://pubmed.ncbi.nlm.nih.gov/${p.pmid}/`} target="_blank" rel="noopener noreferrer"
                  aria-describedby={peek?.pmid === p.pmid ? 'ref-pm-peek' : undefined}
                  onMouseEnter={(e) => fine && showPeek(p.pmid, e.currentTarget)} onMouseLeave={hidePeek}
                  onFocus={(e) => fine && showPeek(p.pmid, e.currentTarget, 0)} onBlur={hidePeek}>{p.title}</a>
                <span className="ref-row-sub">{(p.authors ?? []).slice(0, 6).join(', ')}{(p.authors?.length ?? 0) > 6 ? ', et al.' : ''}</span>
                <span className="ref-row-sub">{[p.journal, p.pubDate, 'PMID ' + p.pmid].filter(Boolean).join(' · ')}</span>
                {(p.pubTypes ?? []).filter((t) => TYPES.includes(t)).length > 0 && (
                  <span className="ref-pm-badges">{(p.pubTypes ?? []).filter((t) => TYPES.includes(t)).map((t) => <Badge key={t}>{t}</Badge>)}</span>
                )}
                {abstracts[p.pmid] !== '' && (
                  <button type="button" className="ref-pm-more" aria-expanded={opened.has(p.pmid)} onClick={() => flipOpen(p.pmid)}>
                    <Icon name={opened.has(p.pmid) ? 'chevronUp' : 'chevronDown'} size={16} />Abstract
                  </button>
                )}
                {opened.has(p.pmid) && (
                  <p className="ref-pm-abstract">{abstracts[p.pmid] ?? 'Loading…'}</p>
                )}
              </div>
              {p.records.length > 0
                ? <Badge tone="ok">In library</Badge>
                : <Button icon="plus" disabled={!lib || add.busy} onClick={() => void add.run([p.pmid])}>Add</Button>}
            </li>
          ))}
        </ul>
      )}
      {peek && abstracts[peek.pmid] && !opened.has(peek.pmid) && (
        <div id="ref-pm-peek" role="tooltip" className="ref-pm-peek" data-surface="popover" style={{ top: peek.top, left: peek.left }}>
          <span className="ref-pm-peek-text">{abstracts[peek.pmid]}</span>
        </div>
      )}
      {papers && asked && papers.length < total && papers.length < 10000 && (
        <div className="ref-more"><Button busy={loading} onClick={() => void run({ ...asked, offset: papers.length }, true)}>More results</Button></div>
      )}
    </div>
  )
}
