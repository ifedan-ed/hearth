// mailto: links as they are found in the wild: RFC 6068's own examples,
// newsletters' List-Unsubscribe, "share by mail" buttons, support pages,
// mail programs' exports and hand-written links with their faults. Each
// row is the link and what the composer must get from it; a field left
// out of a row must come out empty.
import { describe, expect, it } from 'vitest'
import { handlerUrl, linkFromQuery, parseMailto, percentDecode } from './mailto'

type Want = { to?: string[], cc?: string[], bcc?: string[], subject?: string, body?: string, inReplyTo?: string[], names?: Record<string, string> }

const cases: [string, string, Want][] = [
  // RFC 6068, section 6.
  ['RFC: one address', 'mailto:chris@example.com', { to: ['chris@example.com'] }],
  ['RFC: subject', 'mailto:infobot@example.com?subject=current-issue', { to: ['infobot@example.com'], subject: 'current-issue' }],
  ['RFC: body', 'mailto:infobot@example.com?body=send%20current-issue', { to: ['infobot@example.com'], body: 'send current-issue' }],
  ['RFC: body with a line break', 'mailto:infobot@example.com?body=send%20current-issue%0D%0Asend%20index',
    { to: ['infobot@example.com'], body: 'send current-issue\nsend index' }],
  ['RFC: in-reply-to', 'mailto:list@example.org?In-Reply-To=%3C3469A91.D10AF4C@example.com%3E',
    { to: ['list@example.org'], inReplyTo: ['3469A91.D10AF4C@example.com'] }],
  ['RFC: to and cc', 'mailto:joe@example.com?cc=bob@example.com&body=hello', { to: ['joe@example.com'], cc: ['bob@example.com'], body: 'hello' }],
  ['RFC: addresses only in to=', 'mailto:?to=joe@example.com&cc=bob@example.com&body=hello', { to: ['joe@example.com'], cc: ['bob@example.com'], body: 'hello' }],
  ['RFC: several to= merged', 'mailto:?to=joe@example.com&to=bob@example.com', { to: ['joe@example.com', 'bob@example.com'] }],
  ['RFC: encoded "%", "?" and "&"', 'mailto:gorby%25kremvax@example.com?body=Is%20it%3F%20Yes%20%26%20no',
    { to: ['gorby%kremvax@example.com'], body: 'Is it? Yes & no' }],
  ['RFC: "+" in the local part', 'mailto:user+tag@example.org', { to: ['user+tag@example.org'] }],
  ['RFC: non-ASCII subject', 'mailto:user@example.org?subject=caf%C3%A9', { to: ['user@example.org'], subject: 'café' }],
  ['RFC: non-ASCII address', 'mailto:%E7%94%A8%E6%88%B7@%E4%BE%8B%E5%AD%90.%E5%B9%BF%E5%91%8A', { to: ['用户@例子.广告'] }],

  // Several recipients in the path, the way share and support links write them.
  ['three in the path', 'mailto:ann@x.org,bob@y.org,cy@z.org', { to: ['ann@x.org', 'bob@y.org', 'cy@z.org'] }],
  ['path commas percent-encoded', 'mailto:ann%40x.org%2Cbob%40y.org', { to: ['ann@x.org', 'bob@y.org'] }],
  ['Outlook semicolons and spaces', 'mailto:ann@x.org;%20bob@y.org?cc=cy@z.org;%20dee@z.org', { to: ['ann@x.org', 'bob@y.org'], cc: ['cy@z.org', 'dee@z.org'] }],
  ['names in angle brackets', 'mailto:%22Doe%2C%20Jane%22%20%3Cjane@x.org%3E,Bob%20%3Cbob@y.org%3E',
    { to: ['jane@x.org', 'bob@y.org'], names: { 'jane@x.org': 'Doe, Jane', 'bob@y.org': 'Bob' } }],
  ['duplicates across fields once', 'mailto:ann@x.org?to=ANN@x.org&cc=ann@x.org,bob@y.org&bcc=Bob@Y.org,cy@z.org',
    { to: ['ann@x.org'], cc: ['bob@y.org'], bcc: ['cy@z.org'] }],

  // Header names in any case; every field at once.
  ['mixed-case scheme and headers', 'MailTo:sales@x.org?SUBJECT=Quote&Cc=a@x.org&BCC=b@x.org&Body=Hi',
    { to: ['sales@x.org'], cc: ['a@x.org'], bcc: ['b@x.org'], subject: 'Quote', body: 'Hi' }],
  ['the first subject stands, bodies join', 'mailto:a@x.org?subject=One&subject=Two&body=First&body=Second',
    { to: ['a@x.org'], subject: 'One', body: 'First\nSecond' }],

  // Newsletters' List-Unsubscribe and mailing-list commands.
  ['List-Unsubscribe', 'mailto:unsubscribe-q7f3k2@bounce.news.example.com?subject=unsubscribe&body=unsubscribe%20me%3A%20q7f3k2',
    { to: ['unsubscribe-q7f3k2@bounce.news.example.com'], subject: 'unsubscribe', body: 'unsubscribe me: q7f3k2' }],
  ['list command in the subject only', 'mailto:list-request@lists.example.org?subject=unsubscribe', { to: ['list-request@lists.example.org'], subject: 'unsubscribe' }],

  // "Share by mail" buttons: a URL with its own query inside the body.
  ['shared link with &, = and # encoded', 'mailto:?subject=Look%20at%20this&body=https%3A%2F%2Fshop.example%2Fp%3Fid%3D42%26ref%3Dmail%23reviews',
    { subject: 'Look at this', body: 'https://shop.example/p?id=42&ref=mail#reviews' }],
  ['"+" stays a plus everywhere', 'mailto:ann+news@x.org?subject=C++%20and%201+1%3D2&body=a+b',
    { to: ['ann+news@x.org'], subject: 'C++ and 1+1=2', body: 'a+b' }],
  ['plain "=" inside a value', 'mailto:a@x.org?subject=x=y=z', { to: ['a@x.org'], subject: 'x=y=z' }],

  // Line breaks, as programs write them.
  ['bare %0A breaks and a blank line', 'mailto:a@x.org?body=Dear%20team%2C%0A%0AThe%20report%3A%0A-%20one%0A-%20two',
    { to: ['a@x.org'], body: 'Dear team,\n\nThe report:\n- one\n- two' }],
  ['old Mac %0D breaks', 'mailto:a@x.org?body=one%0Dtwo', { to: ['a@x.org'], body: 'one\ntwo' }],
  ['a line break in the subject is a space', 'mailto:a@x.org?subject=Hello%0D%0AX-Injected%3A%20yes', { to: ['a@x.org'], subject: 'Hello X-Injected: yes' }],

  // Every script, and emoji.
  ['accents, Cyrillic, Arabic, emoji', 'mailto:a@x.org?subject=R%C3%A9sum%C3%A9%20%E2%80%94%20%D0%9F%D1%80%D0%B8%D0%B2%D0%B5%D1%82&body=%D9%85%D8%B1%D8%AD%D8%A8%D8%A7%20%F0%9F%91%8B%F0%9F%8F%BD',
    { to: ['a@x.org'], subject: 'Résumé — Привет', body: 'مرحبا 👋🏽' }],
  ['Yoruba marks', 'mailto:a@x.org?subject=%E1%BA%B8%CC%81%20k%C3%A1%C3%A0b%E1%BB%8D%CC%80', { to: ['a@x.org'], subject: 'Ẹ́ káàbọ̀' }],
  ['an old Latin-1 link', 'mailto:a@x.org?subject=%E9t%E9', { to: ['a@x.org'], subject: 'été' }],

  // What a link may not do, and faults it may have.
  ['unknown and unsafe headers ignored', 'mailto:a@x.org?from=boss@x.org&attach=%2Fetc%2Fpasswd&X-Mailer=evil&reply-to=b@x.org&subject=ok',
    { to: ['a@x.org'], subject: 'ok' }],
  ['markup stays text', 'mailto:a@x.org?subject=%3Cimg%20src%3Dx%20onerror%3Dalert(1)%3E&body=%3Cscript%3Ealert(1)%3C%2Fscript%3E',
    { to: ['a@x.org'], subject: '<img src=x onerror=alert(1)>', body: '<script>alert(1)</script>' }],
  ['stray % and a broken escape', 'mailto:a@x.org?subject=50%25%20off&body=100%%20sure%2', { to: ['a@x.org'], subject: '50% off', body: '100% sure%2' }],
  ['not an address dropped', 'mailto:not-an-address,a@x.org?cc=also%20not', { to: ['a@x.org'] }],
  ['empty values and a header with no "="', 'mailto:a@x.org?subject=&body&&cc=', { to: ['a@x.org'] }],
  ['nothing at all', 'mailto:', {}],
  ['surrounding spaces', '  mailto:a@x.org?subject=Hi  ', { to: ['a@x.org'], subject: 'Hi' }],
]

