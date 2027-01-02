// Comments (ui/comments): what a comment's Markdown becomes, comments
// written before there was any, comments written to attack the reader
// (drawn into a real document and checked element by element), and the
// box: mentions by keyboard, Enter in a list, what is sent.
import { act, createElement, type ReactElement } from 'react'
import { createRoot } from 'react-dom/client'
import { renderToStaticMarkup } from 'react-dom/server'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mentionAt, namedIn } from '../mentions'
import { CommentBox } from './CommentBox'
import { CommentText } from './CommentText'

declare global {
  // eslint-disable-next-line no-var
  var IS_REACT_ACT_ENVIRONMENT: boolean
  interface Window { pwned?: number }
}
globalThis.IS_REACT_ACT_ENVIRONMENT = true

const bea = { username: 'bea.o', name: 'Bea Okafor' }
const html = (text: string, people = [bea]) => renderToStaticMarkup(createElement(CommentText, { text, people })).replace(/^<div class="md comment-text">|<\/div>$/g, '')
const link = (u: string, w = u) => `<a href="${u}" target="_blank" rel="noopener noreferrer nofollow">${w}</a>`
const mark = '<span class="mention" title="@bea.o">@Bea Okafor</span>'

function draw(el: ReactElement): HTMLElement {
  const host = document.createElement('div')
  document.body.appendChild(host)
  act(() => createRoot(host).render(el))
  return host
}
afterEach(() => { document.body.replaceChildren() })

describe('a comment in Markdown', () => {
  it('draws emphasis, links, lists, quotes and code', () => {
    expect(html('**b** *i* ~~s~~ `c` [w](https://x.org)')).toBe(`<p><strong>b</strong> <em>i</em> <del>s</del> <code>c</code> ${link('https://x.org', 'w')}</p>`)
    expect(html('- a\n- b\n  1. c')).toBe('<ul><li>a</li><li>b<ol><li>c</li></ol></li></ul>')
    expect(html('```js\nx = 1\n\n# y\n```')).toBe('<pre><code class="language-js">x = 1\n\n# y</code></pre>')
  })
  it('draws a heading as a line in bold, never larger', () => {
    expect(html('# Plan\nwords')).toBe('<p><strong>Plan</strong></p><p>words</p>')
  })
  it('ends a quote or a list with its last marked line', () => {
    expect(html('> said\nmy answer')).toBe('<blockquote><p>said</p></blockquote><p>my answer</p>')
    expect(html('- a\n- b\nThanks')).toBe('<ul><li>a</li><li>b</li></ul><p>Thanks</p>')
  })
  it('makes no table, picture, box or HTML', () => {
    expect(html('| a | b |\n|---|---|\n| 1 | 2 |')).toBe('<p>| a | b |<br/>|---|---|<br/>| 1 | 2 |</p>')
    expect(html('![cat](https://tracker.example/c.png)')).toBe(`<p>${link('https://tracker.example/c.png', 'cat')}</p>`)
    expect(html('- [x] done\n- [ ] not')).toBe('<ul><li>☑\ufe0e done</li><li>☐ not</li></ul>')
    expect(html('<b>x</b> *y*')).toBe('<p>&lt;b&gt;x&lt;/b&gt; <em>y</em></p>')
  })
  it('marks the people mentioned, inside marks too, never in code or an address', () => {
    expect(html('Ask @bea.o.')).toBe(`<p>Ask ${mark}.</p>`)
    expect(html('**@Bea.O** _@bea.o_')).toBe(`<p><strong>${mark.replace('"@bea.o"', '"@Bea.O"')}</strong> <em>${mark}</em></p>`)
    expect(html('- @bea.o')).toBe(`<ul><li>${mark}</li></ul>`)
    expect(html('`@bea.o` and @someone')).toBe('<p><code>@bea.o</code> and @someone</p>')
    expect(html('https://x.org/@bea.o')).toBe(`<p>${link('https://x.org/@bea.o')}</p>`)
  })
})

describe('a comment written as plain text', () => {
  const same = (text: string) => expect(html(text), text).toBe('<p>' + text.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/\n/g, '<br/>') + '</p>')
  it('keeps its lines, spaces and signs', () => {
    same('one\ntwo\nthree')
    same('a  b   c')
    same('2*3*4 = 24, f*ck and sh*t, 5* hotel or 4* hostel')
    same('snake_case_name and a_b_c')
    same('from ~5 km to ~10 km, ~a~')
    same('# 3 is broken\nand #5 too')
    same('\\\\server\\share\\new and C:\\temp')
    same('2024. A good year')
    same('a\n2. b')
    same('-5 degrees')
    same('-')
    same('Total\n=====')
    same('~~~~~~\nafter')
    same('a <= b && c > d')
    same('[1]: see page 4')
  })
  it('keeps the numbers typed', () => {
    expect(html('1. yes\n3. no\n7. maybe')).toBe('<ol><li value="1">yes</li><li value="3">no</li><li value="7">maybe</li></ol>')
    expect(html('4. d\n5. e')).toBe('<ol start="4"><li>d</li><li>e</li></ol>')
    expect(html('1. a\n1. b')).toBe('<ol><li>a</li><li>b</li></ol>')
  })
  it('keeps words indented as words, not code', () => {
    expect(html('Dear all\n\n    indented')).toBe('<p>Dear all</p><p>    indented</p>')
  })
})

