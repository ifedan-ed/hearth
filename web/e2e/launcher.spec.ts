// The launcher (shell/Launcher.tsx): what the header's nine dots and
// Ctrl+K open, the one place apps are switched from. It is there at once
// and asks for nothing when it opens; the keyboard finds apps and files
// and walks the grid; nothing that can be made is offered in it; the
// apps opened last lead it; it follows the person's order, hidden apps
// and the Spaces rule; on a phone it is a full-screen sheet that back
// closes. What it lists (every app once, the groups) is
// apps.spec.ts.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, password, signIn, signedIn, unique } from './helpers'

// The press-to-painted budget for opening (docs/performance.md).
const OPEN_MS = 50

async function person(page: Page, baseURL: string, info: TestInfo, base: string) {
  const name = unique(info, base)
  await makeUser(baseURL, name)
  const a = await api(baseURL, name, password)
  return { name, a }
}

// enter signs the person in and lands on a page that came with its data
// (#boot), as every later page does.
async function enter(page: Page, name: string, path = '/') {
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(path)
}

const button = (page: Page) => page.getByRole('button', { name: 'Apps', exact: true })
const launcher = (page: Page) => page.getByRole('dialog', { name: 'Apps' })
const find = (page: Page) => page.getByRole('combobox', { name: 'Find apps and files' })
const grid = (page: Page) => page.getByRole('navigation', { name: 'All apps' })
const tiles = async (page: Page) => (await grid(page).getByRole('link').allInnerTexts()).map((t) => t.replace(/\s*\d+$/, '').trim())
// Every app: the tiles under "All apps" (pressed when the grid has it).
async function allTiles(page: Page) {
  const more = grid(page).getByRole('button', { name: 'All apps' })
  if (await more.count() && (await more.getAttribute('aria-pressed')) !== 'true') await more.click()
  return tiles(page)
}
// Ctrl+K; Cmd+K where the browser is Safari's engine, as on a Mac.
const chord = (info: TestInfo) => (info.project.name.includes('webkit') ? 'Meta+k' : 'Control+k')

