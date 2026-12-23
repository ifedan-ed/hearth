// A section's menu in Notes: Move to notebook and Merge into section
// (screens/notes/Choose.tsx, internal/notes/sections.go). Its pages keep
// their addresses, and links by name in and to them still open. Desktop,
// phone and the iPhone.
import { readFileSync } from 'node:fs'
import { expect, test, type Page } from '@playwright/test'
import { api, makeUser, nav, password, shot, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

const link = (text: string, id: string) => ({ type: 'doc', content: [{ type: 'paragraph', content: [{ type: 'text', text, marks: [{ type: 'link', attrs: { href: 'note:' + id } }] }] }] })
const file = (page: Page, path: string) => page.evaluate(async (p) => (await fetch('/api/v1/files/content?path=' + encodeURIComponent(p))).text(), path)

async function sectionMenu(page: Page, name: string, item: string) {
  const n = await nav(page, 'Notebooks')
  await n.getByRole('link', { name, exact: true }).hover()
  await n.getByRole('button', { name: `Actions for ${name}`, exact: true }).click()
  await page.getByRole('menuitem', { name: item }).click()
}

test('notes: a section moves to another notebook, and two merge; links to pages still open', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'nsc')
  await makeUser(baseURL!, name)
  const a = await api(baseURL!, name, password)
  const home = await a.call('POST', '/notes/notebooks', { name: 'Home' })
  const work = await a.call('POST', '/notes/notebooks', { name: 'Work' })
  await a.call('POST', '/notes/notebooks', { name: 'Diary', kind: 'diary' })
  const trips = await a.call('POST', `/notes/notebooks/${home.id}/sections`, { name: 'Trips' })
  const lagos = await a.call('POST', `/notes/sections/${trips.id}/pages`, { title: 'Lagos' })
  const pack = await a.call('POST', `/notes/sections/${home.sections[0].id}/pages`, { title: 'Packing' })
  await a.call('PUT', `/notes/pages/${pack.id}`, { doc: link('Lagos', lagos.id) })
  await a.call('PUT', `/notes/pages/${lagos.id}`, { doc: link('Packing', pack.id) })
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/notes/s/${trips.id}`)
  expect(await file(page, '/Notebooks/Home/General/Packing.md')).toContain('[[Lagos]]')

  await sectionMenu(page, 'Trips', 'Move to notebook…')
  const d = page.getByRole('dialog', { name: 'Move Trips to' })
  // The other notebooks of one's own; never a diary.
  await expect(d.getByRole('option')).toHaveText(['Work'])
  await d.getByRole('option', { name: 'Work' }).click()
  await shot(page, info, 'ns1-move')
  await d.getByRole('button', { name: 'Move', exact: true }).click()
  await expect(d).toHaveCount(0)
  await expect(page).toHaveURL(new RegExp(`/notes/s/${trips.id}$`))
  const n = await nav(page, 'Notebooks')
  await expect(n.getByRole('group', { name: 'Work' }).getByRole('link')).toHaveText(['General', 'Trips'])
  await expect(n.getByRole('group', { name: 'Home' }).getByRole('link')).toHaveText(['General'])
  await shotThemes(page, info, 'ns2-moved')

  // The page's address holds, and so does each link, both ways.
  await page.goto(`/notes/p/${pack.id}`)
  await page.getByRole('textbox', { name: 'Page text' }).getByText('Lagos', { exact: true }).click()
  await expect(page).toHaveURL(new RegExp(`/notes/p/${lagos.id}`))
  await expect(page.locator('.note-where')).toHaveText('Work › Trips')
  await page.getByRole('textbox', { name: 'Page text' }).getByText('Packing', { exact: true }).click()
  await expect(page).toHaveURL(new RegExp(`/notes/p/${pack.id}`))
  expect(await file(page, '/Notebooks/Home/General/Packing.md')).toContain('[[Lagos]]')

  // Merged: its pages after those there, the section gone.
  await a.call('POST', `/notes/sections/${work.sections[0].id}/pages`, { title: 'Minutes' })
  await page.goto(`/notes/s/${trips.id}`)
  await sectionMenu(page, 'Trips', 'Merge into section…')
  const m = page.getByRole('dialog', { name: 'Merge Trips into' })
  await expect(m.getByRole('option')).toHaveCount(2)
  await m.getByRole('group', { name: 'Work' }).getByRole('option', { name: 'General' }).click()
  await shotThemes(page, info, 'ns3-merge')
  await m.getByRole('button', { name: 'Merge', exact: true }).click()
  await expect(page).toHaveURL(new RegExp(`/notes/s/${work.sections[0].id}$`))
  await expect(page.locator('.notes-pages .np-title')).toHaveText(['Minutes', 'Lagos'])
  await expect((await nav(page, 'Notebooks')).getByRole('link', { name: 'Trips', exact: true })).toHaveCount(0)
  await page.goto(`/notes/p/${pack.id}`)
  await page.getByRole('textbox', { name: 'Page text' }).getByText('Lagos', { exact: true }).click()
  await expect(page.locator('.note-where')).toHaveText('Work › General')
  await a.dispose()
  expect(policy).toEqual([])
})

test('notes: moving and merging say who gains and who loses the pages, and nothing when nobody does', async ({ page, baseURL }, info) => {
  const name = unique(info, 'nso')
  await makeUser(baseURL!, name)
  const ada = await makeUser(baseURL!, unique(info, 'nsa'), { displayName: 'Ada Section' })
  const ben = await makeUser(baseURL!, unique(info, 'nsb'), { displayName: 'Ben Notebook' })
  const a = await api(baseURL!, name, password)
  const home = await a.call('POST', '/notes/notebooks', { name: 'Home' })
  const work = await a.call('POST', '/notes/notebooks', { name: 'Work' })
  await a.call('POST', `/notes/notebooks/${home.id}/sections`, { name: 'Attic' })
  const trips = await a.call('POST', `/notes/notebooks/${home.id}/sections`, { name: 'Trips' })
  await a.call('POST', `/notes/sections/${trips.id}/pages`, { title: 'Lagos' })
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/notes/s/${trips.id}`)

  // Nothing shared: no line.
  await sectionMenu(page, 'Trips', 'Merge into section…')
  const d = page.getByRole('dialog', { name: 'Merge Trips into' })
  const note = d.getByRole('status')
  await d.getByRole('group', { name: 'Work' }).getByRole('option', { name: 'General' }).click()
  await expect(d.getByRole('button', { name: 'Merge', exact: true })).toBeEnabled()
  await expect(note).toHaveText('')
  await d.getByRole('button', { name: 'Cancel' }).click()

  // The section has a share of its own, and the other notebook another.
  await a.call('POST', '/shares', { path: '/Notebooks/Home/Trips', type: 'user', withId: ada.id, permissions: 1 })
  await a.call('POST', '/shares', { path: '/Notebooks/Work', type: 'user', withId: ben.id, permissions: 1 })
  await a.call('POST', '/shares', { path: '/Notebooks/Work', type: 'link', permissions: 1 })
  await sectionMenu(page, 'Trips', 'Merge into section…')
  await d.getByRole('group', { name: 'Home' }).getByRole('option', { name: 'Attic' }).click()
  await expect(note.locator('p')).toHaveText(['No longer shared with Ada Section'])
  await d.getByRole('group', { name: 'Work' }).getByRole('option', { name: 'General' }).click()
  await expect(note.locator('p')).toHaveText(['No longer shared with Ada Section', /^Will be shared with (Ben Notebook and anyone with its link|anyone with its link and Ben Notebook)$/])
  await shotThemes(page, info, 'ns4-shared')
  await d.getByRole('button', { name: 'Cancel' }).click()

  // Moved whole, it keeps its own share.
  await sectionMenu(page, 'Trips', 'Move to notebook…')
  const m = page.getByRole('dialog', { name: 'Move Trips to' })
  await m.getByRole('option', { name: 'Work' }).click()
  await expect(m.getByRole('status').locator('p')).toHaveText([/^Will be shared with /])
  await m.getByRole('button', { name: 'Move', exact: true }).click()
  await expect((await nav(page, 'Notebooks')).getByRole('group', { name: 'Work' }).getByRole('link')).toHaveText(['General', 'Trips'])
  expect((await a.call('GET', '/shares?path=' + encodeURIComponent('/Notebooks/Work/Trips'))).shares).toHaveLength(1)
  expect(work.id).toBeGreaterThan(0)
  await a.dispose()
})

