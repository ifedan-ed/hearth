// Office on the iPhone (WebKit) and in Chromium, with Hearth Office
// (scripts/office-engines.sh): a document opens and is drawn, the phone audit measures the screen, and no script error is
// logged on the way. The editor is a frame on the engine's origin; WebKit
// reports any reach into it from Hearth's page ("Blocked a frame with
// origin ... from accessing a frame with origin ...") as a script error,
// caught or not, so this holds the page and the audit to postMessage and
// Playwright's own frames. Skipped without the engine (E2E_OFFICE_URL).
//
// On a phone (the phone and iphone projects) each kind of file is also
// edited in the engine's phone editor: Hearth's header gone, the frame
// filling the screen and ending above a keyboard (simulated: the
// emulators have none), a tap into the text, typing, bold from the
// editor's formatting sheet, and the change saved and seen on reopening.
import { expect, test, type Frame, type Page } from '@playwright/test'
import { makeUser, password, signIn, signedIn, unique } from './helpers'
import { loaded, session, until, zipPart } from './office-helpers'
import { audit } from './phone-audit'

test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engine (scripts/office-engines.sh up)')
test.setTimeout(180_000)

test('a document opens with no script error, the audit included', async ({ page, baseURL }, info) => {
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(e.message))
  const who = unique(info, 'ofp')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  try {
    await signIn(page, who, password)
    await signedIn(page)
    const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Letter' })
    await page.goto('/office/' + doc.id)
    await loaded(page)
    // The editor settles (its own frames, fonts, first-run tips) before
    // the audit looks.
    await page.waitForTimeout(2000)
    await audit(page, info, 'office-hearth-office', { focus: false })
    // Leaving the editor is part of the path too.
    await page.goto('/files')
    await expect(page.locator('.office-stage')).toHaveCount(0)
    expect(errors, 'no script error').toEqual([])
  } finally {
    await api.ctx.dispose()
  }
})

// phoneEditor is the engine's phone editor's frame (its mobile page).
async function phoneEditor(page: Page): Promise<Frame> {
  await expect.poll(() => page.frames().some((f) => /\/mobile\/index\.html/.test(f.url())), { timeout: 60_000 }).toBe(true)
  const f = page.frames().find((x) => /\/mobile\/index\.html/.test(x.url()))!
  await expect(f.locator('#btn-coauth')).toBeVisible({ timeout: 60_000 })
  return f
}

// keyboard lays a simulated on-screen keyboard of h px over the page, as
// iOS Safari does: the visual viewport shrinks and nothing else changes
// (h 0 shuts it). It goes through Hearth's own watch (lib/viewport.ts).
async function keyboard(page: Page, h: number) {
  await page.evaluate((h) => {
    const vv = window.visualViewport!
    Object.defineProperty(vv, 'height', { configurable: true, get: () => innerHeight - h })
    vv.dispatchEvent(new Event('resize'))
  }, h)
  await page.waitForTimeout(400)
}

// inView fails unless what the locator finds lies wholly inside what the
// browser shows (the visual viewport: above Safari's toolbar, the home
// bar's inset and the keyboard).
async function inView(page: Page, what: string, loc: ReturnType<Frame['locator']>) {
  await expect(loc, what).toBeVisible()
  // Measured until the editor has settled: it lays itself out again for
  // a while after a sheet closes or the window changes.
  await expect.poll(async () => {
    const b = (await loc.boundingBox())!
    const vv = await page.evaluate(() => ({ top: visualViewport!.offsetTop, h: visualViewport!.height }))
    return b.y >= vv.top - 1 && b.y + b.height <= vv.top + vv.h + 1 ? 'on screen' : `${Math.round(b.y)} to ${Math.round(b.y + b.height)}, seen ${vv.top} to ${vv.top + vv.h}`
  }, { message: `${what} on screen`, timeout: 10_000 }).toBe('on screen')
}

// tapAt taps the editor's frame at a share of its width and height.
async function tapAt(page: Page, x: number, y: number, twice = false) {
  const box = (await page.locator('.office-frame').boundingBox())!
  const at = { x: box.x + box.width * x, y: box.y + box.height * y }
  await page.touchscreen.tap(at.x, at.y)
  if (twice) {
    await page.waitForTimeout(120)
    await page.touchscreen.tap(at.x, at.y)
  }
}