test('opens at once with nothing asked for; the keyboard finds apps and files and walks the grid', async ({ page, baseURL }, info) => {
  const { name, a } = await person(page, baseURL!, info, 'la')
  await enter(page, name)
  // A file of theirs, saved as the page would save it.
  const csrf = await page.evaluate(() => JSON.parse(document.getElementById('boot')!.textContent!).csrf as string)
  const put = await page.request.put(`/api/v1/files/content?path=${encodeURIComponent('/Orchard plan.md')}`, { data: '# Orchard', headers: { 'X-CSRF-Token': csrf } })
  expect(put.status()).toBeLessThan(300)
  // Nothing is asked for in the background: the recent files are asked
  // for when the pointer comes over the launcher's button, before it is
  // pressed.
  const background: string[] = []
  const watch = (q: { url: () => string }) => { if (q.url().includes('/files/recent?limit=')) background.push(q.url()) }
  page.on('request', watch)
  await page.goto('/files')
  await expect(page.getByText('Orchard plan.md').first()).toBeVisible()
  await page.waitForTimeout(6000) // past the idle callbacks' 5 s ceiling
  expect(background, 'recent files asked for in the background').toEqual([])
  page.off('request', watch)
  const recent = page.waitForResponse((res) => res.url().includes('/files/recent?limit='))
  await button(page).hover()
  await recent

  // Opening: on screen within the budget (the best of five presses, so a
  // busy test machine's one slow frame does not decide), and no request.
  const asked: string[] = []
  page.on('request', (q) => { if (q.url().includes('/api/')) asked.push(q.url()) })
  const best = await page.evaluate(async () => {
    const b = document.querySelector<HTMLButtonElement>('button[aria-label="Apps"]')!
    const times: number[] = []
    for (let i = 0; i < 5; i++) {
      const t0 = performance.now()
      b.click()
      // After the frame that draws it has been painted.
      await new Promise<void>((done) => requestAnimationFrame(() => setTimeout(done, 0)))
      if (!document.querySelector('.launcher')) throw new Error('the launcher did not open')
      times.push(performance.now() - t0)
      b.click()
      await new Promise<void>((done) => requestAnimationFrame(() => setTimeout(done, 0)))
    }
    return Math.min(...times)
  })
  info.annotations.push({ type: 'launcher open', description: `${best.toFixed(1)} ms (budget ${OPEN_MS})` })
  console.log(`launcher open [${info.project.name}]: ${best.toFixed(1)} ms`)
  expect(best).toBeLessThan(OPEN_MS)
  await button(page).click()
  await expect(launcher(page)).toBeVisible()
  // Its recent files are already there.
  await expect(page.getByRole('region', { name: 'Recent files' }).getByRole('link', { name: /Orchard/ })).toBeVisible()
  await page.waitForTimeout(300)
  expect(asked).toEqual([])

  if (isPhone(info)) {
    await page.getByRole('button', { name: 'Close' }).click()
    await expect(launcher(page)).toBeHidden()
    await expect(button(page)).toBeFocused()
    return
  }
  // With a keyboard the find field has the focus; Escape closes and the
  // focus goes back to the button.
  await expect(find(page)).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(launcher(page)).toBeHidden()
  await expect(button(page)).toBeFocused()

  // Ctrl+K from anywhere, also from inside a field; two letters and
  // Enter open an app.
  await page.keyboard.press(chord(info))
  await expect(find(page)).toBeFocused()
  await page.keyboard.type('cal')
  await expect(page.getByRole('option', { name: /^Calendar/ })).toHaveAttribute('aria-selected', 'true')
  await page.keyboard.press('Enter')
  await expect(page).toHaveURL(/\/calendar/)
  await expect(launcher(page)).toBeHidden()

  // A file by its name: found by the files search, opened with the
  // arrows and Enter.
  await page.keyboard.press(chord(info))
  await page.keyboard.type('orch')
  const file = page.getByRole('option', { name: /Orchard/ })
  await expect(file).toBeVisible()
  await expect(file).toHaveAttribute('aria-selected', 'true')
  await page.keyboard.type('zzz')
  await expect(page.getByText('Nothing by that name')).toBeVisible()
  for (let i = 0; i < 3; i++) await page.keyboard.press('Backspace')
  await expect(file).toHaveAttribute('aria-selected', 'true')
  await page.keyboard.press('ArrowDown')
  await page.keyboard.press('ArrowUp')
  // Hold the lazy file reader until the launcher has reopened. A late
  // reader must not steal focus or receive the next arrow key.
  let releaseReader!: () => void
  const readerReady = new Promise<void>((resolve) => { releaseReader = resolve })
  await page.route(/\/MarkdownFile(?:-[\w-]+\.js|\.tsx)(?:\?|$)/, async (route) => {
    await readerReady
    await route.continue()
  }, { times: 1 })
  await page.keyboard.press('Enter')
  await expect(page).toHaveURL(/\/files\/all\/Orchard%20plan\.md$/)

  // The grid by the arrows: down takes the first tile, right the next,
  // down a row of four; Enter opens it.
  await page.keyboard.press(chord(info))
  const names = await tiles(page)
  await expect(find(page)).toBeFocused()
  releaseReader()
  await expect(page.getByRole('dialog', { name: 'Orchard plan.md' })).toBeVisible()
  await expect(find(page)).toBeFocused()
  await page.keyboard.press('ArrowDown')
  await expect(page.locator('.launcher-tile.sel')).toHaveText(names[0])
  await page.keyboard.press('ArrowRight')
  await page.keyboard.press('ArrowDown')
  await expect(page.locator('.launcher-tile.sel')).toHaveText(new RegExp(`^${names[5]}`))
  await expect(find(page)).toHaveAttribute('aria-activedescendant', /^launcher-app-/)
  await page.keyboard.press('ArrowUp')
  await expect(page.locator('.launcher-tile.sel')).toHaveText(new RegExp(`^${names[1]}`))
  await page.keyboard.press('Enter')
  await expect(launcher(page)).toBeHidden()
  await expect(page).not.toHaveURL(/Orchard/)
  // Ctrl+K closes it too.
  await page.keyboard.press(chord(info))
  await expect(launcher(page)).toBeVisible()
  await page.keyboard.press(chord(info))
  await expect(launcher(page)).toBeHidden()
  await a.dispose()
})

test('nothing that can be made is offered: no New, and the find field lists apps and files only', async ({ page, baseURL }, info) => {
  // Maintainer, 2026-11-25: making things is Files' own New menu.
  const { name, a } = await person(page, baseURL!, info, 'ln')
  await a.dispose()
  await enter(page, name, '/files')
  await button(page).click()
  await expect(launcher(page)).toBeVisible()
  await expect(launcher(page).getByRole('button', { name: 'New', exact: true })).toHaveCount(0)
  await expect(launcher(page).getByRole('menu')).toHaveCount(0)
  // "Note" finds the Notes app and nothing to make.
  await find(page).fill('note')
  const options = page.getByRole('listbox', { name: 'Found' }).getByRole('option')
  await expect(options.first()).toContainText('Notes')
  for (const t of await options.allInnerTexts()) expect(t, 'an entry to make something').not.toMatch(/\bNew\b/)
  await page.screenshot({ path: `screenshots/${info.project.name}/launcher-find.png` })
})

