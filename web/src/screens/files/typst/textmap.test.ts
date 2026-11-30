// Reading where text stands from the renderer's SVG (textmap.ts), on the
// shape typst.ts 0.7.0 writes: pages stacked, nested translates and
// scales, each run's box a foreignObject with its text.
import { expect, it } from 'vitest'
import { plain, runAt, runFor, runsOf } from './textmap'

const svg = `<svg><defs class="glyph"><path id="g1"/></defs>
<g class="typst-page" transform="translate(0, 0)"><g transform="translate(70,70)"><g transform="translate(0,10)">
<g class="typst-text" transform="scale(0.0154,-0.0154)"><use href="#g1"/><g transform="scale(16,-16)"><foreignObject x="0" y="-55.88" width="302.75" height="62.50"><h5:div class="tsel">Hello &amp; world</h5:div></foreignObject></g></g></g></g></g>
<g class="typst-page" transform="translate(0, 842)"><g transform="translate(70,70)"><g class="typst-text" transform="scale(0.011,-0.011)"><g transform="scale(16,-16)"><foreignObject x="0" y="-50" width="400" height="60"><h5:div class="tsel">Second page</h5:div></foreignObject></g></g></g></g></svg>`

it('reads each page\'s runs in page points', () => {
  const pages = runsOf(svg)
  expect(pages).toHaveLength(2)
  expect(pages[0][0].text).toBe('Hello & world')
  expect(pages[0][0].x).toBeCloseTo(70)
  expect(pages[1][0].y).toBeGreaterThan(60)
  expect(pages[1][0].y).toBeLessThan(80)
})

it('finds the run at a click and the run of a source line', () => {
  const pages = runsOf(svg)
  expect(runAt(pages[0], 80, pages[0][0].y + 2)?.text).toBe('Hello & world')
  expect(runAt(pages[0], 80, 500)).toBeNull()
  expect(runFor(pages, '= Hello & world')?.page).toBe(0)
  expect(runFor(pages, '#text(fill: red)[Second page]')?.page).toBe(1)
  expect(plain('== A *bold* _heading_')).toBe('A bold heading')
})
