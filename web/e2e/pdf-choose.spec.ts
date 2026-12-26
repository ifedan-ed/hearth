// Choosing a PDF in the PDF app: the start page's cards (search, pages,
// Open a PDF, Upload, a drop), the picker (recent files, folders, what is
// chosen) and a merge's order. Looked at in both themes: screenshots
// pdf-choose-*.
import { readFileSync } from 'node:fs'
import { expect, test, type Page } from '@playwright/test'
import { dragOver, dropFiles, stopDrag } from './drop'
import { isPhone, shotThemes } from './helpers'
import { person } from './pdfpage'

test.setTimeout(180_000)
const fx = (n: string) => readFileSync(new URL('./fixtures/' + n, import.meta.url))

const cards = (page: Page) => page.locator('.pdf-recent').getByRole('listitem')
// drawn waits until the pictures in view have come.
const drawn = (page: Page, list: string) => expect.poll(() => page.locator(`${list} img`).evaluateAll((l) =>
  (l as HTMLImageElement[]).filter((i) => i.getBoundingClientRect().top < innerHeight).every((i) => i.complete && i.naturalWidth > 0)), { timeout: 30_000 }).toBe(true)

test('the start page, the picker and a merge, with their pages as pictures', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'pdfchoose')
  await s.json('POST', '/files/folder', { path: '/Contracts' })
  await s.json('POST', '/files/folder', { path: '/Reports' })
  for (const [to, from] of [
    ['/Contracts/Tenancy agreement 2026.pdf', 'tenancy-request.pdf'], ['/Contracts/Scanned contract.pdf', 'scanned-contract.pdf'],
    ['/Reports/Laboratory report.pdf', 'lab-report.pdf'], ['/Reports/Abstract for the conference in Lagos.pdf', 'abstract.pdf'],
    ['/W-9.pdf', 'fw9.pdf'], ['/Field guide.pdf', 'indented-book.pdf'], ['/Two columns.pdf', 'two-columns.pdf'],
    ['/Certificate.pdf', 'certificate.pdf'], ['/Brochure.pdf', 'brochure.pdf'],
  ]) await s.upload(to, fx(from))

  await page.goto('/pdf')
  await expect(cards(page)).toHaveCount(9)
  await expect(cards(page).first()).toContainText('Brochure.pdf')
  await expect(cards(page).filter({ hasText: 'Scanned contract.pdf' })).toContainText('Contracts · Just now')
  await drawn(page, '.pdf-recent')
  await expect(page.locator('.pdf-recent img')).toHaveCount(9)
  await shotThemes(page, info, 'pdf-choose-start')

  // Search, on the server; nothing found says so.
  const search = page.getByRole('searchbox', { name: 'Search PDFs' })
  await search.fill('contract')
  await expect(cards(page)).toHaveCount(1)
  await search.fill('zzzz')
  await expect(page.getByText('No matches')).toBeVisible()
  await search.fill('')
  await expect(cards(page)).toHaveCount(9)

  // Open a PDF: the folders, then the PDF; Back is the start page again.
  await page.getByRole('button', { name: 'Open a PDF' }).click()
  const open = page.getByRole('dialog', { name: 'Open a PDF' })
  await open.getByRole('button', { name: 'Contracts' }).click()
  await open.getByRole('option', { name: /Scanned contract\.pdf/ }).click()
  await expect(page).toHaveURL(/\/pdf\/\d+$/)
  await expect(page.locator('.pdf-pageno').first()).toContainText('of 3', { timeout: 30_000 })
  await page.goBack()
  // Opened last, so first.
  await expect(cards(page).first()).toContainText('Scanned contract.pdf')

  // A merge: chosen among the recent ones and in a folder.
  await page.goto('/pdf?tool=merge')
  const pick = page.getByRole('dialog', { name: 'PDFs to merge' })
  await expect(pick.getByRole('tab', { name: 'Recent' })).toHaveAttribute('aria-selected', 'true')
  await pick.getByRole('option', { name: 'W-9.pdf' }).click()
  await pick.getByRole('option', { name: 'Brochure.pdf' }).click()
  await drawn(page, '.pick')
  await shotThemes(page, info, 'pdf-choose-picker')
  await pick.getByRole('tab', { name: 'Folders' }).click()
  await expect(pick.getByRole('option', { name: 'W-9.pdf' })).toHaveAttribute('aria-selected', 'true')
  await drawn(page, '.pick')
  await shotThemes(page, info, 'pdf-choose-folders')
  await pick.getByRole('button', { name: 'Reports' }).click()
  const lab = pick.getByRole('option', { name: 'Laboratory report.pdf' })
  await expect(lab).toBeVisible()
  if (isPhone(info)) await lab.click()
  else {
    // By the keyboard: the arrows go by cards, Space ticks.
    await pick.getByRole('option').first().focus()
    await page.keyboard.press('ArrowRight')
    await page.keyboard.press('Space')
  }
  await expect(lab).toHaveAttribute('aria-selected', 'true')
  await pick.getByRole('button', { name: 'Add 3' }).click()

  // Their order: by the buttons, and by dragging a row's handle.
  const merge = page.getByRole('dialog', { name: 'Merge PDFs' })
  const rows = merge.getByRole('list', { name: 'PDFs in order' }).getByRole('listitem')
  const order = async (...names: string[]) => { for (const [i, n] of names.entries()) await expect(rows.nth(i)).toContainText(n) }
  await order('W-9.pdf', 'Brochure.pdf', 'Laboratory report.pdf')
  await drawn(page, '.pages')
  await shotThemes(page, info, 'pdf-choose-merge')
  await merge.getByRole('button', { name: 'Move W-9.pdf down' }).click()
  await order('Brochure.pdf', 'W-9.pdf', 'Laboratory report.pdf')
  const from = (await merge.getByRole('button', { name: 'Move Laboratory report.pdf', exact: true }).boundingBox())!
  const to = (await merge.getByRole('button', { name: 'Move Brochure.pdf', exact: true }).boundingBox())!
  await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2)
  await page.mouse.down()
  await page.mouse.move(to.x + to.width / 2, to.y + to.height / 2, { steps: 6 })
  await page.mouse.up()
  await order('Laboratory report.pdf', 'Brochure.pdf', 'W-9.pdf')
  await merge.getByRole('button', { name: 'Leave out W-9.pdf' }).click()
  await expect(rows).toHaveCount(2)
  await merge.getByRole('button', { name: 'Merge', exact: true }).click()
  await expect(page).toHaveURL(/\/pdf\/\d+$/, { timeout: 60_000 })
})

