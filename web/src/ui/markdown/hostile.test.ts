// Files written to attack the reader: each is drawn into a real document
// (jsdom) and the result is checked element by element. Nothing may run,
// load from elsewhere, restyle the page or name its elements; and files
// built to exhaust the reader must still be drawn in reasonable time.
import { act, createElement } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it } from 'vitest'
import { Markdown } from '.'

declare global {
  // eslint-disable-next-line no-var
  var IS_REACT_ACT_ENVIRONMENT: boolean
  interface Window { pwned?: number }
}
globalThis.IS_REACT_ACT_ENVIRONMENT = true

const resolve = (p: string) => '/api/v1/files/content?path=' + encodeURIComponent('/Docs/' + p)

function draw(text: string): HTMLElement {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  act(() => root.render(createElement(Markdown, { text, top: 1, image: resolve, link: (p: string) => ({ href: '/files/all/Docs/' + p }) })))
  return host
}

afterEach(() => {
  document.body.replaceChildren()
})

const allowedTags = new Set(['div', 'p', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'ul', 'ol', 'li', 'blockquote', 'pre', 'code', 'hr', 'br', 'wbr',
  'table', 'thead', 'tbody', 'tfoot', 'tr', 'th', 'td', 'caption', 'a', 'img', 'em', 'strong', 'del', 's', 'ins', 'sup', 'sub', 'kbd', 'samp',
  'var', 'mark', 'small', 'span', 'abbr', 'b', 'i', 'u', 'q', 'cite', 'dfn', 'time', 'bdi', 'bdo', 'details', 'summary', 'dl', 'dt', 'dd',
  'figure', 'figcaption', 'input', 'section', 'svg', 'path'])
const allowedAttrs = new Set(['href', 'src', 'alt', 'title', 'class', 'id', 'target', 'rel', 'width', 'height', 'loading', 'decoding', 'type',
  'checked', 'disabled', 'readonly', 'start', 'value', 'colspan', 'rowspan', 'open', 'dir', 'datetime', 'viewbox', 'aria-hidden', 'd', 'fill',
  'aria-label'])

