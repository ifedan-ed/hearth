// Notes at every width: a page with text, a table, a picture, a pen
// drawing and an imported OneNote drawing, looked at from 320 to 2560 px
// wide, resized live with the page open, the navigation open and closed,
// rotated, in Full width, and on WebKit's iPad and iPhone. What must hold
// at every size (docs/design.md, "Notes"):
// - a drawing is drawn at its own size whenever the column has room for
//   it and scaled down evenly when it has not: a stroke stays on the same
//   spot of its drawing, the drawing stays at the text's left edge and
//   the same distance below the text above it, and it is never blown up;
// - nothing scrolls sideways, and the page list and the page never
//   overlap;
// - the toolbar is one row below 1024 px, two at most above.
// Screenshots w*.
import { fileURLToPath } from 'node:url'
import { devices, expect, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, nav, openApp, password, shot, signIn, signedIn, unique } from './helpers'

const sample = (name: string) => fileURLToPath(new URL(`../../internal/notes/importer/testdata/${name}`, import.meta.url))
const editor = (page: Page) => page.getByRole('textbox', { name: 'Page text' })

// Geometry is what the page's layout looks like now, in CSS pixels.
type Geometry = Awaited<ReturnType<typeof geometry>>

// geometry reads where things are: the first drawing (its size, its
// stroke's box in the drawing's own units, its place beside the text
// before it), the sheet, the list and the toolbar.
async function geometry(page: Page, which = 0) {
  return page.evaluate((which) => {
    const ink = document.querySelectorAll<SVGSVGElement>('.ink-canvas')[which]
    const box = ink.getBoundingClientRect()
    const w = ink.viewBox.baseVal.width
    const k = box.width / w
    // An empty drawing has no stroke yet.
    const path = ink.querySelector('path')?.getBoundingClientRect() ?? new DOMRect(box.left, box.top, 0, 0)
    // The block as the editor holds it (Tiptap wraps a node view).
    let block = ink.closest('.note-ink')!
    while (block.parentElement && !block.parentElement.classList.contains('ProseMirror')) block = block.parentElement
    const before = block.previousElementSibling?.getBoundingClientRect()
    const column = (document.querySelector('.note-body') as HTMLElement).getBoundingClientRect()
    const list = document.querySelector('.notes-list')!.getBoundingClientRect()
    const pane = document.querySelector('.notes-page')!.getBoundingClientRect()
    const toolbar = document.querySelector('.note-toolbar')?.getBoundingClientRect()
    const sheet = document.querySelector('.note-sheet')!.getBoundingClientRect()
    const doc = document.scrollingElement!
    return {
      vw: innerWidth, w, k, shown: box.width, column: column.width,
      // The stroke in the drawing's units: the same at every size.
      stroke: [(path.left - box.left) / k, (path.top - box.top) / k, path.width / k, path.height / k],
      // The drawing against the text: its left edge and the gap above it.
      leftOfText: box.left - column.left,
      // Measured to the drawing's block, not its canvas: the tools above
      // the canvas are 44 px tall on a touch screen (docs/design.md, Phone).
      gapAbove: before ? ink.closest('.note-ink')!.getBoundingClientRect().top - before.bottom : null,
      sheet: sheet.width, pane: pane.width,
      overlap: list.width > 0 && pane.width > 0 && list.right > pane.left + 0.5,
      sideways: doc.scrollWidth > doc.clientWidth,
      toolbarRows: toolbar ? Math.round((toolbar.height - 8) / 40) : 0,
    }
  }, which)
}

// holds checks a layout against the first one seen (the same drawing).
function holds(g: Geometry, first: Geometry, label: string) {
  expect(g.sideways, `${label}: sideways scroll`).toBe(false)
  expect(g.overlap, `${label}: list over page`).toBe(false)
  // One row on phones and tablets, two at most on a desktop.
  expect(g.toolbarRows, `${label}: toolbar rows`).toBeLessThanOrEqual(g.vw < 1024 ? 1 : 2)
  // Its own size when there is room, smaller only when there is not.
  expect(g.shown, `${label}: drawn size`).toBeCloseTo(Math.min(g.w, g.column), 0)
  expect(g.k, `${label}: never blown up`).toBeLessThanOrEqual(1.001)
  for (let i = 0; i < 4; i++) expect(Math.abs(g.stroke[i] - first.stroke[i]), `${label}: stroke ${i}`).toBeLessThan(2)
  expect(Math.abs(g.leftOfText), `${label}: drawing at the text's edge`).toBeLessThan(2)
  if (first.gapAbove !== null) expect(Math.abs(g.gapAbove! - first.gapAbove), `${label}: gap above`).toBeLessThan(2)
}

