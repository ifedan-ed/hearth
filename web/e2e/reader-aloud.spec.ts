// Read aloud's starting places and order, and choosing a voice, at
// desktop, phone and on an iPhone (WebKit), with the stand-in model
// (E2E_COPILOT_STANDIN; its speech is silence as long as the sentence):
// a two-column PDF whose file draws its lines across both columns is
// read column by column; while reading, a click or tap on a sentence
// reads from there; Read from here on a selection starts there; the
// voice is a list with Play sample for a model whose voices are known,
// and a typed name, tried when saved, for one whose are not.
import { expect, test, type Page, type Request, type TestInfo } from '@playwright/test'
import { adminPassword, gotoSettings, isPhone, makeUser, password, shot, signIn, signedIn, unique, uploadFile } from './helpers'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { makeEpub } from './epubgen'
import { bookPages, makePdf } from './pdfgen'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'needs the stand-in model (E2E_COPILOT_STANDIN=1)')

// The sentences of the two columns, three lines each, one sentence a line.
const LEFT = ['Alpha begins the left column here.', 'Bravo follows in the left column.', 'Charlie ends the left column now.']
const RIGHT = ['Delta opens the right column here.', 'Echo is second in the right column.', 'Foxtrot closes the right column.']

// twoColumns is a one-page PDF whose content draws each line of the left
// column and then the same line of the right, across the page, as some
// publishers' files do: a reader following the file's order reads
// Alpha, Delta, Bravo, Echo.
function twoColumns(): Buffer {
  const esc = (s: string) => s.replace(/[\\()]/g, (c) => '\\' + c)
  let content = 'BT /F1 11 Tf\n'
  for (let i = 0; i < 3; i++) {
    const y = 700 - i * 16
    content += `1 0 0 1 56 ${y} Tm (${esc(LEFT[i])}) Tj\n1 0 0 1 316 ${y} Tm (${esc(RIGHT[i])}) Tj\n`
  }
  content += 'ET\n'
  const objects = [
    '<< /Type /Catalog /Pages 2 0 R >>',
    '<< /Type /Pages /Kids [3 0 R] /Count 1 >>',
    '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>',
    '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>',
    `<< /Length ${content.length} >>\nstream\n${content}endstream`,
  ]
  let pdf = '%PDF-1.4\n'
  const offsets: number[] = []
  objects.forEach((o, i) => {
    offsets.push(pdf.length)
    pdf += `${i + 1} 0 obj\n${o}\nendobj\n`
  })
  const xref = pdf.length
  pdf += `xref\n0 ${objects.length + 1}\n0000000000 65535 f \n${offsets.map((o) => String(o).padStart(10, '0') + ' 00000 n \n').join('')}`
  pdf += `trailer\n<< /Size ${objects.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`
  return Buffer.from(pdf, 'latin1')
}

// spoken lists the texts sent to be read aloud, in the order asked.
function spoken(page: Page): string[] {
  const out: string[] = []
  page.on('request', (r: Request) => {
    if (r.url().endsWith('/api/v1/reader/speech') && r.method() === 'POST') out.push((r.postDataJSON() as { text: string }).text)
  })
  return out
}

// speaking is the text of the sentence marked as being read.
const speaking = (page: Page) => page.evaluate(() => {
  const h = (CSS as unknown as { highlights: Map<string, Iterable<Range>> }).highlights.get('reader-speaking')
  return h ? [...h].map((r) => r.toString()).join(' ').replace(/\s+/g, ' ').trim() : ''
})

async function reader(page: Page, info: TestInfo, base: string) {
  const name = unique(info, base)
  await makeUser(info.project.use.baseURL!, name)
  return name
}

// tapOn clicks, or on a touch screen taps, the middle of the text layer's
// piece holding text.
async function tapOn(page: Page, info: TestInfo, text: string) {
  const span = page.locator('.rpdf-page[data-page="1"] .textLayer span', { hasText: text }).first()
  if (info.project.use.hasTouch) await span.tap()
  else await span.click()
}

