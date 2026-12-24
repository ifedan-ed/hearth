// Opening files in Files (the run through of 2026-12-22): a .csv is a
// table with its text a press away, an archive shows what is in it, Back
// closes an open file before it leaves the folder, on a computer too, a
// folder that failed for want of a network opens when it is back, kinds
// have their colours, and a link to a folder of pictures shows pictures.
import { expect, test } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { deflateRawSync, crc32 } from 'node:zlib'
import { api, makeUser, password, shotThemes, signedIn, signIn, unique, watchPolicy } from './helpers'

const fx = (n: string) => readFileSync(new URL(`./fixtures/${n}`, import.meta.url))

// zip packs small files, so the test needs no tool.
function zip(files: Record<string, string>): Buffer {
  const parts: Buffer[] = [], dir: Buffer[] = []
  let at = 0
  for (const [name, text] of Object.entries(files)) {
    const n = Buffer.from(name), raw = Buffer.from(text), data = deflateRawSync(raw)
    const h = Buffer.alloc(26)
    h.writeUInt16LE(20, 0); h.writeUInt16LE(8, 4); h.writeUInt32LE(crc32(raw), 10); h.writeUInt32LE(data.length, 14); h.writeUInt32LE(raw.length, 18); h.writeUInt16LE(n.length, 22)
    const local = Buffer.concat([Buffer.from('PK\x03\x04', 'latin1'), h, n, data])
    const tail = Buffer.alloc(14)
    tail.writeUInt32LE(at, 10)
    dir.push(Buffer.concat([Buffer.from('PK\x01\x02\x14\x00', 'latin1'), h, tail, n]))
    parts.push(local)
    at += local.length
  }
  const d = Buffer.concat(dir), end = Buffer.alloc(18)
  end.writeUInt16LE(dir.length, 4); end.writeUInt16LE(dir.length, 6); end.writeUInt32LE(d.length, 8); end.writeUInt32LE(at, 12)
  return Buffer.concat([...parts, d, Buffer.from('PK\x05\x06', 'latin1'), end])
}

