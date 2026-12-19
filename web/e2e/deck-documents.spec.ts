// A Deck attachment follows a Files id. The board grant can also serve
// the document when the viewer has no separate Files grant.
import { expect, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, password, signIn, signedIn, unique, watchPolicy } from './helpers'
import { makePdf } from './pdfgen'

async function setup(base: string, user: string) {
  await makeUser(base, user)
  const o = await api(base, user, password)
  const board = await o.call('POST', '/deck/boards', { title: 'Garden', color: '#31CC7C' })
  const stack = await o.call('POST', `/deck/boards/${board.id}/stacks`, { title: 'To do' })
  const card = await o.call('POST', `/deck/stacks/${stack.id}/cards`, { title: 'Order seeds' })
  return { o, board: board.id as number, attachments: `/deck/cards/${card.id}/attachments` }
}

async function openAttachments(page: Page, login: string, board: number) {
  await signIn(page, login, password)
  await signedIn(page)
  await page.goto(`/deck/board/${board}`)
  await page.getByRole('article', { name: 'Order seeds' }).click()
  const side = page.getByRole('complementary', { name: 'Card details' })
  await side.getByRole('tab', { name: 'Attachments' }).click()
  return side
}

test('Deck opens and shows the selected file after a move and a replacement at its old path', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'dkdoc')
  const { o, board, attachments } = await setup(baseURL!, owner)
  const file = await o.call('PUT', '/files/content?path=/Plan.txt', Buffer.from('Selected plan'))
  await o.call('POST', attachments, { path: '/Plan.txt', expectedFileId: file.id })
  const policy = watchPolicy(page)
  const side = await openAttachments(page, owner, board)
  const original = side.getByRole('link', { name: 'Plan.txt' })
  await expect(original).toBeVisible()
  await o.call('POST', '/files/move', { from: '/Plan.txt', to: '/Moved.txt' })
  await o.call('PUT', '/files/content?path=/Plan.txt', Buffer.from('Private replacement'))
  await o.dispose()

  const reads: URL[] = []
  page.on('request', (req) => {
    const url = new URL(req.url())
    if (url.pathname.startsWith('/api/v1/files/')) reads.push(url)
  })
  await original.click()
  const viewer = page.getByRole('dialog', { name: 'Moved.txt' })
  await expect(viewer.locator('pre')).toHaveText('Selected plan')
  await expect(viewer.getByRole('button', { name: 'Edit', exact: true })).toBeVisible()
  expect(reads.some((u) => u.pathname === '/api/v1/files/by-id/' + file.id)).toBe(true)
  expect(reads.some((u) => u.searchParams.get('path') === '/Plan.txt')).toBe(false)
  await viewer.getByRole('button', { name: 'Close', exact: true }).click()
  await expect(viewer).toBeHidden()
  await side.getByRole('button', { name: 'Show Plan.txt in Files' }).click()
  await expect.poll(() => new URL(page.url()).searchParams.get('select')).toBe(String(file.id))
  expect(policy).toEqual([])
})

test('Escape closes a linked file above a Deck card and keeps unsaved edits on Cancel', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'dkesc')
  const { o, board, attachments } = await setup(baseURL!, owner)
  const file = await o.call('PUT', '/files/content?path=/Notes.txt', Buffer.from('Order tulips'))
  await o.call('POST', attachments, { path: '/Notes.txt', expectedFileId: file.id })
  await o.dispose()
  const policy = watchPolicy(page)
  const side = await openAttachments(page, owner, board)
  const link = side.getByRole('link', { name: 'Notes.txt' })
  const reader = page.getByRole('dialog', { name: 'Notes.txt', exact: true })
  await link.click()
  await expect(reader.locator('pre')).toHaveText('Order tulips')
  await page.keyboard.press('Escape')
  await expect(reader).toHaveCount(0)
  await expect(link).toBeVisible()
  await link.click()
  await reader.getByRole('button', { name: 'Edit', exact: true }).click()
  const text = reader.getByRole('textbox', { name: 'Text' })
  await text.fill('Order crocuses')
  await reader.getByRole('button', { name: 'Close', exact: true }).focus()
  await page.keyboard.press('Escape')
  const ask = page.getByRole('dialog', { name: 'Discard changes' })
  await expect(ask).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(ask).toHaveCount(0)
  await expect(text).toHaveValue('Order crocuses')
  if (isPhone(info)) await page.goBack()
  else await page.keyboard.press('Escape')
  await ask.getByRole('button', { name: 'Discard changes' }).click()
  await expect(reader).toHaveCount(0)
  await expect(link).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(side).toHaveCount(0)
  expect(policy).toEqual([])
})

