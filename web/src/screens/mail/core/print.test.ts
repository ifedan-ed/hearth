import { describe, expect, it } from 'vitest'
import { printDocument } from './print'
import type { Email } from './types'

const email = (over: Partial<Email>): Email => ({
  acct: 'a', id: '1', threadId: 't', mailboxIds: {}, keywords: {}, from: [{ name: 'Ann <A>', email: 'ann@x.example' }],
  to: [{ name: null, email: 'dan@x.example' }], subject: 'Plan', receivedAt: '2026-11-23T10:00:00Z', preview: '', hasAttachment: false, size: 1, ...over,
})

describe('print', () => {
  it('a clean page: subject, headers, bodies, attachment names; nothing unescaped', () => {
    const doc = printDocument('Plan <b>', [
      { email: email({ attachments: [{ partId: '2', blobId: 'b', name: 'budget.xlsx', type: 'application/x', size: 9, disposition: 'attachment', cid: null }, { partId: '3', blobId: 'c', name: 'logo.png', type: 'image/png', size: 9, disposition: 'inline', cid: '<logo>' }] }), body: '<p>First</p>' },
      { email: email({ id: '2' }), body: '<p>Second</p>' },
    ])
    expect(doc.title).toBe('Plan <b>')
    expect(doc.body).toContain('<h1>Plan &lt;b&gt;</h1>')
    expect(doc.body).toContain('<th>From</th><td>Ann &lt;A&gt; &lt;ann@x.example&gt;</td>')
    expect(doc.body.indexOf('First')).toBeLessThan(doc.body.indexOf('Second'))
    expect(doc.body).toContain('<p class="files">budget.xlsx</p>')
    expect(doc.body).not.toContain('logo.png')
  })
})
