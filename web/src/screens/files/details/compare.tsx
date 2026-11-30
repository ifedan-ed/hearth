// A version compared with the current file: the changed lines with three
// unchanged ones around each change, the rest counted. Both texts are
// read through the Files API as any download is; the comparison runs in
// the browser (diff.ts), so nothing new is asked of the server.
import { useEffect, useState } from 'react'
import { when } from '../../../lib/format'
import { ErrorText, Loading } from '../../../ui/ui'
import { urls, type Item } from '../fapi'
import { diffLines, hunks, splitLines, type Hunk } from './diff'
import { type Schemas } from '../../../api/client'

type Version = Schemas['VersionsOutputBody']['versions'][number]

async function text(href: string): Promise<string> {
  const r = await fetch(href, { credentials: 'same-origin' })
  if (!r.ok) throw new Error(`Could not read the file (${r.status})`)
  return r.text()
}

export function Compare({ item, version }: { item: Item; version: Version }) {
  const [result, setResult] = useState<{ hunks: Hunk[] | null; added: number; removed: number } | null>(null)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    let live = true
    Promise.all([text(urls.version(item.path, version.id)), text(urls.content(item.path))]).then(([before, now]) => {
      if (!live) return
      const d = diffLines(splitLines(before), splitLines(now))
      setResult(d ? { hunks: hunks(d), added: d.filter((l) => l.kind === 'added').length, removed: d.filter((l) => l.kind === 'removed').length } : { hunks: null, added: 0, removed: 0 })
    }, (e) => live && setError(e))
    return () => { live = false }
  }, [item.path, item.etag, version.id])
  if (error) return <ErrorText error={error} />
  if (!result) return <Loading />
  if (!result.hunks) return <p className="muted">Too many changes to compare</p>
  return (
    <div className="dp-compare">
      <p className="dp-compare-head">
        <span>{when(version.mtime)}</span>
        <span className="dp-compare-arrow" aria-hidden>→</span>
        <span>Current</span>
        <span className="dp-compare-counts"><span className="added">+{result.added}</span> <span className="removed">−{result.removed}</span></span>
      </p>
      {result.added + result.removed === 0 ? <p className="muted">No changes</p> : (
        <div className="dp-diff" role="table" aria-label="Changed lines">
          {result.hunks.map((h, i) => (
            <div key={i} role="rowgroup">
              {h.skipped > 0 && <div className="dp-diff-skip" role="row"><span role="cell">{h.skipped} unchanged {h.skipped === 1 ? 'line' : 'lines'}</span></div>}
              {h.lines.map((l, j) => (
                <div key={j} className={`dp-diff-line ${l.kind}`} role="row">
                  <span className="n" role="cell">{l.a ?? ''}</span>
                  <span className="n" role="cell">{l.b ?? ''}</span>
                  <span className="sign" role="cell" aria-label={l.kind === 'same' ? undefined : l.kind}>{l.kind === 'added' ? '+' : l.kind === 'removed' ? '−' : ''}</span>
                  <code role="cell">{l.text}</code>
                </div>
              ))}
            </div>
          ))}
        </div>
      )}
    </div>
  )
}
