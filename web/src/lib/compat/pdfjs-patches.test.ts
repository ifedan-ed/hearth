// pdf.js's page-side patches for older browsers
// (scripts/pdfjs-page-patches.mjs): they still apply to the pdf.js in
// node_modules, and the link finder's expression rewritten without the v
// flag finds exactly what pdf.js's own does.
//
// @vitest-environment node
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
// @ts-expect-error: a plain .mjs module, shared with the build
import { patchWorker } from '../../../scripts/pdfjs-worker-patches.mjs'
// @ts-expect-error: a plain .mjs module, shared with the build
import { linkRegexUSource, linkRegexV, pagePatchFor, patchPage } from '../../../scripts/pdfjs-page-patches.mjs'

const dist = (f: string) => readFileSync(new URL(`../../../node_modules/pdfjs-dist/${f}`, import.meta.url), 'utf8')

describe('pdf.js worker patches', () => {
  // A font description kept from one file for the next left text out of
  // every later file's pages.
  it('apply to this pdf.js, and keep nothing of one file for the next', () => {
    for (const [f, flavour] of [['build/pdf.worker.min.mjs', 'min'], ['legacy/build/pdf.worker.mjs', 'legacy']]) {
      const out: string = patchWorker(dist(f), flavour)
      expect(out).not.toMatch(/FakeUnicodeFont\._fontDescriptorRef\s*=\s*this/)
      expect(out).not.toMatch(/return FakeUnicodeFont\._fontDescriptorRef/)
    }
  })
})

describe('pdf.js page patches', () => {
  it('apply to this pdf.js', () => {
    for (const f of ['build/pdf.mjs', 'web/pdf_viewer.mjs']) {
      expect(pagePatchFor(`/x/node_modules/pdfjs-dist/${f}?v=1`)).toBe(f)
      const out = patchPage(dist(f), f)
      expect(out).not.toBe(dist(f))
      expect(out.includes('/gv;')).toBe(false)
    }
    expect(pagePatchFor('/x/node_modules/pdfjs-dist/build/pdf.worker.mjs')).toBeNull()
  })

  it('the link finder without the v flag matches as with it', () => {
    const v = new RegExp(linkRegexV, 'gv')
    const u = new RegExp(linkRegexUSource, 'gu')
    const texts = [
      'see https://example.org/a/b?c=d. and www.example.com, (https://x.example/[1]) or mailto:a@b.example!',
      'write to jane.doe@mail.example.co.uk; or to bob@sub-domain.example, not to @nobody or a@b',
      'émile@exemple.fr, 名前@例え.jp, user@[127.0.0.1], user@host_name.example, x@y.-z.example',
      'https://example.org/path_(with)_parens, <https://a.example>, «www.b.example», "http://c.example/"',
      'tabs\thttps://t.example\nnew line www.n.example/x-y-z - dash-word@dash-host.example',
    ]
    for (const t of texts) {
      const a = [...t.matchAll(v)].map((m) => [m.index, m[0], m[1]])
      const b = [...t.matchAll(u)].map((m) => [m.index, m[0], m[1]])
      expect(b, t).toEqual(a)
      expect(a.length, t).toBeGreaterThan(0)
    }
  })

  it('and on random text made of the characters that matter', () => {
    const v = new RegExp(linkRegexV, 'gv')
    const u = new RegExp(linkRegexUSource, 'gu')
    const alphabet = [...'ab.-_@:/?=&()[]{}<>"\'!,;www http https mailto: \t\n\u00e9\u540d\u00ab\u00bb\u2014']
    let seed = 7
    const rnd = (n: number) => ((seed = (seed * 1103515245 + 12345) % 2 ** 31) % n)
    for (let k = 0; k < 3000; k++) {
      let t = ''
      for (let i = 0; i < 48; i++) t += alphabet[rnd(alphabet.length)]
      expect([...t.matchAll(u)].map((m) => [m.index, m[0], m[1]]), t).toEqual([...t.matchAll(v)].map((m) => [m.index, m[0], m[1]]))
    }
  })
})
