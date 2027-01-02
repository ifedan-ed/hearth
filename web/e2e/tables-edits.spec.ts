// Changes to a table's rows that must not be lost, or made to other rows:
// a value typed before another cell is clicked (in a table and in a
// space's list), ticked rows and chosen cells when others' changes move
// the rows, quick changes of one row, a record closed
// while typing, blocks that reach rows not fetched yet, and a
// filter without its value.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, signedIn, signIn, unique } from './helpers'

test.setTimeout(120_000)

// A cell by row and column: the row part carries the row, the cell its column.
const cell = (page: Page, r: number, c: number) => page.locator(`[data-r="${r}"] > .tg-c[data-c="${c}"]`)

// orders is someone with a table: a title, an Amount and a Remark.
async function orders(baseURL: string, info: TestInfo, rows: Record<string, unknown>[]) {
  const me = unique(info, 'tx')
  await makeUser(baseURL, me)
  const a = await api(baseURL, me, password)
  const t = await a.call('POST', '/tables', { title: 'Orders', template: 'custom' })
  await a.call('POST', `/tables/${t.id}/columns`, { title: 'Amount', kind: 'number' })
  await a.call('POST', `/tables/${t.id}/columns`, { title: 'Remark', kind: 'note' })
  for (let i = 0; i < rows.length; i += 1000) await a.call('POST', `/tables/${t.id}/rows`, { rows: rows.slice(i, i + 1000) })
  const held = async (q = '') => (await a.call('GET', `/tables/${t.id}/rows?limit=500${q}`)).rows as { id: number; version: number; data: Record<string, unknown> }[]
  return { me, a, id: t.id as number, held }
}

async function show(page: Page, me: string, path: string) {
  await signIn(page, me, password)
  await signedIn(page)
  await page.goto(path)
}

test('a value typed is saved when another cell is clicked', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'the grid is a computer\'s')
  const o = await orders(baseURL!, info, [{ title: 'Pens' }, { title: 'Ink' }])
  await show(page, o.me, `/tables/${o.id}`)
  await cell(page, 0, 1).click()
  await page.keyboard.type('12')
  await cell(page, 1, 1).click()
  await expect(cell(page, 0, 1)).toHaveText('12')
  // The cell clicked takes what is typed next.
  await page.keyboard.type('7')
  await cell(page, 0, 0).click()
  await expect(cell(page, 1, 1)).toHaveText('7')
  // A note's small form too.
  await cell(page, 0, 2).dblclick()
  await page.getByRole('dialog', { name: 'Remark' }).getByRole('textbox').fill('By Friday')
  await cell(page, 1, 0).click()
  await expect(cell(page, 0, 2)).toHaveText('By Friday')
  // And a new row's first value.
  await page.getByRole('gridcell', { name: 'New row' }).click()
  await page.keyboard.type('Paper')
  await cell(page, 0, 0).click()
  await expect(cell(page, 2, 0)).toHaveText('Paper')
  await expect.poll(async () => (await o.held()).map((r) => [r.data.title, r.data.amount ?? null, r.data.remark ?? null]))
    .toEqual([['Pens', 12, 'By Friday'], ['Ink', 7, null], ['Paper', null, null]])
  await o.a.dispose()
})

test('the keyboard reaches the headers\' menus and leaves the grid', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'the grid is a computer\'s')
  const o = await orders(baseURL!, info, [{ title: 'Pens', amount: 3 }])
  await show(page, o.me, `/tables/${o.id}`)
  await cell(page, 0, 0).click()
  const grid = page.getByRole('grid')
  await expect(grid).toBeFocused()
  // Enter on a header's button opens its menu, not the chosen cell.
  await page.getByRole('columnheader', { name: 'Amount' }).getByRole('button').focus()
  await page.keyboard.press('Enter')
  await expect(page.getByRole('menu')).toBeVisible()
  await expect(grid.getByRole('textbox')).toHaveCount(0)
  await page.keyboard.press('Escape')
  // Tab goes along the row, and out of the grid at its end.
  await cell(page, 0, 0).click()
  await page.keyboard.press('Tab')
  await page.keyboard.press('Tab')
  await expect(grid).toBeFocused()
  await page.keyboard.press('Shift+Tab')
  await page.keyboard.press('Shift+Tab')
  await expect(cell(page, 0, 0)).toHaveClass(/active/)
  await page.keyboard.press('Shift+Tab')
  await expect(grid).not.toBeFocused()
  // The new row opened and left with nothing typed adds no row.
  await page.getByRole('gridcell', { name: 'New row' }).click()
  await page.keyboard.press('Enter')
  await page.keyboard.press('Enter')
  await cell(page, 0, 0).click()
  await page.waitForTimeout(500)
  expect(await o.held()).toHaveLength(1)
  await o.a.dispose()
})

