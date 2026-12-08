// What a PDF asks for, end to end, at desktop, phone and on an iPhone
// (WebKit), as Acrobat reads it (Maintainer, 2026-12-08): the bar counts the
// document's own fields and signature fields, nothing found on its
// printed lines. Fill & Sign through a form (fields focused in turn, Next
// and Previous, a signature drawn where the form has no field, by hand
// with Add); through an author form's rows (each row's signature field is
// the place to sign, never the degree's column beside it; text added by
// hand, and initials below it); no bar for a flat form or a scan; the Files mark and "Needs my
// signature" for a signature field; and a signing request whose fields
// are placed for two signers from the layout, then moved, given to the
// other signer and removed (the sender's own suggestions, kept).
//
// Fixtures (all US government works, public domain): fw9.pdf (IRS Form
// W-9: fields, and a flat signature line), flat-form.pdf (CIA's FOIA
// Certification of Identity: no fields, "Signature: ____ Date: ____"),
// scanned-contract.pdf (Civil Service Form 2806-1 of 1939, image only),
// tenancy-request.pdf (HUD-52517: the owner's and the household head's
// signature blocks). The author form is made in the test.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, request, test, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

const fx = (n: string) => readFileSync(fileURLToPath(new URL(`fixtures/${n}`, import.meta.url)))
test.setTimeout(240_000)

// person makes an account, signs it in, and returns an API client.
async function person(page: Page, info: TestInfo, baseURL: string, base: string) {
  const name = unique(info, base)
  await makeUser(baseURL, name)
  await signIn(page, name, password)
  await signedIn(page)
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login: name, password } })).json()).csrf as string
  const h = { 'X-CSRF-Token': csrf }
  return {
    name,
    upload: async (path: string, data: Buffer) => {
      const r = await ctx.put(`/api/v1/files/content?path=${encodeURIComponent(path)}`, { data, headers: h })
      expect(r.status(), await r.text()).toBeLessThan(300)
      return (await r.json()).id as number
    },
    json: async (method: string, path: string, data?: unknown) => {
      const r = await ctx.fetch('/api/v1' + path, { method, data, headers: h })
      expect(r.status(), await r.text()).toBeLessThan(300)
      return r.json()
    },
  }
}

// openWithBar goes to the workspace and waits for the bar's sentence.
async function openWithBar(page: Page, id: number, text: RegExp) {
  await page.goto(`/pdf/${id}`)
  await expect(page.locator('.page[data-page-number="1"] .canvasWrapper canvas').first()).toBeVisible({ timeout: 30_000 })
  await expect(page.locator('.pdf-needs > span')).toHaveText(text, { timeout: 120_000 })
}

// draw makes a signature stroke on the pad.
async function draw(page: Page) {
  const pad = page.getByTestId('sign-pad')
  await expect(pad).toBeVisible()
  const b = (await pad.boundingBox())!
  await page.mouse.move(b.x + 20, b.y + b.height * 0.6)
  await page.mouse.down()
  for (let i = 1; i <= 12; i++) await page.mouse.move(b.x + 20 + i * (b.width - 60) / 12, b.y + b.height * (i % 2 ? 0.3 : 0.7))
  await page.mouse.up()
}

// The guide's buttons are icons only on narrow screens: found by name.
const guide = (page: Page) => page.getByRole('toolbar', { name: 'Fill & Sign' })