test('a two-column PDF drawn across the page is read column by column; a tap reads from there', async ({ page, baseURL }, info) => {
  const name = await reader(page, info, 'ac')
  const id = await uploadFile(baseURL!, name, '/columns.pdf', twoColumns())
  await signIn(page, name, password)
  await signedIn(page)
  const asked = spoken(page)
  await page.goto(`/reader/${id}`)
  const layer = page.locator('.rpdf-page[data-page="1"] .textLayer')
  await expect(layer).toContainText('Foxtrot')
  // The file's own order crosses the columns.
  expect(await layer.locator('span').evaluateAll((s) => s.map((e) => e.textContent).filter((t) => t?.trim()).slice(0, 2))).toEqual([LEFT[0], RIGHT[0]])

  const t0 = Date.now()
  // Under 480 px Read aloud is in the bar's More menu.
  if (await page.getByRole('button', { name: 'Read aloud' }).count()) await page.getByRole('button', { name: 'Read aloud' }).click()
  else { await page.getByRole('button', { name: 'More', exact: true }).click(); await page.getByRole('menuitem', { name: 'Read aloud' }).click() }
  const player = page.getByRole('group', { name: 'Read aloud' })
  await expect(player.getByRole('button', { name: 'Pause' })).toBeEnabled()
  const first = Date.now() - t0
  await expect.poll(() => speaking(page)).toBe(LEFT[0])
  await shot(page, info, 'aloud-01-columns')
  // In reading order: the left column, then the right.
  await expect.poll(() => asked.length, { timeout: 20_000 }).toBeGreaterThanOrEqual(4)
  expect(asked.slice(0, 4)).toEqual([LEFT[0], LEFT[1], LEFT[2], RIGHT[0]])

  // A click or tap on a sentence reads from there, the player staying up.
  await tapOn(page, info, RIGHT[1])
  // Polled often: a sentence is marked for about a second and a half.
  await expect.poll(() => speaking(page), { intervals: [100] }).toBe(RIGHT[1])
  await expect(player).toBeVisible()
  // Taken at once, not through shot(): its wait for a quiet network (up to
  // 5 s, and the speech keeps it busy) outlasted the last two sentences
  // (about 1.4 s each), so the reading had ended before Foxtrot was looked
  // for (GitHub, every run since 2026-12-01).
  await page.screenshot({ path: `screenshots/${info.project.name}/aloud-02-tapped.png`, fullPage: true })
  await expect.poll(() => speaking(page), { timeout: 10_000, intervals: [100] }).toBe(RIGHT[2])
  await player.getByRole('button', { name: 'Stop reading' }).click()
  await expect(player).toBeHidden()
  // Not reading: a tap starts nothing.
  const before = asked.length
  await tapOn(page, info, LEFT[1])
  await page.waitForTimeout(400)
  expect(asked.length).toBe(before)
  await expect(player).toBeHidden()
  console.log(`read aloud (${info.project.name}): first word ${first} ms after the press`)
})

