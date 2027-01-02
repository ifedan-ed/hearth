// Drafts of signing requests, at desktop, phone and iPhone (WebKit)
// widths: a request in progress is saved as a draft as it is made; left
// for the Sent list, it is listed as Draft with the document's name and
// date, reopens exactly as it was left (signer, message, fields where
// they were), takes a moved field, survives a reload, and is sent; a
// second draft is deleted from the list. That a draft reaches nobody
// (no links, inbox entries or mail) is covered by the Go tests
// (TestSigningDrafts). Needs the PDF engine.
import { readFileSync } from 'node:fs'
import { expect, test, type Page } from '@playwright/test'
import { api, makeUser, nav, password, shot, signIn, signedIn, unique, uploadFile, watchPolicy } from './helpers'

test.setTimeout(150_000)

let bad: string[] = []
test.beforeEach(({ page }) => { bad = watchPolicy(page) })
test.afterEach(() => expect(bad, 'no policy violations').toEqual([]))

const pdf = readFileSync(new URL('./fixtures/doc.pdf', import.meta.url))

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

// The placed fields on page 1 (not the ghost), and Ann's signature.
const fields = (page: Page) => page.getByTestId('page-1').locator('.sign-box:not(.sign-ghost)')
const anns = (page: Page) => fields(page).filter({ hasText: 'Ann First · Signature' })

type Draft = { id: number; name: string; draft?: { message: string; fields: { signer: number; box: { x: number; y: number } }[] } }

