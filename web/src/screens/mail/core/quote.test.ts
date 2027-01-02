import { describe, expect, it } from 'vitest'
import { bodyTextOf, composer, editDraft, quoteBodyOf } from './composer'
import { replyDraft } from './compose'
import { collapseQuotes, htmlText, looksLikeHtml, quoteHtml } from './html'
import type { Email } from './types'

// A marketing message whose HTML arrives labelled text/plain (the shape
// of the report: a whole document with a <style> and a web picture).
const DOCUMENT = '<!DOCTYPE html><html><head><style>* { box-sizing: border-box; } body { margin: 0; }</style><title>News</title></head>'
  + '<body><div data-block="image"><div style="padding:16px 32px;text-align:center">'
  + '<img src="https://d1.cloudfront.example/logo.png" alt="Logo" width="120" height="40"></div></div>'
  + '<p>We are sorry: please ignore our email from Friday.</p><script>alert(1)</script></body></html>'

function mail(parts: { type: string, value: string }[], textIndex: number[], htmlIndex: number[]): Email {
  const bodyParts = parts.map((p, i) => ({ partId: String(i + 1), type: p.type, size: p.value.length, blobId: null, name: null, disposition: null, cid: null }))
  return {
    acct: 'a1', id: 'e1', threadId: 't1', mailboxIds: { inbox: true }, keywords: {}, preview: 'preview text', hasAttachment: false, size: 1,
    from: [{ name: 'Sender', email: 'news@sender.example' }], to: [{ name: 'Me', email: 'me@x.org' }],
    subject: 'Sorry', receivedAt: '2026-12-07T08:08:00Z', messageId: ['m1@x'],
    textBody: textIndex.map((i) => bodyParts[i]), htmlBody: htmlIndex.map((i) => bodyParts[i]),
    bodyValues: Object.fromEntries(parts.map((p, i) => [String(i + 1), { value: p.value }])),
  } as unknown as Email
}

const quoteOf = (html: string) => {
  const holder = document.createElement('div')
  holder.innerHTML = html
  return holder
}

describe('quoting the message answered', () => {
  it('reads HTML sent as text/plain as HTML', () => {
    expect(looksLikeHtml(DOCUMENT)).toBe(true)
    expect(looksLikeHtml('  \n<html lang="en"><body>x</body></html>')).toBe(true)
    expect(looksLikeHtml('Hello,\nuse <b> for bold, and a < b.')).toBe(false)
    expect(looksLikeHtml('')).toBe(false)
  })

  it('quotes HTML-in-text/plain formatted, without its styles, title or scripts', () => {
    // JMAP lists the only part under both textBody and htmlBody.
    const e = mail([{ type: 'text/plain', value: DOCUMENT }], [0], [0])
    const quote = quoteBodyOf(e)
    expect(quote).not.toMatch(/<!DOCTYPE|&lt;|box-sizing|<style|<title|News|<script|alert/i)
    const root = quoteOf(quote)
    const img = root.querySelector('img')
    expect(img?.getAttribute('src')).toBe('https://d1.cloudfront.example/logo.png')
    expect(img?.getAttribute('width')).toBe('120')
    expect(root.textContent).toContain('please ignore our email from Friday')
    // The reader's and the signature finder's text is the words, not markup.
    expect(bodyTextOf(e)).not.toContain('<')
    expect(bodyTextOf(e)).toContain('please ignore our email')
  })

  it('prefers the HTML part of multipart/alternative over its text', () => {
    const e = mail([{ type: 'text/plain', value: 'Plain version' }, { type: 'text/html', value: '<p>Rich <b>version</b></p><img src="cid:logo"><img src="data:image/svg+xml,<svg/>">' }], [0], [1])
    const quote = quoteBodyOf(e)
    expect(quote).toContain('<b>version</b>')
    expect(quote).not.toContain('Plain version')
    // A cid: picture has no part to point at; an SVG data: picture could carry script.
    expect(quote).not.toMatch(/<img/)
  })

  it('keeps plain text plain: escaped, with its line breaks', () => {
    const e = mail([{ type: 'text/plain', value: 'Hi <you>,\nline two\n\nNew paragraph' }], [0], [0])
    expect(quoteBodyOf(e)).toBe('<p>Hi &lt;you&gt;,<br>line two</p><p>New paragraph</p>')
  })

  it('reply and forward both carry the formatted quote', () => {
    const e = mail([{ type: 'text/plain', value: DOCUMENT }], [0], [0])
    for (const kind of ['reply', 'forward'] as const) {
      const d = replyDraft(kind, e, quoteBodyOf(e), null, ['me@x.org'])
      const quote = quoteOf(d.html).querySelector('.hearth-quote')!
      expect(quote.querySelector('img')).not.toBeNull()
      expect(quote.textContent).not.toContain('<!DOCTYPE')
    }
  })

  it('keeps inline styles held for the editor and turns //host pictures into https', () => {
    const out = quoteHtml('<p style="color:red">x</p><img src="//cdn.example/a.png">')
    expect(out).toContain('hearth-style="color:red"')
    expect(out).toContain('src="https://cdn.example/a.png"')
  })

  it('reads text without a newsletter\'s styles, and folds quotes keeping them', () => {
    expect(htmlText(DOCUMENT)).not.toMatch(/box-sizing|News/)
    const folded = collapseQuotes('<style>p { color: red; }</style><p>New</p><blockquote type="cite"><p>old</p></blockquote>')
    expect(folded.startsWith('<style>p { color: red; }</style>')).toBe(true)
    expect(folded).toContain('<details class="tq">')
  })

  it('shows an inline picture by its part, and leaves out one without', () => {
    const out = quoteHtml('<img src="cid:logo@x"><img src="cid:gone@x">', { 'logo@x': 'blob:http://h/1' })
    expect(out).toBe('<img src="blob:http://h/1">')
  })
})

describe('a draft written in another mail program', () => {
  it('of plain text keeps its lines and addresses', async () => {
    await editDraft(mail([{ type: 'text/plain', value: 'Dear Bob,\nwrite to <ann@example.org>.\n\nAnn' }], [0], [0]))
    expect(composer.draft.html).toBe('<p>Dear Bob,<br>write to &lt;ann@example.org&gt;.</p><p>Ann</p>')
  })

  it('in several parts keeps them all', async () => {
    await editDraft(mail([{ type: 'text/html', value: '<p>Before the picture</p>' }, { type: 'text/html', value: '<p>After it</p>' }], [], [0, 1]))
    expect(composer.draft.html).toBe('<p>Before the picture</p><p>After it</p>')
  })
})
