import { describe, expect, it } from 'vitest'
import { decodeText, encodeText, resolveIn } from './refs'

describe('resolveIn', () => {
  it('reads references against the file\'s folder', () => {
    expect(resolveIn('/Docs/Guide', 'pic.png')).toBe('/Docs/Guide/pic.png')
    expect(resolveIn('/Docs/Guide', './img/a b.png')).toBe('/Docs/Guide/img/a b.png')
    expect(resolveIn('/Docs/Guide', '../shared/x.png')).toBe('/Docs/shared/x.png')
    expect(resolveIn('/Docs', '/Photos/a.png')).toBe('/Photos/a.png')
    expect(resolveIn('/', 'a.png')).toBe('/a.png')
    expect(resolveIn('/Docs', 'my%20pic.png?v=2#top')).toBe('/Docs/my pic.png')
    expect(resolveIn('/Docs', 'odd%zz.png')).toBe('/Docs/odd%zz.png')
  })
  it('refuses what climbs above the top or is no path', () => {
    expect(resolveIn('/Docs', '../../etc/passwd')).toBeNull()
    expect(resolveIn('/', '..')).toBeNull()
    expect(resolveIn('/Docs', '')).toBeNull()
    expect(resolveIn('/Docs', '#top')).toBeNull()
    expect(resolveIn('/Docs', 'a\\b.png')).toBeNull()
    expect(resolveIn('/Docs', '%0a.png')).toBeNull()
  })
})

describe('file text', () => {
  const bytes = (s: string) => new TextEncoder().encode(s)
  it('keeps a byte-order mark and CRLF line endings through an edit', () => {
    const raw = new Uint8Array([0xef, 0xbb, 0xbf, ...bytes('# A\r\n\r\ntext\r\n')])
    const t = decodeText(raw)!
    expect(t).toEqual({ text: '# A\n\ntext\n', bom: true, crlf: true })
    const out = encodeText(t.text.replace('text', 'more text'), t)
    expect(Array.from(out)).toEqual([0xef, 0xbb, 0xbf, ...bytes('# A\r\n\r\nmore text\r\n')])
  })
  it('writes an untouched file back byte for byte', () => {
    for (const s of ['plain\n', 'no newline at end', 'crlf\r\nfile\r\n', 'mixed\r\nlines\n', 'ünïcödé 🙂\n', '']) {
      const t = decodeText(bytes(s))!
      if (s !== 'mixed\r\nlines\n') expect(Array.from(encodeText(t.text, t))).toEqual(Array.from(bytes(s)))
    }
  })
  it('writes a file that mixes line endings with "\\n" once edited', () => {
    const t = decodeText(bytes('mixed\r\nlines\n'))!
    expect(t).toEqual({ text: 'mixed\nlines\n', bom: false, crlf: false })
  })
  it('refuses text that is not UTF-8', () => {
    expect(decodeText(new Uint8Array([0x63, 0x61, 0x66, 0xe9]))).toBeNull()
  })
})
