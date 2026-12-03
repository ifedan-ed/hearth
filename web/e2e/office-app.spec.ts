// Office's screen inside the native apps (lib/inApp.ts) at phone width:
// the app's own top bar already shows the file's name and the way back,
// so the page draws neither its name line nor the "Best on a computer"
// note under it, and the name is seen once. In a phone's browser the bar
// stays as it was: back, the name and the note. The bar still comes back
// in the app when it has a step to offer (Edit on a document opened to
// read).
//
// No engine runs on GitHub's runners or the test machine, so Office is set up
// with an engine nobody answers at (as office-repair.spec) and the
// engine's part of the open (/office/open, which asks the engine what it
// can do) is answered by the test with the session Hearth would give.
// Everything Hearth's page does with it is real; the editor's frame stays
// empty.
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { session, setOffice } from './office-helpers'
import { APP_UA } from './app-mode'

const NAME = 'Quarterly plan.docx'
const DEAD = 'http://127.0.0.1:9'

// opened answers /office/open for the file as Hearth would, in the mode
// asked for, without the engine.
async function opened(page: Page, file: { id: number; path: string }) {
  await page.route('**/api/v1/office/open', async (route) => {
    const mode = (route.request().postDataJSON() as { mode: string }).mode
    await route.fulfill({ json: { action: DEAD + '/hosting/wopi/word/edit', fields: { access_token: 't', access_token_ttl: '0' },
      engineOrigin: DEAD, fileId: file.id, name: NAME, path: file.path, mode, canEdit: true, secure: false } })
  })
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
    await opened(page, file)
    await signIn(page, who, password)
    await signedIn(page)
    await page.goto('/office/' + file.id)
    await expect(page.locator('html')).toHaveAttribute('data-app', 'native')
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
  })
})

test("in a phone's browser the bar stays: the name and the note", async ({ page, baseURL }, info) => {
  test.skip(!/phone|iphone/.test(info.project.name), 'the note shows on phones only')
  const who = unique(info, 'ofb')
  const file = await setUp(baseURL!, who)
  await opened(page, file)
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/office/' + file.id)
  await expect(page.locator('.office-bar .office-name')).toHaveText(NAME)
  await expect(page.getByText('Best on a computer')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Back to files' })).toBeVisible()
  expect(await visibleNames(page)).toBe(1)
  await shot(page, info, 'office-app-03-browser')
})
