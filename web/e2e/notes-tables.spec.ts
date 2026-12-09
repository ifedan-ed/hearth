// Notes' table bar (screens/notes/TableBar.tsx; docs/notes-syntax/README.md,
// "Tables"), at desktop, phone and iPhone (WebKit): a table made from the
// toolbar, filled with the keyboard, then rows and columns added above,
// below, left and right and deleted with the bar's buttons, each undone
// with Undo, the table deleted and brought back. The bar is there only
// while the caret is in a table, its buttons 44 px on a touch screen, and
// the file is a GitHub table that reads the same after a reload. Then
// column alignment: set, shown pressed, drawn, undone, cleared, carried
// by new rows and not by new columns, saved as the delimiter row's colons
// and the same after a reload; and a pasted aligned Markdown table keeps
// it. Screenshots ntb-*.
import { expect, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

const editor = (page: Page) => page.getByRole('textbox', { name: 'Page text' })
const bar = (page: Page) => page.getByRole('toolbar', { name: 'Table' })
const cell = (page: Page, r: number, c: number) => editor(page).locator('tr').nth(r).locator('th, td').nth(c)

// grid is the table as drawn: each row's cells' text.
async function grid(page: Page): Promise<string[][]> {
  return editor(page).locator('table').evaluate((t) => Array.from(t.querySelectorAll('tr')).map((r) => Array.from(r.querySelectorAll('th, td')).map((c) => c.textContent ?? '')))
}

// press presses one of the table bar's buttons with the caret in cell
// (r, c), and waits for the table it should leave.
async function press(page: Page, r: number, c: number, label: string, want: string[][] | null) {
  await cell(page, r, c).click()
  await expect(bar(page)).toBeVisible()
  await bar(page).getByRole('button', { name: label, exact: true }).click()
  if (want === null) await expect(editor(page).locator('table')).toHaveCount(0)
  else await expect.poll(() => grid(page), label).toEqual(want)
}

async function undo(page: Page, want: string[][]) {
  await page.getByRole('toolbar', { name: 'Formatting' }).getByRole('button', { name: 'Undo', exact: true }).click()
  await expect.poll(() => grid(page), 'undo').toEqual(want)
}

// tableLines is the page file's table: its lines that start with "|".
async function tableLines(page: Page, path: string) {
  const file = await (await page.request.get('/api/v1/files/content?path=' + encodeURIComponent(path))).text()
  return file.split('\n').filter((l) => l.startsWith('|')).join('\n')
}

test('notes tables: rows and columns from the table bar', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const name = unique(info, 'ntb')
  await makeUser(baseURL!, name, { displayName: 'Tia Table' })
  const a = await api(baseURL!, name, password)
  const nb = await a.call('POST', '/notes/notebooks', { name: 'Tables' }) as { sections: { id: number }[] }
  const p = await a.call('POST', `/notes/sections/${nb.sections[0].id}/pages`, { title: 'Table bar' }) as { id: string }
  await a.dispose()
  const path = '/Notebooks/Tables/General/Table bar.md'
  const refused: string[] = []
  page.on('response', (r) => { if (r.url().includes('/notes/pages/') && r.request().method() === 'PUT' && r.status() >= 400) refused.push(`${r.status()} ${r.url()}`) })
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/notes/p/${p.id}`)
  await expect(editor(page)).toBeVisible()
  await editor(page).click()
  await page.keyboard.type('Intro')
  await page.keyboard.press('Enter')
  // No table, no bar.
  await expect(bar(page)).toHaveCount(0)

  // A table from the toolbar; the caret is in its first cell, Tab moves on.
  await page.getByRole('toolbar', { name: 'Formatting' }).getByRole('button', { name: 'Table', exact: true }).click()
  await expect(bar(page)).toBeVisible()
  for (const [i, t] of ['A', 'B', 'C', '1', '2', '3', '4', '5', '6'].entries()) {
    if (i) await page.keyboard.press('Tab')
    await page.keyboard.type(t)
  }
  const g0 = [['A', 'B', 'C'], ['1', '2', '3'], ['4', '5', '6']]
  await expect.poll(() => grid(page)).toEqual(g0)

  // The bar: every button there, 44 px on a touch screen, nothing
  // sideways on the page.
  const sizes = await bar(page).getByRole('button').evaluateAll((bs) => bs.map((b) => { const r = b.getBoundingClientRect(); return [r.width, r.height] }))
  expect(sizes.length).toBe(10)
  if (isPhone(info)) for (const [w, h] of sizes) expect(Math.min(w, h), 'a table bar button under 44 px').toBeGreaterThanOrEqual(44)
  expect(await page.evaluate(() => document.scrollingElement!.scrollWidth <= document.scrollingElement!.clientWidth + 1), 'the page scrolls sideways').toBe(true)
  await cell(page, 1, 1).click()
  await shot(page, info, 'ntb-bar')

  // Rows: below, undone; above.
  await press(page, 1, 1, 'Add row below', [['A', 'B', 'C'], ['1', '2', '3'], ['', '', ''], ['4', '5', '6']])
  await undo(page, g0)
  await press(page, 1, 1, 'Add row above', [['A', 'B', 'C'], ['', '', ''], ['1', '2', '3'], ['4', '5', '6']])
  // The headings stay the first row.
  await expect(editor(page).locator('tr').first().locator('th')).toHaveCount(3)
  await expect(editor(page).locator('tr').nth(1).locator('td')).toHaveCount(3)

  // Columns: left of "5", right of "C"; a heading typed in the new one.
  await press(page, 3, 1, 'Add column left', [['A', '', 'B', 'C'], ['', '', '', ''], ['1', '', '2', '3'], ['4', '', '5', '6']])
  await press(page, 0, 3, 'Add column right', [['A', '', 'B', 'C', ''], ['', '', '', '', ''], ['1', '', '2', '3', ''], ['4', '', '5', '6', '']])
  await cell(page, 0, 4).click()
  await page.keyboard.type('D')
  const g4 = [['A', '', 'B', 'C', 'D'], ['', '', '', '', ''], ['1', '', '2', '3', ''], ['4', '', '5', '6', '']]
  await expect.poll(() => grid(page)).toEqual(g4)
  await shot(page, info, 'ntb-grown')

  // Deleting: a column, undone and deleted again; the empty row; the
  // empty column.
  const g5 = [['A', '', 'B', 'D'], ['', '', '', ''], ['1', '', '2', ''], ['4', '', '5', '']]
  await press(page, 2, 3, 'Delete column', g5)
  await undo(page, g4)
  await press(page, 2, 3, 'Delete column', g5)
  await press(page, 1, 0, 'Delete row', [['A', '', 'B', 'D'], ['1', '', '2', ''], ['4', '', '5', '']])
  const g7 = [['A', 'B', 'D'], ['1', '2', ''], ['4', '5', '']]
  await press(page, 0, 1, 'Delete column', g7)

  // Out of the table, the bar goes.
  await editor(page).locator(':scope > p').first().click()
  await expect(bar(page)).toHaveCount(0)

  // Saved as a GitHub table; the same after a reload.
  const file7 = '| A | B | D |\n| --- | --- | --- |\n| 1 | 2 |  |\n| 4 | 5 |  |'
  await expect.poll(() => tableLines(page, path), { timeout: 20_000 }).toBe(file7)
  await expect(page.locator('.note-status')).toHaveAttribute('data-status', 'saved', { timeout: 15_000 })
  await page.reload()
  await expect(editor(page).locator('table')).toHaveCount(1)
  expect(await grid(page)).toEqual(g7)
  await expect(editor(page).locator('tr').first().locator('th')).toHaveCount(3)
  await expect(bar(page)).toHaveCount(0)

  // The table deleted, brought back with Undo, deleted again.
  await press(page, 1, 0, 'Delete table', null)
  await expect(bar(page)).toHaveCount(0)
  await undo(page, g7)
  await press(page, 2, 2, 'Delete table', null)
  await expect.poll(() => tableLines(page, path), { timeout: 20_000 }).toBe('')
  await expect(page.locator('.note-status')).toHaveAttribute('data-status', 'saved', { timeout: 15_000 })
  await page.reload()
  await expect(editor(page)).toContainText('Intro')
  await expect(editor(page).locator('table')).toHaveCount(0)
  await shot(page, info, 'ntb-gone')
  expect(refused, 'a save was refused').toEqual([])
})

// aligns is each row's cells' alignment as drawn: the text-align their
// paragraphs end up with ("start" for none on a cell, "left" on a heading).
async function aligns(page: Page): Promise<string[][]> {
  return editor(page).locator('table').evaluate((t) => Array.from(t.querySelectorAll('tr')).map((r) => Array.from(r.querySelectorAll('th, td')).map((c) => {
    const a = getComputedStyle(c.querySelector('p') ?? c).textAlign
    return a === 'start' ? 'left' : a
  })))
}

// pressed is the table bar's alignment button shown pressed, or "".
async function pressed(page: Page): Promise<string> {
  for (const label of ['Align left', 'Align centre', 'Align right']) {
    if (await bar(page).getByRole('button', { name: label, exact: true }).getAttribute('aria-pressed') === 'true') return label
  }
  return ''
}

// align presses an alignment button with the caret in cell (r, c) and
// waits for the table drawn so.
async function align(page: Page, r: number, c: number, label: string, want: string[][]) {
  await cell(page, r, c).click()
  await bar(page).getByRole('button', { name: label, exact: true }).click()
  await expect.poll(() => aligns(page), label).toEqual(want)
}

const row = (...a: string[]) => a

test('notes tables: column alignment from the table bar, and pasted', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const name = unique(info, 'nta')
  await makeUser(baseURL!, name, { displayName: 'Ada Align' })
  const a = await api(baseURL!, name, password)
  const nb = await a.call('POST', '/notes/notebooks', { name: 'Aligned' }) as { sections: { id: number }[] }
  const p = await a.call('POST', `/notes/sections/${nb.sections[0].id}/pages`, { title: 'Columns' }) as { id: string }
  const q = await a.call('POST', `/notes/sections/${nb.sections[0].id}/pages`, { title: 'Pasted' }) as { id: string }
  await a.dispose()
  const refused: string[] = []
  page.on('response', (r) => { if (r.url().includes('/notes/pages/') && r.request().method() === 'PUT' && r.status() >= 400) refused.push(`${r.status()} ${r.url()}`) })
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/notes/p/${p.id}`)
  await expect(editor(page)).toBeVisible()
  await editor(page).click()
  await page.keyboard.type('Intro')
  await page.keyboard.press('Enter')
  await page.getByRole('toolbar', { name: 'Formatting' }).getByRole('button', { name: 'Table', exact: true }).click()
  for (const [i, t] of ['Item', 'Qty', 'Price', 'Tea', '2', '1.50', 'Milk', '10', '12.00'].entries()) {
    if (i) await page.keyboard.press('Tab')
    await page.keyboard.type(t)
  }
  const none = [row('left', 'left', 'left'), row('left', 'left', 'left'), row('left', 'left', 'left')]
  await expect.poll(() => aligns(page)).toEqual(none)
  await cell(page, 1, 1).click()
  expect(await pressed(page), 'no alignment pressed on a new table').toBe('')

  // Centre the second column from a cell; right the third from its
  // heading. Each shows pressed in its column only.
  const centred = [row('left', 'center', 'left'), row('left', 'center', 'left'), row('left', 'center', 'left')]
  await align(page, 1, 1, 'Align centre', centred)
  await expect.poll(() => pressed(page)).toBe('Align centre')
  const both = [row('left', 'center', 'right'), row('left', 'center', 'right'), row('left', 'center', 'right')]
  await align(page, 0, 2, 'Align right', both)
  await expect.poll(() => pressed(page)).toBe('Align right')
  await cell(page, 2, 0).click()
  await expect.poll(() => pressed(page)).toBe('')
  await shot(page, info, 'ntb-aligned')

  // One press, one step of Undo.
  await page.getByRole('toolbar', { name: 'Formatting' }).getByRole('button', { name: 'Undo', exact: true }).click()
  await expect.poll(() => aligns(page), 'undo').toEqual(centred)
  // Right again; pressed again it clears; and right once more.
  await align(page, 2, 2, 'Align right', both)
  await align(page, 2, 2, 'Align right', centred)
  await expect.poll(() => pressed(page)).toBe('')
  await align(page, 2, 2, 'Align right', both)
  // Left is a choice of its own (the file's ":---").
  await align(page, 1, 0, 'Align left', both)
  await expect.poll(() => pressed(page)).toBe('Align left')

  // A new row takes its columns' alignment; a new column has none.
  await cell(page, 2, 1).click()
  await bar(page).getByRole('button', { name: 'Add row below', exact: true }).click()
  await cell(page, 0, 1).click()
  await bar(page).getByRole('button', { name: 'Add column right', exact: true }).click()
  const grown = Array.from({ length: 4 }, () => row('left', 'center', 'left', 'right'))
  await expect.poll(() => aligns(page)).toEqual(grown)
  await cell(page, 3, 2).click()
  expect(await pressed(page), 'a new column has no alignment').toBe('')

  // Saved as the delimiter row's colons; the same after a reload.
  const file = '| Item | Qty |  | Price |\n| :--- | :---: | --- | ---: |\n| Tea | 2 |  | 1.50 |\n| Milk | 10 |  | 12.00 |\n|  |  |  |  |'
  await expect.poll(() => tableLines(page, '/Notebooks/Aligned/General/Columns.md'), { timeout: 20_000 }).toBe(file)
  await expect(page.locator('.note-status')).toHaveAttribute('data-status', 'saved', { timeout: 15_000 })
  await page.reload()
  await expect(editor(page).locator('table')).toHaveCount(1)
  await expect.poll(() => aligns(page)).toEqual(grown)
  await cell(page, 2, 3).click()
  await expect.poll(() => pressed(page)).toBe('Align right')
  await shot(page, info, 'ntb-aligned-reloaded')

  // A pasted Markdown table keeps its colons: drawn aligned, saved so.
  await page.goto(`/notes/p/${q.id}`)
  await expect(editor(page)).toBeVisible()
  await editor(page).click()
  await editor(page).evaluate((el, text) => {
    const ev = new Event('paste', { bubbles: true, cancelable: true })
    Object.defineProperty(ev, 'clipboardData', { value: { getData: (t: string) => (t === 'text/plain' ? text : ''), files: [], items: [], types: ['text/plain'] } })
    el.dispatchEvent(ev)
  }, '| Item | Qty | Price |\n|:--|:-:|--:|\n| Tea | 2 | 1.50 |\n')
  await expect(editor(page).locator('table')).toHaveCount(1)
  const pastedAligns = [row('left', 'center', 'right'), row('left', 'center', 'right')]
  await expect.poll(() => aligns(page)).toEqual(pastedAligns)
  await expect.poll(() => tableLines(page, '/Notebooks/Aligned/General/Pasted.md'), { timeout: 20_000 }).toBe('| Item | Qty | Price |\n| :--- | :---: | ---: |\n| Tea | 2 | 1.50 |')
  await expect(page.locator('.note-status')).toHaveAttribute('data-status', 'saved', { timeout: 15_000 })
  await page.reload()
  await expect.poll(() => aligns(page)).toEqual(pastedAligns)
  await shot(page, info, 'ntb-pasted')
  expect(refused, 'a save was refused').toEqual([])
})
