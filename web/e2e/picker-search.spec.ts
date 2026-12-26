// The file pickers' search by name (files/PickSearch.tsx): signing's PDF
// picker (Sign a PDF) and the shared "choose from Files" dialog (Merge).
// A word finds the PDFs in every folder, each with its folder; a file the
// picker refuses is not among them; Enter or a tap takes one; clearing the
// field brings the folder back. Pictures go to screenshots/picker-search.
import { readFileSync } from 'node:fs'
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { person } from './pdfpage'

test.setTimeout(120_000)
const shots = 'screenshots/picker-search'
const pdf = readFileSync(new URL('./fixtures/doc.pdf', import.meta.url))

async function look(page: Page, info: TestInfo, name: string) {
  await page.waitForLoadState('networkidle', { timeout: 5_000 }).catch(() => {})
  await page.screenshot({ path: `${shots}/${info.project.name}-${name}.png` })
}

// files makes the person's tree: a PDF two folders down, one at the top,
// and a text file whose name matches too (not a PDF: never offered).
async function files(page: Page, info: TestInfo, baseURL: string, base: string) {
  const s = await person(page, info, baseURL, base)
  await s.json('POST', '/files/folder', { path: '/Contracts' })
  await s.json('POST', '/files/folder', { path: '/Contracts/2026' })
  const lease = await s.upload('/Contracts/2026/Lease agreement.pdf', pdf)
  await s.upload('/Contracts/lease notes.txt', Buffer.from('notes'))
  const other = await s.upload('/Other.pdf', pdf)
  return { lease, other }
}

// field is the search field; on a phone its text must be 16px or more
// (iOS zooms the page into a smaller one).
async function field(page: Page) {
  const f = page.getByRole('searchbox', { name: 'Search by name' })
  await expect(f).toBeVisible()
  const size = await f.evaluate((e) => parseFloat(getComputedStyle(e).fontSize))
  if (page.viewportSize()!.width < 1024) expect(size, 'no zoom on focus').toBeGreaterThanOrEqual(16)
  return f
}

test('signing: search finds a PDF in any folder; Enter or a tap signs it', async ({ page, baseURL }, info) => {
  const { lease, other } = await files(page, info, baseURL!, 'picksign')
  await page.goto('/pdf/signing/sign')
  await expect(page.getByText('Choose the PDF to sign.')).toBeVisible()
  const f = await field(page)
  await look(page, info, 'sign-1-folder')

  await f.fill('lease')
  const found = page.getByRole('listbox', { name: 'Found' })
  const row = found.getByRole('option', { name: /Lease agreement\.pdf/ })
  await expect(row).toBeVisible()
  await expect(row).toContainText('Contracts › 2026')
  await expect(found.getByText('lease notes.txt')).toHaveCount(0)
  await expect(found.getByRole('option')).toHaveCount(1)
  await look(page, info, 'sign-2-found')

  // Nothing found says so.
  await f.fill('zzzz')
  await expect(found.getByText('No matches')).toBeVisible()

  // Cleared: the recent PDFs are back, and the folders beside them.
  await f.fill('')
  await expect(page.getByRole('option', { name: /Lease agreement\.pdf/ })).toBeVisible()
  await page.getByRole('tab', { name: 'Folders' }).click()
  await expect(page.getByRole('button', { name: 'Contracts' })).toBeVisible()
  await expect(page.getByRole('option', { name: /Other\.pdf/ })).toBeVisible()
  await expect(found).toHaveCount(0)

  // Enter takes the first found.
  await f.fill('lease')
  await expect(row).toBeVisible()
  await f.press('Enter')
  await expect(page).toHaveURL(new RegExp(`file=${lease}`))

  // Enter straight after typing, before the pause has passed, takes
  // what the words now in the field find, never the last answer's file.
  await page.goto('/pdf/signing/sign')
  const g = await field(page)
  await g.fill('lease')
  await expect(row).toBeVisible()
  await g.fill('other')
  await g.press('Enter')
  await expect(page).toHaveURL(new RegExp(`file=${other}(&|$)`))

  // A tap (a click on desktop) takes one too.
  await page.goto('/pdf/signing/sign')
  await (await field(page)).fill('agreement')
  const tapped = page.getByRole('listbox', { name: 'Found' }).getByRole('option', { name: /Lease agreement\.pdf/ })
  if (!info.project.use.hasTouch) await tapped.click()
  else await tapped.tap()
  await expect(page).toHaveURL(new RegExp(`file=${lease}`))
})

test('choose from Files: search ticks PDFs from any folder; clearing returns to the folder', async ({ page, baseURL }, info) => {
  await files(page, info, baseURL!, 'pickmerge')
  await page.goto('/pdf?tool=merge')
  const dlg = page.getByRole('dialog', { name: 'PDFs to merge' })
  await expect(dlg).toBeVisible()
  const f = await field(page)
  await dlg.getByRole('tab', { name: 'Folders' }).click()
  await expect(dlg.getByRole('navigation', { name: 'Folder' })).toBeVisible()
  await look(page, info, 'merge-1-folder')

  await f.fill('lease')
  const found = dlg.getByRole('listbox', { name: 'Found' })
  const lease = found.getByRole('option', { name: 'Lease agreement.pdf' })
  await expect(lease).toBeVisible()
  await expect(lease).toContainText('Contracts › 2026')
  await expect(found.getByRole('option')).toHaveCount(1)
  await expect(dlg.getByRole('navigation', { name: 'Folder' })).toHaveCount(0)
  // Enter ticks the first found.
  await f.press('Enter')
  await expect(lease).toHaveClass(/chosen/)
  await look(page, info, 'merge-2-found')

  // Another word and Enter at once, before the pause has passed: the
  // new word's file is ticked, never the last answer's again.
  await f.fill('other')
  await f.press('Enter')
  const other = found.getByRole('option', { name: 'Other.pdf' })
  await expect(other).toHaveClass(/chosen/)
  await expect(other).toContainText('Files')
  await f.fill('lease')
  await expect(lease).toHaveClass(/chosen/)
  // A tap unticks and ticks one.
  await f.fill('other')
  const tap = async () => { if (!info.project.use.hasTouch) await other.click(); else await other.tap() }
  await tap()
  await expect(other).not.toHaveClass(/chosen/)
  await tap()
  await expect(other).toHaveClass(/chosen/)

  // Cleared: the folder view is back, the choice kept.
  await f.fill('')
  await expect(dlg.getByRole('navigation', { name: 'Folder' })).toBeVisible()
  await expect(dlg.getByRole('listbox', { name: 'Files' }).getByRole('button', { name: 'Contracts' })).toBeVisible()
  await look(page, info, 'merge-3-cleared')
  await dlg.getByRole('button', { name: 'Add 2' }).click()
  const order = page.getByRole('list', { name: 'PDFs in order' })
  await expect(order).toContainText('Lease agreement.pdf')
  await expect(order).toContainText('Other.pdf')
  await look(page, info, 'merge-4-added')
})