test('Deck refuses a replacement between selecting a file and attaching it', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'dkpick')
  const { o, board, attachments } = await setup(baseURL!, owner)
  await o.call('PUT', '/files/content?path=/Plan.txt', Buffer.from('Selected plan'))
  const side = await openAttachments(page, owner, board)
  await side.getByRole('button', { name: 'Attach from Files' }).click()
  const picker = page.getByRole('dialog', { name: 'Attach from Files' })
  await picker.getByRole('option', { name: 'Plan.txt' }).click()
  await o.call('POST', '/files/move', { from: '/Plan.txt', to: '/Moved.txt' })
  await o.call('PUT', '/files/content?path=/Plan.txt', Buffer.from('Private replacement'))
  await picker.getByRole('button', { name: 'Attach 1' }).click()
  await expect(picker.getByText('The selected file changed. Choose it again.')).toBeVisible()
  expect((await o.call('GET', attachments)).attachments).toEqual([])
  await o.dispose()
})

test('a Deck reader with no Files share reads text and PDF in place and can download the original', async ({ page, baseURL }, info) => {
  const reader = unique(info, 'dkread')
  const guest = await makeUser(baseURL!, reader)
  const { o, board, attachments } = await setup(baseURL!, unique(info, 'dkown'))
  await o.call('POST', `/deck/boards/${board}/acl`, { subject: { kind: 'user', id: guest.id }, edit: false, share: false, manage: false })
  const text = '<b>Shared plan</b>'
  const pdf = makePdf([{ w: 360, h: 420, lines: ['Shared plan'] }])
  for (const [name, bytes] of [['Plan.txt', Buffer.from(text)], ['Order.pdf', pdf]] as const) {
    const file = await o.call('PUT', '/files/content?path=/' + name, bytes)
    await o.call('POST', attachments, { path: '/' + name, expectedFileId: file.id })
  }
  await o.dispose()
  const policy = watchPolicy(page)
  const side = await openAttachments(page, reader, board)
  await expect(side.getByRole('button', { name: 'Save Plan.txt to Files' })).toBeVisible()
  await expect(side.getByRole('button', { name: /Show .* in Files/ })).toHaveCount(0)
  const reads: string[] = []
  page.on('request', (req) => {
    const path = new URL(req.url()).pathname
    if (path.startsWith('/api/v1/files/')) reads.push(path)
  })
  await side.getByRole('link', { name: 'Plan.txt' }).click()
  const preview = page.getByRole('dialog', { name: 'Plan.txt' })
  await expect(preview.getByRole('region', { name: 'Document text' })).toHaveText(text)
  await expect(preview.getByRole('button', { name: 'Edit' })).toHaveCount(0)
  await page.keyboard.press('Escape')
  await expect(preview).toBeHidden()

  await side.getByRole('link', { name: 'Order.pdf' }).click()
  const document = page.getByRole('dialog', { name: 'Order.pdf' })
  const canvas = document.locator('canvas[data-page="1"]')
  await expect(canvas).toBeVisible()
  await expect.poll(() => canvas.evaluate((el) => {
    if (!(el instanceof HTMLCanvasElement) || !el.width || !el.height) return false
    const pixels = el.getContext('2d')!.getImageData(0, 0, el.width, el.height).data
    let ink = 0, paper = 0
    for (let i = 0; i < pixels.length; i += 4) {
      if (pixels[i + 3] < 220) continue
      if (pixels[i] < 150) ink++
      if (pixels[i] > 235) paper++
      if (ink > 6 && paper > 1000) return true
    }
    return false
  })).toBe(true)
  const download = new URL((await document.getByRole('link', { name: 'Download' }).getAttribute('href'))!, page.url())
  expect(download.pathname).toMatch(/^\/api\/v1\/deck\/attachments\/\d+\/content$/)
  expect(download.searchParams.get('download')).toBe('true')
  const response = await page.request.get(download.href)
  expect(response.status()).toBe(200)
  expect((await response.body()).equals(pdf)).toBe(true)
  expect(reads).toEqual([])
  expect(policy).toEqual([])
})
