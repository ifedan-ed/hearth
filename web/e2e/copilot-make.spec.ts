// What the Copilot makes on a card (2026-12-10): new folders (asked to
// put flash cards in a new subfolder, it said it had no tool to make a
// folder) and Forms and Tables. create_folder is a card of its own, and
// create_file into a missing folder the person named is one card that
// says "New folder" and makes both on the one Confirm; make_table,
// add_rows and make_form are cards that make the table, its rows and the
// form on Confirm. Each card fits the panel, at desktop and phone width,
// with nothing cut off or overlapping. Runs with the stand-in model
// (E2E_COPILOT_STANDIN=1). Screenshots nf1-nf3, ft1-ft4.
import { expect, test, type Locator, type Page } from '@playwright/test'
import { api, makeUser, password, sendChat, shot, signIn, signedIn, unique } from './helpers'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'the stand-in model (E2E_COPILOT_STANDIN=1) calls the tool by name')

// ask sends a message in the Copilot panel and gives the card it proposes.
async function ask(page: Page, panel: Locator, text: string, summary: string) {
  await panel.getByRole('textbox', { name: 'Ask the Copilot' }).fill(text)
  await sendChat(page, panel.locator('.cp-composer'))
  const card = panel.getByRole('group', { name: summary })
  await expect(card).toBeVisible({ timeout: 30_000 })
  return card
}

// value is the text of a card's field by its label.
function value(card: Locator, label: string) {
  return card.locator('.cp-field').filter({ has: card.page().locator('dt', { hasText: new RegExp(`^${label}$`) }) }).locator('dd')
}

// fits checks that a card lies within the panel across and that no two
// of its field rows overlap.
async function fits(panel: Locator, card: Locator) {
  const p = (await panel.boundingBox())!
  const c = (await card.boundingBox())!
  expect(c.x).toBeGreaterThanOrEqual(p.x - 1)
  expect(c.x + c.width).toBeLessThanOrEqual(p.x + p.width + 1)
  const rows = await card.locator('.cp-field dd').evaluateAll((dds) => dds.map((d) => {
    const r = d.getBoundingClientRect()
    return { top: r.top, bottom: r.bottom, scroll: d.scrollWidth > d.clientWidth + 1 }
  }))
  for (let i = 1; i < rows.length; i++) expect(rows[i].top).toBeGreaterThanOrEqual(rows[i - 1].bottom - 1)
  expect(rows.some((r) => r.scroll)).toBe(false)
}

test('copilot: create_folder and a file into a new folder are cards that make the folder on Confirm', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const name = unique(info, 'nf')
  await makeUser(baseURL!, name, { displayName: 'Nora Folder' })
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/files/all')
  await page.getByRole('button', { name: 'Copilot', exact: true }).click()
  const panel = page.getByRole('complementary', { name: 'Copilot' })
  await expect(panel.getByRole('heading', { name: 'How can I help?' })).toBeVisible()

  // create_folder: where and the name, and the folders above it it makes.
  let card = await ask(page, panel, `/tool create_folder ${JSON.stringify({ path: '/Intern Year/Rotations' })}`, 'Make the folder Rotations')
  await expect(value(card, 'In')).toHaveText('/Intern Year')
  await expect(value(card, 'Name')).toHaveText('Rotations')
  await expect(value(card, 'Also made')).toHaveText('/Intern Year')
  await fits(panel, card)
  await shot(page, info, 'nf1-create-folder-card')
  await card.getByRole('button', { name: 'Confirm' }).click()
  await expect(card.getByText('Done', { exact: true })).toBeVisible({ timeout: 30_000 })

  // A file into a new folder the message names (the call's own words
  // name it): one card, one Confirm.
  card = await ask(page, panel, `/tool create_file ${JSON.stringify({ path: '/Intern Year/Flashcards/Heart sounds.md', content: '# Heart sounds\n\n- S1: the AV valves close\n- S2: the semilunar valves close' })}`, 'Create the file Heart sounds.md')
  await expect(value(card, 'New folder')).toHaveText('/Intern Year/Flashcards')
  await expect(value(card, 'Folder')).toHaveText('/Intern Year/Flashcards')
  await fits(panel, card)
  await shot(page, info, 'nf2-new-folder-card')
  await card.getByRole('button', { name: 'Confirm' }).click()
  await expect(card.getByText('Done', { exact: true })).toBeVisible({ timeout: 30_000 })
  await shot(page, info, 'nf3-new-folder-done')

  // Both are in Files.
  const me = await api(baseURL!, name, password)
  try {
    const top = await me.call('GET', '/files/list?path=' + encodeURIComponent('/Intern Year'))
    expect(top.children.map((c: { name: string }) => c.name).sort()).toEqual(['Flashcards', 'Rotations'])
    const inner = await me.call('GET', '/files/list?path=' + encodeURIComponent('/Intern Year/Flashcards'))
    expect(inner.children.map((c: { name: string }) => c.name)).toEqual(['Heart sounds.md'])
  } finally {
    await me.dispose()
  }
})