// check walks every element drawn and fails on anything outside the
// allow-lists, any address that could run or reach elsewhere unasked,
// and any id that is not the renderer's own.
function check(host: HTMLElement) {
  for (const el of host.querySelectorAll('*')) {
    const tag = el.tagName.toLowerCase()
    expect(allowedTags, `tag <${tag}>`).toContain(tag)
    if (tag === 'svg' || tag === 'path') expect(el.closest('a.md-remote'), 'svg only as the remote picture glyph').not.toBeNull()
    if (tag === 'input') {
      expect(el.getAttribute('type')).toBe('checkbox')
      expect(el.hasAttribute('disabled')).toBe(true)
    }
    for (const a of el.attributes) {
      expect(allowedAttrs, `attribute ${a.name} on <${tag}>`).toContain(a.name.toLowerCase())
      expect(a.name.startsWith('on')).toBe(false)
    }
    const id = el.getAttribute('id')
    if (id !== null) expect(id.startsWith('user-content-')).toBe(true)
    const href = el.getAttribute('href')
    if (href !== null) expect(href).toMatch(/^(https?:\/\/[^\s]+|mailto:[^\s]+|#[^\s]*|\/files\/all\/[^\s]*)$/)
    const src = el.getAttribute('src')
    if (src !== null) expect(src).toMatch(/^(\/api\/v1\/files\/content\?path=|data:image\/(png|jpe?g|gif|webp|avif|bmp)[;,])/)
    if (tag === 'a' && /^https?:/.test(href ?? '')) expect(el.getAttribute('rel')).toContain('noopener')
  }
}

const attacks: [string, string][] = [
  ['script', '<script>window.pwned = 1</script>'],
  ['script in a paragraph', 'text <script>window.pwned = 1</script> text'],
  ['event handler', '<img src=x onerror="window.pwned = 1">'],
  ['mixed-case handler', '<IMG SRC=x OnErRoR=window.pwned=1>'],
  ['handler on a kept tag', '<a href="https://x.org" onclick="window.pwned=1" onmouseover=window.pwned=1>x</a> <details open ontoggle=window.pwned=1>d</details>'],
  ['svg', '<svg onload=window.pwned=1><script>window.pwned=1</script><a xlink:href="javascript:window.pwned=1"><text>x</text></a></svg>'],
  ['math mutation', '<math><mtext><table><mglyph><style><img src=x onerror=window.pwned=1></style></mglyph></table></mtext></math>'],
  ['javascript link', '<a href="javascript:window.pwned=1">a</a> [b](javascript:window.pwned=1) [c](JaVaScRiPt:window.pwned=1)'],
  ['encoded javascript', '<a href="java&#x09;script:window.pwned=1">a</a> <a href="&#106;avascript:window.pwned=1">b</a> [c](javascript&#58;window.pwned=1) <a href=" javascript:x">d</a>'],
  ['angle-bracket link', '[x](<javascript:window.pwned=1>) [y](<java script:x>)'],
  ['other schemes', '[a](vbscript:msgbox) [b](data:text/html;base64,PHNjcmlwdD4=) [c](file:///etc/passwd) [d](blob:https://x/1) [e](//evil.example/x)'],
  ['reference link', '[x][evil]\n\n[evil]: javascript:window.pwned=1'],
  ['autolink', '<javascript:window.pwned=1> <https://ok.example>'],
  ['frames and plugins', '<iframe src="https://evil.example"></iframe><object data="https://evil.example/x.swf"></object><embed src="https://evil.example/e"><frameset><frame src=x></frameset>'],
  ['forms', '<form action="https://evil.example"><input name="password"><button formaction="https://evil.example">go</button><select><option>1</option></select><textarea>t</textarea></form>'],
  ['styles', '<style>body{display:none}</style><div style="position:fixed;inset:0;background:red">overlay</div><link rel="stylesheet" href="https://evil.example/x.css">'],
  ['meta and base', '<meta http-equiv="refresh" content="0;url=https://evil.example"><base href="https://evil.example/">'],
  ['clobbering', '<div id="root">x</div><img name="getElementById" src="a.png"><a id="csrf" name="body">y</a><form id="x"></form>'],
  ['comment tricks', '<!--><script>window.pwned=1</script>--> <!-- --!><script>window.pwned=1</script> -->'],
  ['split tags', '<scr<script>ipt>window.pwned=1</script> <<script>script>window.pwned=1<</script>/script>'],
  ['templates', '<template><script>window.pwned=1</script></template><noscript><img src=x onerror=window.pwned=1></noscript>'],
  ['picture schemes', '![a](javascript:window.pwned=1) ![b](data:image/svg+xml,<svg onload=window.pwned=1>) <img src="data:image/svg+xml;base64,PHN2Zz48L3N2Zz4="> <img src="data:text/html,x">'],
  ['remote pictures', '![t](https://tracker.example/pixel.gif) <img src="https://tracker.example/p.png"> <img srcset="https://tracker.example/x.png 1x" src="ok.png"> <img src="//tracker.example/p.png">'],
  ['media', '<video poster="https://evil.example/p.png" src="https://evil.example/v.mp4"></video><audio src="https://evil.example/a.mp3"></audio><picture><source srcset="https://evil.example/x.png"></picture>'],
  ['target and rel', '<a href="https://evil.example" target="_self" rel="opener">x</a>'],
  ['unknown elements', '<x-widget onclick=window.pwned=1>w</x-widget><portal src="https://evil.example"></portal><dialog open>d</dialog>'],
  ['entities in attributes', '<a href="&#x6A;&#x61;&#x76;&#x61;&#x73;&#x63;&#x72;&#x69;&#x70;&#x74;&#x3A;window.pwned=1">a</a>'],
  ['footnote names', 'x[^"><img src=x onerror=window.pwned=1>]\n\n[^"><img src=x onerror=window.pwned=1>]: n'],
  ['code language', '```js" onmouseover="window.pwned=1\ncode\n```'],
  ['wiki and citations', '[[<img src=x onerror=window.pwned=1>]] [1]'],
]

describe('hostile files', () => {
  for (const [name, text] of attacks) {
    it(`draws ${name} harmlessly`, () => {
      window.pwned = 0
      const host = draw(text)
      check(host)
      expect(window.pwned).toBe(0)
    })
  }
  it('never makes a picture element for a remote picture', () => {
    const host = draw('![t](https://tracker.example/pixel.gif) <img src="https://tracker.example/p.png">')
    expect(host.querySelectorAll('img').length).toBe(0)
    expect(host.querySelectorAll('a.md-remote').length).toBe(2)
  })
  it('keeps text that looks like markup as text', () => {
    const host = draw('`<script>` and <span>ok</span> and 1 < 2 > 0')
    expect(host.querySelector('code')!.textContent).toBe('<script>')
    expect(host.textContent).toContain('1 < 2 > 0')
  })
})

// timed draws text and reports how long it took.
function timed(text: string): { host: HTMLElement; ms: number } {
  const t0 = performance.now()
  const host = draw(text)
  return { host, ms: performance.now() - t0 }
}

describe('files built to exhaust the reader', () => {
  const cases: [string, () => string][] = [
    ['quotes nested 5000 deep', () => '>'.repeat(5000) + ' deep'],
    ['lists nested 1000 deep', () => Array.from({ length: 1000 }, (_, i) => ' '.repeat(i * 2) + '- x').join('\n')],
    ['100 000 opening divs', () => '<div>'.repeat(100000) + 'x'],
    ['nested inline tags', () => '<b><i>'.repeat(20000) + 'x'],
    ['unclosed emphasis', () => '*a **b '.repeat(30000)],
    ['brackets', () => '['.repeat(100000) + ']('.repeat(1000)],
    ['picture openers', () => '![x]('.repeat(30000)],
    ['tag openers', () => '<a '.repeat(50000)],
    ['unclosed quotes', () => '<a b="'.repeat(50000)],
    ['less-thans', () => '<a<a<a'.repeat(30000) + '>'],
    ['backticks', () => '`'.repeat(50000) + 'x' + '``'.repeat(20000)],
    ['character references', () => '&#'.repeat(100000) + '&amp'.repeat(50000)],
    ['a wide table', () => '|' + 'a|'.repeat(1000) + '\n|' + '-|'.repeat(1000) + '\n' + ('|' + 'b|'.repeat(1000) + '\n').repeat(50)],
    ['one 1 MB line', () => 'word '.repeat(210000)],
    ['link definitions', () => '[a]: https://x.org\n'.repeat(30000) + '[a] '.repeat(1000)],
  ]
  for (const [name, make] of cases) {
    it(`draws ${name} in time`, () => {
      const { host, ms } = timed(make())
      check(host)
      expect(ms).toBeLessThan(8000)
    }, 30000)
  }
})