test('uploaded, dropped, and a page at a time', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'pdfpages')
  await page.goto('/pdf')
  await expect(page.getByText('No PDFs yet')).toBeVisible()
  await page.locator('.pdf-home input[type=file]').setInputFiles({ name: 'From device.pdf', mimeType: 'application/pdf', buffer: fx('doc.pdf') })
  await expect(cards(page)).toHaveCount(1, { timeout: 30_000 })
  await expect(cards(page).first()).toContainText('From device.pdf')
  if (!isPhone(info)) {
    await dragOver(page, '.pdf-home')
    await expect(page.getByRole('status').filter({ hasText: 'Upload PDFs' })).toBeVisible()
    await stopDrag(page)
    await dropFiles(page, '.pdf-home', [{ name: 'notes.txt', text: 'x' }])
    await expect(page.getByText('Only PDFs can be added here')).toBeVisible()
    await dropFiles(page, '.pdf-home', [{ name: 'Dropped.pdf', text: '%PDF-1.4' }])
    await expect(cards(page).filter({ hasText: 'Dropped.pdf' })).toHaveCount(1, { timeout: 30_000 })
  }
  const have = isPhone(info) ? 1 : 2
  for (let i = 0; i < 25; i++) await s.upload(`/Page ${i}.pdf`, fx('doc.pdf'))
  await page.reload()
  await expect(cards(page)).toHaveCount(24)
  const pager = page.getByRole('navigation', { name: 'Pages' })
  await expect(pager.getByRole('button', { name: 'Previous' })).toBeDisabled()
  await pager.getByRole('button', { name: 'Next' }).click()
  await expect(cards(page)).toHaveCount(1 + have)
  await expect(pager.getByRole('button', { name: 'Next' })).toBeDisabled()
  // Opened from the second page, Back finds that page again.
  await cards(page).filter({ hasText: 'From device.pdf' }).getByRole('link').click()
  await expect(page).toHaveURL(/\/pdf\/\d+$/)
  await page.goBack()
  await expect(pager).toContainText(`25-${25 + have}`)
  await pager.getByRole('button', { name: 'Previous' }).click()
  await expect(cards(page)).toHaveCount(24)
})
