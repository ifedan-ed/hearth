// A file in a space's library opens as it does in Files: every kind, for
// the owner, an editor, a reader and a reader of a library under content
// approval, with what is in the file checked on the screen, not only that
// something opened. Then the edits that must land in the library, the way
// back to the list, the links that lead to a file, and a server that is
// restarting.
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import { makeEpub } from './epubgen'
import { api, hasPictures, isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { makePdf } from './pdfgen'
import { canvasOf } from './pdfpage'
import { makePng } from './png'

const fx = (name: string) => readFileSync(join(import.meta.dirname, 'fixtures', name))

type Role = 'owner' | 'editor' | 'reader' | 'approved'

// world is a team space with an owner, an editor and a reader, and a
// library in it that is not shown in Files (what the space grants is then
// all there is).
async function world(baseURL: string, info: TestInfo, library: Record<string, unknown> = {}) {
  const names = { owner: unique(info, 'so'), editor: unique(info, 'se'), reader: unique(info, 'sr') }
  await makeUser(baseURL, names.owner, { displayName: 'Olive Owner' })
  const e = await makeUser(baseURL, names.editor)
  const r = await makeUser(baseURL, names.reader)
  const o = await api(baseURL, names.owner, password)
  const team = await o.call('POST', '/teams', { name: unique(info, 'Garden ') })
  await o.call('PUT', `/teams/${team.team.id}/members/${e.id}`, { role: 'member' })
  const space = await o.call('GET', `/space-of-team/${team.team.id}`)
  const root = `/spaces/${space.id}`
  const perms = await o.call('GET', `${root}/permissions?kind=space&object=${space.id}`)
  await o.call('PUT', `${root}/permissions`, { object: { kind: 'space', id: space.id }, grants: [...perms.grants, { kind: 'user', id: r.id, level: 'read' }] })
  const lib = await o.call('POST', `${root}/libraries`, { title: 'Papers', showInFiles: false, ...library })
  const base = `${root}/libraries/${lib.id}`
  const put = (who: typeof o, name: string, data: Buffer) => who.call('PUT', `${base}/content?path=${encodeURIComponent('/' + name)}`, data)
  return { o, names, space, lib, root, base, put, url: `/spaces/${space.slug}/libraries/${lib.id}` }
}

const grid = (page: Page) => page.getByRole('grid', { name: 'Files' })
const row = (page: Page, name: string) => grid(page).getByRole('row').filter({ has: page.getByRole('button', { name, exact: true }) })
const openFile = (page: Page, name: string) => row(page, name).getByRole('button', { name, exact: true }).click()

async function visit(page: Page, who: string, url: string) {
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto(url)
  await expect(grid(page)).toBeVisible()
}

// served is a media element's file, whole, through its own address (an
// engine without the codec still has to be given the bytes).
async function served(page: Page, src: string | null, data: Buffer) {
  const r = await page.request.get(new URL(src!, page.url()).href)
  expect(r.status()).toBe(200)
  expect((await r.body()).equals(data)).toBe(true)
  // Safari plays nothing that cannot be read in ranges.
  const part = await page.request.get(new URL(src!, page.url()).href, { headers: { Range: 'bytes=4-11' } })
  expect(part.status()).toBe(206)
  expect((await part.body()).equals(data.subarray(4, 12))).toBe(true)
}

const dark = (page: Page, canvas: string) => expect.poll(() => page.evaluate((sel) => {
  const c = document.querySelector(sel)
  if (!(c instanceof HTMLCanvasElement) || !c.width) return 0
  const d = c.getContext('2d')!.getImageData(0, 0, c.width, c.height).data
  let ink = 0
  for (let i = 0; i < d.length; i += 4) if (d[i + 3] > 200 && d[i] < 120) ink++
  return ink
}, canvas), { timeout: 30_000, message: 'the page is painted' }).toBeGreaterThan(20)

type Kind = { name: string; data: Buffer; draft?: Buffer; shows: (page: Page, role: Role, k: Kind) => Promise<void> }

const dialog = (page: Page, k: { name: string }) => page.getByRole('dialog', { name: k.name, exact: true })
const back = async (page: Page) => page.getByRole('button', { name: 'Back', exact: true }).click()

// swipe drags across a picture, from and to in parts of its width.
async function swipe(page: Page, viewer: Locator, from: number, to: number) {
  await expect(viewer.locator('.pic-stage')).toHaveAttribute('data-ready', 'true')
  const box = (await viewer.locator('.pic-stage').boundingBox())!
  await page.mouse.move(box.x + box.width * from, box.y + box.height / 2)
  await page.mouse.down()
  await page.mouse.move(box.x + box.width * to, box.y + box.height / 2, { steps: 5 })
  await page.mouse.up()
}

// text is a kind shown over the list by the text viewer; editors get Edit.
const text = (name: string, words: string): Kind => ({
  name, data: Buffer.from(words), draft: Buffer.from('Not approved yet'),
  shows: async (page, role, k) => {
    const d = dialog(page, k)
    await expect(d.locator('.viewer-text')).toHaveText(words)
    await expect(d.getByRole('button', { name: 'Edit', exact: true })).toHaveCount(role === 'owner' || role === 'editor' ? 1 : 0)
    await d.getByRole('button', { name: 'Close' }).click()
  },
})

const media = (name: string, fixture: string, tag: 'video' | 'audio'): Kind => ({
  name, data: fx(fixture),
  shows: async (page, _, k) => {
    await served(page, await dialog(page, k).locator(tag).getAttribute('src'), k.data)
    await dialog(page, k).getByRole('button', { name: 'Close' }).click()
  },
})

const kinds: Kind[] = [
  {
    name: 'Planting plan 2027.md', data: Buffer.from('# Planting plan\n\n- [ ] Sow the **beans**\n'), draft: Buffer.from('# Secret draft'),
    shows: async (page, role, k) => {
      const d = dialog(page, k)
      await expect(d.getByRole('heading', { name: 'Planting plan', exact: true })).toBeVisible()
      await expect(d.locator('strong')).toHaveText('beans')
      await expect(d.getByRole('button', { name: 'Edit', exact: true })).toHaveCount(role === 'owner' || role === 'editor' ? 1 : 0)
      await d.getByRole('button', { name: 'Close' }).click()
    },
  },
  text('notes.txt', 'Bring gloves'),
  {
    // A .csv is a table.
    name: 'seeds.csv', data: Buffer.from('seed,count\nbean,40'), draft: Buffer.from('Not approved yet'),
    shows: async (page, role, k) => {
      const d = dialog(page, k)
      const table = d.getByRole('region', { name: 'Table' })
      await expect(table.getByRole('columnheader')).toHaveText(['seed', 'count'])
      await expect(table.getByRole('cell')).toHaveText(['bean', '40'])
      await expect(d.getByRole('button', { name: 'Edit', exact: true })).toHaveCount(role === 'owner' || role === 'editor' ? 1 : 0)
      await d.getByRole('button', { name: 'Close' }).click()
    },
  },
  text('water.py', 'print("water")'),
  {
    name: 'plot-1.png', data: makePng(120, 80),
    shows: async (page, _, k) => {
      const d = dialog(page, k)
      const drawn = (name: string) => expect.poll(() => page.getByRole('dialog', { name, exact: true }).locator('.pic-stage img').evaluateAll((all) =>
        all.some((i) => (i as HTMLImageElement).complete && (i as HTMLImageElement).naturalWidth > 1))).toBe(true)
      await drawn(k.name)
      if (await d.locator('.pic-count').count()) await expect(d.locator('.pic-count')).toHaveText('1 / 2')
      // A phone has no arrows over the picture: a swipe moves on.
      const next = d.getByRole('button', { name: 'Next' })
      if (await next.isVisible()) await next.click()
      else await swipe(page, d, 0.8, 0.2)
      await drawn('plot-2.png')
      const second = dialog(page, { name: 'plot-2.png' })
      const previous = second.getByRole('button', { name: 'Previous' })
      if (await previous.isVisible()) await previous.click()
      else await swipe(page, second, 0.2, 0.8)
      await drawn(k.name)
      await d.getByRole('button', { name: 'Close' }).click()
    },
  },
  media('tour.webm', 'clip.webm', 'video'),
  media('meeting.m4a', 'voice-aac.m4a', 'audio'),
  {
    name: 'Map.pdf', data: makePdf([{ w: 360, h: 420, lines: ['The garden map'] }]), draft: makePdf([{ w: 360, h: 420, lines: ['Draft'] }, { w: 360, h: 420, lines: ['Draft'] }]),
    shows: async (page, role, k) => {
      if (role === 'approved') {
        // The workspace works on the file itself; the approved version has
        // the plain viewer.
        await dark(page, '.viewer canvas[data-page="1"]')
        await expect(page.locator('.viewer canvas[data-page]')).toHaveCount(1)
        return dialog(page, k).getByRole('button', { name: 'Close' }).click()
      }
      await expect(page).toHaveURL(/\/pdf\/\d+/)
      await dark(page, canvasOf(1))
      await expect(page.locator('.pdf-badge')).toHaveCount(role === 'reader' ? 1 : 0)
      await back(page)
    },
  },
  {
    name: 'Handbook.epub', data: makeEpub('Garden handbook', [{ file: 'ch1.xhtml', title: 'Soil', body: '<h1>Soil</h1><p>Dig in the compost.</p>' }]),
    shows: async (page, role) => {
      if (role === 'approved') return details(page)
      await expect(page).toHaveURL(/\/reader\/\d+/)
      await expect(page.locator('.reader-page').first()).toContainText('Dig in the compost.', { timeout: 30_000 })
      await back(page)
    },
  },
  // Nothing in Files shows these either: their details, with Download.
  { name: 'backup.zip', data: Buffer.from('504b0506000000000000000000000000000000000000', 'hex'), shows: (page) => details(page) },
  { name: 'reading.bin', data: Buffer.from([0, 1, 2, 3]), shows: (page) => details(page) },
]

async function details(page: Page) {
  const side = page.getByRole('complementary', { name: 'File details' })
  await expect(side.getByRole('link', { name: 'Download' })).toBeVisible()
  await expect(side.getByRole('button', { name: 'Open', exact: true })).toHaveCount(0)
  await side.getByRole('button', { name: 'Close details' }).click()
}

for (const role of ['owner', 'editor', 'reader', 'approved'] as Role[]) {
  test(`every kind of file opens with its content for the ${role === 'approved' ? 'reader of approved files' : role}`, async ({ page, baseURL }, info) => {
    test.setTimeout(180_000)
    const w = await world(baseURL!, info, { contentApproval: role === 'approved' })
    for (const k of kinds) await w.put(w.o, k.name, k.data)
    await w.put(w.o, 'plot-2.png', makePng(80, 120))
    if (role === 'approved') {
      const e = await api(baseURL!, w.names.editor, password)
      for (const k of kinds) if (k.draft) expect((await w.put(e, k.name, k.draft)).approval).toBe('pending')
      await e.dispose()
    }
    await w.o.dispose()
    const policy = watchPolicy(page)
    await visit(page, w.names[role === 'approved' ? 'reader' : role], w.url)
    for (const k of kinds) {
      await test.step(k.name, async () => {
        await openFile(page, k.name)
        await k.shows(page, role, k)
        await expect(page.getByRole('dialog')).toHaveCount(0)
        await expect(grid(page)).toBeVisible()
        await expect(page).toHaveURL(w.url)
      })
    }
    // Its details, with what the library adds, are a press away on the row.
    await row(page, 'Map.pdf').getByRole('button', { name: 'Details' }).click()
    const side = page.getByRole('complementary', { name: 'File details' })
    await expect(side.getByRole('button', { name: 'Open', exact: true })).toBeVisible()
    await expect(side.getByRole('button', { name: 'Check out' })).toHaveCount(role === 'owner' || role === 'editor' ? 1 : 0)
    await shot(page, info, `spaces-open-${role}`)
    expect(policy).toEqual([])
  })
}

test('an editor writes Markdown into the library; a check-out makes it read only', async ({ page, baseURL }, info) => {
  const w = await world(baseURL!, info)
  const name = 'plan.md'
  const file = await w.put(w.o, name, Buffer.from('# Plan\n\nBeans\n'))
  await visit(page, w.names.editor, w.url)
  await openFile(page, name)
  const d = dialog(page, { name })
  await d.getByRole('button', { name: 'Edit', exact: true }).click()
  await d.getByRole('textbox', { name: 'Markdown' }).fill('# Plan\n\nBeans and peas\n')
  await d.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(d.getByRole('status').filter({ hasText: 'Saved' })).toBeVisible()
  await shot(page, info, 'spaces-open-markdown-edit')
  await d.getByRole('button', { name: 'Close' }).click()
  await openFile(page, name)
  await expect(d.getByText('Beans and peas')).toBeVisible()
  // Details after a save belong to the version saved, not to a change
  // someone else made.
  await d.getByRole('button', { name: 'Details' }).click()
  await expect(page.getByRole('complementary', { name: 'File details' }).getByRole('button', { name: 'Check out' })).toBeVisible()
  await expect(page.getByText(/The document changed/)).toHaveCount(0)
  const now = await w.o.call('GET', `${w.base}/doc?path=/${name}`)
  expect(now.id).toBe(file.id)
  expect(now.reviewEtag).not.toBe(file.reviewEtag)
  expect((await w.o.call('GET', `${w.base}/versions?path=/${name}`)).versions.length).toBeGreaterThan(0)

  await w.o.call('POST', `${w.base}/checkout`, { path: '/' + name })
  await w.o.dispose()
  await page.goto(w.url)
  await openFile(page, name)
  await expect(d.getByText('Beans and peas')).toBeVisible()
  await expect(d.getByRole('button', { name: 'Edit', exact: true })).toHaveCount(0)
})

test('closing a file, and Back, return to the same place in a long list', async ({ page, baseURL }, info) => {
  const w = await world(baseURL!, info)
  for (let i = 10; i < 60; i++) await w.put(w.o, `note ${i}.md`, Buffer.from(`# Note ${i}`))
  await w.put(w.o, 'note 45 map.pdf', makePdf([{ w: 360, h: 420, lines: ['The map'] }]))
  await w.o.dispose()
  await visit(page, w.names.reader, w.url)
  const y = () => page.evaluate(() => scrollY)
  const inPlace = async (name: string, before: number) => {
    await expect(grid(page)).toBeVisible()
    await expect.poll(async () => Math.abs(await y() - before)).toBeLessThanOrEqual(2)
    await expect(row(page, name)).toBeInViewport()
    await expect(page).toHaveURL(w.url)
  }
  for (const [name, leave] of [['note 45.md', 'close'], ['note 45.md', 'back'], ['note 45 map.pdf', 'close'], ['note 45 map.pdf', 'back']] as const) {
    await row(page, name).evaluate((el) => el.scrollIntoView({ block: 'center' }))
    // The place is kept a moment after the scroll settles (files/place.ts).
    await page.waitForTimeout(400)
    const before = await y()
    expect(before).toBeGreaterThan(200)
    await openFile(page, name)
    const over = name.endsWith('.md')
    if (over) await expect(dialog(page, { name }).getByRole('heading', { name: 'Note 45', exact: true })).toBeVisible()
    else await dark(page, canvasOf(1))
    if (leave === 'back') {
      // On a computer a viewer drawn over the page has no entry of its own.
      if (over && !isPhone(info)) await page.keyboard.press('Escape')
      else await page.goBack()
    } else if (over) await dialog(page, { name }).getByRole('button', { name: 'Close' }).click()
    else await back(page)
    await expect(page.getByRole('dialog')).toHaveCount(0)
    await inPlace(name, before)
  }
})

test('Latest files, a picture on a page and the search open the file', async ({ page, baseURL }, info) => {
  test.skip(!(await hasPictures(baseURL!)), 'needs the picture engine')
  const w = await world(baseURL!, info)
  await w.put(w.o, 'sowing dates.md', Buffer.from('# Sowing dates'))
  await w.put(w.o, 'plot.png', makePng(120, 80))
  const made = await w.o.call('POST', `${w.root}/pages`, { kind: 'page', title: 'Start', content: { blocks: [
    { id: 'l', kind: 'library', libraryId: w.lib.id, limit: 5 },
    { id: 'i', kind: 'image', libraryId: w.lib.id, path: '/plot.png', alt: 'The plot' },
  ] } })
  await w.o.call('POST', `${w.root}/pages/${made.id}/publish`, {})
  await w.o.dispose()
  await signIn(page, w.names.reader, password)
  await signedIn(page)
  const start = `/spaces/${w.space.slug}/pages/${made.id}`
  await page.goto(start)
  await page.getByRole('link', { name: 'sowing dates.md' }).click()
  await expect(dialog(page, { name: 'sowing dates.md' }).getByRole('heading', { name: 'Sowing dates', exact: true })).toBeVisible()
  await page.goto(start)
  await page.getByRole('link', { name: 'The plot' }).click()
  await expect(dialog(page, { name: 'plot.png' }).locator('.pic-stage img').first()).toBeVisible()
  await page.goto(`/spaces/${w.space.slug}/search?q=sowing`)
  await page.getByRole('link', { name: /sowing dates\.md/ }).first().click()
  await expect(dialog(page, { name: 'sowing dates.md' }).getByRole('heading', { name: 'Sowing dates', exact: true })).toBeVisible()
})

test('a restarting server is asked again, and never called a refusal', async ({ page, baseURL }, info) => {
  const w = await world(baseURL!, info)
  await w.put(w.o, 'plan.md', Buffer.from('# Plan'))
  await w.o.dispose()
  await signIn(page, w.names.reader, password)
  await signedIn(page)
  const down = { status: 503, contentType: 'application/json', body: '{"code":"unavailable","message":"Restarting"}' }
  const listing = (u: URL) => u.pathname === '/api/v1' + w.base
  await page.route(listing, (r) => r.fulfill(down), { times: 2 })
  await page.goto(w.url)
  await expect(grid(page)).toBeVisible()

  await page.route(listing, (r) => r.fulfill(down))
  await page.reload()
  const again = page.getByRole('button', { name: 'Try again' })
  await expect(again).toBeVisible({ timeout: 20_000 })
  await expect(page.getByText('cannot be opened')).toHaveCount(0)
  await shot(page, info, 'spaces-open-restarting')
  await page.unroute(listing)
  await again.click()
  await expect(grid(page)).toBeVisible()

  // The same for the file, and for the space itself.
  const file = (u: URL) => u.pathname.startsWith('/api/v1/files/by-id/')
  await page.route(file, (r) => r.fulfill(down), { times: 1 })
  await openFile(page, 'plan.md')
  await expect(dialog(page, { name: 'plan.md' }).getByRole('heading', { name: 'Plan', exact: true })).toBeVisible()
  await page.route((u) => u.pathname === '/api/v1/space-at/' + w.space.slug, (r) => r.fulfill(down), { times: 1 })
  await page.goto(w.url)
  await expect(grid(page)).toBeVisible()

  // A library that is not there is refused at once.
  await page.goto(`/spaces/${w.space.slug}/libraries/999999`)
  await expect(page.getByText(/cannot be opened|doesn't exist/)).toBeVisible()
  await expect(again).toHaveCount(0)
})