describe('comments written to attack the reader', () => {
  const hostile = [
    '<script>window.pwned = 1</script> *x*',
    '<img src=x onerror="window.pwned = 1"> <svg onload="window.pwned = 1"></svg>',
    '<iframe src="javascript:window.pwned = 1"></iframe> <style>* { display: none }</style>',
    '[a](javascript:window.pwned=1) [b](JaVaScRiPt:window.pwned=1) [c](java\tscript:window.pwned=1) [d](data:text/html,<script>window.pwned=1</script>) [e](vbscript:x) [f](file:///etc/passwd) [g](//evil.example)',
    '![a](https://tracker.example/pixel.gif) ![b](//tracker.example/p.gif) ![c](data:image/svg+xml,<svg onload="window.pwned=1"/>) ![d](javascript:window.pwned=1)',
    '<https://x.org/" onmouseover="window.pwned=1> [a](https://x.org "t\\" onmouseover=\\"window.pwned=1")',
    '# <img src=x onerror="window.pwned = 1">\n> <script>window.pwned = 1</script>\n1. <input onfocus="window.pwned = 1" autofocus>',
    '```"><script>window.pwned = 1</script>\n<script>window.pwned = 1</script>\n```',
    '@bea.o"><script>window.pwned = 1</script> **@bea.o<img src=x onerror="window.pwned = 1">**',
    '&lt;script&gt;window.pwned = 1&lt;/script&gt; [x](&#106;avascript:window.pwned=1)',
    '<form action="https://evil.example"><button>Send</button></form> <base href="https://evil.example/">',
  ]
  it('runs nothing, loads nothing and makes only allowed elements', () => {
    const allowed = new Set(['DIV', 'P', 'BR', 'STRONG', 'EM', 'DEL', 'CODE', 'PRE', 'A', 'SPAN', 'UL', 'OL', 'LI', 'BLOCKQUOTE', 'HR'])
    for (const text of hostile) {
      const host = draw(createElement(CommentText, { text, people: [{ username: 'bea.o', name: '<img src=x onerror="window.pwned = 1">' }] }))
      expect(window.pwned, text).toBeUndefined()
      for (const el of host.querySelectorAll('*')) {
        expect(allowed.has(el.tagName), `${el.tagName} from ${text}`).toBe(true)
        for (const a of el.attributes) expect(['class', 'title', 'href', 'target', 'rel', 'start', 'value'], `${a.name} from ${text}`).toContain(a.name)
        const href = el.getAttribute('href')
        if (href !== null) expect(href, text).toMatch(/^(https?:\/\/[^\s]+|mailto:[^\s]+)$/)
      }
    }
  })
  it('draws comments built to exhaust it in reasonable time', () => {
    const fill = (s: string) => s.repeat(Math.ceil(10000 / s.length)).slice(0, 10000)
    for (const text of ['>', '> ', '*a ', '*a', '[', '`', '@a ', '@', '- ', '1. a\n', '|', '\\\\a', '~~a', 'a\n\n', '> a\n- '].map(fill).concat(Array.from({ length: 140 }, (_, i) => ' '.repeat(i) + '- x').join('\n'))) {
      const t0 = performance.now()
      const host = draw(createElement(CommentText, { text }))
      expect(performance.now() - t0, text.slice(0, 20)).toBeLessThan(3000)
      expect(host.querySelector('.comment-text'), text.slice(0, 20)).not.toBeNull()
    }
  })
})

describe('mentions while writing', () => {
  it('finds the name being typed, inside marks too', () => {
    expect(mentionAt('**@Be', 5)).toEqual({ start: 2, q: 'be' })
    expect(mentionAt('hi @', 4)).toEqual({ start: 3, q: '' })
    expect(mentionAt('mail a@b', 8)).toBeNull()
    expect(mentionAt('https://x.org/@b', 16)).toBeNull()
  })
  it('sends the people still named', () => {
    const picked = new Map([['bea', 1], ['bea.o', 2], ['cy_', 3], ['dan', 4]])
    expect(namedIn('**@bea** _@cy__ and @bea.o.', picked)).toEqual([1, 2, 3])
    expect(namedIn('_@dan_ @beatrix', picked)).toEqual([4])
  })
})