test('files open as what they are, and Back closes them first', async ({ page, baseURL, context }, info) => {
  const policy = watchPolicy(page)
  const who = unique(info, 'opn')
  await makeUser(baseURL!, who)
  const a = await api(baseURL!, who, password)
  const put = (path: string, body: Buffer, type = 'application/octet-stream') => a.raw('PUT', `/files/content?path=${encodeURIComponent(path)}`, body, type)
  for (const f of ['/Work', '/Work/Inner']) await a.call('POST', '/files/folder', { path: f })
  await put('/Work/costs.csv', Buffer.from('item,cost,note\n"Bridge, north",1200,"said ""yes"""\n' + Array.from({ length: 1500 }, (_, i) => `Item ${i},${i * 3},\n`).join('')))
  await put('/Work/old.zip', zip({ 'photos/one.txt': 'one', 'readme.txt': 'hello' }))
  await put('/Work/report.docx', fx('office/picture.docx'))
  await put('/Work/data.bin', Buffer.from([1, 2, 0, 255]))
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files/all/Work')
  const row = (name: string) => page.getByRole('link', { name, exact: true })
  await expect(row('costs.csv')).toBeVisible()
  await shotThemes(page, info, 'files-open-0-kinds')

  await row('costs.csv').click()
  const file = page.getByRole('dialog', { name: 'costs.csv' })
  const table = file.getByRole('region', { name: 'Table' })
  await expect(table.getByRole('columnheader')).toHaveText(['item', 'cost', 'note'])
  await expect(table.getByRole('row').nth(1).getByRole('cell')).toHaveText(['Bridge, north', '1200', 'said "yes"'])
  await expect(table.getByRole('row')).toHaveCount(1000)
  await expect(file.getByRole('note')).toContainText('The first 999 rows')
  await shotThemes(page, info, 'files-open-1-csv')
  await file.getByRole('button', { name: 'Table' }).click()
  await expect(file.locator('pre')).toContainText('"Bridge, north",1200')
  await file.getByRole('button', { name: 'Table' }).click()
  // Back closes the file and stays in the folder.
  await page.goBack()
  await expect(file).toHaveCount(0)
  await expect(page).toHaveURL(/\/files\/all\/Work$/)
  await expect(row('old.zip')).toBeVisible()

  await row('old.zip').click()
  const arc = page.getByRole('dialog', { name: 'old.zip' })
  // The folder is shown though the archive has no entry for it.
  await expect(arc.getByRole('listbox', { name: 'Contents' }).getByRole('option')).toHaveText([/^photos/, /one\.txt/, /readme\.txt/])
  await expect(arc.getByRole('button', { name: 'Extract all' })).toBeVisible()
  await shotThemes(page, info, 'files-open-2-zip')
  // Closed by its button, Back is the folder's own again.
  await arc.getByRole('button', { name: 'Close' }).click()
  await expect(arc).toHaveCount(0)
  await row('data.bin').click()
  await expect(page.getByRole('dialog', { name: 'data.bin' }).getByRole('button', { name: 'Download' }).last()).toBeVisible()
  await shotThemes(page, info, 'files-open-3-unknown')
  await page.goBack()
  await expect(page.getByRole('dialog', { name: 'data.bin' })).toHaveCount(0)
  await expect(page).toHaveURL(/\/files\/all\/Work$/)

  // The network gone: it says so, and opens by itself once back.
  await page.route('**/api/v1/files/list?*', (r) => r.abort())
  await row('Inner').click()
  await expect(page.getByText('Cannot open this folder')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Try again' })).toBeVisible()
  await page.unroute('**/api/v1/files/list?*')
  await context.setOffline(true)
  await context.setOffline(false)
  await expect(page.getByText('Cannot open this folder')).toHaveCount(0)
  await a.dispose()
  expect(policy, 'policy violations').toEqual([])
})

test('a link to a folder of pictures shows them as pictures', async ({ browser, baseURL }, info) => {
  const who = unique(info, 'gal')
  await makeUser(baseURL!, who)
  const a = await api(baseURL!, who, password)
  for (const f of ['/Trip', '/Trip/More']) await a.call('POST', '/files/folder', { path: f })
  for (const [name, from] of [['a.jpg', 'bg-busy.jpg'], ['b.jpg', 'bg-dark.jpg'], ['c.jpg', 'bg-light.jpg'], ['d.png', 'sunset.png'], ['More/e.png', 'photo.png']]) await a.raw('PUT', `/files/content?path=${encodeURIComponent('/Trip/' + name)}`, fx(from), 'application/octet-stream')
  await a.raw('PUT', `/files/content?path=${encodeURIComponent('/Trip/Plan.txt')}`, Buffer.from('By train.'), 'text/plain')
  const link = await a.call('POST', '/shares', { path: '/Trip', type: 'link', permissions: 1 })
  await a.dispose()
  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const page = await ctx.newPage()
  const policy = watchPolicy(page)
  await page.goto('/')
  await page.goto(`/s/${link.token}`)
  const pictures = page.getByRole('list', { name: 'Pictures' })
  await expect(pictures.getByRole('button')).toHaveCount(4)
  await expect(page.getByRole('button', { name: /Plan\.txt/ })).toBeVisible()
  await expect.poll(() => pictures.locator('img').evaluateAll((all) => all.every((i) => (i as HTMLImageElement).naturalWidth > 0))).toBe(true)
  await shotThemes(page, info, 'link-1-gallery')
  await pictures.getByRole('button', { name: 'b.jpg' }).click()
  const open = page.locator('.pub-viewer')
  await expect(open).toContainText('b.jpg')
  await open.getByRole('button', { name: 'Next' }).click()
  await expect(open).toContainText('c.jpg')
  // Back: the picture, then the folder within, then the link itself.
  await page.goBack()
  await expect(open).toHaveCount(0)
  await page.getByRole('button', { name: /^More/ }).click()
  await expect(page.getByRole('button', { name: /e\.png/ }).first()).toBeVisible()
  await page.goBack()
  await expect(pictures.getByRole('button')).toHaveCount(4)
  expect(policy, 'policy violations').toEqual([])
  await ctx.close()
})