test('in a space\'s list too', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'the grid is a computer\'s')
  const me = unique(info, 'txs')
  await makeUser(baseURL!, me)
  const a = await api(baseURL!, me, password)
  const team = (await a.call('POST', '/teams', { name: unique(info, 'Stores') })).team
  const space = await a.call('GET', `/space-of-team/${team.id}`)
  const list = await a.call('POST', `/spaces/${space.id}/lists`, { title: 'Parts', template: 'custom' })
  for (const title of ['Bolt', 'Nut']) await a.call('POST', `/spaces/${space.id}/lists/${list.id}/items`, { data: { title } })
  await show(page, me, `/spaces/${space.slug}/lists/${list.id}`)
  await cell(page, 0, 0).click()
  await page.keyboard.type('Screw')
  await cell(page, 1, 0).click()
  await expect(cell(page, 0, 0)).toHaveText('Screw')
  await expect.poll(async () => ((await a.call('GET', `/tables/${list.id}/rows`)).rows as { data: { title: string } }[]).map((r) => r.data.title)).toContain('Screw')
  await a.dispose()
})

test('ticked rows stay ticked when others\' changes move them, and only they are deleted', async ({ page, baseURL }, info) => {
  const o = await orders(baseURL!, info, ['B', 'C', 'D', 'E', 'F'].map((title) => ({ title })))
  const view = (await o.a.call('GET', `/tables/${o.id}/rows`)).views[0]
  await o.a.call('PUT', `/tables/${o.id}/views/${view.id}`, { title: view.title, kind: view.kind, personal: false, columns: view.columns, where: view.where,
    sort: [{ column: 'title' }], groupBy: '', settings: view.settings, isDefault: true })
  await show(page, o.me, `/tables/${o.id}`)
  const phone = isPhone(info)
  const grid = page.getByRole('grid', { name: phone ? 'Orders rows' : 'Orders' })
  const ticked = async () => phone
    ? grid.locator('.tv-card.selected .tv-card-name').allInnerTexts()
    : grid.locator('.tg-row.selected > .tg-c[data-c="0"]').allInnerTexts()
  await expect(grid.getByText('F', { exact: true })).toBeVisible()
  if (phone) {
    await page.getByRole('button', { name: 'Table menu' }).click()
    await page.getByRole('menuitem', { name: 'Select', exact: true }).click()
    for (const name of ['C', 'E']) await grid.getByRole('row').filter({ has: page.getByText(name, { exact: true }) }).click()
  } else {
    for (const r of [1, 3]) {
      await grid.locator(`.tg-row[data-r="${r}"] .tg-num`).hover()
      await grid.locator(`.tg-row[data-r="${r}"] .sel-box`).click()
    }
  }
  expect(await ticked()).toEqual(['C', 'E'])
  // A row comes in above them, and one that is not ticked goes.
  await o.a.call('POST', `/tables/${o.id}/rows`, { rows: [{ title: 'A' }] })
  const d = (await o.held()).find((r) => r.data.title === 'D')!
  await o.a.call('POST', `/tables/${o.id}/rows/delete`, { ids: [d.id] })
  await expect(grid.getByText('A', { exact: true })).toBeVisible({ timeout: 10_000 })
  await expect(grid.getByText('D', { exact: true })).toHaveCount(0, { timeout: 10_000 })
  expect(await ticked()).toEqual(['C', 'E'])
  await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Delete' }).click()
  const ask = page.getByRole('dialog', { name: 'Delete' })
  await expect(ask).toContainText('Delete 2 rows?')
  await ask.getByRole('button', { name: 'Delete' }).click()
  await expect.poll(async () => (await o.held()).map((r) => r.data.title)).toEqual(['A', 'B', 'F'])
  await o.a.dispose()
})

