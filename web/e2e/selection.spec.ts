// Selecting in every list (ui/selection; docs/design.md, "Selecting"):
// at 1440x900 with a mouse and the keyboard (the box on hover, click,
// Ctrl-click, Shift-click, Ctrl+A, Escape, the arrows, Space and Enter, a
// row's click still opening), and at 390x844 and on an iPhone (WebKit)
// by touch (press and hold, taps, the bar at the foot, Select all, Done,
// Back, the list's Select), for Files (list, grid, trash), Photos, Mail,
// Notes' pages, Spaces' libraries and lists and the References library; the roles, names and the
// announced count. The real iOS callout and haptics cannot be shown in
// Playwright's WebKit: docs/todo.md lists them for a real iPhone.
import { expect, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import { mkdirSync } from 'node:fs'
import { isPhone, password, shot, signIn, signedIn } from './helpers'
import { filesPerson, mailPerson, notesPerson, photosPerson, referencesPerson, spacesPerson } from './selection-setup'

// desk: a computer's window (the mouse and the keyboard), in any engine.
// By the window's width, not the project's name: desktop-webkit (Safari's
// engine, E2E_WEBKIT=1) is a computer too, and took the touch checks when
// only the project called 'desktop' counted.
const desk = (info: TestInfo) => !isPhone(info)
const mod = process.platform === 'darwin' ? 'Meta' : 'Control'

// snap is a screenshot for the project's screenshots and, when SEL_SHOTS
// names a folder (after), for the orchestrator's before-and-after pairs.
async function snap(page: Page, info: TestInfo, name: string) {
  await shot(page, info, `selection-${name}`)
  const mode = process.env.SEL_SHOTS
  if (!mode) return
  const dir = `/srv/hearth-wt/orchestrator/shots/selection/${mode}`
  mkdirSync(dir, { recursive: true })
  await page.screenshot({ path: `${dir}/${info.project.name}-${name}.png` })
}

async function login(page: Page, name: string) {
  await signIn(page, name, password)
  await signedIn(page)
}

const status = (page: Page) => page.locator('[role=status][aria-live=polite]').filter({ hasText: /selected|^$/ })
const bar = (page: Page) => page.getByRole('toolbar', { name: /^Select(ion|ed references)$/ })
const box = (row: Locator) => row.locator('.sel-box').first()
const opacity = (l: Locator) => l.evaluate((el) => Number(getComputedStyle(el).opacity))
const selectedRows = (rows: Locator) => rows.and(rows.page().locator('[aria-selected=true]'))

async function expectCount(page: Page, n: number) {
  if (n === 0) await expect(bar(page)).toBeHidden()
  else await expect(page.getByText(`${n} selected`, { exact: true }).first()).toBeAttached()
}

// The list is a grid or listbox that allows several, its boxes named.
async function accessible(list: Locator, rows: Locator, firstName: string) {
  await expect(list).toHaveAttribute('aria-multiselectable', 'true')
  expect(['grid', 'listbox']).toContain(await list.getAttribute('role'))
  await expect(rows.first()).toHaveAttribute('aria-selected', /true|false/)
  await expect(list.getByRole('checkbox', { name: `Select ${firstName}` }).first()).toBeAttached()
}

// desktopChecks: the mouse and the keyboard on a list of at least five rows.
async function desktopChecks(page: Page, rows: Locator, grid = false) {
  // In a grid the next tile is to the right; down is the next row.
  const next = grid ? 'ArrowRight' : 'ArrowDown'
  const n = await rows.count()
  expect(n).toBeGreaterThanOrEqual(5)
  // No box until a row is hovered; then on that row only.
  await page.mouse.move(5, 5)
  await expect.poll(() => opacity(box(rows.nth(1)))).toBe(0)
  await rows.nth(1).hover()
  await expect.poll(() => opacity(box(rows.nth(1)))).toBe(1)
  await expect.poll(() => opacity(box(rows.nth(3)))).toBe(0)
  // The box selects; then every row shows its box.
  await box(rows.nth(1)).locator('input').click()
  await expect(rows.nth(1)).toHaveAttribute('aria-selected', 'true')
  await expectCount(page, 1)
  await page.mouse.move(5, 5)
  await expect.poll(() => opacity(box(rows.nth(3)))).toBe(1)
  // Ctrl-click toggles; Shift-click extends from the anchor.
  await rows.nth(3).click({ modifiers: [mod] })
  await expectCount(page, 2)
  await rows.nth(4).click({ modifiers: ['Shift'] })
  await expect(selectedRows(rows)).toHaveCount(3)
  await expectCount(page, 3)
  // All, then Escape.
  await rows.nth(0).focus()
  await page.keyboard.press(`${mod}+a`)
  // All: every row the list holds (a shared test mailbox may hold more
  // than this test's rows).
  await expect.poll(async () => Number((await bar(page).locator('.selbar-count').textContent())?.split(' ')[0])).toBeGreaterThanOrEqual(n)
  await page.keyboard.press('Escape')
  await expectCount(page, 0)
  // The keyboard alone: the focus moves, Space toggles, Shift extends.
  await rows.nth(0).focus()
  await page.keyboard.press(next)
  await expect(rows.nth(1)).toBeFocused()
  await page.keyboard.press('Space')
  await expectCount(page, 1)
  await page.keyboard.press(`Shift+${next}`)
  await expect(rows.nth(2)).toBeFocused()
  await expectCount(page, 2)
  await page.keyboard.press('Escape')
  await expectCount(page, 0)
}

// hold presses a row for 700 ms by touch: real touch events in Chromium
// (so its own long press, and the menu it would open, happen), pointer
// events in WebKit (Playwright has no touch hold there).
// reach brings a row to the middle of the window when it is near an edge
// or under the selection bar, as a person scrolls before touching; a row
// already clear stays put (a virtual grid redraws its rows on a scroll).
async function reach(row: Locator) {
  await row.evaluate((el) => {
    const r = el.getBoundingClientRect()
    const bar = document.querySelector('.selbar.foot')?.getBoundingClientRect().top ?? window.innerHeight
    if (r.top < 120 || r.bottom > bar - 8) el.scrollIntoView({ block: 'center' })
  })
}

async function hold(page: Page, row: Locator) {
  await reach(row)
  const b = (await row.boundingBox())!
  const x = b.x + Math.min(b.width / 2, 200), y = b.y + b.height / 2
  if (page.context().browser()?.browserType().name() === 'chromium') {
    const cdp = await page.context().newCDPSession(page)
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x, y }] })
    await page.waitForTimeout(700)
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
    await cdp.detach()
  } else {
    await row.evaluate(async (el, at) => {
      const o = { bubbles: true, cancelable: true, pointerType: 'touch', isPrimary: true, clientX: at.x, clientY: at.y }
      const target = document.elementFromPoint(at.x, at.y) ?? el
      target.dispatchEvent(new PointerEvent('pointerdown', o))
      await new Promise((r) => setTimeout(r, 700))
      target.dispatchEvent(new MouseEvent('contextmenu', o))
      target.dispatchEvent(new PointerEvent('pointerup', o))
      target.dispatchEvent(new MouseEvent('click', o))
    }, { x, y })
  }
}

