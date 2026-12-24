// Deck: boards, stacks and cards; a card's details (labels, assignees,
// due date, the description's checklist, attachments from Files,
// comments with a mention, activity); moving cards by mouse, by finger
// (a long press, at phone width) and by keyboard; archive and delete
// with undo; sharing with a second person and changes reaching each
// other's open board live; search, Home's Cards and
// a new card at /deck/new-card; import, export and duplicate; dark mode; and a board
// of a thousand cards (time to usable, requests, bytes, tiles drawn).
// Every step at desktop and phone width. Screenshots deck-*.
import { fileURLToPath } from 'node:url'
import { expect, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, nav, openApp, openUserMenu, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

const fixture = fileURLToPath(new URL('../../internal/deck/testdata/deck-export-1.19.json', import.meta.url))

const stack = (page: Page, name: string) => page.getByRole('region', { name, exact: true })
const titles = (s: Locator) => s.locator('.deck-card-title').allInnerTexts()

async function newBoard(page: Page, title: string) {
  const n = await nav(page, 'Boards')
  await n.getByRole('button', { name: 'New board' }).click()
  const d = page.getByRole('dialog', { name: 'New board' })
  await d.getByLabel('Title').fill(title)
  await d.getByRole('radio', { name: '#31cc7c' }).click()
  await d.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: title })).toBeVisible()
}

async function addStacks(page: Page, names: string[]) {
  await page.getByRole('button', { name: 'Add stack' }).first().click()
  const input = page.getByLabel('Stack title')
  for (const n of names) {
    await input.fill(n)
    await input.press('Enter')
    await expect(stack(page, n)).toBeVisible()
  }
  await input.press('Escape')
}

async function addCards(page: Page, where: string, cards: string[]) {
  const s = stack(page, where)
  await s.getByRole('button', { name: 'Add card' }).click()
  const t = s.getByLabel('Card title')
  for (const c of cards) {
    await t.fill(c)
    await t.press('Enter')
    await expect(s.getByRole('article', { name: c })).toBeVisible()
  }
  await t.press('Escape')
}

// showStack brings a stack into view (on a phone one stack fills the
// width; the others are beside it).
async function showStack(page: Page, name: string) {
  await stack(page, name).evaluate((el) => el.scrollIntoView({ inline: 'start', block: 'nearest' }))
  await page.waitForTimeout(250)
}

// dragMouse drags a card with the mouse onto a place in a stack, slowly
// enough for the frames that aim the drop.
async function dragMouse(page: Page, from: Locator, to: { x: number; y: number }) {
  const b = (await from.boundingBox())!
  await page.mouse.move(b.x + b.width / 2, b.y + 12)
  await page.mouse.down()
  await page.mouse.move(b.x + b.width / 2 + 10, b.y + 20, { steps: 4 })
  await page.mouse.move(to.x, to.y, { steps: 12 })
  await page.waitForTimeout(150)
  await page.mouse.up()
}

// dragTouch drags with a finger: a long press, then a move, through
// Chromium's touch input (pointer events of type touch).
async function dragTouch(page: Page, from: Locator, to: { x: number; y: number }) {
  const b = (await from.boundingBox())!
  const cdp = await page.context().newCDPSession(page)
  const at = (x: number, y: number) => [{ x, y, id: 1, radiusX: 2, radiusY: 2, force: 1 }]
  const x0 = b.x + b.width / 2
  const y0 = b.y + 12
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: at(x0, y0) })
  await page.waitForTimeout(500)
  for (let i = 1; i <= 12; i++) {
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: at(x0 + ((to.x - x0) * i) / 12, y0 + ((to.y - y0) * i) / 12) })
    await page.waitForTimeout(16)
  }
  await page.waitForTimeout(150)
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
  await cdp.detach()
}

async function openCard(page: Page, title: string) {
  await page.getByRole('article', { name: title }).click()
  const side = page.getByRole('complementary', { name: 'Card details' })
  await expect(side).toBeVisible()
  return side
}

