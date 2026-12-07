// Detecting what a PDF asks for, end to end, at desktop, phone and on an
// iPhone (WebKit): the bar ("This document has ..."), Fill & Sign through
// a form (fields focused in turn, Next and Previous, a drawn signature)
// and through a flat scanned contract (Recognise text queued from the
// bar, then a saved signature in a place found in the recognised text),
// the Files badge and "Needs my signature", and a signing request whose
// fields are placed for two signers from the layout, then moved, given
// to the other signer and removed.
//
// Fixtures (all US government works, public domain): fw9.pdf (IRS Form
// W-9: fields, and a flat signature line), flat-form.pdf (CIA's FOIA
// Certification of Identity: no fields, "Signature: ____ Date: ____"),
// scanned-contract.pdf (Civil Service Form 2806-1 of 1939, image only),
// tenancy-request.pdf (HUD-52517: the owner's and the household head's
// signature blocks). lab-report.typ (made here: text, a logo, a pictured
// chart and a drawn chart, no scan).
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

// open goes to the workspace and waits for the bar.
async function openWithBar(page: Page, id: number, text: RegExp) {
  await page.goto(`/pdf/${id}`)
  await expect(page.locator('.page[data-page-number="1"] .canvasWrapper canvas').first()).toBeVisible({ timeout: 30_000 })
  await expect(page.locator('.pdf-needs')).toContainText(text, { timeout: 120_000 })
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
  await openWithBar(page, id, /This document has \d+ fields to fill and 1 place to sign/)
  await shot(page, info, 'pdf-detect-bar')
  await page.getByRole('button', { name: 'Fill & Sign' }).click()
  const g = guide(page)
  await expect(g).toContainText(/1 of \d+/)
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
    for (const name of ['Previous', 'Next', 'Done']) expect((await g.getByRole('button', { name }).boundingBox())!.height).toBeGreaterThanOrEqual(44)
    const fb = await page.evaluate(() => document.activeElement!.getBoundingClientRect().bottom)
    expect(fb).toBeLessThan(gb.y)
  }
  await shot(page, info, 'pdf-detect-field')
  // The place to sign: the signature line under "Signature of U.S. person".
  await page.locator('.pdf-shape.place').first().click()
  await g.getByRole('button', { name: 'Sign', exact: true }).click()
  const dlg = page.getByRole('dialog', { name: 'Signature' })
  await draw(page)
  await shot(page, info, 'pdf-detect-draw')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, 'pdf-detect-draw-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  await dlg.getByRole('button', { name: 'Use this' }).click()
  await expect(page.locator('.pdf-shape.placed img')).toBeVisible()
  await shot(page, info, 'pdf-detect-placed')
  await g.getByRole('button', { name: 'Done' }).click()
  await expect(page.getByText('Saved').first()).toBeVisible({ timeout: 60_000 })
  await expect(g).toBeHidden({ timeout: 60_000 })
  // The new version: the name in its field, the signature placed; what
  // is left counts only the fields still empty.
  const left = await p.json('GET', `/pdf/${id}/needs`)
  expect(left.counts.sign).toBe(0) // the line is written in now
  expect(left.fields.some((f: { filled: boolean }) => f.filled)).toBe(true)
})