async function tap(page: Page, row: Locator) {
  await reach(row)
  const b = (await row.boundingBox())!
  await page.touchscreen.tap(b.x + Math.min(b.width / 2, 200), b.y + b.height / 2)
}

// touchChecks: press and hold, taps, the bar at the foot, Select all,
// Done, Back and the list's Select, on a phone.
async function touchChecks(page: Page, rows: Locator, info: TestInfo, name: string) {
  const n = await rows.count()
  const url = page.url()
  // No boxes before selecting.
  await expect.poll(() => opacity(box(rows.nth(0)))).toBe(0)
  await hold(page, rows.nth(0))
  await expect(rows.nth(0)).toHaveAttribute('aria-selected', 'true')
  await expectCount(page, 1)
  // No text was selected and the page did not move on.
  expect(await page.evaluate(() => getSelection()?.toString() ?? '')).toBe('')
  expect(page.url()).toBe(url)
  // The bar is at the foot, inside the window, and boxes show on every row.
  const b = (await bar(page).boundingBox())!
  const vh = page.viewportSize()!.height
  expect(b.y).toBeGreaterThan(vh / 2)
  expect(b.y + b.height).toBeLessThanOrEqual(vh)
  await expect.poll(() => opacity(box(rows.nth(2)))).toBe(1)
  // Scrolled to its end, no row that shows lies under the bar: the list
  // keeps room under its last row. Every scrolling box around the list,
  // and the page, goes to its end (a virtual list draws its last rows
  // then; rows it draws below the window do not count), and back after.
  const list = await rows.first().evaluateHandle((el) => el.closest('[data-sel-list]')!)
  const covered = () => list.evaluate((el) => {
    for (let p: HTMLElement | null = el as HTMLElement; p; p = p.parentElement) if (p.scrollHeight > p.clientHeight) p.scrollTop = p.scrollHeight
    window.scrollTo(0, document.documentElement.scrollHeight)
    const top = document.querySelector('.selbar.foot')!.getBoundingClientRect().top
    return [...el.querySelectorAll('[data-sel-index]')].map((r) => r.getBoundingClientRect())
      .filter((r) => r.height > 0 && r.top < window.innerHeight && r.bottom > top + 1).length
  })
  await expect.poll(covered, { message: `${name}: a row is under the selection bar at the list's end` }).toBe(0)
  await list.evaluate((el) => {
    for (let p: HTMLElement | null = el as HTMLElement; p; p = p.parentElement) p.scrollTop = 0
    window.scrollTo(0, 0)
  })
  await snap(page, info, `${name}-selecting`)
  // Taps add and remove.
  await tap(page, rows.nth(2))
  await expectCount(page, 2)
  await tap(page, rows.nth(2))
  await expectCount(page, 1)
  // Select all, then Done.
  await bar(page).getByRole('button', { name: 'Select all' }).click()
  await expect.poll(async () => Number((await bar(page).locator('.selbar-count').textContent())?.split(' ')[0])).toBeGreaterThanOrEqual(n)
  await bar(page).getByRole('button', { name: 'Done' }).click()
  await expectCount(page, 0)
  // Back leaves selection, not the page.
  await hold(page, rows.nth(1))
  await expectCount(page, 1)
  await page.goBack()
  await expectCount(page, 0)
  expect(page.url()).toBe(url)
  // The list's Select: selecting with nothing chosen, every box shown.
  // (On a phone it is in a menu: Files' head's, a table's bar's.)
  const select = page.getByRole('button', { name: 'Select', exact: true }).locator('visible=true').first()
  if (await select.count()) await select.click()
  else {
    const tableMenu = page.getByRole('button', { name: 'Table menu' }).locator('visible=true')
    await (await tableMenu.count() ? tableMenu.first() : page.getByRole('button', { name: 'Folder actions' })).click()
    await page.getByRole('menuitem', { name: 'Select', exact: true }).click()
  }
  await expect(bar(page)).toBeVisible()
  await expect.poll(() => opacity(box(rows.nth(1)))).toBe(1)
  await tap(page, rows.nth(1))
  await expectCount(page, 1)
  await bar(page).getByRole('button', { name: 'Done' }).click()
  await expectCount(page, 0)
}