test('the chosen cell stays with its row when a row comes in above it', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'the grid is a computer\'s')
  const o = await orders(baseURL!, info, [{ title: 'B', amount: 1 }, { title: 'C', amount: 2 }])
  await show(page, o.me, `/tables/${o.id}`)
  await page.getByRole('columnheader', { name: /Title/ }).getByRole('button').click()
  await page.getByRole('menuitem', { name: 'Sort A to Z' }).click()
  await cell(page, 1, 1).click()
  await o.a.call('POST', `/tables/${o.id}/rows`, { rows: [{ title: 'A', amount: 9 }] })
  await expect(cell(page, 0, 0)).toHaveText('A', { timeout: 10_000 })
  await expect(cell(page, 2, 1)).toHaveClass(/active/)
  await page.keyboard.press('Delete')
  await expect.poll(async () => (await o.held()).map((r) => [r.data.title, r.data.amount ?? null]).sort()).toEqual([['A', 9], ['B', 1], ['C', null]])
  await o.a.dispose()
})

// slow holds every change of rows back a moment, as a slow line does.
const slow = (page: Page) => page.route(/\/tables\/\d+\/rows$/, async (r) => {
  if (r.request().method() === 'PATCH') await new Promise((ok) => setTimeout(ok, 800))
  await r.continue()
})

test('quick changes of one row are all saved, and undone', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'the grid is a computer\'s')
  const o = await orders(baseURL!, info, [{ title: 'Pens' }, { title: 'Ink' }])
  await show(page, o.me, `/tables/${o.id}`)
  await slow(page)
  await cell(page, 0, 0).click()
  await page.keyboard.type('Pencils')
  await page.keyboard.press('Tab')
  await page.keyboard.type('5')
  await page.keyboard.press('Enter')
  await cell(page, 0, 1).click()
  await page.keyboard.type('6')
  await page.keyboard.press('Enter')
  await expect.poll(async () => { const r = (await o.held())[0]; return [r.data.title, r.data.amount, r.version] }, { timeout: 10_000 }).toEqual(['Pencils', 6, 4])
  await expect(cell(page, 0, 0)).toHaveText('Pencils')
  await expect(cell(page, 0, 1)).toHaveText('6')
  await expect(page.getByText('Someone changed this row')).toHaveCount(0)
  // Undone by the row, wherever the sort put it meanwhile.
  await page.getByRole('columnheader', { name: /Title/ }).getByRole('button').click()
  await page.getByRole('menuitem', { name: 'Sort A to Z' }).click()
  await expect(cell(page, 0, 0)).toHaveText('Ink')
  await cell(page, 0, 0).click()
  await page.keyboard.press('Control+z')
  await expect(cell(page, 1, 1)).toHaveText('5')
  await o.a.dispose()
})

test('an open record takes others\' changes, and saves what is typed when it closes', async ({ page, baseURL }, info) => {
  const o = await orders(baseURL!, info, [{ title: 'Pens', amount: 1 }])
  await show(page, o.me, `/tables/${o.id}`)
  const phone = isPhone(info)
  if (phone) await page.getByRole('grid', { name: 'Orders rows' }).getByRole('row').click()
  else {
    await cell(page, 0, 0).hover()
    await page.getByRole('button', { name: 'Open Pens' }).click()
  }
  const side = phone ? page.getByRole('dialog', { name: 'Pens' }) : page.getByRole('complementary', { name: 'Row' })
  await expect(side.getByLabel('Amount')).toHaveValue('1')
  const [r] = await o.held()
  await o.a.call('PATCH', `/tables/${o.id}/rows`, { changes: [{ id: r.id, version: r.version, data: { amount: 2 } }] })
  await expect(side.getByLabel('Amount')).toHaveValue('2', { timeout: 10_000 })
  await side.getByLabel('Remark').fill('Blue')
  if (phone) await page.goBack()
  else await page.getByRole('tab').first().focus()
  await expect.poll(async () => { const now = (await o.held())[0]; return [now.data.amount, now.data.remark] }).toEqual([2, 'Blue'])
  if (phone) await expect(side).toBeHidden()
  await o.a.dispose()
})

