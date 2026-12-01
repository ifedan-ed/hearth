// Signing's screens on a phone (Maintainer, 2026-11-28: no back arrow, and the
// steps' form stacked over the document, so the page to tap was far below
// it). Sign a PDF: a header with a back arrow and the file's name on one
// line, the document first and full width, the steps folded into a bar at
// the bottom with Sign in reach, opened by a tap. The other signing
// screens and the PDF tools' panels: nothing wider than the screen, every
// control a finger can hit. Pictures of each go to PDF_EDIT_SHOTS.
import { readFileSync } from 'node:fs'
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { open, person } from './pdfpage'

test.setTimeout(180_000)
const shots = process.env.PDF_EDIT_SHOTS ?? 'screenshots/signing-phone'
const fx = (name: string) => readFileSync(new URL(`./fixtures/${name}`, import.meta.url))

async function look(page: Page, info: TestInfo, name: string) {
  await page.waitForLoadState('networkidle', { timeout: 5_000 }).catch(() => {})
  await page.screenshot({ path: `${shots}/${info.project.name}-${name}.png` })
}

// fits says nothing reaches past the screen's sides.
async function fits(page: Page) {
  const over = await page.evaluate(() => document.scrollingElement!.scrollWidth - innerWidth)
  expect(over, 'nothing wider than the screen').toBeLessThanOrEqual(1)
}

test('signing on a phone: the document first, the steps in a bar', async ({ page, baseURL }, info) => {
  test.skip(page.viewportSize()!.width >= 1024, 'phones only')
  const s = await person(page, info, baseURL!, 'signphone')
  const id = await s.upload('/Agreement.pdf', fx('doc.pdf'))

  await page.goto(`/pdf/signing/sign?file=${id}`)
  await expect(page.getByTestId('page-1')).toBeVisible({ timeout: 30_000 })
  await look(page, info, 'sp-1-sign')
  await expect(page.getByRole('button', { name: 'Back' })).toBeVisible()
  const head = page.getByRole('heading', { name: 'Agreement.pdf' })
  expect((await head.boundingBox())!.height, 'the name on one line').toBeLessThan(40)
  const view = page.viewportSize()!
  const doc = (await page.getByTestId('page-1').boundingBox())!
  expect(doc.y, 'the document first').toBeLessThan(view.height / 3)
  expect(doc.width, 'full width, inside the page gutters').toBeGreaterThanOrEqual(view.width - 48)
  const bar = page.locator('.sign-self-bar')
  await expect(bar.getByText('Tap to place')).toBeVisible()
  const sign = (await bar.getByRole('button', { name: 'Sign', exact: true }).boundingBox())!
  expect(sign.y + sign.height, 'Sign in reach').toBeLessThanOrEqual(view.height)
  expect(sign.height).toBeGreaterThanOrEqual(44)
  await fits(page)
  // A tap on the page places the signature there; the bar says where.
  await page.getByTestId('page-1').tap({ position: { x: doc.width * 0.6, y: doc.height * 0.5 } })
  await expect(bar.getByText('Page 1')).toBeVisible()
  await look(page, info, 'sp-2-placed')
  // The bar opens the steps; Close folds them.
  await bar.getByRole('button', { expanded: false }).tap()
  const steps = page.getByRole('complementary', { name: 'Signing' })
  await expect(steps.getByRole('button', { name: 'New signature' })).toBeVisible()
  await look(page, info, 'sp-3-steps')
  for (const b of await steps.getByRole('button').all()) {
    if (await b.isVisible()) expect((await b.boundingBox())!.height, await b.innerText()).toBeGreaterThanOrEqual(44)
  }
  await steps.getByRole('button', { name: 'Close' }).tap()
  await expect(steps).toBeHidden()
  // Back where the person came from.
  await page.getByRole('button', { name: 'Back' }).tap()
  await expect(page).not.toHaveURL(/\/pdf\/signing\/sign/)

  // The other signing screens.
  for (const [path, name] of [['/pdf/signing', 'sp-4-inbox'], [`/pdf/signing/new?file=${id}`, 'sp-5-request'], [`/pdf/signing/verify?file=${id}`, 'sp-6-verify'],
    ['/pdf/signing/signatures', 'sp-7-signatures'], ['/pdf/signing/certificates', 'sp-8-certificates']] as const) {
    await page.goto(path)
    await page.waitForLoadState('networkidle', { timeout: 10_000 }).catch(() => {})
    await look(page, info, name)
    await fits(page)
  }

  // The PDF tools' panels.
  await open(page, id)
  for (const [label, name] of [['Pages', 'sp-9-pages'], ['Search', 'sp-10-search'], ['Prepare form', 'sp-11-forms'], ['More tools', 'sp-12-tools']] as const) {
    const t = page.getByRole('toolbar', { name: 'PDF tools' }).getByRole('button', { name: label, exact: true })
    if (!(await t.count())) continue
    await t.click()
    await page.waitForTimeout(800)
    await look(page, info, name)
    await fits(page)
    await t.click()
  }
})