test('Read from here on a selection, in a PDF and a book', async ({ page, baseURL }, info) => {
  const name = await reader(page, info, 'as')
  const pdf = await uploadFile(baseURL!, name, '/columns.pdf', twoColumns())
  const book = await uploadFile(baseURL!, name, '/book.epub', readFileSync(fileURLToPath(new URL('fixtures/book.epub', import.meta.url))))
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${pdf}`)
  await expect(page.locator('.rpdf-page[data-page="1"] .textLayer')).toContainText('Echo')
  await select(page, '.rpdf-page[data-page="1"] .textLayer', 'second in the right')
  const bar = page.getByRole('toolbar', { name: 'Highlight' })
  await expect(bar.getByRole('button', { name: 'Read from here' })).toBeVisible()
  await shot(page, info, 'aloud-03-selection')
  await bar.getByRole('button', { name: 'Read from here' }).click()
  await expect.poll(() => speaking(page)).toBe(RIGHT[1])
  await expect(bar).toBeHidden()
  await page.getByRole('group', { name: 'Read aloud' }).getByRole('button', { name: 'Stop reading' }).click()

  // A book: from the selected sentence, within the chapter.
  await page.goto(`/reader/${book}`)
  const article = page.getByRole('article', { name: 'Chapter' })
  await page.getByRole('button', { name: 'Contents', exact: true }).click()
  const toc = page.getByRole('complementary', { name: 'Contents' })
  await toc.getByRole('treeitem', { name: 'BIBLIOGRAPHY', exact: true }).click()
  if (await toc.isVisible()) await page.getByRole('button', { name: 'Close sidebar' }).click()
  await expect(article).toContainText('Wizard of Oz')
  await select(page, '.reader-page', 'Wizard of Oz')
  await page.getByRole('toolbar', { name: 'Highlight' }).getByRole('button', { name: 'Read from here' }).click()
  await expect.poll(() => speaking(page)).toContain('Wizard of Oz')
  // While reading, a tap on another paragraph moves there.
  const target = article.locator('p').filter({ hasText: 'Andersen' }).first()
  const want = await target.evaluate((p) => p.textContent!.replace(/\s+/g, ' ').trim().slice(0, 12))
  if (info.project.use.hasTouch) await target.tap({ position: { x: 8, y: 6 } })
  else await target.click({ position: { x: 8, y: 6 } })
  await expect.poll(() => speaking(page)).toContain(want)
  await shot(page, info, 'aloud-04-book')
  await page.getByRole('group', { name: 'Read aloud' }).getByRole('button', { name: 'Stop reading' }).click()
})

// select selects the first occurrence of text inside root (a CSS
// selector) as a person dragging over it would.
async function select(page: Page, root: string, text: string) {
  await page.evaluate(([sel, want]) => {
    const el = document.querySelector(sel)!
    const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
    for (let n = walk.nextNode(); n; n = walk.nextNode()) {
      const at = (n as Text).data.indexOf(want)
      if (at < 0) continue
      const r = document.createRange()
      r.setStart(n, at)
      r.setEnd(n, at + want.length)
      ;(n.parentElement as HTMLElement).scrollIntoView({ block: 'center' })
      getSelection()!.removeAllRanges()
      getSelection()!.addRange(r)
      return
    }
    throw new Error('text not found: ' + want)
  }, [root, text])
}

test('the voice: a list with Play sample, or a typed name tried when saved', async ({ page }, info) => {
  const name = await reader(page, info, 'av')
  await signIn(page, name, password)
  await signedIn(page)
  await gotoSettings(page, 'Reader')
  const model = page.getByLabel('Read-aloud model')
  await model.selectOption('openrouter-kokoro-82m-tts')
  const voice = page.getByLabel('Voice', { exact: true })
  await expect(voice).toHaveValue('af_heart')
  await expect(voice.locator('option')).toHaveCount(54)
  await expect(voice.locator('option', { hasText: 'George, British English, man' })).toHaveCount(1)
  await voice.selectOption('bm_george')
  await expect(page.getByText('Saved', { exact: true }).last()).toBeVisible()
  // Play sample: the sentence in that voice.
  const sampled = page.waitForResponse((r) => r.url().endsWith('/api/v1/reader/voices/sample'))
  await page.getByRole('button', { name: 'Play sample' }).click()
  const res = await sampled
  expect(res.status()).toBe(200)
  expect(res.request().postDataJSON()).toEqual({ model: 'openrouter-kokoro-82m-tts', voice: 'bm_george' })
  await expect(page.getByRole('button', { name: 'Stop' })).toBeVisible()
  await shot(page, info, 'aloud-10-voice-list')
  await page.reload()
  await expect(page.getByLabel('Voice', { exact: true })).toHaveValue('bm_george')

  // A model whose voices are not known: typed, refused when the model
  // refuses it, kept when it speaks.
  await page.getByLabel('Read-aloud model').selectOption('standin-voice-tts')
  const typed = page.getByRole('textbox', { name: 'Voice' })
  await typed.fill('baritone')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByText(/refused the voice baritone/)).toBeVisible()
  await shot(page, info, 'aloud-11-voice-refused')
  await typed.fill('alto')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByText('Saved', { exact: true }).last()).toBeVisible()
  await page.reload()
  await expect(page.getByRole('textbox', { name: 'Voice' })).toHaveValue('alto')
  await shot(page, info, 'aloud-12-voice-typed')
})

test('the admins\' default voice is a list too', async ({ page }, info) => {
  test.skip(isPhone(info) && info.project.name !== 'iphone', 'checked at desktop and on the iPhone')
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/reader')
  const voice = page.getByLabel('Default voice')
  await expect(voice).toHaveValue('af_heart')
  await expect(voice.locator('option')).toHaveCount(54)
  await expect(page.getByRole('button', { name: 'Play sample' })).toBeVisible()
  await shot(page, info, 'aloud-20-admin')
})

// silence is a short WAV of silence (8 kHz, mono, 16 bits): the speech
// stood in for, so a run reads many sentences quickly.
function silence(ms: number): Buffer {
  const n = Math.round(8 * ms)
  const b = Buffer.alloc(44 + n * 2)
  b.write('RIFF', 0); b.writeUInt32LE(36 + n * 2, 4); b.write('WAVE', 8); b.write('fmt ', 12)
  b.writeUInt32LE(16, 16); b.writeUInt16LE(1, 20); b.writeUInt16LE(1, 22); b.writeUInt32LE(8000, 24)
  b.writeUInt32LE(16000, 28); b.writeUInt16LE(2, 32); b.writeUInt16LE(16, 34); b.write('data', 36); b.writeUInt32LE(n * 2, 40)
  return b
}

// The next chapter's words are fetched while the last sentences of this
// one are read: the view stays with what is read, and goes on with it.
test('a book read aloud turns to the next chapter when reading comes to it', async ({ page, baseURL }, info) => {
  const name = await reader(page, info, 'rc')
  const line = (n: number, s: string) => `Chapter ${n} has a ${s} sentence of some length.`
  const id = await uploadFile(baseURL!, name, '/three.epub', makeEpub('Three', [1, 2, 3].map((n) => ({ file: `ch${n}.xhtml`, title: `Part ${n}`, body: `<p>${line(n, 'first')}</p>\n<p>${line(n, 'second')}</p>` }))))
  const asked: string[] = []
  await page.route('**/api/v1/reader/speech', async (r) => {
    asked.push((r.request().postDataJSON() as { text: string }).text)
    await r.fulfill({ body: silence(4000), contentType: 'audio/wav' })
  })
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${id}`)
  const article = page.getByRole('article', { name: 'Chapter' })
  await expect(article).toContainText(line(1, 'first'))
  if (await page.getByRole('button', { name: 'Read aloud' }).count()) await page.getByRole('button', { name: 'Read aloud' }).click()
  else { await page.getByRole('button', { name: 'More', exact: true }).click(); await page.getByRole('menuitem', { name: 'Read aloud' }).click() }
  // Words of the second chapter are asked for with the first on screen.
  await expect.poll(() => asked.some((t) => t.includes('Chapter 2'))).toBe(true)
  await expect(article).toContainText(line(1, 'second'))
  expect(await speaking(page)).toContain('Chapter 1')
  // Turning the page while it reads does not stop it at the chapter's end.
  await page.getByRole('button', { name: 'Next chapter' }).click()
  await expect.poll(() => speaking(page), { timeout: 20_000, intervals: [100] }).toContain(line(2, 'second'))
  await expect(article).toContainText(line(2, 'second'))
  await expect.poll(() => speaking(page), { timeout: 20_000, intervals: [100] }).toContain(line(3, 'first'))
  await expect(article).toContainText(line(3, 'first'))
})