// Links, as in the header's search (the owner, 2026-12-29): the browser's
// own menu, and a new tab, which leaves the launcher as it is.
test('what the find field finds are links: only a plain press opens them here', async ({ page, context, baseURL }, info) => {
  const { name, a } = await person(page, baseURL!, info, 'lk')
  await a.call('POST', '/files/folder', { path: '/Notes of old' })
  await a.dispose()
  await enter(page, name, '/files')
  await button(page).click()
  await find(page).fill('note')
  const app = page.getByRole('option', { name: /^Notes App/ }), file = page.getByRole('option', { name: /^Notes of old/ })
  await expect(app).toHaveAttribute('href', '/notes')
  await expect(file).toHaveAttribute('href', '/files/all/Notes%20of%20old')
  // Whether the page kept the browser's own menu from opening.
  for (const row of [app, file]) expect(await row.evaluate((el) => !el.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true })))).toBe(false)
  if (isPhone(info)) {
    // Tab stays in the sheet, past the rows, which the arrows walk.
    for (let i = 0; i < 8; i++) {
      await page.keyboard.press('Tab')
      expect(await launcher(page).evaluate((s) => s.contains(document.activeElement))).toBe(true)
    }
  } else {
    await app.click({ button: 'right' })
    await expect(launcher(page)).toBeVisible()
    await expect(page).toHaveURL(/\/files$/)
    for (const how of [{ modifiers: ['ControlOrMeta' as const] }, { button: 'middle' as const }]) {
      const opened = context.waitForEvent('page')
      await file.click(how)
      const tab = await opened
      await expect(tab).toHaveURL(/\/files\/all\/Notes%20of%20old$/)
      await tab.close()
    }
    await expect(page).toHaveURL(/\/files$/)
    await expect(find(page)).toBeFocused()
  }
  await file.click()
  await expect(page).toHaveURL(/\/files\/all\/Notes%20of%20old$/)
  await expect(launcher(page)).toBeHidden()
})

test('the apps opened last lead it; the order, hidden apps and the Spaces rule hold', async ({ page, baseURL }, info) => {
  const { name, a } = await person(page, baseURL!, info, 'lr')
  await enter(page, name)
  // open opens an app from the launcher, under "All apps" when it is not
  // among the first tiles (Notes, behind Talk and the Copilot).
  const open = async (app: string) => {
    await button(page).click()
    if (!(await tiles(page)).includes(app)) await allTiles(page)
    await grid(page).getByRole('link', { name: app, exact: true }).click()
    await expect(launcher(page)).toBeHidden()
  }
  // Nothing recent yet but the dashboard, which is open.
  await button(page).click()
  await expect(page.getByRole('navigation', { name: 'Recent apps' })).toHaveCount(0)
  // No team, no space: no Spaces, not even under "All apps".
  expect(await allTiles(page)).not.toContain('Spaces')
  await page.keyboard.press('Escape')
  await open('Files')
  await open('Calendar')
  await open('Notes')
  await button(page).click()
  const recent = page.getByRole('navigation', { name: 'Recent apps' })
  // Newest first, without the open one.
  expect(await recent.getByRole('link').allInnerTexts()).toEqual(['Calendar', 'Files', 'Dashboard'])
  await page.screenshot({ path: `screenshots/${info.project.name}/launcher-recent.png` })
  await recent.getByRole('link', { name: 'Files' }).click()
  await expect(page).toHaveURL(/\/files/)

  // Their own order, an app hidden, and a team (which brings Spaces): the
  // grid follows, and a hidden app is not offered as recent either.
  const mine = await a.call('GET', '/me/theming')
  await a.call('PUT', '/me/theming', { ...mine, apps: { custom: true, order: ['notes', 'files', 'home', 'mail'], hidden: ['calendar'] } })
  await a.call('POST', '/teams', { name: `Crew ${name}` })
  await page.reload()
  await button(page).click()
  // (Apps their list does not name follow their neighbours in the
  // registry, so the four named are looked at among the first tiles.)
  const named = ['Notes', 'Files', 'Dashboard', 'Mail']
  expect((await tiles(page))[0]).toBe('Notes')
  const first = (await tiles(page)).filter((t) => named.includes(t))
  expect(first).toEqual(named.slice(0, first.length))
  const now = await allTiles(page)
  expect(now).not.toContain('Calendar')
  expect(now).toContain('Spaces')
  expect(await recent.getByRole('link').allInnerTexts()).toEqual(['Notes', 'Dashboard'])
  // The find field does not offer the hidden app either (it still opens
  // by its address and from search).
  await find(page).fill('calen')
  await expect(page.getByRole('option', { name: /^Calendar/ })).toHaveCount(0)
  await a.dispose()
})

