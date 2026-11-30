import { describe, expect, it } from 'vitest'
import { handlerUrl, parseMailto } from './mailto'

describe('mailto links', () => {
  it('reads recipients, cc, bcc, subject and body (RFC 6068)', () => {
    const m = parseMailto('mailto:ann@x.org,bob@y.org?cc=c%40z.org&bcc=d@z.org&subject=Hi%20there&body=Line%201%0D%0ALine%202')!
    expect(m.to.map((a) => a.email)).toEqual(['ann@x.org', 'bob@y.org'])
    expect(m.cc.map((a) => a.email)).toEqual(['c@z.org'])
    expect(m.bcc.map((a) => a.email)).toEqual(['d@z.org'])
    expect(m.subject).toBe('Hi there')
    expect(m.body).toBe('Line 1\nLine 2')
  })
  it('takes to= as well, without duplicates, case-insensitive keys', () => {
    const m = parseMailto('MAILTO:?To=ann@x.org&to=ANN@x.org,bob@y.org&SUBJECT=a')!
    expect(m.to.map((a) => a.email)).toEqual(['ann@x.org', 'bob@y.org'])
    expect(m.subject).toBe('a')
  })
  it('keeps a plus sign and survives a broken escape', () => {
    const m = parseMailto('mailto:ann+news@x.org?subject=50%+off+now')!
    expect(m.to[0].email).toBe('ann+news@x.org')
    expect(m.subject).toBe('50%+off+now')
  })
  it('only takes mailto links', () => {
    expect(parseMailto('https://example.org')).toBeNull()
  })
  it('builds the handler URL with the %s placeholder', () => {
    expect(handlerUrl('https://cloud.x/apps/tidings/')).toBe('https://cloud.x/apps/tidings/?mailto=%s')
  })
})
