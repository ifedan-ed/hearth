import { afterEach, describe, expect, it, vi } from 'vitest'
import { attachedFiles, collapseQuotes, fillFrame, frameStyle, holdStyles, htmlText, looksLikeHtml, pictureBlob, prepareHtml, prepareText, styleText, toFragment } from './html'

const theme = { text: '#111', muted: '#666', link: '#06c', border: '#ccc', font: 'sans-serif' }

describe('HTML preparation', () => {
  it('removes scripts, handlers, forms and frames', () => {
    const { html } = prepareHtml('<p onclick="x()">Hi</p><script>alert(1)</script><form><input></form><iframe src="https://e.vil"></iframe><img src=x onerror="alert(1)">')
    expect(html).toContain('<p>Hi</p>')
    expect(html).not.toMatch(/script|onclick|onerror|<form|<input|<iframe/)
  })
  it('drops javascript: links and opens others in a new tab', () => {
    const { html } = prepareHtml('<a href="javascript:alert(1)">a</a><a href="https://x.org">b</a>')
    expect(html).not.toContain('javascript:')
    expect(html).toContain('target="_blank"')
    expect(html).toContain('rel="noopener noreferrer"')
  })
  it('flags remote content and keeps styles', () => {
    const out = prepareHtml('<style>p{color:red}</style><img src="https://t.example/pixel.gif"><p>x</p>')
    expect(out.hasRemote).toBe(true)
    expect(out.designed).toBe(true)
    expect(out.html).toContain('<style>')
    // Not even asked for until the reader shows images.
    expect(out.html).not.toContain('pixel.gif')
    expect(prepareHtml('<img src="https://t.example/pixel.gif">', {}, true).html).toContain('pixel.gif')
  })
  it('flags remote CSS backgrounds', () => {
    expect(prepareHtml('<div style="background:url(https://t.example/a.png)">x</div>').hasRemote).toBe(true)
    expect(prepareHtml('<p>plain</p>').hasRemote).toBe(false)
  })
  it('swaps cid: images for object URLs and drops unknown ones', () => {
    const { html } = prepareHtml('<img src="cid:logo@x"><img src="cid:missing">', { 'logo@x': 'blob:https://cloud/1' })
    expect(html).toContain('src="blob:https://cloud/1"')
    expect(html).not.toContain('cid:missing')
  })
  it('refuses SVG data URIs', () => {
    const { html } = prepareHtml('<img src="data:image/svg+xml;base64,PHN2Zz4=">')
    expect(html).not.toContain('svg+xml')
  })
})

describe('plain text', () => {
  it('escapes, links and quotes', () => {
    const { html } = prepareText('Hi <b>\nsee https://x.org/a.\n> quoted\n>> deeper\nme@x.org')
    expect(html).toContain('&lt;b&gt;')
    expect(html).toContain('<a href="https://x.org/a"')
    expect(html).toContain('<a href="mailto:me@x.org">')
    expect(html.match(/<blockquote/g)?.length).toBe(2)
  })
  it('takes a link out of its brackets or quotes', () => {
    for (const around of ['<https://x.org/a?b=1&c=2>', '"https://x.org/a?b=1&c=2"', "'https://x.org/a?b=1&c=2',"]) {
      const { html } = prepareText(`Reset: ${around}`)
      expect(html).toContain('<a href="https://x.org/a?b=1&amp;c=2" target="_blank" rel="noopener noreferrer">https://x.org/a?b=1&amp;c=2</a>')
    }
    expect(prepareText("https://x.org/O'Neil").html).toContain("https://x.org/O'Neil\"")
    expect(prepareText('<ann@x.org> ...bob@x.org').html).toContain('&lt;<a href="mailto:ann@x.org">ann@x.org</a>&gt; ...<a href="mailto:bob@x.org">')
  })
  it('reads one very long line at once', () => {
    const start = performance.now()
    prepareText('a.'.repeat(100_000))
    prepareHtml(`<p style="x:url(${' '.repeat(100_000)}">x</p>`)
    expect(performance.now() - start).toBeLessThan(2_000)
  })
})

describe('quote folding', () => {
  it('folds quoted history after new text', () => {
    const out = collapseQuotes('<p>Thanks!</p><blockquote type="cite"><p>old</p></blockquote>')
    expect(out).toContain('<details class="tq">')
  })
  it('leaves a message that is only a quote', () => {
    expect(collapseQuotes('<blockquote type="cite"><p>old</p></blockquote>')).not.toContain('details')
  })
})

