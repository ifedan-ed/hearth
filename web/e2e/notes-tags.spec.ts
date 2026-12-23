// Notes' tags (screens/notes/Tags.tsx, TagBar.tsx, internal/notes/tags.go):
// a page's tags under its title, added there or by typing #tag in the
// text; every tag with its count in the navigation; a tag's pages across
// one's own and shared notebooks; a rename everywhere with one question.
// Desktop, phone and the iPhone.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { audit } from './a11y'
import { api, isPhone, makeUser, nav, password, placeShare, shot, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

const para = (text: string) => ({ type: 'doc', content: [{ type: 'paragraph', content: [{ type: 'text', text }] }] })
const list = (page: Page) => page.getByRole('region', { name: 'Pages' })
const bar = (page: Page) => page.getByRole('group', { name: 'Tags', exact: true }).and(page.locator('.note-tags'))
const text = (page: Page) => page.getByRole('textbox', { name: 'Page text' })

async function saved(page: Page) {
  await expect(page.locator('.note-status')).toHaveText('Saved', { timeout: 15_000 })
}
async function file(page: Page, path: string) {
  return page.evaluate(async (p) => (await fetch('/api/v1/files/content?path=' + encodeURIComponent(p))).text(), path)
}
// openTags is every tag, from the navigation.
async function openTags(page: Page) {
  await (await nav(page, 'Notebooks')).getByRole('link', { name: 'Tags', exact: true }).click()
  await expect(list(page).getByRole('heading', { level: 1, name: 'Tags' })).toBeVisible()
}
async function back(page: Page, info: TestInfo) {
  if (isPhone(info)) await page.getByRole('button', { name: 'Back to the pages' }).click()
}

test('notes: tags on a page, in its text, across notebooks, renamed everywhere', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'ntg'), friend = unique(info, 'ntf')
  const me = await makeUser(baseURL!, name)
  await makeUser(baseURL!, friend, { displayName: 'Fola Friend' })
  const a = await api(baseURL!, name, password), f = await api(baseURL!, friend, password)
  const make = async (as: typeof a, book: string, title: string, words: string) => {
    const nb = (await as.call('GET', '/notes/notebooks')).notebooks.find((b: { name: string }) => b.name === book) ?? await as.call('POST', '/notes/notebooks', { name: book })
    return { nb, page: await as.call('POST', `/notes/sections/${nb.sections[0].id}/pages`, { title, doc: para(words) }) }
  }
  const beds = await make(a, 'Home', 'Beds', 'Dig over the beds. #garden')
  await make(a, 'Work', 'Meeting', 'The #garden/party and `#garden` plan')
  const shared = await make(f, 'Allotment', 'Shed', 'Paint it #garden')
  const sh = await f.call('POST', '/shares', { path: '/Notebooks/Allotment', type: 'user', withId: me.id, permissions: 1 })
  await placeShare(baseURL!, name, sh.id)

  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/notes/p/${beds.page.id}`)
  await expect(bar(page).getByRole('link', { name: '#garden' })).toBeVisible()
  await expect(text(page).locator('.note-tag')).toHaveText(['#garden'])

  // Typed in the text: marked at once, then among the page's tags.
  await text(page).click()
  await page.keyboard.press('ControlOrMeta+End')
  await page.keyboard.type(' Ask #mum about C#sharp and #2026.')
  await expect(text(page).locator('.note-tag')).toHaveText(['#garden', '#mum'])
  await expect(bar(page).getByRole('link')).toHaveText(['#garden', '#mum'])
  // A known one is offered; Tab takes it. Enter alone is a new line.
  await page.keyboard.type(' #gar')
  const offer = page.getByRole('listbox', { name: 'Tags' })
  await expect(offer.getByRole('option')).toHaveText(['#garden3', '#garden/party1'])
  await shot(page, info, 'nt1-offer')
  await page.keyboard.press('Tab')
  await expect(offer).toHaveCount(0)
  await page.keyboard.type('and #mu')
  await expect(offer).toBeVisible()
  await page.keyboard.press('Enter')
  await page.keyboard.type('Next line')
  await expect(text(page).locator('p')).toHaveText([/#garden and #mu$/, 'Next line'])
  await saved(page)

  // Added in its field: the page's own list, in its file.
  await bar(page).getByLabel('Add tag').fill('#spring jobs')
  await page.keyboard.press('Enter')
  await expect(bar(page).getByRole('link')).toHaveText(['#spring-jobs', '#garden', '#mum', '#mu'])
  await expect(bar(page).getByLabel('Add tag')).toHaveValue('')
  await bar(page).getByLabel('Add tag').fill('a,b')
  await expect.poll(() => file(page, '/Notebooks/Home/General/Beds.md')).toContain('tags: [spring-jobs]')
  await bar(page).getByLabel('Add tag').fill('')
  await shotThemes(page, info, 'nt2-page')

  // Taken away: from the list, and from the text, whose word stays.
  await bar(page).getByRole('button', { name: 'Remove mu', exact: true }).click()
  await expect(bar(page).getByRole('link')).toHaveText(['#spring-jobs', '#garden', '#mum'])
  await expect(text(page).locator('p').first()).toHaveText(/and mu$/)
  await saved(page)
  await page.reload()
  await expect(bar(page).getByRole('link')).toHaveText(['#spring-jobs', '#garden', '#mum'])
  const found = await audit(page, info, 'a page\'s tags', [], '.note-tags')
  expect(found.fresh).toEqual([])
  await back(page, info)

  // Every tag, with its count, those under it and shared pages included.
  await openTags(page)
  const row = (t: string, n: number) => list(page).getByRole('link', { name: new RegExp(`^#? ?${t} ?${n}$`) })
  await expect(row('garden', 3)).toBeVisible()
  await expect(row('garden/party', 1)).toBeVisible()
  await shotThemes(page, info, 'nt3-tags')
  const n = await nav(page, 'Notebooks')
  await n.getByRole('button', { name: 'Open Tags' }).click()
  await expect(n.getByRole('group', { name: 'Tags' }).getByRole('link')).toHaveCount(4)
  await n.getByRole('group', { name: 'Tags' }).getByRole('link', { name: /garden ?3$/ }).click()

  // Its pages, from three notebooks; one opens beside them, and on a
  // phone the way back leads to them.
  const hits = list(page).getByRole('list', { name: 'Pages tagged garden' }).getByRole('link')
  await expect(list(page).getByRole('heading', { level: 1, name: '#garden' })).toBeVisible()
  await expect(hits).toHaveCount(3)
  await expect(hits.filter({ hasText: 'Allotment › General' })).toHaveText(/Shed/)
  await shotThemes(page, info, 'nt4-tag')
  expect((await audit(page, info, 'a tag\'s pages', [], '.notes-list')).fresh).toEqual([])
  await hits.filter({ hasText: 'Shed' }).click()
  await expect(text(page)).toContainText('Paint it #garden')
  await expect(bar(page).getByRole('link')).toHaveText(['#garden'])
  await expect(bar(page).getByLabel('Add tag')).toHaveCount(0)
  await back(page, info)
  await expect(hits).toHaveCount(3)

  // In a search, with words.
  const q = async (s: string) => (await a.call('GET', '/notes/search?q=' + encodeURIComponent(s))).pages.map((p: { title: string }) => p.title).sort()
  expect(await q('tag:garden')).toEqual(['Beds', 'Meeting', 'Shed'])
  expect(await q('tag:garden dig')).toEqual(['Beds'])

  // Renamed with one question; what is shared to read keeps its own.
  await list(page).getByRole('button', { name: 'Rename tag' }).click()
  const d = page.getByRole('dialog', { name: 'Rename #garden' })
  await expect(d.getByText('On 3 pages')).toBeVisible()
  await d.getByLabel('Name').fill('mum')
  await expect(d.getByText('#mum is already on 1 page: they become one tag')).toBeVisible()
  await d.getByLabel('Name').fill('outdoors')
  await shot(page, info, 'nt5-rename')
  // The lists have the new name at once, not a moment after the server's
  // word that files changed: that moment is made a minute here.
  await page.evaluate(() => { const real = window.setTimeout; window.setTimeout = ((f: TimerHandler, ms?: number, ...a: unknown[]) => real(f, ms === 800 ? 60_000 : ms, ...a)) as typeof setTimeout })
  await d.getByRole('button', { name: 'Rename' }).click()
  await expect(page.getByText('2 pages changed, 1 page kept #garden')).toBeVisible()
  await expect(list(page).getByRole('heading', { level: 1, name: '#outdoors' })).toBeVisible()
  await expect(list(page).getByRole('list', { name: 'Pages tagged outdoors' }).getByRole('link')).toHaveCount(2)
  if (!isPhone(info)) await expect(page.getByRole('navigation', { name: 'Notebooks' }).getByRole('group', { name: 'Tags' }).getByRole('link', { name: /outdoors ?2$/ })).toBeVisible()
  expect(await file(page, '/Notebooks/Work/General/Meeting.md')).toContain('The #outdoors/party and')
  expect((await f.call('GET', `/notes/pages/${shared.page.id}`)).title).toBe('Shed')
  await a.dispose()
  await f.dispose()
  expect(policy).toEqual([])
})
