// Notes' ink editor (screens/notes/ink): a pen with its pressure, palm
// rejection, the highlighter, undo and redo, the stroke eraser and the one
// that cuts, the lasso (select, move, delete), a pen that lands before
// the editor has loaded, and the drawing kept as vector strokes (points
// with pressure) through a reload. At desktop, phone and iPhone (WebKit).
// Pen and touch are pointer events with pointerType, pressure and ids, as
// a stylus and a hand give them; the mouse is Playwright's own.
//
// Speed (desktop Chromium): on a drawing of 2,000 strokes, a stroke being
// drawn changes nothing in the page but its own live path, and putting it
// down adds one path and touches no other.
//
// Screenshots i1-i6 in screenshots/<project>/.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy, isIPhone } from './helpers'

type Pt = [number, number, number]

const canvas = (page: Page) => page.locator('.note-ink .ink-canvas').first()
const strokes = (page: Page) => canvas(page).getAttribute('data-strokes').then(Number)
const tools = (page: Page) => page.locator('.note-ink').first().getByRole('toolbar', { name: 'Ink' })

// pointer sends one gesture to the drawing: down at the first point,
// moves through the rest, up at the last. Points are in the drawing's own
// units, with pressure; kind is the pointer's type.
async function pointer(page: Page, kind: 'pen' | 'touch', pts: Pt[], opts: { id?: number; up?: boolean; down?: boolean } = {}) {
  await canvas(page).evaluate((el: SVGSVGElement, { kind, pts, id, up, down }) => {
    const r = el.getBoundingClientRect()
    const k = r.width / el.viewBox.baseVal.width
    const ev = (type: string, [x, y, p]: number[]) => el.dispatchEvent(new PointerEvent(type, {
      pointerType: kind, pointerId: id, isPrimary: true, pressure: type === 'pointerup' ? 0 : p, clientX: r.left + x * k, clientY: r.top + y * k,
      bubbles: true, cancelable: true, composed: true, buttons: type === 'pointerup' ? 0 : 1, width: kind === 'touch' ? 20 : 1, height: kind === 'touch' ? 20 : 1,
    }))
    if (down) ev('pointerdown', pts[0])
    for (const p of pts.slice(1)) ev('pointermove', p)
    if (up) ev('pointerup', pts[pts.length - 1])
  }, { kind, pts, id: opts.id ?? (kind === 'pen' ? 7 : 20), up: opts.up ?? true, down: opts.down ?? true })
}

// wave is a line of handwriting-like points from (x, y), with the pen's
// pressure rising and falling.
const wave = (x: number, y: number, n = 30, step = 8): Pt[] =>
  Array.from({ length: n + 1 }, (_, i) => [x + i * step, y + Math.sin(i / 3) * 14, Math.round((0.25 + 0.6 * Math.abs(Math.sin(i / 9))) * 100) / 100] as Pt)
const line = (x0: number, y0: number, x1: number, y1: number, n = 12, p = 0.6): Pt[] =>
  Array.from({ length: n + 1 }, (_, i) => [x0 + ((x1 - x0) * i) / n, y0 + ((y1 - y0) * i) / n, p] as Pt)

// newPageWithInk makes a notebook and a page through the API, opens it
// and adds a drawing with the toolbar; it waits for the ink editor.
async function newPageWithInk(page: Page, baseURL: string, login: string) {
  const a = await api(baseURL, login, password)
  const nb = await a.call('POST', '/notes/notebooks', { name: 'Sketchbook' })
  const p = await a.call('POST', `/notes/sections/${nb.sections[0].id}/pages`, { title: 'Ink' })
  await a.dispose()
  await page.goto(`/notes/p/${p.id}`)
  const ed = page.getByRole('textbox', { name: 'Page text' })
  await ed.click()
  await page.keyboard.type('Ward round, drawn by hand:')
  await page.keyboard.press('Enter')
  await page.getByRole('button', { name: 'Ink (draw with a pen)' }).click()
  await ready(page)
  return p.id as number
}

// ready waits for the ink editor to have replaced the plain drawing.
async function ready(page: Page) {
  await expect(canvas(page)).toHaveClass(/tool-/, { timeout: 15_000 })
}

