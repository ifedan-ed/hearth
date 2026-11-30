// Uploading whole folders (screens/files/uploads.tsx), in Files and on
// Home: a folder dropped (nested, with an empty sub-folder: every folder
// made, the empty one too), a folder picked with the folder input, one
// row per folder with its count and Cancel or Retry, a name already there
// asked about once (Merge, Keep both, Skip), and a 2,000-file folder that
// goes up without freezing the page. "Upload a folder" shows only where
// the browser can pick one (not on the iPhone).
//
// A drop of folders cannot be made from a script with a real
// DataTransfer (its items are files only), so the drop carries a stand-in
// with the same shape as the browser's entries (webkitGetAsEntry,
// createReader, readEntries in batches of 100 as Chromium answers, file()).
// Runs at desktop and phone width and on the iPhone (WebKit).
import { mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test, type Page } from '@playwright/test'
import { api, makeUser, password, shot, signedIn, signIn, unique } from './helpers'
import { dropTree, type Tree } from './drop'

async function list(baseURL: string, login: string, path: string): Promise<{ name: string; isDir: boolean }[]> {
  const a = await api(baseURL, login, password)
  const r = await a.call('GET', `/files/list?path=${encodeURIComponent(path)}`)
  await a.dispose()
  return r.children ?? []
}

const names = async (baseURL: string, login: string, path: string) => (await list(baseURL, login, path)).map((c) => c.name).sort()

const nested: Tree = {
  name: 'Trip', files: ['notes.txt', 'plan.txt'],
  dirs: [{ name: 'Day 1', files: ['a.txt'], dirs: [{ name: 'Photos', files: ['p1.txt', 'p2.txt'], dirs: [] }] }, { name: 'Empty', files: [], dirs: [] }],
}

async function files(page: Page, name: string, folder = '/') {
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(folder === '/' ? '/files' : `/files/all${folder}`)
  await expect(page.locator('.files-main')).toBeVisible()
}

test('Files: a nested folder dropped, every folder made (the empty one too), one row for it', async ({ page, baseURL }, info) => {
  const name = unique(info, 'fd')
  await makeUser(baseURL!, name)
  await files(page, name)
  await dropTree(page, '.files-main', [nested])
  const panel = page.getByRole('region', { name: 'Transfers' })
  const trip = panel.getByRole('listitem', { name: 'Trip' })
  await expect(trip).toContainText('5 files', { timeout: 30_000 })
  // One row for the folder, never one per file.
  await expect(panel.getByRole('listitem')).toHaveCount(1)
  await shot(page, info, 'folder-upload-done')
  expect(await names(baseURL!, name, '/Trip')).toEqual(['Day 1', 'Empty', 'notes.txt', 'plan.txt'])
  expect(await names(baseURL!, name, '/Trip/Day 1/Photos')).toEqual(['p1.txt', 'p2.txt'])
  expect(await names(baseURL!, name, '/Trip/Empty')).toEqual([])

  // The same folder again: asked once; Merge puts the files into it.
  await dropTree(page, '.files-main', [{ name: 'Trip', files: ['new.txt'], dirs: [{ name: 'Day 1', files: ['b.txt'], dirs: [] }] }])
  const ask = page.getByRole('dialog', { name: 'Trip already exists' })
  await expect(ask.getByRole('button', { name: 'Merge' })).toBeVisible()
  await shot(page, info, 'folder-upload-clash')
  await ask.getByRole('button', { name: 'Merge' }).click()
  await expect.poll(() => names(baseURL!, name, '/Trip/Day 1')).toEqual(['Photos', 'a.txt', 'b.txt'])
  expect(await names(baseURL!, name, '/Trip')).toContain('new.txt')
  // Keep both: a second folder beside it.
  await dropTree(page, '.files-main', [{ name: 'Trip', files: ['x.txt'], dirs: [] }])
  await page.getByRole('dialog', { name: 'Trip already exists' }).getByRole('button', { name: 'Keep both' }).click()
  await expect.poll(() => names(baseURL!, name, '/Trip (2)')).toEqual(['x.txt'])
  // Skip: nothing.
  await dropTree(page, '.files-main', [{ name: 'Trip', files: ['y.txt'], dirs: [] }])
  await page.getByRole('dialog', { name: 'Trip already exists' }).getByRole('button', { name: 'Skip' }).click()
  await page.waitForTimeout(500)
  expect(await names(baseURL!, name, '/Trip')).not.toContain('y.txt')
})

