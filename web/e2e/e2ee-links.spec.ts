// End-to-end public links (docs/encryption.md, "Public links (end to
// end)"): an owner makes links in an end-to-end folder through the
// screens (the whole folder, and one picture with a password and view
// only); a visitor in a fresh browser context, signed in nowhere, opens
// them: the names listed, the picture, the PDF (pdf.js on the opened
// bytes), the video (streamed through the relay where it is in control),
// a download; a wrong password, the right one, and the link revoked. At
// desktop, phone and iPhone (WebKit). Fails on any Content Security
// Policy or Trusted Types violation, and if any request the visitor's
// page sends carries the address's fragment or a Referer.
import { readFileSync } from 'node:fs'
import { expect, request, test, type Page, type Request } from '@playwright/test'
import { isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy, wav } from './helpers'
import { dialog, record, send } from './pdfprint'
import { audit, type Finding } from './phone-audit'

const passphrase = 'correct horse battery staple'
const fixture = (name: string) => readFileSync(new URL(`./fixtures/${name}`, import.meta.url))

function watch(page: Page) {
  const bad = watchPolicy(page)
  page.on('pageerror', (e) => bad.push(e.message))
  return bad
}

// go moves within the app without reloading the page (a reload locks the
// keys again, by design).
async function go(page: Page, path: string) {
  await page.evaluate((p) => { history.pushState(null, '', p); dispatchEvent(new PopStateEvent('popstate')) }, path)
}

async function setUpKeys(page: Page) {
  await page.goto('/settings/encryption')
  await page.getByLabel('Passphrase', { exact: true }).fill(passphrase)
  await page.getByLabel('Passphrase again').fill(passphrase)
  await page.getByRole('button', { name: 'Set up keys' }).click()
  await expect(page.getByTestId('recovery-key')).not.toBeEmpty({ timeout: 30_000 })
  await page.getByLabel('I have kept my recovery key').check()
  await page.getByRole('button', { name: 'Done' }).click()
  await expect(page.getByText('Fingerprint', { exact: true })).toBeVisible()
}