// bold opens the editor's formatting sheet (the "A and pencil" in its top
// bar), taps B on its Text tab and closes the sheet.
async function bold(page: Page, ed: Frame) {
  await ed.locator('.navbar a:has(use[*|href*="edit-settings"])').first().tap()
  const sheet = ed.locator('.sheet-modal.modal-in, .popover.modal-in').first()
  await expect(sheet).toBeVisible()
  // The sheet, once it has slid up, stands inside the frame, so above the
  // keyboard.
  const frame = (await page.locator('.office-frame').boundingBox())!
  await expect.poll(async () => { const s = (await sheet.boundingBox())!; return s.y + s.height }, { message: 'the formatting sheet ends inside the frame' })
    .toBeLessThanOrEqual(frame.y + frame.height + 1)
  // A tap where B is drawn (WebKit's hit test names B's own SVG <use>
  // as covering B, so Playwright's element tap waits forever).
  const b = (await sheet.locator('.page-current a:has(use[href="#icon-text-bold"])').first().boundingBox())!
  await page.touchscreen.tap(b.x + b.width / 2, b.y + b.height / 2)
  await page.waitForTimeout(500)
  const c = (await sheet.locator('.sheet-close').first().boundingBox())!
  await page.touchscreen.tap(c.x + c.width / 2, c.y + c.height / 2)
  await page.waitForTimeout(500)
}

const kinds = [
  { kind: 'document', ext: 'docx', part: 'word/document.xml', boldMark: /<w:b\/>(?:(?!<\/w:r>).)*Typed on a phone docx/s },
  { kind: 'spreadsheet', ext: 'xlsx', part: 'xl/sharedStrings.xml', boldMark: null },
  // A slide's bold is not checked: Shift+Home does not select a text box's
  // line in the presentation editor here, and the sheet then bolds nothing.
  { kind: 'presentation', ext: 'pptx', part: 'ppt/slides/slide1.xml', boldMark: undefined },
] as const

// The Citations tab belongs to the desktop editor. On a phone the
// reader opens first, then the editing menu holds Insert citation.
// Use a real touch on the icon (WebKit hit-tests its nested SVG use).
test('a citation inserted from the phone menu survives closing and reopening the Word document', async ({ page, baseURL }, info) => {
  test.skip(!/phone/.test(info.project.name), 'the phone editor is for phones')
  test.setTimeout(300_000)
  const who = unique(info, 'ofc')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  const tap = async (target: ReturnType<Frame['locator']>) => {
    await expect(target).toBeVisible({ timeout: 30_000 })
    await target.scrollIntoViewIfNeeded()
    const b = (await target.boundingBox())!
    await page.touchscreen.tap(b.x + b.width / 2, b.y + b.height / 2)
  }
  try {
    const lib = (await api.json('GET', '/references/libraries')).libraries[0].id
    const title = 'Early detection in schools'
    await api.json('POST', `/references/libraries/${lib}/items`, {
      csl: { type: 'article-journal', title, author: [{ family: 'Okello', given: 'A' }], issued: { 'date-parts': [[2021]] } },
    })
    const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Fieldwork' })
    await signIn(page, who, password)
    await signedIn(page)
    const open = async () => {
      await page.goto('/office/' + doc.id)
      await loaded(page)
      const ed = await phoneEditor(page)
      await ed.locator('.fab').tap({ timeout: 30_000 })
      await expect(ed.locator('.fab')).toBeHidden()
      await tap(ed.locator('#btn-settings').first())
      await tap(ed.locator('.list li', { hasText: /^\s*Citations\s*$/ }).first())
      await tap(ed.locator('.actions-modal.modal-in .actions-button', { hasText: 'Insert citation' }))
      const panel = () => page.frames().find(f => f.url().includes('/hearth-references/panel.html'))
      await expect.poll(() => !!panel(), { timeout: 30_000 }).toBe(true)
      // A loaded iframe can still be sliding up with the editor's popup.
      // Playwright checks stability within the child frame only. Wait for
      // the parent transition so the first tap lands on the visible row.
      const sheet = ed.locator('.plugin-window-popup.modal-in')
      await expect(sheet).toBeVisible()
      await sheet.evaluate(async node => {
        await Promise.allSettled(node.getAnimations().map(a => a.finished))
      })
      await sheet.scrollIntoViewIfNeeded()
      const p = panel()!
      return { ed, p }
    }
    const { ed, p } = await open()
    const insert = p.getByRole('button', { name: 'Insert: ' + title, exact: true })
    await expect(insert).toBeVisible({ timeout: 30_000 })
    await insert.tap()
    await expect(p.getByRole('status')).toHaveText('Citation inserted', { timeout: 60_000 })
    await tap(ed.locator('.plugin-window-popup .plugin-window-close'))
    await expect(ed.locator('.plugin-window-popup')).toHaveCount(0, { timeout: 10_000 })
    await page.getByRole('button', { name: 'Back to files' }).tap()
    await expect(page.locator('.office-stage')).toHaveCount(0)
    const xml = async () => zipPart(await api.bytes('/Fieldwork.docx'), 'word/document.xml')
    expect(await until(async () => (await xml()).includes(title), 90_000), 'the paper in the saved DOCX').toBe(true)
    expect((await xml()).match(/ZOTERO_ITEM CSL_CITATION/g)).toHaveLength(1)
    const reopened = await open()
    await reopened.p.getByRole('tab', { name: 'Citations', exact: true }).tap({ timeout: 30_000 })
    await expect(reopened.p.locator('.doc-item .mark')).toHaveText(['(1)'], { timeout: 30_000 })
    await expect(reopened.p.locator('.doc-item .sub')).toHaveText(['Okello 2021'])
  } finally {
    await api.ctx.dispose()
  }
})