// pen draws a wave with a pen's pointer events across the drawing, at
// points given in its own units.
async function pen(page: Page, which = 0) {
  await page.locator('.ink-canvas').nth(which).evaluate((el: SVGSVGElement) => {
    const r = el.getBoundingClientRect()
    const k = r.width / el.viewBox.baseVal.width
    const ev = (type: string, x: number, y: number) => el.dispatchEvent(new PointerEvent(type, {
      pointerType: 'pen', pointerId: 7, pressure: 0.5, clientX: r.left + x * k, clientY: r.top + y * k, bubbles: true, cancelable: true, buttons: type === 'pointerup' ? 0 : 1,
    }))
    ev('pointerdown', 30, 60)
    for (let i = 1; i <= 30; i++) ev('pointermove', 30 + i * 9, 60 + Math.sin(i / 3) * 30)
    ev('pointerup', 300, 60)
  })
}

// pageWithInk makes a notebook and a page with paragraphs, a drawing (a
// stroke drawn with a pen), a table and more text, saved; it returns the
// page's address.
async function pageWithInk(page: Page) {
  await (await nav(page, 'Notebooks')).getByRole('button', { name: 'New notebook' }).click()
  const d = page.getByRole('dialog', { name: 'New notebook' })
  await d.getByLabel('Name').fill('Wards')
  await d.getByRole('button', { name: 'Create' }).click()
  await page.getByRole('region', { name: 'Pages' }).getByRole('button', { name: 'New page' }).first().click()
  await page.getByLabel('Page title').fill('Rounds')
  await page.getByLabel('Page title').press('Enter')
  for (let i = 1; i <= 2; i++) {
    await page.keyboard.type(`Bed ${i}: febrile with a widespread maculopapular rash, conjunctivitis and coryza; measles suspected, the family counselled and the ward told.`)
    await page.keyboard.press('Enter')
  }
  await page.getByRole('button', { name: 'Ink (draw with a pen)' }).click()
  await expect(page.locator('.ink-canvas')).toHaveAttribute('data-strokes', '0')
  await expect(page.locator('.ink-canvas')).toHaveClass(/tool-/, { timeout: 15_000 })
  await pen(page)
  await expect(page.locator('.ink-canvas')).toHaveAttribute('data-strokes', '1')
  // The pen turned Draw on; off again, as the rest expects.
  await page.locator('.note-ink').getByRole('button', { name: 'Draw', exact: true }).click()
  await editor(page).click()
  await page.keyboard.press('Control+End')
  await page.keyboard.type('Plan below.')
  await page.keyboard.press('Enter')
  await page.getByRole('button', { name: 'Table' }).click()
  await page.keyboard.type('Drug')
  await expect(page.locator('.note-status')).toHaveAttribute('data-status', 'saved', { timeout: 10_000 })
  // The drawing's file is written half a second after the pen lifts.
  await page.waitForTimeout(1500)
  return new URL(page.url()).pathname
}

const widths = [320, 360, 390, 430, 600, 768, 820, 1023, 1024, 1180, 1280, 1366, 1440, 1680, 1920, 2560]

