// Request signatures on a journal's author declaration (made up from
// scratch: fixtures/author-form.py), end to end at desktop, phone and
// iPhone (WebKit): the places the analysis found and the document's own
// signature fields shown as fields, each saying whose it is in that
// signer's colour, or "Unassigned"; the table's rows given to the
// signers in order and the rest left unassigned; a field given to a
// signer from its menu, one placed by hand, moved, given to another and
// removed; Send waiting until every signer has a signature field; then
// every signer passing the emailed code (the throwaway Dovecot, as
// signing-legal.spec; the link alone without it), signing, and the
// signed PDF and its certificate made, each signature in a field of its
// own at its place.
import { execFileSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { devices, expect, request, test, webkit, type Browser, type Locator, type Page, type TestInfo } from '@playwright/test'
import { api, makeUser, password, shot, signedIn, signIn, unique, watchPolicy } from './helpers'
import { signButton } from './signing-helpers'

test.setTimeout(300_000)

const imap = process.env.MAIL_TEST_DOVECOT_IMAP ?? ''
const mail = !!process.env.E2E_SMTP && !!imap
const fixture = (name: string) => readFileSync(new URL(`./fixtures/${name}`, import.meta.url))
// Where each line to write on is, in points (author-form.json).
const form = JSON.parse(fixture('author-form.json').toString()) as { page: [number, number]; rows: number; lines: Record<string, [number, number, number, number]> }

let bad: string[] = []
test.beforeEach(({ page }) => { bad = watchPolicy(page) })
test.afterEach(() => expect(bad, 'no policy violations').toEqual([]))

async function putPDF(baseURL: string, who: string, path: string, data: Buffer): Promise<number> {
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const res = await ctx.post('/api/v1/auth/signin', { data: { login: who, password } })
  const h = { 'X-CSRF-Token': (await res.json()).csrf as string }
  expect((await ctx.put(`/api/v1/files/content?path=${encodeURIComponent(path)}`, { data, headers: h })).status()).toBeLessThan(300)
  const id = (await (await ctx.get(`/api/v1/files/stat?path=${encodeURIComponent(path)}`)).json()).id as number
  await ctx.dispose()
  return id
}

// codeFor reads the newest signing code mailed to addr (signing-legal.spec).
async function codeFor(addr: string): Promise<string> {
  for (let i = 0; i < 60; i++) {
    try {
      const list = execFileSync('curl', ['-s', `imap://${imap}/INBOX`, '-u', `${addr}:pass`, '-X', 'SEARCH ALL'], { encoding: 'utf8' })
      const ids = (/\* SEARCH ([\d ]+)/.exec(list)?.[1] ?? '').trim().split(' ').filter(Boolean)
      if (ids.length) {
        const msg = execFileSync('curl', ['-s', `imap://${imap}/INBOX;MAILINDEX=${ids[ids.length - 1]}`, '-u', `${addr}:pass`], { encoding: 'utf8' })
        const m = /Your code: (\d{6})/.exec(msg)
        if (m) return m[1]
      }
    } catch { /* not delivered yet */ }
    await new Promise((r) => setTimeout(r, 500))
  }
  throw new Error(`no code mailed to ${addr}`)
}

async function draw(page: Page) {
  const pad = page.getByTestId('sign-pad')
  await pad.scrollIntoViewIfNeeded()
  const b = (await pad.boundingBox())!
  await page.mouse.move(b.x + 20, b.y + b.height * 0.6)
  await page.mouse.down()
  for (let i = 1; i <= 12; i++) await page.mouse.move(b.x + 20 + i * (b.width - 60) / 12, b.y + b.height * (i % 2 ? 0.3 : 0.7))
  await page.mouse.up()
}

// fields are the request screen's fields on page 1 (not the ghost).
const fields = (page: Page) => page.getByTestId('page-1').locator('.sign-box:not(.sign-ghost)')

// pointsOf is a field's box in points from the page's top-left.
async function pointsOf(page: Page, box: Locator) {
  const layer = (await page.getByTestId('page-1').boundingBox())!
  const b = (await box.boundingBox())!
  const k = form.page[0] / layer.width
  return { x: (b.x - layer.x) * k, y: (b.y - layer.y) * k, w: b.width * k, h: b.height * k }
}

// onLine says whether a box (points) stands on the named line to write on.
function onLine(b: { x: number; y: number; w: number; h: number }, line: string) {
  const [x0, , x1, base] = form.lines[line]
  return Math.min(b.x + b.w, x1) - Math.max(b.x, x0) > 0.5 * (x1 - x0) && Math.abs(b.y + b.h - base) < 8
}

// noOverlaps fails when two fields on the page share room.
async function noOverlaps(page: Page) {
  const boxes = await fields(page).evaluateAll((els) => els.map((e) => { const r = e.getBoundingClientRect(); return [r.left, r.top, r.right, r.bottom] }))
  for (let i = 0; i < boxes.length; i++) {
    for (let j = i + 1; j < boxes.length; j++) {
      const [a, b] = [boxes[i], boxes[j]]
      const w = Math.min(a[2], b[2]) - Math.max(a[0], b[0]), h = Math.min(a[3], b[3]) - Math.max(a[1], b[1])
      expect(w > 1 && h > 1, `fields ${i} ${JSON.stringify(a)} and ${j} ${JSON.stringify(b)} overlap`).toBe(false)
    }
  }
}

// signerPage: on the phone project an iPhone in WebKit (Safari's engine),
// else the test's own browser at its size.
async function signerPage(browser: Browser, info: TestInfo, size: { width: number; height: number }) {
  if (info.project.name === 'phone') {
    const wb = await webkit.launch()
    const ctx = await wb.newContext({ ...devices['iPhone 15'] })
    return { page: await ctx.newPage(), close: () => wb.close() }
  }
  const ctx = await browser.newContext({ ...info.project.use, viewport: size })
  return { page: await ctx.newPage(), close: () => ctx.close() }
}

// signAs opens a signer's link, passes the code (when mail is there),
// agrees, draws and signs; answers the page's closing words.
async function signAs(browser: Browser, info: TestInfo, size: { width: number; height: number }, link: string, addr: string, n: number, last: boolean) {
  const s = await signerPage(browser, info, size)
  const p = s.page
  await p.goto(link)
  if (mail) {
    await expect(p.getByRole('heading', { name: 'Confirm it is you' })).toBeVisible({ timeout: 30_000 })
    await p.getByRole('button', { name: 'Send the code' }).click()
    await p.getByLabel('Code').fill(await codeFor(addr))
    await shot(p, info, `spl-code-${n}`)
    await p.getByRole('button', { name: 'Confirm' }).click()
  }
  await expect(p.getByRole('heading', { name: 'Agree to sign electronically' })).toBeVisible({ timeout: 30_000 })
  await p.getByRole('button', { name: 'Agree' }).click()
  await draw(p)
  await p.getByRole('button', { name: 'Use this' }).click()
  await expect(p.getByRole('img', { name: 'Your signature here' }).first()).toBeVisible()
  await shot(p, info, `spl-sign-${n}`)
  await signButton(p).click()
  await expect(p.getByText(last ? 'Everyone has signed.' : 'You have signed.', { exact: false })).toBeVisible({ timeout: 120_000 })
  if (last) await shot(p, info, 'spl-sign-done')
  await s.close()
}

// menuFor opens a field's menu (a click on it) and picks an item.
async function choose(page: Page, field: Locator, item: string, checkbox = true) {
  await field.scrollIntoViewIfNeeded()
  await field.click()
  await page.getByRole(checkbox ? 'menuitemcheckbox' : 'menuitem', { name: item, exact: true }).click()
}

type Signed = { field: string; page: number; box: [number, number, number, number]; signed: boolean }

// signedOf reads the finished PDF's analysis: its signature fields.
async function signedOf(baseURL: string, owner: string, name: string) {
  const a = await api(baseURL, owner, password)
  const files = await a.call('GET', '/files/list?path=/') as { children: { name: string; id: number }[] }
  const result = files.children.find((c) => c.name === `${name} (signed).pdf`)
  const record = files.children.find((c) => c.name === `${name} (signing certificate).pdf`)
  expect(result, 'the signed PDF').toBeTruthy()
  expect(record, 'the signing certificate').toBeTruthy()
  let sigs: Signed[] = []
  await expect.poll(async () => {
    sigs = ((await a.call('GET', `/pdf/${result!.id}/needs`)) as { signatures: Signed[] }).signatures
    return sigs.length
  }, { timeout: 60_000 }).toBeGreaterThan(0)
  await a.dispose()
  return sigs
}

// each signed field in a field of its own at its line, none over another.
function ownFields(sigs: Signed[], lines: string[]) {
  const signed = sigs.filter((s) => s.signed)
  expect(signed.map((s) => s.field)).toHaveLength(lines.length)
  for (const l of lines) {
    const hit = signed.filter((s) => onLine({ x: s.box[0], y: s.box[1], w: s.box[2] - s.box[0], h: s.box[3] - s.box[1] }, l))
    expect(hit, `one signed field on ${l}`).toHaveLength(1)
  }
  for (let i = 0; i < sigs.length; i++) {
    for (let j = i + 1; j < sigs.length; j++) {
      const [a, b] = [sigs[i].box, sigs[j].box]
      const over = Math.min(a[2], b[2]) - Math.max(a[0], b[0]) > 1 && Math.min(a[3], b[3]) - Math.max(a[1], b[1]) > 1
      expect(over, `fields ${sigs[i].field} and ${sigs[j].field} are stacked`).toBe(false)
    }
  }
}

// people fills the signers in: name, email and the identity check.
async function people(page: Page, list: { name: string; email: string }[]) {
  for (let i = 0; i < list.length; i++) {
    if (i > 0) await page.getByRole('button', { name: 'Add a signer' }).click()
    await page.getByLabel('Name', { exact: true }).nth(i).fill(list[i].name)
    await page.getByLabel('Email').nth(i).fill(list[i].email)
    await page.getByLabel(`Identity check for signer ${i + 1}`).selectOption(mail ? 'email_code' : 'link')
  }
}

// The emailed code is the identity check whenever the test mail server
// is there (MAIL_TEST_DOVECOT=1); the run says which.
test.beforeAll(() => console.log(mail ? 'signing-places: identity by emailed code' : 'signing-places: no test mail server, link only'))

test('an author form: rows given in order, a place assigned by a click, one placed by hand, everyone signs', async ({ page, baseURL, browser }, info) => {
  const owner = unique(info, 'auth')
  await makeUser(baseURL!, owner)
  const id = await putPDF(baseURL!, owner, '/author-form.pdf', fixture('author-form.pdf'))
  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto(`/pdf/signing/new?file=${id}`)
  const all = fields(page)
  await expect(all.first()).toBeVisible({ timeout: 60_000 })
  // One signer: the first row and the two lone signatures are theirs;
  // the other twelve rows wait unassigned.
  // The fields' bar is in the window from the start, without scrolling:
  // the instruction, the people, the kinds and Send.
  const bar = page.getByRole('toolbar', { name: 'Fields' })
  await expect(bar.getByText('Pick a person and a field, then click on the page.', { exact: false })).toBeInViewport()
  await expect(bar.getByRole('radiogroup', { name: 'For' })).toBeInViewport()
  await expect(bar.getByRole('radiogroup', { name: 'Field' })).toBeInViewport()
  await expect(bar.getByRole('button', { name: 'Send' })).toBeInViewport()
  await expect(all.filter({ hasText: /^Unassigned/ })).toHaveCount(12 * 3)
  await shot(page, info, 'spl01-opened')

  const signers = [
    { name: 'Ada Obi', email: `${unique(info, 'ada')}@hearth.test` },
    { name: 'Bayo Bello', email: `${unique(info, 'bayo')}@hearth.test` },
    { name: 'Chi Eze', email: `${unique(info, 'chi')}@hearth.test` },
  ]
  await people(page, signers)
  await expect(bar.getByRole('button', { name: 'Send' })).toBeInViewport()
  // Three signers: the rows go one to each, in order; the rest of the
  // table and the two signatures outside it are unassigned. Every field
  // says whose it is, never a number.
  for (const [i, s] of signers.entries()) {
    const theirs = all.filter({ hasText: s.name })
    await expect(theirs).toHaveCount(3)
    for (const k of await theirs.all()) await expect(k).toHaveClass(new RegExp(`signer-${i}`))
    const sig = theirs.filter({ hasText: 'Signature' })
    expect(onLine(await pointsOf(page, sig), `signature${i + 1}`), `${s.name}'s signature on row ${i + 1}'s line`).toBe(true)
    expect(onLine(await pointsOf(page, theirs.filter({ hasText: 'Date' })), `date${i + 1}`)).toBe(true)
    expect(onLine(await pointsOf(page, theirs.filter({ hasText: 'Name' })), `name${i + 1}`)).toBe(true)
    await expect(page.getByTestId(`fields-of-${i + 1}`)).toHaveText('3 fields')
    // A narrow box (the date's) shows the signer's initials and the
    // kind's icon, never a word cut short; its name is the whole label.
    const date = theirs.filter({ hasText: 'Date' })
    await expect(date.locator('.sign-box-short')).toBeVisible()
    await expect(date.locator('.sign-box-short')).toHaveText(s.name.split(' ').map((w) => w[0]).join(''))
    await expect(date.locator('.sign-box-full')).toBeHidden()
    await expect(date).toHaveAttribute('aria-label', `${s.name} · Date`)
  }
  const loose = all.filter({ hasText: /^Unassigned/ })
  // A narrow unassigned box is an outline with no words in it.
  await expect(loose.filter({ hasText: 'Date' }).first().locator('.sign-box-full')).toBeHidden()
  await expect(loose.filter({ hasText: 'Date' }).first().locator('.sign-box-short')).toHaveText('')
  await expect(loose).toHaveCount(10 * 3 + 2)
  await expect(all.filter({ hasText: /· \d/ })).toHaveCount(0)
  await noOverlaps(page)
  await expect(page.getByRole('button', { name: 'Send' })).toBeEnabled()
  await shot(page, info, 'spl02-rows-in-order')

  // Chi's signature removed: Send waits and says who needs one.
  await choose(page, all.filter({ hasText: 'Chi Eze · Signature' }), 'Remove', false)
  await expect(page.getByText('Chi Eze still needs a signature field.')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Send' })).toBeDisabled()
  await expect(page.getByTestId('fields-of-3')).toHaveText('2 fields')
  await expect(bar.getByText('Chi Eze still needs a signature field.')).toBeInViewport()
  await shot(page, info, 'spl03-send-waits')

  // The consent's signature (unassigned, first on the page) given to Chi
  // with one click in its menu.
  const consent = loose.filter({ hasText: 'Signature' }).first()
  expect(onLine(await pointsOf(page, consent), 'consent')).toBe(true)
  await consent.scrollIntoViewIfNeeded()
  await consent.click()
  const menu = page.getByRole('menu')
  for (const s of signers) await expect(menu.getByRole('menuitemcheckbox', { name: s.name })).toBeVisible()
  await shot(page, info, 'spl04-signer-menu')
  await menu.getByRole('menuitemcheckbox', { name: 'Chi Eze' }).click()
  await expect(all.filter({ hasText: 'Chi Eze · Signature' })).toHaveCount(1)
  await expect(page.getByText(/still needs a signature field/)).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Send' })).toBeEnabled()
  await expect(page.getByTestId('fields-of-3')).toHaveText('3 fields')

  // One placed by hand for Ada in the empty space at the foot of the
  // page, in her colour; moved; given to Bayo; removed.
  await page.getByRole('radiogroup', { name: 'For' }).getByRole('radio', { name: 'Ada Obi' }).click()
  await page.getByRole('radiogroup', { name: 'Field' }).getByRole('radio', { name: 'Signature' }).click()
  const layer = page.getByTestId('page-1')
  // The foot of the page brought to the middle of the window, clear of
  // the fields' bar, which stays at the window's edge.
  await layer.evaluate((el) => {
    const r = el.getBoundingClientRect()
    let n: Element | null = el.parentElement
    while (n && !(n.scrollHeight > n.clientHeight + 4 && /(auto|scroll)/.test(getComputedStyle(n).overflowY))) n = n.parentElement
    ;(n ?? document.scrollingElement!).scrollBy(0, r.top + r.height * 0.86 - innerHeight / 2)
  })
  const lb = (await layer.boundingBox())!
  if (!info.project.name.includes('phone') && info.project.name !== 'iphone') {
    await page.mouse.move(lb.x + lb.width * 0.5, lb.y + lb.height * 0.86)
    const ghost = layer.locator('.sign-ghost')
    await expect(ghost).toHaveClass(/signer-0/)
    await expect(ghost).toHaveText('Ada Obi · Signature')
  }
  const count = await all.count()
  await page.mouse.click(lb.x + lb.width * 0.5, lb.y + lb.height * 0.86)
  await expect(all).toHaveCount(count + 1)
  const mine = all.filter({ hasText: 'Ada Obi · Signature' }).last()
  await expect(page.getByTestId('fields-of-1')).toHaveText('4 fields')
  await shot(page, info, 'spl05-placed-by-hand')
  const b0 = (await mine.boundingBox())!
  const scrolls = () => page.evaluate(() => JSON.stringify({ y: scrollY, els: [...document.querySelectorAll('*')].filter((e) => e.scrollTop > 0).map((e) => `${e.className}:${e.scrollTop}`), act: document.activeElement?.className }))
  const s0 = await scrolls()
  await page.evaluate(() => { const w = window as unknown as { dl: string[] }; w.dl = []; for (const k of ['pointerdown', 'pointermove', 'pointerup', 'pointercancel', 'scroll', 'focus']) addEventListener(k, (e) => w.dl.push(`${k} ${(e as PointerEvent).clientY ?? ''} ${(e.target as HTMLElement)?.className ?? ''} ${scrollY}`), true) })
  await page.mouse.move(b0.x + b0.width / 2, b0.y + b0.height / 2)
  await page.mouse.down()
  await page.mouse.move(b0.x + b0.width / 2 + 30, b0.y + b0.height / 2 - 20, { steps: 6 })
  await page.mouse.up()
  const b1 = (await mine.boundingBox())!
  console.log(`DIAGDRAG ${info.project.name} b0 ${JSON.stringify(b0)} b1 ${JSON.stringify(b1)} s0 ${s0} s1 ${await scrolls()} ev ${await page.evaluate(() => (window as unknown as { dl: string[] }).dl.join(' | '))}`)
  expect(Math.abs(b1.x - (b0.x + 30))).toBeLessThan(3)
  expect(Math.abs(b1.y - (b0.y - 20))).toBeLessThan(3)
  // Dragged onto the corresponding author's signature, it stays clear of it.
  const corr = loose.filter({ hasText: 'Signature' }).last()
  const cb = (await corr.boundingBox())!
  await page.mouse.move(b1.x + b1.width / 2, b1.y + b1.height / 2)
  await page.mouse.down()
  await page.mouse.move(cb.x + cb.width / 2, cb.y + cb.height / 2, { steps: 8 })
  await page.mouse.up()
  await noOverlaps(page)
  await page.mouse.click((await mine.boundingBox())!.x + 10, (await mine.boundingBox())!.y + 10)
  await page.getByRole('menuitemcheckbox', { name: 'Bayo Bello' }).click()
  const moved = all.filter({ hasText: 'Bayo Bello · Signature' })
  await expect(moved).toHaveCount(2)
  await expect(moved.last()).toHaveClass(/signer-1/)
  await expect(page.getByTestId('fields-of-2')).toHaveText('4 fields')
  await shot(page, info, 'spl06-moved-reassigned')
  console.log(`DIAGRM before ${await all.count()} menus ${await page.getByRole('menu').count()} moved ${await moved.count()}`)
  await choose(page, moved.last(), 'Remove', false)
  try { await expect(all).toHaveCount(count, { timeout: 5000 }) } catch (e) { console.log(`DIAGRM after ${await all.count()} menus ${await page.getByRole('menu').count()} moved ${await moved.count()} labels ${JSON.stringify(await all.evaluateAll((xs) => xs.map((x) => x.getAttribute('aria-label') ?? x.textContent)))}`); throw e }
  await noOverlaps(page)
  await expect(page.getByText(/unassigned boxes are left out/)).toBeVisible()
  await shot(page, info, 'spl07-ready')

  await page.getByRole('button', { name: 'Send' }).click()
  await expect(page.getByRole('heading', { name: 'Signers' })).toBeVisible({ timeout: 30_000 })
  const links: string[] = []
  for (const s of signers) links.push((await page.getByLabel(`Signing link for ${s.name}`).textContent())!)
  // In order: each link opens once the one before has signed.
  for (const [i, s] of signers.entries()) await signAs(browser, info, page.viewportSize()!, links[i], s.email, i + 1, i === signers.length - 1)
  await page.reload()
  await expect(page.getByText('Signed by everyone')).toBeVisible({ timeout: 30_000 })
  await shot(page, info, 'spl08-request-done')
  // The signed PDF and its certificate: Ada's and Bayo's signatures on
  // their rows' lines, Chi's on the consent's, each in its own field.
  ownFields(await signedOf(baseURL!, owner, 'author-form'), ['signature1', 'signature2', 'consent'])
})

test('a form\'s own signature fields: rows given in order, one assigned by a click, signed in place', async ({ page, baseURL, browser }, info) => {
  const owner = unique(info, 'authf')
  await makeUser(baseURL!, owner)
  const id = await putPDF(baseURL!, owner, '/author-fields.pdf', fixture('author-form-fields.pdf'))
  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto(`/pdf/signing/new?file=${id}`)
  const all = fields(page)
  await expect(all.first()).toBeVisible({ timeout: 60_000 })
  const signers = [
    { name: 'Dayo Ade', email: `${unique(info, 'dayo')}@hearth.test` },
    { name: 'Efe Okon', email: `${unique(info, 'efe')}@hearth.test` },
  ]
  await people(page, signers)
  // The form's own fields of rows 1 and 2 are the signers'; the rest of
  // its signature fields are unassigned places, as clear as the others.
  for (const [i, s] of signers.entries()) {
    const sig = all.filter({ hasText: `${s.name} · Signature` })
    await expect(sig).toHaveCount(1)
    expect(onLine(await pointsOf(page, sig), `signature${i + 1}`)).toBe(true)
  }
  const loose = all.filter({ hasText: /^Unassigned · Signature/ })
  await expect(loose).toHaveCount(11 + 2)
  await noOverlaps(page)
  await shot(page, info, 'spl11-own-fields')
  // The consent's field, given to Efe from its menu.
  await choose(page, loose.first(), 'Efe Okon')
  await expect(all.filter({ hasText: 'Efe Okon · Signature' })).toHaveCount(2)
  await shot(page, info, 'spl12-own-field-assigned')
  await page.getByRole('button', { name: 'Send' }).click()
  await expect(page.getByRole('heading', { name: 'Signers' })).toBeVisible({ timeout: 30_000 })
  const links: string[] = []
  for (const s of signers) links.push((await page.getByLabel(`Signing link for ${s.name}`).textContent())!)
  for (const [i, s] of signers.entries()) await signAs(browser, info, page.viewportSize()!, links[i], s.email, 10 + i, i === signers.length - 1)
  // Each signature in the place of the form's own field, which it
  // replaced: 15 signature fields as before, 3 signed, none stacked.
  const sigs = await signedOf(baseURL!, owner, 'author-fields')
  expect(sigs).toHaveLength(15)
  ownFields(sigs, ['signature1', 'signature2', 'consent'])
})
