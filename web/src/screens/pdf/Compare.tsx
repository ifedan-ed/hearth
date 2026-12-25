// A comparison: the older and the newer document side by side, page by
// page where they differ. Changed words are marked with a light tint and a
// thin outline that never hide the text (red: gone or replaced, green:
// new), regions that look different with a dashed outline; the changes
// are listed by page, each page's list folding away. Two documents that
// share little are said to be mostly different, in one line, rather than
// drawn as one change over every word (compare.ts).
import { useEffect, useMemo, useRef, useState } from 'react'
import { when } from '../../lib/format'
import { Button, Dialog, ErrorText, Loading } from '../../ui/ui'
import type { Comparison } from './api'
import { boxesOn, byPage, clip, common, lookRegions, MOSTLY_DIFFERENT, type Result } from './compare'
import { openPdf, type Doc } from './viewer'

export default function CompareView({ result, oldUrl, newUrl, onClose }: { result: Comparison; oldUrl: string; newUrl: string; onClose: () => void }) {
  const r = result.result as unknown as Result
  const [docs, setDocs] = useState<[Doc, Doc] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [at, setAt] = useState(0)
  const share = common(r)
  const different = !r.identical && share !== null && share < MOSTLY_DIFFERENT
  const [anyway, setAnyway] = useState(false)
  const showing = !r.identical && (!different || anyway)
  useEffect(() => {
    if (!showing) return
    let gone = false
    const a = openPdf(oldUrl)
    const b = openPdf(newUrl)
    Promise.all([a.promise, b.promise]).then((d) => { if (!gone) setDocs(d as [Doc, Doc]) }, (e) => { if (!gone) setError(e) })
    return () => { gone = true; void a.destroy(); void b.destroy() }
  }, [oldUrl, newUrl, showing])
  const groups = useMemo(() => byPage(r.changes), [r.changes])
  const pages = useMemo(() => [...new Set([...groups.map((g) => g.page), ...(r.visual ?? []).map((v) => v.page)])].sort((x, y) => x - y), [groups, r.visual])
  const page = pages[at] ?? 1
  const here = useMemo(() => groups.find((g) => g.page === page)?.items.map((x) => x.c) ?? [], [groups, page])
  // The older page shown beside: where the first change here was in the
  // older document, moved on as far as this page is past that change's start.
  // (Kept within the older side's own pages: its pages and the newer
  // side's need not match one for one.)
  const oldPage = here[0]
    ? Math.min((here[0].old.page || page) + Math.max(0, page - (here[0].new.page || page)), here[0].old.last_page ?? here[0].old.page ?? page) || page
    : page
  const oldMarks = useMemo(() => here.flatMap((c) => boxesOn(c.old, oldPage)), [here, oldPage])
  const newMarks = useMemo(() => here.flatMap((c) => boxesOn(c.new, page)), [here, page])
  const title = `${result.oldTime ? 'Version of ' + when(result.oldTime) : result.old} → ${result.new}`
  return (
    <Dialog open wide={showing ? 'full' : true} title={title} onClose={onClose}>
      {r.identical ? <p>The two read the same.</p> : !showing ? (
        <div className="pdf-cmp-summary">
          <p role="status">Mostly different documents · {Math.round((share ?? 0) * 100)}% of words in common</p>
          <Button onClick={() => setAnyway(true)}>Show changes</Button>
        </div>
      ) : (
        <>
          <p className="muted" role="status">
            {r.replaced} replaced, {r.inserted} added, {r.deleted} removed{pages.length ? ` · ${pages.length} page${pages.length === 1 ? '' : 's'}` : ''}
            {share !== null && ` · ${Math.round(share * 100)}% the same`}
          </p>
          <div className="pdf-row pdf-cmp-nav">
            <Button icon="chevronUp" disabled={at === 0} onClick={() => setAt(at - 1)}>Previous page</Button>
            <span>Page {page}</span>
            <Button icon="chevronDown" disabled={at >= pages.length - 1} onClick={() => setAt(at + 1)}>Next page</Button>
          </div>
          {!docs ? (error ? <ErrorText error={error} /> : <Loading />) : (
            <div className="pdf-compare">
              <figure><figcaption>Before</figcaption><PageView doc={docs[0]} page={oldPage} marks={oldMarks} r={r} tone="old" looks={false} /></figure>
              <figure><figcaption>After</figcaption><PageView doc={docs[1]} page={page} marks={newMarks} r={r} tone="new" looks /></figure>
            </div>
          )}
          <div className="pdf-changes" aria-label="Changes">
            {groups.map((g) => (
              <details key={g.page} open={g.page === page}>
                <summary>Page {g.page} <span className="muted">· {g.items.length} {g.items.length === 1 ? 'change' : 'changes'}</span></summary>
                <ol>
                  {g.items.map(({ c, i }) => (
                    <li key={i}><button type="button" aria-current={g.page === page ? 'page' : undefined} onClick={() => setAt(pages.indexOf(g.page))}>
                      <span className={`chg ${c.kind}`}>{c.kind === 'replaced' ? 'Changed' : c.kind === 'inserted' ? 'Added' : 'Removed'}</span>
                      {c.old.text && <del>{clip(c.old.text)}</del>} {c.new.text && <ins>{clip(c.new.text)}</ins>}
                    </button></li>
                  ))}
                </ol>
              </details>
            ))}
          </div>
        </>
      )}
    </Dialog>
  )
}