test('blocks reach the rows not fetched yet', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'the grid is a computer\'s')
  const o = await orders(baseURL!, info, Array.from({ length: 450 }, (_, i) => ({ title: `Row ${i + 1}`, amount: i + 1 })))
  await show(page, o.me, `/tables/${o.id}`)
  await expect(cell(page, 0, 0)).toHaveText('Row 1')
  const amounts = async () => (await o.held()).map((r) => r.data.amount ?? null)
  const paste = (text: string) => page.getByRole('grid').first().evaluate((el, t) => {
    const dt = new DataTransfer()
    dt.setData('text/plain', t)
    // data and dataType: Firefox takes a made event's text from them.
    el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: dt, data: t, dataType: 'text/plain', bubbles: true, cancelable: true } as ClipboardEventInit))
  }, text)
  // A paste over every row, one value of which is no number.
  await cell(page, 0, 1).click()
  await paste(Array.from({ length: 450 }, (_, i) => (i === 9 ? 'ten' : `${i},5`)).join('\n'))
  await expect(page.getByText('1 value could not be pasted')).toBeVisible()
  await expect.poll(amounts).toEqual(Array.from({ length: 450 }, (_, i) => (i === 9 ? 10 : i + 0.5)))
  // The whole column cleared, from a page that has only its first rows.
  await page.reload()
  await cell(page, 0, 1).click()
  await page.keyboard.press('Control+Shift+ArrowDown')
  await page.keyboard.press('Delete')
  await expect.poll(amounts).toEqual(Array(450).fill(null))
  // Every row ticked and deleted.
  await page.reload()
  await cell(page, 0, 0).click()
  await page.keyboard.press('Control+a')
  const bar = page.getByRole('toolbar', { name: 'Selection' })
  await expect(bar).toContainText('450 selected')
  await bar.getByRole('button', { name: 'Delete' }).click()
  const ask = page.getByRole('dialog', { name: 'Delete' })
  await expect(ask).toContainText('Delete 450 rows?')
  await ask.getByRole('button', { name: 'Delete' }).click()
  await expect.poll(async () => (await o.held()).length).toBe(0)
  await o.a.dispose()
})

test('a column not fetched whole is copied whole', async ({ page, context, browserName, baseURL }, info) => {
  test.skip(isPhone(info) || browserName !== 'chromium', 'reads the clipboard back, which only Chromium allows a test')
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  const o = await orders(baseURL!, info, Array.from({ length: 450 }, (_, i) => ({ title: `Row ${i + 1}` })))
  await show(page, o.me, `/tables/${o.id}`)
  await cell(page, 0, 0).click()
  await page.keyboard.press('Control+Shift+ArrowDown')
  await page.keyboard.press('Control+c')
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText().then((t) => t.split(/\r?\n/))))
    .toEqual(Array.from({ length: 450 }, (_, i) => `Row ${i + 1}`))
  await o.a.dispose()
})

test('a filter without its value leaves the table on screen', async ({ page, baseURL }, info) => {
  const o = await orders(baseURL!, info, [{ title: 'Pens', amount: 3 }, { title: 'Ink', amount: 4 }])
  await show(page, o.me, `/tables/${o.id}`)
  const filters = page.getByRole('dialog', { name: 'Filter' })
  await expect(page.getByText('Pens', { exact: true })).toBeVisible()
  if (isPhone(info)) {
    await page.getByRole('button', { name: /^Filter/ }).click()
    await filters.getByRole('button', { name: 'Add filter' }).click()
    await filters.getByLabel('Column', { exact: true }).selectOption({ label: 'Amount' })
  } else {
    // From the column's header: the filter waits in the dialog for its value.
    await page.getByRole('columnheader', { name: /Amount/ }).getByRole('button').click()
    await page.getByRole('menuitem', { name: 'Filter by this' }).click()
    await expect(filters.getByLabel('Column', { exact: true })).toHaveValue('amount')
    await expect(page.getByRole('alert')).toHaveCount(0)
  }
  await filters.getByRole('button', { name: 'Apply' }).click()
  await expect(page.getByRole('alert')).toContainText('Not a number')
  await expect(page.getByText('Pens', { exact: true })).toBeVisible()
  await shot(page, info, 'tables-edits-01-filter-refused')
  await page.getByRole('button', { name: 'Filter 1' }).or(page.getByRole('button', { name: 'Filter (1)' })).click()
  await filters.getByLabel('Value', { exact: true }).fill('4')
  await filters.getByRole('button', { name: 'Apply' }).click()
  await expect(page.getByText('Pens', { exact: true })).toHaveCount(0)
  await expect(page.getByText('Ink', { exact: true })).toBeVisible()
  await expect(page.getByRole('alert')).toHaveCount(0)
  await o.a.dispose()
})

