// The reader's own things, at desktop, phone and iPhone (WebKit):
// highlight styles (underline, strike) beside the colours, bookmarks, the
// highlights hub across every file (words, a colour, opening a file at a
// highlight) with its exports, the Library's covers, authors, shelves and
// Continue reading, and a book's typeface, line spacing, margins and
// pages turned by keys and taps. The book is fixtures/book.epub; the PDF
// is made in the test (pdfgen.ts).
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, nav, openApp, password, shot, signIn, signedIn, unique, uploadFile } from './helpers'
import { bookPages, makePdf } from './pdfgen'

const fx = (n: string) => fileURLToPath(new URL(`fixtures/${n}`, import.meta.url))

// select selects the first occurrence of text inside root.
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

async function panel(page: Page, name: string) {
  await page.getByRole('button', { name, exact: true }).click()
  return page.getByRole('complementary', { name })
}

async function closePanel(page: Page, p: ReturnType<Page['getByRole']>) {
  if (await p.isVisible()) await page.getByRole('button', { name: 'Close sidebar' }).click()
}

test('styles, bookmarks, the hub and its exports', async ({ page, baseURL }, info) => {
  const name = unique(info, 'rh')
  await makeUser(baseURL!, name)
  const book = await uploadFile(baseURL!, name, '/book.epub', readFileSync(fx('book.epub')))
  const pdf = await uploadFile(baseURL!, name, '/plain.pdf', makePdf(bookPages(6)))
  await signIn(page, name, password)
  await signedIn(page)
  // The chapter with the bibliography (a link to it).
  await page.goto(`/reader/${book}?chapter=2`)
  const article = page.getByRole('article', { name: 'Chapter' })
  await expect(article).toContainText('Wizard of Oz')

  // An underline in blue, then a strike-through in pink.
  await select(page, '.reader-page', 'Wizard of Oz')
  const bar = page.getByRole('toolbar', { name: 'Highlight' })
  // The style button goes round highlight, underline, strike through.
  await bar.getByRole('button', { name: 'Style: Highlight' }).click()
  await expect(bar.getByRole('button', { name: 'Style: Underline' })).toBeVisible()
  await shot(page, info, 'reader-80-styles')
  await bar.getByRole('button', { name: 'Highlight blue' }).click()
  await expect(article.locator('mark.rmark.c-blue.s-underline')).toHaveText('Wizard of Oz')
  await select(page, '.reader-page', 'Andersen')
  await page.getByRole('toolbar', { name: 'Highlight' }).getByRole('button', { name: 'Style: Underline' }).click()
  await page.getByRole('toolbar', { name: 'Highlight' }).getByRole('button', { name: 'Highlight pink' }).click()
  await expect(article.locator('mark.rmark.c-pink.s-strike').first()).toBeVisible()
  const deco = await article.locator('mark.rmark.s-strike').first().evaluate((el) => getComputedStyle(el).textDecorationLine)
  expect(deco).toContain('line-through')

  // A bookmark here, listed with the highlights.
  await page.getByRole('button', { name: 'More', exact: true }).click()
  await page.getByRole('menuitemcheckbox', { name: 'Bookmark' }).click()
  await expect(page.locator('.reader-bar').getByRole('img', { name: 'Bookmarked' })).toBeVisible()
  const marks = await panel(page, 'Highlights')
  await expect(marks.getByRole('region', { name: 'Bookmarks' }).getByRole('listitem')).toHaveCount(1)
  await expect(marks.getByRole('group', { name: 'Export highlights' })).toBeVisible()
  await shot(page, info, 'reader-81-bookmarks')
  // Exported as Markdown: the quotes, their places and styles.
  const md = await page.evaluate(async (u) => (await fetch(u)).text(), `/api/v1/reader/library/highlights/export?file=${book}&format=md`)
  expect(md).toContain('> Wizard of Oz')
  expect(md).toContain('blue, underline')
  await closePanel(page, marks)

  // A highlight in the PDF too, by the API.
  const me = await api(baseURL!, name, password)
  await me.call('POST', `/reader/${pdf}/open`)
  await me.call('POST', `/reader/${pdf}/marks`, { anchor: { page: 4, rects: [[0.08, 0.2, 0.7, 0.215]] }, quote: 'Page 4, line 9', color: 'green' })
  await me.dispose()

  // The hub: every file's, found by words and narrowed by colour.
  await page.goto('/files/library/highlights')
  await expect(page.getByRole('heading', { name: 'Highlights', level: 1 })).toBeVisible()
  const hub = page.locator('.reader-hub li')
  await expect(hub).toHaveCount(3)
  await page.getByRole('searchbox', { name: 'Find in highlights' }).fill('wizard')
  await expect(hub).toHaveCount(1)
  await page.getByRole('searchbox', { name: 'Find in highlights' }).fill('')
  await page.getByRole('radiogroup', { name: 'Colour' }).getByRole('radio', { name: 'green' }).click()
  await expect(hub).toHaveCount(1)
  await expect(hub.first()).toContainText('Page 4')
  await shot(page, info, 'reader-82-hub')
  // Opens the PDF at that highlight.
  await hub.first().getByRole('button').click()
  await expect(page.locator('.reader-where')).toContainText('Page 4 of 6')
  const csv = await page.evaluate(async () => (await fetch('/api/v1/reader/library/highlights/export?file=0&format=csv')).text())
  expect(csv.split('\n')[0]).toBe('title,where,quote,note,colour,style,created')
  expect(csv).toContain('Wizard of Oz')
})

