// Merging a duplicate group: the record to keep (the fullest is offered
// first), then each field the records disagree on with every value they
// hold and the best one picked by the server (the longer author list,
// full given names, the fuller date, the longer abstract and journal
// title). Fields only the others have are taken as they are and named in
// one line. Merge keeps the picks; the others go to the trash whole, and
// citations of them in documents find the kept record.
import { useEffect, useState } from 'react'
import { Button, Dialog, ErrorText, Loading, useAction } from '../../ui/ui'
import { rapi, typeName, type MergePlan } from './rapi'

/** The CSL variables' names as a person reads them. */
const labels: Record<string, string> = {
  type: 'Type', title: 'Title', 'title-short': 'Short title', author: 'Authors', editor: 'Editors', 'container-title': 'Journal or book',
  'container-title-short': 'Journal abbreviation', issued: 'Date', volume: 'Volume', issue: 'Issue', page: 'Pages', DOI: 'DOI', PMID: 'PMID',
  PMCID: 'PMCID', ISBN: 'ISBN', ISSN: 'ISSN', URL: 'URL', publisher: 'Publisher', 'publisher-place': 'Place', edition: 'Edition',
  abstract: 'Abstract', language: 'Language', note: 'Note', number: 'Number', genre: 'Genre', accessed: 'Accessed',
}
const label = (f: string) => labels[f] ?? f.replace(/[-_]/g, ' ').replace(/^./, (c) => c.toUpperCase())

export function MergeDialog({ lib, ids, onClose, onDone }: { lib: number; ids: number[]; onClose: () => void; onDone: (kept: number) => void }) {
  const [plan, setPlan] = useState<MergePlan | null>(null)
  // asked: the record a person chose to keep (0: the server's choice);
  // keep: the one kept now.
  const [asked, setAsked] = useState(0)
  const [keep, setKeep] = useState(0)
  const [picks, setPicks] = useState<Record<string, number>>({})
  const [error, setError] = useState<unknown>(null)
  const [tries, setTries] = useState(0)
  // The plan again for another record kept: its picks depend on it.
  useEffect(() => {
    let live = true
    rapi.mergePlan(lib, ids, asked || undefined).then((p) => {
      if (!live) return
      setError(null)
      setPlan(p)
      setKeep(p.keep)
      setPicks(Object.fromEntries(p.fields.map((f) => [f.field, f.pick])))
    }, (e) => { if (live) setError(e) })
    return () => { live = false }
  }, [lib, ids, asked, tries])
  const merge = useAction(async () => onDone((await rapi.merge(lib, ids, keep, picks)).id))

  const records = plan?.records ?? []
  const value = (f: string, v: string) => (f === 'type' ? typeName(v) : v)
  return (
    <Dialog open wide page="back" title="Merge references" onClose={onClose}
      action={<Button kind="primary" icon="merge" busy={merge.busy} disabled={!plan} onClick={() => void merge.run()}>Merge</Button>}>
      <ErrorText error={error ?? merge.error} />
      {!plan ? error ? <Button onClick={() => setTries(tries + 1)}>Try again</Button> : <Loading /> : (
        <div className="ref-merge stack">
          <fieldset className="ref-merge-field">
            <legend>Keep</legend>
            {records.map((r) => (
              <label key={r.id} className="ref-merge-option">
                <input type="radio" name="keep" checked={keep === r.id} onChange={() => { setKeep(r.id); setAsked(r.id) }} />
                <span>
                  <span className="ref-merge-value">{r.csl.title || '(no title)'}</span>
                  <span className="muted ref-merge-from">added {new Date(r.created).toLocaleDateString()}{r.collections.length ? ` · in ${r.collections.length === 1 ? '1 collection' : `${r.collections.length} collections`}` : ''}{r.notes.length ? ` · ${r.notes.length === 1 ? '1 note' : `${r.notes.length} notes`}` : ''}</span>
                </span>
              </label>
            ))}
          </fieldset>
          {plan.fields.map((f) => (
            <fieldset key={f.field} className="ref-merge-field">
              <legend>{label(f.field)}</legend>
              {f.options.map((o) => (
                <label key={o.from} className="ref-merge-option">
                  <input type="radio" name={`f-${f.field}`} checked={picks[f.field] === o.from} onChange={() => setPicks({ ...picks, [f.field]: o.from })} />
                  <span className="ref-merge-value">{value(f.field, o.value)}</span>
                </label>
              ))}
            </fieldset>
          ))}
          {plan.filled.length > 0 && <p className="muted">Also from the others: {plan.filled.map(label).join(', ')}</p>}
          {!plan.fields.length && <p className="muted">The references agree on every field.</p>}
          <div className="actions">
            <Button kind="ghost" onClick={onClose}>Cancel</Button>
            <Button kind="primary" icon="merge" busy={merge.busy} onClick={() => void merge.run()}>Merge</Button>
          </div>
        </div>
      )}
    </Dialog>
  )
}
