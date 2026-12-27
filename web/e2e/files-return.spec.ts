// Coming back to a Files list lands where one left it: a long folder (in
// list and grid view; the list is windowed), Recent and Shared's Links
// tab. Back, the viewer's Close and an editor's back arrow (the reader's)
// put the page at the same scroll with the opened item focused; a list
// that changed meanwhile keeps the item at the same place on the screen;
// a fresh visit from the navigation starts at the top. The folder's top
// row and column row stay at the top while the list scrolls; while
// something is selected the selection bar is what stays (on a computer;
// at the foot on a phone), so its actions are at hand far down. Deleting
// a space's library from Files says what it is, with the way to the space.
// Move's folder picker makes a new folder to move into.
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test, type Locator, type Page } from '@playwright/test'
import { api, isPhone, makeUser, nav, password, shot, signIn, signedIn, unique, uploadFile, watchPolicy } from './helpers'

const fx = (name: string) => join(import.meta.dirname, 'fixtures', name)

let violations: string[] = []
test.beforeEach(({ page }) => { violations = watchPolicy(page) })
test.afterEach(() => expect(violations, 'policy violations').toEqual([]))

// The book sorts among the JSON files (beside "file 0040.json"), and is the
// oldest change, so the last row of Recent.
const BOOK = 'file 0040 book.epub'
const COUNT = 90

// rowOf is an item's row (list) or card (grid) in the folder on screen.
const rowOf = (page: Page, name: string) =>
  page.locator('.files-main [data-sel-index]').filter({ has: page.getByRole('link', { name, exact: true }) })

// bringIn scrolls the page down until el shows, then puts it in the
// middle of the screen (clear of the header and a phone's bars).
async function bringIn(page: Page, el: Locator) {
  // The folder updates its rendered rows in the scroll handler's next
  // animation frame. A tight loop can go from the first to the last
  // window without ever drawing the row in between, especially in WebKit.
  if (!(await el.isVisible())) {
    await page.waitForFunction(() => document.documentElement.scrollHeight > innerHeight)
    for (let i = 0; i < 80 && !(await el.isVisible()); i++) {
      await page.evaluate(() => new Promise<void>((ready) => {
        scrollBy(0, Math.min(400, innerHeight / 2))
        requestAnimationFrame(() => requestAnimationFrame(() => ready()))
      }))
    }
  }
  await expect(el).toBeVisible()
  const top = (await el.boundingBox())!.y
  await page.evaluate((t) => scrollBy(0, t - innerHeight / 2), top)
  await expect(el).toBeInViewport()
}

// placeOf is the page's scroll and el's top on the screen.
async function placeOf(page: Page, el: Locator) {
  return { y: await page.evaluate(() => scrollY), top: (await el.boundingBox())!.y }
}

// backAt checks the page came back to before: the same scroll, el where
// it was on the screen and focused (focus: what has the focus, when not el).
async function backAt(page: Page, el: Locator, before: { y: number; top: number }, focus: Locator = el) {
  await expect(el).toBeInViewport()
  await expect(focus).toBeFocused()
  await expect.poll(async () => Math.abs((await page.evaluate(() => scrollY)) - before.y)).toBeLessThanOrEqual(2)
  await expect.poll(async () => Math.abs((await el.boundingBox())!.y - before.top)).toBeLessThanOrEqual(2)
}

