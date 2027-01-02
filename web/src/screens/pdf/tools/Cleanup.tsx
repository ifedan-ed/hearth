// Taking things out of the PDF itself: its comments, or any of what it
// carries out of sight (Sanitize: metadata, attachments, hidden text,
// scripts...), and Repair, which writes a damaged file anew from what
// can be read of it.
import { useCallback, useEffect, useRef, useState } from 'react'
import { Button } from '../../../ui/ui'
import { Waiting } from '../../../ui/waiting'
import { pdfApi, type Agreed, type PDFDoc, type PDFOp } from '../api'
import { JobStatus, type Job } from './kit'

type Hidden = { category: string; label: string; count: number }

export function SanitizeForm({ job, id, etag, edit }: { job: Job; id: number; etag: string; edit: (ops: PDFOp[], signal?: AbortSignal) => Promise<boolean> }) {
  const [hidden, setHidden] = useState<Hidden[] | null>(null)
  const [picked, setPicked] = useState<string[]>([])
  const [error, setError] = useState<unknown>(null)
  const asked = useRef(0)
  const read = useCallback(async () => {
    const n = ++asked.current
    try {
      const p = await pdfApi.properties(id)
      if (n !== asked.current) return
      const there = p.hidden.filter((h) => h.count > 0)
      setHidden(there)
      setPicked(there.map((h) => h.category))
      setError(null)
    } catch (e) {
      // Never "nothing hidden", nor what an earlier version had.
      if (n !== asked.current) return
      setHidden(null)
      setError(e)
    }
  }, [id])
  useEffect(() => {
    void read()
    return () => { asked.current++ }
  }, [read, etag])
  if (hidden === null) return <Waiting error={error} retry={read} />
  if (hidden.length === 0) return <p className="muted">Nothing hidden in this PDF</p>
  const toggle = (c: string) => setPicked(picked.includes(c) ? picked.filter((x) => x !== c) : [...picked, c])
  return (
    <form className="stack" onSubmit={(e) => {
      e.preventDefault()
      void job.run('sanitize', async (signal) => ((await edit([{ op: 'remove', categories: picked as PDFOp['categories'] }], signal)) ? 'Removed, saved as a new version' : ''))
    }}>
      <fieldset className="choice block" aria-label="Remove">
        {hidden.map((h) => (
          <label key={h.category}><input type="checkbox" checked={picked.includes(h.category)} onChange={() => toggle(h.category)} /> {h.label} ({h.count})</label>
        ))}
      </fieldset>
      <div className="actions start"><Button kind="primary" type="submit" icon="trash" disabled={!picked.length} busy={job.running === 'sanitize'}>Remove</Button></div>
      <JobStatus job={job} what="sanitize" />
    </form>
  )
}

export function RepairForm({ job, id, apply }: { job: Job; id: number; apply: (fn: (etag: string, agreed: Agreed) => Promise<PDFDoc>) => Promise<boolean> }) {
  return (
    <div className="stack">
      <div className="actions start">
        <Button kind="primary" icon="repair" busy={job.running === 'repair'} onClick={() => void job.run('repair', async (signal) => {
          let repairs: string[] = []
          const ok = await apply(async (etag, agreed) => {
            const r = await pdfApi.repair(id, etag, agreed, signal)
            repairs = r.repairs
            return r.doc
          })
          if (!ok) return ''
          return repairs.length ? `Repaired: ${repairs.slice(0, 3).join('; ')}${repairs.length > 3 ? ` and ${repairs.length - 3} more` : ''}` : 'Written anew; nothing was broken'
        })}>Repair the file</Button>
      </div>
      <JobStatus job={job} what="repair" />
    </div>
  )
}
