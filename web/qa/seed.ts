// Seeds one walkthrough account with realistic data: files of every kind,
// events (one-off, all-day, repeating, with guests), contacts, tasks, a
// team, shares, and mail (JMAP and IMAP test mailboxes) with an
// invitation, a message naming a time, attachments and long subjects.
// QA_USER / QA_PASSWORD: the account (made by the admin QA_ADMIN_PASSWORD
// when QA_MAKE=1); QA_FRIEND: a second account to share with.
import { readFileSync } from 'node:fs'
import { expect, request, test } from '@playwright/test'
import { deliver, jmap, jmapSession, message, type Box } from '../e2e/mail'

const user = process.env.QA_USER ?? 'quinn'
const pw = process.env.QA_PASSWORD ?? 'a long test password'
const friend = process.env.QA_FRIEND ?? 'sam'

async function client(baseURL: string, login: string, password: string) {
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const res = await ctx.post('/api/v1/auth/signin', { data: { login, password } })
  expect(res.status(), await res.text()).toBe(200)
  const csrf = (await res.json()).csrf as string
  const call = async (method: string, path: string, data?: unknown) => {
    const r = await ctx.fetch('/api/v1' + path, { method, data, headers: { 'X-CSRF-Token': csrf } })
    if (r.status() >= 400) throw new Error(`${method} ${path}: ${r.status()} ${await r.text()}`)
    return r.status() === 204 ? null : r.json()
  }
  const put = async (path: string, body: Buffer | string) => {
    const r = await ctx.put(`/api/v1/files/content?path=${encodeURIComponent(path)}`, { data: body, headers: { 'X-CSRF-Token': csrf } })
    expect(r.status(), await r.text()).toBeLessThan(300)
  }
  return { call, put, dispose: () => ctx.dispose() }
}

/** Put a raw message into a mailbox's Inbox as received at a given time. */
async function deliverAt(to: Box, raw: string, at: Date) {
  const auth = 'Basic ' + Buffer.from(`${to.login}:${to.password}`).toString('base64')
  const acct = await jmapSession(to)
  const up = await fetch(`${process.env.MAIL_TEST_JMAP_URL}/jmap/upload/${acct}/`, { method: 'POST', headers: { Authorization: auth, 'Content-Type': 'message/rfc822' }, body: raw.replace(/\r?\n/g, '\r\n') })
  const blob = (await up.json()).blobId
  const box = await jmap(to, [['Mailbox/get', { accountId: acct }, 'm']])
  const inbox = box.m.list.find((m: { role: string }) => m.role === 'inbox').id
  await jmap(to, [['Email/import', { accountId: acct, emails: { m: { blobId: blob, mailboxIds: { [inbox]: true }, keywords: {}, receivedAt: at.toISOString().replace(/\.\d+Z$/, 'Z') } } }, 'i']])
}

