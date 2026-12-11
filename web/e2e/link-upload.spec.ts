// Uploads from a link and the upload folder (internal/linkupload):
// Settings, Files' upload folder; Home's Upload menu (Upload files, a
// folder, From a link, Choose folder for one upload); Customize's folder
// row; the upload folder beside Home's Upload, changed there; a link
// downloaded by the server into the folder, with its progress, its Show
// and its notification; a link that goes on downloading after the page
// that started it is left, seen in Files' transfers panel on the way
// back and then in its folder; Files' New, From a link, a refusal, and a
// slow download followed in the transfers panel and stopped. The links point at a small file server this spec starts on
// 127.0.0.1 (the test server lets the fetcher reach it:
// FILES_LINK_ALLOW_PRIVATE in scripts/e2e-server.sh).
// Runs at desktop and phone width and on the iPhone (WebKit).
import { createServer, type Server } from 'node:http'
import type { AddressInfo } from 'node:net'
import { expect, test, type Page } from '@playwright/test'
import { api, gotoSettings, isPhone, makeUser, password, shot, signedIn, signIn, unique } from './helpers'

const BOOK = 'The Project Gutenberg eBook of a test.\nIt was the best of times.\n'

let server: Server
let base = ''
// release lets the slow download finish (the stop test never does).
const slow: (() => void)[] = []
// later lets /later.bin finish: until then it trickles, so the download
// keeps reporting progress while the page that started it is gone.
let later = () => {}
const LATER = 2 << 20
// held: /hold/<name> sends its first 64 KB of 2 MB and waits for its
// release here, so a test decides when each download may end.
const held = new Map<string, () => void>()
const HELD = 2 << 20
// free lets a held download end, or, not asked for yet (still waiting
// for its turn), answer whole when it comes.
const freed = new Set<string>()
const free = (name: string) => { freed.add(name); held.get(name)?.() }

