// A message's text without Markdown's marks (text.tsx): line breaks and
// links, nothing a sender writes becoming markup; which texts
// go to the Markdown renderer (the plain version: plaintext.node.test.ts).
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { hasMarks, MessageText } from './text'

const html = (t: string) => renderToStaticMarkup(<MessageText text={t} />)
// Words without marks are drawn straight into the bubble.
const p = (inner: string) => inner
const link = (u: string, href = u) => `<a href="${href}" target="_blank" rel="noopener noreferrer">${u}</a>`

describe('MessageText, words without marks', () => {
  it('keeps line breaks, blank lines too', () => {
    expect(html('a\nb')).toBe('a<br/>b')
    expect(html('one\ntwo\n\nthree')).toBe('one<br/>two<br/><br/>three')
  })
  it('links the web and mail, without the stop after them', () => {
    expect(html('see https://example.org/a.')).toBe(p(`see ${link('https://example.org/a')}.`))
    expect(html('www.example.org/a, then')).toBe(p(`${link('www.example.org/a', 'https://www.example.org/a')}, then`))
    expect(html('javascript:alert(1) and ftp://old.example, a.b.c, ada@example.org')).toBe(p('javascript:alert(1) and ftp://old.example, a.b.c, ada@example.org'))
  })
  it('keeps brackets in a link only in pairs', () => {
    const wiki = 'https://en.wikipedia.org/wiki/Rust_(language)'
    expect(html(`(${wiki}).`)).toBe(p(`(${link(wiki)}).`))
    expect(html('(see https://example.org/a.)')).toBe(p(`(see ${link('https://example.org/a')}.)`))
  })
  it('links a whole mailto: link, for the composer', () => {
    const m = 'mailto:a@x.org,b@y.org?cc=c@z.org&subject=Caf%C3%A9%20%26%20more&body=1+1%0D%0A2'
    const shown = m.replace(/&/g, '&amp;')
    expect(html(`write ${m}.`)).toBe(p(`write <a href="${shown}" rel="noopener noreferrer">${shown}</a>.`))
  })
  it('never turns text into markup', () => {
    expect(html('<img src=x onerror=alert(1)>')).toBe(p('&lt;img src=x onerror=alert(1)&gt;'))
  })
})

describe('hasMarks', () => {
  it('is false for plain words, links included', () => {
    for (const t of ['Hi there', 'See you at 6, ok? (maybe)', 'https://example.org/a?b=1#c and ada@example.org', 'a - b + c = d', '5 > 3 and 2 < 4', 'AT&T', 'line\n\nline', '#hashtag']) {
      expect(hasMarks(t), t).toBe(false)
    }
  })
  it('is true for anything Markdown may read', () => {
    for (const t of ['**b**', '*i*', '_i_', '~~s~~', '`c`', '```\nx\n```', '- item', '+ item', '1. item', '2) item', '> quote', '# Title', 'a | b', '[a](https://x.org)', '<https://x.org>', 'a\\*b', '&amp;', '---', '    code', 'https://x.org/a_b']) {
      expect(hasMarks(t), t).toBe(true)
    }
  })
  it('is quick in the longest message of line breaks or "<"', () => {
    for (const t of [`a${'\n'.repeat(60_000)}b`, '<'.repeat(60_000), `a${' '.repeat(60_000)}b`]) {
      const from = performance.now()
      expect(hasMarks(t)).toBe(false)
      expect(performance.now() - from).toBeLessThan(200)
    }
  })
})