test('a request kept as a draft, reopened, moved, sent; another deleted', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'drown')
  await makeUser(baseURL!, owner)
  const file = await uploadFile(baseURL!, owner, '/Lease.pdf', pdf)
  const a = await api(baseURL!, owner, password)
  const drafts = async () => (await a.call('GET', '/signing/drafts') as { drafts: Draft[] }).drafts
  await signIn(page, owner, password)
  await signedIn(page)

  // Made: a signer, a message and a signature field; saved by itself.
  await page.goto(`/pdf/signing/new?file=${file}`)
  await expect(page.getByTestId('page-1')).toBeVisible({ timeout: 30_000 })
  await page.getByLabel('Name', { exact: true }).fill('Ann First')
  await page.getByLabel('Email').fill('ann@example.org')
  await page.getByLabel('Identity check for signer 1').selectOption('link')
  await page.getByLabel('Message').fill('The lease for the flat')
  await tapPage(page, 0.3, 0.8)
  await expect(anns(page)).toHaveCount(1)
  await expect(page.getByText('Draft saved')).toBeVisible()
  await expect(page).toHaveURL(/[?&]draft=\d+/)
  await expect.poll(async () => (await drafts()).length).toBe(1)
  const count = await fields(page).count()
  // The signature is in it: "Draft saved" may still be about the save
  // before it was placed, and a page load now would lose it.
  await expect.poll(async () => ((await a.call('GET', `/signing/drafts/${(await drafts())[0].id}`)) as Draft).draft?.fields.length).toBe(count)
  await fits(page)
  await shot(page, info, 'sd1-made')

  // Left, and listed as a draft with the document's name and date.
  await page.goto('/pdf/signing/sent')
  const row = page.getByRole('list', { name: 'Drafts' }).getByRole('listitem').filter({ hasText: 'Lease.pdf' })
  await expect(row.getByText('Draft', { exact: true })).toBeVisible()
  const today = await page.evaluate(() => new Date().toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' }))
  await expect(row.getByText(today)).toBeVisible()
  await fits(page)
  await shot(page, info, 'sd2-listed')

  // Reopened as it was left.
  await row.getByRole('link').click()
  await expect(page.getByTestId('page-1')).toBeVisible({ timeout: 30_000 })
  await expect(page.getByLabel('Name', { exact: true })).toHaveValue('Ann First')
  await expect(page.getByLabel('Email')).toHaveValue('ann@example.org')
  await expect(page.getByLabel('Message')).toHaveValue('The lease for the flat')
  await expect(anns(page)).toHaveCount(1)
  await expect(fields(page)).toHaveCount(count)
  await shot(page, info, 'sd3-reopened')

  // "Request signatures" leaves it for a new one; Back opens it again.
  await (await nav(page, 'PDF')).getByRole('link', { name: 'Request signatures' }).click()
  await expect(page.getByText('Choose the PDF to send for signing.')).toBeVisible()
  await page.goBack()
  await expect(page.getByTestId('page-1')).toBeVisible({ timeout: 30_000 })
  await expect(page.getByLabel('Name', { exact: true })).toHaveValue('Ann First')
  await expect(anns(page)).toHaveCount(1)

  // A field moved is saved, and a reload shows it where it was put.
  const before = (await drafts())[0]
  const x0 = (await a.call('GET', `/signing/drafts/${before.id}`) as Draft).draft!.fields.find((f) => f.signer === 0)!.box.x
  await anns(page).scrollIntoViewIfNeeded()
  const b0 = (await anns(page).boundingBox())!
  await page.mouse.move(b0.x + b0.width / 2, b0.y + b0.height / 2)
  await page.mouse.down()
  await page.mouse.move(b0.x + b0.width / 2 + 40, b0.y + b0.height / 2 - 20, { steps: 6 })
  await page.mouse.up()
  await expect.poll(async () => (await a.call('GET', `/signing/drafts/${before.id}`) as Draft).draft!.fields.find((f) => f.signer === 0)!.box.x).toBeGreaterThan(x0 + 10)
  const l0 = (await page.getByTestId('page-1').boundingBox())!
  const moved = (await anns(page).boundingBox())!
  await page.reload()
  await expect(page.getByTestId('page-1')).toBeVisible({ timeout: 30_000 })
  await expect(anns(page)).toHaveCount(1)
  await anns(page).scrollIntoViewIfNeeded()
  const l1 = (await page.getByTestId('page-1').boundingBox())!
  const again = (await anns(page).boundingBox())!
  // Where it stands on the page, as a share of the page's width (the
  // page is drawn at the same width after the reload).
  expect(Math.abs((again.x - l1.x) / l1.width - (moved.x - l0.x) / l0.width)).toBeLessThan(0.01)
  expect(Math.abs((again.y - l1.y) / l1.width - (moved.y - l0.y) / l0.width)).toBeLessThan(0.01)
  await expect(page.getByLabel('Name', { exact: true })).toHaveValue('Ann First')
  await shot(page, info, 'sd4-moved-reloaded')

  // Sent: the request goes out and the draft is gone.
  await page.getByRole('button', { name: 'Send' }).click()
  // (The request screen has a Signers heading too: the address says it was sent.)
  await expect(page).toHaveURL(/\/pdf\/signing\/requests\/\d+$/, { timeout: 30_000 })
  await expect(page.getByRole('heading', { name: 'Signers' })).toBeVisible()
  expect(await drafts()).toEqual([])
  await page.goto('/pdf/signing/sent')
  await expect(page.getByText('0 of 1 signed')).toBeVisible()
  await expect(page.getByRole('list', { name: 'Drafts' })).toHaveCount(0)
  await shot(page, info, 'sd5-sent')

  // Another draft, deleted from the list.
  await page.goto(`/pdf/signing/new?file=${file}`)
  await expect(page.getByTestId('page-1')).toBeVisible({ timeout: 30_000 })
  await page.getByLabel('Name', { exact: true }).fill('Bo Second')
  await expect(page.getByText('Draft saved')).toBeVisible()
  await page.goto('/pdf/signing/sent')
  const second = page.getByRole('list', { name: 'Drafts' }).getByRole('listitem')
  await expect(second).toHaveCount(1)
  await second.getByRole('button', { name: 'Delete the draft for Lease.pdf' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
  await expect(page.getByRole('list', { name: 'Drafts' })).toHaveCount(0)
  expect(await drafts()).toEqual([])
  await shot(page, info, 'sd6-deleted')
  await a.dispose()
})