test('a date and a choice are what was typed on the chosen cell, and a small form takes the keys', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'the grid is a computer\'s')
  const o = await orders(baseURL!, info, [{ title: 'Pens' }, { title: 'Ink' }])
  await o.a.call('POST', `/tables/${o.id}/columns`, { title: 'Due', kind: 'date' })
  await o.a.call('POST', `/tables/${o.id}/columns`, { title: 'State', kind: 'choice', settings: { choices: ['Open', 'In work', 'Done'] } })
  await o.a.call('POST', `/tables/${o.id}/columns`, { title: 'Places', kind: 'multichoice', settings: { choices: ['Lagos', 'Oslo'] } })
  await show(page, o.me, `/tables/${o.id}`)
  const typed = async (r: number, c: number, text: string) => {
    await cell(page, r, c).click()
    await page.keyboard.type(text)
    await page.keyboard.press('Enter')
  }
  await typed(0, 3, '12/25/2026')
  await typed(1, 3, '12272026')
  await typed(0, 4, 'Done')
  await typed(1, 4, 'in work')
  const values = async (key: string) => (await o.held()).map((r) => r.data[key] ?? null)
  await expect.poll(() => values('due')).toEqual(['2026-12-25', '2026-12-27'])
  await expect.poll(() => values('state')).toEqual(['Done', 'In work'])
  // An arrow only shows the next choice; Escape leaves the cell as it was.
  await cell(page, 0, 4).click()
  await page.keyboard.press('Enter')
  await page.keyboard.press('ArrowUp')
  await page.keyboard.press('Escape')
  // What is no date changes nothing, and says so.
  await typed(0, 3, 'soon')
  await expect(page.getByText('Not a date: soon')).toBeVisible()
  // A note starts with the key that opened it.
  await cell(page, 0, 2).click()
  await page.keyboard.type('By Friday')
  await page.keyboard.press('Tab')
  // Several choices by the keyboard alone.
  await cell(page, 0, 5).click()
  await page.keyboard.press('Enter')
  await page.keyboard.press('Tab')
  await page.keyboard.press('Space')
  await page.keyboard.press('Enter')
  await expect.poll(() => values('places')).toEqual([['Oslo'], null])
  await cell(page, 1, 5).click()
  await page.keyboard.press('Enter')
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog', { name: 'Places' })).toHaveCount(0)
  expect(await values('remark')).toEqual(['By Friday', null])
  expect(await values('state')).toEqual(['Done', 'In work'])
  expect(await values('due')).toEqual(['2026-12-25', '2026-12-27'])
  await o.a.dispose()
})

test('Ctrl+Z takes rows just added out again, before an older change', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'the grid is a computer\'s')
  const o = await orders(baseURL!, info, [{ title: 'Pens' }])
  await show(page, o.me, `/tables/${o.id}`)
  await cell(page, 0, 0).click()
  await page.keyboard.type('Pencils')
  await page.keyboard.press('Enter')
  await page.getByRole('gridcell', { name: 'New row' }).click()
  await page.keyboard.type('Paper')
  await page.keyboard.press('Enter')
  const titles = async () => (await o.held()).map((r) => r.data.title)
  await expect.poll(titles).toEqual(['Pencils', 'Paper'])
  await expect(cell(page, 1, 0)).toHaveText('Paper')
  await cell(page, 0, 0).click()
  await page.keyboard.press('ControlOrMeta+z')
  await expect.poll(titles).toEqual(['Pencils'])
  await page.keyboard.press('ControlOrMeta+z')
  await expect.poll(titles).toEqual(['Pens'])
  await o.a.dispose()
})

