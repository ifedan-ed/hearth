// A PDF's contents (its outline) as a tree, in the reader and in the PDF
// workspace, at desktop, phone and iPhone (WebKit) widths (Maintainer,
// 2026-12-09: in long books the bookmarks could not be folded or
// searched, and in the ordinary view he could not find them at all). The
// PDF is made in the test (pdfgen.ts): 1,110 pages and a three-level
// outline of 1,110 entries, one per page in reading order, some titles
// with accents. Contents opens with the top level expanded and the rest
// folded, the entry being read marked and in view; Expand all and
// Collapse all; the filter ignores case and accents, shows each match with
// its path and marks the words; a press goes to the page; only the rows
// in view are drawn; the keys fold and unfold on a computer; 44 px rows
// and a 16 px field on phones.
import { expect, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import { isPhone, shot, watchPolicy } from './helpers'
import { makePdf, type Bookmark, type PageSpec } from './pdfgen'
import { canvasOf, open, panelOverlaps, person } from './pdfpage'

test.setTimeout(240_000)

const PARTS = ['Éléments', 'Arithmetic', 'Algebra', 'Géométrie', 'Calculus', 'Probability', 'Statistics', 'Mechanics', 'Optics', 'Appendices']
// The one section the filter looks for, with accents in its title.
const WANTED = 'Théorème de Pythagore'

// outline is 10 parts of 10 chapters of 10 sections, each entry on its
// own page in reading order: Part p on page 1 + (p-1)*111, its chapter c
// 11 pages on from there, and so on.
function outline(): { items: Bookmark[]; count: number; pageOf: (title: string) => number } {
  let page = 0
  const pages = new Map<string, number>()
  const entry = (title: string, children?: Bookmark[]) => ({ title, page: 0, children })
  const items = PARTS.map((name, p) => {
    const part = entry(`Part ${p + 1}: ${name}`)
    part.page = ++page
    pages.set(part.title, part.page)
    part.children = Array.from({ length: 10 }, (_, c) => {
      const ch = entry(`Chapter ${p + 1}.${c + 1}`)
      ch.page = ++page
      pages.set(ch.title, ch.page)
      ch.children = Array.from({ length: 10 }, (_, s) => {
        const title = p === 6 && c === 2 && s === 1 ? `Section 7.3.2 ${WANTED}` : `Section ${p + 1}.${c + 1}.${s + 1}`
        const sec = entry(title)
        sec.page = ++page
        pages.set(title, sec.page)
        return sec
      })
      return ch
    })
    return part
  })
  return { items, count: page, pageOf: (t) => pages.get(t)! }
}

const book = outline()
const pdf = () => makePdf(Array.from({ length: book.count }, (_, i): PageSpec => ({ w: 420, h: 595, lines: [`Page ${i + 1}`] })), book.items)

const item = (tree: Locator, name: string) => tree.getByRole('treeitem', { name, exact: true })

// checkTree runs what both places share, in the panel given: the first
// state, Expand all and Collapse all, windowing, the filter and the phone
// rules. It ends with the wanted section picked.
async function checkTree(page: Page, info: TestInfo, panel: Locator, shotName: string) {
  const tree = panel.getByRole('tree', { name: 'Contents' })
  await expect(tree).toBeVisible()
  // The top level expanded, the second level shown and folded, the third hidden.
  await expect(item(tree, 'Part 1: Éléments')).toHaveAttribute('aria-expanded', 'true')
  await expect(item(tree, 'Chapter 1.1')).toHaveAttribute('aria-expanded', 'false')
  await expect(item(tree, 'Section 1.1.1')).toHaveCount(0)
  // Reading page 1: Part 1 is the entry one is in, with its page shown.
  await expect(item(tree, 'Part 1: Éléments')).toHaveAttribute('aria-current', 'location')
  await expect(item(tree, 'Part 1: Éléments').locator('.otree-place')).toHaveText('1')
  await shot(page, info, `${shotName}-open`)

  // Expand all: 1,110 rows, of which only those in view are drawn.
  await panel.getByRole('button', { name: 'Expand all' }).click()
  await expect(item(tree, 'Section 1.1.1')).toBeVisible()
  const drawn = await tree.getByRole('treeitem').count()
  expect(drawn).toBeLessThan(80)
  expect(await tree.locator('.otree-rows').evaluate((el) => el.getBoundingClientRect().height)).toBeGreaterThan(1110 * 30)
  // Scrolled to the end, the last section is drawn.
  await tree.evaluate((el) => { el.scrollTop = el.scrollHeight })
  await expect(item(tree, 'Section 10.10.10')).toBeVisible()
  await panel.getByRole('button', { name: 'Collapse all' }).click()
  await expect(tree.getByRole('treeitem')).toHaveCount(10)

  // Rows of 44 px and a field of 16 px on phones; no overlap of controls.
  const rowH = await item(tree, 'Part 1: Éléments').evaluate((el) => el.getBoundingClientRect().height)
  const field = panel.getByRole('searchbox', { name: 'Filter contents' })
  const fontSize = await field.evaluate((el) => parseFloat(getComputedStyle(el).fontSize))
  if (isPhone(info) || info.project.use.hasTouch) {
    expect(rowH).toBeGreaterThanOrEqual(44)
    expect(fontSize).toBeGreaterThanOrEqual(16)
  } else expect(rowH).toBeGreaterThanOrEqual(32)

  // The filter: no case, no accents; the match with its path, its words marked.
  await field.fill('THEOREME')
  await expect(panel.getByRole('status')).toHaveText('1 found')
  const wanted = item(tree, `Section 7.3.2 ${WANTED}`)
  await expect(wanted).toBeVisible()
  await expect(wanted.locator('mark')).toHaveText('Théorème')
  await expect(item(tree, 'Part 7: Statistics')).toBeVisible()
  await expect(item(tree, 'Chapter 7.3')).toBeVisible()
  await expect(tree.getByRole('treeitem')).toHaveCount(3)
  await field.fill('géométrie')
  await expect(panel.getByRole('status')).toHaveText('1 found')
  await expect(item(tree, 'Part 4: Géométrie').locator('mark')).toHaveText('Géométrie')
  await field.fill('zzzz')
  await expect(panel.getByRole('status')).toHaveText('None found')
  await field.fill('pythagore')
  await expect(wanted).toBeVisible()
  await shot(page, info, `${shotName}-filtered`)
  await wanted.click()
}

test('the reader: Contents folds, filters and marks the place', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const s = await person(page, info, baseURL!, 'pcr')
  const id = await s.upload('/long-book.pdf', pdf())
  await page.goto(`/reader/${id}`)
  await expect(page.locator('.rpdf-page[data-page="1"] .textLayer span').first()).toBeAttached({ timeout: 30_000 })
  // Contents stands in the reader's bar at every width.
  const button = page.getByRole('button', { name: 'Contents', exact: true })
  await expect(button).toBeVisible()
  await button.click()
  const panel = page.getByRole('complementary', { name: 'Contents' })
  await checkTree(page, info, panel, 'pdf-contents-reader')
  // Went to the section's page; a phone's sheet closed by itself.
  const target = book.pageOf(`Section 7.3.2 ${WANTED}`)
  await expect(page.locator('.reader-where')).toContainText(`Page ${target} of ${book.count}`)
  if (await panel.isVisible()) await page.getByRole('button', { name: 'Close sidebar' }).click()

  // Opened again: the section read is marked, its path expanded, in view.
  await button.click()
  const tree = panel.getByRole('tree', { name: 'Contents' })
  const here = item(tree, `Section 7.3.2 ${WANTED}`)
  await expect(here).toHaveAttribute('aria-current', 'location')
  await expect(here).toBeInViewport()
  await expect(item(tree, 'Chapter 7.3')).toHaveAttribute('aria-expanded', 'true')
  await shot(page, info, 'pdf-contents-reader-current')

  // The keys, on a computer: Left goes to the chapter and folds it, Right
  // unfolds it, Down moves into it, Enter goes there.
  if (!isPhone(info) && !info.project.use.hasTouch) {
    await tree.focus()
    await page.keyboard.press('ArrowLeft')
    await expect(item(tree, 'Chapter 7.3')).toHaveAttribute('aria-selected', 'true')
    await page.keyboard.press('ArrowLeft')
    await expect(item(tree, 'Chapter 7.3')).toHaveAttribute('aria-expanded', 'false')
    await expect(here).toHaveCount(0)
    await page.keyboard.press('ArrowRight')
    await expect(here).toBeVisible()
    await page.keyboard.press('ArrowRight')
    await expect(item(tree, 'Section 7.3.1')).toHaveAttribute('aria-selected', 'true')
    await page.keyboard.press('Enter')
    await expect(page.locator('.reader-where')).toContainText(`Page ${book.pageOf('Section 7.3.1')} of`)
  }
  expect(policy).toEqual([])
})

