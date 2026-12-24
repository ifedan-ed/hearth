// A server without Hearth Office (an optional service; the test server
// has none): nothing offered that Office would have to do, and a Word
// document read as its words, with Download, and why, which an
// administrator can act on.
import { expect, test, type Page } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { adminPassword, api, makeUser, nav, openNew, password, shot, signedIn, signIn, unique } from './helpers'
import { pair } from './talkpair'

test.skip(!!process.env.E2E_OFFICE_RELAY, 'this server has Office')
// office-app.spec gives the whole server an Office for a while.
test.beforeEach(async ({ baseURL }) => {
  const a = await api(baseURL!, 'admin', adminPassword())
  const { setUp } = await a.call('GET', '/office/capabilities')
  await a.dispose()
  test.skip(setUp, 'another spec has Office on just now')
})

const docx = readFileSync(new URL('./fixtures/office/picture.docx', import.meta.url))

async function putLetter(a: Awaited<ReturnType<typeof api>>, folder: string) {
  await a.call('POST', '/files/folder', { path: folder }).catch(() => {})
  await a.raw('PUT', `/files/content?path=${encodeURIComponent(folder + '/Letter.docx')}`, docx, 'application/vnd.openxmlformats-officedocument.wordprocessingml.document')
  return (await a.call('GET', `/files/stat?path=${encodeURIComponent(folder + '/Letter.docx')}`)).id as number
}

// quiet: nothing on the page is a button for Office's work.
async function quiet(page: Page) {
  await expect(page.getByRole('menuitem', { name: /New (document|spreadsheet|presentation)|Repair a copy|Convert to PDF|Office/ })).toHaveCount(0)
}

test('without Office a Word document is read, downloaded, and never fails to open', async ({ page, baseURL }, info) => {
  const who = unique(info, 'noo')
  await makeUser(baseURL!, who)
  const a = await api(baseURL!, who, password)
  const id = await putLetter(a, '/Post')
  await signIn(page, who, password)
  await signedIn(page)

  await test.step('Files: New, the menu and the details', async () => {
    await page.goto('/files/all/Post')
    await openNew(page)
    await expect(page.getByRole('menuitem', { name: 'New folder' })).toBeVisible()
    await quiet(page)
    await page.keyboard.press('Escape')
    await page.getByRole('button', { name: 'Actions for Letter.docx' }).click()
    await expect(page.getByRole('menuitem', { name: 'Details' })).toBeVisible()
    await quiet(page)
    await page.getByRole('menuitem', { name: 'Details' }).click()
    const details = page.getByRole('complementary', { name: 'Details' })
    await expect(details).toBeVisible()
    await expect(details.getByRole('button', { name: /PDF|Convert/ })).toHaveCount(0)
    await details.getByRole('button', { name: 'Close details' }).click()
  })

  await test.step('the document opens as its words', async () => {
    await page.getByRole('link', { name: 'Letter.docx', exact: true }).click()
    const viewer = page.getByRole('dialog', { name: 'Letter.docx' })
    await expect(viewer.getByLabel('Text of Letter.docx')).toContainText('A picture to edit.')
    await expect(viewer.getByRole('status')).toHaveText('Office is not set up')
    await expect(viewer.getByRole('link', { name: 'Set up Office' })).toHaveCount(0)
    await shot(page, info, 'no-office-01-document')
    const saved = page.waitForEvent('download')
    await viewer.getByRole('button', { name: 'Download' }).click()
    expect((await saved).suggestedFilename()).toBe('Letter.docx')
  })

  await test.step("Office's own address", async () => {
    await page.goto(`/office/${id}`)
    const viewer = page.getByRole('dialog', { name: 'Letter.docx' })
    await expect(viewer.getByLabel('Text of Letter.docx')).toBeVisible()
    // Closed, one is in its folder.
    await viewer.getByRole('button', { name: 'Close' }).click()
    await expect(page).toHaveURL(/\/files\/all\/Post/)
  })

  await test.step('a document that cannot be read still offers Download', async () => {
    await a.raw('PUT', `/files/content?path=${encodeURIComponent('/Post/Broken.docx')}`, Buffer.from('not a zip'), 'application/octet-stream')
    await page.goto('/files/all/Post')
    await page.getByRole('link', { name: 'Broken.docx', exact: true }).click()
    const viewer = page.getByRole('dialog', { name: 'Broken.docx' })
    await expect(viewer.locator('.viewer-none').getByRole('button', { name: 'Download' })).toBeVisible()
    await expect(viewer.getByRole('status')).toHaveText('Office is not set up')
  })

  await test.step('PDF and Settings', async () => {
    await page.goto('/pdf?tool=convert')
    await expect(page.getByRole('heading', { name: 'Recent PDFs' })).toBeVisible()
    await expect(page.getByRole('dialog')).toHaveCount(0)
    await expect(page.getByRole('link', { name: 'Convert to PDF' })).toHaveCount(0)
    await page.goto('/settings')
    const settings = await nav(page, 'Settings')
    await expect(settings.getByRole('link', { name: 'Appearance', exact: true })).toBeVisible()
    await expect(settings.getByRole('link', { name: 'Office', exact: true })).toHaveCount(0)
  })
  await a.dispose()
})

test('without Office a chat offers no new documents', async ({ browser, baseURL }, info) => {
  const { ada } = await pair(browser, baseURL!, info, 'noo')
  await ada.page.getByRole('button', { name: 'Add', exact: true }).click()
  await expect(ada.page.getByRole('menuitem', { name: 'New text document' })).toBeVisible()
  await quiet(ada.page)
})

test('an administrator is shown the way to set Office up', async ({ page, baseURL }, info) => {
  const a = await api(baseURL!, 'admin', adminPassword())
  const folder = `/${unique(info, 'Post')}`
  await putLetter(a, folder)
  await a.dispose()
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/files/all' + folder)
  await page.getByRole('link', { name: 'Letter.docx', exact: true }).click()
  const viewer = page.getByRole('dialog', { name: 'Letter.docx' })
  await expect(viewer.getByRole('status')).toContainText('Office is not set up')
  await shot(page, info, 'no-office-02-administrator')
  await viewer.getByRole('link', { name: 'Set up Office' }).click()
  await expect(page).toHaveURL(/\/admin\/office$/)
})