test('deck: a long board title stays beside its colour at 320px', async ({ page, baseURL }, info) => {
  const name = unique(info, 'dkh')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await openApp(page, 'Deck')
  await newBoard(page, 'Garden plan for next year with several long notes')
  await page.setViewportSize({ width: 320, height: 568 })
  const head = page.locator('.deck-board .deck-head')
  await expect(head.getByRole('heading', { level: 1 })).toBeVisible()
  await expect(head.getByRole('button', { name: 'Board actions' })).toBeInViewport()
  await expect.poll(() => head.evaluate((el) => {
    const title = el.querySelector('h1')!.getBoundingClientRect()
    const dot = el.querySelector('.deck-dot')!.getBoundingClientRect()
    const tools = el.querySelector('.deck-head-tools')!.getBoundingClientRect()
    const center = dot.y + dot.height / 2
    return title.left >= 16 && title.width > 0 && title.right <= 304
      && title.top <= center && title.bottom >= center && title.bottom <= tools.top
  })).toBe(true)
  await shot(page, info, 'deck-narrow-board')
})

test('deck: boards, stacks, cards, details, moves, archive and undo', async ({ page, baseURL, browserName }, info) => {
  test.setTimeout(150_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'dk')
  await makeUser(baseURL!, name, { displayName: 'Dora Deck' })
  const a = await api(baseURL!, name, password)
  // A file in Files, to attach without uploading anything.
  await a.call('PUT', '/files/content?path=/Seed%20list.txt', 'tomatoes, basil, beans')
  await a.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  await openApp(page, 'Deck')
  await expect(page.getByText('No boards yet')).toBeVisible()
  await shot(page, info, 'deck-01-empty')

  await newBoard(page, 'Garden plan')
  await expect(page.getByText('No stacks yet')).toBeVisible()
  await addStacks(page, ['To do', 'Doing', 'Done'])
  await addCards(page, 'To do', ['Order seeds', 'Fix the fence', 'Build raised bed'])
  await showStack(page, 'Doing')
  await addCards(page, 'Doing', ['Prune roses'])
  await showStack(page, 'To do')
  await shot(page, info, 'deck-02-board')

  // The card's details.
  const side = await openCard(page, 'Order seeds')
  await side.getByRole('button', { name: 'Add label' }).click()
  await side.getByRole('checkbox', { name: 'Action needed' }).check()
  await expect(side.getByRole('list', { name: 'Card labels' }).getByText('Action needed')).toBeVisible()
  await side.getByRole('button', { name: 'Add label' }).click()
  await side.getByLabel('Assign', { exact: true }).selectOption({ label: 'Dora Deck' })
  await expect(side.getByRole('group', { name: 'Assigned to' }).getByText('Dora Deck')).toBeVisible()
  // Tomorrow at 10:00 by the calendar, not "in 26 hours": from 22:00 on,
  // 26 hours ahead is the day after tomorrow.
  const due = new Date()
  due.setDate(due.getDate() + 1)
  const local = `${due.getFullYear()}-${String(due.getMonth() + 1).padStart(2, '0')}-${String(due.getDate()).padStart(2, '0')}T10:00`
  await side.getByLabel('Due date', { exact: true }).fill(local)
  await side.getByRole('button', { name: 'Add a description' }).click()
  await side.getByLabel('Description', { exact: true }).fill('Buy from **the shop**\n\n- [ ] tomatoes\n- [x] basil\n- [ ] beans')
  // On a phone the back gesture while writing asks before losing the
  // draft, and keeps the card open.
  if (isPhone(info)) {
    await page.goBack()
    const discard = page.getByRole('dialog', { name: 'Discard' })
    await discard.getByRole('button', { name: 'Cancel' }).click()
    await expect(side.getByLabel('Description', { exact: true })).toHaveValue(/tomatoes/)
  }
  await side.getByRole('button', { name: 'Save' }).click()
  await expect(side.locator('.deck-description strong')).toHaveText('the shop')
  await side.getByRole('checkbox', { name: 'tomatoes' }).check()
  const tile = page.getByRole('article', { name: 'Order seeds' })
  await expect(tile.locator('.deck-meta-icon').filter({ hasText: '2/3' })).toBeVisible()
  await expect(tile.locator('.deck-labels')).toContainText('Action needed')
  await expect(tile.locator('.deck-due')).toBeVisible()
  await shot(page, info, 'deck-03-card-details')

  // Rename from the sidebar's title.
  await side.getByRole('button', { name: 'Order seeds' }).click()
  await side.getByLabel('Card title').fill('Order seeds and bulbs')
  await side.getByLabel('Card title').press('Enter')
  await expect(page.getByRole('article', { name: 'Order seeds and bulbs' })).toBeVisible()

  // Attachments from Files.
  await side.getByRole('tab', { name: 'Attachments' }).click()
  await side.getByRole('button', { name: 'Attach from Files' }).click()
  const pick = page.getByRole('dialog', { name: 'Attach from Files' })
  await pick.getByRole('option', { name: /Seed list\.txt/ }).click()
  await pick.getByRole('button', { name: 'Attach 1' }).click()
  await expect(side.getByRole('link', { name: 'Seed list.txt' })).toBeVisible()
  await shot(page, info, 'deck-04-attachments')
  const text = await page.evaluate(async (href) => (await fetch(href)).text(), await side.getByRole('link', { name: 'Seed list.txt' }).getAttribute('href'))
  expect(text).toBe('tomatoes, basil, beans')

  // Comments.
  await side.getByRole('tab', { name: 'Comments' }).click()
  await side.getByLabel('New comment').fill('Ask at the market first')
  await side.getByRole('button', { name: 'Post' }).click()
  await expect(side.getByText('Ask at the market first')).toBeVisible()
  await shot(page, info, 'deck-05-comments')
  await side.getByRole('tab', { name: 'Activity' }).click()
  await expect(side.getByText('added the label Action needed')).toBeVisible()
  await expect(side.getByText(/attached Seed list\.txt/)).toBeVisible()
  await shot(page, info, 'deck-06-activity')
  await side.getByRole('button', { name: 'Close sidebar' }).click()
  await expect(side).toBeHidden()
  await expect(tile.or(page.getByRole('article', { name: 'Order seeds and bulbs' })).locator('.deck-meta-icon').filter({ hasText: '1' }).first()).toBeVisible()

  // Moves: within a stack and between stacks with the mouse (or a finger
  // at phone width), and by keyboard.
  const todo = stack(page, 'To do')
  if (!isPhone(info)) {
    const doing = (await stack(page, 'Doing').locator('.deck-cards').boundingBox())!
    await dragMouse(page, todo.getByRole('article', { name: 'Fix the fence' }), { x: doing.x + doing.width / 2, y: doing.y + 4 })
    await expect.poll(() => titles(stack(page, 'Doing'))).toEqual(['Fix the fence', 'Prune roses'])
    const last = (await todo.getByRole('article', { name: 'Build raised bed' }).boundingBox())!
    await dragMouse(page, todo.getByRole('article', { name: 'Order seeds and bulbs' }), { x: last.x + last.width / 2, y: last.y + last.height - 4 })
    await expect.poll(() => titles(todo)).toEqual(['Build raised bed', 'Order seeds and bulbs'])
  } else {
    // A long press, then down the stack: the card goes last. A finger's
    // move can be sent in Chromium only (dragTouch); in Safari's engine
    // the mouse makes the same move.
    const last = (await todo.getByRole('article', { name: 'Build raised bed' }).boundingBox())!
    const drag = browserName === 'chromium' ? dragTouch : dragMouse
    await drag(page, todo.getByRole('article', { name: 'Order seeds and bulbs' }), { x: last.x + last.width / 2, y: last.y + last.height - 4 })
    await expect.poll(() => titles(todo)).toEqual(['Fix the fence', 'Build raised bed', 'Order seeds and bulbs'])
    // With the mouse at phone width, onto the next stack (the board
    // scrolls sideways at the edge).
    const card = todo.getByRole('article', { name: 'Fix the fence' })
    const b = (await card.boundingBox())!
    await page.mouse.move(b.x + b.width / 2, b.y + 12)
    await page.mouse.down()
    await page.mouse.move(b.x + b.width / 2 + 10, b.y + 20, { steps: 3 })
    await page.mouse.move(385, b.y + 20, { steps: 8 })
    await expect.poll(async () => stack(page, 'Doing').evaluate((el) => el.getBoundingClientRect().left), { timeout: 5000 }).toBeLessThan(200)
    // Back off the edge over the stack that came into view.
    await page.mouse.move(200, b.y + 20, { steps: 2 })
    const doing = (await stack(page, 'Doing').locator('.deck-cards').boundingBox())!
    await page.mouse.move(Math.min(Math.max(doing.x + doing.width / 2, 60), 330), doing.y + 4, { steps: 4 })
    await page.waitForTimeout(150)
    await page.mouse.up()
    await expect.poll(() => titles(stack(page, 'Doing'))).toEqual(['Fix the fence', 'Prune roses'])
    await showStack(page, 'To do')
  }
  // Keyboard: Space picks up, ArrowUp, Space drops.
  await todo.getByRole('article', { name: 'Order seeds and bulbs' }).focus()
  await page.keyboard.press('Space')
  await expect(page.getByText('picked up', { exact: false })).toBeAttached()
  await page.keyboard.press('ArrowUp')
  await page.keyboard.press('Space')
  await expect.poll(() => titles(todo)).toEqual(['Order seeds and bulbs', 'Build raised bed'])
  // The order is the server's too.
  await page.reload()
  await expect.poll(() => titles(stack(page, 'To do'))).toEqual(['Order seeds and bulbs', 'Build raised bed'])
  await expect.poll(() => titles(stack(page, 'Doing'))).toEqual(['Fix the fence', 'Prune roses'])
  // A stack by keyboard: Done first.
  await showStack(page, 'Done')
  await stack(page, 'Done').getByRole('heading', { name: 'Done' }).focus()
  await page.keyboard.press('Space')
  for (let i = 0; i < 2; i++) await page.keyboard.press('ArrowLeft')
  await page.keyboard.press('Space')
  await expect.poll(() => page.locator('.deck-stack-head h2').allInnerTexts()).toEqual(['Done', 'To do', 'Doing'])
  await showStack(page, 'To do')
  await shot(page, info, 'deck-07-moved')

  // Archive, show archived, unarchive; delete and undo.
  const menuOf = async (title: string) => {
    const t = page.getByRole('article', { name: title })
    await t.hover()
    await t.getByRole('button', { name: `Actions for ${title}` }).click()
  }
  await menuOf('Build raised bed')
  await page.getByRole('menuitem', { name: 'Archive card' }).click()
  await expect(page.getByRole('article', { name: 'Build raised bed' })).toBeHidden()
  await page.getByRole('button', { name: 'Show archived cards' }).click()
  await expect(page.getByRole('article', { name: 'Build raised bed' })).toBeVisible()
  await shot(page, info, 'deck-08-archived')
  await menuOf('Build raised bed')
  await page.getByRole('menuitem', { name: 'Unarchive card' }).click()
  await page.getByRole('button', { name: 'Show active cards' }).click()
  await expect(page.getByRole('article', { name: 'Build raised bed' })).toBeVisible()
  await menuOf('Build raised bed')
  await page.getByRole('menuitem', { name: 'Delete card' }).click()
  await expect(page.getByRole('article', { name: 'Build raised bed' })).toBeHidden()
  await page.getByRole('status').locator('.toast', { hasText: 'deleted' }).getByRole('button', { name: 'Undo' }).click()
  await expect(page.getByRole('article', { name: 'Build raised bed' })).toBeVisible()

  // Labels in the board's details; the board's own history.
  await page.getByRole('button', { name: 'Board details' }).click()
  const bside = page.getByRole('complementary', { name: 'Board details' })
  await bside.getByRole('tab', { name: 'Labels' }).click()
  await bside.getByRole('button', { name: 'Add label' }).click()
  await bside.getByLabel('Label title').fill('Seeds')
  await bside.getByRole('button', { name: 'Save' }).click()
  await expect(bside.getByText('Seeds', { exact: true })).toBeVisible()
  await shot(page, info, 'deck-09-board-labels')
  await bside.getByRole('tab', { name: 'Activity' }).click()
  await expect(bside.getByText(/added the stack Doing/)).toBeVisible()
  await bside.getByRole('button', { name: 'Close sidebar' }).click()

  // Search from the header finds the card and opens it.
  if (isPhone(info)) await page.getByRole('button', { name: 'Search' }).click()
  await page.getByRole('combobox', { name: 'Search' }).fill('bulbs')
  const hit = page.getByRole('listbox', { name: 'Search results' }).getByRole('option', { name: /Order seeds and bulbs/ })
  await expect(hit).toBeVisible()
  await shot(page, info, 'deck-10-search')
  await hit.click()
  await expect(page.getByRole('complementary', { name: 'Card details' })).toBeVisible()
  await page.getByRole('complementary', { name: 'Card details' }).getByRole('button', { name: 'Close sidebar' }).click()

  // Upcoming cards, in Deck and on the dashboard.
  await (await nav(page, 'Boards')).getByRole('link', { name: 'Upcoming cards' }).click()
  await expect(page.getByRole('region', { name: 'Tomorrow' }).getByRole('article', { name: 'Order seeds and bulbs' })).toBeVisible()
  await shot(page, info, 'deck-11-upcoming')
  await page.goto('/')
  // Home's Deck section is "Cards" (home/files, the default layout).
  const widget = page.getByRole('region', { name: 'Cards', exact: true })
  await expect(widget.getByRole('link', { name: /Order seeds and bulbs/ })).toBeVisible()
  await shot(page, info, 'deck-12-widget')
  // In Calendar too, read only, in the board's colour; it opens the card.
  await page.goto(`/calendar/day/${local.slice(0, 10)}`)
  const entry = page.getByText('Order seeds and bulbs').first()
  await expect(entry).toBeVisible()
  await shot(page, info, 'deck-12b-calendar')
  await entry.click()
  await expect(page).toHaveURL(/\/deck\/board\/\d+\/card\/\d+/)
  await expect(page.getByRole('complementary', { name: 'Card details' })).toBeVisible()
  await page.goto('/')

  // Deck's own new-card address: a card in a board's stack.
  await page.goto('/deck/new-card')
  const nc = page.getByRole('dialog', { name: 'New card' })
  await expect(nc.getByLabel('Stack')).toHaveValue(/\d+/)
  await nc.getByLabel('Title').fill('Water the beds')
  await nc.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('complementary', { name: 'Card details' }).getByRole('button', { name: 'Water the beds' })).toBeVisible()
  await page.getByRole('complementary', { name: 'Card details' }).getByRole('button', { name: 'Close sidebar' }).click()
  // On a phone the card covers the board, and closes to where it was made.
  if (isPhone(info)) {
    await expect(page).toHaveURL(/\/deck$/)
    await page.getByRole('link', { name: /Garden plan/ }).filter({ visible: true }).first().click()
  }
  await showStack(page, 'To do')

  // Dark.
  await openUserMenu(page)
  await page.getByRole('button', { name: 'Dark' }).click()
  await page.keyboard.press('Escape')
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  await page.getByRole('article', { name: 'Order seeds and bulbs' }).click()
  await shot(page, info, 'deck-13-dark-card')
  await page.getByRole('button', { name: 'Close sidebar' }).click()
  await shot(page, info, 'deck-14-dark-board')
  await openUserMenu(page)
  await page.getByRole('button', { name: 'Light' }).click()
  await page.keyboard.press('Escape')
  expect(policy).toEqual([])
})

