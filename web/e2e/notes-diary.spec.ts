// Notes' diary (screens/notes/diary.ts): a notebook made as a Diary says
// so in its settings file; Today makes the page for today, titled with
// the date in full, and puts it first; Today again opens the same page,
// also after an ordinary page was made. Desktop, phone and the iPhone.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, nav, openApp, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

const pages = (page: Page) => page.getByRole('grid', { name: 'Pages' }).getByRole('row')

async function backToList(page: Page, info: TestInfo) {
  if (isPhone(info)) await page.getByRole('button', { name: 'Back to the pages' }).click()
}

test('notes: a diary has one page a day, newest first', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'nd')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await openApp(page, 'Notes')

  const n = await nav(page, 'Notebooks')
  await n.getByRole('button', { name: 'New notebook' }).click()
  const d = page.getByRole('dialog', { name: 'New notebook' })
  const kinds = d.getByRole('tablist', { name: 'Kind' })
  await expect(kinds.getByRole('tab', { name: 'Notebook' })).toHaveAttribute('aria-selected', 'true')
  await kinds.getByRole('tab', { name: 'Diary' }).click()
  await expect(kinds.getByRole('tab', { name: 'Diary' })).toHaveAttribute('aria-selected', 'true')
  await d.getByLabel('Name').fill('Journal')
  await shot(page, info, 'nd0-new-diary')
  await d.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'General' })).toBeVisible()

  // The kind is in the notebook's settings file, where sync clients see it.
  const settings = await page.evaluate(async () => (await fetch('/api/v1/files/content?path=' + encodeURIComponent('/Notebooks/Journal/_notebook.json'))).text())
  expect(JSON.parse(settings).kind).toBe('diary')

  // Today's title as the account writes it (a new account has no zone:
  // the browser's).
  const title = await page.evaluate(() => new Intl.DateTimeFormat(undefined, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' }).format(new Date()))
  const list = page.getByRole('region', { name: 'Pages' })
  await list.getByRole('button', { name: 'Today' }).first().click()
  await expect(page.getByLabel('Page title')).toHaveValue(title)
  // The whole date shows, wrapped on a phone, never cut off.
  await expect.poll(() => page.getByLabel('Page title').evaluate((el) => el.scrollHeight <= el.clientHeight + 1 && el.scrollWidth <= el.clientWidth + 1)).toBe(true)
  const first = page.url()
  await shot(page, info, 'nd1-today')

  await backToList(page, info)
  await list.getByRole('button', { name: 'New page' }).first().click()
  await expect(page.getByLabel('Page title')).toHaveValue('Untitled page')
  await backToList(page, info)
  await expect(pages(page)).toHaveCount(2)

  // Today again: the same page, not a second one, and first in the list.
  await list.getByRole('button', { name: 'Today' }).first().click()
  await expect(page.getByLabel('Page title')).toHaveValue(title)
  expect(page.url()).toBe(first)
  await backToList(page, info)
  await expect(pages(page)).toHaveCount(2)
  await expect(pages(page).first()).toContainText(title)
  await shot(page, info, 'nd2-list')

  // An ordinary notebook has no Today.
  await (await nav(page, 'Notebooks')).getByRole('button', { name: 'New notebook' }).click()
  const d2 = page.getByRole('dialog', { name: 'New notebook' })
  await expect(d2.getByRole('tab', { name: 'Notebook' })).toHaveAttribute('aria-selected', 'true')
  await d2.getByLabel('Name').fill('Plain')
  await d2.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'General' })).toBeVisible()
  await expect(list.getByRole('button', { name: 'Today' })).toHaveCount(0)
  expect(policy).toEqual([])
})
