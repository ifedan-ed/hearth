import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { Markdown, safeHref, wikiResolver, type MarkdownOptions, type WikiResolver } from '.'
import { lexAll, prepare, SLICE } from './lex'
import { decodeEntities } from './entities'

const html = (text: string, wiki?: WikiResolver) => renderToStaticMarkup(createElement(Markdown, { text, wiki }))
const file = (text: string, o: MarkdownOptions = {}) =>
  renderToStaticMarkup(createElement(Markdown, { text, top: 1, image: (p) => '/f?path=' + encodeURIComponent(p), link: (p) => ({ href: '/files?to=' + encodeURIComponent(p) }), ...o }))

describe('markdown', () => {
  it('draws headings, paragraphs and emphasis', () => {
    expect(html('# Title\n\nSome **bold** and *it* and `x<y`\njoined')).toBe(
      '<div class="md"><h2 id="user-content-title">Title</h2><p>Some <strong>bold</strong> and <em>it</em> and <code>x&lt;y</code>\njoined</p></div>')
  })
  it('keeps safe links only', () => {
    const out = html('[a](https://x.org) [b](javascript:alert(1)) [c](/files) [d](//evil.org) [e](mailto:a@b.c)')
    expect(out).toContain('href="https://x.org"')
    expect(out).toContain('rel="noopener noreferrer nofollow"')
    expect(out).toContain('href="/files"')
    expect(out).toContain('href="mailto:a@b.c"')
    expect(out).not.toContain('javascript:')
    expect(out).not.toContain('//evil.org"')
    expect(safeHref('data:text/html,x')).toBeNull()
  })
  it('does not draw pictures unless asked', () => {
    expect(html('![a cat](https://x.org/cat.png)')).toBe('<div class="md"><p>a cat</p></div>')
  })
  it('draws nested lists, quotes, rules and code', () => {
    const out = html('- one\n- two\n  - two a\n    - deeper\n\n1. first\n\n> quoted **x**\n\n---\n```js\ncode *raw*\n```')
    expect(out).toContain('<ul><li>one</li><li>two<ul><li>two a<ul><li>deeper</li></ul></li></ul></li></ul>')
    expect(out).toContain('<ol><li>first</li></ol>')
    expect(out).toContain('<blockquote><p>quoted <strong>x</strong></p></blockquote>')
    expect(out).toContain('<hr/>')
    expect(out).toContain('<pre><code class="language-js">code *raw*</code></pre>')
  })
  it('draws tables with alignment, in a frame that scrolls', () => {
    const out = html('| A | B |\n|---|:-:|\n| 1 | **2** |')
    expect(out).toContain('<div class="md-table"><table><thead><tr><th>A</th><th class="md-align-center">B</th></tr></thead><tbody><tr><td>1</td><td class="md-align-center"><strong>2</strong></td></tr></tbody></table></div>')
  })
  it('draws task lists as checkboxes that cannot be changed', () => {
    const out = html('- [ ] open\n- [x] done')
    expect(out).toContain('<ul class="md-tasks"><li class="md-task"><input type="checkbox" disabled="" readOnly=""/>open</li>')
    expect(out).toContain('<input type="checkbox" disabled="" readOnly="" checked=""/>done')
  })
  it('resolves wiki links, and offers to make missing pages', () => {
    const wiki = wikiResolver('crew', [{ id: 7, title: 'Home', kind: 'wiki' }, { id: 8, title: 'Plan', kind: 'page' }])
    const out = html('See [[home]] and [[Plan]]', wiki)
    expect(out).toContain('href="/spaces/crew/wiki/7" class="md-wiki"')
    expect(out).toContain('href="/spaces/crew/wiki?new=Plan" class="md-missing"')
    expect(html('[[Home]]')).toBe('<div class="md"><p>Home</p></div>')
  })
  it('leaves snake_case words alone', () => {
    expect(html('a snake_case_name here')).toBe('<div class="md"><p>a snake_case_name here</p></div>')
  })
  it('draws citation marks, but keeps [1] that names a link definition', () => {
    const cite = (n: number) => createElement('sup', { key: n }, `c${n}`)
    const out = renderToStaticMarkup(createElement(Markdown, { text: 'Fact [2]. See [1].\n\n[1]: https://x.org', cite }))
    expect(out).toContain('Fact <sup>c2</sup>.')
    expect(out).toContain('See <a href="https://x.org"')
    expect(html('Plain [3] stays')).toContain('Plain [3] stays')
    // Before a colon in a sentence it is still a citation.
    expect(renderToStaticMarkup(createElement(Markdown, { text: 'On **page 2** [4]: sun.', cite }))).toContain('<strong>page 2</strong> <sup>c4</sup>: sun.')
  })
  it('decodes character references in text but not in code', () => {
    expect(html('a &amp; b &copy; &#169; &#x41; &bogus; `&amp;`')).toBe('<div class="md"><p>a &amp; b © © A &amp;bogus; <code>&amp;amp;</code></p></div>')
    expect(decodeEntities('&#0;&#xD800;&#x110000;')).toBe('���')
  })
  it('draws autolinks, strikethrough and hard breaks', () => {
    const out = html('see https://x.org/a and ~~old~~  \nnext')
    expect(out).toContain('<a href="https://x.org/a" target="_blank" rel="noopener noreferrer nofollow">https://x.org/a</a>')
    expect(out).toContain('<del>old</del><br/>next')
  })
  it('numbers footnotes by first reference and links both ways', () => {
    const out = file('One[^b] two[^a] again[^b].\n\n[^a]: Note A.\n[^b]: Note B\n  continued.\n\n[^unused]: never shown')
    expect(out).toContain('<sup class="md-fnref"><a href="#fn-b" id="user-content-fnref-b">1</a></sup>')
    expect(out).toContain('<sup class="md-fnref"><a href="#fn-a" id="user-content-fnref-a">2</a></sup>')
    expect(out).toContain('again<sup class="md-fnref"><a href="#fn-b">1</a></sup>')
    expect(out).toMatch(/<li id="user-content-fn-b" value="1"><p>Note B\ncontinued.<\/p><a href="#fnref-b"/)
    expect(out.indexOf('fn-b" value')).toBeLessThan(out.indexOf('fn-a" value'))
    expect(out).not.toContain('never shown')
    expect(html('no note [^x] here')).toContain('no note [^x] here')
  })
  it('numbers a footnote written before its first mention', () => {
    const out = file('[^a]: Note A.\n\nOne[^a] two[^b].\n\n[^b]: Note B.')
    expect(out).toContain('id="user-content-fnref-a">1</a>')
    expect(out).toContain('id="user-content-fnref-b">2</a>')
    expect(out).toContain('<li id="user-content-fn-a" value="1">')
  })
  it('takes a tag or a reference named as a built-in for an unknown one', () => {
    expect(html('<constructor>x</constructor> <toString>y</toString> &constructor;')).toContain('&amp;constructor;')
  })
  it('gives headings unique ids and keeps "#" links in the document', () => {
    const out = file('# Intro\n## Intro\n## Café & Co!\n\n[up](#intro)')
    expect(out).toContain('<h1 id="user-content-intro">Intro</h1><h2 id="user-content-intro-1">Intro</h2><h2 id="user-content-café--co">')
    expect(out).toContain('<a href="#intro">up</a>')
  })
  it('draws a safe part of raw HTML', () => {
    const out = file('<p align="center"><img src="logo.png" width="120" alt="Logo"></p>\n\nPress <kbd>Ctrl</kbd>+<kbd>S</kbd>, H<sub>2</sub>O<br>next\n\n<details>\n<summary>More</summary>\n\nHidden *text*\n\n</details>')
    expect(out).toContain('<p class="md-align-center"><img src="/f?path=logo.png" alt="Logo" loading="lazy" decoding="async" width="120"/></p>')
    expect(out).toContain('Press <kbd>Ctrl</kbd>+<kbd>S</kbd>, H<sub>2</sub>O<br/>next')
    expect(out).toContain('<details><summary>More</summary><p>Hidden <em>text</em></p></details>')
  })
  it('unwraps unknown tags and keeps their text', () => {
    expect(file('<center><font color="red">hi</font></center>')).toBe('<div class="md">hi</div>')
  })
  it('resolves pictures and links relative to the file', () => {
    const out = file('![a](img/a.png "A") [doc](other.md) [top](/Docs/x.md)')
    expect(out).toContain('<img src="/f?path=img%2Fa.png" alt="a" title="A"')
    expect(out).toContain('<a href="/files?to=other.md">doc</a>')
    expect(out).toContain('<a href="/files?to=%2FDocs%2Fx.md">top</a>')
  })
  it('never loads remote pictures: a link stands in', () => {
    const out = file('![chart](https://tracker.example/p.png) <img src="//cdn.example/x.gif">')
    expect(out).not.toContain('<img')
    expect(out).toContain('<a class="md-remote" href="https://tracker.example/p.png" target="_blank" rel="noopener noreferrer nofollow"')
    expect(out).toContain('<span>chart</span><span class="md-remote-host">tracker.example</span>')
    expect(out).toContain('href="https://cdn.example/x.gif"')
  })
  it('draws raster data: pictures, never SVG ones', () => {
    const png = 'data:image/png;base64,iVBORw0KGgo='
    expect(file(`![p](${png})`)).toContain(`<img src="${png}"`)
    expect(file('![s](data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=)')).toBe('<div class="md"><p>s</p></div>')
  })
})