test('deck: sharing with another person, and live changes both ways', async ({ browser, page, baseURL }, info) => {
  test.setTimeout(180_000)
  const ann = unique(info, 'dka')
  const ben = unique(info, 'dkb')
  await makeUser(baseURL!, ann, { displayName: 'Ann Owner' })
  await makeUser(baseURL!, ben, { displayName: 'Ben Helper' })
  await signIn(page, ann, password)
  await signedIn(page)
  await openApp(page, 'Deck')
  await newBoard(page, 'Shared plan')
  await addStacks(page, ['Next', 'Later'])
  await showStack(page, 'Next')
  await addCards(page, 'Next', ['Paint the shed'])

  // Share with Ben, who may edit.
  await page.getByRole('button', { name: 'Board details' }).click()
  const bside = page.getByRole('complementary', { name: 'Board details' })
  await bside.getByLabel('Share with').fill(ben)
  await bside.getByRole('option').filter({ hasText: ben }).click()
  await bside.getByRole('group', { name: 'Permissions of Ben Helper' }).getByLabel('Can edit').check()
  await expect(bside.getByRole('group', { name: 'Permissions of Ben Helper' }).getByLabel('Can edit')).toBeChecked()
  await shot(page, info, 'deck-15-sharing')
  await bside.getByRole('button', { name: 'Close sidebar' }).click()

  const ctx = await browser.newContext({ viewport: page.viewportSize()!, isMobile: isPhone(info), hasTouch: isPhone(info) })
  const other = await ctx.newPage()
  await signIn(other, ben, password)
  await signedIn(other)
  // Ben was told.
  await other.getByRole('button', { name: /Notifications/ }).click()
  await expect(other.getByText(/shared the board .Shared plan. with you/)).toBeVisible()
  await other.keyboard.press('Escape')
  await openApp(other, 'Deck')
  await (await nav(other, 'Boards')).getByRole('link', { name: 'Shared plan' }).click()
  await expect(other.getByRole('heading', { level: 1, name: 'Shared plan' })).toBeVisible()
  await showStack(other, 'Next')

  // Ann adds a card: it appears for Ben at once.
  await addCards(page, 'Next', ['Order paint'])
  await expect(stack(other, 'Next').getByRole('article', { name: 'Order paint' })).toBeVisible({ timeout: 5000 })
  // Ben renames one and moves it to Later (by keyboard); Ann sees both.
  await openCard(other, 'Paint the shed')
  const bs = other.getByRole('complementary', { name: 'Card details' })
  await bs.getByRole('button', { name: 'Paint the shed' }).click()
  await bs.getByLabel('Card title').fill('Paint the shed green')
  await bs.getByLabel('Card title').press('Enter')
  await expect(stack(page, 'Next').getByRole('article', { name: 'Paint the shed green' })).toBeVisible({ timeout: 5000 })
  await bs.getByRole('button', { name: 'Close sidebar' }).click()
  await stack(other, 'Next').getByRole('article', { name: 'Paint the shed green' }).focus()
  await other.keyboard.press('Space')
  await other.keyboard.press('ArrowRight')
  await other.keyboard.press('Space')
  await showStack(page, 'Later')
  await expect(stack(page, 'Later').getByRole('article', { name: 'Paint the shed green' })).toBeVisible({ timeout: 5000 })
  await shot(page, info, 'deck-16-live-owner')
  await shot(other, info, 'deck-17-live-helper')

  // A comment mentioning Ann tells her.
  await showStack(other, 'Later')
  await openCard(other, 'Paint the shed green')
  await bs.getByRole('tab', { name: 'Comments' }).click()
  await bs.getByLabel('New comment').pressSequentially('Which colour, @Ann')
  await other.getByRole('listbox', { name: 'Mention' }).getByRole('option', { name: /Ann Owner/ }).click()
  await bs.getByRole('button', { name: 'Post' }).click()
  await expect(bs.locator('.mention')).toHaveText('@Ann Owner')
  await page.getByRole('button', { name: /Notifications/ }).click()
  await expect(page.getByText(/mentioned you on the card/)).toBeVisible()
  await page.keyboard.press('Escape')

  // Ann takes Ben off the board: his tab leaves it.
  await page.getByRole('button', { name: 'Board details' }).click()
  await bside.getByRole('button', { name: 'Stop sharing with Ben Helper' }).click()
  await expect(other.getByRole('heading', { level: 1, name: 'Shared plan' })).toBeHidden({ timeout: 5000 })
  await ctx.close()
})