// In the background: with the tab hidden (as with a phone's screen
// locked), reading goes on across the pages, a page it reaches is read
// for its words without being drawn, and drawn when seen again; the
// system's player (the lock screen) shows the book and its state.
test('read aloud goes on in the background, with the system\'s player', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const name = await reader(page, info, 'rb')
  const id = await uploadFile(baseURL!, name, '/six.pdf', makePdf(bookPages(6, 2)))
  const asked: string[] = []
  await page.route('**/api/v1/reader/speech', async (r) => {
    asked.push((r.request().postDataJSON() as { text: string }).text)
    await r.fulfill({ body: silence(150), contentType: 'audio/wav' })
  })
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${id}`)
  await expect(page.locator('.rpdf-page[data-page="1"] .textLayer span').first()).toBeAttached()
  if (await page.getByRole('button', { name: 'Read aloud' }).count()) await page.getByRole('button', { name: 'Read aloud' }).click()
  else { await page.getByRole('button', { name: 'More', exact: true }).click(); await page.getByRole('menuitem', { name: 'Read aloud' }).click() }
  await expect(page.getByRole('group', { name: 'Read aloud' })).toBeVisible()
  await expect.poll(() => page.evaluate(() => navigator.mediaSession?.playbackState)).toBe('playing')
  expect(await page.evaluate(() => navigator.mediaSession?.metadata?.title)).toBeTruthy()

  // Hidden, as with the screen locked.
  await page.evaluate(() => {
    Object.defineProperty(document, 'hidden', { value: true, configurable: true })
    Object.defineProperty(document, 'visibilityState', { value: 'hidden', configurable: true })
    document.dispatchEvent(new Event('visibilitychange'))
  })
  await expect.poll(() => asked.some((t) => t.startsWith('Page 6,')), { timeout: 120_000 }).toBe(true)
  // The last page was read for its words, not drawn.
  const last = page.locator('.rpdf-page[data-page="6"]')
  await expect(last.locator('.textLayer')).toBeAttached()
  expect(await last.locator('canvas').count()).toBe(0)
  // Seen again: drawn.
  await page.evaluate(() => {
    Object.defineProperty(document, 'hidden', { value: false, configurable: true })
    Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
    document.dispatchEvent(new Event('visibilitychange'))
  })
  await expect(last.locator('canvas').first()).toBeAttached({ timeout: 15_000 })
})
