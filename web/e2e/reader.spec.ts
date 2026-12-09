// The readers end to end, at desktop and phone width: an EPUB opened from
// Files (contents, highlights, a note, reading settings, progress kept
// across a reload), a PDF in the reading view (text layer, a highlight,
// zoom), the Library, the settings, and read aloud through the real
// LiteLLM (with E2E_LITELLM_KEY_FILE; skipped without).
//
// fixtures/book.epub is IDPF's epub3-samples "Children's Literature"
// (public domain text). The speed test (desktop) opens a 244-page PDF and
// a whole novel from E2E_READER_SAMPLES (a folder with thinkpython2.pdf,
// greenteapress.com, and moby-dick.epub, IDPF epub3-samples), when given.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { adminPassword, api, gotoSettings, isPhone, makeUser, nav, openApp, password, shot, signIn, signedIn, unique, watchPolicy, uploadFile } from './helpers'
import { oldEngine } from './old-engine'

// In the old-* projects, as an older engine (e2e/old-engine.ts).
oldEngine(test)

const fx = (n: string) => fileURLToPath(new URL(`fixtures/${n}`, import.meta.url))
const withModel = !!process.env.E2E_LITELLM_KEY_FILE
// A model proxy of either kind turns read aloud on: the real LiteLLM or
// the stand-in the Copilot's tests use (E2E_COPILOT_STANDIN, as CI runs).
// Only the real one can speak.
const withProxy = withModel || !!process.env.E2E_COPILOT_STANDIN
const samples = process.env.E2E_READER_SAMPLES

