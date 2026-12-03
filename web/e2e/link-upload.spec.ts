// Uploads from a link and the upload folder (internal/linkupload):
// Settings, Files' upload folder; Home's Upload menu (Upload files, a
// folder, From a link, Choose folder for one upload); Customize's folder
// row; a link downloaded by the server into the folder, with its
// progress, its Show and its notification; Files' New, From a link, a
// refusal, and a slow download followed in the transfers panel and
// stopped. The links point at a small file server this spec starts on
// 127.0.0.1 (the test server lets the fetcher reach it:
// FILES_LINK_ALLOW_PRIVATE in scripts/e2e-server.sh).
// Runs at desktop and phone width and on the iPhone (WebKit).
import { createServer, type Server } from 'node:http'
import type { AddressInfo } from 'node:net'
import { expect, test, type Page } from '@playwright/test'
import { api, gotoSettings, makeUser, password, shot, signedIn, signIn, unique } from './helpers'

const BOOK = 'The Project Gutenberg eBook of a test.\nIt was the best of times.\n'

let server: Server
let base = ''
// release lets the slow download finish (the stop test never does).
const slow: (() => void)[] = []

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
    } else {
      res.writeHead(404).end()
    }
  })
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok))
  base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`
})

test.afterAll(async () => {
  slow.forEach((f) => f())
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
  if (info.project.name !== 'desktop') expect(parseFloat(await field.evaluate((e) => getComputedStyle(e).fontSize))).toBeGreaterThanOrEqual(16)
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
  await expect(d.getByRole('status')).toContainText('not a .pdf file')
  await shot(page, info, 'link-refused')
  await d.locator('.actions').getByRole('button', { name: 'Close' }).click()

  d = await newMenu()
  await d.getByLabel('Link').fill(`${base}/slow.bin`)
  await d.getByRole('button', { name: 'Download' }).click()
  await expect(d.getByRole('status')).toContainText(/of 4\.0 MB/)
  await d.locator('.actions').getByRole('button', { name: 'Close' }).click()
  const panel = page.getByRole('region', { name: 'Transfers' })
  await expect(panel).toContainText('slow.bin')
  await shot(page, info, 'link-transfers')
  await panel.getByRole('button', { name: 'Stop slow.bin' }).click()
  await expect(panel).toContainText('Stopped')
  expect(await names(baseURL!, name, '/Docs')).not.toContain('slow.bin')
})
