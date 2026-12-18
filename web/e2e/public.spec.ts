// Public link pages, as a visitor without an account sees them: a password
// prompt, a shared picture, a shared folder (browse, view, zip), an
// upload-only drop folder, and a link that no longer works. Each page is
// checked for Content Security Policy and Trusted Types violations.
import { readFileSync } from 'node:fs'
import { expect, request, test, type TestInfo } from '@playwright/test'
import { makeUser, password, shot, unique, watchPolicy } from './helpers'
import { makePdf } from './pdfgen'

// owner signs in through the API and returns a small client for setting up.
async function owner(baseURL: string, info: TestInfo) {
  const name = unique(info, 'own')
  await makeUser(baseURL, name, { displayName: 'Olive Owner' })
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const res = await ctx.post('/api/v1/auth/signin', { data: { login: name, password } })
  const csrf = (await res.json()).csrf as string
  const h = { 'X-CSRF-Token': csrf }
  return {
    mkdir: (path: string) => ctx.post('/api/v1/files/folder', { data: { path }, headers: h }),
    put: (path: string, body: string | Buffer) => ctx.put(`/api/v1/files/content?path=${encodeURIComponent(path)}`, { data: body, headers: h }),
    share: async (body: Record<string, unknown>) => {
      const r = await ctx.post('/api/v1/shares', { data: { type: 'link', ...body }, headers: h })
      expect(r.status(), await r.text()).toBe(201)
      return (await r.json()) as { token: string; url: string; id: number }
    },
    list: async (path: string) => (await (await ctx.get(`/api/v1/files/list?path=${encodeURIComponent(path)}`)).json()),
    dispose: () => ctx.dispose(),
  }
}

const sunset = readFileSync(new URL('./fixtures/sunset.png', import.meta.url))

test('a PDF link with Download hidden still shows later pages', async ({ page, baseURL }, info) => {
  const o = await owner(baseURL!, info)
  await o.put('/minutes.pdf', makePdf(['First', 'Second'].map((text) => ({ w: 360, h: 420, lines: [text] }))))
  const link = await o.share({ path: '/minutes.pdf', hideDownload: true })
  await o.dispose()
  const csp = watchPolicy(page)
  await page.goto(`/s/${link.token}`)
  const second = page.locator('canvas[data-page="2"]')
  await second.scrollIntoViewIfNeeded()
  await expect(second).toHaveCSS('aspect-ratio', /360\s*\/\s*420/)
  await expect(page.getByRole('link', { name: 'Download' })).toHaveCount(0)
  expect(csp).toEqual([])
})

