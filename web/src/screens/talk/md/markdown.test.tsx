// A message's Markdown, drawn (MessageMarkdown.tsx, lex.ts; docs/talk-markdown.md):
// each construct's elements, a chat's own rules (line breaks, no raw
// HTML, no pictures, no headings from dashes), and messages written to
// attack the reader, drawn into a real document and checked element by
// element.
import { act, createElement } from 'react'
import { createRoot } from 'react-dom/client'
import { renderToStaticMarkup } from 'react-dom/server'
import { afterEach, describe, expect, it } from 'vitest'
import MessageMarkdown from './MessageMarkdown'

declare global {
  // eslint-disable-next-line no-var
  var IS_REACT_ACT_ENVIRONMENT: boolean
  interface Window { pwned?: number }
}
globalThis.IS_REACT_ACT_ENVIRONMENT = true

// The message's markup, inside its wrapper.
const html = (text: string) => renderToStaticMarkup(createElement(MessageMarkdown, { text })).replace(/^<div class="talk-md">|<\/div>$/g, '')
const link = (u: string, words = u) => `<a href="${u}" target="_blank" rel="noopener noreferrer nofollow">${words}</a>`

function draw(text: string): HTMLElement {
  const host = document.createElement('div')
  document.body.appendChild(host)
  act(() => createRoot(host).render(createElement(MessageMarkdown, { text })))
  return host
}

afterEach(() => {
  document.body.replaceChildren()
})

describe('inline marks', () => {
  it('draws emphasis, strikethrough and code', () => {
    expect(html('**bold** *it* _it_ ***both*** ~~gone~~ `x = 1`')).toBe('<p><strong>bold</strong> <em>it</em> <em>it</em> <em><strong>both</strong></em> <del>gone</del> <code>x = 1</code></p>')
  })
  it('keeps marks inside code and escaped marks as characters', () => {
    expect(html('`**not bold**` and \\*not italic\\*')).toBe('<p><code>**not bold**</code> and *not italic*</p>')
  })
  it('never starts emphasis inside a word', () => {
    expect(html('snake_case_name and __init__.py are _fine_')).toBe('<p>snake_case_name and <strong>init</strong>.py are <em>fine</em></p>')
    expect(html('snake_case_name, a_b_c and 2*3*4')).toContain('snake_case_name, a_b_c')
  })
  it('breaks a line where one was typed, and parts paragraphs at blank lines', () => {
    expect(html('one\ntwo\n\nthree *x*')).toBe('<p>one<br/>two</p><p>three <em>x</em></p>')
  })
  it('decodes character references', () => {
    expect(html('a &amp; b &lt;3 &copy;')).toBe('<p>a &amp; b &lt;3 ©</p>')
  })
})

describe('links', () => {
  it('draws Markdown links to the web, mail and Hearth only', () => {
    const out = html('[a](https://x.org "the title") [b](javascript:alert(1)) [c](/files) [d](//evil.org) [e](mailto:a@b.c) [f](#part) [g](data:text/html,x)')
    expect(out).toContain('<a href="https://x.org" title="the title" target="_blank" rel="noopener noreferrer nofollow">a</a>')
    expect(out).toContain('<span>b</span>')
    expect(out).toContain('<a href="/files">c</a>')
    expect(out).toContain('<span>d</span>')
    expect(out).toContain(link('mailto:a@b.c', 'e'))
    expect(out).toContain('<span>f</span>')
    expect(out).toContain('<span>g</span>')
  })
  it('links bare addresses by the rule of plain messages', () => {
    expect(html('*see* https://example.org/a.')).toBe(`<p><em>see</em> ${link('https://example.org/a')}.</p>`)
    expect(html('**www.example.org/a**, then <https://x.org/b>')).toBe(`<p><strong>${link('https://www.example.org/a', 'www.example.org/a')}</strong>, then ${link('https://x.org/b')}</p>`)
    expect(html('_no link_ ada@example.org, ftp://old.example')).toBe('<p><em>no link</em> ada@example.org, ftp://old.example</p>')
    const m = 'mailto:a@x.org,b@y.org?cc=c@z.org&subject=Hi'
    expect(html(`*write* ${m}.`)).toBe(`<p><em>write</em> ${link(m.replace(/&/g, '&amp;'))}.</p>`)
  })
  it('keeps an address whole: brackets in pairs, no emphasis inside', () => {
    const wiki = 'https://en.wikipedia.org/wiki/Rust_(language)'
    expect(html(`*read* (${wiki}).`)).toBe(`<p><em>read</em> (${link(wiki)}).</p>`)
    const file = 'https://example.org/my_long_file_name.txt'
    expect(html(`${file} and __this__ https://example.org/__init__/a*b*c`)).toBe(`<p>${link(file)} and <strong>this</strong> ${link('https://example.org/__init__/a*b*c')}</p>`)
    // Inside a link's own words an address is words.
    expect(html('[go to https://x.org/a_b now](https://y.org)')).toBe(`<p>${link('https://y.org', 'go to https://x.org/a_b now')}</p>`)
  })
})