test('Fill & Sign through a form', async ({ page, baseURL }, info) => {
  const p = await person(page, info, baseURL!, 'fill')
  const id = await p.upload('/w9.pdf', fx('fw9.pdf'))
  // The W-9's fields only: its signature line is printed, not a field.
  await openWithBar(page, id, /^This document has \d+ fields to fill$/)
  await shot(page, info, 'pdf-detect-bar')
  await page.getByRole('button', { name: 'Fill & Sign' }).click()
  const g = guide(page)
  await expect(g).toContainText(/1 of \d+ · Field/)
  // Nothing guessed from the page: no place to sign is drawn.
  await expect(page.locator('.pdf-shape.place')).toHaveCount(0)
  // The first field is focused: typing fills it.
  await expect.poll(() => page.evaluate(() => document.activeElement?.closest('.annotationLayer') !== null), { timeout: 10_000 }).toBe(true)
  await page.keyboard.type('Ada Lovelace')
  await g.getByRole('button', { name: 'Next' }).click()
  await expect(g).toContainText(/2 of \d+/)
  await g.getByRole('button', { name: 'Previous' }).click()
  await expect(g).toContainText(/1 of \d+/)
  await expect.poll(() => page.evaluate(() => (document.activeElement as HTMLInputElement | null)?.value ?? '')).toBe('Ada Lovelace')
  if (isPhone(info)) {
    // On a phone the guide sits at the foot of the screen, its buttons
    // at least 44 px, the field above it.
    const gb = (await g.boundingBox())!
    expect(gb.y + gb.height).toBeGreaterThan(page.viewportSize()!.height - 4)
    for (const name of ['Previous', 'Next', 'Add', 'Done']) expect((await g.getByRole('button', { name, exact: true }).boundingBox())!.height).toBeGreaterThanOrEqual(44)
    const fb = await page.evaluate(() => document.activeElement!.getBoundingClientRect().bottom)
    expect(fb).toBeLessThan(gb.y)
  }
  await shot(page, info, 'pdf-detect-field')
  // A signature where the form has no field: put there by hand.
  const steps = Number(/of (\d+)/.exec((await g.textContent())!)![1])
  await g.getByRole('button', { name: 'Add', exact: true }).click()
  await shot(page, info, 'pdf-detect-add')
  await page.getByRole('menuitem', { name: 'Signature' }).click()
  const dlg = page.getByRole('dialog', { name: 'Signature' })
  await draw(page)
  await shot(page, info, 'pdf-detect-draw')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, 'pdf-detect-draw-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  await dlg.getByRole('button', { name: 'Use this' }).click()
  await expect(page.locator('.pdf-shape.placed img')).toBeVisible()
  await expect(g).toContainText(`${steps + 1} of ${steps + 1} · Signature`)
  await shot(page, info, 'pdf-detect-placed')
  await g.getByRole('button', { name: 'Done' }).click()
  await expect(page.getByText('Saved').first()).toBeVisible({ timeout: 60_000 })
  await expect(g).toBeHidden({ timeout: 60_000 })
  // The new version: the name in its field; nothing to sign is counted.
  const left = await p.json('GET', `/pdf/${id}/needs`)
  expect(left.counts.sign).toBe(0)
  expect(left.fields.some((f: { filled: boolean }) => f.filled)).toBe(true)
})

// authorForm makes an author statement's rows (as a journal's author
// form has them, 2026-12-08): "Title and name:" and its field, "Highest
// degree:" and its field, "Signature:" with a printed run of dots and a
// signature field over it, "Date:" and its field. Points from the page's
// top left.
async function authorForm(p: Awaited<ReturnType<typeof person>>) {
  const made = await p.json('POST', '/pdf/new', { folder: '/', name: 'Authors.pdf', from: 'blank', pages: 1 })
  const ops: unknown[] = []
  for (let r = 0; r < 3; r++) {
    const y = 200 + r * 26
    ops.push(
      { op: 'add_text', page: 1, point: [42, y + 5], text: 'Title and name:', size: 9 },
      { op: 'add_field', page: 1, type: 'text', rect: [104, y, 227, y + 21], name: `Name ${r + 1}` },
      { op: 'add_text', page: 1, point: [230, y + 5], text: 'Highest degree:', size: 9 },
      { op: 'add_field', page: 1, type: 'text', rect: [287, y, 343, y + 21], name: `Deg ${r + 1}` },
      { op: 'add_text', page: 1, point: [346, y + 5], text: 'Signature: ..............................', size: 9 },
      { op: 'add_field', page: 1, type: 'signature', rect: [385, y, 484, y + 21], name: `Signature ${r + 1}` },
      { op: 'add_text', page: 1, point: [488, y + 5], text: 'Date:', size: 9 },
      { op: 'add_field', page: 1, type: 'text', rect: [515, y, 568, y + 21], name: `Date ${r + 1}` })
  }
  const doc = await p.json('GET', `/pdf/${made.id}`)
  await p.json('POST', `/pdf/${made.id}/edit`, { etag: doc.etag, ops })
  return made.id as number
}