// selectText selects the first occurrence of text inside root (a CSS
// selector) as a person dragging over it would.
async function selectText(page: Page, root: string, text: string) {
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

// readerPanel opens the side panel by its bar button.
async function panel(page: Page, name: string) {
  await page.getByRole('button', { name, exact: true }).click()
  return page.getByRole('complementary', { name })
}

async function newReader(page: Page, info: TestInfo, base: string) {
  const name = unique(info, base)
  await makeUser(info.project.use.baseURL!, name)
  return name
}

test('an EPUB: opened from Files, contents, highlights, a note, settings, progress kept', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const name = await newReader(page, info, 'rd')
  await uploadFile(baseURL!, name, '/book.epub', readFileSync(fx('book.epub')))
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/files')
  await page.getByRole('button', { name: 'book.epub', exact: true }).click()
  await expect(page).toHaveURL(/\/reader\/\d+$/)
  const article = page.getByRole('article', { name: 'Chapter' })
  await expect(page.locator('.reader-name')).toHaveText("Children's Literature")
  await expect(article.locator('img').first()).toBeVisible()
  await shot(page, info, 'reader-01-book')

  // Contents: the next chapter's section by its entry.
  const toc = await panel(page, 'Contents')
  await expect(toc.getByRole('treeitem', { name: 'BIBLIOGRAPHY', exact: true })).toBeVisible()
  await shot(page, info, 'reader-02-contents')
  await toc.getByRole('treeitem', { name: 'BIBLIOGRAPHY', exact: true }).click()
  if (await toc.isVisible()) await page.getByRole('button', { name: 'Close sidebar' }).click()
  await expect(article).toContainText('BIBLIOGRAPHY')
  await expect(page.locator('.reader-where')).toContainText(/SECTION IV|BIBLIOGRAPHY/)

  // A highlight from a selection.
  await selectText(page, '.reader-page', 'Wizard of Oz')
  const bar = page.getByRole('toolbar', { name: 'Highlight' })
  await expect(bar).toBeVisible()
  await shot(page, info, 'reader-03-selection')
  await bar.getByRole('button', { name: 'Highlight green' }).click()
  await expect(article.locator('mark.rmark.c-green')).toHaveText('Wizard of Oz')

  // A note: highlight and write.
  await selectText(page, '.reader-page', 'Andersen')
  await page.getByRole('toolbar', { name: 'Highlight' }).getByRole('button', { name: 'Note' }).click()
  const dlg = page.getByRole('dialog', { name: 'Highlight' })
  await dlg.getByLabel('Note').fill('Read the Snow Queen first.')
  await shot(page, info, 'reader-04-note')
  await dlg.getByRole('button', { name: 'Save' }).click()
  await expect(dlg).toBeHidden()
  await expect(article.locator('mark.rmark.has-note').first()).toBeVisible()

  // Both in the panel; one edited from there.
  const marks = await panel(page, 'Highlights')
  await expect(marks.getByRole('listitem')).toHaveCount(2)
  await expect(marks).toContainText('Read the Snow Queen first.')
  await shot(page, info, 'reader-05-highlights')
  await marks.getByRole('button', { name: 'Edit highlight' }).first().click()
  await page.getByRole('dialog', { name: 'Highlight' }).getByRole('radio', { name: 'purple' }).click()
  await page.getByRole('dialog', { name: 'Highlight' }).getByRole('button', { name: 'Save' }).click()
  await expect(article.locator('mark.rmark.c-purple').first()).toBeVisible()
  if (await marks.isVisible()) await page.getByRole('button', { name: 'Close sidebar' }).click()

  // Text and display: sepia, larger text, applied at once.
  await page.getByRole('button', { name: 'Text and display' }).click()
  const look = page.getByRole('dialog', { name: 'Text and display' })
  await look.getByRole('radio', { name: 'Sepia' }).click()
  await look.getByRole('button', { name: 'Larger text' }).click()
  await expect(page.locator('.app-frame.reader')).toHaveClass(/theme-sepia/)
  await shot(page, info, 'reader-06-settings')
  // Closed by a press outside it (no Done).
  await page.locator('.reader-scroll').click({ position: { x: 5, y: 5 } })
  await expect(look).toBeHidden()

  // Progress: well into the chapter, kept across a reload.
  const sc = page.locator('.reader-scroll')
  await sc.evaluate((el) => { el.scrollTop = (el.scrollHeight - el.clientHeight) * 0.5 })
  await page.waitForTimeout(1500)
  const before = Number((await page.locator('.reader-where').textContent())!.match(/(\d+)%/)![1])
  expect(before).toBeGreaterThan(5)
  await page.reload()
  await expect(page.locator('.app-frame.reader')).toHaveClass(/theme-sepia/)
  await expect(article.locator('mark.rmark').first()).toBeAttached()
  await expect(page.locator('.reader-where')).toContainText(`${before}%`)
  const at = await sc.evaluate((el) => el.scrollTop / (el.scrollHeight - el.clientHeight))
  expect(at).toBeGreaterThan(0.4)
  expect(at).toBeLessThan(0.6)
  await shot(page, info, 'reader-07-resumed')

  // Removing a highlight.
  await article.locator('mark.rmark.c-green').click()
  await page.getByRole('dialog', { name: 'Highlight' }).getByRole('button', { name: 'Remove' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Remove' }).last().click()
  await expect(article.locator('mark.rmark.c-green')).toHaveCount(0)
  expect(policy).toEqual([])
})

test('a PDF in the reading view: text layer, a highlight, zoom', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const name = await newReader(page, info, 'rp')
  const id = await uploadFile(baseURL!, name, '/doc.pdf', readFileSync(fx('doc.pdf')))
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${id}`)
  const first = page.locator('.rpdf-page[data-page="1"]')
  await expect(first.locator('canvas')).toBeAttached()
  await expect(first.locator('.textLayer')).toContainText('Hearth test PDF')
  await expect(page.locator('.reader-where')).toContainText('Page 1 of 2')
  await selectText(page, '.rpdf-page[data-page="1"] .textLayer', 'test PDF')
  await page.getByRole('toolbar', { name: 'Highlight' }).getByRole('button', { name: 'Highlight yellow' }).click()
  await expect(first.locator('.rpdf-mark.c-yellow')).toHaveCount(1)
  await page.getByRole('button', { name: 'Text and display' }).click()
  await page.getByRole('button', { name: 'Zoom in' }).click()
  await expect(page.getByRole('group', { name: 'Zoom' })).toContainText('125%')
  await shot(page, info, 'reader-10-pdf')
  await page.keyboard.press('Escape')
  const marks = await panel(page, 'Highlights')
  await expect(marks).toContainText('test PDF')
  await expect(marks).toContainText('Page 1')
  await page.reload()
  await expect(page.locator('.rpdf-page[data-page="1"] .rpdf-mark')).toHaveCount(1)
  // The highlight opens with a click on it.
  await page.locator('.rpdf-page[data-page="1"] .rpdf-mark').evaluate((el) => {
    const b = el.getBoundingClientRect()
    el.parentElement!.parentElement!.dispatchEvent(new MouseEvent('click', { bubbles: true, clientX: b.left + b.width / 2, clientY: b.top + b.height / 2 }))
  })
  await expect(page.getByRole('dialog', { name: 'Highlight' })).toBeVisible()
  await shot(page, info, 'reader-11-pdf-mark')
  await page.getByRole('dialog', { name: 'Highlight' }).getByRole('button', { name: 'Cancel' }).click()
  // Dark: the page is drawn inverted, the highlight still shows.
  await page.getByRole('button', { name: 'Text and display' }).click()
  await page.getByRole('dialog', { name: 'Text and display' }).getByRole('radio', { name: 'Dark' }).click()
  await page.keyboard.press('Escape')
  await expect(page.locator('.app-frame.reader')).toHaveClass(/theme-dark/)
  await shot(page, info, 'reader-12-pdf-dark')
  expect(policy).toEqual([])
})

// Auto (Maintainer, 2026-11-29: "yes, follow"): the default, light or dark as
// Hearth is and switching with it; a choice of Light, Sepia or Dark is
// kept whatever Hearth's theme. A PDF read dark is inverted, its photos
// laid over it as drawn (keep.ts), and a scanned page of print goes dark
// with the rest.
test('Auto follows Hearth light and dark; a dark PDF keeps its photos natural', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const name = await newReader(page, info, 'ra')
  const leaflet = await uploadFile(baseURL!, name, '/brochure.pdf', readFileSync(fx('brochure.pdf')))
  const scan = await uploadFile(baseURL!, name, '/scan.pdf', readFileSync(fx('scanned-contract.pdf')))
  await page.emulateMedia({ colorScheme: 'light' })
  await signIn(page, name, password)
  await signedIn(page)
  const frame = page.locator('.app-frame.reader')
  const first = page.locator('.rpdf-page[data-page="1"]')
  const kept = first.locator('canvas.rpdf-keep')

  await page.goto(`/reader/${leaflet}`)
  await expect(first.locator('canvas').first()).toBeAttached()
  await expect(frame).toHaveClass(/theme-light/)
  await page.getByRole('button', { name: 'Text and display' }).click()
  const look = page.getByRole('dialog', { name: 'Text and display' })
  await expect(look.getByRole('radio', { name: 'Auto' })).toHaveAttribute('aria-checked', 'true')
  await shot(page, info, 'reader-40-auto-light')
  await page.keyboard.press('Escape')
  // Read light, nothing is copied.
  await expect(kept).toHaveCount(0)

  // Hearth goes dark: the reader follows at once, without a reload.
  await page.emulateMedia({ colorScheme: 'dark' })
  await expect(frame).toHaveClass(/theme-dark/)
  // The leaflet's two photos are kept as drawn, over the page, in their
  // places; the page itself is inverted.
  await expect(kept).toHaveCount(2)
  const boxes = await first.evaluate((el) => {
    const page = el.getBoundingClientRect()
    const base = el.querySelector('canvas:not(.rpdf-keep)')!
    return {
      filter: getComputedStyle(base).filter,
      kept: [...el.querySelectorAll('canvas.rpdf-keep')].map((c) => {
        const b = c.getBoundingClientRect()
        return { filter: getComputedStyle(c).filter, shown: getComputedStyle(c).display !== 'none', inside: b.left >= page.left - 1 && b.right <= page.right + 1 && b.top >= page.top - 1 && b.bottom <= page.bottom + 1, w: b.width / page.width }
      }),
    }
  })
  expect(boxes.filter).toContain('invert')
  for (const k of boxes.kept) {
    expect(k.filter).toBe('none')
    expect(k.shown).toBe(true)
    expect(k.inside).toBe(true)
  }
  // The large photo is 9 cm of the page's 21.
  expect(Math.max(...boxes.kept.map((k) => k.w))).toBeGreaterThan(0.35)
  // The copy is the photo as drawn: its middle the same pixel as the page's
  // own drawing there, which only the page's filter turns dark.
  const same = await first.evaluate((el) => {
    const base = el.querySelector<HTMLCanvasElement>('canvas:not(.rpdf-keep):not(.rpdf-detail)')!
    const big = [...el.querySelectorAll<HTMLCanvasElement>('canvas.rpdf-keep')].sort((a, b) => b.width - a.width)[0]
    const x = Math.round((parseFloat(big.style.left) / 100) * base.width) + (big.width >> 1)
    const y = Math.round((parseFloat(big.style.top) / 100) * base.height) + (big.height >> 1)
    const a = [...big.getContext('2d')!.getImageData(big.width >> 1, big.height >> 1, 1, 1).data]
    const b = [...base.getContext('2d')!.getImageData(x, y, 1, 1).data]
    return a.every((v, i) => Math.abs(v - b[i]) <= 2)
  })
  expect(same).toBe(true)
  await shot(page, info, 'reader-41-auto-dark-pdf')
  await page.getByRole('button', { name: 'Text and display' }).click()
  await shot(page, info, 'reader-42-auto-dark-display')

  // Light chosen while Hearth is dark: kept, also after a reload, and the
  // copies are not shown.
  await look.getByRole('radio', { name: 'Light' }).click()
  await expect(frame).toHaveClass(/theme-light/)
  await page.keyboard.press('Escape')
  await expect(kept.first()).toBeHidden()
  await page.reload()
  await expect(first.locator('canvas').first()).toBeAttached()
  await expect(frame).toHaveClass(/theme-light/)
  // Dark chosen while Hearth is light: kept too.
  await page.emulateMedia({ colorScheme: 'light' })
  await page.getByRole('button', { name: 'Text and display' }).click()
  await look.getByRole('radio', { name: 'Dark' }).click()
  await page.keyboard.press('Escape')
  await expect(frame).toHaveClass(/theme-dark/)
  await expect(kept).toHaveCount(2)

  // A scan of print is not kept: it is read dark like text.
  await page.goto(`/reader/${scan}`)
  await expect(first.locator('canvas').first()).toBeAttached()
  await expect(frame).toHaveClass(/theme-dark/)
  await expect(first.locator('.textLayer')).toBeAttached()
  await expect(kept).toHaveCount(0)
  await shot(page, info, 'reader-43-dark-scan')

  // Back to Auto, an EPUB follows the same way.
  const book = await uploadFile(baseURL!, name, '/book.epub', readFileSync(fx('book.epub')))
  await page.goto(`/reader/${book}`)
  await page.getByRole('button', { name: 'Text and display' }).click()
  await look.getByRole('radio', { name: 'Auto' }).click()
  await page.keyboard.press('Escape')
  await expect(frame).toHaveClass(/theme-light/)
  await page.emulateMedia({ colorScheme: 'dark' })
  await expect(frame).toHaveClass(/theme-dark/)
  await shot(page, info, 'reader-44-auto-dark-epub')
  expect(policy).toEqual([])
})

test('the Library lists what was read and takes things out', async ({ page, baseURL }, info) => {
  const name = await newReader(page, info, 'rl')
  const book = await uploadFile(baseURL!, name, '/book.epub', readFileSync(fx('book.epub')))
  const pdf = await uploadFile(baseURL!, name, '/doc.pdf', readFileSync(fx('doc.pdf')))
  const me = await api(baseURL!, name, password)
  await me.call('POST', `/reader/${pdf}/open`)
  await me.call('POST', `/reader/${book}/open`)
  await me.call('PUT', `/reader/${book}/progress`, { position: { chapter: 2, at: 0.5 }, percent: 42 })
  await me.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  // The Library is a view of Files: an entry in its navigation.
  await openApp(page, 'Files')
  await (await nav(page, 'Files')).getByRole('link', { name: 'Library' }).click()
  await expect(page).toHaveURL(/\/files\/library$/)
  await expect(page.getByRole('heading', { name: 'Library', level: 1 })).toBeVisible()
  if (!isPhone(info)) await expect(page.getByRole('navigation', { name: 'Files' }).getByRole('link', { name: 'Library' })).toHaveAttribute('aria-current', 'page')
  const list = page.locator('.library')
  await expect(list.getByRole('listitem')).toHaveCount(2)
  await expect(list.getByRole('listitem').first()).toContainText("Children's Literature")
  await expect(list.getByRole('listitem').first()).toContainText('42%')
  await shot(page, info, 'reader-20-library')
  await page.getByRole('tab', { name: 'PDFs' }).click()
  await expect(list.getByRole('listitem')).toHaveCount(1)
  await page.getByRole('button', { name: 'Remove from Library' }).click()
  await expect(page.getByText('No PDFs read yet')).toBeVisible()
  await shot(page, info, 'reader-21-library-empty')
  // Opening from the Library resumes the book.
  await page.getByRole('tab', { name: 'All' }).click()
  await page.getByRole('button', { name: "Read Children's Literature" }).click()
  await expect(page.locator('.reader-where')).toContainText('42%')
})

test('reader settings and the admins\' voice', async ({ page }, info) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await gotoSettings(page, 'Reader')
  if (withProxy) {
    await expect(page.getByText('Read-aloud model')).toBeVisible()
    await expect(page.locator('select').first()).toContainText('openrouter-kokoro-82m-tts')
  } else {
    await expect(page.getByText('Read aloud is not set up on this server.')).toBeVisible()
  }
  await shot(page, info, 'reader-30-settings')
  await page.goto('/admin/reader')
  if (withProxy) {
    await expect(page.getByLabel('Default voice')).toHaveValue('af_heart')
    await shot(page, info, 'reader-31-admin')
  }
})

test('read aloud through LiteLLM', async ({ page, baseURL }, info) => {
  test.skip(!withModel, 'needs E2E_LITELLM_KEY_FILE')
  const name = await newReader(page, info, 'ra')
  const id = await uploadFile(baseURL!, name, '/book.epub', readFileSync(fx('book.epub')))
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${id}`)
  await expect(page.getByRole('article', { name: 'Chapter' }).locator('img').first()).toBeVisible()
  // Start on the chapter with words.
  await page.getByRole('button', { name: 'Next chapter' }).click()
  await expect(page.getByRole('article', { name: 'Chapter' })).toContainText('BIBLIOGRAPHY')
  let spoken = 0
  page.on('requestfinished', (r) => { if (r.url().endsWith('/api/v1/reader/speech')) spoken++ })
  const t0 = Date.now()
  // Under 480 px Read aloud is in the bar's More menu.
  if (await page.getByRole('button', { name: 'Read aloud' }).count()) await page.getByRole('button', { name: 'Read aloud' }).click()
  else { await page.getByRole('button', { name: 'More', exact: true }).click(); await page.getByRole('menuitem', { name: 'Read aloud' }).click() }
  const player = page.getByRole('group', { name: 'Read aloud' })
  await expect(player).toBeVisible()
  await expect(player.getByRole('button', { name: 'Pause' })).toBeEnabled({ timeout: 20_000 })
  const firstSound = Date.now() - t0
  // The sentence being read is shown on the page.
  const shown = await page.evaluate(() => (CSS as unknown as { highlights: Map<string, unknown> }).highlights.has('reader-speaking'))
  expect(shown).toBe(true)
  await shot(page, info, 'reader-40-aloud')
  // It reads on: the next pieces are asked for while one plays.
  await expect.poll(() => spoken, { timeout: 20_000 }).toBeGreaterThanOrEqual(3)
  await player.getByRole('button', { name: 'Pause' }).click()
  await expect(player.getByRole('button', { name: 'Resume' })).toBeVisible()
  await player.getByRole('button', { name: 'Stop reading' }).click()
  await expect(player).toBeHidden()
  console.log(`read aloud (${info.project.name}): first sound ${firstSound} ms after the click`)
})

