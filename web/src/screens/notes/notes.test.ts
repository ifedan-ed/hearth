import { describe, expect, it } from 'vitest'
import { dark, emptyInk, fromSVG, merge, newInkWidth, toInk, toSVG, type Ink } from './ink'
import { fileURL, resolvePath, toB64, fromB64 } from './napi'
import { bookmarklet } from './bookmarklet'
import { mayNeedReading } from './paste'

const stroke = (id: string, x = 10) => ({ id, c: '#0070ad', s: 4, p: [[x, 10, 0.5], [x + 20, 20, 0.6], [x + 40, 15, 0.7]] as [number, number, number][] })

describe('ink coordinates', () => {
  // A point drawn at one width lands on the same spot of the drawing at
  // any other: the units are the drawing's own, whatever its size now.
  it('map the pointer to the same units at every drawn size and zoom', () => {
    const w = 800
    for (const shown of [320, 358, 408, 742, 800]) {
      const box = { left: 37.5, top: 120, width: shown }
      const k = shown / w
      expect(toInk(box.left + 200 * k, box.top + 50 * k, box, w)).toEqual([200, 50])
    }
    // An imported drawing, narrower than the column, shown at its size.
    expect(toInk(110, 60, { left: 10, top: 10, width: 343 }, 343)).toEqual([100, 50])
  })
  it('make a new drawing as wide as its column', () => {
    expect(newInkWidth(780)).toBe(780)
    expect(newInkWidth(357.6)).toBe(358)
    expect(newInkWidth(1850)).toBe(1850)
    expect(newInkWidth(120)).toBe(240)
  })
  it('read old files in the units they were written in', () => {
    // Before this change new drawings were always 800 wide; such a file
    // reads back unchanged (no migration, nothing rewritten).
    const old = '<svg xmlns="http://www.w3.org/2000/svg" width="800" height="280" viewBox="0 0 800 280"><metadata id="hearth-ink">{"v":1,"w":800,"h":280,"strokes":[{"id":"ab","c":"#1d1d1f","s":4,"p":[[40,40,0.5],[60,50,0.5]]}]}</metadata></svg>'
    const ink = fromSVG(old)
    expect([ink.w, ink.h, ink.strokes[0].p[0]]).toEqual([800, 280, [40, 40, 0.5]])
  })
})

describe('ink files', () => {
  it('keep their strokes through the SVG', () => {
    const ink: Ink = { ...emptyInk(), strokes: [stroke('a'), { ...stroke('b', 100), hl: true }] }
    const svg = toSVG(ink)
    expect(svg).toContain('<path d="M')
    expect(svg).toContain('fill-opacity="0.35"')
    expect(fromSVG(svg)).toEqual(ink)
  })
  it('read a broken file as empty', () => {
    expect(fromSVG('<svg/>').strokes).toEqual([])
    expect(fromSVG('<metadata id="hearth-ink">{nope</metadata>').strokes).toEqual([])
  })
  it('merge both people\'s strokes, minus the erased', () => {
    const file: Ink = { ...emptyInk(), strokes: [stroke('a'), stroke('theirs')] }
    const mine: Ink = { ...emptyInk(), h: 500, strokes: [stroke('b')] }
    const m = merge(file, mine, new Set(['b']), new Set(['a']))
    expect(m.strokes.map((s) => s.id).sort()).toEqual(['b', 'theirs'])
    expect(m.h).toBe(500)
  })
  it('draw black and near-black ink light on a dark page, colours as they are', () => {
    expect(['#1d1d1f', '#000000', '#202020'].map(dark)).toEqual([true, true, true])
    expect(['#0070ad', '#c90000', '#ffd400', 'red'].map(dark)).toEqual([false, false, false, false])
  })
})

describe('paths and bytes', () => {
  it('resolve files beside the page', () => {
    expect(resolvePath('/Notebooks/A/S/p.md', '../_resources/x.png')).toBe('/Notebooks/A/_resources/x.png')
    expect(fileURL('/Team/S/p.md', '../_resources/a b.png')).toBe('/api/v1/files/content?path=%2FTeam%2F_resources%2Fa%20b.png')
  })
  it('round-trip base64', () => {
    const b = new Uint8Array([0, 1, 250, 255])
    expect(fromB64(toB64(b))).toEqual(b)
  })
  it('make a bookmarklet for this Hearth', () => {
    const js = bookmarklet('https://hearth.example')
    expect(js.startsWith('javascript:')).toBe(true)
    expect(js).not.toMatch(/[\s"<>#]/)
    expect(decodeURIComponent(js)).toContain('"https://hearth.example/notes/clip"')
  })
})

describe('the gate before a paste is read by the server', () => {
  it('lets through tables, Markdown, tab-separated rows and bullet signs', () => {
    for (const [html, text] of [
      ['<meta charset="utf-8"><table><tr><td>a</td></tr></table>', 'a'],
      ['<TABLE class="x"><tbody></tbody></TABLE>', ''],
      ['', '# Heading'],
      ['', 'Intro\n\n| a | b |\n| --- | --- |\n| 1 | 2 |'],
      ['', 'Name\tAge\nAda\t36'],
      ['', 'Call **now**.'],
      ['', 'some `code` here'],
      ['', 'a [link](https://example.org)'],
      ['', '1. first\n2. second'],
      ['', '- one\n- two'],
      ['', '> quoted'],
      ['', 'Title\n=====\n'],
      ['', '```\ncode\n```'],
      ['', '• one\n\t◦ two'],
      ['<span style="color:#000"># Heading</span>', '# Heading'],
    ]) expect(mayNeedReading(html, text), JSON.stringify([html, text])).toBe(true)
  })
  it('keeps plain words, bare addresses, real HTML and its own copies', () => {
    for (const [html, text] of [
      ['', 'Hello there.'],
      ['', 'Dear Ada,\n\nSee you at 10.30.\n\nDaniel'],
      ['', 'https://example.org/a_b_c?x=1'],
      ['', 'my_notes_final.txt'],
      ['', '2 * 3 = 6 and 5 > 3'],
      ['', 'one\ttwo'],
      ['', '   '],
      ['<p>Some <strong>bold</strong> text</p>', 'Some **bold** text'],
      ['<table data-pm-slice="0 0 []"><tr><td>a</td></tr></table>', 'a'],
      ['<p data-pm-slice="1 1 []"># not read</p>', '# not read'],
    ]) expect(mayNeedReading(html, text), JSON.stringify([html, text])).toBe(false)
  })
})
