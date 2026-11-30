// Presentations Hearth draws (internal/slides), opened in Hearth Office:
// the corpus of every theme and kind (internal/slides/slidestest, written
// as .pptx by `SLIDES_CORPUS_OUT=<dir> go test ./internal/slides/slidestest
// -run WriteTheCorpus`) is uploaded, each file opened in the editor and
// every slide screenshotted for a person to look at; one is edited (a
// title typed into) and saved, and the saved file holds the edit and still
// opens. Skipped without the engines (E2E_OFFICE_URL) or the corpus
// (E2E_SLIDES_DIR). E2E_SLIDES_SHOTS names where the slides' pictures go
// (by default the test's own output).
import { execFileSync } from 'node:child_process'
import { mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync, mkdtempSync } from 'node:fs'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import { expect, test, type Page } from '@playwright/test'
import { makeUser, password, signIn, signedIn, unique } from './helpers'
import { dismiss, editor, loaded, session, until } from './office-helpers'

const dir = process.env.E2E_SLIDES_DIR ?? ''
test.skip(!process.env.E2E_OFFICE_URL || !dir, 'needs the office engines and the corpus (E2E_SLIDES_DIR)')
test.setTimeout(2_400_000)

// slideXML is one slide's XML of a .pptx.
function slideXML(b: Buffer, n: number): string {
  const d = mkdtempSync(join(tmpdir(), 'slides-e2e-'))
  try {
    writeFileSync(join(d, 'p.pptx'), b)
    return execFileSync('unzip', ['-p', join(d, 'p.pptx'), `ppt/slides/slide${n}.xml`], { maxBuffer: 1 << 26 }).toString()
  } finally {
    rmSync(d, { recursive: true, force: true })
  }
}

// slides is how many slides a .pptx has.
function slides(b: Buffer): number {
  const d = mkdtempSync(join(tmpdir(), 'slides-e2e-'))
  try {
    writeFileSync(join(d, 'p.pptx'), b)
    return execFileSync('unzip', ['-Z1', join(d, 'p.pptx')]).toString().split('\n').filter((n) => /^ppt\/slides\/slide\d+\.xml$/.test(n)).length
  } finally {
    rmSync(d, { recursive: true, force: true })
  }
}

// open opens a file in the editor and waits for its slides to be drawn.
async function open(page: Page, id: number) {
  await page.goto(`/office/${id}`)
  await loaded(page)
  await editor(page)
  await dismiss(page)
}

test('every corpus presentation opens in Hearth Office; each slide shot', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'once, at desktop width')
  const who = unique(info, 'sld')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  await signIn(page, who, password)
  await signedIn(page)
  const shots = process.env.E2E_SLIDES_SHOTS ?? info.outputPath('slides')
  for (const name of readdirSync(dir).filter((n) => n.endsWith('.pptx')).sort()) {
    const data = readFileSync(join(dir, name))
    const { id } = await api.put('/' + name, data)
    await open(page, id)
    const frame = page.locator('.office-frame')
    const n = slides(data)
    const out = join(shots, name.replace(/\.pptx$/, ''))
    mkdirSync(out, { recursive: true })
    // The editor shows one slide at a time; PageDown in its slide list
    // goes to the next. The first slide is drawn as it opens.
    const box = (await frame.boundingBox())!
    for (let i = 1; i <= n; i++) {
      if (i > 1) {
        await page.keyboard.press('PageDown')
        await page.waitForTimeout(700)
      } else {
        // Focus the slide list (the thumbnails at the left), not a shape.
        await page.mouse.click(box.x + 60, box.y + box.height * 0.35)
        await page.waitForTimeout(500)
      }
      await page.screenshot({ path: join(out, `slide-${String(i).padStart(2, '0')}.png`) })
    }
  }
  await api.ctx.dispose()
})

test('a presentation edited in Hearth Office saves the edit and opens again', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'once, at desktop width')
  const who = unique(info, 'sle')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  await signIn(page, who, password)
  await signedIn(page)
  const { id } = await api.put('/Edited.pptx', readFileSync(join(dir, 'hearth-longest.pptx')))
  await open(page, id)
  // Into the title of slide 1 (the middle of the slide, right of the
  // slide list): a double click on a word puts the caret in it, Home goes
  // to the line's start.
  const box = (await page.locator('.office-frame').boundingBox())!
  await editor(page)
  await page.mouse.dblclick(box.x + box.width * 0.5, box.y + box.height * 0.47)
  await page.keyboard.press('Home')
  await page.keyboard.type('Edited ', { delay: 30 })
  await page.keyboard.press('Control+s')
  expect(await until(async () => slideXML(await api.bytes('/Edited.pptx'), 1).includes('Edited'))).toBe(true)
  // Still a presentation the editor opens, with every slide.
  const saved = await api.bytes('/Edited.pptx')
  expect(slides(saved)).toBe(slides(readFileSync(join(dir, 'hearth-longest.pptx'))))
  await open(page, id)
  await page.screenshot({ path: info.outputPath('edited.png') })
  await api.ctx.dispose()
})
