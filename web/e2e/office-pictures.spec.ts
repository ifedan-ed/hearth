// Pictures and links from Hearth's Files in the Office editor, against the
// real engine: "From Hearth" in Insert, Image opens Hearth's picker, the
// chosen pictures are in the document, saved and there when it is opened
// again, in all three editors; the Hearth file button puts in a link with
// the file's name; a link's visitor has neither. Skipped without the
// engine (E2E_OFFICE_URL). What may not go in: internal/httpapi
// officepictures_test.go.
import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { crc32, deflateSync } from 'node:zlib'
import { expect, test, type Frame, type Locator, type Page, type TestInfo } from '@playwright/test'
import { makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { dismiss, editor, loaded, session, type, until, zipPart } from './office-helpers'

test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engine (scripts/office-engines.sh up)')
test.setTimeout(240_000)

let bad: string[] = []
test.beforeEach(({ page }) => { bad = watchPolicy(page) })
test.afterEach(() => expect(bad, 'no policy violations on Hearth\'s pages').toEqual([]))

type Colour = [number, number, number]
const MAGENTA: Colour = [230, 0, 200]
const TEAL: Colour = [0, 170, 150]

// png is a picture of one colour, 480 by 320.
function png([r, g, b]: Colour, w = 480, h = 320): Buffer {
  const chunk = (type: string, data: Buffer) => {
    const body = Buffer.concat([Buffer.from(type), data]), out = Buffer.alloc(body.length + 8)
    out.writeUInt32BE(data.length, 0)
    body.copy(out, 4)
    out.writeUInt32BE(crc32(body), body.length + 4)
    return out
  }
  const head = Buffer.alloc(13)
  head.writeUInt32BE(w, 0); head.writeUInt32BE(h, 4); head[8] = 8; head[9] = 2
  const row = Buffer.concat([Buffer.from([0]), Buffer.concat(Array.from({ length: w }, () => Buffer.from([r, g, b])))])
  return Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), chunk('IHDR', head), chunk('IDAT', deflateSync(Buffer.concat(Array.from({ length: h }, () => row)))), chunk('IEND', Buffer.alloc(0))])
}

