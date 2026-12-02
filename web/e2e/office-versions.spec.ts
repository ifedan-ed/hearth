// An Office document's details and versions, against the real engine
// (scripts/office-engines.sh), at desktop, phone and iPhone (WebKit).
import { expect, test } from '@playwright/test'
import { makeUser, openDetails, password, section, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { dismiss, editor, loaded, session, withParts } from './office-helpers'

test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engine (scripts/office-engines.sh up)')
test.setTimeout(180_000)

let bad: string[] = []
test.beforeEach(({ page }) => { bad = watchPolicy(page) })
test.afterEach(() => expect(bad, 'no policy violations on Hearth\'s pages').toEqual([]))

// An Office document's details beside the editor: the editor's own
// comments and chat are the document's, so Hearth's Comments and Chat are
// left out (Activity, Versions, Tags and Sharing stay; decisions.md,
// 2026-12-02, "One place to talk about an Office document"), and a
// version compared with the current file is a redline of the words that
// changed. A spreadsheet's comparison lists its changed cells and a
// presentation's its changed text under the slide; a text file still has
// Hearth's comments.
test("an Office document: the editor's comments and chat, versions compared", async ({ page, baseURL }, info) => {
  const who = unique(info, 'ofv')
  await makeUser(baseURL!, who, { displayName: 'Vera Versions' })
  const api = await session(baseURL!, who)
  // Two saves of each, the first kept as a named version (versions saved
  // seconds apart are thinned to one).
  const twice = async (path: string, kind: string, first: Record<string, (t: string) => string>, then: Record<string, (t: string) => string>) => {
    const made = await api.json('POST', '/office/new', { folder: '/', kind, name: path.slice(1, path.lastIndexOf('.')) })
    const blank = await api.bytes(path)
    await api.put(path, withParts(blank, first))
    await api.put(path, withParts(blank, then))
    const vs = await api.json('GET', '/files/versions?path=' + encodeURIComponent(path))
    await api.json('PATCH', `/files/versions/${vs.versions[0].id}`, { path, label: 'First draft' })
    return made.id as number
  }
  const paras = (...ps: string[]) => (t: string) => t.replace(/<w:body>.*?<w:sectPr>/s, '<w:body>' + ps.map((p) => `<w:p><w:r><w:t xml:space="preserve">${p}</w:t></w:r></w:p>`).join('') + '<w:sectPr>')
  const doc = await twice('/Minutes.docx', 'document',
    { 'word/document.xml': paras('Minutes of the meeting', 'The budget was approved for March.', 'Next meeting in April.') },
    { 'word/document.xml': paras('Minutes of the meeting', 'The budget was approved for May after a vote.', 'Next meeting in April.', 'Ada joins the team.') })
  const cells = (...cs: [string, string][]) => (t: string) => t.replace('<sheetData/>', '<sheetData><row r="1">' + cs.map(([r, v]) => v.startsWith('=') ? `<c r="${r}"><f>${v.slice(1)}</f><v>0</v></c>` : `<c r="${r}" t="inlineStr"><is><t>${v}</t></is></c>`).join('') + '</row></sheetData>')
  await twice('/Budget.xlsx', 'spreadsheet',
    { 'xl/worksheets/sheet1.xml': cells(['A1', 'Rent'], ['B1', '900'], ['C1', '=B1*12']) },
    { 'xl/worksheets/sheet1.xml': cells(['A1', 'Rent'], ['B1', '950'], ['C1', '=B1*12'], ['D1', 'Raised']) })
  const slide = (title: string, sub: string) => (t: string) => {
    let n = 0
    return t.replace(/<a:p><a:endParaRPr[^>]*\/><\/a:p>/g, () => `<a:p><a:r><a:rPr lang="en-US"/><a:t>${n++ === 0 ? title : sub}</a:t></a:r></a:p>`)
  }
  await twice('/Talk.pptx', 'presentation', { 'ppt/slides/slide1.xml': slide('Quarterly review', 'Sales grew a little') },
    { 'ppt/slides/slide1.xml': slide('Quarterly review', 'Sales grew a lot') })
  await api.put('/notes.txt', Buffer.from('plain words\n'))

  await signIn(page, who, password)
  await signedIn(page)
  await page.goto(`/office/${doc}`)
  await loaded(page)
  const ed = await editor(page)
  await dismiss(page)
  // The editor's own comments and chat are there (on a computer, its left
  // bar); the bar over it has no Chat of Hearth's.
  if (info.project.name === 'desktop') {
    await expect(ed.locator('#left-btn-comments')).toBeVisible()
    await expect(ed.locator('#left-btn-chat')).toBeVisible()
  }
  await expect(page.locator('.office-bar').getByRole('button', { name: 'Chat', exact: true })).toHaveCount(0)
  await page.locator('.office-bar').getByRole('button', { name: 'Versions' }).click()
  const pane = page.getByRole('complementary', { name: 'Details' })
  const heads = pane.locator('.dp-head .dp-label')
  await expect(heads.first()).toHaveText('Sharing')
  for (const name of ['Activity', 'Versions', 'Tags']) await expect(heads.filter({ hasText: new RegExp(`^${name}$`) })).toHaveCount(1)
  for (const name of ['Comments', 'Chat']) await expect(heads.filter({ hasText: new RegExp(`^${name}$`) })).toHaveCount(0)
  await shot(page, info, 'office-compare-01-pane')

  // The first draft against now: the words changed inside the edited
  // paragraph, and the paragraph added.
  const versions = await section(pane, 'Versions')
  await versions.locator('li').filter({ hasText: 'First draft' }).getByRole('button', { name: 'Compare with current' }).click()
  const cmp = page.getByRole('dialog', { name: 'Compare with current' })
  const red = cmp.getByRole('group', { name: 'Changes' })
  await expect(red.locator('.dp-redline-p.changed del')).toHaveText([/March/])
  await expect(red.locator('.dp-redline-p.changed ins').first()).toContainText('May')
  await expect(red.locator('.dp-redline-p.added')).toHaveText('Ada joins the team.')
  await expect(cmp.getByText('1 changed · 1 added')).toBeVisible()
  await shot(page, info, 'office-compare-02-redline')
  await cmp.getByRole('button', { name: 'Close' }).click()

  // In Files: the spreadsheet's changed cells, the presentation's changed
  // words under its slide, and Comments still there for a text file.
  await page.goto('/files')
  let details = await openDetails(page, 'Budget.xlsx')
  await expect(details.locator('.dp-head .dp-label').filter({ hasText: /^Comments$/ })).toHaveCount(0)
  let vs = await section(details, 'Versions')
  await vs.locator('li').filter({ hasText: 'First draft' }).getByRole('button', { name: 'Compare with current' }).click()
  const sheet = page.getByRole('dialog', { name: 'Compare with current' }).getByRole('table')
  await expect(sheet.locator('tbody tr')).toHaveCount(2)
  await expect(sheet.locator('tr.changed')).toContainText(['B1'])
  await expect(sheet.locator('tr.changed del')).toHaveText('900')
  await expect(sheet.locator('tr.changed ins')).toHaveText('950')
  await expect(sheet.locator('tr.added')).toContainText('Raised')
  await shot(page, info, 'office-compare-03-cells')
  await page.getByRole('dialog', { name: 'Compare with current' }).getByRole('button', { name: 'Close' }).click()
  await details.getByRole('button', { name: 'Close details' }).click()

  details = await openDetails(page, 'Talk.pptx')
  vs = await section(details, 'Versions')
  await vs.locator('li').filter({ hasText: 'First draft' }).getByRole('button', { name: 'Compare with current' }).click()
  const slides = page.getByRole('dialog', { name: 'Compare with current' })
  await expect(slides.locator('.dp-redline-section')).toHaveText(['Slide 1'])
  await expect(slides.locator('.dp-redline-p.changed del')).toHaveText('little')
  await expect(slides.locator('.dp-redline-p.changed ins')).toHaveText('lot')
  await shot(page, info, 'office-compare-04-slides')
  await slides.getByRole('button', { name: 'Close' }).click()
  await details.getByRole('button', { name: 'Close details' }).click()

  details = await openDetails(page, 'notes.txt')
  await expect(details.locator('.dp-head .dp-label').filter({ hasText: /^Comments$/ })).toHaveCount(1)
  await api.ctx.dispose()
})