const fx = (name: string) => readFileSync(new URL(`../e2e/fixtures/${name}`, import.meta.url))
const day = (offset: number, h = 9, m = 0) => {
  const d = new Date()
  d.setDate(d.getDate() + offset)
  d.setHours(h, m, 0, 0)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(h)}:${p(m)}:00`
}

test('seed', async ({ baseURL }) => {
  test.setTimeout(600_000)
  if (process.env.QA_MAKE) {
    const admin = await client(baseURL!, 'admin', process.env.QA_ADMIN_PASSWORD!)
    await admin.call('POST', '/admin/users', { username: user, password: pw, displayName: 'Quinn Avery-Montgomery', email: `${user}@example.org` })
    await admin.call('POST', '/admin/users', { username: friend, password: pw, displayName: 'Sam Okafor' })
    await admin.dispose()
  }
  const a = await client(baseURL!, user, pw)

  // Files of every kind, folders, a long name, a full folder.
  for (const f of ['/Documents', '/Photos', '/Projects', '/Projects/Hearth roadmap 2027 planning and budget', '/Big folder']) await a.call('POST', '/files/folder', { path: f }).catch(() => {})
  await a.put('/Documents/Report.pdf', fx('doc.pdf'))
  await a.put('/Documents/notes.txt', fx('notes.txt'))
  await a.put('/Documents/Readme.md', '# Plan\n\nA **markdown** note with a [link](https://example.org).\n\n- one\n- two\n')
  await a.put('/Documents/budget.csv', 'item,cost\nrent,1200\nfood,400\n')
  await a.put('/Documents/data.json', JSON.stringify({ a: 1, list: [1, 2, 3] }, null, 2))
  await a.put('/Documents/Quarterly report for the board of trustees, final version (approved) 2027.docx', Buffer.from('PK\u0003\u0004fake docx'))
  await a.put('/Documents/Accounts.xlsx', Buffer.from('PK\u0003\u0004fake xlsx'))
  await a.put('/Documents/archive.zip', Buffer.from('PK\u0005\u0006' + '\0'.repeat(18)))
  await a.put('/Photos/sunset.png', fx('sunset.png'))
  await a.put('/Photos/photo.png', fx('photo.png'))
  await a.put('/Photos/logo.svg', '<svg xmlns="http://www.w3.org/2000/svg" width="120" height="120"><circle cx="60" cy="60" r="50" fill="#0082c9"/></svg>')
  await a.put('/Photos/clip.webm', fx('clip.webm'))
  await a.put('/Projects/plan.txt', 'the plan')
  for (let i = 1; i <= 40; i++) await a.put(`/Big folder/file ${String(i).padStart(2, '0')}.txt`, `file ${i}`)
  await a.call('PUT', '/files/favourite', { path: '/Documents/Report.pdf', on: true })

  // Calendar: one-off, all-day, multi-day, repeating, with guests, long title.
  const cols = (await a.call('GET', '/pim/collections')).collections as { id: number; kind: string }[]
  const cal = cols.find((c) => c.kind === 'calendar')!.id
  const tz = 'Europe/London'
  const ev = (e: Record<string, unknown>) => a.call('POST', `/pim/calendars/${cal}/events`, { timeZone: tz, ...e })
  await ev({ title: 'Team stand-up', start: day(0, 9), end: day(0, 9, 30), rrule: 'FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR' })
  await ev({ title: 'Lunch with Sam', start: day(1, 12, 30), end: day(1, 13, 30), location: 'The Old Mill, 12 River Road, Cambridge CB1 2AB' })
  await ev({ title: 'Quarterly planning workshop with the whole leadership group and invited guests', start: day(2, 10), end: day(2, 16), description: 'Agenda:\n1. Budget\n2. Hiring\n3. Roadmap', attendees: [{ email: 'sam@example.org', name: 'Sam Okafor' }, { email: 'lee@example.org', name: 'Lee Chen' }] })
  await ev({ title: 'Conference', allDay: true, start: day(5).slice(0, 10), end: day(8).slice(0, 10) })
  await ev({ title: 'Birthday', allDay: true, start: day(3).slice(0, 10), end: day(4).slice(0, 10), rrule: 'FREQ=YEARLY' })
  await ev({ title: 'Dentist', start: day(-2, 15), end: day(-2, 16) })
  await ev({ title: 'Overlap A', start: day(1, 10), end: day(1, 11) })
  await ev({ title: 'Overlap B', start: day(1, 10, 30), end: day(1, 11, 30) })
  await ev({ title: 'Overlap C', start: day(1, 10, 15), end: day(1, 12) })
  await a.call('POST', '/pim/collections', { name: 'Work calendar with a rather long name', kind: 'calendar', color: '#c0392b', components: ['VEVENT'] })

  // Contacts.
  const book = cols.find((c) => c.kind === 'addressbook')!.id
  const people: Record<string, unknown>[] = [
    { fn: 'Sam Okafor', emails: [{ type: 'work', value: 'sam@example.org' }], phones: [{ type: 'cell', value: '+44 20 7946 0000' }], org: 'Okafor & Partners', title: 'Director' },
    { fn: 'Lee Chen', emails: [{ type: 'home', value: 'lee@example.org' }], groups: ['Friends'] },
    { fn: 'Maximiliana Alexandra Featherstonehaugh-Wolfeschlegelstein', emails: [{ type: 'work', value: 'maximiliana.featherstonehaugh-wolfeschlegelstein@a-very-long-domain-name.example.org' }], note: 'A very long name and address to test wrapping.', groups: ['Friends', 'Work'] },
    { fn: 'Ada Lovelace', emails: [{ type: 'home', value: 'ada@example.org' }], birthday: '1815-12-10', addresses: [{ type: 'home', street: '12 St James Square', locality: 'London', postalCode: 'SW1Y 4JH', country: 'United Kingdom' }] },
    { fn: 'Bo', phones: [{ type: 'cell', value: '+234 801 234 5678' }] },
  ]
  for (const c of people) await a.call('POST', '/contacts', { book, contact: c }).catch((e) => console.log('contact', e.message))

  // Tasks.
  const ts = [
    { summary: 'Send the invoice', due: day(1).slice(0, 10), priority: 1 },
    { summary: 'Book train tickets for the conference in Edinburgh next month', due: day(-1).slice(0, 10), description: 'Return, off-peak.' },
    { summary: 'Water the plants', due: day(2).slice(0, 10), rrule: 'FREQ=WEEKLY' },
    { summary: 'Done already', status: 'COMPLETED' },
  ]
  for (const t of ts) await a.call('POST', '/tasks', { list: cal, task: t }).catch((e) => console.log('task', e.message))

  // A team, and shares with the second account.
  const team = await a.call('POST', '/teams', { name: 'Design crew', description: 'Everyone working on the new look' }).catch((e) => console.log('team', e.message))
  const b = await client(baseURL!, friend, pw)
  const friendId = (await b.call('GET', '/auth/me')).user?.id ?? (await b.call('GET', '/auth/me')).id
  await b.dispose()
  await a.call('POST', '/shares', { path: '/Projects', type: 'user', withId: friendId, permissions: 31 }).catch((e) => console.log('share user', e.message))
  await a.call('POST', '/shares', { path: '/Documents/Report.pdf', type: 'link', permissions: 1, label: 'For the board' }).catch((e) => console.log('share link', e.message))
  void team

  // Mail: the JMAP test mailbox and an IMAP one.
  const list = (process.env.MAIL_TEST_USERS ?? '').split(/\s+/).filter(Boolean).map((p) => ({ login: p.slice(0, p.indexOf(':')), password: p.slice(p.indexOf(':') + 1) })) as Box[]
  if (list.length >= 2 && process.env.MAIL_TEST_JMAP_URL) {
    const [one, two] = list
    await a.call('POST', '/mail/accounts', { address: process.env.MAIL_TEST_JMAP_URL, username: one.login, secret: one.password, auth: 'password' })
    const imap = process.env.MAIL_TEST_DOVECOT_IMAP
    if (imap) {
      const [host, port] = imap.split(':')
      const smtpPort = (process.env.MAIL_TEST_DOVECOT_SMTP ?? '').split(':')[1]
      await a.call('POST', '/mail/accounts/imap', { password: 'pass', imap: { name: 'Quinn Avery', email: `${user}@dovecot.test`, host, port: Number(port), security: 'none', username: `${user}@dovecot.test`, smtpHost: host, smtpPort: Number(smtpPort), smtpSecurity: 'none' } }).catch((e) => console.log('imap', e.message))
    }
    // Delivered once per mail server: a restarted Hearth finds them again.
    const acct = await jmapSession(one)
    const had = await jmap(one, [['Email/query', { accountId: acct, filter: { subject: 'Dinner next month' } }, 'q']])
    if (had.q.ids.length > 0) { await a.dispose(); return }
    // A full inbox, received over the last day, so the messages the walk
    // opens (delivered now) are the newest.
    for (let i = 1; i <= 25; i++) await deliverAt(one, message({ from: two.login, fromName: `Sender ${i}`, to: one.login, subject: `Message number ${i}`, text: `Body ${i}` }), new Date(Date.now() - (26 - i) * 3600_000))
    const uid = `qa-${Date.now()}@example.org`
    const ics = ['BEGIN:VCALENDAR', 'VERSION:2.0', 'PRODID:-//Test//EN', 'METHOD:REQUEST', 'BEGIN:VEVENT', `UID:${uid}`, 'DTSTAMP:20261120T090000Z',
      'DTSTART:20270212T100000Z', 'DTEND:20270212T110000Z', 'SUMMARY:Planning meeting', 'LOCATION:https://meet.jit.si/hearth-plan', 'SEQUENCE:0',
      `ORGANIZER;CN=Test Two:mailto:${two.login}`, `ATTENDEE;CN=Test One;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:${one.login}`, 'END:VEVENT', 'END:VCALENDAR'].join('\r\n')
    await deliver(one, [`From: "Test Two" <${two.login}>`, `To: <${one.login}>`, 'Subject: Invitation: Planning meeting', `Date: ${new Date().toUTCString()}`,
      `Message-ID: <${uid}>`, 'MIME-Version: 1.0', 'Content-Type: multipart/mixed; boundary="mx"', '', '--mx', 'Content-Type: multipart/alternative; boundary="al"', '',
      '--al', 'Content-Type: text/plain; charset=utf-8', '', 'You are invited.', '--al', 'Content-Type: text/calendar; charset=utf-8; method=REQUEST', '', ics, '--al--',
      '--mx', 'Content-Type: application/ics; name="invite.ics"', 'Content-Disposition: attachment; filename="invite.ics"', '', ics, '--mx--', ''].join('\n'))
    await deliver(one, message({ from: two.login, fromName: 'Test Two', to: one.login, subject: 'Dinner next month?', text: 'Shall we meet on 14 December 2027 at 19:30 at the usual place?' }))
    await deliver(one, message({ from: 'newsletter@shop.example', fromName: 'The Very Long Named Newsletter of Example Shop International', to: one.login,
      subject: 'This is an extraordinarily long subject line that goes on and on to check that it is cut off neatly in every list and header of the mail screens', html: '<h1>Sale</h1><p>Everything <b>half price</b>.</p><table width="900"><tr><td>wide table</td></tr></table>', text: 'Sale', headers: { 'List-Unsubscribe': '<mailto:unsub@shop.example>' } }))
    const pdf = fx('doc.pdf').toString('base64')
    const png = fx('photo.png').toString('base64')
    await deliver(one, [`From: "Sam Okafor" <${two.login}>`, `To: <${one.login}>`, 'Subject: Photos and the report', `Date: ${new Date().toUTCString()}`, `Message-ID: <att-${Date.now()}@example.org>`,
      'MIME-Version: 1.0', 'Content-Type: multipart/mixed; boundary="mx"', '', '--mx', 'Content-Type: text/plain; charset=utf-8', '', 'Here are the files. Meeting on Friday at 3pm?', '--mx',
      'Content-Type: application/pdf; name="Report.pdf"', 'Content-Disposition: attachment; filename="Report.pdf"', 'Content-Transfer-Encoding: base64', '', pdf, '--mx',
      'Content-Type: image/png; name="photo with a long file name for the attachment list.png"', 'Content-Disposition: attachment; filename="photo with a long file name for the attachment list.png"', 'Content-Transfer-Encoding: base64', '', png, '--mx--', ''].join('\n'))
  }
  await a.dispose()
})