// makeLink fills the links dialog and gives the new link's address.
async function makeLink(page: Page, o: { password?: string; download?: boolean }) {
  const d = page.getByRole('dialog', { name: /^Links: / })
  await expect(d.getByRole('form', { name: 'New link' })).toBeVisible()
  if (o.password) await d.getByLabel('Password', { exact: true }).fill(o.password)
  if (o.download === false) await d.getByLabel('Allow download').first().uncheck()
  await d.getByRole('button', { name: 'Create link' }).click()
  const address = d.getByLabel('Link address')
  await expect(address).toHaveText(/\/e\/[A-Za-z0-9]{22}#[A-Za-z0-9_-]{43}$/, { timeout: 30_000 })
  return { dialog: d, address: (await address.textContent())! }
}

// visitor is a fresh browser: no session, no keys, nothing shared with
// the owner's. It records whatever it sends that names the fragment.
async function visitor(browser: import('@playwright/test').Browser, use: object, baseURL: string) {
  const ctx = await browser.newContext({ ...use, acceptDownloads: true })
  const page = await ctx.newPage()
  const bad = watch(page)
  const leaks: string[] = []
  page.on('request', (r) => {
    const h = r.headers()
    const to = new URL(r.url()).origin
    // A Referer only ever within this origin, and never with a fragment.
    if (h.referer && (h.referer.includes('#') || new URL(h.referer).origin !== to || to !== new URL(baseURL).origin)) leaks.push(`referer ${h.referer} on ${r.url()}`)
    if (r.url().includes('#')) leaks.push(`fragment in ${r.url()}`)
    if (to !== new URL(baseURL).origin && !r.url().startsWith('data:') && !r.url().startsWith('blob:')) leaks.push(`another origin: ${r.url()}`)
  })
  return { ctx, page, bad, leaks }
}

test('end-to-end links: made, opened in a fresh browser, password, revoked', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(300_000)
  // On phones, each screen also goes through the phone audit's rules
  // (phone-audit.ts): the link page is a screen of its own.
  const findings: Finding[] = []
  const shoot = async (p: Page, name: string) => {
    await shot(p, info, name)
    if (info.project.name !== 'desktop') findings.push(...await audit(p, info, name))
  }
  // On a running Hearth (E2E_BASE_URL), a temporary account made for the
  // check: E2E_LIVE_USER and E2E_LIVE_PASSWORD, one account per project.
  const live = process.env.E2E_LIVE_USER ? { user: `${process.env.E2E_LIVE_USER}${info.project.name}`, password: process.env.E2E_LIVE_PASSWORD! } : null
  const owner = live?.user ?? unique(info, 'elk')
  const pass = live?.password ?? password
  if (!live) await makeUser(baseURL!, owner, { displayName: 'Lena Link' })
  const api = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL! } })
  const csrf = (await (await api.post('/api/v1/auth/signin', { data: { login: owner, password: pass } })).json()).csrf as string
  expect((await api.post('/api/v1/files/folder', { data: { path: '/Holiday', e2ee: true }, headers: { 'X-CSRF-Token': csrf } })).status()).toBe(201)

  const bad = watch(page)
  await record(page, false)
  await signIn(page, owner, pass)
  await signedIn(page)
  await setUpKeys(page)
  await go(page, '/files/all/Holiday')
  await page.getByRole('button', { name: 'Turn on end-to-end encryption' }).click()
  await expect(page.getByText('Empty encrypted folder')).toBeVisible({ timeout: 30_000 })
  const notes = 'Packing list: towels, sun cream, the good camera.\n'
  await page.getByLabel('Choose files to encrypt and upload').setInputFiles([
    { name: 'Beach.png', mimeType: 'image/png', buffer: fixture('sunset.png') },
    { name: 'Tickets.pdf', mimeType: 'application/pdf', buffer: fixture('doc.pdf') },
    { name: 'Waves.webm', mimeType: 'video/webm', buffer: fixture('clip.webm') },
    { name: 'Notes.txt', mimeType: 'text/plain', buffer: Buffer.from(notes) },
    { name: 'Lecture.wav', mimeType: 'audio/wav', buffer: wav(60) }, // 11 MB: more than one answer of the relay
  ])
  for (const n of ['Beach.png', 'Tickets.pdf', 'Waves.webm', 'Notes.txt', 'Lecture.wav']) {
    await expect(page.getByRole('button', { name: n, exact: true })).toBeVisible({ timeout: 60_000 })
  }

  // Printed from the copy opened on the device: nothing is sent.
  await page.getByRole('button', { name: 'Tickets.pdf', exact: true }).click()
  const reader = page.getByRole('dialog', { name: 'Tickets.pdf' })
  const sent: string[] = []
  const heard = (q: Request) => { if (q.method() !== 'GET') sent.push(q.url()) }
  await reader.getByRole('button', { name: 'Print', exact: true }).click()
  page.on('request', heard)
  await dialog(page).getByRole('radio', { name: /^Current page/ }).check()
  await send(page)
  await expect(page.locator('.pdf-print-pages img')).toHaveAttribute('alt', 'Page 1')
  page.off('request', heard)
  expect(sent).toEqual([])
  await reader.getByRole('button', { name: isPhone(info) ? 'Back' : 'Close', exact: true }).click()

  // The whole folder's link, download allowed.
  await page.getByRole('button', { name: 'Share link' }).click()
  const folderLink = await makeLink(page, {})
  await shoot(page, '95-e2ee-link-made')
  await folderLink.dialog.getByRole('button', { name: 'Close' }).first().click()

  // The picture's link: a password, view only.
  await page.getByRole('button', { name: 'Actions for Beach.png' }).click()
  await page.getByRole('menuitem', { name: 'Share link' }).click()
  const photoLink = await makeLink(page, { password: 'sand and sea', download: false })
  await expect(photoLink.dialog.getByText('Password · View only')).toBeVisible()
  await photoLink.dialog.getByRole('button', { name: 'Close' }).first().click()

  // A visitor opens the folder's link: the names, opened in their browser.
  const v = await visitor(browser, info.project.use, baseURL!)
  await record(v.page, false)
  await v.page.goto(folderLink.address)
  const list = v.page.getByRole('list')
  for (const n of ['Beach.png', 'Tickets.pdf', 'Waves.webm', 'Notes.txt']) await expect(list.getByText(n, { exact: true })).toBeVisible({ timeout: 30_000 })
  await expect(v.page.getByText('End-to-end encrypted')).toBeVisible()
  await shoot(v.page, '96-e2ee-link-folder')

  // The picture.
  await list.getByRole('button', { name: /^Beach\.png/ }).click()
  const viewer = v.page.getByRole('dialog', { name: 'Beach.png' })
  const img = viewer.getByRole('img', { name: 'Beach.png' })
  await expect(img).toBeVisible({ timeout: 30_000 })
  await expect.poll(() => img.evaluate((i: HTMLImageElement) => i.naturalWidth)).toBeGreaterThan(0)
  await shoot(v.page, '97-e2ee-link-picture')
  await viewer.getByRole('button', { name: 'Close' }).click()

  // The PDF: pdf.js draws its first page from the opened bytes.
  await list.getByRole('button', { name: /^Tickets\.pdf/ }).click()
  const pdf = v.page.getByRole('dialog', { name: 'Tickets.pdf' })
  const page1 = pdf.getByLabel('Page 1')
  await expect(page1).toBeVisible({ timeout: 30_000 })
  await expect.poll(() => page1.evaluate((c: HTMLCanvasElement) => c.style.aspectRatio !== ''), { timeout: 30_000 }).toBe(true)
  await shoot(v.page, '98-e2ee-link-pdf')
  await pdf.getByRole('button', { name: 'Print', exact: true }).click()
  await dialog(v.page).getByRole('radio', { name: /^Current page/ }).check()
  await send(v.page)
  await expect(v.page.locator('.pdf-print-pages img')).toHaveCount(1)
  await pdf.getByRole('button', { name: 'Close' }).click()

  // The video: its metadata (duration) read from the opened bytes.
  await list.getByRole('button', { name: /^Waves\.webm/ }).click()
  const vid = v.page.getByRole('dialog', { name: 'Waves.webm' }).locator('video')
  await expect(vid).toBeVisible({ timeout: 30_000 })
  await expect.poll(() => vid.evaluate((x: HTMLVideoElement) => x.readyState), { timeout: 30_000 }).toBeGreaterThanOrEqual(1)
  expect(await vid.evaluate((x: HTMLVideoElement) => x.duration)).toBeGreaterThan(0)
  const streamed = await vid.evaluate((x: HTMLVideoElement) => x.currentSrc.includes('/stream/'))
  // Streamed through the relay (stream.ts), not opened whole first.
  expect(streamed).toBe(true)
  await shoot(v.page, '99-e2ee-link-video')
  await v.page.getByRole('dialog', { name: 'Waves.webm' }).getByRole('button', { name: 'Close' }).click()

  // A long recording, whole length and near its end: every engine goes past
  // the relay's first part.
  await list.getByRole('button', { name: /^Lecture\.wav/ }).click()
  const lecture = v.page.getByRole('dialog', { name: 'Lecture.wav' })
  const sound = lecture.locator('audio')
  await expect.poll(() => sound.evaluate((x: HTMLAudioElement) => x.readyState), { timeout: 30_000 }).toBeGreaterThanOrEqual(1)
  expect(Math.round(await sound.evaluate((x: HTMLAudioElement) => x.duration))).toBe(60)
  expect(await sound.evaluate((x: HTMLAudioElement) => x.currentSrc)).toContain('/stream/')
  await sound.evaluate((x: HTMLAudioElement) => { x.currentTime = 55 })
  await expect.poll(() => sound.evaluate((x: HTMLAudioElement) => !x.seeking && x.readyState >= 2), { timeout: 30_000 }).toBe(true)
  await lecture.getByRole('button', { name: 'Close' }).click()

  // A download, opened on the device.
  const [dl] = await Promise.all([v.page.waitForEvent('download'), v.page.getByRole('button', { name: 'Download Notes.txt' }).click()])
  expect(dl.suggestedFilename()).toBe('Notes.txt')
  expect(readFileSync((await dl.path())!, 'utf8')).toBe(notes)

  // The picture's link: a wrong password, then the right one; view only.
  await v.page.goto(photoLink.address)
  await v.page.getByLabel('Password', { exact: true }).fill('wrong guess')
  await v.page.getByRole('button', { name: 'Open' }).click()
  await expect(v.page.getByText('Wrong password')).toBeVisible({ timeout: 30_000 })
  await shoot(v.page, '100-e2ee-link-wrong-password')
  await v.page.getByLabel('Password', { exact: true }).fill('sand and sea')
  await v.page.getByRole('button', { name: 'Open' }).click()
  const single = v.page.getByRole('img', { name: 'Beach.png' })
  await expect(single).toBeVisible({ timeout: 30_000 })
  await expect.poll(() => single.evaluate((i: HTMLImageElement) => i.naturalWidth)).toBeGreaterThan(0)
  await expect(v.page.getByRole('button', { name: 'Download' })).toHaveCount(0)
  await shoot(v.page, '101-e2ee-link-password-opened')

  // An address cut short opens nothing.
  await v.page.goto(folderLink.address.slice(0, folderLink.address.indexOf('#')))
  await expect(v.page.getByText('This link is not complete')).toBeVisible()

  // Revoked by the owner: the visitor's next opening finds nothing.
  await page.getByRole('button', { name: 'Share link' }).click()
  const d = page.getByRole('dialog', { name: /^Links: / })
  await d.getByRole('button', { name: 'Revoke link' }).first().click()
  await page.getByRole('dialog', { name: 'Revoke' }).getByRole('button', { name: 'Revoke' }).click()
  await expect(d.getByRole('article', { name: 'Link' })).toHaveCount(0, { timeout: 20_000 })
  await v.page.goto(folderLink.address)
  await expect(v.page.getByText('Link not found')).toBeVisible({ timeout: 20_000 })
  await shoot(v.page, '102-e2ee-link-revoked')

  expect(findings).toEqual([])
  expect(v.leaks).toEqual([])
  expect(v.bad).toEqual([])
  expect(bad).toEqual([])
  await v.ctx.close()
  await api.dispose()
})