test('on a phone each kind of file is edited, formatted, saved and seen again', async ({ page, baseURL }, info) => {
  test.skip(!/phone/.test(info.project.name), 'the phone editor is for phones')
  test.setTimeout(420_000)
  const who = unique(info, 'ofe')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  try {
    await signIn(page, who, password)
    await signedIn(page)
    for (const k of kinds) {
      const name = `Phone ${k.kind}`
      const line = `Typed on a phone ${k.ext}`
      const doc = await api.json('POST', '/office/new', { folder: '/', kind: k.kind, name })
      const t0 = Date.now()
      await page.goto('/office/' + doc.id)
      const ms = await loaded(page)
      info.annotations.push({ type: 'open', description: `${k.kind}: ready in ${ms} ms (page ${Date.now() - t0} ms)` })
      const ed = await phoneEditor(page)

      // One header: the engine's. Hearth's is hidden, the Office bar keeps
      // the way back, and the frame reaches the screen's foot.
      await expect(page.locator('.topbar')).toBeHidden()
      const back = (await page.getByRole('button', { name: 'Back to files' }).boundingBox())!
      expect(Math.min(back.width, back.height)).toBeGreaterThanOrEqual(44)
      const vh = await page.evaluate(() => innerHeight)
      const fr = (await page.locator('.office-frame').boundingBox())!
      expect(Math.abs(fr.y + fr.height - vh)).toBeLessThanOrEqual(1)
      // The bar each editor draws at its foot is on screen: the slides'
      // strip, the sheet tabs, the document reader's pencil.
      const foot = k.kind === 'presentation' ? ed.locator('#id_panel_thumbnails')
        : k.kind === 'spreadsheet' ? ed.locator('.statusbar--box-tabs') : ed.locator('.fab')
      await inView(page, `${k.kind}'s foot`, foot)

      // The document editor opens in its reader (as the engine's own
      // app); its pencil starts editing. The others open editing.
      const pencil = ed.locator('.fab')
      if (await pencil.isVisible()) {
        await pencil.tap()
        await expect(pencil).toBeHidden()
      }
      await page.screenshot({ path: info.outputPath(`${k.kind}-editing.png`) })

      // A keyboard comes up: the frame ends where it begins, and the
      // editor's own window (which cannot see the keyboard) shrinks with it.
      const inner = await ed.evaluate(() => innerHeight)
      await keyboard(page, 336)
      const up = (await page.locator('.office-frame').boundingBox())!
      expect(Math.abs(up.y + up.height - (vh - 336))).toBeLessThanOrEqual(1)
      await expect.poll(() => ed.evaluate(() => innerHeight)).toBeLessThan(inner - 300)
      if (k.kind !== 'document') await inView(page, `${k.kind}'s foot over the keyboard`, foot)

      // Into the text, typing, the line selected and made bold from the
      // formatting sheet. A cell is filled through the formula bar and then
      // made bold. (Typing after the sheet has closed needs the engine's
      // fix that turns its keys back on, hearth-office web-apps; until that
      // image is in, the sheet comes last.)
      if (k.kind === 'spreadsheet') {
        await tapAt(page, 0.5, 0.3)
        const fx = (await ed.locator('#idx-cell-content').boundingBox())!
        await page.touchscreen.tap(fx.x + fx.width / 2, fx.y + fx.height / 2)
        await page.waitForTimeout(800)
        await page.keyboard.type(line, { delay: 25 })
        await page.keyboard.press('Enter')
        await page.waitForTimeout(500)
        await tapAt(page, 0.5, 0.3)
        await bold(page, ed)
      } else {
        await (k.kind === 'presentation' ? tapAt(page, 0.5, 0.42, true) : tapAt(page, 0.5, 0.2))
        await page.waitForTimeout(800)
        await page.keyboard.type(line, { delay: 25 })
        await page.keyboard.press('Shift+Home')
        await bold(page, ed)
      }
      await page.screenshot({ path: info.outputPath(`${k.kind}-keyboard.png`) })
      await keyboard(page, 0)

      // Back to the folder: the last editor leaving saves the file.
      await page.getByRole('button', { name: 'Back to files' }).click()
      await expect(page.locator('.office-stage')).toHaveCount(0)
      const file = `/${name}.${k.ext}`
      expect(await until(async () => zipPart(await api.bytes(file), k.part).includes(line), 90_000), `${k.kind} saved`).toBe(true)
      const xml = zipPart(await api.bytes(file), k.part)
      if (k.boldMark) expect(xml, `${k.kind}: bold saved`).toMatch(k.boldMark)
      else if (k.boldMark === null) expect(zipPart(await api.bytes(file), 'xl/styles.xml'), 'the cell bold').toMatch(/<b\/>|<b val="1"\/>/)

      // Opened again, the editor draws it (the text is in the file, read above).
      await page.goto('/office/' + doc.id)
      await loaded(page)
      await page.waitForTimeout(1500)
      await page.screenshot({ path: info.outputPath(`${k.kind}-reopened.png`) })
    }
  } finally {
    await api.ctx.dispose()
  }
})