test('Files: the list, the grid and the trash', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const name = await filesPerson(baseURL!, info)
  await login(page, name)
  await page.goto('/files/all/Work')
  const list = page.getByRole('grid', { name: 'Files' })
  const rows = list.locator('[data-sel-index]')
  await expect(rows.filter({ hasText: 'report-01.txt' })).toBeVisible()
  await accessible(list, rows, 'Archive')
  await snap(page, info, 'files-list')

  if (desk(info)) {
    await rows.nth(2).hover()
    await snap(page, info, 'files-list-hover')
    await desktopChecks(page, rows)
    // Selected, the bar in the head row's place, then a bulk delete.
    await box(rows.nth(2)).locator('input').click()
    await rows.nth(3).click({ modifiers: ['Shift'] })
    await expect(page.getByRole('status').filter({ hasText: '2 selected' })).toBeAttached()
    await snap(page, info, 'files-list-selected')
    await bar(page).getByRole('button', { name: 'Delete' }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
    await expect(page.getByText('2 items moved to the trash')).toBeVisible()
    // A plain click on a row still opens it (the folder first).
    await rows.nth(0).click({ position: { x: 300, y: 10 } })
    await expect(page).toHaveURL(/\/files\/all\/Work\/Archive$/)
    await page.goBack()

    // The grid: the round check on a tile's corner.
    await page.getByRole('button', { name: 'Grid', exact: true }).click()
    const tiles = page.getByRole('grid', { name: 'Files' }).locator('.fcard')
    await expect(tiles.first()).toBeVisible()
    await tiles.nth(1).hover()
    await snap(page, info, 'files-grid-hover')
    await desktopChecks(page, tiles, true)
    await box(tiles.nth(1)).locator('input').click()
    await snap(page, info, 'files-grid-selected')
    await page.keyboard.press('Escape')
    await page.getByRole('button', { name: 'List', exact: true }).click()
  } else {
    await touchChecks(page, rows, info, 'files-list')
    // A tap with nothing selected opens.
    await tap(page, rows.nth(0))
    await expect(page).toHaveURL(/\/files\/all\/Work\/Archive$/)
    await page.goBack()
    // A bulk delete from the bar at the foot (More holds it on a phone
    // when there are more than five actions).
    await hold(page, rows.nth(2))
    await tap(page, rows.nth(3))
    const del = bar(page).getByRole('button', { name: 'Delete' })
    if (!(await del.isVisible())) await bar(page).getByRole('button', { name: 'More actions' }).click()
    await page.getByRole('button', { name: 'Delete' }).or(page.getByRole('menuitem', { name: 'Delete' })).first().click()
    await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
    await expect(page.getByText('2 items moved to the trash')).toBeVisible()
  }

  // The trash: a click selects (nothing opens there); restore together.
  await page.goto('/files/trash')
  const trash = page.getByRole('grid', { name: 'Trash' }).locator('[data-sel-index]')
  await expect(trash).toHaveCount(2)
  if (desk(info)) {
    await trash.nth(0).click({ position: { x: 300, y: 10 } })
    await trash.nth(1).click({ modifiers: [mod] })
  } else {
    await hold(page, trash.nth(0))
    await tap(page, trash.nth(1))
  }
  await expectCount(page, 2)
  await snap(page, info, 'files-trash-selected')
  await bar(page).getByRole('button', { name: 'Restore' }).click()
  await expect(page.getByText('The trash is empty')).toBeVisible()
})

