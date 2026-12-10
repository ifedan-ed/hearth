// Placeholder signers, at desktop, phone and iPhone (WebKit) widths: a
// signer not known when the request is sent (Not known yet, a label),
// their fields placed with everyone's; Sent says how many are not
// assigned yet; after the first signature the sender names the person
// on the request (Assign: the same signer form) and the trail records it.
// Removing one and Finish without the rest are covered by the Go tests
// (TestSigningPlaceholderRemoveFinish). Needs the PDF engine.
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

async function fits(page: Page) {
  const over = await page.evaluate(() => document.scrollingElement!.scrollWidth - innerWidth)
  expect(over, 'nothing wider than the screen').toBeLessThanOrEqual(1)
}

test('a placeholder signer, named after the first signature', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'phown')
  await makeUser(baseURL!, owner)
  const file = await uploadFile(baseURL!, owner, '/Joint.pdf', pdf)
  await signIn(page, owner, password)
  await signedIn(page)

  await page.goto(`/pdf/signing/new?file=${file}`)
  await expect(page.getByTestId('page-1')).toBeVisible({ timeout: 30_000 })
  await page.getByLabel('Name', { exact: true }).fill('Ann First')
  await page.getByLabel('Email').fill('ann@example.org')
  await page.getByLabel('Identity check for signer 1').selectOption('link')
  await page.getByRole('button', { name: 'Add a signer' }).click()
  await page.getByLabel('Not known yet').nth(1).check()
  await page.getByLabel('Label').fill('Co-author')
  await tapPage(page, 0.3, 0.75)
  await page.getByRole('radiogroup', { name: 'For' }).getByRole('radio', { name: 'Co-author' }).click()
  await tapPage(page, 0.3, 0.85)
  await page.getByRole('radiogroup', { name: 'Field' }).getByRole('radio', { name: 'Text' }).click()
  await tapPage(page, 0.7, 0.85)
  await page.getByRole('radiogroup', { name: 'Field' }).getByRole('radio', { name: 'Date' }).click()
  await tapPage(page, 0.7, 0.92)
  await fits(page)
  await shot(page, info, 'sp1-new-with-placeholder')
  await page.getByRole('button', { name: 'Send' }).click()

  await expect(page.getByRole('heading', { name: 'Signers' })).toBeVisible({ timeout: 30_000 })
  const row = page.locator('.sign-signers > li').filter({ hasText: 'Co-author' })
  await expect(row.getByText('Not assigned yet')).toBeVisible()
  await expect(row.getByRole('button', { name: 'Assign' })).toBeVisible()
  await shot(page, info, 'sp2-request-placeholder')

  // Sent says so too.
  await page.goto('/pdf/signing/sent')
  await expect(page.getByText('0 of 2 signed · 1 not assigned yet')).toBeVisible()

  // Ann signs (through her link, by the API), then the sender names Carol.
  const a = await api(baseURL!, owner, password)
  const id = Number((await a.call('GET', '/signing/requests') as { requests: { id: number }[] }).requests[0].id)
  const r = await a.call('GET', `/signing/requests/${id}`) as { signers: { name: string; link?: string }[] }
  const tok = r.signers.find((s) => s.name === 'Ann First')!.link!.split('/').pop()!
  await a.call('POST', `/sign/${tok}/consent`)
  await a.call('POST', `/sign/${tok}/sign`, { source: 'drawn', signature: mark })
  await a.dispose()

  await page.goto(`/pdf/signing/requests/${id}`)
  await row.getByRole('button', { name: 'Assign' }).click()
  const form = page.getByLabel('Assign Co-author')
  await form.getByLabel('Name', { exact: true }).fill('Carol Coauthor')
  await form.getByLabel('Email').fill('carol@example.org')
  await form.getByLabel(/Identity check/).selectOption('link')
  await fits(page)
  await shot(page, info, 'sp3-assign')
  await form.getByRole('button', { name: 'Assign' }).click()
  await expect(page.locator('.sign-signers > li strong')).toHaveText(['1. Ann First', '2. Carol Coauthor'], { timeout: 30_000 })
  await expect(page.locator('.sign-signers > li').filter({ hasText: 'Carol Coauthor' }).getByText('To sign')).toBeVisible()
  await expect(page.getByLabel('Signing link for Carol Coauthor')).toBeVisible()
  await expect(page.locator('.sign-trail').getByText('Signer named', { exact: true })).toBeVisible()
  await shot(page, info, 'sp4-assigned')
})