test('speed: a 244-page PDF and a whole novel', async ({ page, baseURL }, info) => {
  test.skip(!samples, 'needs E2E_READER_SAMPLES')
  test.skip(isPhone(info), 'measured at desktop width')
  const name = await newReader(page, info, 'rs')
  const pdf = await uploadFile(baseURL!, name, '/thinkpython2.pdf', readFileSync(`${samples}/thinkpython2.pdf`))
  const book = await uploadFile(baseURL!, name, '/moby-dick.epub', readFileSync(`${samples}/moby-dick.epub`))
  await signIn(page, name, password)
  await signedIn(page)
  const times: Record<string, number[]> = { pdf: [], pdf200: [], epub: [], chapter: [] }
  for (let run = 0; run < 3; run++) {
    let t = Date.now()
    await page.goto(`/reader/${pdf}`)
    await expect(page.locator('.rpdf-page[data-page="1"] .textLayer span').first()).toBeAttached({ timeout: 30_000 })
    times.pdf.push(Date.now() - t)
    // Page 200: drawn when scrolled to, with no other pages drawn on the way.
    t = Date.now()
    await page.locator('.reader-scroll').evaluate((el) => {
      const p = el.querySelector('.rpdf-page[data-page="200"]') as HTMLElement
      el.scrollTop = p.offsetTop - (el.querySelector('.rpdf-page') as HTMLElement).offsetTop
    })
    await expect(page.locator('.rpdf-page[data-page="200"] .textLayer span').first()).toBeAttached({ timeout: 30_000 })
    times.pdf200.push(Date.now() - t)
    const drawnPages = await page.locator('.rpdf-page canvas').count()
    expect(drawnPages).toBeLessThanOrEqual(14)
    // Back to the start for the next run.
    await page.locator('.reader-scroll').evaluate((el) => { el.scrollTop = 0 })
    await page.waitForTimeout(1200)
    t = Date.now()
    await page.goto(`/reader/${book}`)
    await expect(page.getByRole('article', { name: 'Chapter' }).locator(':scope > *').first()).toBeVisible({ timeout: 30_000 })
    times.epub.push(Date.now() - t)
    t = Date.now()
    await page.getByRole('button', { name: 'Next chapter' }).click()
    await page.waitForFunction(() => document.querySelector('.reader-chapter-nav .muted')?.textContent?.startsWith('2 /'))
    times.chapter.push(Date.now() - t)
    await page.locator('.reader-scroll').evaluate((el) => { el.scrollTop = 0 })
    await page.getByRole('button', { name: 'Previous chapter' }).click()
    await page.waitForTimeout(1200)
  }
  await shot(page, info, 'reader-50-speed-book')
  console.log('reader speed (ms, three runs each):', JSON.stringify(times))
})
