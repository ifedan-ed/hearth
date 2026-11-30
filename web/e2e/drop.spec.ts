// Dragging files and folders in from the computer, everywhere that takes
// them: Files (the folder shown, its empty state, a folder's row, the
// navigation's "All files"), Home (the whole page, into the upload
// folder), a space's library; each shows an overlay naming where the drop
// goes. The drops are dispatched from a script (e2e/drop.ts: files in a
// real DataTransfer, folders through webkitGetAsEntry's shape). Phones do
// not drag, so this runs on a computer (Chromium) and on an iPad (WebKit).
// Mail's composer (needs a mail server: mail-compose.spec) and the PDF
// workspace's pages (needs the PDF engine) take drops too; they are not
// in this spec.
import { expect, test, type Page } from '@playwright/test'
import { api, makeUser, nav, password, shot, signedIn, signIn, unique } from './helpers'
import { dragOver, dropFiles, dropTree, holdDrag, stopDrag } from './drop'

// Phones do not drag (an iPad does: its own project).
test.beforeEach(({}, info) => { test.skip(info.project.name === 'phone' || info.project.name.startsWith('iphone'), 'phones do not drag') })

async function names(baseURL: string, login: string, path: string): Promise<string[]> {
  const a = await api(baseURL, login, password)
  const r = await a.call('GET', `/files/list?path=${encodeURIComponent(path)}`)
  await a.dispose()
  return ((r.children ?? []) as { name: string }[]).map((c) => c.name).sort()
}

async function enter(page: Page, name: string, at: string) {
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(at)
}

test('Files: the folder shown, a folder row and "All files" take drops, the overlay names where', async ({ page, baseURL }, info) => {
  const name = unique(info, 'dd')
  await makeUser(baseURL!, name)
  const a = await api(baseURL!, name, password)
  await a.call('POST', '/files/folder', { path: '/Work' })
  await a.call('POST', '/files/folder', { path: '/Work/Reports' })
  await a.dispose()
  await enter(page, name, '/files/all/Work')
  await expect(page.locator('.files-main .frow').filter({ hasText: 'Reports' })).toBeVisible()

  // The overlay while dragging, naming the folder shown.
  await dragOver(page, '.files-main')
  await expect(page.getByRole('status').filter({ hasText: 'Upload to Work' })).toBeVisible()
  await holdDrag(page, '.files-main')
  await shot(page, info, 'drop-files-overlay')
  await stopDrag(page)
  await expect(page.getByRole('status').filter({ hasText: 'Upload to Work' })).toHaveCount(0, { timeout: 2000 })

  // Into the folder shown.
  await dropFiles(page, '.files-main', [{ name: 'here.txt', text: 'here' }])
  await expect.poll(() => names(baseURL!, name, '/Work')).toContain('here.txt')
  // Onto a folder's row: into that folder, and the overlay says so.
  const row = page.locator('.files-main .frow').filter({ hasText: 'Reports' })
  await dragOver(page, row)
  await expect(page.getByRole('status').filter({ hasText: 'Upload to Work › Reports' })).toBeVisible()
  await dropFiles(page, row, [{ name: 'into.txt', text: 'into' }])
  await expect.poll(() => names(baseURL!, name, '/Work/Reports')).toContain('into.txt')
  // A folder dropped onto the row.
  await dropTree(page, row, [{ name: 'Q1', files: ['jan.txt'], dirs: [{ name: 'Empty', files: [], dirs: [] }] }])
  await expect.poll(() => names(baseURL!, name, '/Work/Reports/Q1')).toEqual(['Empty', 'jan.txt'])
  // "All files" in the navigation: the top of one's files.
  const place = (await nav(page, 'Files')).locator('.nav-drop')
  await dragOver(page, place)
  await expect(page.getByRole('status').filter({ hasText: 'Upload to Files' })).toBeVisible()
  await dropFiles(page, place, [{ name: 'top.txt', text: 'top' }])
  await expect.poll(() => names(baseURL!, name, '/')).toContain('top.txt')
})

test('Files: an empty folder takes a drop on its empty state', async ({ page, baseURL }, info) => {
  const name = unique(info, 'de')
  await makeUser(baseURL!, name)
  const a = await api(baseURL!, name, password)
  await a.call('POST', '/files/folder', { path: '/Blank' })
  await a.dispose()
  await enter(page, name, '/files/all/Blank')
  await expect(page.getByText('Empty folder')).toBeVisible()
  await dropTree(page, '.files-main', [{ name: 'Nested', files: ['a.txt'], dirs: [{ name: 'In', files: ['b.txt'], dirs: [] }] }])
  await expect.poll(() => names(baseURL!, name, '/Blank/Nested/In')).toEqual(['b.txt'])
})

test('Home: a drop anywhere goes to the upload folder, named by the overlay', async ({ page, baseURL }, info) => {
  const name = unique(info, 'dh')
  await makeUser(baseURL!, name)
  const a = await api(baseURL!, name, password)
  await a.call('POST', '/files/folder', { path: '/Inbox' })
  await a.call('PUT', '/me/upload-folder', { path: '/Inbox' })
  await a.dispose()
  for (const layout of ['files', 'overview', 'today']) {
    const b = await api(baseURL!, name, password)
    await b.call('PUT', '/me/theming', { ...(await b.call('GET', '/me/theming')), homeLayout: layout })
    await b.dispose()
    if (layout === 'files') await enter(page, name, '/')
    else await page.goto('/')
    await expect(page.locator(`.home-${layout} .hm`)).toBeVisible()
    await dragOver(page, '.hm')
    await expect(page.getByRole('status').filter({ hasText: 'Upload to Inbox' })).toBeVisible()
    if (layout === 'files') { await holdDrag(page, '.hm'); await shot(page, info, 'drop-home-overlay'); await stopDrag(page) }
    await dropFiles(page, '.hm', [{ name: `${layout}.txt`, text: layout }])
    await expect.poll(() => names(baseURL!, name, '/Inbox')).toContain(`${layout}.txt`)
  }
})

test('a space\'s library takes files and folders dropped on it', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'ds')
  await makeUser(baseURL!, owner, { displayName: 'Olive Owner' })
  const o = await api(baseURL!, owner, password)
  const team = await o.call('POST', '/teams', { name: unique(info, 'Docs ') })
  const space = await o.call('GET', `/space-of-team/${team.team.id}`)
  const lib = (await o.call('GET', `/spaces/${space.id}/contents`)).libraries[0].id
  await o.dispose()
  await enter(page, owner, `/spaces/${space.slug}/libraries/${lib}`)
  const files = page.getByRole('grid', { name: 'Files' })
  await expect(page.getByLabel('Files to upload')).toBeAttached()
  await dragOver(page, '.lib-drop')
  await expect(page.getByRole('status').filter({ hasText: /^Upload to / })).toBeVisible()
  await holdDrag(page, '.lib-drop')
  await shot(page, info, 'drop-library-overlay')
  await stopDrag(page)
  await dropFiles(page, '.lib-drop', [{ name: 'dropped.txt', text: 'dropped' }])
  await expect(files.getByRole('button', { name: 'dropped.txt' })).toBeVisible()
  await dropTree(page, '.lib-drop', [{ name: 'Minutes', files: ['m1.txt'], dirs: [{ name: 'Empty', files: [], dirs: [] }] }])
  await expect(files.getByRole('button', { name: 'Minutes' }).or(files.getByText('Minutes')).first()).toBeVisible()
})
