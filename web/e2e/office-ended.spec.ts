// Access that ends while a document is open, against the real engine
// (internal/office ended.go): whoever loses it is taken out of the editor
// at once and their page says so, what they typed before is kept, what
// they type after goes nowhere, and the others work on.
import { expect, test, type Browser, type Page } from '@playwright/test'
import { makeUser, password, placeShare, shot, signIn, signedIn, unique } from './helpers'
import { dismiss, docText, editor, loaded, session, type, until } from './office-helpers'

test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engine (scripts/office-engines.sh up)')
test.setTimeout(240_000)
test.beforeEach(({}, info) => test.skip(info.project.name !== 'desktop', 'the engine takes people out the same way at every width'))

const GONE = "This document isn't shared with you any more"

async function open(browser: Browser, who: string, id: number): Promise<Page> {
  const page = await (await browser.newContext({ viewport: { width: 1440, height: 900 } })).newPage()
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/office/' + id)
  await loaded(page)
  await editor(page)
  await dismiss(page)
  return page
}

// typeOn goes on typing where the person was, as someone who has not looked
// up yet does.
const typeOn = (page: Page, text: string) => page.keyboard.type(text, { delay: 30 })

test('a share deleted while both have the document open', async ({ browser, baseURL }, info) => {
  const a = unique(info, 'oea'), b = unique(info, 'oeb')
  await makeUser(baseURL!, a)
  const bu = await makeUser(baseURL!, b)
  const api = await session(baseURL!, a)
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Shared' })
  const sh = await api.json('POST', '/shares', { path: '/Shared.docx', type: 'user', withId: bu.id, permissions: 3 })
  await placeShare(baseURL!, b, sh.id)
  const ada = await open(browser, a, doc.id), ben = await open(browser, b, doc.id)
  await ada.waitForTimeout(3000)
  await type(ada, 'ADAFIRST')
  await ada.waitForTimeout(1500)
  // Deleted straight after Ben's last key.
  await type(ben, 'BENBEFORE')
  await api.json('DELETE', '/shares/' + sh.id)
  await typeOn(ben, ' BENAFTER and more words than a second takes to type')
  await expect(ben.getByRole('heading', { name: GONE })).toBeVisible({ timeout: 10_000 })
  await expect(ben.locator('.office-frame')).toHaveCount(0)
  await shot(ben, info, 'office-ended-gone')
  await typeOn(ben, 'BENLATER')
  await ada.waitForTimeout(4000)
  // Ben typed last: the engine saves with his token, and Ada's Save works.
  await ada.keyboard.press('Control+s')
  const text = async () => docText(await api.bytes('/Shared.docx'))
  expect(await until(async () => (await text()).includes('BENBEFORE')), "what Ben typed before is in the file").toBe(true)
  await type(ada, 'ADAGOESON')
  await ada.waitForTimeout(1500)
  await ada.keyboard.press('Control+s')
  expect(await until(async () => (await text()).includes('ADAGOESON')), 'Ada goes on and saves').toBe(true)
  await shot(ada, info, 'office-ended-others')
  const all = await text()
  console.log('[Office access ended] in the file:', all)
  expect(all).toContain('ADAFIRST')
  expect(all).not.toContain('BENLATER')
  expect(all).not.toContain('second takes to type')
  await ben.context().close()
  await ada.context().close()
  await api.ctx.dispose()
})

test('a share deleted while its person is alone in the document', async ({ browser, baseURL }, info) => {
  const a = unique(info, 'oec'), b = unique(info, 'oed')
  await makeUser(baseURL!, a)
  const bu = await makeUser(baseURL!, b)
  const api = await session(baseURL!, a)
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Alone' })
  const sh = await api.json('POST', '/shares', { path: '/Alone.docx', type: 'user', withId: bu.id, permissions: 3 })
  await placeShare(baseURL!, b, sh.id)
  const ben = await open(browser, b, doc.id)
  await type(ben, 'BENALONE')
  await api.json('DELETE', '/shares/' + sh.id)
  await expect(ben.getByRole('heading', { name: GONE })).toBeVisible({ timeout: 10_000 })
  expect(await until(async () => docText(await api.bytes('/Alone.docx')).includes('BENALONE')), 'saved though nobody else had it open').toBe(true)
  await ben.context().close()
  await api.ctx.dispose()
})