// inkFile reads the drawing's file as the page links it: its text and
// its strokes as kept.
async function inkFile(page: Page) {
  return page.evaluate(async () => {
    const md = await (await fetch('/api/v1/files/content?path=' + encodeURIComponent('/Notebooks/Sketchbook/General/Ink.md'))).text()
    const m = /\]\(\.\.\/_resources\/([0-9a-f]{8}-ink\.ink\.svg)\)/.exec(md)
    if (!m) return null
    const path = '/Notebooks/Sketchbook/_resources/' + m[1]
    const text = await (await fetch('/api/v1/files/content?path=' + encodeURIComponent(path), { cache: 'no-store' })).text()
    const meta = JSON.parse(/<metadata id="hearth-ink">([\s\S]*?)<\/metadata>/.exec(text)![1])
    return { path, text, meta: meta as { w: number; h: number; strokes: { id: string; c: string; s: number; p: number[][]; hl?: boolean }[] } }
  })
}

async function pick(page: Page, name: string) {
  await tools(page).getByRole('button', { name, exact: true }).click()
}

test('notes ink: pen, palm, highlighter, undo, erasers, lasso, kept as strokes', async ({ page, baseURL }, info: TestInfo) => {
  test.setTimeout(180_000)
  const policy = watchPolicy(page)
  const login = unique(info, 'ink')
  await makeUser(baseURL!, login)
  await signIn(page, login, password)
  await signedIn(page)
  await page.evaluate(() => localStorage.removeItem('hearth.notes.ink'))
  const id = await newPageWithInk(page, baseURL!, login)
  await expect(page.locator('.note-ink')).toBeVisible()

  // Draw on: a finger draws while no pen has been used. A pen landing
  // while that finger stroke is under way shows it was a palm: the hand's
  // stroke goes and the pen's stays.
  await tools(page).getByRole('button', { name: 'Draw', exact: true }).click()
  await pointer(page, 'touch', line(40, 200, 200, 210), { up: false })
  await pointer(page, 'pen', wave(30, 60), { id: 7 })
  await pointer(page, 'touch', line(200, 210, 220, 210), { down: false })
  await expect.poll(() => strokes(page)).toBe(1)
  // From now on a finger never draws, in Draw or not.
  await pointer(page, 'touch', line(40, 150, 300, 160))
  await page.waitForTimeout(100)
  expect(await strokes(page)).toBe(1)
  await expect(tools(page).getByRole('button', { name: 'Drawing', exact: true })).toHaveAttribute('aria-pressed', 'true')

  // A second pen line in red, thick; a highlighter over the first.
  await tools(page).getByRole('button', { name: 'Red', exact: true }).click()
  await tools(page).getByRole('button', { name: 'Thick', exact: true }).click()
  await pointer(page, 'pen', wave(30, 140, 24, 10))
  await pick(page, 'Highlighter')
  await pointer(page, 'pen', line(20, 60, 270, 60, 20, 0.5))
  await expect.poll(() => strokes(page)).toBe(3)
  expect(await canvas(page).locator('path[data-id][fill="#c90000"]').count()).toBe(1)
  expect(await canvas(page).locator('path[data-id][fill-opacity="0.35"]').count()).toBe(1)
  await shot(page, info, 'i1-pen-highlighter')

  // Undo and redo.
  await tools(page).getByRole('button', { name: 'Undo' }).click()
  await expect.poll(() => strokes(page)).toBe(2)
  await tools(page).getByRole('button', { name: 'Redo' }).click()
  await expect.poll(() => strokes(page)).toBe(3)

  // The stroke eraser takes the red line whole.
  await pick(page, 'Eraser')
  await tools(page).getByRole('button', { name: 'Whole strokes' }).click()
  await pointer(page, 'pen', line(100, 110, 100, 170, 8))
  await expect.poll(() => strokes(page)).toBe(2)
  expect(await canvas(page).locator('path[data-id][fill="#c90000"]').count()).toBe(0)
  // The cutting eraser splits the first line in two (and the
  // highlighter over it).
  await tools(page).getByRole('button', { name: 'Part' }).click()
  await pointer(page, 'pen', line(150, 30, 150, 90, 8))
  await expect.poll(() => strokes(page)).toBe(4)
  await shot(page, info, 'i2-erased')
  await tools(page).getByRole('button', { name: 'Undo' }).click()
  await expect.poll(() => strokes(page)).toBe(2)
  await tools(page).getByRole('button', { name: 'Redo' }).click()
  await expect.poll(() => strokes(page)).toBe(4)

  // The lasso: a loop round the left half's strokes takes them; dragged,
  // they move; Delete takes them away and Undo brings them back.
  await pick(page, 'Lasso')
  await pointer(page, 'pen', [[5, 20, 0.5], [135, 20, 0.5], [135, 100, 0.5], [5, 100, 0.5], [5, 22, 0.5]])
  const sel = canvas(page).locator('.ink-sel')
  await expect(sel.locator('.ink-sel-box')).toBeVisible()
  const picked = await sel.locator('path[data-id]').count()
  expect(picked).toBe(2)
  const before = (await sel.boundingBox())!
  const k = await canvas(page).evaluate((el: SVGSVGElement) => el.getBoundingClientRect().width / el.viewBox.baseVal.width)
  await pointer(page, 'pen', line(60, 60, 120, 100, 10))
  await expect.poll(async () => Math.round(((await sel.boundingBox())!.x - before.x) / k)).toBe(60)
  expect(Math.round(((await sel.boundingBox())!.y - before.y) / k)).toBe(40)
  expect(await strokes(page)).toBe(4)
  await shot(page, info, 'i3-lasso')
  await tools(page).getByRole('button', { name: 'Delete' }).click()
  await expect.poll(() => strokes(page)).toBe(2)
  await tools(page).getByRole('button', { name: 'Undo' }).click()
  await expect.poll(() => strokes(page)).toBe(4)

  // A mouse draws in Draw (not on an iPhone, which has none: WebKit's
  // phone emulation turns the mouse into touches; the iphone project and
  // E2E_WEBKIT's iphone-webkit alike).
  await pick(page, 'Pen')
  const mouse = !isIPhone(info)
  const total = mouse ? 5 : 4
  if (mouse) {
    const box = (await canvas(page).boundingBox())!
    await page.mouse.move(box.x + 40, box.y + 230)
    await page.mouse.down()
    for (let i = 1; i <= 12; i++) await page.mouse.move(box.x + 40 + i * 14, box.y + 230 + (i % 3) * 5)
    await page.mouse.up()
  }
  await expect.poll(() => strokes(page)).toBe(total)

  // Saved as vector strokes: every point x, y and pressure, the pen's
  // pressure as drawn, the mouse's 0.5, an outline path per stroke.
  await expect.poll(async () => (await inkFile(page))?.meta.strokes.length ?? 0, { timeout: 15_000 }).toBe(total)
  const file = (await inkFile(page))!
  for (const s of file.meta.strokes) for (const p of s.p) expect(p.length).toBe(3)
  const pressures = file.meta.strokes.flatMap((s) => s.p.map((p) => p[2]))
  expect(new Set(pressures).size).toBeGreaterThan(5)
  // Only the mouse's stroke has no pressure (a pen at 0.5 is kept as 0.51).
  expect(file.meta.strokes.filter((s) => s.p.every((p) => p[2] === 0.5))).toHaveLength(mouse ? 1 : 0)
  expect((file.text.match(/<path /g) ?? []).length).toBe(total)

  // After a reload the drawing is the same strokes.
  await page.goto(`/notes/p/${id}`)
  await ready(page)
  await expect.poll(() => strokes(page)).toBe(total)
  await page.locator('.note-ink').first().scrollIntoViewIfNeeded()
  await shot(page, info, 'i4-reloaded')
  expect(policy).toEqual([])
})

