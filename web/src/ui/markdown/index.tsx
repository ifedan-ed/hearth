// Hearth's one Markdown renderer: space pages, the wiki, the Copilot's
// answers, and Markdown files in Files and on public links.
//
// GitHub-flavoured Markdown (headings, lists, task lists, tables, code,
// quotes, links, pictures, strikethrough, autolinks, footnotes) and a safe
// part of raw HTML. Text becomes React elements directly, never an HTML
// string, so the strict Content-Security-Policy and Trusted Types hold and
// nothing in a file can run: lex.ts reads, html.ts filters raw HTML,
// render.tsx draws through an allow-list (the rules are written there and
// in docs/decisions.md, "Markdown files").
//
// Two ways in:
// - Markdown: short texts, read and drawn at once.
// - MarkdownDocument: files up to megabytes, read in slices between
//   frames and drawn as they arrive, so the page never freezes.
import { memo, startTransition, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { Token } from 'marked'
import { lexAll, lexSlice, prepare, type DocState } from './lex'
import { blocks, footnotes, type Ctx, type Options } from './render'
import './markdown.css'

export { safeHref } from './render'
// For a caller with a reader of its own (Talk's messages, screens/talk/md,
// and comments, ui/comments): the drawing and the reader's bounds.
export { blocks } from './render'
export { childLists, clampDepth } from './lex'
export type { DocState } from './lex'
export type { CiteResolver, CodeResolver, LinkResolver, MathResolver, Options as MarkdownOptions, PathResolver, WikiResolver } from './render'

type Props = Options & { text: string; className?: string }

export function Markdown({ text, className, ...o }: Props) {
  const math = !!o.math
  const { doc, tokens } = useMemo(() => lexAll(text, math), [text, math])
  const ctx: Ctx = { o, doc, depth: 0 }
  return (
    <div className={`md${className ? ' ' + className : ''}`}>
      {blocks(tokens, ctx, 'b')}
      {footnotes(ctx, 'f')}
    </div>
  )
}

// BUDGET is how long one step of reading may take before the page gets
// a turn (milliseconds): under one frame, so scrolling and typing stay
// smooth while a long file is read.
const BUDGET = 12

type Progress = { doc: DocState; slices: Token[][]; done: boolean }
type Job = { doc: DocState; pieces: string[]; next: number }

// MarkdownDocument draws a whole file: the first slice at once, the rest
// as they are read. A changed text (the editor's preview) keeps the old
// drawing until the new one's first part is ready. Resolvers should be
// stable (useMemo) so drawn slices are not drawn again.
//
// One step at a time: a step reads slices for up to BUDGET, and the next
// step starts only once React has put the last one on the page. Reading
// ahead of the drawing made React restart its drawing at every step and
// put the whole file on the page at the end in one long task.
export function MarkdownDocument({ text, className, ...o }: Props) {
  const [p, setP] = useState<Progress | null>(null)
  const job = useRef<Job | null>(null)
  // step reads the next slices of the current job and hands them to React.
  const step = useCallback((first: boolean) => {
    const j = job.current
    if (!j) return
    const t0 = performance.now()
    const batch: Token[][] = []
    do batch.push(lexSlice(j.doc, j.pieces[j.next++]))
    while (j.next < j.pieces.length && performance.now() - t0 < BUDGET)
    const done = j.next >= j.pieces.length
    // A transition: React draws the new slices in short turns too.
    startTransition(() => setP((s) => (first || !s || s.doc !== j.doc ? { doc: j.doc, slices: batch, done } : { doc: j.doc, slices: [...s.slices, ...batch], done })))
  }, [])
  useEffect(() => {
    const { doc, slices } = prepare(text)
    job.current = { doc, pieces: slices, next: 0 }
    step(true)
    return () => { job.current = null }
  }, [text, step])
  // The last step is on the page: read on, after letting the page answer.
  useEffect(() => {
    if (!p || p.done || job.current?.doc !== p.doc) return
    const t = window.setTimeout(() => step(false), 0)
    return () => clearTimeout(t)
  }, [p, step])
  if (!p) return <div className={`md md-doc${className ? ' ' + className : ''}`} data-state="reading" />
  const ctx: Ctx = { o, doc: p.doc, depth: 0 }
  return (
    <div className={`md md-doc${className ? ' ' + className : ''}`} data-state={p.done ? 'done' : 'reading'}>
      {p.slices.map((tokens, i) => <Slice key={i} tokens={tokens} ctx={ctx} n={i} />)}
      {p.done && footnotes(ctx, 'f')}
    </div>
  )
}

// Slice is one slice's drawing, kept while later slices arrive. Off
// screen, the browser skips its layout and painting (content-visibility
// in markdown.css), which keeps a long file cheap to scroll.
const Slice = memo(
  function Slice({ tokens, ctx, n }: { tokens: Token[]; ctx: Ctx; n: number }) {
    return <div className="md-slice">{blocks(tokens, ctx, 's' + n)}</div>
  },
  (a, b) => a.tokens === b.tokens && a.ctx.doc === b.ctx.doc && a.ctx.o.image === b.ctx.o.image && a.ctx.o.link === b.ctx.o.link,
)

// wikiResolver makes a resolver from a space's wiki pages: an existing
// title opens its page, a missing one offers to make it.
export function wikiResolver(slug: string, pages: { id: number; title: string; kind: string }[]): (title: string) => { href: string; missing: boolean } {
  const byTitle = new Map(pages.filter((p) => p.kind === 'wiki').map((p) => [p.title.toLowerCase(), p.id]))
  return (title) => {
    const id = byTitle.get(title.toLowerCase())
    return id !== undefined
      ? { href: `/spaces/${slug}/wiki/${id}`, missing: false }
      : { href: `/spaces/${slug}/wiki?new=${encodeURIComponent(title)}`, missing: true }
  }
}