describe('blocks', () => {
  it('draws headings from # only, small', () => {
    expect(html('# One\n## Two\n### Three\n#### Four\n##### Five')).toBe('<h3>One</h3><h4>Two</h4><h5>Three</h5><h6>Four</h6><h6>Five</h6>')
    // Dashes or equals signs under words are not a heading.
    expect(html('Thanks\n--\nAda')).toBe('<p>Thanks<br/>--<br/>Ada</p>')
    expect(html('Title\n===\n*x*')).toBe('<p>Title<br/>===<br/><em>x</em></p>')
    expect(html('above\n---\nbelow')).toBe('<p>above</p><hr/><p>below</p>')
  })
  it('draws lists: bullets, numbers, nested, tasks', () => {
    expect(html('- one\n- two\n  - inner\n  - more\n- three')).toBe('<ul><li>one</li><li>two<ul><li>inner</li><li>more</li></ul></li><li>three</li></ul>')
    expect(html('3. three\n4. four')).toBe('<ol start="3"><li>three</li><li>four</li></ol>')
    const tasks = html('- [ ] todo\n- [x] done')
    expect(tasks).toContain('<ul class="md-tasks">')
    expect(tasks).toContain('<li class="md-task"><input type="checkbox" disabled="" readOnly=""/>')
    expect(tasks).toContain('<input type="checkbox" disabled="" readOnly="" checked=""/>')
    expect(tasks).toContain('todo')
  })
  it('draws quotes, nested too', () => {
    expect(html('> said\n> again\n>\n> > deeper')).toBe('<blockquote><p>said<br/>again</p><blockquote><p>deeper</p></blockquote></blockquote>')
  })
  it('draws fenced code with a copy button, as written', () => {
    const out = html('```js\nconst a = "<b>" && **x**\n\n  indented\n```')
    expect(out).toBe('<figure class="talk-code"><pre tabindex="0"><code>const a = &quot;&lt;b&gt;&quot; &amp;&amp; **x**\n\n  indented</code></pre><button class="icon-btn talk-code-copy" aria-label="Copy code" title="Copy code" type="button">' + out.slice(out.indexOf('<svg'), out.indexOf('</button>')) + '</button></figure>')
  })
  it('draws tables in a frame that scrolls', () => {
    expect(html('| a | b |\n|---|--:|\n| 1 | **2** |')).toBe('<div class="md-table"><table><thead><tr><th>a</th><th class="md-align-right">b</th></tr></thead><tbody><tr><td>1</td><td class="md-align-right"><strong>2</strong></td></tr></tbody></table></div>')
  })
})

describe('what a message never draws', () => {
  it('shows raw HTML as the characters typed', () => {
    expect(html('<b>bold</b> <img src=x onerror=alert(1)> *it*')).toBe('<p>&lt;b&gt;bold&lt;/b&gt; &lt;img src=x onerror=alert(1)&gt; <em>it</em></p>')
    const block = html('<div onclick="alert(1)">\n**still Markdown**\n</div>\n\n<script>alert(1)</script>\n<!-- note -->')
    expect(block).not.toMatch(/<(div|script)/)
    expect(block).toContain('&lt;div onclick=&quot;alert(1)&quot;&gt;')
    expect(block).toContain('<strong>still Markdown</strong>')
    expect(block).toContain('&lt;script&gt;alert(1)&lt;/script&gt;')
    expect(block).toContain('&lt;!-- note --&gt;')
  })
  it('never loads a picture: it is a link to it', () => {
    const out = html('![a cat](https://tracker.example/c.png) ![](https://x.org/d.png) ![x](javascript:alert(1)) *.*')
    expect(out).not.toContain('<img')
    expect(out).toContain(link('https://tracker.example/c.png', 'a cat'))
    expect(out).toContain(link('https://x.org/d.png'))
    expect(out).toContain('<span>x</span>')
  })
  it('reads no link definitions, footnotes, wiki links or maths', () => {
    expect(html('*see* [1] and [text][1]\n\n[1]: https://x.org')).toBe(`<p><em>see</em> [1] and [text][1]</p><p>[1]: ${link('https://x.org')}</p>`)
    expect(html('*a* [[Page]] [^n] $x^2$')).toBe('<p><em>a</em> [[Page]] [^n] $x^2$</p>')
  })
})