// media lists the pictures inside an Office file.
function media(b: Buffer): string[] {
  const dir = mkdtempSync(join(tmpdir(), 'office-e2e-'))
  try {
    writeFileSync(join(dir, 'f.zip'), b)
    return execFileSync('unzip', ['-Z1', join(dir, 'f.zip')], { stdio: ['ignore', 'pipe', 'ignore'] }).toString().split('\n').filter((n) => /\/media\/.+/.test(n))
  } catch {
    // Read while the save was writing it: read again.
    return []
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
}

// drawn is how much of the document's canvas is in a colour, in pixels.
const drawn = (f: Frame, c: Colour) => f.evaluate(([r, g, b]) => {
  let n = 0
  for (const cv of document.querySelectorAll('canvas')) {
    if (cv.width * cv.height < 10000 || !cv.offsetParent) continue
    const d = cv.getContext('2d')!.getImageData(0, 0, cv.width, cv.height).data
    for (let i = 0; i < d.length; i += 4) if (Math.abs(d[i] - r) + Math.abs(d[i + 1] - g) + Math.abs(d[i + 2] - b) < 24) n++
  }
  return n
}, c)

const IMAGE = '.slot-insertimage button:visible, #slot-btn-insimage button:visible, .slot-insertimg button:visible'
const insertTab = (ed: Frame) => ed.locator('.ribtab', { hasText: /^\s*Insert\s*$/ }).click()
const picker = (page: Page, name: string) => page.getByRole('dialog', { name })

// fromHearth opens Insert, Image, From Hearth and the picker's folders.
async function fromHearth(page: Page, ed: Frame, info: TestInfo, name?: string) {
  await insertTab(ed)
  await ed.locator(IMAGE).first().click()
  const entry = ed.locator('.dropdown-menu li:visible', { hasText: /from hearth/i })
  await expect(entry).toBeVisible()
  if (name) await shot(page, info, name)
  await entry.click()
  const dlg = picker(page, 'Image from Hearth')
  await dlg.getByRole('tab', { name: 'Folders' }).click()
  return dlg
}

const editors = [
  { kind: 'document', file: 'Report.docx', rels: 'word/_rels/document.xml.rels' },
  { kind: 'spreadsheet', file: 'Figures.xlsx', rels: 'xl/worksheets/_rels/sheet1.xml.rels' },
  { kind: 'presentation', file: 'Slides.pptx', rels: 'ppt/slides/_rels/slide1.xml.rels' },
]
for (const { kind, file, rels } of editors) {
  test(`pictures and a link from Hearth in a ${kind}`, async ({ page, baseURL }, info) => {
    test.skip(info.project.name !== 'desktop', 'the desktop editors; the phone ones have a test of their own')
    const who = unique(info, 'ofp' + kind[0])
    await makeUser(baseURL!, who, { displayName: 'Alex Morgan' })
    const api = await session(baseURL!, who)
    await api.put('/Pink.png', png(MAGENTA))
    await api.put('/Teal.png', png(TEAL))
    await api.put('/Notes.txt', Buffer.from('words'))
    await api.put('/Budget.pdf', Buffer.from('%PDF-1.4\n'))
    await api.put('/Photo.heic', readFileSync('../internal/imageops/testdata/scene.heic'))
    const doc = await api.json('POST', '/office/new', { folder: '/', kind, name: file.replace(/\..*/, '') })
    await signIn(page, who, password)
    await signedIn(page)
    const open = async () => {
      await page.goto(`/office/${doc.id}`)
      await loaded(page)
      const ed = await editor(page)
      await dismiss(page)
      return ed
    }
    let ed = await open()

    // Pictures only, and two at once.
    let dlg = await fromHearth(page, ed, info, `office-pictures-${kind}-menu`)
    await expect(dlg.getByRole('option', { name: /Pink\.png/ })).toBeVisible()
    await expect(dlg.getByRole('option', { name: /Notes\.txt|Budget\.pdf|Report|Figures|Slides/ })).toHaveCount(0)
    await dlg.getByRole('option', { name: /Pink\.png/ }).click()
    await dlg.getByRole('option', { name: /Teal\.png/ }).click()
    await shot(page, info, `office-pictures-${kind}-picker`)
    await dlg.getByRole('button', { name: 'Insert 2' }).click()
    await expect(dlg).toHaveCount(0)
    await expect.poll(() => drawn(ed, TEAL), { timeout: 30_000 }).toBeGreaterThan(5_000)
    await shot(page, info, `office-pictures-${kind}-inserted`)

    // A kind office programs do not show goes in as one they do.
    dlg = await fromHearth(page, ed, info)
    await dlg.getByRole('option', { name: /Photo\.heic/ }).click()
    await dlg.getByRole('button', { name: 'Insert', exact: true }).click()
    await expect(dlg).toHaveCount(0, { timeout: 30_000 })
    // Ctrl+S goes to the editor: the keyboard is back in the document.
    expect(await until(async () => {
      await page.keyboard.press('Control+s')
      return media(await api.bytes('/' + file)).length >= 3
    }, 90_000), 'three pictures in the saved file').toBe(true)
    expect(media(await api.bytes('/' + file)).join(' ')).not.toMatch(/heic/i)

    // Opened again, they are there.
    ed = await open()
    await expect.poll(async () => await drawn(ed, TEAL) + await drawn(ed, MAGENTA), { timeout: 30_000 }).toBeGreaterThan(5_000)
    await shot(page, info, `office-pictures-${kind}-reopened`)

    // Any other file goes in as a link with its name, where the editor's
    // own Link may.
    if (kind === 'presentation') await expect(ed.locator('#slot-btn-smartpicker button')).toHaveClass(/disabled/)
    const pdf = await api.json('GET', '/files/stat?path=/Budget.pdf')
    if (kind === 'presentation') {
      // A link needs a place for text: the title's box.
      const box = (await page.locator('.office-frame').boundingBox())!
      await page.mouse.dblclick(box.x + box.width * 0.55, box.y + box.height * 0.42)
    }
    await insertTab(ed)
    await ed.locator('#slot-btn-smartpicker button').click()
    dlg = picker(page, 'Link to a file')
    await dlg.getByRole('tab', { name: 'Folders' }).click()
    await dlg.getByRole('option', { name: /Budget\.pdf/ }).click()
    await expect(dlg).toHaveCount(0)
    expect(await until(async () => {
      await page.keyboard.press('Control+s')
      return zipPart(await api.bytes('/' + file), rels).includes(`/files/id/${pdf.id}"`)
    }, 90_000), 'the link in the saved file').toBe(true)
    await shot(page, info, `office-pictures-${kind}-link`)
    await api.ctx.dispose()
  })
}

test('a link\'s visitor who may edit has no Files to pick from', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'the desktop editor')
  const who = unique(info, 'ofpl')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Flyer' })
  const link = await api.json('POST', '/shares', { path: '/Flyer.docx', type: 'link', permissions: 3 })
  await page.goto(`/s/${link.token}`)
  await page.getByRole('button', { name: 'Open to edit' }).click()
  await page.getByLabel('Your name').fill('Visiting Vera')
  await page.getByRole('button', { name: 'Open', exact: true }).click()
  await loaded(page)
  const ed = await editor(page)
  await dismiss(page)
  await insertTab(ed)
  await ed.locator(IMAGE).first().click()
  await expect(ed.locator('.dropdown-menu li:visible', { hasText: /from file/i })).toBeVisible()
  await expect(ed.locator('.dropdown-menu li:visible', { hasText: /hearth|storage/i })).toHaveCount(0)
  await expect(ed.locator('#slot-btn-smartpicker button:visible')).toHaveCount(0)
  await api.ctx.dispose()
})