// An end-to-end encrypted section, with keys made in the browser: moved
// into another notebook it opens there with the same keys, and the server
// holds the same sealed bytes. (Keys last until the page is loaded again,
// so the test moves about within it.)
test('notes: an end-to-end encrypted section moves whole and still opens for its owner', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const passphrase = 'correct horse battery staple', secret = 'The spare key is under the blue pot.\n'
  const go = (path: string) => page.evaluate((p) => { history.pushState(null, '', p); dispatchEvent(new PopStateEvent('popstate')) }, path)
  const name = unique(info, 'nse')
  await makeUser(baseURL!, name)
  const a = await api(baseURL!, name, password)
  const home = await a.call('POST', '/notes/notebooks', { name: 'Home' })
  await a.call('POST', '/notes/notebooks', { name: 'Work' })
  const third = await a.call('POST', '/notes/notebooks', { name: 'Third' })
  await a.call('POST', '/files/folder', { path: '/Notebooks/Home/Sealed', e2ee: true })
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/settings/encryption')
  await page.getByLabel('Passphrase', { exact: true }).fill(passphrase)
  await page.getByLabel('Passphrase again').fill(passphrase)
  await page.getByRole('button', { name: 'Set up keys' }).click()
  await expect(page.getByTestId('recovery-key')).not.toBeEmpty({ timeout: 30_000 })
  await page.getByLabel('I have kept my recovery key').check()
  await page.getByRole('button', { name: 'Done' }).click()
  await go('/files/all/Notebooks/Home/Sealed')
  await page.getByRole('button', { name: 'Turn on end-to-end encryption' }).click()
  await expect(page.getByText('Empty encrypted folder')).toBeVisible({ timeout: 30_000 })
  await page.getByLabel('Choose files to encrypt and upload').setInputFiles([{ name: 'Diary.txt', mimeType: 'text/plain', buffer: Buffer.from(secret) }])
  await expect(page.getByRole('button', { name: 'Diary.txt', exact: true })).toBeVisible({ timeout: 60_000 })

  // Every file of the notebooks as the server has it: path, size, etag.
  type Item = { path: string; name: string; isDir: boolean; size: number; etag: string }
  const files = async (dir: string): Promise<Item[]> => {
    const { children: items } = await a.call('GET', '/files/list?path=' + encodeURIComponent(dir)) as { children: Item[] }
    return (await Promise.all(items.map(async (i) => (i.isDir ? files(i.path) : [i])))).flat()
  }
  const bytes = (path: string) => page.evaluate(async (p) => {
    const b = new Uint8Array(await (await fetch('/api/v1/files/content?path=' + encodeURIComponent(p))).arrayBuffer())
    return Array.from(b, (x) => String.fromCharCode(x)).join('')
  }, path)
  const sealed = (await files('/Notebooks/Home/Sealed'))
  expect(sealed).toHaveLength(1)
  const was = await bytes(sealed[0].path)
  expect(was).not.toContain('spare key')
  expect(sealed[0].name).not.toContain('Diary')

  const id = (await a.call('GET', '/notes/notebooks')).notebooks.find((n: { id: number }) => n.id === home.id).sections.find((s: { name: string }) => s.name === 'Sealed').id
  for (const [to, book] of [[(await a.call('GET', '/notes/notebooks')).notebooks.find((n: { name: string }) => n.name === 'Work').id, 'Work'], [third.id, 'Third']] as const) {
    await a.call('POST', `/notes/sections/${id}/move`, { notebookId: to })
    // The same file, sealed as it was, and nothing beside it.
    const now = await files(`/Notebooks/${book}`)
    const inside = now.filter((f) => f.path.includes('/Sealed/'))
    expect(inside.map((f) => f.name)).toEqual([sealed[0].name])
    expect(await bytes(inside[0].path)).toBe(was)
    for (const f of now) expect(await bytes(f.path)).not.toContain('spare key')
    // It opens for its owner, with the keys they have.
    await go(`/files/all/Notebooks/${book}/Sealed`)
    await expect(page.getByRole('button', { name: 'Diary.txt', exact: true })).toBeVisible({ timeout: 30_000 })
    await shot(page, info, `ns5-sealed-${book}`)
    await page.getByRole('button', { name: 'Actions for Diary.txt' }).click()
    const [download] = await Promise.all([page.waitForEvent('download'), page.getByRole('menuitem', { name: 'Download' }).click()])
    expect(readFileSync((await download.path())!, 'utf8')).toBe(secret)
    await go('/files/all/Notebooks')
  }
  await a.dispose()
})