test('a picture behind a password', async ({ page, baseURL }, info) => {
  const o = await owner(baseURL!, info)
  await o.put('/sunset.png', sunset)
  const link = await o.share({ path: '/sunset.png', password: 'open sesame', note: 'From the beach' })
  const csp = watchPolicy(page)
  await page.goto(`/s/${link.token}`)
  await expect(page.getByRole('heading', { name: 'Password' })).toBeVisible()
  // The sign-in page's frame, with its show/hide button.
  await expect(page.locator('.sx-split-pane')).toBeVisible()
  await expect(page.locator('.sx-mark')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Show password' })).toBeVisible()
  await shot(page, info, '80-public-password')
  await page.getByLabel('Password', { exact: true }).fill('wrong')
  await page.getByRole('button', { name: 'Open' }).click()
  await expect(page.getByRole('alert')).toHaveText('Wrong password')
  await page.getByLabel('Password', { exact: true }).fill('open sesame')
  await page.getByRole('button', { name: 'Open' }).click()
  await expect(page.getByRole('heading', { name: 'sunset.png' })).toBeVisible()
  await expect(page.getByRole('img', { name: 'sunset.png' })).toBeVisible()
  await expect(page.getByText('From the beach')).toBeVisible()
  await shot(page, info, '81-public-file')
  // The password is remembered for this browser.
  await page.reload()
  await expect(page.getByRole('heading', { name: 'sunset.png' })).toBeVisible()
  const dl = page.waitForEvent('download')
  await page.getByRole('link', { name: 'Download' }).click()
  expect((await dl).suggestedFilename()).toBe('sunset.png')
  expect(csp).toEqual([])
  await o.dispose()
})

test('a shared folder', async ({ page, baseURL }, info) => {
  const o = await owner(baseURL!, info)
  await o.mkdir('/Trip')
  await o.mkdir('/Trip/Day 1')
  await o.put('/Trip/sunset.png', sunset)
  await o.put('/Trip/notes.txt', 'Leave at 8.\nBring water.')
  await o.put('/Trip/Day 1/map.txt', 'north')
  const link = await o.share({ path: '/Trip', label: 'Trip' })
  const csp = watchPolicy(page)
  await page.goto(`/s/${link.token}`)
  await expect(page.getByRole('button', { name: /notes\.txt/ })).toBeVisible()
  await expect(page.getByRole('button', { name: /sunset\.png/ })).toBeVisible()
  await shot(page, info, '82-public-folder')
  await page.getByRole('button', { name: /notes\.txt/ }).click()
  await expect(page.getByRole('dialog', { name: 'notes.txt' }).getByText('Bring water.')).toBeVisible()
  await shot(page, info, '83-public-viewer')
  await page.getByRole('button', { name: 'Close' }).click()
  await page.getByRole('button', { name: /Day 1/ }).click()
  await expect(page.getByRole('button', { name: /map\.txt/ })).toBeVisible()
  await page.getByRole('navigation', { name: 'Folder' }).getByRole('button', { name: 'Trip' }).click()
  const dl = page.waitForEvent('download')
  await page.getByRole('link', { name: 'Download all' }).click()
  expect((await dl).suggestedFilename()).toBe('Trip.zip')
  expect(csp).toEqual([])
  await o.dispose()
})

test('an upload-only drop folder', async ({ page, baseURL }, info) => {
  const o = await owner(baseURL!, info)
  await o.mkdir('/Inbox')
  await o.put('/Inbox/private.txt', 'not for visitors')
  const link = await o.share({ path: '/Inbox', permissions: 4, note: 'Send the forms here' })
  const csp = watchPolicy(page)
  await page.goto(`/s/${link.token}`)
  await expect(page.getByRole('heading', { name: 'Inbox' })).toBeVisible()
  await expect(page.getByText('private.txt')).toHaveCount(0)
  await shot(page, info, '84-public-drop')
  // A file larger than one chunk goes as the signed-in uploader sends
  // it: in chunks that each say where they lie (files/upload.ts).
  const chunks: string[] = []
  page.on('request', (r) => {
    if (r.method() === 'PUT' && r.url().includes('/uploads/')) chunks.push(new URL(r.url()).search)
  })
  const big = Buffer.alloc(21 * 1024 * 1024, 7)
  const chooser = page.waitForEvent('filechooser')
  await page.getByRole('button', { name: 'Choose files' }).click()
  await (await chooser).setFiles([
    { name: 'form.txt', mimeType: 'text/plain', buffer: Buffer.from('filled in') },
    { name: 'private.txt', mimeType: 'text/plain', buffer: Buffer.from('same name') },
    { name: 'scan.bin', mimeType: 'application/octet-stream', buffer: big },
  ])
  await expect(page.getByLabel('Uploads').getByText('Done')).toHaveCount(3, { timeout: 30_000 })
  await shot(page, info, '85-public-drop-done')
  expect(chunks.filter((q) => q.startsWith('?offset=')).length).toBeGreaterThanOrEqual(3)
  // All landed beside what was there; nothing was replaced.
  const kids = (await o.list('/Inbox')).children as { name: string; size: number }[]
  expect(kids.map((i) => i.name).sort()).toEqual(['form.txt', 'private (2).txt', 'private.txt', 'scan.bin'])
  expect(kids.find((i) => i.name === 'scan.bin')?.size).toBe(big.length)
  expect(csp).toEqual([])
  await o.dispose()
})

test('a link that no longer works', async ({ page }, info) => {
  const csp = watchPolicy(page)
  await page.goto('/s/doesnotexist1234')
  await expect(page.getByRole('heading', { name: 'Link not found' })).toBeVisible()
  await expect(page.locator('.sx-split-pane')).toBeVisible()
  await shot(page, info, '86-public-gone')
  expect(csp).toEqual([])
})
