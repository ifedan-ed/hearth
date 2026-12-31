// The phone editor walked feature by feature against the desktop editor,
// on a running Hearth (the go-live check's config, its first and second
// temporary accounts). It is a survey, not a pass/fail check: every probe
// prints a line "PHONE|<where>|<probe>|<what was found>" and leaves a
// screenshot golive-phone-*.png, and a probe that fails prints FAIL and
// the walk goes on. The table in the report is made from these lines and
// the pictures, looked at one by one.
//
// - iphone project (WebKit, 390px): Word, Excel and PowerPoint in the
//   phone editor: its bar, undo and redo, the Add and Edit menus and
//   their pages, the settings menu and what each entry does (find and
//   replace, collaboration and review, version history, download, print,
//   the add-ins' tabs), comments, tracked changes accepted, a second
//   person's presence, the keyboard's text size, a large document.
// - desktop project (Chromium): the desktop editor's tabs and buttons at
//   1440px for the comparison; an iPad's screen (desktop editor by touch);
//   a Pixel's (Chromium mobile, the phone editor).
import { readFileSync } from 'node:fs'
import { crc32, deflateRawSync, inflateRawSync } from 'node:zlib'
import { devices, expect, request, test, type Browser, type BrowserContext, type Frame, type Locator, type Page, type TestInfo } from '@playwright/test'
import { shot as save, signIn, signedIn } from '../e2e/helpers'
import { dismiss, loaded } from '../e2e/office-helpers'

const A = process.env.GOLIVE_A!
const PW = process.env.GOLIVE_PASSWORD!
const run = Date.now().toString(36).slice(-5)

// log prints one survey line.
const log = (where: string, probe: string, what: unknown) =>
  console.log(`PHONE|${where}|${probe}|${typeof what === 'string' ? what : JSON.stringify(what)}`)

// probe runs one step; a failure is printed and the walk goes on.
async function probe(where: string, name: string, fn: () => Promise<unknown>) {
  try {
    const r = await fn()
    if (r !== undefined) log(where, name, r)
  } catch (e) {
    log(where, name, `FAIL ${(e as Error).message.split('\n')[0].slice(0, 300)}`)
  }
}

let shotN = 0
const shot = (page: Page, info: TestInfo, name: string) => save(page, info, `golive-phone-${String(++shotN).padStart(2, '0')}-${name}`).catch((e) => log('shot', name, `FAIL ${e.message}`))

// session is an API session of one account.
async function session(login: string) {
  const base = process.env.E2E_BASE_URL!
  const ctx = await request.newContext({ baseURL: base, extraHTTPHeaders: { Origin: base } })
  const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login, password: PW } })).json()).csrf as string
  const call = async (method: string, path: string, data?: unknown) => {
    const r = await ctx.fetch('/api/v1' + path, { method, data, headers: { 'X-CSRF-Token': csrf } })
    expect(r.status(), `${method} ${path}: ${await r.text()}`).toBeLessThan(300)
    return r.status() === 204 ? null : r.json()
  }
  const put = async (path: string, data: Buffer) => {
    const r = await ctx.put('/api/v1/files/content?path=' + encodeURIComponent(path), { data, headers: { 'X-CSRF-Token': csrf } })
    expect(r.status(), await r.text()).toBeLessThan(300)
    return (await r.json()) as { id: number }
  }
  const bytes = async (path: string) => (await ctx.get('/api/v1/files/content?path=' + encodeURIComponent(path))).body()
  return { ctx, call, put, bytes }
}

// Zip parts read and written in place (the test machine has no zip tools).
function unzip(b: Buffer): { name: string; data: Buffer }[] {
  const end = b.lastIndexOf(Buffer.from([0x50, 0x4b, 0x05, 0x06]))
  let at = b.readUInt32LE(end + 16)
  const out: { name: string; data: Buffer }[] = []
  for (let i = 0; i < b.readUInt16LE(end + 10); i++) {
    const method = b.readUInt16LE(at + 10), size = b.readUInt32LE(at + 20)
    const nameLen = b.readUInt16LE(at + 28), extra = b.readUInt16LE(at + 30), comment = b.readUInt16LE(at + 32)
    const local = b.readUInt32LE(at + 42)
    const name = b.toString('utf8', at + 46, at + 46 + nameLen)
    const start = local + 30 + b.readUInt16LE(local + 26) + b.readUInt16LE(local + 28)
    const data = b.subarray(start, start + size)
    if (!name.endsWith('/')) out.push({ name, data: method === 8 ? inflateRawSync(data) : Buffer.from(data) })
    at += 46 + nameLen + extra + comment
  }
  return out
}
function zip(files: { name: string; data: Buffer }[]): Buffer {
  const parts: Buffer[] = [], central: Buffer[] = []
  let offset = 0
  for (const f of files) {
    const name = Buffer.from(f.name), body = deflateRawSync(f.data), crc = crc32(f.data)
    const local = Buffer.alloc(30)
    local.writeUInt32LE(0x04034b50, 0); local.writeUInt16LE(20, 4); local.writeUInt16LE(8, 8)
    local.writeUInt32LE(crc, 14); local.writeUInt32LE(body.length, 18); local.writeUInt32LE(f.data.length, 22); local.writeUInt16LE(name.length, 26)
    const dirEntry = Buffer.alloc(46)
    dirEntry.writeUInt32LE(0x02014b50, 0); dirEntry.writeUInt16LE(20, 4); dirEntry.writeUInt16LE(20, 6); dirEntry.writeUInt16LE(8, 10)
    dirEntry.writeUInt32LE(crc, 16); dirEntry.writeUInt32LE(body.length, 20); dirEntry.writeUInt32LE(f.data.length, 24); dirEntry.writeUInt16LE(name.length, 28)
    dirEntry.writeUInt32LE(offset, 42)
    parts.push(local, name, body)
    central.push(dirEntry, name)
    offset += 30 + name.length + body.length
  }
  const dirBytes = Buffer.concat(central), end = Buffer.alloc(22)
  end.writeUInt32LE(0x06054b50, 0); end.writeUInt16LE(files.length, 8); end.writeUInt16LE(files.length, 10)
  end.writeUInt32LE(dirBytes.length, 12); end.writeUInt32LE(offset, 16)
  return Buffer.concat([...parts, dirBytes, end])
}