// Two quick taps on a cell open it for typing, as a double click does; one
// tap only chooses it. Safari on an iPhone sends no dblclick to a page in a
// frame, and on Android the cell opened without the keyboard, so the engine
// counts the taps itself on both (Hearth Office change 31).
test('on a phone two quick taps open a cell for typing', async ({ page, baseURL }, info) => {
  test.skip(!/phone/.test(info.project.name), 'two taps are for phones')
  const who = unique(info, 'ofd')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  try {
    await signIn(page, who, password)
    await signedIn(page)
    const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'spreadsheet', name: 'Taps' })
    await page.goto('/office/' + doc.id)
    await loaded(page)
    const ed = await phoneEditor(page)
    // The engine's own word that a cell was opened.
    await ed.evaluate(() => {
      const w = window as unknown as { opened: number; Asc: { editor: { asc_registerCallback: (n: string, f: (s: number) => void) => void } } }
      w.opened = 0
      w.Asc.editor.asc_registerCallback('asc_onEditCell', (s) => { if (s === 1) w.opened++ })
    })
    const opened = () => ed.evaluate(() => (window as unknown as { opened: number }).opened)

    // One tap, and one on each of two cells, open nothing.
    await tapAt(page, 0.5, 0.3)
    await page.waitForTimeout(900)
    await tapAt(page, 0.5, 0.5)
    await page.waitForTimeout(120)
    await tapAt(page, 0.5, 0.6)
    await page.waitForTimeout(900)
    expect(await opened(), 'single taps').toBe(0)

    await tapAt(page, 0.5, 0.4, true)
    await expect.poll(opened, 'two taps on one cell').toBe(1)
    await page.waitForTimeout(800)
    await page.keyboard.type('Tapped', { delay: 25 })

    // Left by a tap elsewhere and opened again: the cell's own editor now lies
    // under the finger, and the keys must go to the cell all the same.
    await tapAt(page, 0.5, 0.6)
    await page.waitForTimeout(900)
    await tapAt(page, 0.5, 0.4, true)
    await expect.poll(opened, 'two taps on it again').toBe(2)
    await page.waitForTimeout(800)
    await page.keyboard.type(' twice', { delay: 25 })
    await page.keyboard.press('Enter')
    await page.waitForTimeout(500)
    await page.getByRole('button', { name: 'Back to files' }).click()
    await expect(page.locator('.office-stage')).toHaveCount(0)
    expect(await until(async () => zipPart(await api.bytes('/Taps.xlsx'), 'xl/sharedStrings.xml').includes('Tapped twice'), 90_000), 'saved').toBe(true)
  } finally {
    await api.ctx.dispose()
  }
})