test('a picture from Hearth in the phone editor', async ({ page, baseURL }, info) => {
  test.skip(info.project.name.startsWith('desktop'), 'the phone editor')
  const who = unique(info, 'ofpp')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  await api.put('/Teal.png', png(TEAL))
  // A presentation opens ready to edit on a phone.
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'presentation', name: 'Slides' })
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto(`/office/${doc.id}`)
  await loaded(page)
  const ed = await editor(page)
  await dismiss(page)
  // By place, as a finger does: the icons lie over their links.
  const tap = async (l: Locator) => {
    await expect(l).toBeVisible()
    await page.waitForTimeout(700)
    const b = (await l.boundingBox())!
    await page.touchscreen.tap(b.x + b.width / 2, b.y + b.height / 2)
  }
  const icon = (within: string, frag: string) => ed.locator(`${within} a:has(use[href*="${frag}"]), ${within} a:has(use[*|href*="${frag}"])`).first()
  await tap(icon('.navbar', 'plus'))
  await tap(icon('.modal-in', 'icon-add-other'))
  await tap(ed.locator('.modal-in li:visible', { hasText: /^\s*Image\s*$/ }).first())
  await tap(ed.locator('.modal-in li:visible', { hasText: /from hearth/i }).first())
  const dlg = picker(page, 'Image from Hearth')
  await dlg.getByRole('tab', { name: 'Folders' }).click()
  await dlg.getByRole('option', { name: /Teal\.png/ }).click()
  await shot(page, info, 'office-pictures-phone-picker')
  await dlg.getByRole('button', { name: 'Insert', exact: true }).click()
  await expect(dlg).toHaveCount(0)
  await expect.poll(() => drawn(ed, TEAL), { timeout: 30_000 }).toBeGreaterThan(5_000)
  await shot(page, info, 'office-pictures-phone-inserted')
  // The engine writes the file back once the editor is closed.
  await page.getByRole('button', { name: /back to files/i }).first().click()
  expect(await until(async () => media(await api.bytes('/Slides.pptx')).length > 0, 90_000)).toBe(true)
  await api.ctx.dispose()
})

// The manual's picture of it (docs/manual/images, web/scripts/docs-images.mjs).
test('the manual\'s picture', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'the manual shows the computer layout')
  const who = unique(info, 'ofpm')
  await makeUser(baseURL!, who, { displayName: 'Alex Morgan' })
  const api = await session(baseURL!, who)
  const fx = (name: string) => readFileSync(join(import.meta.dirname, 'fixtures', name))
  await api.put('/Evening on the coast.png', fx('sunset.png'))
  await api.put('/Reception.jpg', fx('bg-light.jpg'))
  await api.put('/Waiting room.jpg', fx('bg-busy.jpg'))
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Newsletter' })
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto(`/office/${doc.id}`)
  await loaded(page)
  const ed = await editor(page)
  await dismiss(page)
  await type(page, 'Our new waiting room is open')
  const dlg = await fromHearth(page, ed, info)
  await dlg.getByRole('option', { name: /Waiting room/ }).click()
  await shot(page, info, 'office-from-hearth')
  await api.ctx.dispose()
})
