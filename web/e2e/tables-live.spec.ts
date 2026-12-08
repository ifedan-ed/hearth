// A form's answers table open while answers come in (two browsers): the
// owner sees each answer arrive without reloading; a value the owner is
// typing when an answer arrives goes into the row it was typed in, not
// the row now in its place; a question's column deleted while someone is
// filling in the form takes their answer without a word to them. On a
// phone, an answer shows among the cards. Screenshots tables-live-*.
import { expect, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, signedIn, signIn, unique } from './helpers'

test.setTimeout(180_000)

// visitor is a fresh browser of someone else, with the project's screen.
async function visitor(browser: Browser, info: TestInfo, baseURL: string) {
  const { viewport, userAgent, deviceScaleFactor, isMobile, hasTouch } = info.project.use
  const ctx = await browser.newContext({ viewport, userAgent, deviceScaleFactor, isMobile, hasTouch, baseURL })
  return { ctx, page: await ctx.newPage() }
}

// A cell by row and column: the row part carries the row, the cell its column.
const cell = (page: Page, r: number, c: number) => page.locator(`[data-r="${r}"] > .tg-c[data-c="${c}"]`)

type Col = { id: number; key: string; title: string }

test('a table shows form answers as they come, while its owner types in it', async ({ page, browser, baseURL }, info) => {
  const owner = unique(info, 'tlive')
  await makeUser(baseURL!, owner)
  const a = await api(baseURL!, owner, password)
  const made = await a.call('POST', '/forms', { title: 'Signups' })
  await a.call('PUT', `/forms/${made.id}`, { version: made.version, title: 'Signups', body: { sections: [{ id: 's1', questions: [
    { id: 'name', kind: 'short', title: 'Name' }, { id: 'count', kind: 'number', title: 'Count' },
  ] }] } })
  await a.call('PUT', `/forms/${made.id}/settings`, { state: 'open', audience: 'anyone' })
  const cols = (await a.call('GET', `/tables/${made.tableId}/rows`)).columns as Col[]
  const col = (title: string) => cols.find((c) => c.title === title)!
  await a.call('POST', `/tables/${made.tableId}/rows`, { rows: [{ [col('Name').key]: 'Typed', [col('Count').key]: 1 }] })
  const rows = async () => (await a.call('GET', `/tables/${made.tableId}/rows`)).rows as { data: Record<string, unknown> }[]
  const byName = async (name: string) => (await rows()).find((r) => r.data[col('Name').key] === name)?.data

  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto(`/tables/${made.tableId}`)
  const phone = isPhone(info)
  const shown = phone ? page.getByRole('grid', { name: 'Signups rows' }) : page.getByRole('grid', { name: 'Signups' })
  await expect(shown).toContainText('Typed')

  const v = await visitor(browser, info, baseURL!)
  const answer = async (name: string, count?: number) => {
    if (!v.page.url().includes('/p/f/') || v.page.url().includes('done=1')) await v.page.goto(made.address)
    await v.page.getByLabel('Name').fill(name)
    if (count !== undefined) await v.page.getByLabel('Count').fill(String(count))
    await v.page.getByRole('button', { name: 'Send' }).click()
    await expect(v.page).toHaveURL(/done=1/)
  }

  // An answer arrives: shown without a reload.
  await answer('Live one', 2)
  await expect(shown).toContainText('Live one', { timeout: 10_000 })
  await shot(page, info, 'tables-live-01-arrived')
  if (phone) {
    await v.ctx.close()
    await a.dispose()
    return
  }

  // The owner types into the first row's Count while another answer
  // arrives; Enter saves it to that row, and the answer shows after.
  const heads = await page.locator('[role=columnheader]:not([aria-label="Row"])').allInnerTexts()
  const countAt = heads.findIndex((h) => h.trim().startsWith('Count'))
  expect(countAt).toBeGreaterThan(0)
  await cell(page, 0, countAt).click()
  await page.keyboard.type('7')
  await answer('Live two', 3)
  // The answer's event has come by now; the grid waits for the editor.
  await page.waitForTimeout(1500)
  await expect(shown).not.toContainText('Live two')
  await shot(page, info, 'tables-live-02-typing')
  await page.keyboard.press('Enter')
  await expect(shown).toContainText('Live two', { timeout: 10_000 })
  await expect(cell(page, 0, countAt)).toHaveText('7')
  await expect.poll(async () => (await byName('Typed'))?.[col('Count').key]).toBe(7)
  expect((await byName('Live one'))?.[col('Count').key]).toBe(2)
  expect((await byName('Live two'))?.[col('Count').key]).toBe(3)

  // Someone is filling in the form when the owner deletes the Count
  // column: their answer is taken, without Count, and shows.
  await v.page.goto(made.address)
  await v.page.getByLabel('Name').fill('Late')
  await v.page.getByLabel('Count').fill('5')
  await page.getByRole('columnheader', { name: /Count/ }).getByRole('button').click()
  await page.getByRole('menuitem', { name: 'Delete column' }).click()
  await page.getByRole('dialog', { name: 'Delete' }).getByRole('button', { name: 'Delete' }).click()
  await expect(page.getByRole('columnheader', { name: /Count/ })).toHaveCount(0)
  await v.page.getByRole('button', { name: 'Send' }).click()
  await expect(v.page).toHaveURL(/done=1/)
  await expect(shown).toContainText('Late', { timeout: 10_000 })
  await shot(page, info, 'tables-live-03-column-gone')
  const late = await byName('Late')
  expect(late).toBeTruthy()
  expect(Object.keys(late!)).not.toContain(col('Count').key)
  // The answers before keep everything else; the typed row is intact.
  expect(await byName('Typed')).toEqual({ [col('Name').key]: 'Typed' })
  await v.ctx.close()
  await a.dispose()
})