test('on a phone it is a full-screen sheet that back closes', async ({ page, baseURL }, info) => {
  test.skip(!isPhone(info), 'the phone sheet')
  const { name, a } = await person(page, baseURL!, info, 'lp')
  await a.dispose()
  await enter(page, name, '/files')
  await expect(page.getByText('Empty folder')).toBeVisible()
  await button(page).click()
  const sheet = launcher(page)
  await expect(sheet).toBeVisible()
  // The whole window, and the page behind does not scroll sideways.
  const box = (await sheet.boundingBox())!, vp = page.viewportSize()!
  expect(box.x).toBe(0)
  expect(box.y).toBe(0)
  expect(Math.round(box.width)).toBe(vp.width)
  expect(Math.round(box.height)).toBe(vp.height)
  // A modal sheet: the focus starts on its Close button (no keyboard
  // until the field is tapped), and Tab never leaves it for the page
  // hidden under it.
  await expect(sheet).toHaveAttribute('aria-modal', 'true')
  await expect(sheet.getByRole('button', { name: 'Close' })).toBeFocused()
  await expect(find(page)).not.toBeFocused()
  await page.keyboard.press('Shift+Tab')
  expect(await sheet.evaluate((s) => s.contains(document.activeElement))).toBe(true)
  for (let i = 0; i < 30; i++) {
    await page.keyboard.press('Tab')
    expect(await sheet.evaluate((s) => s.contains(document.activeElement))).toBe(true)
  }
  // No zoom when the field is tapped: 16 px.
  expect(await find(page).evaluate((el) => parseFloat(getComputedStyle(el).fontSize))).toBeGreaterThanOrEqual(16)
  // Everything that is pressed is 44 px or more.
  for (const el of await sheet.locator('a, button').all()) {
    const b = (await el.boundingBox())!
    expect(Math.min(b.width, b.height), await el.innerText()).toBeGreaterThanOrEqual(44)
  }
  await page.screenshot({ path: `screenshots/${info.project.name}/launcher-sheet.png` })

  // Back closes the sheet and stays on the page.
  await page.goBack()
  await expect(sheet).toBeHidden()
  await expect(page).toHaveURL(/\/files$/)
  // A field in use: the sheet ends above the keyboard (the window as the
  // keyboard leaves it), the field stays in view.
  await button(page).click()
  await find(page).tap()
  await expect(find(page)).toBeFocused()
  await find(page).fill('not')
  await expect(page.getByRole('option', { name: /^Notes/ })).toBeVisible()
  await page.screenshot({ path: `screenshots/${info.project.name}/launcher-sheet-find.png` })
  await page.getByRole('option', { name: /^Notes/ }).click()
  await expect(page).toHaveURL(/\/notes/)
  await expect(sheet).toBeHidden()
})

// The Copilot is an app of its own too (Maintainer, 2026-11-26): its tile
// opens the full screen with the chats' history; the header's button
// still opens the panel beside the app.
test('the Copilot: its app opens the full screen, the header button the panel', async ({ page, baseURL }, info) => {
  const { name } = await person(page, baseURL!, info, 'lc')
  await enter(page, name, '/files')
  const boot = await page.evaluate(() => JSON.parse(document.getElementById('boot')!.textContent!) as { copilot: boolean })
  test.skip(!boot.copilot, 'the Copilot is not set up on this server (E2E_COPILOT_STANDIN=1)')
  await button(page).click()
  // Among the first tiles, without "All apps" (Maintainer, 2026-11-29): right
  // after Files in Hearth's order.
  const first = await tiles(page)
  expect(first).toContain('Copilot')
  expect(first.indexOf('Copilot')).toBe(first.indexOf('Files') + 1)
  await launcher(page).screenshot({ path: `screenshots/${info.project.name}/launcher-copilot.png` })
  await grid(page).getByRole('link', { name: 'Copilot', exact: true }).click()
  await expect(page).toHaveURL(/\/copilot$/)
  await expect(page.getByRole('heading', { name: 'How can I help?' })).toBeVisible()
  // The history is the screen's navigation (behind its toggle on a phone).
  const toggle = page.getByRole('button', { name: 'Open navigation' })
  if (await toggle.isVisible()) await toggle.click()
  await expect(page.getByRole('navigation', { name: 'Chats', exact: true })).toBeVisible()
  await page.keyboard.press('Escape')
  // Found by name too.
  await page.goto('/files')
  await button(page).click()
  await find(page).fill('copil')
  await page.keyboard.press('Enter')
  await expect(page).toHaveURL(/\/copilot$/)
  // The header's button: the panel beside Files, not the app.
  await page.goto('/files')
  await page.getByRole('button', { name: 'Copilot', exact: true }).click()
  await expect(page.getByRole('complementary', { name: 'Copilot' })).toBeVisible()
  await expect(page).toHaveURL(/\/files$/)
})
