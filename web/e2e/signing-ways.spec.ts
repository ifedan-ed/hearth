// Asking others to sign a PDF from wherever it is: beside Sign over the
// PDF (under More on a phone) whether or not it is signed, in its menu in
// Files and its details there, and in its details in a space's library.
// Request signatures opens with the file chosen; Back, Delete draft and
// Send lead back to the PDF at the page that was in view, whose own way
// back is still the folder. Who may only view the file is not offered it,
// and its address says why.
import { expect, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, openDetails, password, placeShare, section, shot, signIn, signedIn, unique, uploadFile, watchPolicy } from './helpers'
import { bookPages, makePdf } from './pdfgen'
import { open, settle, tool } from './pdfpage'

let violations: string[] = []
test.beforeEach(({ page }) => { violations = watchPolicy(page) })
test.afterEach(() => expect(violations, 'policy violations').toEqual([]))

const book = makePdf(bookPages(6, 5))
const heading = (page: Page, name: string) => page.getByRole('heading', { name: `Request signatures: ${name}` })
const back = (page: Page) => page.getByRole('button', { name: 'Back', exact: true })

// request presses Request signatures over the PDF.
async function request(page: Page, phone: boolean) {
  if (phone) await tool(page, 'Request signatures')
  else await page.getByRole('link', { name: 'Request signatures' }).click()
}

// onPage: the workspace shows page n of PDF id.
async function onPage(page: Page, id: number, n: number) {
  await expect(page).toHaveURL(new RegExp(`/pdf/${id}$`))
  await expect(page.locator(`.pdf-scroll .page[data-page-number="${n}"]`)).toBeInViewport({ ratio: 0.1, timeout: 30_000 })
  await settle(page, n)
}

test('from the PDF and back to its page', async ({ page, baseURL }, info) => {
  test.setTimeout(150_000)
  const who = unique(info, 'ways')
  await makeUser(baseURL!, who)
  const a = await api(baseURL!, who, password)
  await a.call('POST', '/files/folder', { path: '/Papers' })
  const id = await uploadFile(baseURL!, who, '/Papers/Lease.pdf', book)
  await signIn(page, who, password)
  await signedIn(page)
  const phone = isPhone(info)

  await page.goto('/files/all/Papers')
  await page.getByRole('link', { name: 'Lease.pdf', exact: true }).click()
  await expect(page).toHaveURL(new RegExp(`/pdf/${id}$`))
  await settle(page, 1)
  await page.evaluate(() => {
    const v = document.querySelector('.pdf-scroll')!, p = v.querySelector('.page[data-page-number="4"]')!
    v.scrollTop += p.getBoundingClientRect().top - v.getBoundingClientRect().top
  })
  await settle(page, 4)
  if (phone) await (page.getByRole('toolbar', { name: 'PDF tools' }).getByRole('button', { name: 'More', exact: true })).click()
  // Not signed yet: there is nothing to verify, and others can be asked.
  await expect(page.getByRole(phone ? 'button' : 'link', { name: 'Request signatures' })).toBeVisible()
  await expect(page.getByRole(phone ? 'button' : 'link', { name: 'Verify signatures' })).toHaveCount(0)
  await shot(page, info, 'ways-1-pdf')
  if (phone) await page.keyboard.press('Escape')

  // Back: the PDF at its page.
  await request(page, phone)
  await expect(heading(page, 'Lease.pdf')).toBeVisible()
  await back(page).click()
  await onPage(page, id, 4)

  // A draft kept, then deleted: the PDF at its page.
  await request(page, phone)
  await expect(heading(page, 'Lease.pdf')).toBeVisible()
  await page.getByLabel('Message').fill('Please sign')
  await expect(page).toHaveURL(/[?&]draft=\d+/)
  await page.getByRole('button', { name: 'Delete draft' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Delete', exact: true }).click()
  await onPage(page, id, 4)
  expect((await a.call('GET', '/signing/drafts')).drafts ?? []).toHaveLength(0)

  // Sent: the PDF at its page, and a way to the request.
  await request(page, phone)
  await expect(heading(page, 'Lease.pdf')).toBeVisible()
  await page.getByLabel('Name', { exact: true }).fill('Ann First')
  await page.getByLabel('Email').fill('ann@example.org')
  await page.getByLabel('Identity check for signer 1').selectOption('link')
  const layer = page.getByTestId('page-1')
  await expect(layer).toBeVisible({ timeout: 30_000 })
  await layer.scrollIntoViewIfNeeded()
  const b = (await layer.boundingBox())!
  await page.mouse.click(b.x + b.width * 0.3, b.y + Math.min(b.height * 0.5, 300))
  await expect(page.getByTestId('fields-of-1')).toHaveText('1 field')
  await shot(page, info, 'ways-2-request')
  await page.getByRole('button', { name: 'Send', exact: true }).click()
  await onPage(page, id, 4)
  await expect(page.locator('.toast').filter({ hasText: 'Sent for signing' })).toBeVisible()
  await shot(page, info, 'ways-3-sent')
  expect((await a.call('GET', '/signing/requests')).requests).toHaveLength(1)

  // The PDF's own way back is still the folder.
  await page.goBack()
  await expect(page).toHaveURL(/\/files\/all\/Papers$/)
  await expect(page.getByRole('link', { name: 'Lease.pdf', exact: true })).toBeVisible()
})

test('from its menu and details in Files; not for who may only view it', async ({ page, baseURL, browser }, info) => {
  test.setTimeout(150_000)
  const who = unique(info, 'waysf'), viewer = unique(info, 'waysv')
  await makeUser(baseURL!, who)
  const v = await makeUser(baseURL!, viewer)
  const a = await api(baseURL!, who, password)
  await a.call('POST', '/files/folder', { path: '/Papers' })
  const id = await uploadFile(baseURL!, who, '/Papers/Lease.pdf', book)
  await uploadFile(baseURL!, who, '/Papers/Notes.txt', Buffer.from('notes'))
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files/all/Papers')

  const item = page.getByRole('menuitem', { name: 'Request signatures' })
  await page.getByRole('button', { name: 'Actions for Notes.txt' }).click()
  await expect(page.getByRole('menuitem', { name: 'Details' })).toBeVisible()
  await expect(item).toHaveCount(0)
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: 'Actions for Lease.pdf' }).click()
  await expect(item).toBeVisible()
  await shot(page, info, 'ways-4-menu')
  await item.click()
  await expect(heading(page, 'Lease.pdf')).toBeVisible()
  await back(page).click()
  await expect(page).toHaveURL(/\/files\/all\/Papers$/)

  await openDetails(page, 'Lease.pdf')
  const d = page.getByRole('complementary', { name: 'Details' })
  await section(d, 'Signatures')
  await d.getByRole('link', { name: 'Request signatures' }).click()
  await expect(heading(page, 'Lease.pdf')).toBeVisible()
  await back(page).click()
  await expect(page).toHaveURL(/\/files\/all\/Papers$/)

  // Shared to view: offered nowhere, and refused at its address.
  const share = await a.call('POST', '/shares', { path: '/Papers', type: 'user', withId: v.id, permissions: 1 })
  await placeShare(baseURL!, viewer, share.id)
  const ctx = await browser.newContext(info.project.use)
  const other = await ctx.newPage()
  await signIn(other, viewer, password)
  await signedIn(other)
  await other.goto('/files/all/Papers')
  await other.getByRole('button', { name: 'Actions for Lease.pdf' }).click()
  await expect(other.getByRole('menuitem', { name: 'Details' })).toBeVisible()
  await expect(other.getByRole('menuitem', { name: 'Request signatures' })).toHaveCount(0)
  await other.keyboard.press('Escape')
  await open(other, id)
  if (isPhone(info)) await other.getByRole('toolbar', { name: 'PDF tools' }).getByRole('button', { name: 'More', exact: true }).click()
  await expect(other.getByRole(isPhone(info) ? 'button' : 'link', { name: 'Read', exact: true })).toBeVisible()
  await expect(other.getByRole(isPhone(info) ? 'button' : 'link', { name: 'Request signatures' })).toHaveCount(0)
  await other.goto(`/pdf/signing/new?file=${id}`)
  await expect(other.getByText('You may not share this PDF, so you cannot ask others to sign it.')).toBeVisible()
  await ctx.close()
})

