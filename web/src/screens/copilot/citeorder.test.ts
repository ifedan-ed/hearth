// The web's renumbering on the cases the server's is tested on
// (internal/copilot/citeorder): the chat and a document saved from it
// must number an answer's sources the same way.
import { describe, expect, it } from 'vitest'
import cases from './citeorder.cases.json'
import type { ChatSource } from './capi'
import { numbered, references, renumber } from './citeorder'

describe('renumber', () => {
  for (const c of cases) {
    it(c.name, () => {
      const got = renumber(c.text, (n) => c.known.includes(n))
      expect(got.text).toBe(c.want)
      expect(got.order).toEqual(c.order)
    })
  }

  it('is stable: a renumbered answer renumbers to itself', () => {
    const once = renumber('B [5] [2], A [2], C [9, 5].', () => true).text
    expect(once).toBe('B [1] [2], A [2], C [1, 3].')
    expect(renumber(once, () => true).text).toBe(once)
  })

  it('keeps the numbers already shown while the answer grows', () => {
    const full = 'Revenue rose [2] [1]. Costs fell [9]. Rent [5] and again [2].'
    const known = () => true
    let before: number[] = []
    for (let i = 1; i <= full.length; i++) {
      const { order } = renumber(full.slice(0, i), known)
      expect(order.slice(0, before.length)).toEqual(before)
      before = order
    }
  })
})

// The copy's list: the answer's numbers, one line per source however
// often it is cited, every address whole.
describe('references', () => {
  const src = (n: number, kind: ChatSource['kind'], title: string, link: string, detail = ''): ChatSource => ({ n, kind, title, link, detail })
  const sources = new Map([
    [4, src(4, 'file', 'Page 7 · Guide.pdf', '/pdf/12?page=7', 'Books')],
    [9, src(9, 'paper', 'A trial', 'https://pubmed.ncbi.nlm.nih.gov/1/')],
  ])

  it('lists the sources in the numbers the answer shows', () => {
    const { text, shown } = numbered('Dose [9]. Page [4], again [9].', sources)
    expect(text).toBe('Dose [1]. Page [2], again [1].')
    expect(references(shown, 'https://h.example')).toBe(
      'Sources\n[1] A trial <https://pubmed.ncbi.nlm.nih.gov/1/>\n[2] Page 7 · Guide.pdf, Books <https://h.example/pdf/12?page=7>')
  })

  it('is empty without sources', () => {
    expect(references([], 'https://h.example')).toBe('')
  })
})