test('Files: a folder of 2,000 files goes up as one row, and the page keeps answering', async ({ page, baseURL }, info) => {
  test.setTimeout(300_000)
  const name = unique(info, 'fb')
  await makeUser(baseURL!, name)
  await files(page, name)
  const many: Tree = { name: 'Archive', files: [], dirs: Array.from({ length: 20 }, (_, d) => ({ name: `part ${d + 1}`, files: Array.from({ length: 100 }, (_, i) => `f${i}.txt`), dirs: [] })) }
  // The main thread is watched while it goes: no frame may wait long.
  await page.evaluate(() => {
    const w = window as unknown as { longest: number }
    w.longest = 0
    let last = performance.now()
    const tick = (t: number) => { w.longest = Math.max(w.longest, t - last); last = t; requestAnimationFrame(tick) }
    requestAnimationFrame(tick)
  })
  await dropTree(page, '.files-main', [many])
  const row = page.getByRole('region', { name: 'Transfers' }).getByRole('listitem', { name: 'Archive' })
  await expect(row).toContainText(/of 2,000/, { timeout: 60_000 })
  await shot(page, info, 'folder-upload-progress')
  await expect(row).toContainText('2,000 files', { timeout: 280_000 })
  const longest = await page.evaluate(() => (window as unknown as { longest: number }).longest)
  console.log(`[${info.project.name}] 2,000 files: longest frame ${Math.round(longest)} ms`)
  expect(longest).toBeLessThan(1000)
  const parts = await list(baseURL!, name, '/Archive')
  expect(parts.length).toBe(20)
  expect((await list(baseURL!, name, '/Archive/part 20')).length).toBe(100)
})

test('Files: a folder picked with the folder input; Cancel stops a folder', async ({ page, baseURL }, info) => {
  const name = unique(info, 'fi')
  await makeUser(baseURL!, name)
  await files(page, name)
  const folderInput = page.getByLabel('Choose a folder')
  if (info.project.name === 'iphone') {
    // No folder picking on iOS: the New menu does not offer it.
    await page.locator('.app-frame').getByRole('button', { name: 'New', exact: true }).first().click()
    await expect(page.getByRole('menuitem', { name: 'Upload files' })).toBeVisible()
    await expect(page.getByRole('menuitem', { name: 'Upload folder' })).toHaveCount(0)
    return
  }
  await page.locator('.app-frame').getByRole('button', { name: 'New', exact: true }).first().click()
  await expect(page.getByRole('menuitem', { name: 'Upload folder' })).toBeVisible()
  await page.keyboard.press('Escape')
  // On disk in the test's own output folder (never /tmp: AGENTS.md).
  const dir = info.outputPath('picked')
  try {
    mkdirSync(join(dir, 'Picked', 'inner'), { recursive: true })
    writeFileSync(join(dir, 'Picked', 'one.txt'), 'one')
    writeFileSync(join(dir, 'Picked', 'inner', 'two.txt'), 'two')
    await folderInput.setInputFiles(join(dir, 'Picked'))
    await expect(page.getByRole('region', { name: 'Transfers' }).getByRole('listitem', { name: 'Picked' })).toContainText('2 files', { timeout: 30_000 })
    expect(await names(baseURL!, name, '/Picked')).toEqual(['inner', 'one.txt'])
    expect(await names(baseURL!, name, '/Picked/inner')).toEqual(['two.txt'])
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
  // Cancel: uploads held back, then the folder's row cancelled.
  await page.route('**/api/v1/files/content*', async (route) => { await new Promise((r) => setTimeout(r, 2000)); await route.continue().catch(() => {}) })
  await dropTree(page, '.files-main', [{ name: 'Slow', files: Array.from({ length: 30 }, (_, i) => `s${i}.txt`), dirs: [] }])
  const slow = page.getByRole('region', { name: 'Transfers' }).getByRole('listitem', { name: 'Slow' })
  await slow.getByRole('button', { name: 'Cancel Slow' }).click()
  await expect(slow).toContainText(/Cancelled|not uploaded/)
  await expect(slow.getByRole('button', { name: 'Retry Slow' })).toBeVisible()
  await shot(page, info, 'folder-upload-cancelled')
  await page.unroute('**/api/v1/files/content*')
  await slow.getByRole('button', { name: 'Retry Slow' }).click()
  await expect(slow).toContainText('30 files', { timeout: 60_000 })
  expect((await list(baseURL!, name, '/Slow')).length).toBe(30)
})

test('Home: a folder dropped goes to the upload folder through the same uploader', async ({ page, baseURL }, info) => {
  const name = unique(info, 'fh')
  await makeUser(baseURL!, name)
  const a = await api(baseURL!, name, password)
  await a.call('POST', '/files/folder', { path: '/Inbox' })
  await a.call('PUT', '/me/theming', { ...(await a.call('GET', '/me/theming')), homeLayout: 'files' })
  await a.call('PUT', '/me/upload-folder', { path: '/Inbox' })
  await a.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/')
  await expect(page.locator('.hm')).toBeVisible()
  // The menu offers a folder only where the browser can pick one.
  await page.locator('.hm').getByRole('button', { name: 'Upload', exact: true }).click()
  await expect(page.getByRole('menuitem', { name: 'Upload files' })).toBeVisible()
  await expect(page.getByRole('menuitem', { name: 'Upload a folder' })).toHaveCount(info.project.name === 'iphone' ? 0 : 1)
  await page.keyboard.press('Escape')
  await dropTree(page, '.hm', [nested])
  await expect(page.getByRole('region', { name: 'Transfers' }).getByRole('listitem', { name: 'Trip' })).toContainText('5 files', { timeout: 30_000 })
  await shot(page, info, 'home-folder-upload')
  expect(await names(baseURL!, name, '/Inbox/Trip')).toEqual(['Day 1', 'Empty', 'notes.txt', 'plan.txt'])
})