// PageView draws a page to fit its column with its marks over it, in PDF
// user space (points, origin bottom-left) as the comparison gives them.
// The marks are one drawing: the tints in a group drawn at one opacity, so
// overlapping boxes never add up to a solid block over the text, and the
// outlines a hairline; only the boxes on this page (a change across a
// page break has boxes on each of its pages).
// looks: draw the regions that look different (the comparison gives them
// by the newer document's pages, so on the After side only).
function PageView({ doc, page, marks, r, tone, looks }: { doc: Doc; page: number; marks: number[][]; r: Result; tone: 'old' | 'new'; looks: boolean }) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const [shown, setShown] = useState<{ w: number; h: number; marks: number[][]; look: number[][] } | null>(null)
  useEffect(() => {
    let gone = false
    let task: ReturnType<Awaited<ReturnType<Doc['getPage']>>['render']> | undefined
    const draw = async () => {
      if (page < 1 || page > doc.numPages || !canvas.current) return
      const p = await doc.getPage(page)
      if (gone || !canvas.current) return
      const base = p.getViewport({ scale: 1 })
      const width = canvas.current.parentElement?.clientWidth || 400
      const vp = p.getViewport({ scale: width / base.width })
      const dpr = devicePixelRatio || 1
      const c = canvas.current
      c.width = vp.width * dpr
      c.height = vp.height * dpr
      c.style.width = `${vp.width}px`
      task = p.render({ canvas: c, viewport: p.getViewport({ scale: vp.scale * dpr }) })
      await task.promise
      if (gone) return
      // A box on screen, grown by pad pixels so its outline stands just
      // outside the letters it marks rather than across them.
      const to = (pad: number) => (rect: number[]) => {
        const [a, b, cc, d, e, f] = vp.transform
        const at = (x: number, y: number) => [a * x + cc * y + e, b * x + d * y + f]
        const [x0, y0] = at(rect[0], rect[1])
        const [x1, y1] = at(rect[2], rect[3])
        return [Math.min(x0, x1) - pad, Math.min(y0, y1) - pad, Math.abs(x1 - x0) + 2 * pad, Math.abs(y1 - y0) + 2 * pad]
      }
      setShown({ w: vp.width, h: vp.height, marks: marks.map(to(1)), look: looks ? lookRegions(r, page, [base.width, base.height]).map(to(0)) : [] })
    }
    draw().catch(() => {})
    // A page still being drawn holds the canvas: the next one could not be
    // drawn on it, and the pages shown would not be those named.
    return () => { gone = true; task?.cancel() }
  }, [doc, page, marks, r, looks])
  return (
    <div className="pdf-cmp-page">
      <canvas ref={canvas} aria-label={`Page ${page}`} />
      {shown && (
        <svg className={`pdf-cmp-marks ${tone}`} width={shown.w} height={shown.h} viewBox={`0 0 ${shown.w} ${shown.h}`} aria-hidden="true" data-marks={shown.marks.length}>
          <g className="tint">{shown.marks.map((m, i) => <rect key={i} x={m[0]} y={m[1]} width={m[2]} height={m[3]} />)}</g>
          <g className="line">{shown.marks.map((m, i) => <rect key={i} x={m[0]} y={m[1]} width={m[2]} height={m[3]} />)}</g>
          {/* Regions that look different: a bar in the left margin beside
              them (as a change bar), never an outline across the text. */}
          <g className="look">{shown.look.map((m, i) => <line key={i} x1={3} x2={3} y1={m[1]} y2={m[1] + m[3]} />)}</g>
        </svg>
      )}
    </div>
  )
}