describe('messages written to attack the reader', () => {
  const hostile = [
    '<script>window.pwned = 1</script> *x*',
    '<img src=x onerror="window.pwned = 1"> *x*',
    '<svg onload="window.pwned = 1"></svg> *x*',
    '<iframe src="javascript:window.pwned = 1"></iframe> *x*',
    '<a href="javascript:window.pwned = 1">a</a> <style>* { display: none }</style> *x*',
    '[a](javascript:window.pwned=1) [b](JaVaScRiPt:window.pwned=1) [c](java\tscript:window.pwned=1) [d](data:text/html,<script>window.pwned=1</script>) [e](vbscript:x) [f](file:///etc/passwd)',
    '![a](https://tracker.example/pixel.gif) ![b](//tracker.example/p.gif) ![c](data:image/svg+xml,<svg onload="window.pwned=1"/>)',
    '<https://x.org/" onmouseover="window.pwned=1> *x*',
    '[a](https://x.org "t\\" onmouseover=\\"window.pwned=1")',
    '| a |\n|---|\n| <script>window.pwned = 1</script> |',
    '```html\n<script>window.pwned = 1</script>\n```',
    '- [ ] <input onfocus="window.pwned = 1" autofocus>',
    '<form action="https://evil.example"><button>Send</button></form> <base href="https://evil.example/"> <meta http-equiv="refresh" content="0;url=https://evil.example"> *x*',
  ]
  it('runs nothing, loads nothing and makes only allowed elements', () => {
    const allowed = new Set(['DIV', 'P', 'BR', 'STRONG', 'EM', 'DEL', 'CODE', 'PRE', 'FIGURE', 'BUTTON', 'svg', 'path', 'A', 'SPAN', 'UL', 'OL', 'LI', 'INPUT', 'BLOCKQUOTE', 'TABLE', 'THEAD', 'TBODY', 'TR', 'TH', 'TD', 'HR', 'H3', 'H4', 'H5', 'H6'])
    for (const text of hostile) {
      const host = draw(text)
      expect(window.pwned, text).toBeUndefined()
      for (const el of host.querySelectorAll('*')) {
        expect(allowed.has(el.tagName), `${el.tagName} from ${text}`).toBe(true)
        for (const a of el.attributes) expect(a.name.startsWith('on'), `${a.name} from ${text}`).toBe(false)
        expect(el.getAttribute('style'), text).toBeNull()
        expect(el.getAttribute('src'), text).toBeNull()
        expect(el.id, text).toBe('')
        const href = el.getAttribute('href')
        if (href !== null) expect(href, text).toMatch(/^(https?:\/\/[^\s]+|mailto:[^\s]+)$/)
        // The only inputs are a task's box, which cannot be used.
        if (el.tagName === 'INPUT') expect((el as HTMLInputElement).type === 'checkbox' && (el as HTMLInputElement).disabled, text).toBe(true)
      }
    }
  })
  it('draws messages built to exhaust it in reasonable time', () => {
    const big = [
      '>'.repeat(5000) + ' deep',
      Array.from({ length: 2000 }, (_, i) => ' '.repeat(i) + '- x').join('\n'),
      '*a '.repeat(20000),
      '['.repeat(20000),
      '`'.repeat(30000) + 'x',
      'a *b* https://x.org/a_b '.repeat(2500),
      '|'.repeat(60000),
    ]
    for (const text of big) {
      const t0 = performance.now()
      const host = draw(text)
      expect(performance.now() - t0, text.slice(0, 20)).toBeLessThan(3000)
      // Drawn, whatever it came to (a fence of 30,000 backticks is an empty block of code).
      expect(host.querySelector('.talk-md'), text.slice(0, 20)).not.toBeNull()
    }
  })
})