test('coming back to a list keeps its place; its top rows stay', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const name = unique(info, 'fr')
  await makeUser(baseURL!, name)
  const a = await api(baseURL!, name, password)
  await a.call('POST', '/files/folder', { path: '/Long' })
  await a.raw('PUT', `/files/content?path=${encodeURIComponent('/Long/' + BOOK)}`, readFileSync(fx('book.epub')), 'application/epub+zip')
  let next = 0
  await Promise.all(Array.from({ length: 16 }, async () => {
    while (next < COUNT) {
      const i = next++
      await a.raw('PUT', `/files/content?path=${encodeURIComponent(`/Long/file ${String(i).padStart(4, '0')}.json`)}`, Buffer.from(`{"n": ${i}}\n`), 'application/json')
    }
  }))
  await signIn(page, name, password)
  await signedIn(page)

  await test.step('a long folder: Back from the reader', async () => {
    await page.goto('/files/all/Long')
    const book = rowOf(page, BOOK)
    await bringIn(page, book)
    const before = await placeOf(page, book)
    expect(before.y).toBeGreaterThan(1000)
    await shot(page, info, 'return-01-left')
    await page.getByRole('link', { name: BOOK, exact: true }).click()
    await expect(page).toHaveURL(/\/reader\/\d+$/)
    await expect(page.locator('.reader-name')).toBeVisible()
    await page.goBack()
    await expect(page).toHaveURL(/\/files\/all\/Long$/)
    await backAt(page, book, before)
    await shot(page, info, 'return-02-back')
  })

  await test.step("the reader's back arrow", async () => {
    const book = rowOf(page, BOOK)
    const before = await placeOf(page, book)
    await page.getByRole('link', { name: BOOK, exact: true }).click()
    await expect(page).toHaveURL(/\/reader\/\d+$/)
    await page.getByRole('button', { name: 'Back', exact: true }).click()
    await expect(page).toHaveURL(/\/files\/all\/Long$/)
    await backAt(page, book, before)
  })

  await test.step("the viewer's Close", async () => {
    const text = rowOf(page, 'file 0038.json')
    await bringIn(page, text)
    const before = await placeOf(page, text)
    await page.getByRole('link', { name: 'file 0038.json', exact: true }).click()
    const viewer = page.getByRole('dialog', { name: 'file 0038.json' })
    await expect(viewer).toBeVisible()
    await viewer.getByRole('button', { name: 'Close' }).click()
    await expect(viewer).toBeHidden()
    await backAt(page, text, before)
  })

  await test.step('the folder changed meanwhile: the item stays where it was on the screen', async () => {
    const book = rowOf(page, BOOK)
    await bringIn(page, book)
    const before = await placeOf(page, book)
    await page.getByRole('link', { name: BOOK, exact: true }).click()
    await expect(page).toHaveURL(/\/reader\/\d+$/)
    // Two rows above it, made while away.
    for (const n of ['file 0000 a.json', 'file 0000 b.json']) await a.raw('PUT', `/files/content?path=${encodeURIComponent('/Long/' + n)}`, Buffer.from('{}\n'), 'application/json')
    await page.goBack()
    await expect(book).toBeInViewport()
    await expect(book).toBeFocused()
    await expect.poll(async () => Math.abs((await book.boundingBox())!.y - before.top)).toBeLessThanOrEqual(2)
    expect(await page.evaluate(() => scrollY)).toBeGreaterThan(before.y)
  })

  await test.step('a fresh visit from the navigation starts at the top', async () => {
    const files = await nav(page, 'Files')
    await files.getByRole('link', { name: 'All files' }).click()
    await expect(page).toHaveURL(/\/files$/)
    await page.getByRole('link', { name: 'Long', exact: true }).click()
    await expect(page).toHaveURL(/\/files\/all\/Long$/)
    await expect(rowOf(page, 'file 0000 a.json')).toBeVisible()
    expect(await page.evaluate(() => scrollY)).toBe(0)
  })

  await test.step('grid view: Back from the reader', async () => {
    await page.evaluate(() => localStorage.setItem('hearth-files-view', 'grid'))
    await page.goto('/files/all/Long')
    const book = rowOf(page, BOOK)
    await bringIn(page, book)
    const before = await placeOf(page, book)
    await shot(page, info, 'return-03-grid-left')
    await page.getByRole('link', { name: BOOK, exact: true }).click()
    await expect(page).toHaveURL(/\/reader\/\d+$/)
    await page.goBack()
    await backAt(page, book, before)
    await shot(page, info, 'return-04-grid-back')
    await page.evaluate(() => localStorage.setItem('hearth-files-view', 'list'))
  })

  await test.step('Recent: Back from a file opened there', async () => {
    // The first file made is on the second page, and Back comes to that page.
    await page.goto('/files/recent?page=2')
    const recent = page.getByRole('grid', { name: 'Recent' })
    const book = recent.getByRole('row').filter({ has: page.getByRole('link', { name: BOOK, exact: true }) })
    await bringIn(page, book)
    const before = await placeOf(page, book)
    expect(before.y).toBeGreaterThan(500)
    await book.getByRole('link', { name: BOOK, exact: true }).click()
    await expect(page).toHaveURL(/\/reader\/\d+$/)
    await page.goBack()
    await expect(page).toHaveURL(/\/files\/recent\?page=2$/)
    await backAt(page, book, before)
    await shot(page, info, 'return-05-recent-back')
  })

  await test.step("Shared's Links: Back from an item opened there", async () => {
    const files = (await a.call('GET', `/files/list?path=${encodeURIComponent('/Long')}`)).children as { path: string; name: string }[]
    const texts = files.filter((f) => f.name.endsWith('.json')).slice(0, 40)
    await Promise.all(texts.map((f) => a.call('POST', '/shares', { path: f.path, type: 'link', permissions: 1 })))
    await page.goto('/files/shared/links')
    const links = page.getByRole('list', { name: 'Links' })
    await expect(links.locator('li')).toHaveCount(texts.length)
    const last = links.locator('li').last()
    const label = (await last.locator('.shared-name').textContent())!
    const item = links.locator('li').filter({ has: page.getByRole('link', { name: label, exact: true }) })
    await bringIn(page, item)
    const before = await placeOf(page, item)
    expect(before.y).toBeGreaterThan(300)
    await item.getByRole('link', { name: label, exact: true }).click()
    await expect(page).toHaveURL(/\/files\/all\/Long/)
    await expect(page.getByRole('dialog', { name: label, exact: true }).locator('pre')).toBeVisible()
    await expect(page.locator('.files-main [data-sel-index]').first()).toBeVisible()
    await page.goBack()
    // Not to the folder it is in: it was chosen in Links.
    await expect(page.getByRole('dialog')).toHaveCount(0)
    await expect(page).toHaveURL(/\/files\/shared\/links$/)
    await backAt(page, item, before, item.getByRole('link', { name: label, exact: true }))
  })

  await test.step('the top row, the column row and the selection bar stay while the list scrolls', async () => {
    await page.goto('/files/all/Long')
    const first = rowOf(page, 'file 0001.json')
    await expect(first).toBeVisible()
    const head = page.locator('.files-main > .files-head')
    const bottomOf = async (l: Locator) => { const b = (await l.boundingBox())!; return b.y + b.height }
    // under: el starts where the top row ends (no gap the rows show
    // through, no overlap), and nothing is drawn over its middle.
    const under = async (el: Locator) => {
      await expect(el).toBeInViewport()
      await expect(head).toBeInViewport()
      expect(Math.abs((await el.boundingBox())!.y - (await bottomOf(head)))).toBeLessThanOrEqual(1)
      expect(await el.evaluate((e) => { const r = e.getBoundingClientRect(); return e.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)) })).toBe(true)
    }
    await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight))
    await expect(head).toBeInViewport()
    if (!isPhone(info)) await under(page.locator('.flist > .frow.head'))

    await page.evaluate(() => scrollTo(0, 0))
    if (isPhone(info)) {
      await page.getByRole('button', { name: 'Folder actions' }).click()
      await page.getByRole('menuitem', { name: 'Select' }).click()
    } else {
      await page.getByRole('button', { name: 'Select', exact: true }).click()
    }
    await first.locator('input.sel-input').click()
    await expect(page.getByRole('status').filter({ hasText: '1 selected' })).toBeAttached()
    const selbar = page.getByRole('toolbar', { name: 'Selection' })
    await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight))
    await expect.poll(() => page.evaluate(() => scrollY)).toBeGreaterThan(800)
    // On a computer the bar is what stays at the top while selecting: the
    // top row (New, the folder's name) scrolls away and the bar sits right
    // under the app's bar, nothing drawn over it. On a phone at the foot.
    await expect(selbar).toBeInViewport()
    if (!isPhone(info)) {
      await expect(head).not.toBeInViewport()
      const appBar = await page.evaluate(() => {
        const probe = document.createElement('div')
        probe.style.height = 'var(--bar)'
        document.body.append(probe)
        const h = probe.getBoundingClientRect().height
        probe.remove()
        return h
      })
      await expect.poll(async () => Math.abs((await selbar.boundingBox())!.y - appBar)).toBeLessThanOrEqual(1)
      expect(await selbar.evaluate((e) => { const r = e.getBoundingClientRect(); return e.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)) })).toBe(true)
    }
    await shot(page, info, 'return-06-bar-far-down')
    // On a phone More holds Delete (more than five actions).
    const del = selbar.getByRole('button', { name: 'Delete' })
    if (!(await del.isVisible())) await selbar.getByRole('button', { name: 'More actions' }).click()
    await selbar.getByRole('button', { name: 'Delete' }).or(page.getByRole('menuitem', { name: 'Delete' })).first().click()
    await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
    await expect.poll(async () => ((await a.call('GET', `/files/list?path=${encodeURIComponent('/Long')}`)).children as { name: string }[])
      .some((f) => f.name === 'file 0001.json')).toBe(false)
  })

  await test.step('Move to: a new folder made in the picker takes the file', async () => {
    await page.goto('/files/all/Long')
    await rowOf(page, 'file 0002.json').getByRole('button', { name: 'Actions for file 0002.json' }).click()
    await page.getByRole('menuitem', { name: 'Move' }).click()
    const picker = page.getByRole('dialog', { name: 'Move to' })
    const move = picker.getByRole('button', { name: 'Move here' })
    // The file is already here. Creating a folder changes the destination.
    await expect(move).toBeDisabled()
    await picker.getByRole('button', { name: 'New folder', exact: true }).click()
    const naming = picker.getByRole('textbox', { name: 'New folder name', exact: true })
    await expect(naming).toBeEditable()
    await naming.fill('Moved here')
    await shot(page, info, 'return-08-picker-new-folder')
    await picker.getByRole('button', { name: 'Create', exact: true }).click()
    await expect(naming).toBeHidden()
    // Inside the new folder, which is the one chosen.
    await expect(picker.getByRole('navigation', { name: 'Folder' })).toContainText('Moved here')
    await expect(picker.getByText('No folders')).toBeVisible()
    await expect(move).toBeEnabled()
    await move.click()
    await expect(picker).toBeHidden()
    await expect(rowOf(page, 'file 0002.json')).toHaveCount(0)
    await page.goto('/files/all/Long/Moved%20here')
    await expect(rowOf(page, 'file 0002.json')).toBeVisible()
  })

  await test.step("a space's library cannot be deleted from Files: the refusal says why, with the space", async () => {
    const team = unique(info, 'Ops')
    const made = await a.call('POST', '/teams', { name: team, description: '' }) as { team: { id: number } }
    const space = await a.call('GET', `/space-of-team/${made.team.id}`) as { slug: string; title: string }
    await page.goto('/files')
    const lib = rowOf(page, space.title)
    await expect(lib).toBeVisible()
    await lib.getByRole('button', { name: `Actions for ${space.title}` }).click()
    await page.getByRole('menuitem', { name: 'Delete' }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
    await expect(page.getByText(`This is the ${space.title} space's library. Delete or leave the space instead.`)).toBeVisible()
    await expect(lib).toBeVisible() // put back
    await shot(page, info, 'return-07-library-refused')
    await page.getByRole('button', { name: 'Open space' }).click()
    await expect(page).toHaveURL(new RegExp(`/spaces/${space.slug}$`))
  })
  await a.dispose()
})

test('Back just as a file is drawn: to the list it was opened from, and Forward to the file', async ({ page, baseURL }, info) => {
  const name = unique(info, 'fbk')
  await makeUser(baseURL!, name)
  await uploadFile(baseURL!, name, '/Route.md', Buffer.from('# Route'))
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/files/recent')
  // Its first drawing, before the page has done anything more with it.
  await page.evaluate(() => {
    const seen = new MutationObserver(() => {
      if (!document.querySelector('.md-viewer')) return
      seen.disconnect()
      addEventListener('popstate', () => { document.body.dataset.wentBack = '' }, { once: true })
      history.back()
    })
    seen.observe(document, { childList: true, subtree: true })
  })
  const list = page.getByRole('grid', { name: 'Recent' })
  await list.getByRole('link', { name: 'Route.md', exact: true }).click()
  await page.locator('[data-went-back]').waitFor()
  await expect(page).toHaveURL(/\/files\/recent$/)
  await expect(list).toBeVisible()
  await page.goForward()
  await expect(page).toHaveURL(/\/files\/all\/Route\.md$/)
  await expect(page.getByRole('dialog', { name: 'Route.md' })).toBeVisible()
})
