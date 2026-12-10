// Makes the sign-in page's collage (web/src/screens/signin/collage) from
// the app itself: an invented household's account is filled with sample
// data on a throwaway test server, five of its screens (Files, Mail, Calendar, Notes, Photos) are photographed
// in light and dark at a fixed size and time, composed as layered,
// tilted cards on a clear ground, and written as AVIF and WebP at two
// widths with a manifest of their size and of the look they were made
// from (look.mjs). Run through scripts/signin-collage.sh, which starts
// the server and its services; never against a real instance.
//
// Everything on the screens is made up here: no real person, file, mail
// or address.
import { execFileSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium, request } from '@playwright/test'
import { look } from './look.mjs'

const web = join(dirname(fileURLToPath(import.meta.url)), '../..')
const out = join(web, 'src/screens/signin/collage')
const base = process.env.COLLAGE_URL
const adminPassword = process.env.E2E_ADMIN_PASSWORD
const jmapURL = process.env.MAIL_TEST_JMAP_URL
const [box] = (process.env.MAIL_TEST_USERS ?? '').split(/\s+/).filter(Boolean).map((p) => ({ login: p.slice(0, p.indexOf(':')), password: p.slice(p.indexOf(':') + 1) }))
if (!base || !adminPassword || !jmapURL || !box) throw new Error('run through scripts/signin-collage.sh (COLLAGE_URL, E2E_ADMIN_PASSWORD and the test mail server)')
if (!/^http:\/\/(localhost|127\.0\.0\.1):\d+$/.test(base)) throw new Error('the collage is made on a local test server only')

// The moment on every screen: a Wednesday morning, the same on every run,
// so the pictures change only when the app does.
const now = new Date('2026-03-11T10:20:00Z')
const monday = new Date('2026-03-09T00:00:00Z')
const at = (day, h, m = 0) => new Date(monday.getTime() + ((day * 24 + h) * 60 + m) * 60000).toISOString()
const person = { username: 'ada', displayName: 'Ada Okafor', password: 'a made-up password for the sample account' }
const enc = encodeURIComponent

// client signs in through the API, as the web app does.
async function client(login, pass) {
  const ctx = await request.newContext({ baseURL: base, extraHTTPHeaders: { Origin: base } })
  const res = await ctx.post('/api/v1/auth/signin', { data: { login, password: pass } })
  if (res.status() !== 200) throw new Error(`sign in ${login}: ${res.status()} ${await res.text()}`)
  const csrf = (await res.json()).csrf
  const call = async (method, path, data, headers = {}) => {
    const r = await ctx.fetch('/api/v1' + path, { method, data, headers: { 'X-CSRF-Token': csrf, ...headers } })
    if (r.status() >= 400) throw new Error(`${method} ${path}: ${r.status()} ${await r.text()}`)
    return r.status() === 204 ? null : r.json().catch(() => null)
  }
  return { call, dispose: () => ctx.dispose() }
}

// pdf is a one-page PDF of plain lines (Helvetica), enough for a quote or
// a letter to look like one.
function pdf(title, lines) {
  const esc = (s) => s.replace(/[\\()]/g, '\\$&')
  const text = [`BT /F2 20 Tf 72 760 Td (${esc(title)}) Tj ET`, ...lines.map((l, i) => `BT /F1 11 Tf 72 ${720 - i * 18} Td (${esc(l)}) Tj ET`)].join('\n')
  const objs = ['<< /Type /Catalog /Pages 2 0 R >>', '<< /Type /Pages /Kids [3 0 R] /Count 1 >>',
    '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 4 0 R /F2 5 0 R >> >> /Contents 6 0 R >>',
    '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>', '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold >>',
    `<< /Length ${text.length} >>\nstream\n${text}\nendstream`]
  let body = '%PDF-1.4\n'
  const offsets = objs.map((o, i) => { const at = body.length; body += `${i + 1} 0 obj\n${o}\nendobj\n`; return at })
  const xref = body.length
  body += `xref\n0 ${objs.length + 1}\n0000000000 65535 f \n${offsets.map((o) => String(o).padStart(10, '0') + ' 00000 n \n').join('')}trailer\n<< /Size ${objs.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`
  return Buffer.from(body, 'latin1')
}

