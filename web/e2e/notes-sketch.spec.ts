// A sketch drawn in by two people at once, and one whose save or load
// fails: what was drawn is in the file, or still on screen.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { inflateSync } from 'node:zlib'
import { expect, test, type Page } from '@playwright/test'
import { api, makeUser, password, signIn, signedIn, unique } from './helpers'

const sketch = (page: Page) => page.getByRole('dialog', { name: 'Sketch', exact: true })

async function ready(page: Page) {
  await expect(sketch(page).locator('canvas').first()).toBeVisible({ timeout: 30_000 })
}

// draw makes a rectangle, `across` of the canvas's width from its left.
async function draw(page: Page, across: number) {
  await sketch(page).getByTitle(/^Rectangle/).click()
  const area = (await sketch(page).locator('.sketch-canvas').boundingBox())!
  const x = area.x + area.width * across, y = area.y + area.height / 2 - 40
  await page.mouse.move(x, y)
  await page.mouse.down()
  for (let i = 1; i <= 6; i++) {
    await page.mouse.move(x + i * 8, y + i * 10)
    await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => r(null))))
  }
  await page.mouse.up()
}

const done = async (page: Page) => {
  await sketch(page).getByRole('button', { name: 'Done' }).click()
  await expect(sketch(page)).toBeHidden({ timeout: 15_000 })
}

// scene is what the sketch's file holds: it is in the picture, deflated in
// its text chunk.
async function scene(page: Page): Promise<{ elements: unknown[]; files: Record<string, unknown> }> {
  const bytes = await page.evaluate(async () => {
    const src = document.querySelector<HTMLImageElement>('.note-sketch img')!.src
    return [...new Uint8Array(await (await fetch(src, { cache: 'no-store' })).arrayBuffer())]
  })
  const png = Buffer.from(bytes)
  for (let at = 8; at < png.length;) {
    const size = png.readUInt32BE(at)
    if (png.toString('latin1', at + 4, at + 8) === 'tEXt') {
      const text = png.toString('latin1', at + 8, at + 8 + size)
      const held = JSON.parse(text.slice(text.indexOf('\0') + 1)) as { encoded: string }
      return JSON.parse(inflateSync(Buffer.from(held.encoded, 'latin1')).toString('utf8'))
    }
    at += size + 12
  }
  throw new Error('no scene in the picture')
}
const drawn = async (page: Page) => (await scene(page)).elements.length

// begin is a page with a sketch of one rectangle on it.
async function begin(page: Page, baseURL: string, who: string) {
  await makeUser(baseURL, who, { displayName: 'Dora Draws' })
  const a = await api(baseURL, who, password)
  const nb = await a.call('POST', '/notes/notebooks', { name: 'Plans' })
  const p = await a.call('POST', `/notes/sections/${nb.sections[0].id}/pages`, { title: 'Room' })
  await a.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto(`/notes/p/${p.id}`)
  await page.getByRole('button', { name: 'Sketch', exact: true }).click()
  await ready(page)
  await draw(page, 0.2)
  await done(page)
  await expect(page.locator('.note-sketch img')).toBeVisible()
  expect(await drawn(page)).toBe(1)
  await expect(page.locator('.note-status')).toHaveAttribute('data-status', 'saved', { timeout: 10_000 })
  return p.id as string
}

const edit = async (page: Page) => {
  await page.getByRole('button', { name: 'Edit sketch' }).click()
  await ready(page)
}

test('sketch: two people drawing at once keep what both drew', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const id = await begin(page, baseURL!, unique(info, 'nsk'))
  const other = await page.context().newPage()
  await other.goto(`/notes/p/${id}`)
  await edit(page)
  await edit(other)
  // The first one's save comes in while the second one's is still to go.
  await draw(page, 0.4)
  await draw(other, 0.6)
  await done(other)
  await done(page)
  await expect.poll(() => drawn(page)).toBe(3)

  // Both saves at the same moment: the later one takes the earlier in.
  await edit(page)
  await edit(other)
  await Promise.all([draw(page, 0.3), draw(other, 0.7)])
  await Promise.all([done(page), done(other)])
  await expect.poll(() => drawn(page)).toBe(5)
  await other.close()
})

