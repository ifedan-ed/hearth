// Searching PubMed from References: PubMed's own search (its query
// language works: [au], [ti], [mh] ...), with its filters for years,
// publication types and free full text. Results already in one of the
// person's libraries are marked; one or many are added to a library with
// their full PubMed records (abstract, MeSH).
import { useEffect, useState } from 'react'
import { navigate } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { NavToggle } from '../../ui/layout'
import { Badge, Button, Empty, ErrorText, Loading, toast, useAction } from '../../ui/ui'
import { placePath } from './ReferencesScreen'
import { rapi, type Library, type Paper, type PubMedQuery } from './rapi'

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
  const [picked, setPicked] = useState<Set<string>>(new Set())
  const [error, setError] = useState<unknown>(null)
  const [loading, setLoading] = useState(false)

  const run = async (q: PubMedQuery, more = false) => {
    setLoading(true)
    setError(null)
    try {
      const r = await rapi.pubmed(q)
      setTotal(r.total)
      setPapers(more ? [...(papers ?? []), ...r.papers] : r.papers)
      setAsked(q)
      if (!more) setPicked(new Set())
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
    const got = await rapi.addPubMed(lib, pmids)
    const added = got.filter((g) => !g.exists).length
    const there = got.length - added
    setPapers((ps) => ps?.map((p) => {
      const g = got.find((x) => x.pmid === p.pmid)
      return g && !p.records.includes(g.id) ? { ...p, records: [...p.records, g.id] } : p
    }) ?? null)
    setPicked(new Set())
    const name = libs.find((l) => l.id === lib)?.name ?? 'the library'
    toast(`${added === 1 ? '1 reference' : added + ' references'} added to ${name}${there ? `, ${there} already there` : ''}`,
      got.length === 1 ? { label: 'Open', run: () => navigate(placePath({ lib, record: got[0].id })) } : undefined)
    onAdded()
  })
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
      {papers !== null && (
        <div className="ref-pm-bar">
          <span className="muted">{total === 1 ? '1 result' : `${total.toLocaleString()} results`}</span>
          <span className="grow" />
          {writable.length > 1 && (
            <select value={lib} onChange={(e) => setLib(Number(e.target.value))} aria-label="Add to library">
              {writable.map((l) => <option key={l.id} value={l.id}>{l.name}</option>)}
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
                <a className="ref-pm-title" href={`https://pubmed.ncbi.nlm.nih.gov/${p.pmid}/`} target="_blank" rel="noopener noreferrer">{p.title}</a>
                <span className="ref-row-sub">{(p.authors ?? []).slice(0, 6).join(', ')}{(p.authors?.length ?? 0) > 6 ? ', et al.' : ''}</span>
                <span className="ref-row-sub">{[p.journal, p.pubDate, 'PMID ' + p.pmid].filter(Boolean).join(' · ')}</span>
                {(p.pubTypes ?? []).filter((t) => TYPES.includes(t)).length > 0 && (
                  <span className="ref-pm-badges">{(p.pubTypes ?? []).filter((t) => TYPES.includes(t)).map((t) => <Badge key={t}>{t}</Badge>)}</span>
                )}
              </div>
              {p.records.length > 0
                ? <Badge tone="ok">In library</Badge>
                : <Button icon="plus" disabled={!lib || add.busy} onClick={() => void add.run([p.pmid])}>Add</Button>}
            </li>
          ))}
        </ul>
      )}
      {papers && asked && papers.length < total && papers.length < 10000 && (
        <div className="ref-more"><Button busy={loading} onClick={() => void run({ ...asked, offset: papers.length }, true)}>More results</Button></div>
      )}
    </div>
  )
}