test('copilot: make_table, add_rows and make_form are cards that make them on Confirm', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const name = unique(info, 'ft')
  await makeUser(baseURL!, name, { displayName: 'Tara Table' })
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/tables')
  await page.getByRole('button', { name: 'Copilot', exact: true }).click()
  const panel = page.getByRole('complementary', { name: 'Copilot' })
  await expect(panel.getByRole('heading', { name: 'How can I help?' })).toBeVisible()

  // A table with its columns.
  let card = await ask(page, panel, `/tool make_table ${JSON.stringify({ title: 'Reading list', columns: [
    { title: 'Book', kind: 'text' }, { title: 'Pages', kind: 'number' }, { title: 'Status', kind: 'choice', choices: ['To read', 'Reading', 'Done'] }] })}`,
  'Make the table Reading list')
  await expect(value(card, 'Columns')).toHaveText('Book: text\nPages: number\nStatus: choice (To read, Reading, Done)')
  await fits(panel, card)
  await shot(page, info, 'ft1-make-table-card')
  await card.getByRole('button', { name: 'Confirm' }).click()
  await expect(card.getByText('Done', { exact: true })).toBeVisible({ timeout: 30_000 })

  // Rows, by the table's title.
  card = await ask(page, panel, `/tool add_rows ${JSON.stringify({ table: 'Reading list', rows: [
    { Book: 'Middlemarch', Pages: 880, Status: 'To read' }, { Book: 'Persuasion', Status: 'Reading' }] })}`, 'Add 2 rows to Reading list')
  await expect(value(card, '2 rows')).toHaveText('Book: Middlemarch; Pages: 880; Status: To read\nBook: Persuasion; Status: Reading')
  await fits(panel, card)
  await shot(page, info, 'ft2-add-rows-card')
  await card.getByRole('button', { name: 'Confirm' }).click()
  await expect(card.getByText('Done', { exact: true })).toBeVisible({ timeout: 30_000 })

  // A form with its questions.
  card = await ask(page, panel, `/tool make_form ${JSON.stringify({ title: 'Workshop feedback', questions: [
    { title: 'How useful was it?', kind: 'scale', required: true },
    { title: 'Which part did you like best?', kind: 'single', choices: ['Talks', 'Practice', 'Lunch'] }] })}`, 'Make the form Workshop feedback')
  await expect(value(card, '2 questions')).toHaveText('How useful was it? (scale, required)\nWhich part did you like best? (single: Talks, Practice, Lunch)')
  await fits(panel, card)
  await shot(page, info, 'ft3-make-form-card')
  await card.getByRole('button', { name: 'Confirm' }).click()
  await expect(card.getByText('Done', { exact: true })).toBeVisible({ timeout: 30_000 })
  await shot(page, info, 'ft4-done')

  // Both are in their apps.
  const me = await api(baseURL!, name, password)
  try {
    const forms = await me.call('GET', '/forms')
    expect(JSON.stringify(forms)).toContain('Workshop feedback')
    const tables = await me.call('GET', '/tables')
    expect(JSON.stringify(tables)).toContain('Reading list')
  } finally {
    await me.dispose()
  }
})
