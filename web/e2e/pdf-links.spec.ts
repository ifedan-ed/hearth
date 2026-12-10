// Links inside a document, followed where they point, with Back to where
// one was (Maintainer, 2026-12-09: a contents page or "see Chapter 2" built as
// a link must work when tapped), at desktop, phone and iPhone (WebKit):
// in the reader (a PDF and a book) and in the PDF view. The PDF is made in
// the test (pdfgen.ts): a contents page whose lines link to a page, to a
// named destination, through a GoTo action to a named destination, by
// Next page, to the web, and one to javascript: that must be no link;
// a cross-reference later on. The book (epubgen.ts) has a link to the
// next chapter, a footnote and a link back.
import { expect, test, type Locator, type TestInfo } from '@playwright/test'
import { shot, watchPolicy } from './helpers'
import { makeEpub } from './epubgen'
import { makePdf, type LinkSpec, type PageSpec } from './pdfgen'
import { open, person } from './pdfpage'

test.setTimeout(180_000)

const H = 595
// The rectangle around line k (0-based) of a page, as pdfgen draws lines.
const line = (k: number): [number, number, number, number] => [45, H - 60 - k * 14 - 3, 380, H - 60 - k * 14 + 11]
const WEB = 'https://example.com/hearth-link-test'
const contents = ['Contents', 'Chapter 1 ... 5', 'Chapter 2 ... 12', 'Chapter 3 ... 20', 'Next page', 'Website', 'Not a link']
const links: LinkSpec[] = [
  { page: 1, rect: line(1), to: { page: 5 } },
  { page: 1, rect: line(2), to: { name: 'chapter-two' } },
  { page: 1, rect: line(3), to: { name: 'chapter-three', goto: true } },
  { page: 1, rect: line(4), to: { action: 'NextPage' } },
  { page: 1, rect: line(5), to: { url: WEB } },
  { page: 1, rect: line(6), to: { url: 'javascript:alert(1)' } },
  { page: 12, rect: line(1), to: { page: 5 } },
]
const pdf = () => makePdf(
  Array.from({ length: 30 }, (_, i): PageSpec => ({ w: 420, h: H, lines: i === 0 ? contents : i === 11 ? ['Chapter 2', 'See Chapter 1'] : [`Page ${i + 1}`] })),
  [], { links, names: { 'chapter-two': 12, 'chapter-three': 20 } })

const touch = (info: TestInfo) => !!info.project.use.hasTouch
const press = (l: Locator, info: TestInfo) => (touch(info) ? l.tap() : l.click())

test('the reader: a PDF\'s links go to their places, Back returns', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const s = await person(page, info, baseURL!, 'plr')
  const id = await s.upload('/linked.pdf', pdf())
  await page.goto(`/reader/${id}`)
  await expect(page.locator('.rpdf-page[data-page="1"] .textLayer span').first()).toBeAttached({ timeout: 30_000 })
  const where = page.locator('.reader-where')
  const onPage1 = page.locator('.rpdf-page[data-page="1"] .rpdf-links a')
  // Five links: javascript: is none.
  await expect(onPage1).toHaveCount(5)
  await shot(page, info, 'pdf-links-reader-contents')

  // A named destination.
  await press(onPage1.nth(1), info)
  await expect(where).toContainText('Page 12 of 30')
  const back = page.getByRole('button', { name: 'Back to Page 1' })
  await expect(back).toBeVisible()
  await shot(page, info, 'pdf-links-reader-followed')
  // A cross-reference on page 12, then Back twice.
  const onPage12 = page.locator('.rpdf-page[data-page="12"] .rpdf-links a')
  await expect(onPage12).toHaveCount(1)
  await press(onPage12, info)
  await expect(where).toContainText('Page 5 of 30')
  await press(page.getByRole('button', { name: 'Back to Page 12' }), info)
  await expect(where).toContainText('Page 12 of 30')
  await press(back, info)
  await expect(where).toContainText('Page 1 of 30')
  await expect(page.locator('.reader-back')).toHaveCount(0)

  // An explicit destination, a GoTo action, Next page.
  for (const [k, want] of [[0, 5], [2, 20], [3, 2]] as const) {
    await press(onPage1.nth(k), info)
    await expect(where).toContainText(`Page ${want} of 30`)
    await press(page.locator('.reader-back'), info)
    await expect(where).toContainText('Page 1 of 30')
  }
  // The web: a new tab, never this one.
  const web = onPage1.nth(4)
  await expect(web).toHaveAttribute('href', WEB)
  await expect(web).toHaveAttribute('target', '_blank')
  await expect(web).toHaveAttribute('rel', /noopener/)
  expect(policy).toEqual([])
})