test('notes ink: a pen before the editor has loaded is not lost', async ({ page, baseURL }, info: TestInfo) => {
  test.skip(isPhone(info), 'the same code at every size')
  const login = unique(info, 'inkl')
  await makeUser(baseURL!, login)
  await signIn(page, login, password)
  await signedIn(page)
  const id = await newPageWithInk(page, baseURL!, login)
  // Opened again with the editor's chunk held back: the plain drawing
  // takes the pen, and the editor carries the stroke on when it comes.
  let release: () => void = () => {}
  const held = new Promise<void>((r) => { release = r })
  await page.route(/\/assets\/InkEditor-[\w-]+\.js$/, async (route) => {
    await held
    await route.continue()
  })
  await page.goto(`/notes/p/${id}`)
  await expect(canvas(page)).toBeVisible()
  await expect(canvas(page)).not.toHaveClass(/tool-/)
  await expect(page.locator('.ink-loading')).toHaveCount(0)
  await pointer(page, 'pen', wave(30, 60), { up: false })
  release()
  await ready(page)
  await pointer(page, 'pen', wave(270, 60, 10), { down: false })
  await expect.poll(() => strokes(page)).toBe(1)
  const n = await canvas(page).evaluate((el) => (el.querySelector('path[data-id]')?.getAttribute('d') ?? '').length)
  expect(n).toBeGreaterThan(200)
})