test('edit lowered to view while the document is open', async ({ browser, baseURL }, info) => {
  const a = unique(info, 'oee'), b = unique(info, 'oef')
  await makeUser(baseURL!, a)
  const bu = await makeUser(baseURL!, b)
  const api = await session(baseURL!, a)
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Lowered' })
  const sh = await api.json('POST', '/shares', { path: '/Lowered.docx', type: 'user', withId: bu.id, permissions: 3 })
  await placeShare(baseURL!, b, sh.id)
  const ben = await open(browser, b, doc.id)
  await type(ben, 'BENBEFORE')
  await api.json('PATCH', '/shares/' + sh.id, { permissions: 1 })
  await expect(ben.getByText('You can now only view this document')).toBeVisible({ timeout: 20_000 })
  await expect(ben.locator('.office-badge')).toHaveText('Read only')
  await loaded(ben)
  await editor(ben)
  await dismiss(ben)
  await shot(ben, info, 'office-ended-view')
  await type(ben, 'BENAFTER')
  expect(await until(async () => docText(await api.bytes('/Lowered.docx')).includes('BENBEFORE'))).toBe(true)
  await ben.waitForTimeout(8000)
  expect(docText(await api.bytes('/Lowered.docx'))).not.toContain('BENAFTER')
  await ben.context().close()
  await api.ctx.dispose()
})

test('a public link lowered, then deleted, while its visitor edits', async ({ page, baseURL }, info) => {
  const a = unique(info, 'oeg')
  await makeUser(baseURL!, a)
  const api = await session(baseURL!, a)
  await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Flyer' })
  const visit = async (token: string, first: boolean) => {
    await page.goto('/s/' + token)
    await page.getByRole('button', { name: 'Open to edit' }).click()
    if (first) {
      await page.getByLabel('Your name').fill('Visiting Vera')
      await page.getByRole('button', { name: 'Open', exact: true }).click()
    }
    await loaded(page)
    await editor(page)
    await dismiss(page)
  }
  const text = async () => docText(await api.bytes('/Flyer.docx'))
  const one = await api.json('POST', '/shares', { path: '/Flyer.docx', type: 'link', permissions: 3 })
  await visit(one.token, true)
  await type(page, 'VERAFIRST')
  await api.json('DELETE', '/shares/' + one.id)
  await expect(page.getByText("This document isn't shared any more")).toBeVisible({ timeout: 10_000 })
  await expect(page.locator('.office-frame')).toHaveCount(0)
  await shot(page, info, 'office-ended-link')
  await typeOn(page, 'VERAAFTER')
  expect(await until(async () => (await text()).includes('VERAFIRST')), 'kept').toBe(true)

  const two = await api.json('POST', '/shares', { path: '/Flyer.docx', type: 'link', permissions: 3 })
  await visit(two.token, false)
  await type(page, 'VERASECOND')
  await api.json('PATCH', '/shares/' + two.id, { permissions: 1 })
  await expect(page.getByText('You can now only view this document')).toBeVisible({ timeout: 20_000 })
  await expect(page.locator('.office-badge')).toHaveText('Read only')
  await loaded(page)
  await shot(page, info, 'office-ended-link-view')
  expect(await until(async () => (await text()).includes('VERASECOND')), 'kept').toBe(true)
  expect(await text()).not.toContain('VERAAFTER')
  await api.ctx.dispose()
})

// The engine's last save, when Ada closes, goes out with Ben's token: he
// typed last, and may save nothing new by then (internal/office lastSaves).
test('the owner sits by without typing and closes after the last save time', async ({ browser, baseURL }, info) => {
  const a = unique(info, 'oeh'), b = unique(info, 'oei')
  await makeUser(baseURL!, a)
  const bu = await makeUser(baseURL!, b)
  const api = await session(baseURL!, a)
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Idle' })
  const sh = await api.json('POST', '/shares', { path: '/Idle.docx', type: 'user', withId: bu.id, permissions: 3 })
  await placeShare(baseURL!, b, sh.id)
  const ada = await open(browser, a, doc.id), ben = await open(browser, b, doc.id)
  await type(ben, 'BENLAST')
  await api.json('DELETE', '/shares/' + sh.id)
  await expect(ben.getByRole('heading', { name: GONE })).toBeVisible({ timeout: 10_000 })
  const text = async () => docText(await api.bytes('/Idle.docx'))
  expect(await until(async () => (await text()).includes('BENLAST')), 'saved with nobody pressing Save').toBe(true)
  await ada.waitForTimeout(65_000)
  await ada.context().close()
  // The engine closes the document some seconds after the last editor.
  await ben.waitForTimeout(15_000)
  expect(await text()).toContain('BENLAST')
  // Another content, uploaded: a copy the engine had put aside would be
  // opened in its place, with Ben's word in it.
  await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Other' })
  await api.put('/Idle.docx', await api.bytes('/Other.docx'))
  const again = await open(browser, a, doc.id)
  await type(again, 'ADAAGAIN')
  await again.waitForTimeout(1500)
  await again.keyboard.press('Control+s')
  expect(await until(async () => (await text()).includes('ADAAGAIN')), 'it opens and saves again').toBe(true)
  expect(await text()).not.toContain('BENLAST')
  await again.context().close()
  await ben.context().close()
  await api.ctx.dispose()
})