test('Fill & Sign through a scanned contract with a saved signature', async ({ page, baseURL }, info) => {
  const p = await person(page, info, baseURL!, 'scan')
  // A saved signature, as My signatures keeps them.
  const png = await page.evaluate(() => {
    const c = document.createElement('canvas')
    c.width = 240; c.height = 80
    const g = c.getContext('2d')!
    g.lineWidth = 3; g.strokeStyle = '#1b2a5c'; g.beginPath(); g.moveTo(10, 60); g.bezierCurveTo(60, 0, 120, 90, 230, 20); g.stroke()
    return c.toDataURL('image/png').split(',')[1]
  })
  await p.json('POST', '/signing/marks', { role: 'signature', source: 'drawn', png })
  const id = await p.upload('/contract.pdf', fx('scanned-contract.pdf'))
  test.skip(!(await p.json('GET', `/pdf/${id}`)).ocr, 'needs the text recognition helper (scripts/build-ocr-helper.sh)')
  // Not recognised yet: no places, the reason and the way to find them.
  await openWithBar(page, id, /Places to sign can be found once text is recognised/)
  const bar = page.locator('.pdf-needs')
  await shot(page, info, 'pdf-detect-scan-unread')
  // Recognise text is queued, not waited for: the button says so at
  // once, and the page needs no reload. Its notification brings the new
  // version, whose analysis reads the text layer: the places appear.
  await bar.getByRole('button', { name: 'Recognise text' }).click()
  await expect(bar.getByRole('button', { name: 'Recognising…' })).toBeDisabled()
  await shot(page, info, 'pdf-detect-scan-recognising')
  await expect(bar).toContainText(/places? to sign/, { timeout: 180_000 })
  // The person was told (the bell), and the places stay on a new visit.
  await page.getByRole('button', { name: /Notifications/ }).click()
  await expect(page.getByText(/Text recognised in contract\.pdf/)).toBeVisible()
  await page.keyboard.press('Escape')
  await openWithBar(page, id, /places? to sign/)
  await page.getByRole('button', { name: 'Fill & Sign' }).click()
  const g = guide(page)
  await g.getByRole('button', { name: 'Sign', exact: true }).click()
  await page.getByRole('dialog', { name: 'Signature' }).getByRole('button', { name: /Use my signature|Use this signature/ }).first().click()
  await expect(page.locator('.pdf-shape.placed img').first()).toBeVisible()
  await shot(page, info, 'pdf-detect-scan')
  await g.getByRole('button', { name: 'Done' }).click()
  await expect(page.getByText('Saved').first()).toBeVisible({ timeout: 60_000 })
})

test('Recognise text is offered for scans only, and closed stays closed', async ({ page, baseURL }, info) => {
  const p = await person(page, info, baseURL!, 'ocrbar')
  // A lab report full of text and charts: its picture-only pages are no
  // scan, so nothing is offered.
  const report = await p.upload('/report.pdf', fx('lab-report.pdf'))
  const needs = await p.json('GET', `/pdf/${report}/needs`)
  expect(needs.unread ?? []).toEqual([])
  await page.goto(`/pdf/${report}`)
  await expect(page.locator('.page[data-page-number="1"] .canvasWrapper canvas').first()).toBeVisible({ timeout: 30_000 })
  await expect(page.locator('.pdf-needs')).toHaveCount(0)
  await shot(page, info, 'pdf-detect-report-no-ocr')
  const scan = await p.upload('/contract.pdf', fx('scanned-contract.pdf'))
  test.skip(!(await p.json('GET', `/pdf/${scan}`)).ocr, 'needs the text recognition helper (scripts/build-ocr-helper.sh)')
  // A scan offers it; its × is remembered for that document.
  await openWithBar(page, scan, /Places to sign can be found once text is recognised/)
  await page.locator('.pdf-needs').getByRole('button', { name: 'Close' }).click()
  await expect(page.locator('.pdf-needs')).toHaveCount(0)
  const answered = page.waitForResponse((r) => r.url().includes(`/pdf/${scan}/needs`))
  await page.reload()
  await answered
  await expect(page.locator('.page[data-page-number="1"] .canvasWrapper canvas').first()).toBeVisible({ timeout: 30_000 })
  await expect(page.locator('.pdf-needs')).toHaveCount(0)
  // Another scan still offers it.
  const other = await p.upload('/contract-2.pdf', fx('scanned-contract.pdf'))
  await openWithBar(page, other, /Places to sign can be found once text is recognised/)
})

test('Files marks PDFs that need a signature and lists them', async ({ page, baseURL }, info) => {
  const p = await person(page, info, baseURL!, 'badge')
  await p.json('POST', '/files/folder', { path: '/Forms' })
  await p.upload('/Forms/foia.pdf', fx('flat-form.pdf'))
  await p.upload('/Forms/letter.pdf', fx('doc.pdf'))
  await page.goto('/files/all/Forms')
  const row = page.getByRole('row').filter({ hasText: 'foia.pdf' })
  await expect(async () => {
    await page.reload()
    await expect(row.locator('.badge', { hasText: 'Sign' })).toBeVisible({ timeout: 3_000 })
  }).toPass({ timeout: 120_000 })
  await expect(page.getByRole('row').filter({ hasText: 'letter.pdf' }).locator('.badge', { hasText: /Sign|Fill/ })).toHaveCount(0)
  await shot(page, info, 'pdf-detect-badge')
  await page.goto('/files/to-sign')
  await expect(page.locator('.files-head .crumbs')).toContainText('Needs my signature')
  await expect(page.getByRole('row').filter({ hasText: 'foia.pdf' })).toBeVisible()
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