describe('slices', () => {
  it('cuts long files only where a new block must begin', () => {
    const part = '## H\n\ntext\n\n```\ncode\n\nstill code\n```\n\n- a\n\n- b\n\n'
    const text = part.repeat(Math.ceil((SLICE * 3) / part.length))
    const pieces = prepare(text).slices
    expect(pieces.length).toBeGreaterThan(2)
    expect(pieces.join('')).toBe(text)
    for (const p of pieces.slice(1)) expect(p.startsWith('## H')).toBe(true)
  })
  it('reads link definitions and footnotes from anywhere in the file', () => {
    const text = '[x][ref] and note[^n]\n\n' + 'filler paragraph\n\n'.repeat(SLICE / 8) + '[ref]: https://x.org "T"\n[^n]: the note\n'
    const { doc, slices } = prepare(text)
    expect(slices.length).toBeGreaterThan(1)
    expect(doc.links.ref).toEqual({ href: 'https://x.org', title: 'T' })
    expect(doc.footnoteNames.has('n')).toBe(true)
    const out = renderToStaticMarkup(createElement(Markdown, { text }))
    expect(out).toContain('<a href="https://x.org" title="T"')
    expect(out).toContain('<li id="user-content-fn-n" value="1"><p>the note</p>')
  })
  it('ignores definitions inside code', () => {
    const { doc } = prepare('```\n[x]: https://x.org\n[^n]: no\n```\n')
    expect(doc.links.x).toBeUndefined()
    expect(doc.footnoteNames.size).toBe(0)
  })
  it('reads the same in slices as in one piece', () => {
    const part = '# T\n\nA [link][r] and *em*.\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n'
    const text = part.repeat(2000) + '[r]: https://x.org\n'
    const { tokens } = lexAll(text)
    expect(tokens.filter((t) => t.type === 'table').length).toBe(2000)
    expect(tokens.filter((t) => t.type === 'heading').length).toBe(2000)
  })
})