describe('frame', () => {
  it('puts designed mail on white and simple mail in theme colours', () => {
    expect(frameStyle(prepareHtml('<table><tr><td>x</td></tr></table>'), theme)).toContain('background:#fff')
    expect(frameStyle(prepareHtml('<p>x</p>'), theme)).toContain('color:#111;background:transparent')
  })
  it('fills a document with nodes, never a script', () => {
    const doc = document.implementation.createHTMLDocument('')
    fillFrame(doc, prepareHtml('<p>Hi</p><script>alert(1)</script>'), theme)
    expect(doc.body.innerHTML).toBe('<p>Hi</p>')
    expect(doc.getElementById('hearth-style')?.textContent).toContain('font:15px')
  })
  it('holds inline styles until the frame: never a style attribute before, every one inside', () => {
    // Safari's engine reports each style attribute made under Hearth's page
    // policy (in DOMPurify's parsing too), so none may exist until the
    // nodes are in the frame, whose policy allows them.
    const body = prepareHtml('<div style="font-family:Georgia"><h1 style="color:#123">News</h1><p>Plain</p></div>')
    expect(body.html).not.toMatch(/\sstyle=/)
    expect(body.designed).toBe(true)
    const doc = document.implementation.createHTMLDocument('')
    fillFrame(doc, body, theme)
    expect(doc.querySelector('h1')!.getAttribute('style')).toBe('color:#123')
    expect(doc.querySelector('div')!.getAttribute('style')).toBe('font-family:Georgia')
    expect(doc.body.querySelector('[hearth-style]')).toBeNull()
  })
  it('reads the text out of HTML', () => {
    expect(htmlText('<p>One</p><script>x</script><p>Two</p>')).toContain('One')
  })
  it('holds inline styles for the composer: renamed in tags, never in text, still sanitised', () => {
    expect(holdStyles('<p style="color:red">a style="x" b</p><img STYLE = "w" src="x">')).toBe('<p hearth-style="color:red">a style="x" b</p><img hearth-style = "w" src="x">')
    const div = document.createElement('div')
    div.append(toFragment('<p style="color:#c00" onclick="x()">Hi<script>alert(1)</script></p>'))
    const p = div.querySelector('p')!
    expect(p.hasAttribute('style')).toBe(false)
    expect(styleText(p)).toBe('color:#c00')
    expect(div.innerHTML).not.toMatch(/onclick|script/)
  })
  it('shows a picture whose address is percent-encoded', () => {
    expect(prepareHtml('<img src="cid:logo%40mail">', { 'logo@mail': 'blob:x' }).html).toContain('src="blob:x"')
  })
  it('lists as files what the text does not show', () => {
    const part = (name: string | null, type: string, disposition: string, cid: string | null) => ({ partId: name, blobId: `b${name}`, name, type, size: 1, disposition, cid })
    const files = [part('logo.png', 'image/png', 'inline', '<logo@mail>'), part('photo.jpg', 'image/jpeg', 'inline', 'photo@mail'), part('invoice.pdf', 'application/pdf', 'inline', 'invoice@mail'), part(null, 'text/calendar', '', null)]
    const names = (value: string, type: string) => attachedFiles({ attachments: files, htmlBody: [part('1', type, '', null)], textBody: [part('1', type, '', null)], bodyValues: { 1: { value } } } as never).map((p) => p.name)
    expect(names('<p>Hello<img src="cid:logo%40mail"></p>', 'text/html')).toEqual(['photo.jpg', 'invoice.pdf'])
    // A phone's photo sent with plain words: nothing else would show it.
    expect(names('Hello', 'text/plain')).toEqual(['logo.png', 'photo.jpg', 'invoice.pdf'])
  })
})

describe('a long message of nothing but openings', () => {
  it('is read in no time', () => {
    const start = performance.now()
    expect(looksLikeHtml('x' + '<html '.repeat(50_000))).toBe(false)
    expect(holdStyles('<a '.repeat(100_000))).toBe('<a '.repeat(100_000))
    expect(performance.now() - start).toBeLessThan(1000)
    expect(looksLikeHtml('See <html ><html lang="en"><p>x</p></html>')).toBe(true)
    expect(holdStyles('<p style="color:red">x</p> <b style="')).toBe('<p hearth-style="color:red">x</p> <b style="')
  })
})

describe('a picture fetched for the message', () => {
  afterEach(() => vi.unstubAllGlobals())
  it('is never the error that came in its place', async () => {
    vi.stubGlobal('fetch', async () => new Response('{"error":"restarting"}', { status: 503 }))
    await expect(pictureBlob('/api/v1/mail/signature-pictures/1')).rejects.toThrow('could not be loaded')
  })
})
