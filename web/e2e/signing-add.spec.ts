// Adding a signer to a request already sent (a co-author who joins late),
// at desktop, phone and iPhone (WebKit) widths: Add signer on the request
// under Signing > Sent, the same signer form as Request signatures, their
// place in the order, their fields placed on the document beside the
// others' (shown where they are), Send; the request then lists them where
// they were put and the audit trail says who added them. Once someone has
// signed, only signature fields can be added. Needs the PDF engine.
import { readFileSync } from 'node:fs'
import { expect, test, type Page } from '@playwright/test'
import { api, makeUser, password, shot, signIn, signedIn, unique, uploadFile, watchPolicy } from './helpers'

test.setTimeout(150_000)

let bad: string[] = []
test.beforeEach(({ page }) => { bad = watchPolicy(page) })
test.afterEach(() => expect(bad, 'no policy violations').toEqual([]))

const pdf = readFileSync(new URL('./fixtures/doc.pdf', import.meta.url))
const mark = readFileSync(new URL('./fixtures/scan.png', import.meta.url)).toString('base64')

// tapPage presses a point on a document page (fractions of its size).
async function tapPage(page: Page, fx: number, fy: number) {
  const layer = page.getByTestId('page-1')
  await layer.scrollIntoViewIfNeeded()
  const b = (await layer.boundingBox())!
  await page.mouse.click(b.x + b.width * fx, b.y + b.height * fy)
}

// fits says nothing reaches past the screen's sides.
async function fits(page: Page) {
  const over = await page.evaluate(() => document.scrollingElement!.scrollWidth - innerWidth)
  expect(over, 'nothing wider than the screen').toBeLessThanOrEqual(1)
}

const sig = (signer: number, x: number) => ({ signer, kind: 'signature', box: { page: 1, x, y: 600, w: 150, h: 40 } })

test('adding a signer to a request already sent', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'addown')
  const bob = unique(info, 'addbob')
  await makeUser(baseURL!, owner)
  await makeUser(baseURL!, bob)
  const file = await uploadFile(baseURL!, owner, '/Paper.pdf', pdf)
  const a = await api(baseURL!, owner, password)
  type Req = { id: number; signers: { name: string; position: number; status: string; link?: string }[] }
  const req = await a.call('POST', '/signing/requests', {
    fileId: file, ordered: true,
    signers: [{ name: 'Ann First', email: 'ann@example.org', verify: 'link' }, { name: 'Ben Second', email: 'ben@example.org', verify: 'link' }],
    fields: [sig(0, 40), sig(1, 220)],
  }) as Req

  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto(`/pdf/signing/requests/${req.id}`)
  await page.getByRole('button', { name: 'Add signer' }).click()
  await expect(page.getByRole('heading', { name: 'Add signer: Paper' })).toBeVisible()
  await expect(page.getByTestId('page-1')).toBeVisible({ timeout: 30_000 })
  // The others' fields are shown where they are.
  await expect(page.locator('.sign-box.fixed')).toHaveCount(2)
  await page.getByLabel('Has a Hearth account').check()
  await page.getByLabel('Username').fill(bob)
  // Before Ben: Ann's turn has come, so nobody goes before her.
  const signs = page.getByLabel('Signs')
  await expect(signs.locator('option')).toHaveText(['Before Ben Second', 'Last'])
  await signs.selectOption({ label: 'Before Ben Second' })
  const send = page.getByRole('button', { name: 'Send' })
  await expect(send).toBeDisabled()
  await tapPage(page, 0.3, 0.85)
  await page.getByLabel('Field', { exact: true }).selectOption('date')
  await tapPage(page, 0.7, 0.85)
  await expect(page.locator('.sign-box.movable')).toHaveCount(2)
  // Ben's field is numbered as he will be: third.
  await expect(page.locator('.sign-box.fixed')).toHaveText(['Signature · 1', 'Signature · 3'])
  await fits(page)
  await shot(page, info, 'sa1-add-signer')
  await send.click()

  // Back on the request: Bob second, waiting; Ben third; the trail says so.
  await expect(page.getByRole('heading', { name: 'Signers' })).toBeVisible({ timeout: 30_000 })
  await expect(page.locator('.sign-signers > li strong')).toHaveText(['1. Ann First', /^2\. /, '3. Ben Second'])
  await expect(page.locator('.sign-trail').getByText('Signer added', { exact: true })).toBeVisible()
  await shot(page, info, 'sa2-request')

  // Ann signs; after that, only signature fields can be added.
  const now = await a.call('GET', `/signing/requests/${req.id}`) as Req
  const tok = now.signers.find((s) => s.name === 'Ann First')!.link!.split('/').pop()!
  const anon = await api(baseURL!, bob, password)
  await anon.call('POST', `/sign/${tok}/consent`)
  await anon.call('POST', `/sign/${tok}/sign`, { source: 'drawn', signature: mark })
  await anon.dispose()
  await page.reload()
  await page.getByRole('button', { name: 'Add signer' }).click()
  await expect(page.getByTestId('page-1')).toBeVisible({ timeout: 30_000 })
  await expect(page.getByLabel('Field', { exact: true }).locator('option')).toHaveText(['Signature'])
  await page.getByLabel('Name', { exact: true }).fill('Cleo Late')
  await page.getByLabel('Email').fill('cleo@example.org')
  await page.getByLabel(/Identity check/).selectOption('link')
  await tapPage(page, 0.5, 0.92)
  await fits(page)
  await shot(page, info, 'sa3-add-after-signing')
  await page.getByRole('button', { name: 'Send' }).click()
  await expect(page.locator('.sign-signers > li strong')).toHaveText(['1. Ann First', /^2\. /, '3. Ben Second', '4. Cleo Late'], { timeout: 30_000 })
  await shot(page, info, 'sa4-request-after')
  await a.dispose()
})