test('Fill & Sign through an author form: each signature in its own field', async ({ page, baseURL }, info) => {
  const p = await person(page, info, baseURL!, 'rows')
  const id = await authorForm(p)
  await openWithBar(page, id, /^This document has 9 fields to fill and 3 places to sign$/)
  await shot(page, info, 'pdf-detect-rows-bar')
  await page.getByRole('button', { name: 'Fill & Sign' }).click()
  const g = guide(page)
  // The signature fields first (a signature field is required), then the
  // text fields in reading order: twelve steps, three places.
  await expect(g).toContainText('1 of 12 · Signature')
  const places = page.locator('.pdf-shape.place')
  await expect(places).toHaveCount(3)
  // Each place is on its row's dots: right of the degree's field, left of
  // the date's, over no field the form has.
  const inputs = page.locator('.page[data-page-number="1"] .annotationLayer input')
  await expect(inputs).toHaveCount(9, { timeout: 15_000 })
  const boxes = await inputs.evaluateAll((els) => els.map((e) => { const r = e.getBoundingClientRect(); return [r.left, r.top, r.right, r.bottom] }))
  // Three columns of inputs by their left edges: names, degrees, dates.
  const lefts = boxes.map((f) => f[0]).sort((x, y) => x - y)
  const degRight = Math.max(...boxes.filter((f) => f[0] >= lefts[3] - 1 && f[0] <= lefts[5] + 1).map((f) => f[2]))
  const dateLeft = lefts[6]
  for (let i = 0; i < 3; i++) {
    const b = (await places.nth(i).boundingBox())!
    for (const f of boxes) {
      const overlap = Math.min(b.x + b.width, f[2]) - Math.max(b.x, f[0]) > 1 && Math.min(b.y + b.height, f[3]) - Math.max(b.y, f[1]) > 1
      expect(overlap, `place ${i} over a field`).toBe(false)
    }
    expect(b.x).toBeGreaterThanOrEqual(degRight - 1)
    expect(b.x + b.width).toBeLessThanOrEqual(dateLeft + 1)
  }
  await shot(page, info, 'pdf-detect-rows-guide')
  await g.getByRole('button', { name: 'Sign', exact: true }).click()
  await draw(page)
  await page.getByRole('dialog', { name: 'Signature' }).getByRole('button', { name: 'Use this' }).click()
  await expect(page.locator('.pdf-shape.placed img')).toBeVisible()
  await expect(g).toContainText('2 of 12 · Signature')
  // Text anywhere, by hand.
  await g.getByRole('button', { name: 'Add', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Text' }).click()
  const dlg = page.getByRole('dialog', { name: 'Text' })
  await dlg.getByLabel('Text').fill('Corresponding author')
  await dlg.getByRole('button', { name: 'Place' }).click()
  await expect(page.locator('.pdf-shape.placed', { hasText: 'Corresponding author' })).toBeVisible()
  await expect(g).toContainText('13 of 13 · Text')
  // Initials, added by hand too: below the text, never over it.
  await g.getByRole('button', { name: 'Add', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Initials' }).click()
  await draw(page)
  await page.getByRole('dialog', { name: 'Initials' }).getByRole('button', { name: 'Use this' }).click()
  await expect(g).toContainText('14 of 14 · Initials')
  await expect(page.locator('.pdf-shape.placed img')).toHaveCount(2)
  const put = await Promise.all([page.locator('.pdf-shape.placed', { hasText: 'Corresponding author' }), page.locator('.pdf-shape.placed img').last().locator('..')]
    .map(async (l) => { const r = (await l.boundingBox())!; return [r.x, r.y, r.x + r.width, r.y + r.height] }))
  for (let i = 0; i < put.length; i++) {
    for (let j = i + 1; j < put.length; j++) {
      const [a, b] = [put[i], put[j]]
      expect(Math.min(a[2], b[2]) - Math.max(a[0], b[0]) > 1 && Math.min(a[3], b[3]) - Math.max(a[1], b[1]) > 1, `placed ${i} and ${j} overlap`).toBe(false)
    }
  }
  await shot(page, info, 'pdf-detect-rows-placed')
  await g.getByRole('button', { name: 'Done' }).click()
  await expect(page.getByText('Saved').first()).toBeVisible({ timeout: 60_000 })
})

test('no bar for a flat form or a scan: printed lines are not fields', async ({ page, baseURL }, info) => {
  const p = await person(page, info, baseURL!, 'flat')
  for (const [name, file] of [['foia.pdf', 'flat-form.pdf'], ['contract.pdf', 'scanned-contract.pdf']]) {
    const id = await p.upload('/' + name, fx(file))
    const needs = await p.json('GET', `/pdf/${id}/needs`)
    expect(needs.counts).toEqual({ fill: 0, sign: 0 })
    const answered = page.waitForResponse((r) => r.url().includes(`/pdf/${id}/needs`))
    await page.goto(`/pdf/${id}`)
    await answered
    await expect(page.locator('.page[data-page-number="1"] .canvasWrapper canvas').first()).toBeVisible({ timeout: 30_000 })
    await expect(page.locator('.pdf-needs')).toHaveCount(0)
  }
  await shot(page, info, 'pdf-detect-scan-no-bar')
})

test('Files marks PDFs that need a signature and lists them', async ({ page, baseURL }, info) => {
  const p = await person(page, info, baseURL!, 'badge')
  await p.json('POST', '/files/folder', { path: '/Forms' })
  await p.upload('/Forms/foia.pdf', fx('flat-form.pdf'))
  await p.upload('/Forms/letter.pdf', fx('doc.pdf'))
  // An agreement with a signature field of its own.
  const made = await p.json('POST', '/pdf/new', { folder: '/Forms', name: 'agreement.pdf', from: 'blank', pages: 1 })
  const doc = await p.json('GET', `/pdf/${made.id}`)
  await p.json('POST', `/pdf/${made.id}/edit`, { etag: doc.etag, ops: [{ op: 'add_field', page: 1, type: 'signature', rect: [72, 600, 300, 640], name: 'Signature' }] })
  // One place to sign: its field (asked now, so the answer is kept for
  // the marks rather than waiting for the background analysis).
  expect((await p.json('GET', `/pdf/${made.id}/needs`)).counts).toEqual({ fill: 0, sign: 1 })
  await page.goto('/files/all/Forms')
  const row = page.getByRole('row').filter({ hasText: 'agreement.pdf' })
  await expect(async () => {
    await page.reload()
    await expect(row.locator('.badge', { hasText: 'Sign' })).toBeVisible({ timeout: 3_000 })
  }).toPass({ timeout: 120_000 })
  for (const other of ['foia.pdf', 'letter.pdf']) {
    await expect(page.getByRole('row').filter({ hasText: other }).locator('.badge', { hasText: /Sign|Fill/ })).toHaveCount(0)
  }
  await shot(page, info, 'pdf-detect-badge')
  await page.goto('/files/to-sign')
  await expect(page.locator('.files-head .crumbs')).toContainText('Needs my signature')
  await expect(page.getByRole('row').filter({ hasText: 'agreement.pdf' })).toBeVisible()
  await expect(page.getByRole('row').filter({ hasText: 'foia.pdf' })).toHaveCount(0)
  await expect(page.getByRole('row').filter({ hasText: 'letter.pdf' })).toHaveCount(0)
  await shot(page, info, 'pdf-detect-to-sign')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, 'pdf-detect-to-sign-dark')
})

test('a request places fields for two signers from the layout', async ({ page, baseURL }, info) => {
  const p = await person(page, info, baseURL!, 'req')
  const id = await p.upload('/tenancy.pdf', fx('tenancy-request.pdf'))
  await page.goto(`/pdf/signing/new?file=${id}`)
  await page.getByRole('button', { name: 'Add a signer' }).click()
  const names = page.getByLabel('Name')
  await names.nth(0).fill('Olu Owner')
  await page.getByLabel('Email').nth(0).fill('olu@example.org')
  await names.nth(1).fill('Hana Head')
  await page.getByLabel('Email').nth(1).fill('hana@example.org')
  // The owner's and the household head's blocks, given to signers 1 and 2.
  const boxes = page.locator('.sign-box')
  await expect(boxes.filter({ hasText: 'Owner' }).first()).toBeVisible({ timeout: 60_000 })
  await expect(boxes.filter({ hasText: /· 1 · Owner/ }).first()).toBeVisible()
  await expect(boxes.filter({ hasText: /· 2 · Head of household/ }).first()).toBeVisible()
  // Fields whose party the layout does not name wait for the sender:
  // the first is given to the second signer by hand, the rest removed.
  const loose = page.locator('.sign-box.unassigned')
  await boxes.first().scrollIntoViewIfNeeded()
  await shot(page, info, 'pdf-detect-request')
  if (await loose.count()) {
    await loose.first().click()
    await page.getByLabel('Field for').selectOption('1')
    while (await loose.count()) {
      await loose.first().click()
      await page.getByRole('button', { name: 'Remove', exact: true }).click()
    }
  }
  await expect(page.getByText(/no signer yet/)).toHaveCount(0)
  // Moved: dragged 30 points to the right.
  const first = boxes.filter({ hasText: /Signature · 1/ }).first()
  await first.scrollIntoViewIfNeeded()
  const b = (await first.boundingBox())!
  await page.mouse.move(b.x + b.width / 2, b.y + b.height / 2)
  await page.mouse.down()
  await page.mouse.move(b.x + b.width / 2 + 40, b.y + b.height / 2, { steps: 5 })
  await page.mouse.up()
  expect((await first.boundingBox())!.x).toBeGreaterThan(b.x + 20)
  // Given to the other signer, then one removed.
  await first.click()
  await page.getByLabel('Field for').selectOption('1')
  await expect(page.locator('.sign-box').filter({ hasText: /Signature · 2/ })).toHaveCount(2)
  await page.getByLabel('Field for').selectOption('0')
  const before = await boxes.count()
  await page.getByRole('button', { name: 'Remove', exact: true }).click()
  await expect(boxes).toHaveCount(before - 1)
  // Put back by hand, then sent.
  await page.getByLabel('For', { exact: true }).selectOption('0')
  await page.getByLabel('Field', { exact: true }).selectOption('signature')
  await page.getByTestId('page-2').click({ position: { x: 100, y: 200 } })
  await shot(page, info, 'pdf-detect-request-edited')
  await page.getByRole('button', { name: 'Send' }).click()
  await expect(page).toHaveURL(/\/pdf\/signing\/requests\/\d+/, { timeout: 60_000 })
})
