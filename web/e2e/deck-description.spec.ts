// A Deck card's description is never lost: a save that fails leaves the
// editor open with what was written, and a text someone else wrote
// meanwhile is shown before anything is written over it; a tick changes
// only its item.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { api, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

// setup makes a board with one card, described, and opens the card.
async function setup(page: Page, info: TestInfo, base: string, description: string) {
  const user = unique(info, 'dess')
  await makeUser(base, user)
  const a = await api(base, user, password)
  const board = await a.call('POST', '/deck/boards', { title: 'Garden', color: '31cc7c' })
  const stack = await a.call('POST', `/deck/boards/${board.id}/stacks`, { title: 'To do' })
  const card = await a.call('POST', `/deck/stacks/${stack.id}/cards`, { title: 'Order seeds', description })
  await signIn(page, user, password)
  await signedIn(page)
  await page.goto(`/deck/board/${board.id}/card/${card.id}`)
  const side = page.getByRole('complementary', { name: 'Card details' })
  await expect(side.locator('.deck-description')).toBeVisible()
  const text = async () => (await a.call('GET', `/deck/cards/${card.id}`)).description as string
  const write = (d: string) => a.call('PATCH', `/deck/cards/${card.id}`, { description: d })
  return { a, side, board: board.id as number, card: card.id as number, text, write, box: side.getByLabel('Description', { exact: true }) }
}

test('a description whose save fails stays in the editor', async ({ page, baseURL }, info) => {
  const w = await setup(page, info, baseURL!, 'Buy seeds')
  await w.side.getByRole('button', { name: 'Edit', exact: true }).click()
  await w.box.fill('Buy seeds and a long list of bulbs')
  await page.route('**/api/v1/deck/cards/*', (r) => (r.request().method() === 'PATCH' ? r.abort() : r.continue()))
  await w.side.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByText('That did not work')).toBeVisible()
  await expect(w.box).toHaveValue('Buy seeds and a long list of bulbs')
  await page.unroute('**/api/v1/deck/cards/*')
  await w.side.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(w.side.locator('.deck-description')).toHaveText('Buy seeds and a long list of bulbs')
  await expect(w.box).toHaveCount(0)
  expect(await w.text()).toBe('Buy seeds and a long list of bulbs')
  await w.a.dispose()
})

test('a description changed by someone else meanwhile is shown, never written over unseen', async ({ page, baseURL }, info) => {
  const w = await setup(page, info, baseURL!, 'Buy seeds')
  await w.side.getByRole('button', { name: 'Edit', exact: true }).click()
  await w.box.fill('My text')
  // Written while this page hears nothing, so its Save is what finds out.
  await page.route('**/api/v1/deck/cards/*', async (r) => {
    if (r.request().method() === 'PATCH') await w.write('Their text')
    await r.continue()
  }, { times: 1 })
  await w.side.getByRole('button', { name: 'Save', exact: true }).click()
  const theirs = w.side.getByRole('alert').filter({ hasText: 'Their text' })
  await expect(theirs).toBeVisible()
  await expect(w.box).toHaveValue('My text')
  await expect(w.side.getByRole('button', { name: 'Save', exact: true })).toBeDisabled()
  expect(await w.text()).toBe('Their text')
  await shot(page, info, 'deck-20-description-changed')
  await theirs.getByRole('button', { name: 'Keep mine' }).click()
  await w.side.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(w.side.locator('.deck-description')).toHaveText('My text')
  expect(await w.text()).toBe('My text')
  // And their text taken, as the event stream brings it.
  await w.side.getByRole('button', { name: 'Edit', exact: true }).click()
  await w.box.fill('My second text')
  await w.write('Their second text')
  await w.side.getByRole('button', { name: 'Use theirs' }).click()
  await expect(w.side.locator('.deck-description')).toHaveText('Their second text')
  await w.a.dispose()
})

test('a ticked item leaves what others wrote meanwhile', async ({ page, baseURL }, info) => {
  const w = await setup(page, info, baseURL!, '- [ ] tomatoes\n- [ ] beans')
  await page.route('**/api/v1/deck/cards/*', async (r) => {
    if (r.request().method() === 'PATCH') await w.write('From the shop\n\n- [ ] tomatoes\n- [x] beans')
    await r.continue()
  }, { times: 1 })
  await w.side.getByRole('checkbox', { name: 'tomatoes' }).check()
  await expect(w.side.locator('.deck-description')).toContainText('From the shop')
  await expect(w.side.getByRole('checkbox', { name: 'tomatoes' })).toBeChecked()
  expect(await w.text()).toBe('From the shop\n\n- [x] tomatoes\n- [x] beans')
  await w.a.dispose()
})

test('a board whose later read fails keeps what is being written', async ({ page, baseURL }, info) => {
  const w = await setup(page, info, baseURL!, 'Buy seeds')
  await w.side.getByRole('button', { name: 'Edit', exact: true }).click()
  await w.box.fill('A long text')
  await page.route(/\/api\/v1\/deck\//, (r) => r.abort())
  const read = page.waitForEvent('requestfailed', (r) => r.method() === 'GET' && /\/deck\/boards\/\d+$/.test(r.url()))
  await w.side.getByRole('button', { name: 'Mark as done' }).click()
  await read
  await expect(page.getByText('That did not work')).toBeVisible()
  await expect(w.box).toHaveValue('A long text')
  await w.a.dispose()
})

test('a new card keeps what was typed while the boards change', async ({ page, baseURL }, info) => {
  const w = await setup(page, info, baseURL!, 'Buy seeds')
  await page.goto('/deck/new-card')
  const d = page.getByRole('dialog', { name: 'New card' })
  await expect(d.getByLabel('Stack')).toHaveValue(/\d+/)
  await d.getByLabel('Title').fill('Water the beds')
  // A board renamed elsewhere: the list of boards comes anew.
  const list = page.waitForResponse((r) => r.request().method() === 'GET' && /\/deck\/boards$/.test(r.url()))
  await w.a.call('PATCH', `/deck/boards/${w.board}`, { title: 'Another' })
  await list
  await page.waitForTimeout(300)
  await expect(d.getByLabel('Title')).toHaveValue('Water the beds')
  await w.a.dispose()
})

test('a description and a comment being written stay when another tab is looked at', async ({ page, baseURL }, info) => {
  const w = await setup(page, info, baseURL!, 'Buy seeds')
  const tab = (name: string) => w.side.getByRole('tab', { name }).click()
  await w.side.getByRole('button', { name: 'Edit', exact: true }).click()
  await w.box.fill('A long text')
  await tab('Comments')
  await w.side.getByLabel('New comment').fill('Half a comm')
  await tab('Details')
  await expect(w.box).toHaveValue('A long text')
  await tab('Comments')
  await expect(w.side.getByLabel('New comment')).toHaveValue('Half a comm')
  await tab('Details')
  // The card closed and opened again too.
  await w.side.getByRole('button', { name: 'Close sidebar' }).click()
  await expect(w.side).toHaveCount(0)
  await page.getByText('Order seeds').first().click()
  await expect(w.box).toHaveValue('A long text')
  await w.side.getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(w.side.locator('.deck-description')).toHaveText('Buy seeds')
  await w.a.dispose()
})