test('the Library: covers, authors, shelves and Continue reading', async ({ page, baseURL }, info) => {
  const name = unique(info, 'rs')
  await makeUser(baseURL!, name)
  const book = await uploadFile(baseURL!, name, '/book.epub', readFileSync(fx('book.epub')))
  const pdf = await uploadFile(baseURL!, name, '/plain.pdf', makePdf(bookPages(6)))
  const me = await api(baseURL!, name, password)
  await me.call('POST', `/reader/${pdf}/open`)
  await me.call('POST', `/reader/${book}/open`)
  await me.call('PUT', `/reader/${book}/progress`, { position: { chapter: 2, at: 0.5 }, percent: 42 })
  await me.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  await openApp(page, 'Files')
  await (await nav(page, 'Files')).getByRole('link', { name: 'Library' }).click()
  const going = page.getByRole('region', { name: 'Continue reading' })
  await expect(going.getByRole('listitem')).toHaveCount(1)
  await expect(going).toContainText("Children's Literature")
  // Title and author.
  await expect(page.locator('.library-author').first()).not.toBeEmpty()
  // A shelf, made from a file's Shelves, narrows the Library.
  await page.getByRole('button', { name: 'Shelves of this file' }).first().click()
  const dlg = page.getByRole('dialog')
  await dlg.getByLabel('New shelf').fill('Stories')
  await dlg.getByRole('button', { name: 'Add' }).click()
  await expect(dlg.getByLabel('Stories')).toBeChecked()
  await dlg.getByRole('button', { name: 'Done' }).click()
  await page.getByRole('radiogroup', { name: 'Shelf' }).getByRole('radio', { name: 'Stories' }).click()
  await expect(page.locator('.library > li')).toHaveCount(1)
  await page.getByRole('radiogroup', { name: 'Shelf' }).getByRole('radio', { name: 'All shelves' }).click()
  await expect(page.locator('.library > li')).toHaveCount(2)
  await shot(page, info, 'reader-83-library')
})