// largeDocx is the blank document with many paragraphs and headings
// (about 150 pages).
function largeDocx(blank: Buffer, paras: number): Buffer {
  const lorem = 'Screening in the district began in March, and every school sent its records to the clinic so that the nurses could plan the visits for the term ahead.'
  let body = ''
  for (let i = 0; i < paras; i++) {
    if (i % 25 === 0) body += `<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>Section ${i / 25 + 1}</w:t></w:r></w:p>`
    body += `<w:p><w:r><w:t xml:space="preserve">${i + 1}. ${lorem} ${lorem}</w:t></w:r></w:p>`
  }
  return zip(unzip(blank).map((f) => f.name === 'word/document.xml'
    ? { name: f.name, data: Buffer.from(f.data.toString().replace(/<w:body>[\s\S]*?(<w:sectPr)/, `<w:body>${body}$1`)) }
    : f))
}

// person signs an account in, in a context of its own.
async function person(browser: Browser, use: Parameters<Browser['newContext']>[0], login: string, label: string) {
  const ctx = await browser.newContext({ ...use, baseURL: process.env.E2E_BASE_URL, acceptDownloads: true })
  const page = await ctx.newPage()
  page.on('pageerror', (e) => log(label, 'pageerror', e.message.slice(0, 200)))
  await signIn(page, login, PW)
  await signedIn(page)
  return { ctx, page }
}

// --- the phone editor ---

// phoneFrame is the phone editor's frame once its own bar is drawn.
async function phoneFrame(page: Page): Promise<Frame> {
  await expect.poll(() => page.frames().some((f) => /\/mobile\/index\.html/.test(f.url())), { timeout: 90_000 }).toBe(true)
  const ed = page.frames().find((f) => /\/mobile\/index\.html/.test(f.url()))!
  await expect(ed.locator('#btn-settings').first()).toBeVisible({ timeout: 90_000 })
  return ed
}

// tap taps an element where it is drawn (WebKit's hit test names an
// icon's <use> as covering it), after a sheet's slide.
async function tap(page: Page, loc: Locator, wait = 700) {
  await expect(loc).toBeVisible({ timeout: 15_000 })
  await loc.scrollIntoViewIfNeeded().catch(() => {})
  await page.waitForTimeout(wait)
  const b = (await loc.boundingBox())!
  await page.touchscreen.tap(b.x + b.width / 2, b.y + b.height / 2)
  await page.waitForTimeout(500)
}