describe('maths and code blocks, when asked for (the Copilot)', () => {
  const math = (tex: string, display: boolean, key: string) => createElement(display ? 'div' : 'span', { key, 'data-tex': tex })
  const answer = (text: string) => renderToStaticMarkup(createElement(Markdown, { text, math }))
  it('reads inline and block maths', () => {
    expect(answer('Euler: $e^{i\\pi}+1=0$ and \\(a^2\\).')).toBe('<div class="md"><p>Euler: <span data-tex="e^{i\\pi}+1=0"></span> and <span data-tex="a^2"></span>.</p></div>')
    expect(answer('Area:\n\n$$\n\\pi r^2\n$$\n\nand \\[x\\]')).toBe('<div class="md"><p>Area:</p><div data-tex="\\pi r^2"></div><p>and [x]</p></div>')
    expect(answer('\\[\n\\int_0^1 x\\,dx\n\\]')).toContain('<div data-tex="\\int_0^1 x\\,dx"></div>')
    expect(answer('inline $$x+y$$ display')).toContain('<div data-tex="x+y"></div>')
  })
  it('leaves prices as prices', () => {
    expect(answer('It costs $5 and $10, or $5-$10.')).toBe('<div class="md"><p>It costs $5 and $10, or $5-$10.</p></div>')
    expect(answer('`$x$` in code')).toBe('<div class="md"><p><code>$x$</code> in code</p></div>')
  })
  it('reads no maths unless asked', () => {
    expect(html('$x$ and $$y$$')).toBe('<div class="md"><p>$x$ and $$y$$</p></div>')
  })
  it('hands code blocks to the caller', () => {
    const code = (lang: string, text: string, key: string) => createElement('figure', { key, 'data-lang': lang }, text)
    expect(renderToStaticMarkup(createElement(Markdown, { text: '```go\nfmt.Println(1)\n```', code }))).toBe('<div class="md"><figure data-lang="go">fmt.Println(1)</figure></div>')
  })
})
