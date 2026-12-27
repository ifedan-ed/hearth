// The mobile audit: every screen, dialog and menu on iPhone 15, iPhone SE
// and a 320 px iPhone in WebKit (the iphone-* projects in
// playwright.config.ts), measured by phone-audit.ts against the phone
// rules in docs/design.md ("Phone"). Each area is one test with its own
// account and sample data; a step that cannot be reached is a finding
// too, so a renamed button cannot quietly shrink the audit.
//
// Viewing comes first on a phone: PDFs (viewer, workspace, reader), an
// EPUB, Markdown, a picture, a mail, a Notes page and a Spaces page are
// each opened and checked to fit the width with nothing cut off, and
// that pinch zoom is not switched off over them. Signing through a link
// is done end to end with a finger (touch pointer events).
//
//   npx playwright test --project iphone-15 --project iphone-se --project iphone-320 e2e/mobile.spec.ts
//
// Screenshots and findings land in MOBILE_SHOTS (default
// screenshots/mobile/<project>/).
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { expect, request, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import { audiobooks } from './audiobooks'
import { pickDay, pickTime } from './booking'
import { madeUpChats } from './copilot-chats'
import { api, fillSignIn, makeUser, nav, password, placeShare, section, sendChat, signedIn, signIn, unique, uploadFile } from './helpers'
import { otherServer } from './other-server'
import { boxes, connect, deliver, message } from './mail'
import { audit, auditDir, barFaults, simulateInsets, type Finding } from './phone-audit'
import { savedPagesFor } from './savedpages'
import { signButton } from './signing-helpers'

test.setTimeout(600_000)
// A step that cannot be reached fails in seconds and the walk goes on,
// rather than waiting out the whole test.
test.use({ actionTimeout: 10_000, navigationTimeout: 30_000 })

const fx = (n: string) => readFileSync(new URL(`./fixtures/${n}`, import.meta.url))

/** One area's walk: the findings of every step, and the steps it could not reach. */
class Walk {
  findings: Finding[] = []
  constructor(readonly page: Page, readonly info: TestInfo) {
    // An iPhone's notch and home indicator from the first paint (phone-audit.ts).
    void simulateInsets(page)
    // A script error is a fault on any screen (a blank page in WebKit).
    // Left out: WebKit's report of a request cut off by the walk's own
    // page.goto ("... due to access control checks"), not a fault of the page.
    page.on('pageerror', (e) => /due to access control checks/.test(e.message) || this.findings.push({ step: page.url().replace(/^https?:\/\/[^/]+/, ''), kind: 'page-error', detail: e.message.split('\n')[0] }))
  }

  /** Audits the screen as it is now. */
  async step(name: string, opts: { focus?: boolean; full?: boolean } = {}) {
    this.findings.push(...await audit(this.page, this.info, name, opts))
  }

  /** Runs one part; one that fails is a finding and the walk goes on. */
  async part(name: string, fn: () => Promise<void>) {
    try {
      await fn()
    } catch (e) {
      this.findings.push({ step: name, kind: 'walk-missed', detail: String(e).split('\n')[0] })
      // What the screen showed when the step could not be reached.
      await this.page.screenshot({ path: `${auditDir}/${this.info.project.name}/missed-${name.replace(/\W+/g, '-')}.png` }).catch(() => {})
      await this.page.keyboard.press('Escape').catch(() => {})
      await this.page.keyboard.press('Escape').catch(() => {})
    }
  }

  /** Opens a dialog, audits it, closes it with Escape. */
  async dialog(name: string, open: () => Promise<void>, title?: string | RegExp) {
    await this.part(name, async () => {
      await open()
      const d = title ? this.page.getByRole('dialog', { name: title }) : this.page.locator('dialog[open]').last()
      await expect(d).toBeVisible()
      await this.step(name)
      await this.page.keyboard.press('Escape')
    })
  }

  /** The area passes only with no findings at all. */
  done() {
    const lines = this.findings.map((f) => `${f.step}: ${f.kind}: ${f.detail}`)
    expect(lines, 'phone rule faults (docs/design.md, Phone)').toEqual([])
  }
}

/** Opens the app navigation (an overlay on a phone). */
async function openNav(page: Page) {
  const t = page.getByRole('button', { name: 'Open navigation' })
  await expect(t.or(page.getByRole('button', { name: 'Close navigation' })).first()).toBeVisible()
  if (await t.isVisible()) await t.click()
  await page.waitForTimeout(250)
}

/** Closes the app navigation again (on a phone the drawer covers its toggle: Escape). */
async function closeNav(page: Page) {
  if (await page.getByRole('button', { name: 'Close navigation' }).isVisible().catch(() => false)) await page.keyboard.press('Escape')
  await page.waitForTimeout(250)
}

/**
 * A document fits the window's width: its box lies within the window, and
 * it is not a sliver (at least 80% of the width). Pinch zoom is left on
 * over it (touch-action not none, pan-x or pan-y alone).
 */
async function fits(w: Walk, name: string, doc: Locator) {
  await expect(doc.first()).toBeVisible({ timeout: 20_000 })
  const vw = w.page.viewportSize()!.width
  const r = (await doc.first().boundingBox())!
  if (r.x < -1 || r.x + r.width > vw + 1) w.findings.push({ step: name, kind: 'document-wider-than-window', detail: `${Math.round(r.x)}..${Math.round(r.x + r.width)} of ${vw}` })
  // Fitted means filling the width, or the height when that is what
  // limits it (a landscape picture on a phone on its side).
  const vh = w.page.viewportSize()!.height
  // A picture smaller than the window is shown at its own size, not blown up.
  const natural = await doc.first().evaluate((el) => (el instanceof HTMLImageElement ? el.naturalWidth : 0))
  // On a desktop a document keeps its reading width; the rule is for
  // phones and tablets.
  if (vw < 1024 && r.width < vw * 0.8 && r.height < vh * 0.6 && !(natural && natural <= r.width + 1)) w.findings.push({ step: name, kind: 'document-not-fit-to-width', detail: `${Math.round(r.width)} of ${vw}` })
  const ta = await doc.first().evaluate((el) => {
    // A viewer that does its own pinch zoom (the picture viewer,
    // files/image/zoom.ts; a Typst document's pages, typst/Preview.tsx;
    // the reader's PDF pages, reader/Pdf.tsx, which redraws them sharp at
    // the new scale; the PDF workspace's pages on a touch screen,
    // pdf/pinch.ts) turns the browser's off on purpose, as lint-mobile's
    // ownPinch lists.
    if (el.closest('.pic-stage, .ty-pages, .rpdf, .own-pinch .pdf-scroll')) return ''
    for (let e: Element | null = el; e; e = e.parentElement) {
      const t = getComputedStyle(e).touchAction
      if (t !== 'auto' && t !== 'manipulation' && !t.includes('pinch-zoom')) return `${e.tagName.toLowerCase()}.${(e as HTMLElement).className}: ${t}`
    }
    return ''
  })
  if (ta) w.findings.push({ step: name, kind: 'pinch-zoom-blocked', detail: ta })
}

/** A finger stroke over an element, as touch pointer events (a signature). */
async function fingerStroke(page: Page, el: Locator) {
  await el.evaluate((pad) => {
    // A made-up pointer is not one the browser can capture (WebKit throws
    // NotFoundError); a real finger is. Capture is left out of the test.
    pad.setPointerCapture = () => {}
    const r = pad.getBoundingClientRect()
    const ev = (type: string, i: number) => new PointerEvent(type, {
      bubbles: true, cancelable: true, pointerId: 7, pointerType: 'touch', isPrimary: true,
      clientX: r.left + 20 + i * (r.width - 60) / 12, clientY: r.top + r.height * (i % 2 ? 0.3 : 0.7), buttons: 1, pressure: 0.5,
    })
    pad.dispatchEvent(ev('pointerdown', 0))
    for (let i = 1; i <= 12; i++) pad.dispatchEvent(ev('pointermove', i))
    pad.dispatchEvent(ev('pointerup', 12))
  })
}

/** A person with sample data of every kind; their name. */
// Against a live Hearth (MOBILE_LIVE_USER and MOBILE_LIVE_PASSWORD, a
// temporary account): no admin, so the account is given, its sample data
// is made once per run, and what needs an admin, mail servers or the model
// (administration, mail, the Copilot) or sends mail out (a signing request
// to someone outside) is left out.
const live = process.env.MOBILE_LIVE_USER ? { user: process.env.MOBILE_LIVE_USER, password: process.env.MOBILE_LIVE_PASSWORD! } : null
let liveSeed: Promise<Awaited<ReturnType<typeof seed>>> | null = null

async function seeded(baseURL: string, info: TestInfo) {
  if (!live) return seed(baseURL, info)
  // Once per run, across workers (a failed test starts a new one): the
  // first seeding is kept beside the screenshots and read back.
  const file = `${auditDir}/live-seed-${live.user}.json`
  liveSeed ??= existsSync(file)
    ? Promise.resolve(JSON.parse(readFileSync(file, 'utf8')))
    : seed(baseURL, info).then((s) => { mkdirSync(auditDir, { recursive: true }); writeFileSync(file, JSON.stringify(s)); return s })
  return liveSeed
}

async function seed(baseURL: string, info: TestInfo) {
  const who = live?.user ?? unique(info, 'mob')
  const pw = live?.password ?? password
  const me = live ? null : await makeUser(baseURL, who, { displayName: 'Morgan Featherstonehaugh-Whitley', email: `${who}@example.org` })
  const a = await api(baseURL, who, pw)
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login: who, password: pw } })).json()).csrf as string
  const put = async (path: string, body: Buffer | string) => {
    const r = await ctx.put(`/api/v1/files/content?path=${encodeURIComponent(path)}`, { data: body, headers: { 'X-CSRF-Token': csrf } })
    expect(r.status(), await r.text()).toBeLessThan(300)
    return (await r.json()).id as number
  }
  // A live account seeded by an earlier run already has them.
  for (const f of ['/Documents', '/Photos', '/Projects']) await a.call('POST', '/files/folder', { path: f }).catch((e) => { if (!live) throw e })
  const ids = {
    pdf: await put('/Documents/Report.pdf', fx('doc.pdf')),
    typ: await put('/Documents/Letter.typ', '#set page(paper: "a4")\n#set text(font: "Libertinus Serif")\n= A letter\n#lorem(120)\n'),
    md: await put('/Documents/Readme.md', '# Plan for the year\n\nA **Markdown** file with a [link](https://example.org), a table and code.\n\n| Item | Cost | Notes |\n| --- | --- | --- |\n| Rent | 1200 | Paid on the first of each month by standing order |\n| Food | 400 | |\n\n```\nconst aVeryLongLineOfCodeThatShouldScrollInsideItsOwnBox = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12]\n```\n\n- [x] done\n- [ ] to do\n'),
    txt: await put('/Documents/notes.txt', fx('notes.txt')),
    epub: await put('/Documents/book.epub', fx('book.epub')),
    png: await put('/Photos/sunset.png', fx('sunset.png')),
    docx: await put('/Documents/Quarterly report for the board of trustees, final version.docx', Buffer.from('PK\u0003\u0004fake docx')),
    sign: await put('/Documents/Lease.pdf', fx('doc.pdf')),
    // A form (the IRS's W-9): pdf.js draws its fields in its own layer.
    form: await put('/Documents/W-9.pdf', fx('fw9.pdf')),
  }
  await put('/Documents/budget.csv', 'item,cost\nrent,1200\nfood,400\n')
  await put('/Photos/clip.webm', fx('clip.webm'))
  await a.call('POST', '/shares', { path: '/Documents/Report.pdf', type: 'link', permissions: 1, label: 'For the board' })
  const link = await a.call('POST', '/shares', { path: '/Photos', type: 'link', permissions: 1 })
  // A folder someone else shares, added to the files: its row carries
  // the owner's chip (on a phone it once crossed the row's divider). Not
  // on live, where no second account is made.
  if (me) {
    const other = `${who}o`
    await makeUser(baseURL, other, { displayName: 'Olu Sharer' })
    const o = await api(baseURL, other, pw)
    await o.call('POST', '/files/folder', { path: '/Club plans' })
    const sh = await o.call('POST', '/shares', { path: '/Club plans', type: 'user', withId: me.id, permissions: 1 })
    await o.dispose()
    await placeShare(baseURL, who, sh.id)
    // An offer from another server, on top of Shared (nothing is read
    // from it until it is accepted).
    const there = await otherServer()
    const offer = await fetch(`${baseURL}/ocm/shares`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({
      shareWith: `${who}@${baseURL}`, name: 'Minutes of the summer fair committee.docx', providerId: `audit-${who}`, owner: `ana.sousa@${there.address}`,
      ownerDisplayName: 'Ana Sousa', shareType: 'user', resourceType: 'file', protocol: { name: 'webdav', options: { sharedSecret: 'audit' } } }) })
    expect(offer.status, await offer.text()).toBe(201)
    there.close()
    // Saved pages, from the stand-in archive.
    await savedPagesFor(baseURL, who, pw)
  }

  const cols = (await a.call('GET', '/pim/collections')).collections as { id: number; kind: string }[]
  const cal = cols.find((c) => c.kind === 'calendar')!.id
  const day = (o: number, h: number) => { const d = new Date(); d.setDate(d.getDate() + o); return `${d.toISOString().slice(0, 10)}T${String(h).padStart(2, '0')}:00:00` }
  await a.call('POST', `/pim/calendars/${cal}/events`, { title: 'Team stand-up', start: day(0, 9), end: day(0, 10), timeZone: 'UTC' })
  await a.call('POST', `/pim/calendars/${cal}/events`, { title: 'Quarterly planning workshop with the whole leadership group', start: day(1, 10), end: day(1, 12), timeZone: 'UTC', location: 'The Old Mill, 12 River Road, Cambridge CB1 2AB' })
  const book = cols.find((c) => c.kind === 'addressbook')!.id
  await a.call('POST', '/contacts', { book, contact: { fn: 'Maximiliana Alexandra Featherstonehaugh-Wolfeschlegelstein', emails: [{ type: 'work', value: 'maximiliana.featherstonehaugh-wolfeschlegelstein@a-very-long-domain-name.example.org' }], phones: [{ type: 'cell', value: '+44 20 7946 0000' }] } })
  await a.call('POST', '/contacts', { book, contact: { fn: 'Sam Okafor', emails: [{ type: 'work', value: 'sam@example.org' }] } })
  await a.call('POST', '/tasks', { list: cal, task: { summary: 'Send the invoice', due: day(1, 0).slice(0, 10), priority: 1 } })
  await a.call('POST', '/tasks', { list: cal, task: { summary: 'Book train tickets for the conference in Edinburgh next month' } })
  const team = (await a.call('POST', '/teams', { name: `Design crew ${who}${live ? ' ' + Date.now().toString(36) : ''}`, description: 'Everyone working on the new look' })).team
  const space = await a.call('GET', `/space-of-team/${team.id}`)
  // A live account is seeded again after a failed test (a new worker): names made once per seeding.
  const nb = await a.call('POST', '/notes/notebooks', { name: live ? `Field notes ${Date.now().toString(36)}` : 'Field notes' })
  const page = await a.call('POST', `/notes/sections/${nb.sections[0].id}/pages`, { title: 'Minutes of the site visit' })
  // A diary with a few days in it.
  const diary = (await a.call('POST', '/notes/notebooks', { name: live ? `Diary ${Date.now().toString(36)}` : 'Diary', kind: 'diary' })).sections[0].id
  for (const n of [0, 1, 40]) await a.call('PUT', `/notes/sections/${diary}/days/${new Date(Date.now() - n * 86_400_000).toISOString().slice(0, 10)}`)
  // The notebook's link: its page reads as notes (public/Notebook.tsx).
  const nbLink = await a.call('POST', '/shares', { path: nb.path, type: 'link', permissions: 1 })
  // A signing request to someone outside Hearth: the link's page (not on
  // live, where it would mail the signer).
  const req = live ? {} : await a.call('POST', '/signing/requests', {
    fileId: ids.sign, ordered: false, message: 'Please sign by Friday.',
    signers: [{ name: 'Carol Outside', email: 'carol@example.org', verify: 'link' }],
    fields: [{ signer: 0, kind: 'signature', box: { page: 1, x: 72, y: 600, w: 180, h: 50 } }],
  })
  await a.dispose()
  await ctx.dispose()
  const signLink = ((req as { signers?: { link?: string }[] }).signers?.[0]?.link ?? '') as string
  return { who, ids, linkToken: link.token as string, notebookToken: nbLink.token as string, space: space.slug as string, notePage: page.id as number, diary: diary as number, signLink, team: team.id as number }
}

