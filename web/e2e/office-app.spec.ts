// Office's screen inside the native apps (lib/inApp.ts) at phone width:
// the app's own top bar already shows the file's name and the way back,
// so the page draws neither its name line nor the "Best on a computer"
// note under it, and the engine's own header (its blue bar over the
// document) leaves the name out too: the name is seen once. In a phone's
// browser both stay as they were: back, the name and the note on
// Hearth's bar, the name in the engine's. The bar still comes back in the
// app when it has a step to offer (Edit on a document opened to read).
//
// No engine runs on GitHub's runners or the test machine, so the first tests set
// Office up with an engine nobody answers at (as office-repair.spec) and
// answer the engine's part of the open (/office/open, which asks the
// engine what it can do) with the session Hearth would give, checking
// what the page asks for (app: the engine's header without the name).
// Everything Hearth's page does with it is real; the editor's frame stays
// empty. The last tests run with the real engine
// (scripts/office-engines.sh, E2E_OFFICE_URL) and look at its header.
import { expect, test, type Frame, type Page } from '@playwright/test'
import { adminPassword, makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { loaded, session, setOffice } from './office-helpers'
import { APP_UA } from './app-mode'

const NAME = 'Quarterly plan.docx'
const DEAD = 'http://127.0.0.1:9'

// opened answers /office/open for the file as Hearth would, in the mode
// asked for, without the engine. It returns the open requests' bodies, so
// a test can check what the page asked for.
async function opened(page: Page, file: { id: number; path: string }) {
  const asked: { mode: string; app?: boolean }[] = []
  await page.route('**/api/v1/office/open', async (route) => {
    const body = route.request().postDataJSON() as { mode: string; app?: boolean }
    asked.push(body)
    const mode = body.mode
    await route.fulfill({ json: { action: DEAD + '/hosting/wopi/word/edit', fields: { access_token: 't', access_token_ttl: '0' },
      engineOrigin: DEAD, fileId: file.id, name: NAME, path: file.path, mode, canEdit: true, secure: false } })
  })
  return asked
}

// visibleNames counts the elements on Hearth's page showing the file's
// name (its own text, not a parent's) that are drawn.
const visibleNames = (page: Page) => page.evaluate((name) => [...document.querySelectorAll('body *')]
  .filter((el) => [...el.childNodes].some((n) => n.nodeType === Node.TEXT_NODE && n.textContent?.includes(name)))
  .filter((el) => (el as HTMLElement).offsetParent !== null || getComputedStyle(el).position === 'fixed').length, NAME)

async function setUp(baseURL: string, who: string) {
  const admin = await session(baseURL, 'admin', adminPassword())
  const view = await admin.json('GET', '/admin/office')
  if (!view.settings.enabled || !view.settings.hearthOffice.url) {
    await setOffice(admin, { ...view.settings, enabled: true,
      hearthOffice: { url: DEAD, internalUrl: DEAD }, wopiUrl: baseURL })
  }
  await admin.ctx.dispose()
  await makeUser(baseURL, who)
  const me = await session(baseURL, who)
  const file = await me.put('/' + NAME, Buffer.from('PK\u0005\u0006' + '\0'.repeat(18), 'binary'))
  await me.ctx.dispose()
  return { id: file.id, path: '/' + NAME }
}

test.describe('in the native app', () => {
  test.use({ userAgent: APP_UA })

  test('the file name shows once: the app bar has it, the page draws no second line', async ({ page, baseURL }, info) => {
    test.skip(!/phone|iphone/.test(info.project.name), 'the app shows Office in a web view on phones')
    const who = unique(info, 'ofa')
    const file = await setUp(baseURL!, who)
    const asked = await opened(page, file)
    await signIn(page, who, password)
    await signedIn(page)
    await page.goto('/office/' + file.id)
    await expect(page.locator('html')).toHaveAttribute('data-app', 'native')
    // The open asks for the app's look: the engine's header without the
    // name (internal/office, OpenRequest.App).
    await expect.poll(() => asked.length).toBeGreaterThan(0)
    expect(asked.every((b) => b.app === true), 'every open says it is in the app').toBe(true)
    await expect(page.locator('.office-stage')).toBeVisible()
    // The app's bar reads the page's title for its own name line.
    await expect(page).toHaveTitle(`${NAME} - Hearth`)
    expect(await visibleNames(page), 'the name is not drawn again under the app bar').toBe(0)
    await expect(page.getByText('Best on a computer')).toHaveCount(0)
    await expect(page.locator('.office-bar')).toHaveCount(0)
    // The editor starts at the top of the view, under the app's bar.
    expect((await page.locator('.office-stage').boundingBox())!.y).toBeLessThanOrEqual(1)
    await shot(page, info, 'office-app-01-edit')

    // Opened to read, the bar comes back for its Edit step, still with no
    // name in it.
    await page.goto(`/office/${file.id}?view=1`)
    await expect(page.getByRole('button', { name: 'Edit' })).toBeVisible()
    expect(await visibleNames(page)).toBe(0)
    await shot(page, info, 'office-app-02-view')

    // The page the app keeps, moved on: the document's name goes with it.
    await page.evaluate(() => (window as unknown as { hearthApp: { open: (to: string) => void } }).hearthApp.open('/files/recent'))
    await expect(page).toHaveTitle('Recent - Hearth')
  })
})

test("in a phone's browser the bar stays: the name and the note", async ({ page, baseURL }, info) => {
  test.skip(!/phone|iphone/.test(info.project.name), 'the note shows on phones only')
  const who = unique(info, 'ofb')
  const file = await setUp(baseURL!, who)
  const asked = await opened(page, file)
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/office/' + file.id)
  await expect(page.locator('.office-bar .office-name')).toHaveText(NAME)
  // A browser's open keeps the engine's name: nothing asks it away.
  expect(asked.length).toBeGreaterThan(0)
  expect(asked.some((b) => 'app' in b), 'a browser does not say it is the app').toBe(false)
  await expect(page.getByText('Best on a computer')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Back to files' })).toBeVisible()
  expect(await visibleNames(page)).toBe(1)
  await shot(page, info, 'office-app-03-browser')
})

// With the real engine: its phone editor's header (the blue bar inside
// the frame) in the app has no name but keeps its buttons; in a phone's
// browser it keeps the name. The document editor opens in its reader,
// whose header shows the name; its pencil starts editing.

// header is the engine's phone editor's frame, once its header is drawn.
async function header(page: Page): Promise<Frame> {
  await expect.poll(() => page.frames().some((f) => /\/mobile\/index\.html/.test(f.url())), { timeout: 60_000 }).toBe(true)
  const f = page.frames().find((x) => /\/mobile\/index\.html/.test(x.url()))!
  await expect(f.locator('.navbar #btn-coauth')).toBeVisible({ timeout: 60_000 })
  return f
}

// nameIn is the file's name in the engine's header (its .title; the
// search bar, hidden until opened, has a .title of its own).
const nameIn = (ed: Frame) => ed.locator('.navbar .title').filter({ hasText: NAME })

// openReal makes a document for a new person and opens it on a phone.
async function openReal(page: Page, baseURL: string, who: string): Promise<Frame> {
  await makeUser(baseURL, who)
  const api = await session(baseURL, who)
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Quarterly plan' })
  await api.ctx.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/office/' + doc.id)
  await loaded(page)
  return header(page)
}

test.describe('with the engine', () => {
  test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engine (scripts/office-engines.sh up)')
  test.setTimeout(180_000)

  test.describe('in the native app', () => {
    test.use({ userAgent: APP_UA })

    test("the engine's header has its buttons and no name", async ({ page, baseURL }, info) => {
      test.skip(!/phone|iphone/.test(info.project.name), 'the phone editor is for phones')
      const ed = await openReal(page, baseURL!, unique(info, 'ofr'))
      // The reader: the view switch, co-editors and the menu, no name.
      await expect(ed.locator('.navbar a:has(use[*|href*="standard-view"]), .navbar a:has(use[*|href*="mobile-view"])').first()).toBeVisible()
      await expect(ed.locator('.navbar #btn-settings')).toBeVisible()
      await expect(nameIn(ed)).toHaveCount(0)
      await expect(ed.locator('.navbar:visible').filter({ hasText: NAME })).toHaveCount(0)
      expect(await visibleNames(page), 'nor on Hearth\'s page').toBe(0)
      await shot(page, info, 'office-app-04-engine-reader')
      // Editing: the way back to the reader, co-editors and the menu.
      await ed.locator('.fab').tap()
      await expect(ed.locator('.navbar .back-reader-mode')).toBeVisible()
      await expect(ed.locator('.navbar #btn-coauth')).toBeVisible()
      await expect(ed.locator('.navbar #btn-settings')).toBeVisible()
      await expect(ed.locator('.navbar:visible').filter({ hasText: NAME })).toHaveCount(0)
      await shot(page, info, 'office-app-05-engine-editing')
    })
  })

  test("in a phone's browser the engine's header keeps the name", async ({ page, baseURL }, info) => {
    test.skip(!/phone|iphone/.test(info.project.name), 'the phone editor is for phones')
    const ed = await openReal(page, baseURL!, unique(info, 'ofs'))
    await expect(nameIn(ed)).toBeVisible()
    await shot(page, info, 'office-app-06-engine-browser')
  })
})