describe('the comment box', () => {
  beforeEach(() => {
    vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener() {}, removeEventListener() {} }))
    vi.stubGlobal('fetch', () => Promise.reject(new Error('no server')))
  })
  afterEach(() => { vi.unstubAllGlobals() })
  const people = [{ id: 1, name: 'Bea Okafor', username: 'bea.o' }, { id: 2, name: 'Ben Ode', username: 'ben' }]
  const type = (el: HTMLTextAreaElement, text: string) => act(async () => {
    el.setRangeText(text, el.selectionStart, el.selectionEnd, 'end')
    el.dispatchEvent(new Event('input', { bubbles: true }))
  })
  const key = (el: Element, k: string, more: KeyboardEventInit = {}) => act(async () => { el.dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true, ...more })) })

  // focus puts the focus in the box and waits for its writing part.
  const focus = async (el: HTMLTextAreaElement, host: HTMLElement) => {
    await act(async () => el.focus())
    await vi.waitFor(async () => {
      await act(async () => {})
      expect(host.querySelector('[role=toolbar]')).not.toBeNull()
    })
  }

  it('shows its buttons only while one writes', async () => {
    const host = draw(createElement(CommentBox, { label: 'New comment', onSend: async () => {} }))
    const el = host.querySelector('textarea')!
    expect(host.querySelector('[role=toolbar]')).toBeNull()
    await focus(el, host)
    // It stays until the press that took the focus is done.
    await act(async () => el.blur())
    expect(host.querySelector('[role=toolbar]')).not.toBeNull()
    await act(async () => document.body.click())
    expect(host.querySelector('[role=toolbar]')).toBeNull()
    await type(el, 'x')
    expect(host.querySelector('[role=toolbar]')).not.toBeNull()
  })
  it('picks a person by keyboard and sends who is named', async () => {
    const onSend = vi.fn(async () => {})
    const host = draw(createElement(CommentBox, { label: 'New comment', find: (q: string) => people.filter((p) => p.username.startsWith(q)), onSend }))
    const el = host.querySelector('textarea')!
    await focus(el, host)
    await type(el, '**@b')
    const list = host.querySelector('[role=listbox]')!
    expect(list.querySelectorAll('[role=option]')).toHaveLength(2)
    expect(el.getAttribute('aria-controls')).toBe(list.id)
    await key(el, 'ArrowDown')
    const on = list.querySelector('[aria-selected=true]')!
    expect(on.textContent).toContain('Ben Ode')
    expect(el.getAttribute('aria-activedescendant')).toBe(on.id)
    await key(el, 'Enter')
    await vi.waitFor(() => expect(el.value).toBe('**@ben '))
    expect(host.querySelector('[role=listbox]')).toBeNull()
    await key(el, 'Enter', { ctrlKey: true })
    expect(onSend).toHaveBeenCalledWith('**@ben', [2])
    expect(el.value).toBe('')
  })
  it('picks no one found for a shorter name while the longer one is looked up', async () => {
    const late: ((found: typeof people) => void)[] = []
    const host = draw(createElement(CommentBox, { label: 'New comment', find: (q: string) => (q === 'b' ? people : new Promise<typeof people>((done) => late.push(done))), onSend: async () => {} }))
    const el = host.querySelector('textarea')!
    await focus(el, host)
    await type(el, '@b')
    await type(el, 'en')
    await key(el, 'Enter')
    expect(el.value).toBe('@ben')
    await act(async () => late[0]([people[1]]))
    await key(el, 'Enter')
    await vi.waitFor(() => expect(el.value).toBe('@ben '))
  })
  it('goes on with a list on Enter, and formats with the keys', async () => {
    const host = draw(createElement(CommentBox, { label: 'New comment', onSend: async () => {} }))
    const el = host.querySelector('textarea')!
    await focus(el, host)
    await type(el, '- one')
    await key(el, 'Enter')
    expect(el.value).toBe('- one\n- ')
    await key(el, 'Enter')
    expect(el.value).toBe('- one\n')
    await key(el, 'b', { ctrlKey: true })
    expect(el.value).toBe('- one\n****')
  })
  it('keeps the text when sending fails, and says so', async () => {
    const host = draw(createElement(CommentBox, { label: 'New comment', onSend: async () => { throw new Error('no') } }))
    const el = host.querySelector('textarea')!
    await type(el, 'kept')
    await key(el, 'Enter', { metaKey: true })
    expect(el.value).toBe('kept')
    expect(host.querySelector('[role=alert]')).not.toBeNull()
  })
})

it('keeps what was typed while the comment went', async () => {
  let posted = () => {}
  const host = draw(createElement(CommentBox, { label: 'New comment', onSend: () => new Promise<void>((done) => { posted = done }) }))
  const box = host.querySelector('textarea')!
  const write = (v: string) => act(async () => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(box, v)
    box.dispatchEvent(new Event('input', { bubbles: true }))
  })
  await write('First.')
  await act(async () => host.querySelector('form')!.requestSubmit())
  await write('First. And then')
  await act(async () => posted())
  expect(box.value).toBe(' And then')
})