async function start(page: Page, baseURL: string, info: TestInfo) {
  const s = await seeded(baseURL, info)
  await signIn(page, s.who, live?.password ?? password)
  await signedIn(page)
  return s
}

test('signed out: sign-in, public links, the signing link', async ({ page, baseURL }, info) => {
  const w = new Walk(page, info)
  const s = await seeded(baseURL!, info)
  await page.goto('/')
  await expect(page.getByLabel('Username or email')).toBeVisible()
  await w.step('signin')
  await w.part('signin error', async () => {
    await fillSignIn(page, 'nobody', 'wrong password')
    await expect(page.getByRole('alert')).toBeVisible()
    await w.step('signin-error')
  })
  // The other two sign-in designs (Theming, "Sign-in design"), each
  // first step; the instance goes back to the default after. Not on a
  // live check: the live page is never switched to take pictures.
  if (!live) await w.part('sign-in designs', async () => {
    const { theme, plain } = await import('./signin-designs')
    try {
      for (const design of ['card', 'photo'] as const) {
        await theme(baseURL!, { signinDesign: design })
        await page.goto('/')
        await expect(page.locator(`.sx-${design}`)).toBeVisible()
        await w.step(`signin-${design}`)
      }
    } finally {
      await plain(baseURL!)
    }
  })
  await w.part('public folder', async () => {
    await page.goto(`/s/${s.linkToken}`)
    await expect(page.getByText('sunset.png').first()).toBeVisible()
    await w.step('public-folder')
    await page.getByText('sunset.png').first().click()
    await page.waitForTimeout(800)
    await w.step('public-picture')
    // A notebook's link: the list, then a page.
    await page.goto(`/s/${s.notebookToken}`)
    await page.getByRole('button', { name: 'Minutes of the site visit' }).click()
    await expect(page.getByRole('article', { name: 'Minutes of the site visit' })).toBeVisible()
    await w.step('public-notebook-page')
  })
  await w.part('public missing', async () => {
    await page.goto('/s/doesnotexist1234')
    await w.step('public-missing')
  })
  await w.part('login flow page', async () => {
    const r = await (await request.newContext({ baseURL })).post('/index.php/login/v2', { headers: { 'User-Agent': 'Mobile audit' } })
    const url = (await r.json()).login as string
    await page.goto(url)
    await w.step('login-flow')
  })
  if (!live) await w.part('signing link', async () => {
    expect(s.signLink).toMatch(/\/sign\//)
    await page.goto(s.signLink)
    // Consent first (the disclosure), then a signature drawn with a finger.
    await expect(page.getByRole('heading', { name: 'Agree to sign electronically' })).toBeVisible({ timeout: 30_000 })
    await w.step('sign-link-consent')
    await page.getByRole('button', { name: 'Agree' }).click()
    await expect(page.getByTestId('page-1')).toBeVisible({ timeout: 30_000 })
    await w.step('sign-link')
    await fits(w, 'sign-link-document', page.locator('[data-testid=page-1]'))
    await w.step('sign-link-page', { full: true })
    const pad = page.getByTestId('sign-pad')
    await pad.scrollIntoViewIfNeeded()
    await fingerStroke(page, pad)
    await w.step('sign-link-drawn')
    await page.getByRole('button', { name: 'Use this' }).click()
    await expect(page.getByRole('img', { name: 'Your signature here' })).toBeVisible()
    await w.step('sign-link-ready')
    await signButton(page).click()
    await expect(page.getByText('Everyone has signed.')).toBeVisible({ timeout: 90_000 })
    await w.step('sign-link-done')
  })
  w.done()
})

test('shell: dashboard, menus, search, notifications', async ({ page, baseURL }, info) => {
  const w = new Walk(page, info)
  await start(page, baseURL!, info)
  await w.step('dashboard')
  await w.step('dashboard-full', { full: true, focus: false })
  await w.part('no access', async () => {
    for (const [path, name] of [['/spaces/no-such-space', 'space'], ['/deck/board/999999999', 'board'], ['/no-such-place', 'nothing']]) {
      await page.goto(path)
      await expect(page.locator('[data-no-access]')).toBeVisible()
      await w.step(`no-access-${name}`)
    }
  })
  await page.goto('/')
  await w.part('app menu', async () => {
    await page.getByRole('button', { name: 'Apps', exact: true }).click()
    await expect(page.getByRole('navigation', { name: 'All apps' })).toBeVisible()
    await w.step('app-menu')
    await page.keyboard.press('Escape')
  })
  await w.part('account menu', async () => {
    await page.getByRole('button', { name: 'Account menu' }).click()
    await expect(page.getByRole('dialog', { name: 'Account' })).toBeVisible()
    await w.step('account-menu')
    await page.keyboard.press('Escape')
  })
  await w.part('notifications', async () => {
    await page.getByRole('button', { name: 'Notifications' }).click()
    await page.waitForTimeout(400)
    await w.step('notifications')
    await page.keyboard.press('Escape')
  })
  await w.part('search', async () => {
    // A phone has a search button; wider headers show the box itself.
    const open = page.getByRole('button', { name: 'Search', exact: true })
    if (await open.isVisible()) await open.click()
    const box = page.getByRole('combobox', { name: 'Search' })
    await box.fill('report')
    await page.waitForTimeout(1200)
    await w.step('search-results', { focus: false })
    await page.keyboard.press('Escape')
    await page.keyboard.press('Escape')
  })
  await w.part('search page', async () => {
    // The search page: All, then one group (its tabs scroll in their row).
    await page.goto('/search?q=report')
    await page.waitForTimeout(1200)
    await w.step('search-page', { focus: false })
    await page.goto('/search?q=report&group=files')
    await page.waitForTimeout(800)
    await w.step('search-group', { focus: false })
    await page.goto('/')
  })
  await w.dialog('dashboard-customize', async () => { await page.getByRole('button', { name: 'Customize' }).click() }, 'Customize')
  w.done()
})

// Home's other two layouts (the shell's walk above is Files first, the
// default): each chosen through the page's own save of Appearance, then
// Home drawn in it.
test('home: Overview and Today, Upload\'s menu and From a link', async ({ page, baseURL }, info) => {
  const w = new Walk(page, info)
  const s = await start(page, baseURL!, info)
  const choose = async (layout: string) => {
    const a = await api(baseURL!, s.who, live?.password ?? password)
    await a.call('PUT', '/me/theming', { ...(await a.call('GET', '/me/theming')), homeLayout: layout })
    await a.dispose()
    await page.goto('/')
    if (layout !== 'instance') await expect(page.locator(`.home-${layout} .hm`)).toBeVisible()
  }
  try {
    for (const layout of ['overview', 'today']) {
      await w.part(`home ${layout}`, async () => {
        await choose(layout)
        await w.step(`home-${layout}`)
        await w.step(`home-${layout}-full`, { full: true, focus: false })
      })
    }
    // Upload's menu and its From a link dialog (Overview has the button).
    await choose('overview')
    await w.part('home upload menu', async () => {
      await page.locator('.hm').getByRole('button', { name: 'Upload', exact: true }).click()
      await expect(page.getByRole('menuitem', { name: 'From a link…' })).toBeVisible()
      await w.step('home-upload-menu')
      await page.keyboard.press('Escape')
    })
    await w.dialog('home-link-dialog', async () => {
      await page.locator('.hm').getByRole('button', { name: 'Upload', exact: true }).click()
      await page.getByRole('menuitem', { name: 'From a link…' }).click()
    }, 'From a link')
  } finally {
    await choose('instance').catch(() => {})
  }
  w.done()
})

test('header: nothing covered from 320 to 1440 px, upright and on its side; the app menu scrolls', async ({ page, baseURL }, info) => {
  const w = new Walk(page, info)
  await start(page, baseURL!, info)
  const start0 = page.viewportSize()!
  const faults: string[] = []
  for (const width of [320, 360, 375, 393, 414, 430, 568, 667, 720, 734, 768, 844, 932, 1023, 1024, 1280, 1440]) {
    for (const height of [390, 844]) {
      await page.setViewportSize({ width, height })
      await page.waitForTimeout(300)
      // The icon row is worked out again after a resize (a ResizeObserver
      // and a render): a fault must still be there a second later to count.
      if ((await barFaults(page)).length) await page.waitForTimeout(1000)
      for (const f of await barFaults(page)) faults.push(`${width}x${height}: ${f}`)
      // The landscape phone sizes where the header once overlapped, kept as pictures.
      if (height === 390 && (width === 734 || width === 844)) await page.screenshot({ path: `${auditDir}/${info.project.name}/header-${width}x${height}.png` })
    }
  }
  w.findings.push(...faults.map((d) => ({ step: 'header-sweep', kind: 'header', detail: d })))
  // On its side: the app menu opens, ends inside the window and reaches
  // its last entry by scrolling.
  for (const size of [{ width: 844, height: 390 }, { width: 667, height: 375 }, { width: 568, height: 320 }]) {
    await w.part(`app menu ${size.width}x${size.height}`, async () => {
      await page.setViewportSize(size)
      await page.goto('/files')
      await page.getByRole('button', { name: 'Apps', exact: true }).click()
      const menu = page.getByRole('navigation', { name: 'All apps' })
      await expect(menu).toBeVisible()
      const pop = page.locator('.launcher')
      const box = (await pop.boundingBox())!
      expect(box.y + box.height).toBeLessThanOrEqual(size.height + 1)
      await pop.locator('.launcher-body').evaluate((el) => el.scrollTo(0, el.scrollHeight))
      const last = page.locator('.launcher-body a').last()
      await expect(last).toBeInViewport()
      await w.step(`app-menu-${size.width}x${size.height}`, { focus: false })
      await page.keyboard.press('Escape')
    })
  }
  await page.setViewportSize(start0)
  w.done()
})

test('files: lists, menus, sidebar, viewers', async ({ page, baseURL }, info) => {
  const w = new Walk(page, info)
  await start(page, baseURL!, info)
  await page.goto('/files')
  await expect(page.getByRole('grid', { name: 'Files' }).getByRole('link', { name: 'Documents', exact: true })).toBeVisible()
  await w.step('files')
  await w.part('files nav', async () => { await openNav(page); await w.step('files-nav'); await closeNav(page) })
  await w.part('new menu', async () => {
    await page.getByRole('button', { name: 'New', exact: true }).click()
    await expect(page.getByRole('menu')).toBeVisible()
    await w.step('files-new-menu')
    await page.keyboard.press('Escape')
  })
  await w.dialog('files-new-folder', async () => {
    await page.getByRole('button', { name: 'New', exact: true }).click()
    await page.getByRole('menuitem', { name: 'New folder' }).click()
  })
  await w.part('row menu', async () => {
    await page.getByRole('button', { name: 'Actions for Documents' }).click()
    await expect(page.getByRole('menu')).toBeVisible()
    await w.step('files-row-menu')
    await page.keyboard.press('Escape')
  })
  await w.part('documents', async () => {
    await page.goto('/files/all/Documents')
    await expect(page.getByRole('link', { name: 'notes.txt', exact: true })).toBeVisible()
    await w.step('files-documents')
  })
  await w.part('details sidebar', async () => {
    await page.getByRole('button', { name: 'Actions for notes.txt' }).click()
    await page.getByRole('menuitem', { name: 'Details' }).click()
    const side = page.getByRole('complementary').first()
    await expect(side).toBeVisible()
    await w.step('files-details')
    // Sharing is open; each other section opened in turn (the pane is
    // one scroll, so the step measures all that is open).
    for (const name of ['Activity', 'Versions', 'Comments', 'Tags']) {
      const region = await section(side, name)
      await region.scrollIntoViewIfNeeded()
      await page.waitForTimeout(300)
      await w.step(`files-details-${name.toLowerCase()}`)
    }
    await side.getByRole('button', { name: 'Close' }).first().click()
  })
  await w.dialog('files-rename', async () => {
    await page.getByRole('button', { name: 'Actions for notes.txt' }).click()
    await page.getByRole('menuitem', { name: /^Rename/ }).click()
  })
  await w.part('selection', async () => {
    // The list's Select, in the head's menu on a phone (a press and hold
    // is selection.spec.ts's).
    const select = page.getByRole('button', { name: 'Select', exact: true }).locator('visible=true')
    if (await select.count()) await select.click()
    else {
      await page.getByRole('button', { name: 'Folder actions' }).click()
      await page.getByRole('menuitem', { name: 'Select' }).click()
    }
    await page.getByRole('checkbox', { name: 'Select notes.txt' }).check()
    await w.step('files-selection')
    await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Done' }).click()
  })
  await w.part('text viewer', async () => {
    await page.getByRole('link', { name: 'notes.txt', exact: true }).click()
    await page.waitForTimeout(800)
    await w.step('files-view-text')
    await page.getByRole('button', { name: 'Edit' }).click()
    await page.getByRole('textbox', { name: 'Text' }).click()
    await page.waitForTimeout(500)
    await w.step('files-text-edit', { focus: true })
    await page.keyboard.press('Escape')
  })
  await w.part('markdown', async () => {
    await page.getByRole('link', { name: 'Readme.md', exact: true }).click()
    await fits(w, 'files-markdown', page.locator('.md-doc, .md-stage').first())
    await w.step('files-markdown')
    await page.getByRole('button', { name: 'Edit' }).click()
    await page.waitForTimeout(500)
    await w.step('files-markdown-edit')
    await page.keyboard.press('Escape')
    await page.goto('/files/all/Documents')
  })
  await w.part('typst', async () => {
    await page.getByRole('link', { name: 'Letter.typ', exact: true }).click()
    await fits(w, 'files-typst', page.locator('.ty-page').first())
    await w.step('files-typst')
    await page.getByRole('button', { name: 'Edit' }).click()
    await page.getByRole('textbox', { name: 'Typst source' }).click()
    await page.waitForTimeout(500)
    await w.step('files-typst-edit', { focus: true })
    await page.keyboard.press('Escape')
    await page.goto('/files/all/Documents')
  })
  await w.part('pdf viewer', async () => {
    await page.getByRole('link', { name: 'Report.pdf', exact: true }).click()
    await page.waitForTimeout(1500)
    await fits(w, 'files-pdf', page.locator('canvas').first())
    await w.step('files-view-pdf')
    await page.keyboard.press('Escape')
    await page.goto('/files/all/Documents')
  })
  await w.part('csv viewer', async () => {
    await page.getByRole('link', { name: 'budget.csv', exact: true }).click()
    await page.waitForTimeout(800)
    await w.step('files-view-csv')
    await page.keyboard.press('Escape')
    await page.goto('/files/all/Documents')
  })
  await w.part('photos', async () => {
    await page.goto('/files/all/Photos')
    await page.getByRole('link', { name: 'sunset.png', exact: true }).first().click()
    await page.waitForTimeout(1000)
    await fits(w, 'files-picture', page.locator('.viewer img').first())
    await w.step('files-view-picture')
    await page.keyboard.press('Escape')
    // The view switch: in the row, or in the head's menu up to 380 px.
    const view = async (name: string) => {
      const b = page.getByRole('button', { name, exact: true }).locator('visible=true')
      if (await b.count()) return b.click()
      await page.getByRole('button', { name: 'Folder actions' }).click()
      await page.getByRole('menuitem', { name }).click()
    }
    await view('Grid')
    await w.step('files-photos-grid')
    await view('Timeline')
    await page.waitForTimeout(1200)
    await w.step('files-photos-timeline')
    await view('List')
  })
  await w.part('picture editor', async () => {
    await page.goto('/files/all/Photos')
    await page.getByRole('link', { name: 'sunset.png', exact: true }).first().click()
    // The editor needs the picture engine (scripts/build-image-engine.sh);
    // without it the viewer has no Edit button.
    const edit = page.getByRole('button', { name: 'Edit', exact: true })
    await expect(page.getByRole('button', { name: 'Close' }).first()).toBeVisible()
    if (!(await edit.isVisible())) {
      // Leave no viewer over the next steps.
      await page.goto('/files')
      return
    }
    await edit.click()
    await page.getByRole('tab', { name: 'Adjust' }).click()
    await page.waitForTimeout(500)
    await w.step('picture-editor-adjust')
    // The tool's first control begins below the picture, not under it.
    const stage = (await page.locator('.ed-stage').boundingBox())!
    const first = (await page.locator('.ed-tool .ed-slider').first().boundingBox())!
    if (first.y < stage.y + stage.height - 1) w.findings.push({ step: 'picture-editor-adjust', kind: 'panel-under-stage', detail: `first slider at ${Math.round(first.y)}, stage ends ${Math.round(stage.y + stage.height)}` })
    // The other tools a phone has, and Save's question.
    for (const [tab, step] of [['Rotate', 'picture-editor-rotate'], ['Text', 'picture-editor-text'], ['Colour', 'picture-editor-colour'], ['Export', 'picture-editor-export'], ['Resize', 'picture-editor-resize']]) {
      await page.getByRole('tab', { name: tab }).click()
      await page.waitForTimeout(300)
      await w.step(step)
    }
    await page.getByLabel('Width (px)', { exact: true }).fill('300')
    await page.getByRole('button', { name: 'Apply', exact: true }).click()
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await page.waitForTimeout(400)
    await w.step('picture-editor-save')
    await page.keyboard.press('Escape')
    // Leave the editor and the viewer behind it.
    await page.goto('/files')
  })
  for (const v of ['Recent', 'Favourites', 'Shared', 'Spaces', 'Tags', 'Trash']) {
    await w.part(`files view ${v}`, async () => {
      await openNav(page)
      await page.getByRole('link', { name: v, exact: true }).first().click()
      await page.waitForTimeout(600)
      await w.step(`files-${v.replace(/ /g, '-').toLowerCase()}`)
    })
  }
  // Shared's other two tabs (SharedView.tsx).
  for (const [tab, href] of [['by-you', '/files/shared/by-you'], ['links', '/files/shared/links']]) {
    await w.part(`files shared ${tab}`, async () => {
      await page.goto(href)
      await page.waitForTimeout(600)
      await w.step(`files-shared-${tab}`)
    })
  }
  await w.part('files settings', async () => {
    await openNav(page)
    await page.getByRole('button', { name: /Files settings/ }).click()
    await page.waitForTimeout(400)
    await w.step('files-settings')
    await page.keyboard.press('Escape')
  })
  w.done()
})

test('PDF workspace, the reader, Office', async ({ page, baseURL }, info) => {
  const w = new Walk(page, info)
  const s = await start(page, baseURL!, info)
  await w.part('pdf workspace', async () => {
    await page.goto(`/pdf/${s.ids.pdf}`)
    await fits(w, 'pdf-workspace', page.locator('.pdf-scroll canvas, .pdf-page').first())
    await w.step('pdf-workspace')
  })
  await w.part('pdf print', async () => {
    const bar = page.getByRole('toolbar', { name: 'PDF tools' })
    const more = bar.getByRole('button', { name: 'More', exact: true })
    if (await more.isVisible()) {
      await more.click()
      await bar.getByRole('button', { name: 'Print', exact: true }).click()
    } else await page.getByRole('button', { name: 'Print', exact: true }).click()
    const d = page.getByRole('dialog', { name: 'Print', exact: true })
    await d.getByRole('radio', { name: 'Pages', exact: true }).check()
    await w.step('pdf-print')
    await d.getByRole('button', { name: 'Cancel' }).click()
  })
  await w.part('pdf form', async () => {
    await page.goto(`/pdf/${s.ids.form}`)
    await expect(page.locator('.annotationLayer input').first()).toBeAttached({ timeout: 30_000 })
    await w.step('pdf-form')
  })
  await w.part('pdf tools', async () => {
    await page.goto('/pdf')
    await page.waitForTimeout(800)
    await w.step('pdf-tools')
    await page.goto('/pdf?tool=merge')
    await page.getByRole('option').first().click()
    await w.step('pdf-pick')
    await page.getByRole('button', { name: 'Add', exact: true }).click()
    await w.step('pdf-merge')
  })
  await w.part('reader pdf', async () => {
    await page.goto(`/reader/${s.ids.pdf}`)
    await fits(w, 'reader-pdf', page.locator('.rpdf canvas, .rpdf-page').first())
    await w.step('reader-pdf')
  })
  await w.part('reader epub', async () => {
    await page.goto(`/reader/${s.ids.epub}`)
    await page.waitForTimeout(1500)
    await fits(w, 'reader-epub', page.locator('.reader-scroll').first())
    await w.step('reader-epub')
  })
  // An audiobook's screen, its Bookmark sheet, and the small player over
  // the Library (not on live: the book is made in the run).
  if (!live) await w.part('reader audiobook', async () => {
    const id = await uploadFile(baseURL!, s.who, '/Documents/The Lighthouse.m4b', audiobooks().m4b)
    await page.goto(`/reader/${id}`)
    await expect(page.getByRole('heading', { name: 'The Lighthouse' })).toBeVisible({ timeout: 20_000 })
    await w.step('reader-audiobook')
    await page.getByRole('button', { name: 'Bookmark' }).click()
    await expect(page.getByRole('dialog', { name: 'Bookmark' })).toBeVisible()
    await w.step('reader-audiobook-bookmark')
    await page.getByRole('dialog', { name: 'Bookmark' }).getByRole('button', { name: 'Cancel' }).click()
    await page.locator('.reader-bar').getByRole('button', { name: 'More' }).click()
    await page.getByRole('menuitem', { name: 'Library' }).click()
    await expect(page.getByRole('region', { name: 'Audiobook' })).toBeVisible()
    await w.step('reader-audiobook-mini')
    await page.getByRole('button', { name: 'Close the audiobook' }).click()
  })
  await w.part('library', async () => {
    await page.goto('/files/library')
    await page.waitForTimeout(800)
    await w.step('library')
  })
  // The page archive (saved-pages.spec.ts); not on live, which has no
  // stand-in.
  if (!live) await w.part('saved-pages', async () => {
    await page.goto('/files/saved')
    await expect(page.getByRole('list', { name: 'Saved pages' })).toBeVisible()
    await w.step('saved-pages')
    await page.getByRole('button', { name: 'Save a link' }).click()
    await w.step('saved-pages-add')
    await page.keyboard.press('Escape')
    await page.getByRole('link', { name: 'A year in a small garden' }).click()
    await expect(page.getByRole('article')).toBeVisible()
    await w.step('saved-page-text')
    await page.getByRole('tab', { name: 'As saved' }).click()
    await w.step('saved-page-as-saved', { focus: false })
  })
  await w.part('office', async () => {
    await page.goto(`/office/${s.ids.docx}`)
    await page.waitForTimeout(1500)
    await w.step('office', { focus: false })
  })
  w.done()
})

test('calendar, contacts, tasks', async ({ page, baseURL }, info) => {
  const w = new Walk(page, info)
  const s = await start(page, baseURL!, info)
  // A busy day: events at the same hour, more than a month's cell shows,
  // and one across days. With two events in all, a week drawn over the
  // next day and a month of words on words passed (2026-12-22).
  const a = await api(baseURL!, s.who, live?.password ?? password)
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  const day = (o: number) => { const d = new Date(); d.setUTCDate(d.getUTCDate() + o); return d.toISOString().slice(0, 10) }
  for (const title of ['Call with Olu', 'Dentist', 'Budget review', 'Tea with Ana']) await a.call('POST', `/pim/calendars/${cal}/events`, { title, start: `${day(0)}T09:00:00`, end: `${day(0)}T10:00:00`, timeZone: 'UTC' })
  await a.call('POST', `/pim/calendars/${cal}/events`, { title: 'Conference in Edinburgh', start: day(0), end: day(3), allDay: true })
  await a.dispose()
  await page.goto('/calendar')
  await page.waitForTimeout(800)
  await w.step('calendar')
  for (const v of ['Day', 'Week', 'Month', 'Agenda']) {
    await w.part(`calendar ${v}`, async () => {
      await page.getByRole('tablist', { name: 'View' }).getByRole('tab', { name: v, exact: true }).click()
      await page.waitForTimeout(500)
      await w.step(`calendar-${v.toLowerCase()}`)
    })
  }
  await w.part('calendar nav', async () => { await openNav(page); await w.step('calendar-nav'); await closeNav(page) })
  await w.dialog('calendar-new-event', async () => { await page.getByRole('button', { name: 'New event' }).first().click() })
  await w.part('calendar event', async () => {
    await page.getByRole('tablist', { name: 'View' }).getByRole('tab', { name: 'Agenda', exact: true }).click()
    await page.getByRole('button', { name: /^Quarterly planning workshop/ }).first().click()
    await page.waitForTimeout(500)
    await w.step('calendar-event')
    await page.keyboard.press('Escape')
  })

  await page.goto('/contacts')
  await page.waitForTimeout(800)
  await w.step('contacts')
  await w.part('contact', async () => {
    await page.getByRole('listitem').filter({ hasText: 'Maximiliana' }).first().click()
    await page.waitForTimeout(400)
    await w.step('contacts-open')
    await page.getByRole('button', { name: 'Edit' }).click()
    await page.waitForTimeout(400)
    await w.step('contacts-edit')
    await page.getByRole('button', { name: 'Cancel' }).first().click()
  })
  await w.part('contacts nav', async () => { await page.goto('/contacts'); await openNav(page); await w.step('contacts-nav'); await closeNav(page) })

  await page.goto('/tasks')
  await page.waitForTimeout(800)
  await w.step('tasks')
  await w.part('task', async () => {
    await page.getByText('Book train tickets').first().click()
    await page.waitForTimeout(400)
    await w.step('tasks-open')
    await page.keyboard.press('Escape')
  })
  await w.part('task menu', async () => {
    await page.getByRole('button', { name: /^Actions for “Send the invoice”/ }).first().click()
    await expect(page.getByRole('menu')).toBeVisible()
    await w.step('tasks-row-menu')
    await page.keyboard.press('Escape')
  })
  await w.part('task quick add', async () => {
    const add = page.getByRole('textbox', { name: 'Add a task' }).first()
    await add.fill('Call the bank tomorrow 9am every mon p1 @money')
    await expect(page.getByLabel('Read as')).toBeVisible()
    await w.step('tasks-quick-add')
    await add.fill('')
  })
  await w.part('tasks upcoming', async () => {
    await openNav(page)
    await page.getByRole('navigation', { name: 'Task lists' }).getByRole('button', { name: /^Upcoming/ }).click()
    await page.waitForTimeout(400)
    await w.step('tasks-upcoming')
  })
  w.done()
})

test('appointments: pages, editor, bookings, polls, the public pages', async ({ page, baseURL, browser }, info) => {
  const w = new Walk(page, info)
  // An account of its own (the shared seed needs the PDF engine): a
  // booking page and a poll (nothing is booked or answered here, so
  // nothing is mailed, on live either).
  const who = live?.user ?? unique(info, 'mobappt')
  if (!live) await makeUser(baseURL!, who, { displayName: 'Morgan Featherstonehaugh-Whitley', email: `${who}@hearth.test` })
  await signIn(page, who, live?.password ?? password)
  await signedIn(page)
  const a = await api(baseURL!, who, live?.password ?? password)
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  const nine = [{ from: '09:00', to: '17:00' }]
  const pg = await a.call('POST', '/appointments/pages', { title: 'Consultation about the extension at the back of the house', active: true, calendarId: cal, rules: {
    description: 'Bring the drawings if you have them.', durations: [30, 60], location: '', link: '',
    meet: [{ kind: 'link', location: 'The Old Mill, 12 River Road, Cambridge CB1 2AB', link: 'https://meet.example.net/a-very-long-meeting-room-name' }, { kind: 'call' }, { kind: 'callMe', phone: '+44 20 7946 0000' }],
    questions: [{ label: 'What would you like to discuss?', required: true }], busyCalendars: [cal], zone: 'Europe/London',
    weekly: [[], nine, nine, nine, nine, nine, []], overrides: [], bufferBefore: 0, bufferAfter: 0, minNotice: 0, maxPerDay: 0, horizon: 30, step: 30, reminder: 60 } })
  const at = (o: number, h: number) => new Date(Date.UTC(new Date().getUTCFullYear(), new Date().getUTCMonth(), new Date().getUTCDate() + o, h)).toISOString()
  const poll = await a.call('POST', '/appointments/polls', { title: 'Team dinner before the holidays', description: '', location: 'The Old Mill', zone: 'Europe/London', calendarId: cal,
    options: [{ start: at(3, 18), end: at(3, 20) }, { start: at(4, 18), end: at(4, 20) }] })
  await a.call('POST', `/pim/calendars/${cal}/events`, { title: 'The extension at the back of the house, second look at the drawings', start: at(2, 9).slice(0, 19), end: at(2, 10).slice(0, 19), timeZone: 'UTC', location: 'https://us02web.zoom.us/j/5550100?pwd=a-very-long-password-in-the-address-of-the-meeting' })
  // An interview day with long names, worked out.
  const iv = (await a.call('POST', '/interviews', { title: 'Family medicine residency, second day of interviews', day: at(9, 9).slice(0, 10), zone: 'America/New_York' })).id as number
  await a.call('POST', `/interviews/${iv}/rooms`, { name: 'Room 1', people: [{ name: 'Dr. Bartholomew Featherstonehaugh-Cholmondeley', email: 'bartholomew.featherstonehaugh@example.org' }] })
  const ivDay = await a.call('POST', `/interviews/${iv}/applicants`, { people: [{ name: 'Maximiliana Oluwaseun-Vandenberghe', email: 'maximiliana.oluwaseun@example.org' }, { name: 'Bo Li', email: 'bo@example.org' }] })
  await a.call('POST', `/interviews/${iv}/timetable`)
  const ivSeason = (await a.call('POST', '/interview-seasons', { title: 'Family medicine residency 2027-28, categorical track' })).id as number
  await a.call('PUT', `/interviews/${iv}/season`, { season: ivSeason })
  const ivOpen = (await a.call('PUT', `/interview-seasons/${ivSeason}/days/${iv}`, { places: 1 })) as { applicants: { link: string }[] }
  const ivDates = new URL(ivOpen.applicants[0].link).pathname
  await a.dispose()
  for (const [path, name] of [['/appointments', 'appointments'], ['/appointments/bookings', 'appointments-bookings'], ['/appointments/bookings/past', 'appointments-bookings-past'], ['/appointments/polls', 'appointments-polls'],
    [`/appointments/pages/${pg.id}`, 'appointments-editor'], ['/appointments/polls/new', 'appointments-poll-new'], [`/appointments/polls/${poll.id}`, 'appointments-poll']]) {
    await w.part(name, async () => {
      await page.goto(path)
      await page.waitForTimeout(700)
      await w.step(name)
    })
  }
  // Meetings (screens/meetings): the lists, one of them, Meet now.
  await w.part('meetings', async () => {
    await page.goto('/meetings')
    await expect(page.getByRole('link', { name: 'Join The extension at the back of the house, second look at the drawings' })).toBeVisible()
    await w.step('meetings-coming')
    await page.getByRole('link', { name: 'The extension at the back of the house, second look at the drawings', exact: true }).click()
    await expect(page.getByLabel('Meeting link')).toBeVisible()
    await w.step('meetings-one')
    await page.goto('/meetings/past')
    await page.waitForTimeout(700)
    await w.step('meetings-past')
    await page.goto('/meetings')
    await page.getByRole('button', { name: 'Meet now' }).click()
    await expect(page.getByRole('dialog', { name: 'Meet now' })).toBeVisible()
    await page.waitForTimeout(400)
    await w.step('meetings-start')
  })
  // Interview days (screens/interviews): the list, one day and its editors.
  await w.part('interviews', async () => {
    await page.goto('/meetings/interviews')
    await expect(page.getByRole('link', { name: 'Family medicine residency 2027-28, categorical track' })).toBeVisible()
    await w.step('interviews-list')
    await page.goto(`/meetings/interviews/season/${ivSeason}/days`)
    await expect(page.getByRole('link', { name: 'Family medicine residency, second day of interviews' })).toBeVisible()
    await w.step('interviews-season-days')
    await page.goto(`/meetings/interviews/season/${ivSeason}`)
    await page.getByRole('button', { name: /^Maximiliana/ }).click()
    await expect(page.getByLabel('Interview day')).toBeVisible()
    await page.waitForTimeout(400)
    await w.step('interviews-season-applicant')
    await page.goto(`/meetings/interviews/season/${ivSeason}`)
    await expect(page.getByRole('button', { name: /^Maximiliana/ })).toBeVisible()
    await w.step('interviews-season')
    await page.goto(`/meetings/interviews/season/${ivSeason}/scores`)
    await expect(page.getByRole('button', { name: /^Move Maximiliana/ })).toBeVisible()
    await w.step('interviews-season-scores')
    await page.goto(ivDates)
    await expect(page.getByRole('region', { name: 'Your date' })).toBeVisible()
    await w.step('interviews-dates')
    await page.goto(`/meetings/interviews/${iv}`)
    await expect(page.getByText('No clashes')).toBeVisible()
    await w.step('interviews-day')
    for (const [button, dialog] of [['Times', 'Times'], ['Rooms', 'Rooms'], ['Applicants', 'Applicants']]) {
      await page.getByRole('button', { name: button }).first().click()
      await expect(page.getByRole('dialog', { name: dialog })).toBeVisible()
      await page.waitForTimeout(400)
      await w.step(`interviews-${dialog.toLowerCase()}`)
      if (dialog === 'Applicants') {
        await page.getByRole('dialog', { name: dialog }).getByRole('button', { name: /^Maximiliana/ }).click()
        await expect(page.getByLabel('Email')).toBeVisible()
        await page.waitForTimeout(400)
        await w.step('interviews-applicant')
      }
      await page.goto(`/meetings/interviews/${iv}`)
      await expect(page.getByText('No clashes')).toBeVisible()
    }
    await page.locator('.iv-table .iv-press').first().getByRole('button').click()
    await page.waitForTimeout(400)
    await w.step('interviews-place')
    await page.goto(`/meetings/interviews/${iv}/today`)
    await expect(page.getByRole('button', { name: 'Message everyone' })).toBeVisible()
    await w.step('interviews-today')
    await page.goto(`/meetings/interviews/${iv}/scores`)
    await page.getByRole('button', { name: /^Maximiliana/ }).click()
    await w.step('interviews-scores')
    await page.getByRole('button', { name: 'Set up scoring' }).click()
    await expect(page.getByLabel('Criterion 1', { exact: true })).toBeVisible()
    await page.waitForTimeout(400)
    await w.step('interviews-scoring')
  })
  await w.part('appointments nav', async () => { await page.goto('/appointments'); await openNav(page); await w.step('appointments-nav'); await closeNav(page) })
  // The public pages, as someone without an account opens them.
  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const pub = await ctx.newPage()
  const pw = new Walk(pub, info)
  await pw.part('interviews public', async () => {
    await pub.goto(new URL(ivDay.applicants[0].link).pathname)
    await expect(pub.getByRole('heading', { level: 1, name: 'Maximiliana Oluwaseun-Vandenberghe' })).toBeVisible()
    await pw.step('interviews-mine')
    await pub.goto(new URL(ivDay.rooms[0].people[0].link).pathname)
    await pub.getByRole('button', { name: 'Scores for Maximiliana Oluwaseun-Vandenberghe' }).click()
    await expect(pub.getByLabel('Notes')).toBeVisible()
    await pw.step('interviews-sheet')
  })
  await pw.part('appointments public', async () => {
    await pub.goto(pg.url)
    await expect(pub.locator('.days')).toBeVisible()
    await pw.step('appointments-public-month')
    await pickDay(pub)
    await pw.step('appointments-public-day')
    await pickTime(pub)
    await expect(pub.getByLabel('Email')).toBeVisible()
    await pw.step('appointments-public-form')
    // The number asked for with its way.
    await pub.getByRole('radio', { name: /calls you/ }).check()
    await pw.step('appointments-public-phone')
    await pub.goto(poll.url)
    await pw.step('appointments-public-poll')
  })
  await ctx.close()
  pw.done()
  w.done()
})

test('a space published to the web', async ({ baseURL, browser }, info) => {
  // Its own team and space (internal/spaces publish.go); not on live,
  // where it would leave a team behind in someone's account.
  test.skip(!!live, 'makes a team')
  const who = unique(info, 'mobpub')
  await makeUser(baseURL!, who, { displayName: 'Morgan Featherstonehaugh-Whitley' })
  const a = await api(baseURL!, who, password)
  const team = (await a.call('POST', '/teams', { name: 'The regional planning and infrastructure coordination office' })).team
  const space = await a.call('GET', `/space-of-team/${team.id}`)
  const sp = `/spaces/${space.id}`
  const text = (t: string) => ({ blocks: [{ id: 'wiki', kind: 'text', span: 3, text: t }] })
  const top = await a.call('POST', `${sp}/pages`, { kind: 'wiki', title: 'How we plan roads, bridges and footpaths across the northern districts',
    content: text('## Before you start\nRead [[Glossary]]. A long word: Donaudampfschifffahrtsgesellschaftskapitän.\n\n| Step | Who | When |\n| --- | --- | --- |\n| Survey the ground and the drainage | Engineers | Spring |\n\n```\nsome-long-command --with-a-very-long-flag-name=value-that-does-not-wrap\n```') })
  await a.call('POST', `${sp}/pages`, { kind: 'wiki', title: 'Glossary', parentId: top.id, content: text('Words we use.') })
  await a.call('PUT', `${sp}/pages/${top.id}/look`, { icon: '🛣️', isTemplate: false })
  const open = await a.call('POST', `${sp}/public-links`, { kind: 'wiki' })
  const locked = await a.call('POST', `${sp}/public-links`, { kind: 'page', pageId: top.id, password: 'a long test password' })
  await a.dispose()
  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const pub = await ctx.newPage()
  const pw = new Walk(pub, info)
  await pw.part('published space', async () => {
    await pub.goto(open.path)
    await pw.step('published-contents')
    await pub.goto(`${open.path}/${top.slug}`)
    await expect(pub.getByRole('heading', { level: 1 })).toBeVisible()
    await pw.step('published-page')
    await pub.getByRole('navigation', { name: 'Wiki pages' }).getByRole('link', { name: 'Glossary' }).click()
    await pw.step('published-nav')
    await pub.goto(`${open.path}?q=bridges`)
    await pw.step('published-search')
    await pub.goto(locked.path)
    await pw.step('published-password')
  })
  await ctx.close()
  pw.done()
})

test('notes, teams, spaces', async ({ page, baseURL }, info) => {
  const w = new Walk(page, info)
  const s = await start(page, baseURL!, info)
  await w.part('notes', async () => {
    await page.goto('/notes')
    await page.waitForTimeout(800)
    await w.step('notes')
    await page.goto(`/notes/s/${s.diary}`)
    await expect(page.getByRole('group', { name: 'Days' })).toBeVisible()
    await w.step('notes-diary')
    await page.goto(`/notes/p/${s.notePage}`)
    const ed = page.getByRole('textbox', { name: 'Page text' })
    await expect(ed).toBeVisible()
    await ed.click()
    await page.keyboard.type('A line typed on a phone, with a long word: Donaudampfschifffahrtsgesellschaftskapitän.')
    await fits(w, 'notes-page', page.locator('.note-sheet, .ProseMirror').first())
    await w.step('notes-page')
    // A drawing, in Draw with the pen's tools out (the ink editor).
    await page.keyboard.press('Enter')
    await page.getByRole('button', { name: 'Ink (draw with a pen)' }).click()
    const ink = page.locator('.note-ink').last()
    await expect(ink.locator('.ink-canvas')).toHaveClass(/tool-/, { timeout: 15_000 })
    // Pressed in the page, as a finger does: Playwright's click scrolls
    // every box up to the page itself first, which a tap never does.
    await ink.getByRole('button', { name: 'Draw', exact: true }).evaluate((b: HTMLButtonElement) => b.click())
    await expect(ink.getByRole('button', { name: 'Draw', exact: true })).toHaveAttribute('aria-pressed', 'true')
    await w.step('notes-ink')
  })
  await w.dialog('notes-import', async () => {
    await page.goto('/notes')
    await openNav(page)
    await page.getByRole('button', { name: /Import notes/ }).click()
  })
  await w.part('teams', async () => {
    await page.goto('/teams')
    await page.waitForTimeout(600)
    await w.step('teams')
    await page.goto(`/teams/${s.team}`)
    await page.waitForTimeout(600)
    await w.step('teams-team')
  })
  for (const sub of ['', '/pages', '/news', '/wiki', '/members', '/contents', '/settings', '/search', '/search?q=plan']) {
    await w.part(`space ${sub || 'home'}`, async () => {
      await page.goto(`/spaces/${s.space}${sub}`)
      await page.waitForTimeout(800)
      if (sub === '') await fits(w, 'space-home', page.locator('.app-content').first())
      await w.step(`space${sub.replace(/[/?=]/g, '-') || '-home'}`)
    })
  }
  await w.part('spaces', async () => {
    await page.goto('/spaces')
    await page.waitForTimeout(600)
    await w.step('spaces')
  })
  w.done()
})

test('tables: home, a table, a record', async ({ page, baseURL }, info) => {
  const w = new Walk(page, info)
  const who = live?.user ?? unique(info, 'mobtab')
  if (!live) await makeUser(baseURL!, who, { displayName: 'Morgan Featherstonehaugh-Whitley' })
  await signIn(page, who, live?.password ?? password)
  await signedIn(page)
  const a = await api(baseURL!, who, live?.password ?? password)
  const t = await a.call('POST', '/tables', { title: 'Moving the offices to the new building in the northern districts', template: 'tasks' })
  await a.call('POST', `/tables/${t.id}/rows`, { rows: [
    { title: 'A very long task title that has to wrap or cut cleanly on a narrow screen', status: 'In progress', priority: 'High', due_date: '2026-12-01' },
    { title: 'Kitchen', status: 'Not started' }] })
  await a.dispose()
  await w.part('tables', async () => { await page.goto('/tables'); await page.waitForTimeout(600); await w.step('tables') })
  await w.part('tables-table', async () => { await page.goto(`/tables/${t.id}`); await page.waitForTimeout(800); await w.step('tables-table') })
  await w.dialog('tables-filter', async () => {
    await page.goto(`/tables/${t.id}`)
    await page.getByRole('button', { name: /^Filter/ }).click()
  })
  await w.part('tables-record', async () => {
    await page.goto(`/tables/${t.id}`)
    await page.getByText('Kitchen').first().click()
    await page.waitForTimeout(500)
    await w.step('tables-record')
  })
  w.done()
})

test('forms: home, the questions, the answers, the settings', async ({ page, baseURL }, info) => {
  const w = new Walk(page, info)
  const who = live?.user ?? unique(info, 'mobform')
  if (!live) await makeUser(baseURL!, who, { displayName: 'Morgan Featherstonehaugh-Whitley' })
  await signIn(page, who, live?.password ?? password)
  await signedIn(page)
  const a = await api(baseURL!, who, live?.password ?? password)
  const f = await a.call('POST', '/forms', { title: 'A survey of the members about the season and the new training ground' })
  await a.call('PUT', `/forms/${f.id}`, { version: f.version, title: f.title, body: { sections: [{ id: 's1', questions: [
    { id: 'a', kind: 'single', title: 'Which of the training evenings during the week suits you best, all things considered?', choices: ['Monday', 'Wednesday', 'A very long choice that has to wrap on a narrow screen'] },
    { id: 'b', kind: 'scale', title: 'How was the season?', min: 0, max: 10, lowLabel: 'Poor', highLabel: 'Great' },
    { id: 'c', kind: 'grid', title: 'Facilities', rows: ['Pitch', 'Changing rooms'], choices: ['Good', 'Fair', 'Poor'] },
  ] }] } })
  await a.call('PUT', `/forms/${f.id}/settings`, { state: 'open', audience: 'anyone' })
  await a.dispose()
  await w.part('forms', async () => { await page.goto('/forms'); await page.waitForTimeout(600); await w.step('forms') })
  await w.part('forms-questions', async () => {
    await page.goto(`/forms/${f.id}`)
    await page.getByRole('button', { name: /^Edit question: Which/ }).click()
    await page.waitForTimeout(500)
    await w.step('forms-questions')
  })
  await w.part('forms-answers', async () => { await page.goto(`/forms/${f.id}/answers`); await page.waitForTimeout(600); await w.step('forms-answers') })
  await w.part('forms-settings', async () => { await page.goto(`/forms/${f.id}/settings`); await page.waitForTimeout(600); await w.step('forms-settings') })
  w.done()
})

test('passwords', async ({ page, baseURL }, info) => {
  const w = new Walk(page, info)
  await start(page, baseURL!, info)
  await page.goto('/passwords')
  await page.waitForTimeout(800)
  await w.step('passwords')
  // With a test Vaultwarden (scripts/test.sh --keep): a vault, an item.
  if (process.env.TEST_VAULTWARDEN_URL) {
    await w.part('passwords vault', async () => {
      await page.getByLabel('Vault password', { exact: true }).fill('Fake vault pass phrase 1')
      await page.getByLabel('Repeat the vault password').fill('Fake vault pass phrase 1')
      await page.getByRole('button', { name: 'Create vault' }).click()
      await expect(page.getByRole('heading', { name: 'All items', level: 1 })).toBeVisible({ timeout: 30_000 })
      await w.step('passwords-list')
      await openNav(page)
      await page.getByRole('button', { name: 'New item' }).click()
      await page.getByRole('menuitem', { name: 'Login' }).click()
      await page.waitForTimeout(500)
      await w.step('passwords-new-login')
    })
  }
  w.done()
})

test('photos and deck', async ({ page, baseURL }, info) => {
  const w = new Walk(page, info)
  await start(page, baseURL!, info)
  await w.part('photos', async () => {
    await page.goto('/photos')
    await page.waitForTimeout(1200)
    await w.step('photos')
  })
  // Photos' Immich side, on the stand-in (never on a live Hearth).
  if (!live) await w.part('photos, Immich', async () => {
    const { defaultUrl } = await page.evaluate(() => fetch('/api/v1/immich').then((r) => r.json()))
    await page.goto('/settings/immich')
    await expect(page.getByLabel('Address')).toHaveValue(defaultUrl)
    await page.getByLabel('API key').fill('standin-immich-large')
    await page.getByRole('button', { name: 'Connect' }).click()
    await expect(page.getByRole('button', { name: 'Disconnect' })).toBeVisible()
    await page.goto('/photos')
    await page.getByRole('tab', { name: 'Immich' }).click()
    await expect(page.locator('.ph-tile img.in').first()).toBeVisible()
    await w.step('photos-immich')
    for (const im of ['albums', 'people', 'search&q=beach']) {
      await page.goto(`/files?view=timeline&im=${im}`)
      await page.waitForTimeout(1200)
      await w.step(`photos-immich-${im.split('&')[0]}`)
    }
    await page.goto('/files?view=timeline&photo=1')
    await expect(page.getByRole('dialog', { name: 'Photo' })).toBeVisible()
    await w.step('photos-immich-photo')
  })
  await w.part('deck', async () => {
    await page.goto('/deck')
    await page.waitForTimeout(800)
    await w.step('deck')
  })
  w.done()
})

test('talk, references, devices, a deck board', async ({ page, baseURL }, info) => {
  const w = new Walk(page, info)
  await start(page, baseURL!, info)
  await w.part('talk', async () => {
    await page.goto('/talk')
    await page.waitForTimeout(800)
    await w.step('talk')
  })
  // Talk's New is a menu (a chat, a conversation, Browse, Note to self).
  await w.dialog('talk-new-chat', async () => {
    await page.getByRole('button', { name: 'New', exact: true }).first().click()
    await page.getByRole('menuitem', { name: 'New chat' }).click()
  }, 'New chat')
  // A chat open: the whole screen with its own header and the composer
  // (Note to self, a message in it), and the + menu.
  await w.part('talk room', async () => {
    await page.goto('/talk')
    await page.getByRole('button', { name: 'New', exact: true }).first().click()
    await page.getByRole('menuitem', { name: 'Note to self' }).click()
    await page.getByRole('heading', { name: 'Note to self', level: 1 }).waitFor()
    await page.getByRole('textbox', { name: 'Message' }).fill('Buy milk')
    await page.getByRole('button', { name: 'Send', exact: true }).click()
    await page.locator('.talk-msg').filter({ hasText: 'Buy milk' }).waitFor()
    await w.step('talk-room')
    await page.getByRole('button', { name: 'Add', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Smart picker' }).waitFor()
    await w.step('talk-plus-menu')
    await page.keyboard.press('Escape')
  })
  await w.part('references', async () => {
    await page.goto('/references')
    await page.waitForTimeout(800)
    await w.step('references')
  })
  await w.dialog('references-add', async () => { await (await nav(page, 'References')).getByRole('button', { name: 'Add reference' }).click() }, 'Add references')
  await w.part('devices', async () => {
    await page.goto('/connect')
    await page.waitForTimeout(800)
    await w.step('devices')
  })
  await w.part('deck board', async () => {
    await page.goto('/deck')
    await (await nav(page, 'Boards')).getByRole('button', { name: 'New board' }).click()
    const d = page.getByRole('dialog', { name: 'New board' })
    await w.step('deck-new-board')
    await d.getByLabel('Title').fill(`Garden ${Date.now().toString(36)}`)
    await d.getByRole('button', { name: 'Create' }).click()
    await page.getByRole('button', { name: 'Add stack' }).first().click()
    const input = page.getByLabel('Stack title')
    await input.fill('To do')
    await input.press('Enter')
    await input.press('Escape')
    await page.getByRole('button', { name: 'Add card' }).first().click()
    const t = page.getByLabel('Card title')
    await t.fill('Plant the tomatoes along the south fence before the frost')
    await t.press('Enter')
    await t.press('Escape')
    await w.step('deck-board')
    await page.getByRole('article', { name: /Plant the tomatoes/ }).click()
    await page.waitForTimeout(600)
    await w.step('deck-card')
  })
  w.done()
})

test('mail: list, a message, compose', async ({ page, baseURL }, info) => {
  const list = boxes()
  const w = new Walk(page, info)
  const s = await start(page, baseURL!, info)
  // Two mailboxes, so the phone's mailbox sheet has a choice to show.
  await connect(baseURL!, s.who, password, [list[0], list[2]])
  await deliver(list[0], message({ from: list[1].login, fromName: 'The Very Long Named Newsletter of Example Shop International', to: list[0].login,
    subject: `Phones ${s.who}: an extraordinarily long subject line that goes on and on`, html: '<h1>Sale</h1><p>Everything <b>half price</b>.</p><table width="900"><tr><td>a wide table</td></tr></table>', text: 'Sale' }))
  await page.goto('/mail')
  await expect(page.getByRole('option').filter({ hasText: `Phones ${s.who}` })).toBeVisible({ timeout: 30_000 })
  await w.step('mail')
  await w.part('mail message', async () => {
    await page.getByRole('option').filter({ hasText: `Phones ${s.who}` }).click()
    await page.waitForTimeout(1000)
    // Wider than a phone, mail shows the list and the message side by side.
    if (page.viewportSize()!.width <= 720) await fits(w, 'mail-message', page.locator('.mail-reader-scroll, .mail-reader').first())
    await w.step('mail-message')
  })
  // The sender's card (Person.tsx): a sheet on a phone.
  await w.part('mail person card', async () => {
    await page.getByRole('region', { name: 'Conversation' }).getByRole('button', { name: /^The Very Long Named Newsletter/ }).first().click()
    await expect(page.getByRole('dialog', { name: /^The Very Long Named Newsletter/ })).toBeVisible()
    await page.waitForTimeout(300)
    await w.step('mail-person-card')
    await page.keyboard.press('Escape')
  })
  await w.part('mail compose', async () => {
    await page.goto('/mail')
    await page.getByRole('button', { name: 'New message' }).filter({ visible: true }).first().click()
    await page.waitForTimeout(600)
    await w.step('mail-compose')
    await page.keyboard.press('Escape')
  })
  await w.part('mail nav', async () => { await openNav(page); await w.step('mail-nav'); await closeNav(page) })
  // The phone's mailbox switcher (Mail's own header); wider screens list
  // the mailboxes in the sidebar instead.
  if (page.viewportSize()!.width <= 720) {
    await w.part('mail mailboxes sheet', async () => {
      await page.getByRole('button', { name: 'Mailboxes', exact: true }).click()
      await expect(page.getByRole('dialog', { name: 'Mailboxes' })).toBeVisible()
      await page.waitForTimeout(300)
      await w.step('mail-mailboxes-sheet')
      await page.keyboard.press('Escape')
    })
  }
  w.done()
})

test('copilot: panel and full screen', async ({ page, baseURL }, info) => {
  test.skip(!process.env.E2E_COPILOT_STANDIN && !process.env.E2E_COPILOT_MODEL, 'needs E2E_COPILOT_STANDIN=1 (the stand-in model)')
  const w = new Walk(page, info)
  await start(page, baseURL!, info)
  await page.goto('/files')
  await w.part('copilot panel', async () => {
    await page.getByRole('button', { name: 'Copilot', exact: true }).click()
    const panel = page.getByRole('complementary', { name: 'Copilot' })
    await expect(panel).toBeVisible()
    await w.step('copilot-panel')
    await panel.getByRole('textbox', { name: 'Ask the Copilot' }).fill('What is in my documents?')
    await sendChat(page, panel.locator('.cp-composer'))
    await page.waitForTimeout(2500)
    await w.step('copilot-panel-answer')
    await page.keyboard.press('Escape')
  })
  await w.part('copilot full', async () => {
    await page.goto('/copilot')
    await page.waitForTimeout(800)
    await w.step('copilot')
  })
  // The chat history, with folders and chats of several months, in the
  // drawer and in the panel.
  await madeUpChats(page)
  await w.part('copilot side', async () => {
    await page.goto('/copilot')
    await (await nav(page, 'Chats')).getByRole('button', { name: 'Cardiology', exact: true }).click()
    await expect(page.getByRole('link', { name: 'ECG leads' })).toBeVisible()
    await w.step('copilot-side')
  })
  await w.part('copilot panel side', async () => {
    await page.goto('/deck')
    await page.getByRole('button', { name: 'Copilot', exact: true }).click()
    await page.getByRole('complementary', { name: 'Copilot' }).getByRole('button', { name: 'Chats', exact: true }).click()
    await expect(page.getByRole('button', { name: 'Portugal trip', exact: true })).toBeVisible()
    await w.step('copilot-panel-side')
  })
  w.done()
})

test('signing: lists, a request, signing yourself', async ({ page, baseURL }, info) => {
  const w = new Walk(page, info)
  const s = await start(page, baseURL!, info)
  await w.part('signing', async () => {
    await page.goto('/pdf/signing')
    await page.waitForTimeout(800)
    await w.step('signing')
  })
  await w.part('signing new request', async () => {
    await page.goto(`/pdf/signing/new?file=${s.ids.pdf}`)
    await expect(page.getByRole('heading', { name: /Request signatures/ })).toBeVisible()
    await w.step('signing-new-request')
  })
  await w.part('sign yourself', async () => {
    await page.goto(`/pdf/signing/sign?file=${s.ids.pdf}`)
    await page.waitForTimeout(1000)
    await w.step('signing-yourself')
    const add = page.getByRole('button', { name: 'New signature' })
    if (await add.isVisible()) {
      await add.click()
      const dlg = page.getByRole('dialog', { name: 'Add a signature' })
      await expect(dlg).toBeVisible()
      await fingerStroke(page, page.getByTestId('sign-pad'))
      await w.step('signing-yourself-draw')
      await page.keyboard.press('Escape')
    }
  })
  w.done()
})

test('settings and administration: every section', async ({ page, baseURL }, info) => {
  const w = new Walk(page, info)
  await start(page, baseURL!, info)
  // Every section the navigation lists, as Settings draws them.
  await page.goto('/settings')
  await openNav(page)
  const sections = await page.getByRole('navigation', { name: 'Settings' }).getByRole('link').evaluateAll((as) => as.map((a) => a.getAttribute('href')!))
  await closeNav(page)
  expect(sections.length).toBeGreaterThan(5)
  for (const href of sections) {
    await w.part(`settings ${href}`, async () => {
      await page.goto(href)
      await page.waitForTimeout(600)
      await w.step(`settings-${href.split('/').pop()}`)
    })
  }
  await w.part('settings nav', async () => { await openNav(page); await w.step('settings-nav'); await closeNav(page) })

  if (live) return w.done()
  await page.context().clearCookies()
  await signIn(page, 'admin', process.env.E2E_ADMIN_PASSWORD!)
  await signedIn(page)
  await page.goto('/admin')
  await openNav(page)
  const admin = await page.getByRole('navigation', { name: 'Administration' }).getByRole('link').evaluateAll((as) => as.map((a) => a.getAttribute('href')!))
  await closeNav(page)
  expect(admin.length).toBeGreaterThan(5)
  for (const href of admin) {
    await w.part(`admin ${href}`, async () => {
      await page.goto(href)
      await page.waitForTimeout(600)
      await w.step(`admin-${href.split('/').pop()}`)
    })
  }
  await w.dialog('admin-new-user', async () => {
    await page.goto('/admin/users')
    await page.getByRole('button', { name: /New (user|account)/ }).first().click()
  })
  await w.dialog('admin-backup-place', async () => {
    await page.goto('/admin/backups')
    await page.getByRole('button', { name: 'Add a place' }).click()
  })
  // Hearth Mail's administration (with the throwaway mail server's key):
  // a mailbox editor as a page on a phone.
  if (process.env.MAIL_TEST_ADMIN_TOKEN) {
    await w.dialog('admin-mail-new-mailbox', async () => {
      await page.goto('/admin/mailboxes')
      await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name: 'Mailboxes' }).click()
      await page.getByRole('button', { name: 'New mailbox' }).click()
    })
    await w.part('admin mail outgoing', async () => {
      await page.goto('/admin/mailboxes')
      await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name: 'Outgoing mail' }).click()
      await page.getByLabel('People\'s mail goes').selectOption('Through a relay')
      await w.step('admin-mail-outgoing')
    })
    await w.part('admin mail flow', async () => {
      for (const view of ['Waiting', 'Messages', 'Domain check', 'Blocked']) {
        await page.goto('/admin/mailboxes?tab=flow')
        await page.getByRole('tablist', { name: 'Mail flow' }).getByRole('tab', { name: view }).click()
        await page.waitForTimeout(600)
        await w.step(`admin-mail-flow-${view.toLowerCase().replace(' ', '-')}`)
      }
    })
  }
  w.done()
})