test('a value a record refuses is named under its field', async ({ page, baseURL }, info) => {
  const o = await orders(baseURL!, info, [{ title: 'Pens' }])
  await o.a.call('POST', `/tables/${o.id}/columns`, { title: 'Web', kind: 'url' })
  await show(page, o.me, `/tables/${o.id}`)
  if (isPhone(info)) await page.getByRole('row').filter({ hasText: 'Pens' }).click()
  else {
    await page.locator('.tg-row[data-r="0"] .tg-num').hover()
    await page.getByRole('button', { name: 'Open Pens' }).click()
  }
  const record = page.locator('.tv-record')
  await record.getByLabel('Web').fill('example.com')
  await record.getByLabel('Remark').fill('x')
  await expect(page.locator('.tv-record > div').filter({ has: page.getByLabel('Web') }).getByRole('alert')).toBeVisible()
  await o.a.dispose()
})

test('a filter takes a person by name and a number with a comma', async ({ page, baseURL }, info) => {
  const o = await orders(baseURL!, info, [{ title: 'Pens', amount: 2.5 }, { title: 'Ink', amount: 3 }])
  await show(page, o.me, `/tables/${o.id}`)
  const grid = page.getByRole('grid')
  await expect(grid.getByText('Ink', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: 'Filter', exact: true }).click()
  const d = page.getByRole('dialog', { name: 'Filter' })
  await d.getByRole('button', { name: 'Add filter' }).click()
  await d.getByLabel('Column').selectOption({ label: 'Amount' })
  const value = d.getByLabel('Value')
  expect((await value.boundingBox())!.width).toBeGreaterThan(100)
  await value.fill('2,5')
  await d.getByRole('button', { name: 'Add filter' }).click()
  await d.getByLabel('Column').nth(1).selectOption({ label: 'Created by' })
  await d.getByLabel('Person', { exact: true }).fill(o.me)
  await d.getByRole('option', { name: o.me }).first().click()
  await d.getByRole('button', { name: 'Apply' }).click()
  await expect(grid.getByText('Ink', { exact: true })).toHaveCount(0)
  await expect(grid.getByText('Pens', { exact: true })).toBeVisible()
  await expect(page.locator('.tv-chips')).not.toContainText('#')
  await o.a.dispose()
})

test('a new row that was begun is not thrown away without a question', async ({ page, baseURL }, info) => {
  const o = await orders(baseURL!, info, [{ title: 'Pens' }])
  await show(page, o.me, `/tables/${o.id}`)
  await page.getByRole('button', { name: 'New row' }).first().click()
  const record = page.locator('.tv-record')
  await record.getByLabel('Remark').fill('Half done')
  await page.getByRole('button', { name: isPhone(info) ? 'Close' : 'Close sidebar', exact: true }).last().click()
  const ask = page.getByRole('dialog', { name: 'Discard' })
  await expect(ask).toContainText('Discard the new row?')
  await ask.getByRole('button', { name: 'Cancel' }).click()
  await expect(record.getByLabel('Remark')).toHaveValue('Half done')
  await o.a.dispose()
})

test('a row typed at the foot that needs another column is asked for the rest', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'the grid is a computer\'s')
  const o = await orders(baseURL!, info, [{ title: 'Pens' }])
  await o.a.call('POST', `/tables/${o.id}/columns`, { title: 'Start', kind: 'date', required: true })
  await show(page, o.me, `/tables/${o.id}`)
  await cell(page, 1, 0).click()
  await page.keyboard.type('Ink')
  await page.keyboard.press('Enter')
  const record = page.locator('.tv-record')
  await expect(record.getByLabel('Title')).toHaveValue('Ink')
  await record.getByLabel('Start').fill('2027-03-04')
  await page.getByRole('button', { name: 'Add', exact: true }).click()
  await expect.poll(async () => (await o.held()).map((r) => r.data.title)).toContain('Ink')
  await o.a.dispose()
})