test.beforeAll(async () => {
  server = createServer((req, res) => {
    const path = (req.url ?? '/').split('?')[0]
    if (path === '/book.txt') {
      res.writeHead(200, { 'Content-Type': 'text/plain; charset=utf-8', 'Content-Length': Buffer.byteLength(BOOK) })
      res.end(BOOK)
    } else if (path === '/report.pdf') {
      // A sign-in page where the PDF should be.
      res.writeHead(200, { 'Content-Type': 'text/html' })
      res.end('<!DOCTYPE html><html><body>Sign in</body></html>')
    } else if (path === '/slow.bin') {
      res.writeHead(200, { 'Content-Type': 'application/octet-stream', 'Content-Length': 4 << 20 })
      res.write(Buffer.alloc(256 << 10))
      slow.push(() => res.end(Buffer.alloc((4 << 20) - (256 << 10))))
      req.on('close', () => res.destroy())
    } else if (path === '/later.bin') {
      res.writeHead(200, { 'Content-Type': 'application/octet-stream', 'Content-Length': LATER })
      let sent = 0
      const drip = setInterval(() => { res.write(Buffer.alloc(16 << 10)); sent += 16 << 10 }, 250)
      later = () => { clearInterval(drip); res.end(Buffer.alloc(LATER - sent)) }
      req.on('close', () => { clearInterval(drip); res.destroy() })
    } else if (path.startsWith('/hold/')) {
      res.writeHead(200, { 'Content-Type': 'application/octet-stream', 'Content-Length': HELD })
      res.write(Buffer.alloc(64 << 10))
      const end = () => res.end(Buffer.alloc(HELD - (64 << 10)))
      if (freed.has(path.slice(6))) end()
      else held.set(path.slice(6), end)
      req.on('close', () => res.destroy())
    } else {
      res.writeHead(404).end()
    }
  })
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok))
  base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`
})

test.afterAll(async () => {
  slow.forEach((f) => f())
  later()
  held.forEach((f) => f())
  await new Promise((ok) => server.close(ok))
})

// someone makes an account opening Home on "Files first", with folders
// Inbox and Docs, and the upload folder given (none: the top).
async function someone(baseURL: string, name: string, folder?: string) {
  await makeUser(baseURL, name, { displayName: 'Lin Park' })
  const a = await api(baseURL, name, password)
  await a.call('POST', '/files/folder', { path: '/Inbox' })
  await a.call('POST', '/files/folder', { path: '/Docs' })
  await a.call('PUT', '/me/theming', { ...(await a.call('GET', '/me/theming')), homeLayout: 'files' })
  if (folder) await a.call('PUT', '/me/upload-folder', { path: folder })
  await a.dispose()
}

async function names(baseURL: string, login: string, folder: string): Promise<string[]> {
  const a = await api(baseURL, login, password)
  const r = await a.call('GET', `/files/list?path=${encodeURIComponent(folder)}`)
  await a.dispose()
  return ((r.children ?? []) as { name: string }[]).map((c) => c.name)
}

async function home(page: Page, name: string) {
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/')
  await expect(page.locator('.hm')).toBeVisible()
}

const uploadMenu = async (page: Page) => {
  await page.locator('.hm').getByRole('button', { name: 'Upload', exact: true }).click()
  const menu = page.getByRole('menu')
  await expect(menu.getByRole('menuitem', { name: 'From a link…' })).toBeVisible()
  return menu
}

// pickFolder walks the folder picker (which opens at the folder chosen
// now) from the top into a top-level folder and takes it.
async function pickFolder(page: Page, title: string, folder: string) {
  const d = page.getByRole('dialog', { name: title })
  await d.getByRole('navigation', { name: 'Folder' }).getByRole('button', { name: 'Files' }).click()
  await d.getByRole('button', { name: folder }).click()
  await expect(d.locator('.pick-crumbs')).toContainText(folder)
  await d.getByRole('button', { name: 'Choose' }).click()
  await expect(d).toHaveCount(0)
}

test('Settings, Files: the upload folder is chosen with the folder picker', async ({ page, baseURL }, info) => {
  const name = unique(info, 'lf')
  await someone(baseURL!, name)
  await signIn(page, name, password)
  await gotoSettings(page, 'Files')
  const row = page.locator('.upload-folder')
  await expect(row).toContainText('Files')
  await row.getByRole('button', { name: 'Change' }).click()
  await shot(page, info, 'files-settings-picker')
  await pickFolder(page, 'Upload folder', 'Inbox')
  await expect(row.locator('.upload-folder-where')).toHaveText('Inbox')
  await shot(page, info, 'files-settings')
  await page.reload()
  await expect(page.locator('.upload-folder-where')).toHaveText('Inbox')
})

test('Home: Upload is a menu; files go to the upload folder, or a folder chosen for once', async ({ page, baseURL }, info) => {
  const name = unique(info, 'lh')
  await someone(baseURL!, name, '/Inbox')
  await home(page, name)
  const menu = await uploadMenu(page)
  await expect(menu.getByRole('menuitem', { name: 'Upload files' })).toBeVisible()
  await expect(menu.getByRole('menuitem', { name: 'Choose folder…' })).toBeVisible()
  await shot(page, info, 'home-upload-menu')
  await page.keyboard.press('Escape')
  await expect(page.getByRole('menu')).toHaveCount(0)

  const files = page.locator('input[type=file]:not([webkitdirectory])')
  await files.setInputFiles({ name: 'Walked.txt', mimeType: 'text/plain', buffer: Buffer.from('walked') })
  await expect.poll(() => names(baseURL!, name, '/Inbox')).toContain('Walked.txt')

  // Choose folder: the next upload only goes to Docs.
  await (await uploadMenu(page)).getByRole('menuitem', { name: 'Choose folder…' }).click()
  await pickFolder(page, 'Upload to', 'Docs')
  await expect(page.locator('.hm-once')).toContainText('Docs')
  await shot(page, info, 'home-upload-once')
  await files.setInputFiles({ name: 'Once.txt', mimeType: 'text/plain', buffer: Buffer.from('once') })
  await expect.poll(() => names(baseURL!, name, '/Docs')).toContain('Once.txt')
  await expect(page.locator('.hm-once')).toHaveCount(0)
  await files.setInputFiles({ name: 'After.txt', mimeType: 'text/plain', buffer: Buffer.from('after') })
  await expect.poll(() => names(baseURL!, name, '/Inbox')).toContain('After.txt')

  // Customize has the same row, saved with Save.
  await page.getByRole('button', { name: 'Customize' }).click()
  const dialog = page.getByRole('dialog', { name: 'Customize' })
  await expect(dialog.locator('.upload-folder-where')).toHaveText('Inbox')
  await dialog.locator('.upload-folder').getByRole('button', { name: 'Change' }).click()
  await pickFolder(page, 'Upload folder', 'Docs')
  await expect(dialog.locator('.upload-folder-where')).toHaveText('Docs')
  await shot(page, info, 'home-customize-folder')
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(dialog).toHaveCount(0)
  const a = await api(baseURL!, name, password)
  expect((await a.call('GET', '/me/upload-folder')).path).toBe('/Docs')
  await a.dispose()
})

test('Home: From a link downloads into the upload folder in the background', async ({ page, baseURL }, info) => {
  const name = unique(info, 'll')
  await someone(baseURL!, name, '/Inbox')
  await home(page, name)
  await (await uploadMenu(page)).getByRole('menuitem', { name: 'From a link…' }).click()
  const d = page.getByRole('dialog', { name: 'From a link' })
  await expect(d.locator('.lk-where')).toHaveText('Inbox')
  const field = d.getByLabel('Link')
  // 16px on phones, as every field (AGENTS.md, "Phones").
  // Phone width, not "not Chromium's desktop": desktop Safari keeps the
  // desktop's 14px like any desktop browser.
  if (isPhone(info)) expect(parseFloat(await field.evaluate((e) => getComputedStyle(e).fontSize))).toBeGreaterThanOrEqual(16)
  await field.fill(`${base}/book.txt`)
  await shot(page, info, 'link-dialog')
  await d.getByRole('button', { name: 'Download' }).click()
  await expect(d.getByRole('status')).toContainText('Done')
  await expect(d.locator('.lk-name')).toHaveText('book.txt')
  await shot(page, info, 'link-done')
  expect(await names(baseURL!, name, '/Inbox')).toContain('book.txt')
  // The bell has it, linking to the file.
  const a = await api(baseURL!, name, password)
  const n = await a.call('GET', '/notifications')
  await a.dispose()
  expect((n.items ?? []).some((x: { subject: string }) => x.subject === 'Downloaded book.txt')).toBe(true)
  await d.getByRole('link', { name: 'Show' }).click()
  await expect(page).toHaveURL(/\/files\/all\/Inbox\?select=/)
})

test('Files: New, From a link; a refusal; a slow download in the transfers panel, stopped', async ({ page, baseURL }, info) => {
  const name = unique(info, 'ln')
  await someone(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/files/all/Docs')
  const newMenu = async () => {
    await page.locator('.app-frame').getByRole('button', { name: 'New', exact: true }).first().click()
    await page.getByRole('menuitem', { name: 'From a link…' }).click()
    return page.getByRole('dialog', { name: 'From a link' })
  }
  let d = await newMenu()
  await expect(d.locator('.lk-where')).toHaveText('Docs')
  await d.getByLabel('Link').fill(`${base}/report.pdf`)
  await d.getByRole('button', { name: 'Download' }).click()
  await expect(d.getByRole('status')).toContainText('This link opens a web page, not a file')
  await shot(page, info, 'link-refused')
  await d.locator('.actions').getByRole('button', { name: 'Close' }).click()

  d = await newMenu()
  await d.getByLabel('Link').fill(`${base}/slow.bin`)
  await d.getByRole('button', { name: 'Download' }).click()
  await expect(d.getByRole('status')).toContainText(/of 4\.0 MB/)
  await d.getByRole('button', { name: 'Continue in background' }).click()
  await expect(d).toHaveCount(0)
  const panel = page.getByRole('region', { name: 'Transfers' })
  await expect(panel).toContainText('slow.bin')
  await shot(page, info, 'link-transfers')
  // Stop asks first; only Stop download in the question cancels the job.
  await panel.getByRole('button', { name: 'Stop download slow.bin' }).click()
  const q = page.getByRole('dialog', { name: 'Stop download' })
  await expect(q).toContainText('Stop downloading slow.bin?')
  await shot(page, info, 'link-stop-question')
  await q.getByRole('button', { name: 'Stop download' }).click()
  await expect(panel).toContainText('Stopped')
  const a = await api(baseURL!, name, password)
  const ups = await a.call('GET', '/files/links')
  await a.dispose()
  expect(ups.uploads[0].state).toBe('cancelled')
  expect(await names(baseURL!, name, '/Docs')).not.toContain('slow.bin')
  expect(await names(baseURL!, name, '/')).not.toContain('slow.bin')
})

test('Home: the upload folder beside Upload; a link downloads in the background after the page is left', async ({ page, baseURL }, info) => {
  const name = unique(info, 'lb')
  await someone(baseURL!, name)
  await home(page, name)
  // Where uploads go shows beside Upload, and a press changes it with the
  // folder picker, saved as the setting (no Customize, no Settings).
  const dest = page.locator('.hm').getByRole('button', { name: 'Upload folder: Files' })
  await expect(dest).toBeVisible()
  await shot(page, info, 'home-upload-folder')
  await dest.click()
  await shot(page, info, 'home-upload-folder-picker')
  await pickFolder(page, 'Upload folder', 'Inbox')
  await expect(page.locator('.hm').getByRole('button', { name: 'Upload folder: Inbox' })).toBeVisible()
  await expect.poll(async () => {
    const a = await api(baseURL!, name, password)
    const f = await a.call('GET', '/me/upload-folder')
    await a.dispose()
    return f.path
  }).toBe('/Inbox')
  await shot(page, info, 'home-upload-folder-changed')
  // Home opened afresh shows it from its own data.
  await page.reload()
  await expect(page.locator('.hm').getByRole('button', { name: 'Upload folder: Inbox' })).toBeVisible()

  // A link into it: the dialog starts there; the server downloads it.
  await (await uploadMenu(page)).getByRole('menuitem', { name: 'From a link…' }).click()
  const d = page.getByRole('dialog', { name: 'From a link' })
  await expect(d.locator('.lk-where')).toHaveText('Inbox')
  await d.getByLabel('Link').fill(`${base}/later.bin`)
  await d.getByRole('button', { name: 'Download' }).click()
  await expect(d.getByRole('status')).toContainText(/of 2\.0 MB/)
  await shot(page, info, 'link-background-started')
  // While it runs: Continue in background and Stop download, nothing
  // called Cancel. Stop asks; Keep downloading leaves it running.
  await expect(d.getByRole('button', { name: 'Cancel' })).toHaveCount(0)
  await d.getByRole('button', { name: 'Stop download' }).click()
  const q = page.getByRole('dialog', { name: 'Stop download' })
  await q.getByRole('button', { name: 'Keep downloading' }).click()
  await expect(q).toHaveCount(0)
  await expect(d.getByRole('status')).not.toContainText('Stopp')
  await d.getByRole('button', { name: 'Continue in background' }).click()
  await expect(d).toHaveCount(0)
  // Leave the page altogether (no tab of Hearth open), then come back to
  // Files: the download is still going there, followed live.
  await page.goto('about:blank')
  await page.waitForTimeout(1500)
  await page.goto('/files/all/Inbox')
  const panel = page.getByRole('region', { name: 'Transfers' })
  await expect(panel).toContainText('later.bin')
  await expect(panel.getByRole('button', { name: 'Stop download later.bin' })).toBeVisible()
  await shot(page, info, 'link-background-followed')
  expect(await names(baseURL!, name, '/Inbox')).not.toContain('later.bin')
  // Leave again; it finishes while nobody looks, into the folder.
  await page.goto('about:blank')
  later()
  await expect.poll(() => names(baseURL!, name, '/Inbox'), { timeout: 30_000 }).toContain('later.bin')
  await page.goto('/files/all/Inbox')
  await expect(page.locator('.app-frame').getByText('later.bin', { exact: true }).first()).toBeVisible()
  await shot(page, info, 'link-background-finished')
  const a = await api(baseURL!, name, password)
  const n = await a.call('GET', '/notifications')
  const f = await a.call('GET', `/files/list?path=${encodeURIComponent('/Inbox')}`)
  await a.dispose()
  expect((n.items ?? []).some((x: { subject: string }) => x.subject === 'Downloaded later.bin')).toBe(true)
  expect(((f.children ?? []) as { name: string; size: number }[]).find((c) => c.name === 'later.bin')?.size).toBe(LATER)
})

test('Files shows a download waiting for its turn as soon as it opens, then sees it start', async ({ page, baseURL }, info) => {
  // Four downloads run at once across the server (the "links" lane):
  // three held for one person and two for another leave at least one of
  // the second's waiting, whatever else the run is downloading.
  const one = unique(info, 'lw1'), two = unique(info, 'lw2')
  await makeUser(baseURL!, one)
  await makeUser(baseURL!, two)
  const a = await api(baseURL!, one, password), b = await api(baseURL!, two, password)
  const start = (c: typeof a, name: string) => c.call('POST', '/files/links', { url: `${base}/hold/${name}`, folder: '/' })
  for (const n of ['a1', 'a2', 'a3']) await start(a, `${one}-${n}.bin`)
  await expect.poll(async () => (await a.call('GET', '/files/links')).uploads.filter((u: { state: string }) => u.state === 'running').length).toBe(3)
  for (const n of ['b1', 'b2']) await start(b, `${two}-${n}.bin`)
  await expect.poll(async () => (await b.call('GET', '/files/links')).uploads.some((u: { state: string }) => u.state === 'queued')).toBe(true)

  // A page opened now: Files' first listing carries the downloads, so
  // the waiting one is a row at once, with its Stop download.
  await signIn(page, two, password)
  await signedIn(page)
  await page.goto('/files/all')
  const panel = page.getByRole('region', { name: 'Transfers' })
  const waiting = panel.getByRole('listitem').filter({ hasText: 'Waiting' }).first()
  await expect(waiting).toBeVisible()
  await expect(waiting.getByRole('button', { name: /^Stop download / })).toBeVisible()
  await shot(page, info, 'link-waiting')

  // One of the first person's ends: a waiting one starts, and the panel
  // follows it from the stream.
  for (const n of ['a1', 'a2', 'a3']) free(`${one}-${n}.bin`)
  await expect(panel.getByRole('listitem').filter({ hasText: 'Waiting' })).toHaveCount(0, { timeout: 20_000 })
  await expect(panel).toContainText(/of 2\.0 MB/)
  await shot(page, info, 'link-waiting-started')
  for (const n of ['b1', 'b2']) free(`${two}-${n}.bin`)
  await expect.poll(async () => (await b.call('GET', '/files/links')).uploads.every((u: { state: string }) => u.state === 'done'), { timeout: 30_000 }).toBe(true)
  await a.dispose()
  await b.dispose()
})