// bar lists the phone editor's top bar: each link's id and icon.
const bar = (ed: Frame) => ed.evaluate(() => [...document.querySelectorAll('.navbar a, .navbar .title')]
  .filter((a) => (a as HTMLElement).offsetParent !== null && !a.closest('.modal-in, .popup, .sheet-modal'))
  .map((a) => [a.id, ...[...a.querySelectorAll('use')].map((u) => (u.getAttribute('href') || u.getAttribute('xlink:href') || '').replace(/^#/, '')), (a.textContent || '').trim().slice(0, 30)].filter(Boolean).join(':')))

// barButton is the bar's link whose icon names frag.
const barButton = (ed: Frame, frag: string) => ed.locator(`.navbar a:has(use[href*="${frag}"]), .navbar a:has(use[*|href*="${frag}"])`).first()

// tabIcon is the topmost modal's tab link whose icon names frag.
const tabIcon = (ed: Frame, frag: string) => ed.locator('.modal-in').last().locator(`a:has(use[href*="${frag}"]), a:has(use[*|href*="${frag}"])`).first()

// top is the topmost open modal (popup, sheet, popover, action sheet).
const top = (ed: Frame) => ed.locator('.modal-in').last()

// texts lists what the topmost modal shows: its current page's title,
// tabs, list entries and buttons.
const texts = (ed: Frame) => ed.evaluate(() => {
  const ms = [...document.querySelectorAll('.modal-in')]
  const m = ms[ms.length - 1]
  if (!m) return ['(no modal)']
  const page = m.querySelector('.page-current') || m
  const seen: string[] = []
  page.querySelectorAll('.navbar .title, .tab-link, .item-title, .list-button, .actions-button, .item-after, .button, input[placeholder]').forEach((n) => {
    if ((n as HTMLElement).offsetParent === null && !(n as HTMLElement).closest('.actions-modal')) return
    const t = (n.getAttribute('placeholder') ? '[' + n.getAttribute('placeholder') + ']' : (n.textContent || '').trim().replace(/\s+/g, ' ')) || n.querySelector('use')?.getAttribute('href') || ''
    if (t && !seen.includes(t)) seen.push(t)
  })
  return seen
})

// item is the topmost modal's list entry with that title.
const item = (ed: Frame, title: string | RegExp) =>
  top(ed).locator('.page-current li, .actions-button, li').filter({ has: ed.locator('.item-title, .actions-button-text', { hasText: title }) }).first()
const itemExact = (ed: Frame, title: string) => top(ed).locator('li:visible').filter({ has: ed.locator('.item-title', { hasText: new RegExp('^\\s*' + title.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '\\s*$') }) }).first()

// back goes one page back in the topmost modal's own view (Framework7
// keeps its router on the view element).
async function back(page: Page, ed: Frame) {
  await ed.evaluate(() => {
    const ms = [...document.querySelectorAll('.modal-in')]
    const v = ms[ms.length - 1]?.querySelector('.view') as (HTMLElement & { f7View?: { router: { back(): void } } }) | null
    v?.f7View?.router.back()
  })
  await page.waitForTimeout(700)
}

// hostDialog cancels a dialog of Hearth's own over the editor (a picture
// from Hearth, where to save a download); true when there was one.
async function hostDialog(page: Page) {
  const cancel = page.getByRole('dialog').getByRole('button', { name: 'Cancel', exact: true })
  if (!(await cancel.count())) return false
  await cancel.last().click()
  await expect(cancel).toHaveCount(0)
  return true
}

// closeAll closes every open modal through Framework7's own instance on
// the element (what its Done and Cancel do).
async function closeAll(page: Page, ed: Frame) {
  await hostDialog(page)
  for (let i = 0; i < 4; i++) {
    const n = await ed.evaluate(() => {
      const ms = [...document.querySelectorAll('.modal-in')] as (HTMLElement & { f7Modal?: { close(animate?: boolean): void } })[]
      ms.reverse().forEach((m) => m.f7Modal?.close(false))
      // the find bar (Framework7's searchbar instance on its element)
      let bars = 0
      document.querySelectorAll('.searchbar').forEach((el) => {
        const sb = (el as HTMLElement & { f7Searchbar?: { enabled: boolean; disable(): void } }).f7Searchbar
        if (sb?.enabled) { sb.disable(); bars++ }
      })
      return ms.length + bars
    })
    await page.waitForTimeout(500)
    if (!n) return
  }
}

// openSettings opens the phone editor's settings menu.
async function openSettings(page: Page, ed: Frame) {
  await closeAll(page, ed)
  await tap(page, ed.locator('#btn-settings').first())
  await expect(top(ed)).toBeVisible({ timeout: 10_000 })
}

// settingsTo opens the settings menu and one of its entries.
async function settingsTo(page: Page, ed: Frame, title: string) {
  await openSettings(page, ed)
  await tap(page, itemExact(ed, title))
}

// canvasSum changes when what the editor draws changes.
const canvasSum = (ed: Frame) => ed.evaluate(() => {
  let h = 0
  for (const c of document.querySelectorAll('canvas')) {
    if (c.width * c.height < 10000) continue
    try {
      const d = (c as HTMLCanvasElement).getContext('2d')!.getImageData(0, 0, c.width, c.height).data
      for (let i = 0; i < d.length; i += 64) h = (h * 31 + d[i] + d[i + 1] + d[i + 2]) | 0
    } catch { /* a webgl canvas */ }
  }
  return h
})

// tapDoc taps the document's canvas at a share of its height.
async function tapDoc(page: Page, y = 0.25) {
  const box = (await page.locator('.office-frame').boundingBox())!
  await page.touchscreen.tap(box.x + box.width / 2, box.y + box.height * y)
  await page.waitForTimeout(800)
}

// keyboard reports what iOS would zoom for: the editor's text input
// (where typing goes) and the page's viewport.
const keyboardFacts = (ed: Frame) => ed.evaluate(() => {
  const a = document.activeElement as HTMLElement | null
  const inputs = [...document.querySelectorAll('textarea, input:not([type=hidden]):not([type=checkbox]):not([type=radio])')]
    .filter((n) => (n as HTMLElement).offsetParent !== null || n.id === 'area_id')
    .map((n) => `${n.tagName.toLowerCase()}#${n.id || n.getAttribute('name') || n.className.toString().slice(0, 20)}=${getComputedStyle(n).fontSize}`)
  return {
    active: a ? `${a.tagName}#${a.id} ${getComputedStyle(a).fontSize}` : null,
    viewport: document.querySelector('meta[name=viewport]')?.getAttribute('content'),
    inputs: inputs.slice(0, 12),
    visualViewport: window.visualViewport ? [window.visualViewport.width, window.visualViewport.height, window.visualViewport.scale] : null,
  }
})

// openDoc opens a document of the account in the phone editor and, for
// Word, starts editing (the reader's pencil).
async function openPhone(page: Page, id: number, where: string) {
  const t0 = Date.now()
  await page.goto('/office/' + id)
  const ms = await loaded(page)
  const ed = await phoneFrame(page)
  await dismiss(page)
  log(where, 'loaded-ms', { engine: ms, wall: Date.now() - t0 })
  return ed
}
async function startEditing(page: Page, ed: Frame, where: string) {
  const pencil = ed.locator('.fab')
  if (await pencil.isVisible().catch(() => false)) {
    log(where, 'reader-mode', 'opens in reader; pencil present')
    await tap(page, pencil)
    await expect(pencil).toBeHidden()
  } else log(where, 'reader-mode', 'opens editable (no pencil)')
}

// menuWalk opens a bar menu (Add or Edit), lists each of its tabs and the
// first level of each entry's page.
async function menuWalk(page: Page, info: TestInfo, ed: Frame, where: string, frag: string, name: string, deeper: string[]) {
  await closeAll(page, ed)
  const btn = barButton(ed, frag)
  if (!(await btn.count())) { log(where, name, 'FAIL no button ' + frag); return }
  await tap(page, btn)
  await expect(top(ed)).toBeVisible({ timeout: 10_000 })
  log(where, `${name}-0`, await texts(ed))
  await shot(page, info, `${where}-${name}`)
  const tabs = top(ed).locator('a.tab-link:visible, .segmented a:visible')
  const n = await tabs.count()
  for (let i = 0; i < n; i++) {
    await probe(where, `${name}-tab${i}`, async () => {
      await tap(page, tabs.nth(i), 300)
      const t = await texts(ed)
      await shot(page, info, `${where}-${name}-tab${i}`)
      return t
    })
  }
  for (const d of deeper) {
    await probe(where, `${name}>${d}`, async () => {
      // the entry may be on any tab
      for (let i = 0; i <= n; i++) {
        const it = itemExact(ed, d)
        if (await it.count()) {
          await tap(page, it, 300)
          const t = await texts(ed)
          await shot(page, info, `${where}-${name}-${d.replace(/\W+/g, '')}`)
          if ((await hostDialog(page)) || !(await ed.locator('.modal-in').count())) {
            // the choice closed the menu: open it again for the next one
            await closeAll(page, ed)
            await tap(page, btn)
          } else await back(page, ed).catch(() => {})
          return t
        }
        if (i < n) await tap(page, tabs.nth(i), 200)
      }
      return 'absent'
    })
  }
  await closeAll(page, ed)
}

// settingsWalk lists the settings menu and the first level of each entry.
async function settingsWalk(page: Page, info: TestInfo, ed: Frame, where: string, deeper: string[]) {
  await openSettings(page, ed)
  log(where, 'settings', await texts(ed))
  await shot(page, info, `${where}-settings`)
  for (const d of deeper) {
    await probe(where, `settings>${d}`, async () => {
      await openSettings(page, ed)
      const it = itemExact(ed, d)
      if (!(await it.count())) return 'absent'
      await tap(page, it)
      await page.waitForTimeout(800)
      const t = await texts(ed)
      await shot(page, info, `${where}-settings-${d.replace(/\W+/g, '')}`)
      return t
    })
  }
  await closeAll(page, ed)
}

// addinTabs opens each add-in tab in the settings menu, lists its sheet
// and presses its first button, pictures the window that opens.
async function addinTabs(page: Page, info: TestInfo, ed: Frame, where: string, tabNames: string[], press: Record<string, string>) {
  for (const t of tabNames) {
    await probe(where, `addin ${t}`, async () => {
      await openSettings(page, ed)
      const it = itemExact(ed, t)
      if (!(await it.count())) return 'absent from the menu'
      await tap(page, it)
      // An entry for a single button presses it at once: no sheet, the
      // add-in's window (if it has one) opens.
      const sheet = await ed.locator('.actions-modal.modal-in').waitFor({ timeout: 6_000 }).then(() => true, () => false)
      if (!sheet) {
        await page.waitForTimeout(4000)
        const win = await ed.locator('.plugin-window-popup').count()
        await shot(page, info, `${where}-addin-${t.replace(/\W+/g, '')}`)
        if (win) await tap(page, ed.locator('.plugin-window-popup .plugin-window-close')).catch(() => {})
        await closeAll(page, ed)
        return { direct: true, window: win ? 'opened' : 'none' }
      }
      const list = await ed.locator('.actions-modal.modal-in .actions-button').allTextContents()
      await shot(page, info, `${where}-addin-${t.replace(/\W+/g, '')}`)
      const p = press[t]
      if (p) {
        await tap(page, ed.locator('.actions-modal.modal-in .actions-button', { hasText: p }).first())
        await page.waitForTimeout(4000)
        const win = ed.locator('.plugin-window-popup')
        const shown = await win.count()
        await shot(page, info, `${where}-addin-${t.replace(/\W+/g, '')}-${p.replace(/\W+/g, '')}`)
        if (shown) await tap(page, ed.locator('.plugin-window-popup .plugin-window-close')).catch(() => {})
        await page.waitForTimeout(800)
        return { list, pressed: p, window: shown ? 'opened' : 'none' }
      }
      await closeAll(page, ed)
      return { list }
    })
  }
}

// download presses a format in Download and reports what came back.
async function downloadAs(page: Page, info: TestInfo, ed: Frame, where: string, format: string, downloadTitle = 'Download') {
  await probe(where, `download ${format}`, async () => {
    await settingsTo(page, ed, downloadTitle)
    await page.waitForTimeout(800)
    const it = itemExact(ed, format)
    if (!(await it.count())) return 'format absent: ' + JSON.stringify(await texts(ed))
    const dl = page.waitForEvent('download', { timeout: 45_000 }).catch(() => null)
    const pop = page.context().waitForEvent('page', { timeout: 45_000 }).catch(() => null)
    await tap(page, it)
    await page.waitForTimeout(1500)
    // A conversion warning may ask first.
    const ok = ed.locator('.dialog.modal-in .dialog-button').filter({ hasText: /^(OK|Continue|Download)$/ }).first()
    let asked = ''
    if (await ok.count()) { asked = (await ed.locator('.dialog.modal-in').innerText()).replace(/\s+/g, ' ').slice(0, 160); await tap(page, ok, 200) }
    const d = await Promise.race([dl, pop.then((p) => (p ? { popup: p.url() } : null)), new Promise((r) => setTimeout(() => r('timeout'), 46_000))])
    await shot(page, info, `${where}-download-${format}`)
    await closeAll(page, ed)
    if (d && typeof d === 'object' && 'suggestedFilename' in (d as object)) {
      const f = d as { suggestedFilename(): string; path(): Promise<string | null> }
      const p = await f.path()
      const size = p ? readFileSync(p).length : 0
      return { asked, file: f.suggestedFilename(), size }
    }
    return { asked, result: d }
  })
}

// --- Word on a phone ---

// wordPhone walks Word on a phone: 'menus' the Add and Edit menus and
// inserting; 'rest' comments, find, review, settings, print, download,
// the add-ins; 'brief' the bar and menus' first level only (two tests,
// so neither runs past its time on a slow test machine).
async function wordPhone(browser: Browser, use: Parameters<Browser['newContext']>[0], info: TestInfo, where: string, mode: 'menus' | 'rest' | 'brief') {
  const s = await session(A)
  const doc = (await s.call('POST', '/office/new', { folder: '/', kind: 'document', name: `Phone W ${where} ${run}` })) as { id: number; path?: string; name?: string }
  log(where, 'doc', doc)
  const { ctx, page } = await person(browser, use, A, where)
  const ed = await openPhone(page, doc.id, where)
  await shot(page, info, `${where}-reader`)
  log(where, 'bar-reader', await bar(ed))
  // Hearth's own header above the editor.
  await probe(where, 'host-header', async () => page.locator('header button, header a, .office-bar button, .office-bar a').evaluateAll((ns) => ns.filter((n) => (n as HTMLElement).offsetParent !== null).map((n) => n.getAttribute('aria-label') || (n.textContent || '').trim()).filter(Boolean)))
  await startEditing(page, ed, where)
  await page.waitForTimeout(1500)
  log(where, 'bar-editing', await bar(ed))
  await shot(page, info, `${where}-editing`)

  // Typing, the keyboard's text size, spelling marks.
  await probe(where, 'type', async () => {
    await tapDoc(page, 0.2)
    await page.keyboard.type('The quick brwon fox jumps over teh lazy dog. ', { delay: 20 })
    await page.keyboard.press('Enter')
    await page.keyboard.type('Second line for the check.', { delay: 20 })
    await page.waitForTimeout(2500)
    await shot(page, info, `${where}-typed`)
    return 'typed'
  })
  await probe(where, 'keyboard', () => keyboardFacts(ed))
  await probe(where, 'outer-viewport', () => page.evaluate(() => document.querySelector('meta[name=viewport]')?.getAttribute('content')))

  // Undo and redo from the bar.
  await probe(where, 'undo-redo', async () => {
    const undo = barButton(ed, 'undo'), redo = barButton(ed, 'redo')
    if (!(await undo.count())) return 'no undo button in the bar'
    const h0 = await canvasSum(ed)
    await tap(page, undo)
    await page.waitForTimeout(1200)
    const h1 = await canvasSum(ed)
    await tap(page, redo)
    await page.waitForTimeout(1200)
    const h2 = await canvasSum(ed)
    return { undoChanged: h0 !== h1, redoChanged: h1 !== h2, redoBack: h2 === h0 }
  })

  // The Add and Edit menus.
  if (mode !== 'rest') await probe(where, 'add-menu', () => menuWalk(page, info, ed, where, 'plus', 'add', mode === 'menus' ? ['Image', 'Link', 'Break', 'Footnote', 'Table of Contents', 'Page Number', 'Comment'] : []))
  if (mode !== 'rest') await probe(where, 'edit-menu', async () => {
    await tapDoc(page, 0.2)
    await menuWalk(page, info, ed, where, 'edit-settings', 'edit', mode === 'menus' ? ['Fonts', 'Text', 'Paragraph', 'Styles'] : [])
  })

  const viaOther = async (name: string, steps: (string | RegExp)[], after?: () => Promise<unknown>) => probe(where, `insert-${name}`, async () => {
    await closeAll(page, ed)
    await tapDoc(page, 0.15)
    await tap(page, barButton(ed, 'plus'))
    await tap(page, tabIcon(ed, 'icon-add-other'), 300).catch(() => {})
    if (!(await itemExact(ed, steps[0] as string).count())) return 'absent: ' + JSON.stringify(await texts(ed))
    const h0 = await canvasSum(ed)
    for (const st of steps) {
      const loc = typeof st === 'string' ? itemExact(ed, st) : top(ed).locator('.list-button, .button, a', { hasText: st }).first()
      await tap(page, loc)
      await page.waitForTimeout(800)
    }
    const extra = after ? await after() : undefined
    await page.waitForTimeout(1500)
    await shot(page, info, `${where}-insert-${name}`)
    await closeAll(page, ed)
    return { drawn: h0 !== (await canvasSum(ed)), extra }
  })
  if (mode === 'menus') {
    // Inserting: a table, a page break, a footnote, a link, a comment.
    await probe(where, 'insert-table', async () => {
      await tapDoc(page, 0.2)
      await tap(page, barButton(ed, 'plus'))
      const h0 = await canvasSum(ed)
      await tap(page, tabIcon(ed, 'icon-add-table'), 300)
      const style = top(ed).locator('.table-styles li, .table-styles .row div, [class*=table-style] li').first()
      if (!(await style.count())) return 'no table styles: ' + JSON.stringify(await texts(ed))
      await tap(page, style)
      await page.waitForTimeout(1500)
      // A table size dialog may come first.
      const dlg = ed.locator('.dialog.modal-in')
      let asked = ''
      if (await dlg.count()) { asked = (await dlg.innerText()).replace(/\s+/g, ' '); await tap(page, dlg.locator('.dialog-button').last(), 200) }
      await page.waitForTimeout(1500)
      await closeAll(page, ed)
      await shot(page, info, `${where}-table`)
      return { asked, drawn: h0 !== (await canvasSum(ed)) }
    })
    await viaOther('page-break', ['Break', 'Page Break'])
    await viaOther('footnote', ['Footnote', /^Insert Footnote$/])
    await viaOther('link', ['Link'], async () => {
      const f = top(ed).locator('input').first()
      await f.fill('https://example.org/phone-check')
      const fs = await f.evaluate((n) => getComputedStyle(n).fontSize)
      const fonts = await top(ed).locator('input').evaluateAll((ns) => ns.map((n) => getComputedStyle(n).fontSize))
      await tap(page, top(ed).locator('a', { hasText: /^(Insert|Done)$/ }).last())
      return { linkFieldFont: fs, fonts }
    })
  }
  if (mode === 'rest') {
    await viaOther('comment', ['Comment'], async () => {
      await page.waitForTimeout(800)
      const t = await texts(ed)
      const area = ed.locator('.modal-in textarea').last()
      const fs = await area.evaluate((n) => getComputedStyle(n).fontSize).catch(() => 'no field')
      await area.fill('A comment from the phone')
      await shot(page, info, `${where}-comment-form`)
      await tap(page, ed.locator('.modal-in a', { hasText: /^(Done|Add|Save)$/ }).last())
      return { form: t, fieldFont: fs }
    })

    // Find and replace.
    await probe(where, 'find-replace', async () => {
      await settingsTo(page, ed, 'Find and Replace')
      const bar = ed.locator('.searchbar input').first()
      await expect(bar).toBeVisible({ timeout: 10_000 })
      await bar.fill('fox')
      await page.keyboard.press('Enter')
      await page.waitForTimeout(1500)
      const fs = await bar.evaluate((n) => getComputedStyle(n).fontSize)
      const fields = await ed.locator('.searchbar input:visible').count()
      await shot(page, info, `${where}-find`)
      // its settings (replace, match case)
      const cog = ed.locator('.searchbar a:visible, .searchbar .link:visible').first()
      let settings: string[] = []
      if (await cog.count()) { await tap(page, cog, 300); settings = await texts(ed); await shot(page, info, `${where}-find-settings`); await closeAll(page, ed) }
      await ed.locator('.searchbar .searchbar-disable-button, .searchbar a:has-text("Cancel")').first().click({ timeout: 3000 }).catch(() => {})
      return { fieldFont: fs, fields, settings }
    })

    // Collaboration: comments, review, tracked changes accepted.
    await probe(where, 'collaboration', async () => {
      await closeAll(page, ed)
      await tap(page, ed.locator('#btn-coauth').first())
      const t = await texts(ed)
      await shot(page, info, `${where}-coauth`)
      const out: Record<string, unknown> = { menu: t }
      for (const sub of ['Comments', 'Review']) {
        const it = itemExact(ed, sub)
        if (await it.count()) {
          await tap(page, it)
          out[sub] = await texts(ed)
          await shot(page, info, `${where}-coauth-${sub}`)
          await back(page, ed).catch(() => {})
        } else out[sub] = 'absent'
      }
      await closeAll(page, ed)
      return out
    })
    await probe(where, 'track-changes', async () => {
      await tap(page, ed.locator('#btn-coauth').first())
      await tap(page, itemExact(ed, 'Review'))
      const toggle = top(ed).locator('li', { hasText: 'Track Changes' }).locator('label.toggle, .toggle').first()
      await tap(page, toggle)
      await closeAll(page, ed)
      await tapDoc(page, 0.12)
      await page.keyboard.type(' TRACKED', { delay: 20 })
      await page.waitForTimeout(2000)
      await shot(page, info, `${where}-tracked`)
      const h0 = await canvasSum(ed)
      await tap(page, ed.locator('#btn-coauth').first())
      await tap(page, itemExact(ed, 'Review'))
      await tap(page, itemExact(ed, 'Accept all changes'))
      await page.waitForTimeout(1500)
      const dlg = ed.locator('.dialog.modal-in .dialog-button').last()
      if (await dlg.count()) await tap(page, dlg, 200)
      await closeAll(page, ed)
      await page.waitForTimeout(1500)
      await shot(page, info, `${where}-accepted`)
      // the toggle off again
      await tap(page, ed.locator('#btn-coauth').first())
      await tap(page, itemExact(ed, 'Review'))
      await tap(page, top(ed).locator('li', { hasText: 'Track Changes' }).locator('label.toggle, .toggle').first())
      await closeAll(page, ed)
      return { acceptChangedDrawing: h0 !== (await canvasSum(ed)) }
    })

    // The settings menu and its entries.
    await probe(where, 'settings-walk', () => settingsWalk(page, info, ed, where, ['Document Settings', 'Application Settings', 'Download', 'Document Info', 'Navigation', 'Protection', 'Help']))
    await probe(where, 'print', async () => {
      const pop = page.context().waitForEvent('page', { timeout: 20_000 }).catch(() => null)
      const dl = page.waitForEvent('download', { timeout: 20_000 }).catch(() => null)
      await settingsTo(page, ed, 'Print')
      const r = await Promise.race([pop.then((p) => (p ? 'popup ' + p.url() : null)), dl.then((d) => (d ? 'download ' + d.suggestedFilename() : null)), new Promise((r) => setTimeout(() => r('nothing in 20s'), 21_000))])
      await shot(page, info, `${where}-print`)
      await closeAll(page, ed)
      return r
    })
    await downloadAs(page, info, ed, where, 'PDF')
    await downloadAs(page, info, ed, where, 'DOCX')

    // The add-ins' tabs.
    await addinTabs(page, info, ed, where, ['Citations', 'AI Tools', 'Spelling and grammar', 'Thesaurus', 'Speech input', 'Help'], { 'AI Tools': 'Chat', Citations: 'Insert citation' })

  }
  return { ctx, page, ed, doc, s }
}

// --- Excel and PowerPoint on a phone ---

async function otherPhone(browser: Browser, use: Parameters<Browser['newContext']>[0], info: TestInfo, where: string, kind: 'spreadsheet' | 'presentation') {
  const s = await session(A)
  const doc = (await s.call('POST', '/office/new', { folder: '/', kind, name: `Phone ${kind[0].toUpperCase()} ${where} ${run}` })) as { id: number }
  const { ctx, page } = await person(browser, use, A, where)
  const ed = await openPhone(page, doc.id, where)
  await startEditing(page, ed, where)
  await page.waitForTimeout(1500)
  log(where, 'bar-editing', await bar(ed))
  await shot(page, info, `${where}-open`)
  await probe(where, 'type', async () => {
    // A cell or a title box takes typing after a double tap.
    const box = (await page.locator('.office-frame').boundingBox())!
    const at = kind === 'spreadsheet' ? { x: box.x + 60, y: box.y + 165 } : { x: box.x + box.width / 2, y: box.y + box.height * 0.3 }
    await page.touchscreen.tap(at.x, at.y)
    await page.waitForTimeout(150)
    await page.touchscreen.tap(at.x, at.y)
    await page.waitForTimeout(600)
    await page.keyboard.type(kind === 'spreadsheet' ? '42' : 'Phone slide title', { delay: 30 })
    if (kind === 'spreadsheet') await page.keyboard.press('Enter')
    await page.waitForTimeout(1500)
    await shot(page, info, `${where}-typed`)
    return 'typed'
  })
  await probe(where, 'keyboard', () => keyboardFacts(ed))
  await probe(where, 'undo-redo', async () => {
    const undo = barButton(ed, 'undo')
    return (await undo.count()) ? 'present' : 'absent'
  })
  await probe(where, 'add-menu', () => menuWalk(page, info, ed, where, 'plus', 'add', kind === 'spreadsheet' ? ['Image', 'Link', 'Comment', 'Sort and Filter'] : ['Image', 'Link', 'Table', 'Comment']))
  await probe(where, 'edit-menu', () => menuWalk(page, info, ed, where, 'edit-settings', 'edit', []))
  await probe(where, 'settings-walk', () => settingsWalk(page, info, ed, where, ['Spreadsheet Settings', 'Presentation Settings', 'Application Settings', 'Download', 'Collaboration']))
  await probe(where, 'find-replace', async () => {
    await settingsTo(page, ed, kind === 'spreadsheet' ? 'Find and Replace' : 'Find and Replace')
    const f = ed.locator('.searchbar input').first()
    await expect(f).toBeVisible({ timeout: 10_000 })
    await shot(page, info, `${where}-find`)
    return { fields: await ed.locator('.searchbar input:visible').count(), font: await f.evaluate((n) => getComputedStyle(n).fontSize) }
  })
  await probe(where, 'collaboration', async () => {
    await closeAll(page, ed)
    const c = ed.locator('#btn-coauth').first()
    if (!(await c.count())) return 'no collaboration button'
    await tap(page, c)
    const t = await texts(ed)
    await shot(page, info, `${where}-coauth`)
    await closeAll(page, ed)
    return t
  })
  await downloadAs(page, info, ed, where, 'PDF')
  await addinTabs(page, info, ed, where, ['AI Tools', 'Spelling and grammar', 'Thesaurus', 'Speech input', 'Help'], { 'AI Tools': 'Chat' })
  await ctx.close()
  await s.ctx.dispose()
}

// --- the desktop editor, for the comparison ---

async function desktopTabs(page: Page, info: TestInfo, where: string) {
  // The desktop editor's frame (the one with the ribbon), found afresh for
  // every step: the engine's page swaps its document while it loads.
  const frame = async () => {
    for (let i = 0; i < 120; i++) {
      for (const f of page.frames()) if (await f.locator('.ribtab').count().catch(() => 0)) return f
      await page.waitForTimeout(500)
    }
    throw new Error('no desktop editor frame')
  }
  await frame()
  // The add-ins add their tabs once they have started.
  await page.waitForTimeout(10_000)
  await dismiss(page)
  const tabs = (await (await frame()).locator('.ribtab:visible').allTextContents()).map((t) => t.trim()).filter(Boolean)
  log(where, 'tabs', tabs)
  for (const t of tabs) {
    if (t === 'File') continue
    await probe(where, `tab ${t}`, async () => {
      const f = await frame()
      await f.locator('.ribtab:visible', { hasText: new RegExp('^\\s*' + t + '\\s*$') }).first().click({ timeout: 10_000 })
      await page.waitForTimeout(700)
      const caps = await f.locator('.toolbar .panel.active .caption:visible').evaluateAll((ns) => [...new Set(ns.map((n) => (n.textContent || '').trim().replace(/\s+/g, ' ')).filter(Boolean))])
      await shot(page, info, `${where}-tab-${t.replace(/\W+/g, '')}`)
      return caps
    })
  }
  await probe(where, 'file-menu', async () => {
    const f = await frame()
    await f.locator('.ribtab:visible', { hasText: /^\s*File\s*$/ }).first().click({ timeout: 10_000 })
    await page.waitForTimeout(1000)
    const items = await f.locator('.panel-menu a:visible, .panel-menu .menu-item:visible, #panel-menu-file a:visible').evaluateAll((ns) => [...new Set(ns.map((n) => (n.textContent || '').trim()).filter(Boolean))].slice(0, 40))
    await shot(page, info, `${where}-file`)
    await page.keyboard.press('Escape')
    return items
  })
}


test('iPhone: Word in the phone editor, menus and inserting', async ({ browser }, info) => {
  test.skip(info.project.name !== 'iphone', 'the phone editor in WebKit')
  test.setTimeout(1_500_000)
  const w = await wordPhone(browser, info.project.use, info, 'ipW', 'menus')
  await w.ctx.close()
  await w.s.ctx.dispose()
})

test('iPhone: Word in the phone editor, review, settings and add-ins', async ({ browser }, info) => {
  test.skip(info.project.name !== 'iphone', 'the phone editor in WebKit')
  test.setTimeout(1_500_000)
  const w = await wordPhone(browser, info.project.use, info, 'ipR', 'rest')
  // A second editor opens the same document at desktop size: does the
  // phone show two?
  await probe('ipR', 'presence-desktop', async () => {
    // The same account at a desktop's size: a second editor in the
    // document, as a second person is.
    const b = await person(browser, { viewport: { width: 1280, height: 800 } }, A, 'ipW-2')
    await b.page.goto('/office/' + w.doc.id)
    const okOpen = await b.page.locator('.office-stage[data-loaded-ms]').isVisible({ timeout: 60_000 }).catch(() => false)
    await b.page.waitForTimeout(6000)
    await tap(w.page, w.ed.locator('#btn-coauth').first())
    const t = await texts(w.ed)
    const users = itemExact(w.ed, 'Users')
    let u: string[] = []
    if (await users.count()) { await tap(w.page, users); u = await texts(w.ed) }
    await shot(w.page, info, 'ipR-presence')
    await closeAll(w.page, w.ed)
    await b.ctx.close()
    return { bOpened: okOpen, menu: t, users: u }
  })
  // Last: on a phone Version History turns the editor into its history
  // mode (its own bar), so nothing after it would find the menu.
  await probe('ipR', 'version-history', async () => {
    await settingsTo(w.page, w.ed, 'Version History')
    await w.page.waitForTimeout(4000)
    await shot(w.page, info, 'ipR-version-history')
    return { modal: await texts(w.ed), bar: await bar(w.ed) }
  })
  // Hearth's own Share and version history, from the host page.
  await probe('ipR', 'host-page', async () => {
    // Version History shows Hearth's own details of the file: closed first
    await w.page.keyboard.press('Escape')
    await w.page.getByRole('button', { name: /back to files/i }).first().click()
    await w.page.waitForTimeout(3000)
    await shot(w.page, info, 'ipR-back-in-files')
    return w.page.url()
  })
  await w.ctx.close()
  await w.s.ctx.dispose()
})

test('iPhone: the same document open on a computer', async ({ browser }, info) => {
  test.skip(info.project.name !== 'iphone', 'the phone editor in WebKit')
  test.setTimeout(900_000)
  const w = await wordPhone(browser, info.project.use, info, 'ipC', 'brief')
  const b = await person(browser, { viewport: { width: 1280, height: 800 } }, A, 'ipC-2')
  const t0 = Date.now()
  await b.page.goto('/office/' + w.doc.id)
  const stage = b.page.locator('.office-stage[data-loaded-ms]')
  await stage.waitFor({ state: 'visible', timeout: 240_000 }).catch(() => {})
  await shot(b.page, info, 'ipC-computer')
  log('ipC', 'computer-ms', { wall: Date.now() - t0, engine: await stage.count() ? await stage.getAttribute('data-loaded-ms') : 'never' })
  await expect(stage).toBeVisible()
  await b.ctx.close()
  await w.ctx.close()
  await w.s.ctx.dispose()
})

test('iPhone: Excel in the phone editor', async ({ browser }, info) => {
  test.skip(info.project.name !== 'iphone', 'the phone editor in WebKit')
  test.setTimeout(900_000)
  await otherPhone(browser, info.project.use, info, 'ipX', 'spreadsheet')
})

test('iPhone: PowerPoint in the phone editor', async ({ browser }, info) => {
  test.skip(info.project.name !== 'iphone', 'the phone editor in WebKit')
  test.setTimeout(900_000)
  await otherPhone(browser, info.project.use, info, 'ipP', 'presentation')
})

test('iPhone: a large document', async ({ browser }, info) => {
  test.skip(info.project.name !== 'iphone', 'the phone editor in WebKit')
  test.setTimeout(600_000)
  const s = await session(A)
  const blank = (await s.call('POST', '/office/new', { folder: '/', kind: 'document', name: `Phone big blank ${run}` })) as { id: number; path?: string }
  log('ipBig', 'blank', blank)
  // the blank's bytes by its path
  const info2 = (await s.call('GET', `/files/by-id/${blank.id}`).catch(() => null)) as { path?: string } | null
  const path = blank.path ?? info2?.path ?? `/Phone big blank ${run}.docx`
  const b = await s.bytes(path)
  const big = largeDocx(b, 3000)
  log('ipBig', 'size', { bytes: big.length, paragraphs: 3000 })
  const up = await s.put(`/Phone big ${run}.docx`, big)
  const { ctx, page } = await person(browser, info.project.use, A, 'ipBig')
  const ed = await openPhone(page, up.id, 'ipBig')
  await shot(page, info, 'ipBig-open')
  await probe('ipBig', 'scroll', async () => {
    const t0 = Date.now()
    for (let i = 0; i < 10; i++) await page.mouse.wheel(0, 2000)
    await page.waitForTimeout(1500)
    await shot(page, info, 'ipBig-scrolled')
    return { ms: Date.now() - t0 }
  })
  await probe('ipBig', 'edit', async () => {
    await startEditing(page, ed, 'ipBig')
    await tapDoc(page, 0.3)
    await page.keyboard.type('Typed into the long document.', { delay: 20 })
    await page.waitForTimeout(1500)
    await shot(page, info, 'ipBig-typed')
    return 'typed'
  })
  await ctx.close()
  await s.ctx.dispose()
})

test('Pixel (Chromium mobile): Word in the phone editor', async ({ browser }, info) => {
  test.skip(info.project.name !== 'desktop', 'drawn in the desktop project (Chromium)')
  test.setTimeout(900_000)
  const { defaultBrowserType: _, ...pixel } = devices['Pixel 7']
  void _
  const w = await wordPhone(browser, pixel, info, 'pxW', 'brief')
  await probe('pxW', 'settings-walk', () => settingsWalk(w.page, info, w.ed, 'pxW', ['Download']))
  await addinTabs(w.page, info, w.ed, 'pxW', ['AI Tools', 'Citations'], { 'AI Tools': 'Chat' })
  await w.ctx.close()
  await w.s.ctx.dispose()
})

test('Desktop and iPad: the desktop editor\'s tabs', async ({ browser }, info) => {
  test.skip(info.project.name !== 'desktop', 'the desktop editor')
  test.setTimeout(1_200_000)
  const s = await session(A)
  const { defaultBrowserType: _, ...ipad } = devices['iPad Pro 11']
  void _
  for (const [where, use] of [['dk', { viewport: { width: 1440, height: 900 } }], ['iPad', ipad]] as const) {
    for (const kind of ['document', 'spreadsheet', 'presentation'] as const) {
      if (where === 'iPad' && kind !== 'document') continue
      await probe(`${where}-${kind[0]}`, 'walk', async () => {
        const doc = (await s.call('POST', '/office/new', { folder: '/', kind, name: `Desk ${where} ${kind[0]} ${run}` })) as { id: number }
        const { ctx, page } = await person(browser, use, A, where)
        await page.goto('/office/' + doc.id)
        log(`${where}-${kind[0]}`, 'loaded-ms', await loaded(page))
        await desktopTabs(page, info, `${where}-${kind[0]}`)
        await ctx.close()
      })
    }
  }
  await s.ctx.dispose()
})
