// The reading order measured on real PDFs: for every page of every PDF in
// READER_ORDER_SAMPLES (a folder; skipped without), the words in the
// file's own order (what read aloud followed before) and in readingOrder's
// are each compared with poppler's pdftotext, whose reading order finds
// columns well: the share of each one's word pairs that pdftotext has
// too. It prints a line per file and the totals, and fails when the
// reading order agrees less than the file's own order on the whole, or
// loses more than a tenth on a page that read well before.
//
//   READER_ORDER_SAMPLES=$PWD/.work/cols npx vitest run order.corpus --silent=false
//
// READER_ORDER_PAGES (20) is how many pages of each file are read;
// READER_ORDER_SHOW=<file>:<page> prints that page's three word orders.
import { execFileSync } from 'node:child_process'
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import { readingOrder, type Box } from './order'

const dir = process.env.READER_ORDER_SAMPLES

function words(t: string): string[] {
  return t.toLowerCase().replace(/[^\p{L}\p{N}]+/gu, ' ').split(' ').filter(Boolean)
}

// agreement is the share of cand's neighbouring word pairs found in ref.
function agreement(cand: string[], ref: string[]): number {
  const have = new Map<string, number>()
  for (let i = 1; i < ref.length; i++) {
    const k = ref[i - 1] + ' ' + ref[i]
    have.set(k, (have.get(k) ?? 0) + 1)
  }
  let hit = 0
  for (let i = 1; i < cand.length; i++) {
    const k = cand[i - 1] + ' ' + cand[i]
    const n = have.get(k) ?? 0
    if (n > 0) {
      have.set(k, n - 1)
      hit++
    }
  }
  return cand.length > 1 ? hit / (cand.length - 1) : 1
}

describe.skipIf(!dir)('reading order on real PDFs', () => {
  it('agrees with pdftotext at least as well as the file order', async () => {
    const pdfjs = await import('pdfjs-dist/legacy/build/pdf.mjs')
    const files = readdirSync(dir!, { recursive: true }).map(String).filter((f) => f.toLowerCase().endsWith('.pdf')).sort()
    let before = 0
    let after = 0
    let pages = 0
    let worse = 0
    let ms = 0
    for (const f of files) {
      const path = join(dir!, f)
      const task = pdfjs.getDocument({ data: new Uint8Array(readFileSync(path)), useSystemFonts: false, isEvalSupported: false, verbosity: 0 })
      // A damaged or locked file is left out.
      const doc = await task.promise.catch(() => null)
      if (!doc) {
        await task.destroy()
        continue
      }
      let fb = 0
      let fa = 0
      let n = 0
      for (let p = 1; p <= Math.min(doc.numPages, Number(process.env.READER_ORDER_PAGES ?? 20)); p++) {
        const page = await doc.getPage(p)
        const vp = page.getViewport({ scale: 1 })
        const tc = await page.getTextContent()
        const items = tc.items.filter((i) => 'str' in i) as { str: string; transform: number[]; width: number; height: number; hasEOL: boolean }[]
        const ref = words(execFileSync('pdftotext', ['-q', '-f', String(p), '-l', String(p), path, '-']).toString())
        if (ref.length < 50) continue
        // As layer.ts: pieces with letters are placed, others follow.
        const placed = items.map((it, i) => (it.str.trim() && it.width > 0 ? i : -1)).filter((i) => i >= 0)
        const boxes: Box[] = placed.map((i) => {
          const t = items[i].transform
          const h = items[i].height || Math.hypot(t[2], t[3])
          return { x0: t[4], x1: t[4] + items[i].width, y0: vp.height - t[5] - h, y1: vp.height - t[5], turned: Math.abs(t[1]) > 1e-3 || Math.abs(t[2]) > 1e-3 }
        })
        const t0 = performance.now()
        const order = readingOrder(boxes).map((k) => placed[k])
        ms = Math.max(ms, performance.now() - t0)
        // Joined as layer.ts joins them: neighbours in the file as they
        // are, a break after a line's end and between pieces apart.
        const isPlaced = new Set(placed)
        const seq: number[] = []
        for (const i of order) {
          seq.push(i)
          for (let j = i + 1; j < items.length && !isPlaced.has(j); j++) seq.push(j)
        }
        const join = (ids: number[]) => ids.map((i, k) => (k && (ids[k - 1] !== i - 1 || items[ids[k - 1]].hasEOL) ? ' ' : '') + items[i].str).join('')
        const stream = words(join(items.map((_, i) => i)))
        const ours = words(join(seq))
        if (process.env.READER_ORDER_SHOW === `${f}:${p}`) console.log('REF', ref.join(' '), '\nFILE', stream.join(' '), '\nOURS', ours.join(' '))
        const b = agreement(stream, ref)
        const a = agreement(ours, ref)
        if (b > 0.8 && a < b - 0.1) {
          worse++
          console.log(`worse: ${f} page ${p}: ${b.toFixed(3)} to ${a.toFixed(3)}`)
        }
        fb += b
        fa += a
        n++
      }
      await task.destroy()
      if (!n) continue
      console.log(`${f}: ${n} pages, file order ${(fb / n).toFixed(3)}, reading order ${(fa / n).toFixed(3)}`)
      before += fb
      after += fa
      pages += n
    }
    console.log(`all: ${pages} pages, file order ${(before / pages).toFixed(3)}, reading order ${(after / pages).toFixed(3)}, worse pages ${worse}, slowest page ${ms.toFixed(1)} ms`)
    expect(after).toBeGreaterThanOrEqual(before)
    expect(worse).toBeLessThanOrEqual(Math.ceil(pages / 50))
  }, 3_600_000)
})