test('notes: drawings keep their size and place at every width', async ({ page, baseURL, playwright }, info: TestInfo) => {
  test.skip(isPhone(info), 'one run covers every width, phones included')
  test.setTimeout(300_000)
  const name = unique(info, 'nw')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await openApp(page, 'Notes')
  const url = await pageWithInk(page)
  const first = await geometry(page)
  // A new drawing is as wide as the column it went into.
  expect(first.w).toBeCloseTo(first.column, -1)
  expect(first.k).toBeCloseTo(1, 2)

  // Live resizing, down and up again, with the page open.
  for (const w of [...widths, ...[...widths].reverse()]) {
    await page.setViewportSize({ width: w, height: 900 })
    await page.waitForTimeout(150)
    holds(await geometry(page), first, `${w} px`)
  }
  for (const w of [1024, 1440, 1920, 2560]) {
    await page.setViewportSize({ width: w, height: 900 })
    await shot(page, info, `w1-${w}`)
  }
  // Dark: the default ink colour turns light with the text.
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.setViewportSize({ width: 1440, height: 900 })
  holds(await geometry(page), first, 'dark')
  await shot(page, info, 'w1-1440-dark')
  await page.emulateMedia({ colorScheme: 'light' })

  // The navigation closed and opened again at the breakpoint and wide.
  for (const w of [1024, 1440]) {
    await page.setViewportSize({ width: w, height: 900 })
    await page.getByRole('button', { name: 'Close navigation' }).first().click()
    await expect(page.getByRole('navigation', { name: 'Notebooks', exact: true })).toBeHidden()
    holds(await geometry(page), first, `${w} px, navigation closed`)
    await shot(page, info, `w2-${w}-nav-closed`)
    await page.getByRole('button', { name: 'Open navigation' }).first().click()
    holds(await geometry(page), first, `${w} px, navigation open`)
  }

  // Full width: the sheet fills the pane; the drawing keeps its size.
  await page.setViewportSize({ width: 1920, height: 900 })
  expect((await geometry(page)).sheet).toBeLessThanOrEqual(860)
  await page.getByRole('button', { name: 'Page actions' }).click()
  await page.getByRole('menuitemcheckbox', { name: 'Full width' }).click()
  const full = await geometry(page)
  expect(full.sheet).toBeGreaterThan(full.pane - 60)
  holds(full, first, 'full width')
  // A drawing started in full width is as wide as the wide column, and
  // Draw on a narrower drawing gives the pen the whole column.
  await editor(page).click()
  await page.keyboard.press('Control+End')
  await page.getByRole('button', { name: 'Ink (draw with a pen)' }).click()
  await expect(page.locator('.ink-canvas')).toHaveCount(2)
  await expect.poll(async () => (await geometry(page, 1)).shown).toBeGreaterThan(1000)
  await shot(page, info, 'w3-full-width')
  await page.getByRole('button', { name: 'Page actions' }).click()
  await expect(page.getByRole('menuitemcheckbox', { name: 'Full width' })).toHaveAttribute('aria-checked', 'true')
  await page.screenshot({ path: `screenshots/${info.project.name}/w3b-menu.png` })
  await page.getByRole('menuitemcheckbox', { name: 'Full width' }).click()
  holds(await geometry(page), first, 'normal width again')
  const ink = page.locator('.note-ink').first()
  await ink.hover()
  await ink.getByRole('button', { name: 'Draw', exact: true }).click()
  const drawing = await geometry(page)
  expect(drawing.shown).toBeCloseTo(drawing.column, 0)
  for (let i = 0; i < 4; i++) expect(Math.abs(drawing.stroke[i] - first.stroke[i])).toBeLessThan(2)
  await ink.getByRole('button', { name: 'Draw', exact: true }).click()

  // An imported OneNote drawing (343 px wide) at its own size: never
  // stretched to the column, smaller only on a phone.
  await page.setViewportSize({ width: 1440, height: 900 })
  await (await nav(page, 'Notebooks')).getByRole('button', { name: 'Import notes' }).click()
  const d = page.getByRole('dialog', { name: 'Import notes' })
  await d.getByLabel('From').selectOption('onenote')
  await d.getByLabel('Export file').setInputFiles(sample('onenote/joplin-test.onepkg'))
  await d.getByLabel('Notebook name').fill('Export')
  await d.getByRole('button', { name: 'Import' }).click()
  await expect(d.getByRole('status')).toContainText('Imported')
  await d.getByRole('button', { name: 'Done' }).click()
  const book = (await nav(page, 'Notebooks')).locator('.note-book').filter({ hasText: 'Export' })
  await book.getByRole('link', { name: 'Tést!', exact: true }).click()
  await page.getByRole('region', { name: 'Pages' }).getByRole('link', { name: /Testing/ }).click()
  await editor(page).getByRole('link', { name: 'Page 2' }).click()
  await expect(page.locator('.ink-canvas path').first()).toBeVisible()
  const imported = await geometry(page)
  expect(imported.w).toBeLessThan(400)
  for (const w of [390, 1023, 1024, 1440, 2560]) {
    await page.setViewportSize({ width: w, height: 900 })
    await page.waitForTimeout(150)
    holds(await geometry(page), imported, `imported, ${w} px`)
  }
  await page.setViewportSize({ width: 1440, height: 900 })
  await shot(page, info, 'w4-imported')

  // WebKit: iPad and iPhone, both ways round, rotated with the page open.
  const cookies = await page.context().cookies()
  const webkit = await playwright.webkit.launch().catch(() => null)
  test.skip(!webkit, 'WebKit is not installed for Playwright')
  try {
    for (const device of ['iPad Pro 11', 'iPad Mini', 'iPhone 15', 'iPhone SE']) await onDevice(webkit!, device, baseURL!, url, cookies, first, info)
  } finally {
    await webkit!.close()
  }
})

// onDevice opens the page on a WebKit device, signed in as the same
// person, and turns it from portrait to landscape and back.
async function onDevice(browser: Browser, device: string, baseURL: string, url: string, cookies: Parameters<import('@playwright/test').BrowserContext['addCookies']>[0], first: Geometry, info: TestInfo) {
  const ctx = await browser.newContext({ ...devices[device], baseURL })
  await ctx.addCookies(cookies)
  const page = await ctx.newPage()
  await page.goto(url)
  await expect(page.locator('.ink-canvas path').first()).toBeVisible()
  const { width, height } = devices[device].viewport
  const slug = device.toLowerCase().replace(/ /g, '-')
  for (const [w, h, way] of [[width, height, 'portrait'], [height, width, 'landscape'], [width, height, 'portrait again']] as const) {
    await page.setViewportSize({ width: w, height: h })
    await page.waitForTimeout(250)
    holds(await geometry(page), first, `${device}, ${way}`)
    if (way !== 'portrait again') await page.screenshot({ path: `screenshots/${info.project.name}/w5-${slug}-${way}.png` })
  }
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.screenshot({ path: `screenshots/${info.project.name}/w5-${slug}-dark.png` })
  await ctx.close()
}
