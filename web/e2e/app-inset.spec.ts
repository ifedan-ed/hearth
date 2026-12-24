// Hearth's web places inside the native apps (lib/inApp.ts): the app's
// floating bar (the iPhone's tab bar, Android's pill) stands over the
// page's foot, and the app tells the page how tall it is in
// --app-bottom-inset. Every place with a long page must scroll its last
// content above that bar, and every bar or sheet fixed at the foot must
// sit above it. Run at phone (Chromium) and iPhone (WebKit) widths with
// the app's user agent and the variable set as the app sets it.
import { expect, test } from '@playwright/test'
import { audiobooks } from './audiobooks'
import { api, makeUser, nav, password, signIn, unique, uploadFile } from './helpers'
import { APP_UA, asApp, underBar } from './app-mode'
import { bookPages, makePdf } from './pdfgen'
import { savedPagesFor } from './savedpages'

test.use({ userAgent: APP_UA })

test('every long place ends above the app\'s bar', async ({ page, baseURL }, info) => {
  test.skip(!info.project.use.hasTouch && (info.project.use.viewport?.width ?? 1440) >= 720, 'phones')
  test.setTimeout(300_000)
  const name = unique(info, 'ai')
  await makeUser(baseURL!, name)
  await savedPagesFor(baseURL!, name)
  const me = await api(baseURL!, name, password)
  // Long pages: files, a library with highlights, tasks, contacts.
  for (let i = 0; i < 40; i++) await uploadFile(baseURL!, name, `/note-${String(i).padStart(2, '0')}.txt`, Buffer.from(`note ${i}`))
  const pdf = await uploadFile(baseURL!, name, '/book.pdf', Buffer.from(makePdf(bookPages(8))))
  await me.call('POST', `/reader/${pdf}/open`)
  for (let i = 0; i < 30; i++) await me.call('POST', `/reader/${pdf}/marks`, { anchor: { page: 1 + (i % 8), rects: [[0.1, 0.1 + (i % 10) * 0.05, 0.6, 0.12 + (i % 10) * 0.05]] }, quote: `Quote ${i}`, color: 'yellow' })
  // An audiobook: its screen is a long page on a phone.
  const audio = await uploadFile(baseURL!, name, '/The Lighthouse.m4b', audiobooks().m4b)
  await me.dispose()
  await asApp(page)
  // Signed in once the sign-in's answer has come and the page has left
  // the password step. (Waiting for the heading "Sign in" to go was no
  // wait since the sign-in has two steps: the password step's heading is
  // "Enter password", so the first goto below cut the sign-in off, and
  // every place was measured as the sign-in page.)
  const answered = page.waitForResponse((r) => r.url().endsWith('/api/v1/auth/signin') && r.request().method() === 'POST')
  await signIn(page, name, password)
  expect((await answered).ok(), 'the sign-in').toBe(true)
  await expect(page.getByLabel('Password', { exact: true })).toBeHidden({ timeout: 20_000 })
  const found: Record<string, string[]> = {}
  for (const path of ['/files/all', '/files/library', '/files/library/highlights', '/files/saved', '/files/recent', '/tasks', '/contacts', '/calendar', '/meetings', '/meetings/interviews', '/notes', '/settings', '/settings/sessions', '/talk', '/mail', '/photos', '/copilot', '/spaces', '/deck', '/forms', `/reader/${pdf}`, `/reader/${audio}`]) {
    await page.goto(path)
    await page.waitForTimeout(1500)
    found[path] = await underBar(page)
  }
  // Notes (a phone tab in the apps): a notebook made, a new page typed
  // long, and scrolled to its end in the editor.
  // (Through the navigation's New notebook: a person may already have
  // the default notebook Notes, and then the empty list's button is not
  // there.)
  await page.goto('/notes')
  await (await nav(page, 'Notebooks')).getByRole('button', { name: 'New notebook' }).click()
  const d = page.getByRole('dialog', { name: 'New notebook' })
  await d.getByLabel('Name').fill('Long notes')
  await d.getByRole('button', { name: 'Create' }).click()
  await page.getByRole('region', { name: 'Pages' }).getByRole('button', { name: 'New page' }).first().click()
  await page.getByLabel('Page title').fill('A long page')
  await page.getByLabel('Page title').press('Enter')
  const editor = page.getByRole('textbox', { name: 'Page text' })
  await expect(editor).toBeVisible({ timeout: 20_000 })
  for (let i = 0; i < 45; i++) await page.keyboard.type(`Line ${i + 1} of a long page\n`)
  await page.getByLabel('Page title').click()
  await page.waitForTimeout(500)
  found['/notes (a long page)'] = await underBar(page)
  await page.goto('/notes')
  await page.waitForTimeout(1500)
  found['/notes (its pages)'] = await underBar(page)
  console.log('under the bar:', JSON.stringify(found, null, 1))
  expect(Object.fromEntries(Object.entries(found).filter(([, v]) => v.length))).toEqual({})
})