test('Photos: the timeline', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const { name, count } = await photosPerson(baseURL!, info)
  await login(page, name)
  await page.goto('/photos')
  await expect.poll(() => page.locator('.ph-tile').count(), { timeout: 60_000 }).toBeGreaterThan(4)
  const list = page.getByRole('grid', { name: 'Photos' })
  const tiles = list.locator('.ph-tile')
  await accessible(list, tiles, await tiles.first().getAttribute('aria-label') ?? '')
  // The bar above the timeline: the view menu and Select.
  await snap(page, info, 'photos')
  if (desk(info)) {
    await tiles.nth(1).hover()
    await snap(page, info, 'photos-hover')
    await desktopChecks(page, tiles, true)
    // A day's check selects the day; the bar takes the top bar's place.
    await page.locator('.ph-day-check').first().click()
    await expect(bar(page)).toBeVisible()
    await snap(page, info, 'photos-selected')
    await bar(page).getByRole('button', { name: 'Add to favourites' }).click()
    await expect(page.getByText('Added to favourites')).toBeVisible()
    await expectCount(page, 0)
    // A click on a tile still opens it; the arrows follow the rows.
    await tiles.nth(0).click()
    await expect(page).toHaveURL(/\?photo=0/)
    await page.getByRole('dialog', { name: 'Photo' }).getByRole('button', { name: 'Back' }).click()
  } else {
    await touchChecks(page, tiles, info, 'photos')
    await tap(page, tiles.nth(0))
    await expect(page).toHaveURL(/\?photo=0/)
  }
  expect(count).toBeGreaterThan(4)
})

test('Mail: the conversation list', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const { name, tag } = await mailPerson(baseURL!, info)
  await login(page, name)
  await page.goto('/mail')
  const list = page.getByRole('listbox', { name: 'Conversations' })
  const rows = list.getByRole('option').filter({ hasText: `Selection ${tag}` })
  await expect(rows).toHaveCount(8, { timeout: 30_000 })
  await accessible(list, rows, `Selection ${tag} 8`)
  if (desk(info)) {
    await rows.nth(1).hover()
    await snap(page, info, 'mail-hover')
    await desktopChecks(page, rows)
    await box(rows.nth(0)).locator('input').click()
    await rows.nth(1).click({ modifiers: [mod] })
    await snap(page, info, 'mail-selected')
    await bar(page).getByRole('button', { name: 'Mark as read' }).click()
    await expect(rows.nth(0)).not.toHaveClass(/unread/)
    const subject = (await rows.nth(2).locator('.mail-row-subject').innerText()).trim()
    await rows.nth(2).click()
    await expect(page.getByRole('heading', { name: subject })).toBeVisible()
  } else {
    await touchChecks(page, rows, info, 'mail')
    const subject = (await rows.nth(0).locator('.mail-row-subject').innerText()).trim()
    await tap(page, rows.nth(0))
    await expect(page.getByRole('heading', { name: subject })).toBeVisible()
  }
})