// ------------------------------------------------------------ the data --
async function seed() {
  const admin = await client('admin', adminPassword)
  await admin.call('POST', '/admin/users', { username: person.username, password: person.password, displayName: person.displayName, email: 'ada@example.org' })
  await admin.dispose()
  const c = await client(person.username, person.password)
  const nowS = Math.floor(now.getTime() / 1000)

  // Files: a household's folders and papers, each with a time of its own.
  for (const d of ['/Documents', '/Photos', '/Projects', '/Projects/Kitchen renovation', '/Recipes', '/Shared with family', '/Travel']) await c.call('POST', '/files/folder', { path: d })
  const quote = pdf('Kitchen renovation: quote', ['Fenwick Joinery', '', 'Oak worktops, oiled, 4.2 m                 1,940', 'Sink and tap, fitted                         620', 'Cork floor, 16 sq m, laid                  1,480', 'Eight working days                         1,590', '', 'Total                                      5,630', '', 'Work to start on Monday the 11th. A deposit of a fifth holds the date.'])
  const photo = (n) => readFileSync(join(web, `src/screens/signin/photos/${n}-1600.jpg`))
  const files = [
    ['/Kitchen renovation quote.pdf', quote, 'application/pdf', 0.9],
    ['/Garden plan.md', '# Garden plan\n\n- Cut back the hedge along the lane\n- Plant garlic and broad beans\n- Move the compost bin to the north corner\n', 'text/markdown', 2.2],
    ['/Reading list.md', '# Reading list\n\n1. The Living Mountain\n2. A Month in the Country\n3. The Summer Book\n', 'text/markdown', 8],
    ['/School newsletter.pdf', pdf('Alder Primary: March newsletter', ['The spring fair is on Saturday the 21st, ten until two.', 'Year 4 visit the river on the 17th: wellies, please.', 'The book swap shelf is back in the hall.']), 'application/pdf', 5.3],
    ['/Home insurance policy.pdf', pdf('Home insurance: your policy', ['Buildings and contents, renewed each April.', 'Keep this with the schedule and the receipt.']), 'application/pdf', 31],
    ['/Lake at dusk.jpg', photo('azure-lake'), 'image/jpeg', 19],
    ['/Morning on the ridge.jpg', photo('aoraki-sunrise'), 'image/jpeg', 44],
    // Photos' timeline: a few walks' pictures.
    ['/Photos/Fog on the coast.jpg', photo('big-sur-fog'), 'image/jpeg', 6],
    ['/Photos/Blue folds.jpg', photo('blue-folds'), 'image/jpeg', 12],
    ['/Photos/Still water.jpg', photo('mountain-reflection'), 'image/jpeg', 26],
    ['/Photos/Valley path.jpg', photo('alpine-valley'), 'image/jpeg', 40],
    ['/Photos/Northern lights.jpg', photo('lapland-aurora'), 'image/jpeg', 70],
    ['/Projects/Kitchen renovation/Quote.pdf', quote, 'application/pdf', 1],
    ['/Recipes/Sourdough.md', '# Sourdough\n\nFeed the starter the night before.\n', 'text/markdown', 15],
    ['/Travel/Lisbon in April.md', '# Lisbon in April\n\nFour days. The flat in Alfama is held until Friday.\n', 'text/markdown', 3.1],
  ]
  for (const [path, body, type, daysAgo] of files) await c.call('PUT', `/files/content?path=${enc(path)}&mtime=${Math.floor(nowS - daysAgo * 86400)}`, Buffer.isBuffer(body) ? body : Buffer.from(body), { 'Content-Type': type })

  // Calendar: the week on screen, in three calendars.
  const cols = (await c.call('GET', '/pim/collections')).collections
  const personal = cols.find((x) => x.kind === 'calendar')
  const calendar = (name, color) => c.call('POST', '/pim/collections', { name, kind: 'calendar', color, components: ['VEVENT'] })
  const family = await calendar('Family', '#e9a23b')
  const work = await calendar('Work', '#2e9e6b')
  for (const [cal, title, d, h1, m1, h2, m2, location] of [
    [work, 'Weekly planning', 0, 9, 30, 10, 30, 'Studio'], [family, 'Piano lesson', 0, 16, 0, 17, 0, 'Music school'],
    [work, 'Design review: kitchen plans', 1, 10, 0, 11, 30, ''], [family, 'Parents’ evening', 1, 18, 0, 19, 0, 'Alder Primary'],
    [personal, 'Lunch with Maren', 2, 12, 30, 13, 30, 'The Bakehouse'], [family, 'Dentist', 2, 15, 0, 16, 0, ''],
    [work, 'Budget check-in', 3, 9, 0, 10, 30, ''], [family, 'Swimming club', 3, 17, 0, 18, 0, 'Leisure centre'],
    [work, 'Call with the builder', 4, 11, 0, 12, 0, ''], [personal, 'Yoga', 4, 13, 0, 14, 0, ''],
    [family, 'Garden clean-up', 5, 10, 0, 12, 30, ''], [personal, 'Ridge walk', 6, 13, 0, 16, 0, 'Blue Folds trail'],
  ]) await c.call('POST', `/pim/calendars/${cal.id}/events`, { title, start: at(d, h1, m1).slice(0, 16), end: at(d, h2, m2).slice(0, 16), location, timeZone: 'Europe/London' })

  // Notes: one notebook, the page that is open in the picture.
  const t = (text, ...marks) => ({ type: 'text', text, ...(marks.length ? { marks: marks.map((m) => ({ type: m })) } : {}) })
  const p = (...content) => ({ type: 'paragraph', content: content.map((x) => (typeof x === 'string' ? t(x) : x)) })
  const h = (level, text) => ({ type: 'heading', attrs: { level }, content: [t(text)] })
  const ul = (...items) => ({ type: 'bulletList', content: items.map((i) => ({ type: 'listItem', content: [p(i)] })) })
  const todo = (...items) => ({ type: 'taskList', content: items.map(([done, text]) => ({ type: 'taskItem', attrs: { checked: done }, content: [p(text)] })) })
  const nb = await c.call('POST', '/notes/notebooks', { name: 'Home' })
  const projects = await c.call('POST', `/notes/notebooks/${nb.id}/sections`, { name: 'Projects' })
  const page = (title, content) => c.call('POST', `/notes/sections/${projects.id}/pages`, { title, doc: { type: 'doc', content } })
  await page('Garden plan', [h(2, 'This spring'), ul('Cut back the hedge along the lane', 'Plant garlic and broad beans')])
  await page('Shed repairs', [p('The roof felt has lifted on the west side. Measure before ordering: roughly 2.4 by 1.8 metres.')])
  const kitchen = await page('Kitchen renovation', [
    p('We are replacing the worktops, the sink and the floor. Fenwick Joinery quoted ', t('5,630', 'bold'), ' for eight working days, starting on the 11th.'),
    h(2, 'Decisions'), ul('Oak worktops, oiled rather than lacquered: easier to repair when they mark.', 'Cork for the floor. Warm underfoot, and quiet.'),
    h(2, 'Before work starts'), todo([true, 'Confirm the quote and pay the deposit'], [true, 'Choose the tap'], [false, 'Empty the lower cupboards'], [false, 'Set up a camp kitchen in the dining room']),
  ])

  // Mail: the test server's first mailbox, connected, with a morning's
  // letters put into it as if delivered.
  const auth = 'Basic ' + Buffer.from(`${box.login}:${box.password}`).toString('base64')
  const jmap = async (calls) => (await (await fetch(jmapURL + '/jmap/', { method: 'POST', headers: { Authorization: auth, 'Content-Type': 'application/json' }, body: JSON.stringify({ using: ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:mail'], methodCalls: calls }) })).json()).methodResponses
  const acct = (await (await fetch(jmapURL + '/jmap/session', { headers: { Authorization: auth } })).json()).primaryAccounts['urn:ietf:params:jmap:mail']
  const inbox = (await jmap([['Mailbox/get', { accountId: acct }, 'm']]))[0][1].list.find((m) => m.role === 'inbox').id
  const letters = [
    ['Maren Lindqvist', 'maren@example.org', 'Lunch on Wednesday?', 'The Bakehouse at half past twelve suits me. I will bring the photographs from the ridge walk.', 5],
    ['Fenwick Joinery', 'office@fenwick-joinery.example', 'Your kitchen: the start date', 'We can start on Monday the 11th as planned. The oak has arrived and is settling in the workshop.', 55],
    ['Alder Primary', 'office@alder-primary.example', 'Spring fair: can you help?', 'We are looking for two people on the cake stall between ten and twelve on Saturday the 21st.', 190],
    ['Tobias Okafor', 'tobias@example.org', 'Lisbon flights', 'Booked. We leave on the Thursday morning and come home on Sunday evening.', 1300],
    ['The Bakehouse', 'hello@bakehouse.example', 'Your table is booked', 'A table for two on Wednesday at half past twelve. See you then.', 1500],
    ['Leisure centre', 'swim@leisure-centre.example', 'Swimming club: new term', 'The new term begins on Thursday. Sessions stay at five until six.', 2900],
  ]
  for (const [name, from, subject, text, minutesAgo] of letters) {
    const raw = [`From: "${name}" <${from}>`, `To: <${box.login}>`, `Subject: ${subject}`, `Date: ${new Date(now.getTime() - minutesAgo * 60000).toUTCString()}`, `Message-ID: <${minutesAgo}.collage@example.org>`, 'MIME-Version: 1.0', 'Content-Type: text/plain; charset=utf-8', '', text, ''].join('\r\n')
    const blob = (await (await fetch(`${jmapURL}/jmap/upload/${acct}/`, { method: 'POST', headers: { Authorization: auth, 'Content-Type': 'message/rfc822' }, body: raw })).json()).blobId
    await jmap([['Email/import', { accountId: acct, emails: { m: { blobId: blob, mailboxIds: { [inbox]: true }, keywords: minutesAgo > 1000 ? { $seen: true } : {}, receivedAt: new Date(now.getTime() - minutesAgo * 60000).toISOString() } } }, 'i']])
  }
  await c.call('POST', '/mail/accounts', { address: jmapURL, username: box.login, secret: box.password, auth: 'password' })
  await c.dispose()
  return { notesPage: kitchen.id }
}

// ---------------------------------------------------------- the screens --
// Each screen: its address and what must be on it before the picture is
// taken (so nothing half-loaded is ever photographed).
const screens = (ids) => [
  { name: 'files', path: '/files', ready: (p) => p.getByText('Kitchen renovation quote.pdf').first().waitFor() },
  { name: 'mail', path: '/mail', ready: (p) => p.getByRole('option').filter({ hasText: 'Lunch on Wednesday?' }).first().waitFor() },
  { name: 'calendar', path: '/calendar', ready: (p) => p.getByText('Design review: kitchen plans').first().waitFor() },
  { name: 'notes', path: `/notes/p/${ids.notesPage}`, ready: (p) => p.getByText('Before work starts').first().waitFor() },
  // Photos places pictures in a background job (its lane): the timeline
  // is read again until they are there and drawn.
  { name: 'photos', path: '/photos', ready: async (p) => {
    const drawn = () => p.evaluate(() => [...document.querySelectorAll('main img')].filter((i) => i.complete && i.naturalWidth > 0).length)
    for (let i = 0; i < 40 && (await drawn()) < 4; i++) {
      await p.waitForTimeout(3000)
      if ((await drawn()) < 4) await p.reload()
    }
    if ((await drawn()) < 4) throw new Error('Photos never drew the pictures')
  } },
]
const size = { width: 1280, height: 800 }

async function shoot(browser, tmp, ids) {
  for (const theme of ['light', 'dark']) {
    const ctx = await browser.newContext({ baseURL: base, viewport: size, deviceScaleFactor: 2, colorScheme: theme, timezoneId: 'Europe/London', locale: 'en-GB' })
    const page = await ctx.newPage()
    await page.clock.install({ time: now })
    await page.goto('/')
    await page.getByLabel('Username or email').fill(person.username)
    await page.getByRole('button', { name: 'Next', exact: true }).click()
    await page.getByLabel('Password', { exact: true }).fill(person.password)
    await page.getByRole('button', { name: 'Sign in', exact: true }).click()
    // Signed in once the sign-in page has gone (its heading is there
    // before as well as after).
    await page.locator('.sx').waitFor({ state: 'detached' })
    for (const s of screens(ids)) {
      await page.goto(s.path)
      // A screen that never gets ready is photographed as it stands, for
      // whoever runs this to see why.
      await s.ready(page).catch(async (err) => {
        await page.screenshot({ path: join(web, `../.work/signin-collage-failed-${s.name}-${theme}.png`) })
        throw err
      })
      await page.waitForLoadState('networkidle').catch(() => {})
      await page.clock.runFor(1500)
      await page.screenshot({ path: join(tmp, `${s.name}-${theme}.png`) })
    }
    await ctx.close()
  }
}

// ------------------------------------------------------ the composition --
// Each card: its screen, its width and where it stands on a 1100 by 900
// stage, and how far it stands off it (its depth, and so its shadow).
const cards = [['calendar', 640, 430, 16, 0], ['files', 660, 24, 150, 70], ['mail', 560, 500, 330, 140], ['photos', 400, 250, 520, 200], ['notes', 420, 30, 560, 250]]
const stage = { width: 1100, height: 900 }
const widths = [1100, 2200]

async function compose(browser, tmp) {
  for (const theme of ['light', 'dark']) {
    const html = `<style>body{margin:0;background:transparent}.stage{position:relative;width:${stage.width}px;height:${stage.height}px;transform-style:preserve-3d;transform:perspective(2400px) rotateX(9deg) rotateY(-17deg) rotateZ(4deg) scale(.86)}
      img{position:absolute;display:block;border-radius:12px;box-shadow:0 0 0 1px rgb(128 128 128 / 28%),0 2px 6px rgb(0 0 0 / 18%),0 34px 70px -18px rgb(0 0 0 / 45%)}</style>
      <div class="stage">${cards.map(([name, w, x, y, z]) => `<img src="file://${join(tmp, `${name}-${theme}.png`)}" style="width:${w}px;left:${x}px;top:${y}px;transform:translateZ(${z}px)">`).join('')}</div>`
    writeFileSync(join(tmp, `stage-${theme}.html`), html)
    const page = await browser.newPage({ viewport: stage, deviceScaleFactor: 2 })
    await page.goto(`file://${join(tmp, `stage-${theme}.html`)}`)
    await page.waitForLoadState('networkidle')
    await page.screenshot({ path: join(tmp, `collage-${theme}.png`), omitBackground: true })
    await page.close()
    for (const w of widths) {
      const scaled = join(tmp, `scaled-${theme}-${w}.png`)
      execFileSync('magick', [join(tmp, `collage-${theme}.png`), '-resize', `${w}x`, scaled])
      execFileSync('avifenc', ['-q', '58', '--qalpha', '70', '-s', '4', '-j', '4', scaled, join(out, `${theme}-${w}.avif`)], { stdio: 'ignore' })
      execFileSync('cwebp', ['-quiet', '-q', '78', '-alpha_q', '80', '-m', '6', scaled, '-o', join(out, `${theme}-${w}.webp`)])
    }
  }
  const full = Math.max(...widths)
  writeFileSync(join(out, 'manifest.json'), JSON.stringify({ look: look(web), width: full, height: Math.round(full * stage.height / stage.width), widths }, null, 2) + '\n')
}

mkdirSync(out, { recursive: true })
mkdirSync(join(web, '../.work'), { recursive: true })
const tmp = mkdtempSync(join(web, '../.work/signin-collage.'))
const browser = await chromium.launch()
try {
  const ids = await seed()
  await shoot(browser, tmp, ids)
  await compose(browser, tmp)
  console.log('collage written:', out, 'look', look(web))
  // The screens are kept when COLLAGE_KEEP names a folder (to look at them).
  if (process.env.COLLAGE_KEEP) execFileSync('cp', ['-r', tmp, process.env.COLLAGE_KEEP])
} finally {
  await browser.close()
  rmSync(tmp, { recursive: true, force: true })
}