test('the PDF view: links go to their places, Back returns, the web opens apart', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const s = await person(page, info, baseURL!, 'plw')
  const id = await s.upload('/linked.pdf', pdf())
  await open(page, id)
  const anchors = page.locator('.page[data-page-number="1"] .annotationLayer .linkAnnotation a')
  await expect(anchors.first()).toBeAttached({ timeout: 30_000 })
  const now = async () => Number(await page.evaluate(() => (document.querySelector('.pdf-pageno input') as HTMLInputElement | null)?.value
    ?? document.querySelector('.pdf-pagechip')?.textContent?.split(' ')[0]))
  // The javascript: link is none.
  await expect(anchors).toHaveCount(5)
  await press(anchors.nth(1), info)
  await expect.poll(now).toBe(12)
  const back = page.getByRole('button', { name: 'Back to page 1' })
  await expect(back).toBeVisible()
  await shot(page, info, 'pdf-links-view-followed')
  await press(back, info)
  await expect.poll(now).toBe(1)
  await expect(page.locator('.pdf-back')).toHaveCount(0)
  for (const [k, want] of [[0, 5], [2, 20], [3, 2]] as const) {
    await press(anchors.nth(k), info)
    await expect.poll(now).toBe(want)
    await press(page.locator('.pdf-back'), info)
    await expect.poll(now).toBe(1)
  }
  const web = page.locator(`.annotationLayer a[href="${WEB}"]`)
  await expect(web).toHaveAttribute('target', '_blank')
  await expect(web).toHaveAttribute('rel', /noopener/)
  expect(policy).toEqual([])
})

test('the reader: a book\'s links to another chapter and to a footnote, Back returns', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const s = await person(page, info, baseURL!, 'plb')
  const filler = Array.from({ length: 40 }, (_, i) => `<p>Paragraph ${i + 1} of the opening, long enough to push the notes well below the first screen of the chapter.</p>`).join('')
  const book = makeEpub('Linked book', [
    { file: 'ch1.xhtml', title: 'One', body: `<h1>One</h1><p>See <a href="ch2.xhtml#later">the later part</a> and a note<a epub:type="noteref" href="#fn1">[1]</a>.</p>${filler}<p id="fn1">Footnote one says hello.</p>` },
    { file: 'ch2.xhtml', title: 'Two', body: `<h1>Two</h1>${filler}<h2 id="later">The later part</h2><p>Back <a href="ch1.xhtml">to the start</a>.</p>` },
  ])
  const id = await s.upload('/linked.epub', book)
  await page.goto(`/reader/${id}`)
  const article = page.getByRole('article', { name: 'Chapter' })
  await expect(article.getByRole('heading', { name: 'One' })).toBeVisible({ timeout: 30_000 })

  // A link into the next chapter, at its place.
  await press(article.getByRole('link', { name: 'the later part' }), info)
  await expect(article.getByRole('heading', { name: 'The later part' })).toBeInViewport()
  await shot(page, info, 'pdf-links-book-followed')
  await press(page.locator('.reader-back'), info)
  await expect(article.getByRole('heading', { name: 'One' })).toBeInViewport()
  // The footnote, in the same chapter, and back.
  await press(article.getByRole('link', { name: '[1]' }), info)
  await expect(article.getByText('Footnote one says hello.')).toBeInViewport()
  await press(page.locator('.reader-back'), info)
  await expect(article.getByRole('heading', { name: 'One' })).toBeInViewport()
  await expect(page.locator('.reader-back')).toHaveCount(0)
  expect(policy).toEqual([])
})

