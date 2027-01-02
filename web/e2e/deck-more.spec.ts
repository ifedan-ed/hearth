// Deck, the rest of a card: a start date beside the due date (the tile's
// span, Calendar), a picture attachment as the card's cover, links
// between cards on two boards (shown both ways, opened with a click),
// filtering a board by label, person and due date with the search box,
// each person's notifications per board, and the cards due for you in
// Tasks. Every step at desktop, phone and iPhone (WebKit). Screenshots
// deck-more-*.
import { expect, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, nav, password, shot, signIn, signedIn, unique, uploadFile, watchPolicy } from './helpers'
import { makePng } from './png'

const stack = (page: Page, name: string) => page.getByRole('region', { name, exact: true })
const day = 864e5

// localInput writes a time as a datetime-local field takes it.
function localInput(d: Date): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`
}

async function showStack(page: Page, name: string) {
  await stack(page, name).evaluate((el) => el.scrollIntoView({ inline: 'start', block: 'nearest' }))
  await page.waitForTimeout(250)
}

async function closeCard(page: Page) {
  await page.getByRole('complementary', { name: 'Card details' }).getByRole('button', { name: 'Close sidebar' }).click()
  await expect(page.getByRole('complementary', { name: 'Card details' })).toBeHidden()
}

// garden makes two boards through the API: Garden (To do, Doing) and
// House (Inbox), with a card each and a picture in the person's Files.
async function garden(base: string, user: string) {
  await makeUser(base, user, { displayName: 'Dee Deck' })
  const o = await api(base, user, password)
  const board = await o.call('POST', '/deck/boards', { title: 'Garden', color: '#31CC7C' })
  const todo = await o.call('POST', `/deck/boards/${board.id}/stacks`, { title: 'To do' })
  const doing = await o.call('POST', `/deck/boards/${board.id}/stacks`, { title: 'Doing' })
  const house = await o.call('POST', '/deck/boards', { title: 'House', color: '#0082C9' })
  const inbox = await o.call('POST', `/deck/boards/${house.id}/stacks`, { title: 'Inbox' })
  const wood = await o.call('POST', `/deck/stacks/${inbox.id}/cards`, { title: 'Buy wood' })
  return { o, board: board.id as number, todo: todo.id as number, doing: doing.id as number, house: house.id as number, wood: wood.id as number }
}

test('deck: start dates, a cover and linked cards', async ({ page, baseURL }, info) => {
  test.setTimeout(90_000)
  const name = unique(info, 'dkm')
  const g = await garden(baseURL!, name)
  const due = new Date(Date.now() + 2 * day)
  due.setHours(17, 0, 0, 0)
  await g.o.call('POST', `/deck/stacks/${g.todo}/cards`, { title: 'Order seeds', dueAt: due.toISOString() })
  const bed = await g.o.call('POST', `/deck/stacks/${g.doing}/cards`, { title: 'Build the bed' })
  await uploadFile(baseURL!, name, '/bed.png', makePng(160, 90))
  await g.o.call('POST', `/deck/cards/${bed.id}/attachments`, { path: '/bed.png' })
  await g.o.dispose()

  const policy = await watchPolicy(page)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/deck/board/${g.board}`)
  await expect(page.getByRole('heading', { level: 1, name: 'Garden' })).toBeVisible()

  // The start date, beside the due date; the tile shows the span.
  const seeds = stack(page, 'To do').getByRole('article', { name: 'Order seeds' })
  await seeds.click()
  const side = page.getByRole('complementary', { name: 'Card details' })
  const start = new Date(due.getTime() - 3 * day)
  start.setHours(9, 0, 0, 0)
  await side.getByLabel('Start date', { exact: true }).fill(localInput(start))
  await expect(side.getByLabel('Start date', { exact: true })).toHaveValue(localInput(start))
  await shot(page, info, 'deck-more-1-dates')
  await closeCard(page)
  await expect(seeds.locator('.deck-due')).toContainText('–')
  // A start after the due date is refused before it is sent.
  await seeds.click()
  await side.getByLabel('Start date', { exact: true }).fill(localInput(new Date(due.getTime() + day)))
  await expect(page.locator('.toast', { hasText: 'The start is after the due date' })).toBeVisible()
  await side.getByLabel('Start date', { exact: true }).blur()
  await expect(side.getByLabel('Start date', { exact: true })).toHaveValue(localInput(start))
  await closeCard(page)

  // The first picture attached is the card's cover, drawn on its tile
  // from a thumbnail.
  await showStack(page, 'Doing')
  const bedTile = stack(page, 'Doing').getByRole('article', { name: 'Build the bed' })
  const cover = bedTile.locator('img.deck-cover')
  await expect(cover).toBeVisible()
  await expect.poll(() => cover.evaluate((i: HTMLImageElement) => i.complete && i.naturalWidth > 0), { timeout: 15_000 }).toBe(true)
  expect(await cover.getAttribute('src')).toMatch(/\/preview\?w=512$/)
  await shot(page, info, 'deck-more-2-cover')

  // Its attachments: take the cover away, and make it the cover again.
  await bedTile.click()
  await side.getByRole('tab', { name: 'Attachments' }).click()
  await side.getByRole('button', { name: 'Remove bed.png as cover' }).click()
  await expect(cover).toHaveCount(0)
  await side.getByRole('button', { name: 'Make bed.png the cover' }).click()
  await expect(cover).toHaveCount(1)

  // Link it to a card on the other board, found by its words.
  await side.getByRole('tab', { name: 'Details' }).click()
  await side.getByRole('button', { name: 'Link a card' }).click()
  await side.getByLabel('Find a card to link').fill('wood')
  await side.getByRole('list', { name: 'Cards found' }).getByRole('button', { name: /Buy wood/ }).click()
  const linked = side.getByRole('list', { name: 'Linked cards' })
  await expect(linked.getByRole('link', { name: /Buy wood/ })).toBeVisible()
  await expect(bedTile.locator('.deck-meta-icon[title="1 linked card"]')).toHaveCount(1)
  await shot(page, info, 'deck-more-3-linked')
  // Open it: the other board's card, which links back.
  await linked.getByRole('link', { name: /Buy wood/ }).click()
  await expect(page).toHaveURL(new RegExp(`/deck/board/${g.house}/card/${g.wood}$`))
  const back = page.getByRole('complementary', { name: 'Card details' }).getByRole('list', { name: 'Linked cards' })
  await expect(back.getByRole('link', { name: /Build the bed/ })).toBeVisible()
  await back.getByRole('link', { name: /Build the bed/ }).click()
  await expect(page).toHaveURL(new RegExp(`/deck/board/${g.board}/card/${bed.id}$`))
  // Unlink from this side.
  await page.getByRole('complementary', { name: 'Card details' }).getByRole('button', { name: 'Unlink Buy wood' }).click()
  await expect(page.getByRole('complementary', { name: 'Card details' }).getByRole('list', { name: 'Linked cards' })).toHaveCount(0)
  // On a phone the card covers the board, and its close is Back: to the card
  // it was opened from.
  if (isPhone(info)) {
    await page.getByRole('complementary', { name: 'Card details' }).getByRole('button', { name: 'Close sidebar' }).click()
    await expect(page).toHaveURL(new RegExp(`/deck/board/${g.house}/card/${g.wood}$`))
  } else await closeCard(page)

  // Calendar draws the card from its start to its due time.
  await page.goto(`/calendar/day/${localInput(start).slice(0, 10)}`)
  await expect(page.getByText('Order seeds').first()).toBeVisible()
  await shot(page, info, 'deck-more-4-calendar')
  expect(policy).toEqual([])
})