test('deck: import a Deck export, export it, duplicate it', async ({ page, baseURL }, info) => {
  const name = unique(info, 'dki')
  await makeUser(baseURL!, name, { displayName: 'Ivy Import' })
  await signIn(page, name, password)
  await signedIn(page)
  await openApp(page, 'Deck')
  const n = await nav(page, 'Boards')
  await n.getByRole('button', { name: 'Import board' }).click()
  const d = page.getByRole('dialog', { name: 'Import board' })
  await d.getByLabel('Deck boards (JSON export)').setInputFiles(fixture)
  await d.getByRole('button', { name: 'Import' }).click()
  // Bea is not on this server: she is named ("admin" is, the test
  // server's admin, and keeps the board she owned).
  await expect(d.getByText('Not on this server, so left out: Bea Board')).toBeVisible()
  await d.getByRole('button', { name: 'Close', exact: true }).last().click()
  await (await nav(page, 'Boards')).getByRole('link', { name: 'Garden plan' }).click()
  await expect(stack(page, 'To do').getByRole('article', { name: 'Order seeds' })).toBeVisible()
  await expect(stack(page, 'To do').getByRole('article', { name: 'Order seeds' }).locator('.deck-meta-icon').filter({ hasText: '1/3' })).toBeVisible()
  await shot(page, info, 'deck-18-imported')
  const exp = await page.evaluate(async () => {
    const id = location.pathname.split('/')[3]
    const r = await fetch(`/api/v1/deck/boards/${id}/export`)
    return { type: r.headers.get('content-type'), body: await r.json() }
  })
  expect(exp.type).toContain('application/json')
  expect(Object.values(exp.body.boards as Record<string, { title: string }>)[0].title).toBe('Garden plan')
  // Duplicate from the board's menu.
  await page.getByRole('button', { name: 'Board actions' }).click()
  await page.getByRole('menuitem', { name: 'Duplicate board' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Garden plan (copy)' })).toBeVisible()
  // Delete the copy, then undo.
  await page.getByRole('button', { name: 'Board actions' }).click()
  await page.getByRole('menuitem', { name: 'Delete board' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'All boards' })).toBeVisible()
  await page.getByRole('status').locator('.toast', { hasText: 'deleted' }).getByRole('button', { name: 'Undo' }).click()
  await expect(page.getByRole('link', { name: 'Garden plan (copy)' }).first()).toBeVisible()
  await shot(page, info, 'deck-19-all-boards')
})

test('deck: a board of a thousand cards stays light and quick', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const name = unique(info, 'dkp')
  await makeUser(baseURL!, name)
  const a = await api(baseURL!, name, password)
  // One import makes the board: 1,000 cards over three stacks, 700 in one.
  const cards = (n: number, from: number) => Array.from({ length: n }, (_, i) => ({
    id: from + i, title: `Card ${from + i}: ${['call the plumber', 'order parts', 'check the invoice', 'write the summary'][i % 4]}`,
    description: i % 5 === 0 ? '- [ ] one\n- [x] two' : '', order: i, labels: [], assignedUsers: [], comments: [], duedate: i % 9 === 0 ? '2026-12-24T10:00:00+00:00' : null,
  }))
  const file = { version: '1.19.2', boards: { 1: { id: 1, title: 'Big board', color: '0082c9', owner: { uid: name, type: 0 }, labels: [], acl: [], stacks: {
    1: { id: 1, title: 'Backlog', order: 0, cards: cards(700, 1) },
    2: { id: 2, title: 'Doing', order: 1, cards: cards(200, 701) },
    3: { id: 3, title: 'Done', order: 2, cards: cards(100, 901) },
  } } } }
  const r = await a.call('POST', '/deck/import', file) as { boards: { id: number }[] }
  await a.dispose()
  const id = r.boards[0].id
  await signIn(page, name, password)
  await signedIn(page)

  let requests = 0
  let bytes = 0
  page.on('response', async (res) => {
    requests++
    const len = Number(res.headers()['content-length'] ?? 0)
    bytes += len || (await res.body().catch(() => Buffer.alloc(0))).length
  })
  await page.goto(`/deck/board/${id}`)
  await expect(stack(page, 'Backlog').getByRole('article').first()).toBeVisible()
  await page.waitForFunction(() => performance.getEntriesByName('hearth-usable').length > 0)
  const usable = await page.evaluate(() => Math.round(performance.getEntriesByName('hearth-usable')[0].startTime))
  const drawn = await page.locator('.deck-card').count()
  const apiBoard = await page.evaluate(() => performance.getEntriesByType('resource').filter((e) => (e as PerformanceResourceTiming).name.match(/\/api\/v1\/deck\/boards\/\d+$/)).map((e) => ({ ms: Math.round(e.duration), kb: Math.round((e as PerformanceResourceTiming).encodedBodySize / 1024) })))
  // Scrolling the 700-card stack to its end draws its last card.
  const list = stack(page, 'Backlog').locator('.deck-cards')
  const frames = await list.evaluate(async (el) => {
    let n = 0
    let on = true
    const count = () => { n++; if (on) requestAnimationFrame(count) }
    requestAnimationFrame(count)
    const t0 = performance.now()
    for (let i = 0; i < 40; i++) {
      el.scrollTop += el.scrollHeight / 40
      await new Promise((r) => setTimeout(r, 25))
    }
    on = false
    return Math.round((n * 1000) / (performance.now() - t0))
  })
  await expect(stack(page, 'Backlog').getByRole('article', { name: /^Card 700:/ })).toBeVisible()
  console.log(`deck 1000 cards (${info.project.name}): usable ${usable} ms, ${requests} requests, ${Math.round(bytes / 1024)} KB, board request ${JSON.stringify(apiBoard)}, tiles drawn ${drawn}, ${frames} frames/s scrolling`)
  expect(drawn).toBeLessThan(400)
  expect(usable).toBeLessThan(4000)
  expect(frames).toBeGreaterThan(10)
  await shot(page, info, 'deck-20-thousand')
})