test("from a space's library", async ({ page, baseURL, browser }, info) => {
  test.setTimeout(150_000)
  const owner = unique(info, 'wayso'), reader = unique(info, 'waysr')
  await makeUser(baseURL!, owner)
  const r = await makeUser(baseURL!, reader)
  const o = await api(baseURL!, owner, password)
  const team = await o.call('POST', '/teams', { name: unique(info, 'Law ') })
  const space = await o.call('GET', `/space-of-team/${team.team.id}`)
  const root = `/spaces/${space.id}`
  const perms = await o.call('GET', `${root}/permissions?kind=space&object=${space.id}`)
  await o.call('PUT', `${root}/permissions`, { object: { kind: 'space', id: space.id }, grants: [...perms.grants, { kind: 'user', id: r.id, level: 'read' }] })
  const lib = await o.call('POST', `${root}/libraries`, { title: 'Papers', showInFiles: false })
  await o.raw('PUT', `${root}/libraries/${lib.id}/content?path=${encodeURIComponent('/Lease.pdf')}`, book, 'application/pdf')
  const at = `/spaces/${space.slug}/libraries/${lib.id}`

  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto(at)
  await page.getByRole('row').filter({ hasText: 'Lease.pdf' }).getByRole('button', { name: 'Details' }).click()
  const details = page.getByRole('complementary', { name: 'File details' })
  await expect(details.getByRole('button', { name: 'Request signatures' })).toBeVisible()
  await shot(page, info, 'ways-5-library')
  await details.getByRole('button', { name: 'Request signatures' }).click()
  await expect(heading(page, 'Lease.pdf')).toBeVisible()
  await back(page).click()
  await expect(page).toHaveURL(new RegExp(`${at}$`))
  await expect(page.getByRole('grid', { name: 'Files' })).toBeVisible()

  const ctx = await browser.newContext(info.project.use)
  const other = await ctx.newPage()
  await signIn(other, reader, password)
  await signedIn(other)
  await other.goto(at)
  await other.getByRole('row').filter({ hasText: 'Lease.pdf' }).getByRole('button', { name: 'Details' }).click()
  const seen = other.getByRole('complementary', { name: 'File details' })
  await expect(seen.getByRole('link', { name: 'Download' })).toBeVisible()
  await expect(seen.getByRole('button', { name: 'Request signatures' })).toHaveCount(0)
  await ctx.close()
})
