import { describe, expect, it } from 'vitest'
import { emptyDraft, linksBlock, replyDraft, toEmailCreate } from './compose'
import type { Email, Identity } from './types'

const me: Identity = { id: 'i1', name: 'Me', email: 'me@x.org', replyTo: null }

const original: Email = {
  acct: 'a1', id: 'e1', threadId: 't1', mailboxIds: { inbox: true }, keywords: {}, preview: '', hasAttachment: true, size: 1,
  from: [{ name: 'Ann', email: 'ann@x.org' }],
  to: [{ name: 'Me', email: 'me@x.org' }, { name: 'Bob', email: 'bob@x.org' }],
  cc: [{ name: null, email: 'cy@x.org' }, { name: 'Me again', email: 'ME@x.org' }],
  subject: 'Re: Plans', receivedAt: '2026-11-20T10:00:00Z',
  messageId: ['m1@x'], references: ['m0@x'],
  attachments: [
    { partId: '3', blobId: 'b3', size: 10, name: 'a.pdf', type: 'application/pdf', disposition: 'attachment', cid: null },
    { partId: '4', blobId: 'b4', size: 5, name: 'logo.png', type: 'image/png', disposition: 'inline', cid: 'logo' },
  ],
  htmlBody: [{ partId: '2', blobId: null, size: 30, name: null, type: 'text/html', disposition: null, cid: null }],
  bodyValues: { 2: { value: '<p>Plans <img src="cid:logo"></p>' } },
}

describe('outgoing email', () => {
  it('builds text and HTML parts, attachments and threading headers', () => {
    const draft = emptyDraft('a1', me)
    draft.to = [{ name: 'Ann', email: 'ann@x.org' }]
    draft.subject = 'Hello'
    draft.html = '<p>Hi</p>'
    draft.text = 'Hi'
    draft.inReplyTo = ['m1@x']
    draft.references = ['m0@x', 'm1@x']
    draft.attachments = [
      { key: 'a', name: 'a.pdf', type: 'application/pdf', size: 10, blobId: 'b1', mode: 'attach', state: 'ready' },
      { key: 'b', name: 'big.mov', type: 'video/quicktime', size: 30 * 1024 * 1024, link: 'https://cloud/s/abc', mode: 'link', state: 'ready' },
    ]
    const email = toEmailCreate(draft, me, 'drafts', { $draft: true }) as Record<string, any>
    expect(email.mailboxIds).toEqual({ drafts: true })
    expect(email.keywords).toEqual({ $seen: true, $draft: true })
    expect(email.from).toEqual([{ name: 'Me', email: 'me@x.org' }])
    expect(email.attachments).toEqual([{ blobId: 'b1', type: 'application/pdf', name: 'a.pdf', disposition: 'attachment' }])
    expect(email.bodyValues.html.value).toContain('https://cloud/s/abc')
    expect(email.bodyValues.text.value).toContain('big.mov (30 MB): https://cloud/s/abc')
    expect(email.inReplyTo).toEqual(['m1@x'])
    expect(email.references).toEqual(['m0@x', 'm1@x'])
    expect(email.cc).toBeUndefined()
  })
  it('sends pictures in the text as inline parts by their Content-ID', () => {
    const draft = emptyDraft('a1', me)
    draft.html = '<p>See <img src="blob:http://h/1" alt="plan"> and <img src="https://example.org/x.png" alt=""></p>'
    draft.attachments = [
      { key: 'p', name: 'plan.png', type: 'image/png', size: 9, blobId: 'bp', mode: 'attach', state: 'ready', cid: 'c1@hearth', src: 'blob:http://h/1' },
      // A picture since deleted from the text is not sent.
      { key: 'q', name: 'old.png', type: 'image/png', size: 9, blobId: 'bq', mode: 'attach', state: 'ready', cid: 'c2@hearth', src: 'blob:http://h/2' },
    ]
    const email = toEmailCreate(draft, me, 'drafts') as Record<string, any>
    expect(email.bodyValues.html.value).toContain('src="cid:c1@hearth"')
    expect(email.bodyValues.html.value).not.toContain('blob:')
    // A picture on the web stays as it is.
    expect(email.bodyValues.html.value).toContain('https://example.org/x.png')
    expect(email.bodyValues.html.value).toContain('<meta charset="utf-8">')
    expect(email.attachments).toEqual([{ blobId: 'bp', type: 'image/png', name: 'plan.png', disposition: 'inline', cid: 'c1@hearth' }])
  })
  it('escapes names in the links block', () => {
    const block = linksBlock([{ key: 'k', name: '<x>.txt', type: 't', size: 1, link: 'https://c/s/1', mode: 'link', state: 'ready' }])
    expect(block.html).toContain('&lt;x&gt;.txt')
  })
})