test('Notes: a section\'s pages', async ({ page, baseURL }, info) => {
  test.skip(info.project.name === 'iphone', 'Files, Photos and Mail on the iPhone')
  const { name, section } = await notesPerson(baseURL!, info)
  await login(page, name)
  await page.goto(`/notes/s/${section}`)
  const list = page.getByRole('grid', { name: 'Pages' })
  const rows = list.locator('[data-sel-index]')
  await expect(rows).toHaveCount(6)
  await accessible(list, rows, 'Page 6')
  if (desk(info)) {
    await rows.nth(1).hover()
    await snap(page, info, 'notes-hover')
    await desktopChecks(page, rows)
    await box(rows.nth(0)).locator('input').click()
    await rows.nth(1).click({ modifiers: ['Shift'] })
    await snap(page, info, 'notes-selected')
    await bar(page).getByRole('button', { name: 'Delete' }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
    await expect(rows).toHaveCount(4)
    await rows.nth(0).click()
    await expect(page).toHaveURL(/\/notes\/p\//)
  } else {
    await touchChecks(page, rows, info, 'notes')
    await tap(page, rows.nth(0))
    await expect(page).toHaveURL(/\/notes\/p\//)
  }
})

test('Spaces: a library and a list', async ({ page, baseURL }, info) => {
  test.skip(info.project.name === 'iphone', 'Files, Photos and Mail on the iPhone')
  const s = await spacesPerson(baseURL!, info)
  await login(page, s.name)
  await page.goto(s.library)
  const lib = page.getByRole('grid', { name: 'Files' })
  const docs = lib.locator('tbody [data-sel-index]')
  await expect(docs).toHaveCount(5)
  await accessible(lib, docs, 'minutes-1.txt')
  if (desk(info)) {
    await docs.nth(1).hover()
    await snap(page, info, 'spaces-library-hover')
    await desktopChecks(page, docs)
    await box(docs.nth(0)).locator('input').click()
    await snap(page, info, 'spaces-library-selected')
    await bar(page).getByRole('button', { name: 'Delete' }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
    await expect(docs).toHaveCount(4)
  } else {
    await touchChecks(page, docs, info, 'spaces-library')
  }

  await page.goto(s.list)
  const grid = desk(info) ? page.getByRole('grid', { name: 'Jobs', exact: true }) : page.getByRole('grid', { name: 'Jobs rows' })
  const items = grid.locator('[data-sel-index]')
  await expect(items).toHaveCount(5)
  await accessible(grid, items, 'Job 1')
  if (desk(info)) {
    await items.nth(1).hover()
    await snap(page, info, 'spaces-list-hover')
    await desktopChecks(page, items)
    await box(items.nth(0)).locator('input').click()
    await items.nth(1).click({ modifiers: [mod] })
    await snap(page, info, 'spaces-list-selected')
    await bar(page).getByRole('button', { name: 'Delete' }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
    await expect(items).toHaveCount(3)
    // Open is on the row under the mouse (Tables' grid).
    await items.nth(0).hover()
    await items.nth(0).getByRole('button', { name: /^Open / }).click()
    await expect(page).toHaveURL(/\?item=/)
  } else {
    await touchChecks(page, items, info, 'spaces-list')
  }
})

test('References: a library', async ({ page, baseURL }, info) => {
  test.skip(info.project.name === 'iphone', 'Files, Photos and Mail on the iPhone')
  const name = await referencesPerson(baseURL!, info)
  await login(page, name)
  await page.goto('/references')
  const list = page.getByRole('grid', { name: 'References' })
  const rows = list.locator('[data-sel-index]')
  await expect(rows).toHaveCount(6)
  await accessible(list, rows, (await rows.first().locator('.ref-row-title').textContent()) ?? '')
  if (desk(info)) {
    await rows.nth(1).hover()
    await snap(page, info, 'references-hover')
    await desktopChecks(page, rows)
    await box(rows.nth(0)).locator('input').click()
    await rows.nth(2).click({ modifiers: ['Shift'] })
    await snap(page, info, 'references-selected')
    await page.getByRole('toolbar', { name: 'Selected references' }).getByRole('button', { name: 'Move to trash' }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Move to trash' }).click()
    await expect(rows).toHaveCount(3)
    await rows.nth(0).click()
    await expect(page.getByRole('complementary', { name: 'Reference' })).toBeVisible()
  } else {
    await touchChecks(page, rows, info, 'references')
  }
})