test('deck: filter a board by label, person and due date', async ({ page, baseURL }, info) => {
  test.setTimeout(90_000)
  const name = unique(info, 'dkf')
  const g = await garden(baseURL!, name)
  const view = await g.o.call('GET', `/deck/boards/${g.board}`)
  const later = view.labels.find((l: { title: string }) => l.title === 'Later').id
  const me = view.people[0].id
  const a = await g.o.call('POST', `/deck/stacks/${g.todo}/cards`, { title: 'Sow tomatoes', dueAt: new Date(Date.now() + day).toISOString() })
  await g.o.call('PUT', `/deck/cards/${a.id}/labels`, { labels: [later] })
  await g.o.call('PUT', `/deck/cards/${a.id}/assignees`, { assignees: [{ kind: 'user', id: me }] })
  await g.o.call('POST', `/deck/stacks/${g.todo}/cards`, { title: 'Water the beds', dueAt: new Date(Date.now() - day).toISOString() })
  await g.o.call('POST', `/deck/stacks/${g.doing}/cards`, { title: 'Mend the fence' })
  await g.o.dispose()

  const policy = await watchPolicy(page)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/deck/board/${g.board}`)
  await expect(stack(page, 'To do').getByRole('article', { name: 'Sow tomatoes' })).toBeVisible()
  const shown = async () => (await page.locator('.deck-card-title').allInnerTexts()).sort()

  const filter = async (choose: string[]) => {
    await page.getByRole('button', { name: /^Filter cards/ }).click()
    const d = page.getByRole('dialog', { name: 'Filter cards' })
    for (const c of choose) await d.getByRole('checkbox', { name: c, exact: true }).click()
    if (isPhone(info)) await shot(page, info, 'deck-more-5-filter-sheet')
    await d.getByRole('button', { name: 'Done' }).click()
    await expect(d).toBeHidden()
  }
  await filter(['Overdue'])
  await expect.poll(shown).toEqual(['Water the beds'])
  const chips = page.getByRole('group', { name: 'Filters on' })
  await expect(chips.getByText('Overdue')).toBeVisible()
  await shot(page, info, 'deck-more-6-filtered')
  await chips.getByRole('button', { name: 'Remove filter Overdue' }).click()
  await expect(chips).toHaveCount(0)
  await expect.poll(shown).toEqual(['Mend the fence', 'Sow tomatoes', 'Water the beds'])

  await filter(['Later'])
  await expect.poll(shown).toEqual(['Sow tomatoes'])
  await page.getByRole('button', { name: 'Clear filters' }).click()
  await filter(['Nobody'])
  await expect.poll(shown).toEqual(['Mend the fence', 'Water the beds'])
  // Two kinds narrow together: nobody's, due in the next 7 days or none.
  await filter(['No due date'])
  await expect.poll(shown).toEqual(['Mend the fence'])
  await page.getByRole('button', { name: 'Clear filters' }).click()
  await filter(['Me'])
  await expect.poll(shown).toEqual(['Sow tomatoes'])
  // The search box narrows with the filters on.
  await page.getByRole('button', { name: 'Clear filters' }).click()
  await page.getByLabel('Search cards').fill('fence')
  await expect.poll(shown).toEqual(['Mend the fence'])
  await page.getByLabel('Search cards').fill('')
  await expect.poll(shown).toEqual(['Mend the fence', 'Sow tomatoes', 'Water the beds'])
  expect(policy).toEqual([])
})

test('deck: notifications per board, and Deck cards in Tasks', async ({ page, baseURL }, info) => {
  test.setTimeout(90_000)
  const name = unique(info, 'dkn')
  const g = await garden(baseURL!, name)
  const due = new Date(Date.now() + day)
  due.setHours(15, 0, 0, 0)
  await g.o.call('POST', `/deck/stacks/${g.todo}/cards`, { title: 'Sow tomatoes', dueAt: due.toISOString() })
  await g.o.call('POST', `/deck/stacks/${g.todo}/cards`, { title: 'Water the beds', dueAt: due.toISOString() })
  await g.o.dispose()

  const policy = await watchPolicy(page)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/deck/board/${g.board}`)
  await page.getByRole('button', { name: 'Board details' }).click()
  const panel = page.getByRole('complementary', { name: 'Board details' })
  await expect(panel.getByLabel('Notify me about')).toHaveValue('mine')
  await panel.getByLabel('Notify me about').selectOption('none')
  await shot(page, info, 'deck-more-7-notify')
  await page.reload()
  await page.getByRole('button', { name: 'Board details' }).click()
  await expect(page.getByRole('complementary', { name: 'Board details' }).getByLabel('Notify me about')).toHaveValue('none')

  // Tasks lists the cards due for you; the circle marks one done on its
  // board, and the row opens the card in Deck.
  await page.goto('/tasks')
  await (await nav(page, 'Task lists')).getByRole('button', { name: 'Deck cards' }).click()
  const list = page.getByRole('list', { name: /^Cards: / })
  await expect(list.getByRole('button', { name: 'Open “Sow tomatoes” in Deck' })).toBeVisible()
  await shot(page, info, 'deck-more-8-tasks')
  await list.getByRole('checkbox', { name: 'Mark “Water the beds” as done' }).click()
  await expect(list.getByRole('button', { name: 'Open “Water the beds” in Deck' })).toHaveCount(0)
  await list.getByRole('button', { name: 'Open “Sow tomatoes” in Deck' }).click()
  await expect(page).toHaveURL(new RegExp(`/deck/board/${g.board}/card/\\d+$`))
  await expect(page.getByRole('complementary', { name: 'Card details' })).toBeVisible()
  const water = page.getByRole('article', { name: 'Water the beds' })
  await expect(water).toHaveClass(/done/)
  expect(policy).toEqual([])
})