test('a book\'s typeface, spacing, margins and pages', async ({ page, baseURL }, info) => {
  const name = unique(info, 'rt')
  await makeUser(baseURL!, name)
  const book = await uploadFile(baseURL!, name, '/book.epub', readFileSync(fx('book.epub')))
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${book}`)
  const article = page.getByRole('article', { name: 'Chapter' })
  await expect(article.locator('img').first()).toBeVisible()
  await page.getByRole('button', { name: 'Next chapter' }).click()
  await expect(article).toContainText('BIBLIOGRAPHY')
  await page.getByRole('button', { name: 'Text and display' }).click()
  const look = page.getByRole('dialog', { name: 'Text and display' })
  await look.getByRole('radiogroup', { name: 'Font' }).getByRole('radio', { name: 'Literata' }).click()
  await look.getByRole('button', { name: 'More line spacing' }).click()
  await look.getByRole('radiogroup', { name: 'Margins' }).getByRole('radio', { name: 'Large' }).click()
  await expect(page.locator('.app-frame.reader')).toHaveClass(/face-literata/)
  // The face is never waited for: text is drawn at once (swap).
  expect(await article.evaluate((el) => getComputedStyle(el).fontFamily)).toContain('Literata')
  expect(Number(await article.evaluate((el) => parseFloat(getComputedStyle(el).lineHeight) / parseFloat(getComputedStyle(el).fontSize)))).toBeCloseTo(1.8, 1)
  await shot(page, info, 'reader-84-look')
  // Pages: one screen at a time, turned by a key (computer) or a tap
  // near the right side.
  await look.getByRole('radio', { name: 'Pages' }).click()
  // No Done: Escape closes it, as a press outside does.
  await page.keyboard.press('Escape')
  await expect(look).toBeHidden()
  await expect(page.locator('.reader-pageno')).toHaveText(/^1 \/ \d+$/)
  const sc = page.locator('.reader-scroll')
  await expect.poll(() => sc.evaluate((el) => el.scrollWidth > el.clientWidth * 1.5)).toBe(true)
  if (isPhone(info)) {
    const box = (await sc.boundingBox())!
    await page.mouse.click(box.x + box.width * 0.9, box.y + box.height / 2)
  } else await page.keyboard.press('ArrowRight')
  await expect(page.locator('.reader-pageno')).toHaveText(/^2 \/ \d+$/)
  expect(await sc.evaluate((el) => el.scrollLeft === el.clientWidth)).toBe(true)
  await shot(page, info, 'reader-85-pages')
  // Kept across a reload: still in pages, on that page.
  await page.waitForTimeout(1200)
  await page.reload()
  await expect(page.locator('.reader-pageno')).toHaveText(/^2 \/ \d+$/)
})

test('links to a place: a page with words shown, a chapter; the saved place stays', async ({ page, baseURL }, info) => {
  const name = unique(info, 'rd')
  await makeUser(baseURL!, name)
  const pdf = await uploadFile(baseURL!, name, '/plain.pdf', makePdf(bookPages(8)))
  const book = await uploadFile(baseURL!, name, '/book.epub', readFileSync(fx('book.epub')))
  const me = await api(baseURL!, name, password)
  await me.call('POST', `/reader/${pdf}/open`)
  await me.call('PUT', `/reader/${pdf}/progress`, { position: { page: 2, at: 0 }, percent: 12.5 })
  await me.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${pdf}?page=6&q=${encodeURIComponent('line 9')}`)
  await expect(page.locator('.reader-where')).toContainText('Page 6 of 8')
  await expect.poll(() => page.evaluate(() => {
    const h = (CSS as unknown as { highlights: Map<string, Set<Range>> }).highlights.get('reader-found')
    return h ? [...h].map((r) => r.toString()).join('') : ''
  })).toBe('line 9')
  await shot(page, info, 'reader-86-link-page')
  // Nothing saved by following the link: the place is still page 2.
  await page.waitForTimeout(1500)
  await page.goto(`/reader/${pdf}`)
  await expect(page.locator('.reader-where')).toContainText('Page 2 of 8')
  // A book's chapter.
  await page.goto(`/reader/${book}?chapter=2`)
  await expect(page.getByRole('article', { name: 'Chapter' })).toContainText('BIBLIOGRAPHY')
})