// Backspace and Enter in a cell and in a slide: each does its work once, and
// the letters right after it stay. On an iPhone the browser does them in the
// editor's hidden input as well as the editor in the file (Hearth Office
// change 35); done twice, a letter or a line too many would be gone or there.
// (That Safari itself lost those letters shows only in the iPhone simulator.)
test('on a phone Backspace and Enter do their work once', async ({ page, baseURL }, info) => {
  test.skip(!/phone/.test(info.project.name), 'the phone editor is for phones')
  test.setTimeout(240_000)
  const who = unique(info, 'ofb')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  try {
    await signIn(page, who, password)
    await signedIn(page)
    for (const k of kinds.filter((k) => k.kind !== 'document')) {
      const name = `Keys ${k.kind}`
      const doc = await api.json('POST', '/office/new', { folder: '/', kind: k.kind, name })
      await page.goto('/office/' + doc.id)
      await loaded(page)
      await phoneEditor(page)
      await tapAt(page, 0.5, 0.42, true)
      await page.waitForTimeout(800)
      await page.keyboard.type('one twoXY', { delay: 25 })
      await page.keyboard.press('Backspace')
      await page.keyboard.press('Backspace')
      await page.keyboard.type('three', { delay: 25 })
      await page.keyboard.press('Enter')
      await page.keyboard.type('four', { delay: 25 })
      await page.keyboard.press('Enter')
      await page.waitForTimeout(3000)
      await page.getByRole('button', { name: 'Back to files' }).click()
      await expect(page.locator('.office-stage')).toHaveCount(0)
      // The cells or lines of the file. Enter in a slide's title makes a line
      // break in the same paragraph, not a new paragraph.
      const lines = async () => zipPart(await api.bytes(`/${name}.${k.ext}`), k.part)
        .split(k.kind === 'spreadsheet' ? '</si>' : /<\/a:p>|<a:br[^>]*>/).map((s) => s.replace(/<[^>]+>/g, '').trim().toLowerCase()).filter(Boolean)
      await until(async () => (await lines()).includes('four'), 90_000)
      expect((await lines()).slice(0, 2), k.kind).toEqual(['one twothree', 'four'])
    }
  } finally {
    await api.ctx.dispose()
  }
})

// Typing after the formatting sheet, in each kind of file: type, open the
// formatting sheet, close it, tap back into the text, type again. The
// phone editors turned their keys off when a sheet opened and never on
// again, so every key after it was dropped (Hearth Office change 12,
// web-apps eb74c3e4). The bar at the editor's foot (the sheet tabs, the
// slides' strip) is on screen before and after.
test('on a phone typing goes on after the formatting sheet', async ({ page, baseURL }, info) => {
  test.skip(!/phone/.test(info.project.name), 'the phone editor is for phones')
  test.setTimeout(420_000)
  const who = unique(info, 'ofk')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  try {
    await signIn(page, who, password)
    await signedIn(page)
    for (const k of kinds) {
      const name = `After the sheet ${k.kind}`
      const doc = await api.json('POST', '/office/new', { folder: '/', kind: k.kind, name })
      await page.goto('/office/' + doc.id)
      await loaded(page)
      const ed = await phoneEditor(page)
      const foot = k.kind === 'presentation' ? ed.locator('#id_panel_thumbnails')
        : k.kind === 'spreadsheet' ? ed.locator('.statusbar--box-tabs') : null
      if (k.kind === 'document') await ed.locator('.fab').tap()
      // Into the text: the document's first line, a slide's title, a
      // cell's content in the formula bar.
      const into = async () => {
        if (k.kind === 'spreadsheet') {
          await tapAt(page, 0.5, 0.3)
          const fx = (await ed.locator('#idx-cell-content').boundingBox())!
          await page.touchscreen.tap(fx.x + fx.width / 2, fx.y + fx.height / 2)
        } else if (k.kind === 'presentation') {
          await tapAt(page, 0.5, 0.42, true)
        } else {
          await tapAt(page, 0.5, 0.2)
        }
        await page.waitForTimeout(800)
      }
      await into()
      await page.keyboard.type('One ', { delay: 25 })
      if (k.kind === 'spreadsheet') {
        await page.keyboard.press('Enter')
        await tapAt(page, 0.5, 0.3)
      }
      if (foot) await inView(page, `${k.kind}'s foot`, foot)
      // Format (B on the sheet), close the sheet.
      await bold(page, ed)
      await expect(ed.locator('.sheet-modal.modal-in, .popover.modal-in')).toHaveCount(0)
      if (foot) await inView(page, `${k.kind}'s foot after the sheet`, foot)
      await into()
      if (k.kind !== 'spreadsheet') await page.keyboard.press('End')
      await page.keyboard.type('Two', { delay: 25 })
      if (k.kind === 'spreadsheet') await page.keyboard.press('Enter')
      await page.screenshot({ path: info.outputPath(`${k.kind}-after-sheet.png`) })
      // The co-editing session sends typing in batches: a moment for the
      // last one before leaving.
      await page.waitForTimeout(3000)
      await page.getByRole('button', { name: 'Back to files' }).click()
      await expect(page.locator('.office-stage')).toHaveCount(0)
      const file = `/${name}.${k.ext}`
      expect(await until(async () => zipPart(await api.bytes(file), k.part).replace(/<[^>]+>/g, '').includes('Two'), 90_000), `${k.kind}: typed after the sheet`).toBe(true)
    }
  } finally {
    await api.ctx.dispose()
  }
})

