import { describe, expect, it } from 'vitest'
import { newMessageHtml, pickIdentity, replyDraft } from './compose'
import type { Signature } from './api'
import { pickSignature, serverSignatureHtml } from './signatures'
import type { Email, Identity } from './types'

const main: Identity = { id: 'i1', name: 'Dan', email: 'dan@x.org', replyTo: null, textSignature: 'Dan\nx.org' }
const alias: Identity = { id: 'i2', name: 'Sales', email: 'sales@x.org', replyTo: null, htmlSignature: '<b>Sales team</b>' }
const plain: Identity = { id: 'i3', name: '', email: 'other@x.org', replyTo: null }

const mail = (to: string): Email => ({
  acct: 'a1', id: 'e1', threadId: 't1', mailboxIds: {}, keywords: {}, preview: '', hasAttachment: false, size: 1,
  from: [{ name: 'Ann', email: 'ann@y.org' }], to: [{ name: null, email: to }], subject: 'Hi', receivedAt: '2026-11-20T10:00:00Z',
})

describe('identities', () => {
  it('answers from the address the mail was sent to', () => {
    expect(pickIdentity([main, alias], mail('SALES@x.org'), 'dan@x.org')?.id).toBe('i2')
  })
  it('follows up one\'s own message from the address it went from', () => {
    const sent = { ...mail('ann@y.org'), from: [{ name: 'Sales', email: 'sales@x.org' }] }
    expect(pickIdentity([main, alias], sent, 'dan@x.org')?.id).toBe('i2')
  })
  it('falls back to the account address, then the first identity', () => {
    expect(pickIdentity([alias, main], mail('nobody@x.org'), 'dan@x.org')?.id).toBe('i1')
    expect(pickIdentity([alias, main], null, 'someone@else')?.id).toBe('i2')
    expect(pickIdentity([], null, 'x')).toBeNull()
  })
})

describe('signatures', () => {
  const list: Signature[] = [
    { account: 1, email: 'dan@x.org', html: '<p>Dan</p>', onNew: true, onReply: false, position: 'above' },
    { account: 1, email: 'sales@x.org', html: '<p><b>Sales team</b></p>', onNew: true, onReply: true, position: 'below' },
    { account: 1, email: 'gone@x.org', html: '', onNew: true, onReply: true, position: 'above' },
  ]
  it('picks the address\'s signature for the kind of message', () => {
    expect(pickSignature(list, '1', 'DAN@x.org', 'new')?.html).toBe('<p>Dan</p>')
    expect(pickSignature(list, '1', 'dan@x.org', 'reply')).toBeNull()
    expect(pickSignature(list, '2', 'dan@x.org', 'new')).toBeNull()
    // Removed (empty) is none, and so is an address with no row.
    expect(pickSignature(list, '1', 'gone@x.org', 'new')).toBeNull()
    expect(pickSignature(list, '1', 'other@x.org', 'new')).toBeNull()
  })
  it('a server\'s text signature is escaped and keeps its lines', () => {
    expect(serverSignatureHtml(main)).toBe('<p>Dan<br>x.org</p>')
    expect(serverSignatureHtml({ textSignature: '<script>' })).toContain('&lt;script&gt;')
    expect(serverSignatureHtml(alias)).toBe('<b>Sales team</b>')
    expect(serverSignatureHtml(plain)).toBe('')
  })
  it('a reply puts the signature above the quote, or below it', () => {
    const above = replyDraft('reply', mail('dan@x.org'), 'Old text', main, ['dan@x.org'], { html: '<p>Dan</p>', position: 'above' })
    expect(above.html.indexOf('hearth-signature')).toBeLessThan(above.html.indexOf('hearth-quote'))
    expect(above.kind).toBe('reply')
    const below = replyDraft('reply', mail('dan@x.org'), 'Old text', main, ['dan@x.org'], { html: '<p>Dan</p>', position: 'below' })
    expect(below.html.indexOf('hearth-signature')).toBeGreaterThan(below.html.indexOf('hearth-quote'))
    expect(replyDraft('reply', mail('dan@x.org'), 'Old', main, [], null).html).not.toContain('hearth-signature')
  })
  it('an answer starts with a line to type on and one blank line, above the signature and the quote', () => {
    const sig = { html: '<p>Dan</p>', position: 'above' as const }
    for (const kind of ['reply', 'replyAll', 'forward'] as const) {
      expect(replyDraft(kind, mail('dan@x.org'), 'Old', main, [], null).html).toMatch(/^<p><\/p><p><\/p><div class="hearth-quote">/)
      expect(replyDraft(kind, mail('dan@x.org'), 'Old', main, [], sig).html).toMatch(/^<p><\/p><p><\/p><div class="hearth-signature">/)
      expect(replyDraft(kind, mail('dan@x.org'), 'Old', main, [], { ...sig, position: 'below' }).html).toMatch(/^<p><\/p><p><\/p><div class="hearth-quote">/)
    }
  })
  it('new mail has a line to type on, then the signature', () => {
    expect(newMessageHtml({ html: '<p>Dan</p>', position: 'above' })).toBe('<p></p><div class="hearth-signature"><p>Dan</p></div>')
    expect(newMessageHtml(null)).toBe('<p></p>')
  })
  it('forwarded attachments remember their account', () => {
    const m = { ...mail('dan@x.org'), attachments: [{ partId: '2', blobId: 'b2', size: 3, name: 'a.pdf', type: 'application/pdf', disposition: 'attachment', cid: null }] }
    expect(replyDraft('forward', m, '', main, []).attachments[0].acct).toBe('a1')
  })
})