describe('replies', () => {
  it('reply goes to the sender with Re: and threading', () => {
    const d = replyDraft('reply', original, 'Old text', me, ['me@x.org'])
    expect(d.to).toEqual([{ name: 'Ann', email: 'ann@x.org' }])
    expect(d.subject).toBe('Re: Plans')
    expect(d.inReplyTo).toEqual(['m1@x'])
    expect(d.references).toEqual(['m0@x', 'm1@x'])
    expect(d.html).toContain('<blockquote type="cite">')
    expect(d.html).toContain('<div class="hearth-quote">')
  })
  it('reply all adds everyone except me, without duplicates', () => {
    const d = replyDraft('replyAll', original, '', me, ['me@x.org'])
    expect(d.to.map((a) => a.email)).toEqual(['ann@x.org', 'bob@x.org'])
    expect(d.cc.map((a) => a.email)).toEqual(['cy@x.org'])
  })
  it('replying to my own sent message goes to its recipients, not to me', () => {
    const mine = { ...original, from: [{ name: 'Me', email: 'me@x.org' }], replyTo: null }
    expect(replyDraft('reply', mine, '', me, ['me@x.org']).to.map((a) => a.email)).toEqual(['bob@x.org'])
    const note = { ...mine, to: [{ name: 'Me', email: 'me@x.org' }], cc: [] }
    expect(replyDraft('reply', note, '', me, ['me@x.org']).to.map((a) => a.email)).toEqual(['me@x.org'])
  })
  it('forward keeps the PDF and excludes the inline logo with a Content-ID', () => {
    const d = replyDraft('forward', original, 'Body', me, ['me@x.org'])
    expect(d.subject).toBe('Fwd: Plans')
    expect(d.to).toEqual([])
    expect(d.attachments.map((a) => a.blobId)).toEqual(['b3'])
    expect(d.html).toContain('Forwarded message')
  })
  it.each([null, ''])('forwards an inline picture with Content-ID %j as a file', (cid) => {
    const picture = { partId: '5', blobId: 'b5', size: 12, name: 'plan.png', type: 'image/png', disposition: 'inline', cid }
    const message = { ...original, attachments: [...(original.attachments ?? []), picture] }
    const draft = replyDraft('forward', message, 'Body', me, ['me@x.org'])
    expect(draft.attachments.map((a) => a.blobId)).toEqual(['b3', 'b5'])
    expect(draft.attachments[1]).toMatchObject({ acct: original.acct, mode: 'attach', state: 'ready' })
    expect(toEmailCreate(draft, me, 'drafts').attachments).toEqual([
      { blobId: 'b3', name: 'a.pdf', type: 'application/pdf', disposition: 'attachment' },
      { blobId: 'b5', name: 'plan.png', type: 'image/png', disposition: 'attachment' },
    ])
  })
  it('keeps inline documents with content IDs when forwarding', () => {
    const message = { ...original, attachments: [{ partId: '2', blobId: 'paper', name: 'report.pdf', type: 'application/pdf', size: 12, disposition: 'inline', cid: 'doc' }] }
    const d = replyDraft('forward', message, 'Body', me, ['me@x.org'])
    expect(d.attachments.map((a) => a.blobId)).toEqual(['paper'])
  })
})
