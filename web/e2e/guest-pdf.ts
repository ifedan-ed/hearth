// Guests with PDFs shared with them, for guest-pdf.spec.ts: the owner, the
// guest signed in with the code mailed to them, and signing as they do.
import { expect, type Page, type TestInfo } from '@playwright/test'
import { makeUser, signedIn, unique } from './helpers'
import { newest } from './mailbox'
import { session, tool } from './pdfpage'

export const EDIT = 3 // read and update, as Can edit gives on a file
export const EDIT_FOLDER = 15
export const VIEW = 1

// lease is a one-page form with a Name field, made in folder.
export async function lease(owner: Awaited<ReturnType<typeof session>>, folder: string) {
  const { id } = await owner.json('POST', '/pdf/new', { folder, name: 'Lease.pdf', from: 'text', text: 'Lease\n\nName' }) as { id: number }
  const { etag } = await owner.json('GET', `/pdf/${id}`)
  await owner.json('POST', `/pdf/${id}/edit`, { etag, ops: [{ op: 'add_field', page: 1, type: 'text', rect: [150, 120, 400, 142], name: 'Name' }] })
  return id
}

// people are an owner and a guest with an address, the guest signed in on
// page with the code mailed there.
export async function people(page: Page, info: TestInfo, baseURL: string) {
  const name = unique(info, 'gpo')
  await makeUser(baseURL, name, { displayName: 'Hana Host' })
  const owner = await session(baseURL, name)
  const address = `${unique(info, 'gpg')}@hearth.test`
  const guest = await makeUser(baseURL, address, { kind: 'guest', email: address })
  const enter = async () => {
    await page.goto('/')
    await page.getByRole('button', { name: 'Guest sign in' }).click()
    await page.getByLabel('Email').fill(address)
    await page.getByRole('button', { name: 'Send code' }).click()
    let mail = ''
    await expect.poll(() => (mail = newest(address, /^Your Hearth Suite code: \d{6}/)), { timeout: 20_000 }).not.toBe('')
    await page.getByLabel('Code').fill(mail.match(/^Subject: Your Hearth Suite code: (\d{6})/m)![1])
    await page.getByRole('button', { name: 'Sign in' }).click()
    await signedIn(page)
  }
  return { name, owner, guest, address, enter }
}

export const wide = (page: Page) => page.viewportSize()!.width >= 1024
export const nameField = (page: Page) => page.locator('.annotationLayer [name="Name"]')

// startSigning opens Sign from the PDF's editor, draws the guest's first
// signature and places it on the page; it answers the steps' panel, open.
export async function startSigning(page: Page) {
  if (wide(page)) await page.getByRole('link', { name: 'Sign', exact: true }).click()
  else await tool(page, 'Sign')
  const layer = page.getByTestId('page-1')
  await expect(layer).toBeVisible({ timeout: 30_000 })
  const steps = page.getByRole('complementary', { name: 'Signing' })
  const bar = page.locator('.sign-self-bar')
  if (!wide(page)) await bar.getByRole('button', { expanded: false }).tap()
  await steps.getByRole('button', { name: 'New signature' }).click()
  const pad = page.getByTestId('sign-pad')
  await expect(pad).toBeVisible()
  const b = (await pad.boundingBox())!
  await page.mouse.move(b.x + 20, b.y + b.height * 0.6)
  await page.mouse.down()
  for (let i = 1; i <= 12; i++) await page.mouse.move(b.x + 20 + i * (b.width - 60) / 12, b.y + b.height * (i % 2 ? 0.3 : 0.7))
  await page.mouse.up()
  const adding = page.getByRole('dialog', { name: 'Add a signature' })
  await adding.getByRole('button', { name: 'Use this' }).click()
  await expect(adding).toBeHidden()
  if (!wide(page)) await steps.getByRole('button', { name: 'Close' }).tap()
  const l = (await layer.boundingBox())!
  const position = { x: l.width * 0.55, y: l.height * 0.4 }
  if (wide(page)) await layer.click({ position })
  else {
    await layer.tap({ position })
    await bar.getByRole('button', { expanded: false }).tap()
  }
  await expect(steps.getByText('Page 1', { exact: true })).toBeVisible()
  return steps
}

// pressSign signs and answers what the server made.
export async function pressSign(page: Page) {
  if (!wide(page)) await page.getByRole('complementary', { name: 'Signing' }).getByRole('button', { name: 'Close' }).tap()
  const [res] = await Promise.all([
    page.waitForResponse('**/api/v1/signing/sign', { timeout: 60_000 }),
    page.getByRole('button', { name: 'Sign', exact: true }).click(),
  ])
  expect(res.status(), await res.text()).toBe(200)
  return await res.json() as { fileId: number; path: string; level: string }
}