describe('mailto links in the wild', () => {
  it.each(cases)('%s', (_name, link, want) => {
    const m = parseMailto(link)!
    expect(m).not.toBeNull()
    expect(m.to.map((a) => a.email)).toEqual(want.to ?? [])
    expect(m.cc.map((a) => a.email)).toEqual(want.cc ?? [])
    expect(m.bcc.map((a) => a.email)).toEqual(want.bcc ?? [])
    expect(m.subject).toBe(want.subject ?? '')
    expect(m.body).toBe(want.body ?? '')
    expect(m.inReplyTo).toEqual(want.inReplyTo ?? [])
    for (const [email, name] of Object.entries(want.names ?? {})) expect(m.to.find((a) => a.email === email)?.name).toBe(name)
  })

  it('keeps a very long body whole', () => {
    const para = 'Lorem ipsum dolor sit amet, é ü 👋 + & = ?'
    const body = Array.from({ length: 4000 }, (_, i) => `${i}: ${para}`).join('\r\n')
    const m = parseMailto(`mailto:a@x.org?body=${encodeURIComponent(body)}`)!
    expect(m.body).toBe(body.replace(/\r\n/g, '\n'))
    expect(m.body.split('\n')).toHaveLength(4000)
  })

  it('only takes mailto links', () => {
    expect(parseMailto('https://example.org')).toBeNull()
    expect(parseMailto('javascript:alert(1)//mailto:a@x.org')).toBeNull()
  })

  it('decodes percent escapes without ever throwing', () => {
    expect(percentDecode('%F0%9F%98%80%')).toBe('😀%')
    expect(percentDecode('%C3%28')).toBe('Ã(')
    expect(percentDecode('%ZZ')).toBe('%ZZ')
  })
})

describe('the handler address', () => {
  const link = 'mailto:ann+x@x.org,bob@y.org?subject=A%20%26%20B&body=1+1%3D2'
  it('reads the link the browser encoded', () => {
    expect(linkFromQuery('?uri=' + encodeURIComponent(link))).toBe(link)
  })
  it('reads a link put in as it is, to the end', () => {
    expect(linkFromQuery('?uri=' + link)).toBe(link)
  })
  it('keeps "+" a plus', () => {
    expect(linkFromQuery('?uri=mailto%3Aa%2Bb%40x.org%3Fsubject%3D1+1')).toBe('mailto:a+b@x.org?subject=1+1')
  })
  it('names the parameter', () => {
    expect(linkFromQuery('?mailto=' + encodeURIComponent(link), 'mailto')).toBe(link)
    expect(linkFromQuery('?to=a@x.org')).toBeNull()
  })
  it('registers /mail/compose?uri=%s', () => {
    expect(handlerUrl('https://cloud.x')).toBe('https://cloud.x/mail/compose?uri=%s')
  })
})
