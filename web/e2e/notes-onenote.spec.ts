// Notes: importing OneNote's own files in the browser. A notebook package
// (.onepkg) through the Import dialog with its progress and result, the
// imported page opened (heading, to-do boxes, nested lists, a table, a
// picture and a pen drawing as OneNote's sample shows them), a real
// OneNote export whose link between pages leads to the other page, a
// lone section with an attached file, and a password-protected section
// refused in words. At desktop and phone width. Screenshots o1-o8.
import { existsSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page } from '@playwright/test'
import { isPhone, makeUser, nav, openApp, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

// The OneNote reader (scripts/build-onenote.sh), which the test server
// embeds when it is built; without it the server cannot read these files.
const reader = existsSync(fileURLToPath(new URL('../../internal/notes/importer/onenote/wasm/hearth-onenote.wasm', import.meta.url)))
const sample = (name: string) => fileURLToPath(new URL(`../../internal/notes/importer/testdata/onenote/${name}`, import.meta.url))
const editor = (page: Page) => page.getByRole('textbox', { name: 'Page text' })

// importFile runs the Import dialog on one OneNote file and returns the
// dialog (still open, on its result or its error).
async function importFile(page: Page, file: string, notebook: string) {
  await (await nav(page, 'Notebooks')).getByRole('button', { name: 'Import notes' }).click()
  const d = page.getByRole('dialog', { name: 'Import notes' })
  await d.getByLabel('From').selectOption('onenote')
  await d.getByLabel('Export file').setInputFiles(sample(file))
  await d.getByLabel('Notebook name').fill(notebook)
  await d.getByRole('button', { name: 'Import' }).click()
  return d
}

// openPage opens a section of a notebook, then a page in it.
async function openPage(page: Page, notebook: string, section: string, title: RegExp) {
  const n = await nav(page, 'Notebooks')
  const book = n.locator('.note-book').filter({ hasText: notebook })
  const link = book.getByRole('link', { name: section, exact: true })
  if (!(await link.isVisible())) await book.getByRole('button', { name: notebook, exact: true }).click()
  await link.click()
  await page.getByRole('region', { name: 'Pages' }).getByRole('link', { name: title }).click()
}

test('notes: OneNote import', async ({ page, baseURL }, info) => {
  test.setTimeout(150_000)
  test.skip(!reader, 'needs the OneNote reader (scripts/build-onenote.sh)')
  const policy = watchPolicy(page)
  const name = unique(info, 'on')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await openApp(page, 'Notes')

  // The dialog offers OneNote's own files.
  await (await nav(page, 'Notebooks')).getByRole('button', { name: 'Import notes' }).click()
  const d = page.getByRole('dialog', { name: 'Import notes' })
  await d.getByLabel('From').selectOption('onenote')
  await expect(d.getByLabel('Export file')).toHaveAttribute('accept', /\.onepkg/)
  await d.getByLabel('Export file').setInputFiles(sample('notebook.onepkg'))
  await d.getByLabel('Notebook name').fill('Lab book')
  await shot(page, info, 'o1-import-dialog')
  // The request held back a moment, so the progress shows.
  await page.route('**/api/v1/notes/import?**', async (r) => { await new Promise((ok) => setTimeout(ok, 1500)); await r.continue() }, { times: 1 })
  await d.getByRole('button', { name: 'Import' }).click()
  await expect(d.getByRole('progressbar', { name: /Uploading|Importing/ })).toBeVisible()
  await shot(page, info, 'o1b-importing')
  await expect(d.getByRole('status')).toHaveText('Imported 4 pages in 3 sections')
  await expect(d.getByRole('region', { name: 'Not imported' })).toHaveCount(0)
  await shot(page, info, 'o2-import-result')
  await d.getByRole('button', { name: 'Done' }).click()
  await expect(d).toBeHidden()

  // Sections in OneNote's order, the group's name before its sections.
  const n = await nav(page, 'Notebooks')
  const book = n.locator('.note-book').filter({ hasText: 'Lab book' })
  await expect(book.getByRole('link')).toHaveText(['New Section 1', 'New Section Group - New Section 1', 'New Section Group - New Section 2'])
  if (isPhone(info)) await page.keyboard.press('Escape')

  // The sample page as OneNote shows it.
  await openPage(page, 'Lab book', 'New Section 1', /Test Page/)
  const e = editor(page)
  await expect(e.getByRole('heading', { name: 'ABCDEF' })).toBeVisible()
  await expect(e.locator('ul[data-type="taskList"] li')).toHaveCount(2)
  await expect(e.locator('ul[data-type="taskList"] li').nth(1)).toHaveAttribute('data-checked', 'true')
  await expect(e.locator('ul ul ul li')).toHaveCount(1)
  await expect(e.locator('ol ol ol li')).toHaveCount(1)
  await expect(e.locator('table').first().locator('tr')).toHaveCount(2)
  await expect(e.locator('table').first()).toContainText('A')
  await expect(e.getByRole('link', { name: 'magna' })).toHaveAttribute('href', 'https://example.com')
  const pic = e.locator('.note-image img')
  await expect(pic).toBeVisible()
  expect(await pic.evaluate((i: HTMLImageElement) => i.naturalWidth)).toBeGreaterThan(100)
  await expect(e.locator('.note-ink svg path, .note-ink img').first()).toBeVisible()
  await shot(page, info, 'o3-imported-page')
  await pic.scrollIntoViewIfNeeded()
  await shot(page, info, 'o4-imported-picture')

  // A real OneNote export: its link to another page opens that page.
  await importFile(page, 'joplin-test.onepkg', 'Export')
  await expect(d.getByRole('status')).toHaveText('Imported 7 pages in 5 sections')
  await d.getByRole('button', { name: 'Done' }).click()
  await openPage(page, 'Export', 'Tést!', /Testing…/)
  await expect(page.getByLabel('Page title')).toHaveValue('Testing…')
  await expect(editor(page).getByRole('link', { name: 'Page 2' })).toHaveAttribute('href', /^wiki:/)
  await editor(page).getByRole('link', { name: 'Page 2' }).click()
  await expect(page.getByLabel('Page title')).toHaveValue('Page 2')
  await expect(editor(page).locator('.note-ink')).toBeVisible()
  await shot(page, info, 'o5-linked-page-with-ink')

  // A lone section with an attached file.
  await importFile(page, 'OneWithFileData.one', 'Attached')
  await expect(d.getByRole('status')).toHaveText('Imported 1 page in 1 section')
  await d.getByRole('button', { name: 'Done' }).click()
  await openPage(page, 'Attached', 'Attached', /Untitled page/)
  await expect(editor(page).locator('.note-attachment')).toContainText('testing.docx')
  await shot(page, info, 'o6-attachment')

  // OneDrive's download with a damaged section: the rest comes in, the
  // damaged one is named.
  await importFile(page, 'onedrive-truncated.zip', 'OneDrive')
  await expect(d.getByRole('status')).toHaveText('Imported 1 page in 1 section')
  await expect(d.getByRole('region', { name: 'Not imported' })).toContainText('truncated: could not be read')
  await shot(page, info, 'o8-skipped')
  await d.getByRole('button', { name: 'Done' }).click()

  // A password-protected section is refused, saying what to do.
  await importFile(page, 'Encryption.one', 'Locked')
  await expect(d.getByText(/password-protected: remove the password in OneNote/)).toBeVisible()
  await shot(page, info, 'o7-encrypted')
  await d.getByRole('button', { name: 'Cancel' }).click()

  expect(policy).toEqual([])
})