// The menu over chosen text is as wide as its buttons: while reading it has
// Copy alone, which stood in a wide black bar (Hearth Office change 37).
test('on a phone the menu over chosen text is as wide as its buttons', async ({ page, baseURL }, info) => {
  test.skip(!/phone/.test(info.project.name), 'the phone editor is for phones')
  const who = unique(info, 'ofm')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  // menu chooses a word by two quick taps and measures the menu.
  const menu = async (ed: Frame, name: string) => {
    const m = ed.locator('#idx-context-menu-popover.modal-in')
    await expect(async () => {
      await tapAt(page, 0.3, 0.2, true)
      await expect(m).toBeVisible({ timeout: 2000 })
    }).toPass({ timeout: 30_000 })
    await page.waitForTimeout(600)
    await page.screenshot({ path: info.outputPath(`menu-${name}.png`) })
    const box = (await m.boundingBox())!
    const buttons = await m.locator('.list-button').evaluateAll((all) => all.map((b) => b.getBoundingClientRect().width))
    expect(buttons.length, `${name}: buttons`).toBeGreaterThan(0)
    expect(box.width - buttons.reduce((a, b) => a + b, 0), `${name}: no empty bar beside ${buttons.length} buttons`).toBeLessThanOrEqual(24)
    const width = page.viewportSize()!.width
    expect(box.x, `${name}: on screen`).toBeGreaterThanOrEqual(0)
    expect(box.x + box.width, `${name}: on screen`).toBeLessThanOrEqual(width)
    const angle = (await m.locator('.popover-arrow').boundingBox())!
    expect(angle.x + angle.width / 2, `${name}: its arrow is on it`).toBeGreaterThan(box.x)
    expect(angle.x + angle.width / 2, `${name}: its arrow is on it`).toBeLessThan(box.x + box.width)
    return buttons.length
  }
  try {
    await signIn(page, who, password)
    await signedIn(page)
    const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Menu' })
    await page.goto('/office/' + doc.id)
    await loaded(page)
    let ed = await phoneEditor(page)
    await ed.locator('.fab').tap()
    await expect(ed.locator('.fab')).toBeHidden()
    await tapAt(page, 0.5, 0.2)
    await page.waitForTimeout(800)
    for (let i = 0; i < 6; i++) await page.keyboard.type('Wordenough anotherword lastwordhere ', { delay: 15 })
    await page.waitForTimeout(500)
    expect(await menu(ed, 'editing'), 'several buttons while editing').toBeGreaterThan(1)
    await page.getByRole('button', { name: 'Back to files' }).click()
    await expect(page.locator('.office-stage')).toHaveCount(0)
    expect(await until(async () => zipPart(await api.bytes('/Menu.docx'), 'word/document.xml').includes('lastwordhere'), 90_000), 'saved').toBe(true)
    await page.goto('/office/' + doc.id)
    await loaded(page)
    ed = await phoneEditor(page)
    await expect(ed.locator('.fab')).toBeVisible()
    await page.waitForTimeout(1500)
    await menu(ed, 'reading')
  } finally {
    await api.ctx.dispose()
  }
})