test('the PDF view: Contents in the toolbar, folds, filters and goes to the page', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const s = await person(page, info, baseURL!, 'pcw')
  const id = await s.upload('/long-book.pdf', pdf())
  const plain = await s.upload('/plain.pdf', makePdf([{ w: 420, h: 595, lines: ['No contents here'] }]))
  await open(page, id)
  // In the row itself, at every width: never under More.
  const bar = page.getByRole('toolbar', { name: 'PDF tools' })
  const button = bar.getByRole('button', { name: 'Contents', exact: true })
  await expect(button).toBeVisible()
  // The phone's row still fits: nothing past the window's edge.
  const overflow = await bar.evaluate((el) => [...el.querySelectorAll('button')].filter((b) => b.getBoundingClientRect().right > innerWidth + 1).length)
  expect(overflow).toBe(0)
  await shot(page, info, 'pdf-contents-view-toolbar')
  await button.click()
  const panel = page.locator('aside.pdf-panel')
  await expect(panel.getByRole('tree', { name: 'Contents' })).toBeVisible()
  expect(await panelOverlaps(page)).toEqual([])
  await checkTree(page, info, panel, 'pdf-contents-view')
  const target = book.pageOf(`Section 7.3.2 ${WANTED}`)
  if (isPhone(info) || info.project.use.hasTouch) {
    await expect(panel).toBeHidden()
    await expect(page.locator('.pdf-pagechip')).toHaveText(`${target} of ${book.count}`)
  } else {
    await expect(page.getByLabel('Page', { exact: true })).toHaveValue(String(target))
    // The section read is the one marked.
    await expect(item(panel.getByRole('tree'), `Section 7.3.2 ${WANTED}`)).toHaveAttribute('aria-current', 'location', { timeout: 10_000 })
  }
  await expect(page.locator(canvasOf(target)).first()).toBeVisible({ timeout: 30_000 })

  // Editing the contents is in the same panel, behind Edit contents.
  if (!(await panel.isVisible())) await button.click()
  await panel.getByRole('button', { name: 'Edit contents' }).click()
  await expect(panel.getByRole('textbox', { name: /New contents entry at page/ })).toBeVisible()
  expect(await panelOverlaps(page)).toEqual([])
  await shot(page, info, 'pdf-contents-view-editing')
  await panel.getByRole('button', { name: 'Done' }).click()
  await expect(panel.getByRole('tree', { name: 'Contents' })).toBeVisible()

  // A PDF with no contents has no Contents button.
  await open(page, plain)
  await expect(bar.getByRole('button', { name: 'Pages', exact: true }).or(bar.getByRole('button', { name: 'More', exact: true })).first()).toBeVisible()
  await expect(bar.getByRole('button', { name: 'Contents', exact: true })).toHaveCount(0)
  expect(policy).toEqual([])
})