test('sketch: a picture one person adds stays when the other draws', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const id = await begin(page, baseURL!, unique(info, 'nsp'))
  const other = await page.context().newPage()
  await other.goto(`/notes/p/${id}`)
  await edit(page)
  await edit(other)
  const photo = readFileSync(fileURLToPath(new URL('fixtures/bg-dark.jpg', import.meta.url))).toString('base64')
  const merged = other.waitForResponse((r) => r.request().method() === 'GET' && /excalidraw\.png/.test(r.url()))
  await sketch(page).locator('.excalidraw canvas').last().evaluate((at, data) => {
    const dt = new DataTransfer()
    dt.items.add(new File([Uint8Array.from(atob(data), (c) => c.charCodeAt(0))], 'room.jpg', { type: 'image/jpeg' }))
    const box = at.getBoundingClientRect()
    at.dispatchEvent(new DragEvent('drop', { bubbles: true, cancelable: true, dataTransfer: dt, clientX: box.x + box.width / 2, clientY: box.y + box.height / 2 }))
  }, photo)
  await merged
  await done(page)
  await expect.poll(async () => Object.keys((await scene(page)).files).length).toBe(1)
  await draw(other, 0.8)
  await done(other)
  await expect.poll(() => drawn(page)).toBe(3)
  expect(Object.keys((await scene(page)).files)).toHaveLength(1)
  await other.close()
})

test('sketch: one that could not be read is not drawn over', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  await begin(page, baseURL!, unique(info, 'nsf'))
  await page.route(/files\/content\?path=.*excalidraw/, (r) => r.fulfill({ status: 503, body: '' }))
  await page.getByRole('button', { name: 'Edit sketch' }).click()
  await expect(sketch(page).getByRole('button', { name: 'Try again' })).toBeVisible({ timeout: 30_000 })
  await expect(sketch(page).locator('canvas')).toHaveCount(0)
  await page.unroute(/files\/content\?path=.*excalidraw/)
  await sketch(page).getByRole('button', { name: 'Try again' }).click()
  await ready(page)
  await draw(page, 0.6)
  await done(page)
  await expect.poll(() => drawn(page)).toBe(2)
})

test('sketch: Done keeps it open while it cannot be saved', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  await begin(page, baseURL!, unique(info, 'nsd'))
  await edit(page)
  const put = /files\/content\?path=.*excalidraw/
  await page.route(put, (r) => r.request().method() === 'PUT' ? r.abort() : r.continue())
  await draw(page, 0.6)
  await sketch(page).getByRole('button', { name: 'Done' }).click()
  const asked = page.getByRole('dialog', { name: 'Close without saving' })
  await asked.getByRole('button', { name: 'Cancel' }).click()
  await expect(sketch(page)).toBeVisible()
  await page.unroute(put)
  await done(page)
  await expect.poll(() => drawn(page)).toBe(2)
})

test('sketch: what was drawn a moment before leaving the page is kept', async ({ page, baseURL }, info) => {
  const id = await begin(page, baseURL!, unique(info, 'skleave'))
  await edit(page)
  await draw(page, 0.5)
  const saved = page.waitForResponse((r) => r.request().method() === 'PUT' && r.url().includes('.excalidraw.png') && r.ok())
  // Another screen, as Back brings it.
  await page.evaluate(() => {
    history.pushState({ at: (history.state?.at ?? 0) + 1 }, '', '/files')
    dispatchEvent(new PopStateEvent('popstate'))
  })
  await saved
  await page.goto(`/notes/p/${id}`)
  await expect(page.locator('.note-sketch img')).toBeVisible()
  expect(await drawn(page)).toBe(2)
})