test('notes ink: drawing on a drawing of 2,000 strokes touches only the live stroke', async ({ page, baseURL }, info: TestInfo) => {
  test.skip(isPhone(info) || info.project.name !== 'desktop', 'measured once, in Chromium at desktop size')
  test.setTimeout(120_000)
  const login = unique(info, 'inks')
  await makeUser(baseURL!, login)
  await signIn(page, login, password)
  await signedIn(page)
  const id = await newPageWithInk(page, baseURL!, login)
  await expect.poll(async () => (await inkFile(page))?.path ?? '', { timeout: 15_000 }).not.toBe('')
  const { path } = (await inkFile(page))!
  // 2,000 strokes of 40 points each, as a page of handwriting.
  const big = { v: 1, w: 744, h: 2000, strokes: Array.from({ length: 2000 }, (_, i) => ({
    id: i.toString(16).padStart(12, '0'), c: '#1d1d1f', s: 3,
    p: Array.from({ length: 40 }, (_, j) => [10 + (i % 20) * 36 + j * 0.8, 10 + Math.floor(i / 20) * 20 + Math.sin(j / 3) * 6, 0.4 + (j % 5) / 10]),
  })) }
  const a = await api(baseURL!, login, password)
  await a.raw('PUT', `/files/content?path=${encodeURIComponent(path)}&overwrite=true`,
    Buffer.from(`<svg xmlns="http://www.w3.org/2000/svg" width="744" height="2000" viewBox="0 0 744 2000"><metadata id="hearth-ink">${JSON.stringify(big)}</metadata></svg>`), 'image/svg+xml')
  await a.dispose()
  await page.goto(`/notes/p/${id}`)
  await ready(page)
  await expect.poll(() => strokes(page)).toBe(2000)

  // Count what changes in the drawing while a pen stroke of 120 moves is
  // drawn, a frame after each move, and when it is put down.
  const counts = await canvas(page).evaluate(async (el: SVGSVGElement) => {
    const r = el.getBoundingClientRect()
    const k = r.width / el.viewBox.baseVal.width
    const live = el.querySelector('.ink-live')!
    const other: string[] = []
    let liveChanges = 0
    const frames: number[] = []
    const watch = new MutationObserver((rs) => {
      for (const m of rs) {
        if (m.target === live) liveChanges++
        else other.push(`${m.type} ${(m.target as Element).tagName} ${m.attributeName ?? ''}`)
      }
    })
    const ev = (type: string, i: number) => el.dispatchEvent(new PointerEvent(type, {
      pointerType: 'pen', pointerId: 3, pressure: 0.5 + (i % 7) / 20, clientX: r.left + (40 + i * 5) * k, clientY: r.top + (100 + Math.sin(i / 4) * 30) * k,
      bubbles: true, cancelable: true, buttons: type === 'pointerup' ? 0 : 1,
    }))
    const frame = () => new Promise<number>((res) => requestAnimationFrame(res))
    ev('pointerdown', 0)
    await frame()
    watch.observe(el, { subtree: true, attributes: true, childList: true })
    let last = await frame()
    for (let i = 1; i <= 120; i++) {
      ev('pointermove', i)
      const t = await frame()
      frames.push(t - last)
      last = t
    }
    await new Promise((res) => setTimeout(res, 50))
    const during = other.length
    other.length = 0
    ev('pointerup', 120)
    await frame()
    await frame()
    watch.disconnect()
    const added = other.filter((o) => o.startsWith('childList')).length
    const touched = other.filter((o) => o.startsWith('attributes') && !o.includes('data-strokes')).length
    frames.sort((x, y) => x - y)
    return { during, liveChanges, added, touched, median: frames[frames.length >> 1], p95: frames[Math.floor(frames.length * 0.95)] }
  })
  console.log(`ink on 2,000 strokes: ${counts.liveChanges} live redraws, frame median ${counts.median.toFixed(1)} ms, p95 ${counts.p95.toFixed(1)} ms`)
  expect(counts.during, 'nothing but the live stroke changes while drawing').toBe(0)
  expect(counts.liveChanges).toBeGreaterThanOrEqual(100)
  expect(counts.added, 'putting the stroke down adds its one path').toBeLessThanOrEqual(2)
  expect(counts.touched, 'and touches no other').toBeLessThanOrEqual(1)
  await expect.poll(() => strokes(page)).toBe(2001)
})
