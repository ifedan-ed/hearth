// References: a library from empty; adding papers by PMID (real PubMed),
// importing a RIS file, searching, the record in the sidebar (edit, a
// note, a tag), a collection and a selection moved into it, PubMed search
// with add-to-library, duplicates, export, the trash with undo, a team's
// library seen by a member, dark mode; and a library of 10,000 records
// (time to the list, rows drawn). Every step at desktop and phone width.
// Screenshots references-*.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, request, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, nav, openApp, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

const sampleRIS = fileURLToPath(new URL('./fixtures/references/sample.ris', import.meta.url))

const list = (page: Page) => page.getByRole('grid', { name: 'References' })
const row = (page: Page, title: string | RegExp) => list(page).getByRole('row').filter({ hasText: title })

async function addIDs(page: Page, text: string, added: string) {
  await (await nav(page, 'References')).getByRole('button', { name: 'Add reference' }).click()
  const d = page.getByRole('dialog', { name: 'Add references' })
  await d.getByLabel('DOI, PMID, PMCID, arXiv or ISBN').fill(text)
  await d.getByRole('button', { name: 'Add', exact: true }).click()
  await expect(d.getByText(added)).toBeVisible({ timeout: 20_000 })
  return d
}

async function openRecord(page: Page, title: string | RegExp) {
  await row(page, title).getByRole('button').first().click()
  const side = page.getByRole('complementary', { name: 'Reference' })
  await expect(side).toBeVisible()
  return side
}

test('a library from empty: identifiers, a file, search, the record, collections', async ({ page, baseURL }, info) => {
  const user = unique(info, 'ref')
  await makeUser(baseURL!, user)
  const policy = watchPolicy(page)
  await signIn(page, user, password)
  await signedIn(page)
  await openApp(page, 'References')
  await expect(page.getByText('No references yet')).toBeVisible()
  await shot(page, info, 'references-empty')

  // Two papers by PMID, looked up at PubMed.
  let d = await addIDs(page, '31194879\n23193287', '2 references added')
  await shot(page, info, 'references-added')
  await d.getByRole('button', { name: 'Done' }).click()
  await expect(row(page, 'Inhaled corticosteroids in children')).toBeVisible()
  await expect(row(page, /^GenBank/)).toBeVisible()

  // A RIS file, one of whose papers is new and two more.
  await (await nav(page, 'References')).getByRole('button', { name: 'Import' }).click()
  d = page.getByRole('dialog', { name: 'Add references' })
  await d.locator('input[type=file]').setInputFiles(sampleRIS)
  // The server looks the papers up at PubMed before it answers.
  await expect(d.getByText('3 references added')).toBeVisible({ timeout: 30_000 })
  await d.getByRole('button', { name: 'Done' }).click()
  await expect(list(page).getByRole('row')).toHaveCount(5)
  await shot(page, info, 'references-list')

  // The same file again: all three are already there.
  await (await nav(page, 'References')).getByRole('button', { name: 'Import' }).click()
  d = page.getByRole('dialog', { name: 'Add references' })
  await d.locator('input[type=file]').setInputFiles(sampleRIS)
  await expect(d.getByText('3 were already in the library')).toBeVisible()
  await d.getByRole('button', { name: 'Done' }).click()

  // Search reaches notes, abstracts and identifiers.
  await page.getByLabel('Search references').fill('mortality')
  await expect(list(page).getByRole('row')).toHaveCount(1)
  await page.getByLabel('Search references').fill('10.1093/nar/gks1195')
  await expect(row(page, /^GenBank/)).toHaveCount(1)
  await page.getByLabel('Search references').fill('')
  await expect(list(page).getByRole('row')).toHaveCount(5)

  // The record: its details, an edit, a note.
  let side = await openRecord(page, 'Inhaled corticosteroids in children')
  await expect(side.getByText('Cochrane Database')).toBeVisible()
  await expect(side.getByRole('link', { name: '31194879' })).toHaveAttribute('href', 'https://pubmed.ncbi.nlm.nih.gov/31194879/')
  await shot(page, info, 'references-record')
  await side.getByRole('button', { name: 'Edit' }).click()
  await side.getByLabel('Tags, separated by commas').fill('asthma, growth')
  await side.getByRole('button', { name: 'Save' }).click()
  await expect(side.getByLabel('Tags').getByText('growth')).toBeVisible()
  await side.getByRole('tab', { name: /Notes/ }).click()
  await side.getByRole('button', { name: 'Add note' }).click()
  await side.getByRole('textbox', { name: 'Note' }).fill('Budesonide slowed growth by **0.5 cm** a year.')
  await side.getByRole('button', { name: 'Save' }).click()
  await expect(side.locator('strong', { hasText: '0.5 cm' })).toBeVisible()
  await shot(page, info, 'references-note')
  // A note begun is asked about before the record is left.
  await side.getByRole('button', { name: 'Add note' }).click()
  await side.getByRole('textbox', { name: 'Note' }).fill('Half a thought')
  await side.getByRole('button', { name: 'Close sidebar' }).click()
  const question = page.getByRole('dialog', { name: 'Discard' })
  await question.getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(side.getByRole('textbox', { name: 'Note' })).toHaveValue('Half a thought')
  // So do the navigation's links, and the browser's Back.
  if (!isPhone(info)) {
    await page.getByRole('link', { name: 'Unfiled' }).click()
    await question.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(side.getByRole('textbox', { name: 'Note' })).toHaveValue('Half a thought')
  }
  const back = () => page.evaluate(() => history.back())
  await back()
  await question.getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(side.getByRole('textbox', { name: 'Note' })).toHaveValue('Half a thought')
  await back()
  await question.getByRole('button', { name: 'Discard', exact: true }).click()
  await expect(side).toBeHidden()
  await expect(list(page)).toBeVisible()
  await page.getByLabel('Search references').fill('budesonide')
  await expect(list(page).getByRole('row')).toHaveCount(1)
  await page.getByLabel('Search references').fill('')

  // A collection, and two records put in it from a selection.
  await (await nav(page, 'References')).getByRole('button', { name: 'New collection' }).click()
  d = page.getByRole('dialog', { name: 'New collection' })
  await d.getByLabel('Name').fill('Thesis')
  await d.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Thesis' })).toBeVisible()
  await expect(page.getByText('No references yet')).toBeVisible()
  await (await nav(page, 'References')).getByRole('link', { name: /^My library/ }).click()
  await row(page, 'predictors of mortality').getByRole('checkbox').dispatchEvent('click')
  await row(page, 'Characteristics, complications').getByRole('checkbox').dispatchEvent('click')
  await expect(page.getByRole('toolbar', { name: 'Selected references' }).getByText('2 selected')).toBeVisible()
  await shot(page, info, 'references-selected')
  await page.getByRole('button', { name: 'Add to collection' }).click()
  await page.getByRole('dialog', { name: 'Add to collection' }).getByRole('button', { name: 'Thesis' }).click()
  await (await nav(page, 'References')).getByRole('link', { name: /^Thesis/ }).click()
  await expect(list(page).getByRole('row')).toHaveCount(2)

  // The tag filter.
  await (await nav(page, 'References')).getByRole('link', { name: /^My library/ }).click()
  await (await nav(page, 'References')).getByRole('button', { name: /^growth/ }).click()
  await expect(list(page).getByRole('row')).toHaveCount(1)

  await (await nav(page, 'References')).getByRole('button', { name: /^growth/ }).click()

  // Trash with undo, then for real; then restore.
  await page.reload()
  await row(page, 'Rheumatic fever and rheumatic heart disease').getByRole('checkbox').dispatchEvent('click')
  await page.getByRole('button', { name: 'Move to trash' }).click()
  await page.getByRole('button', { name: 'Move to trash' }).last().click()
  await expect(list(page).getByRole('row')).toHaveCount(4)
  await (await nav(page, 'References')).getByRole('link', { name: 'Trash' }).click()
  await expect(list(page).getByRole('row')).toHaveCount(1)
  await shot(page, info, 'references-trash')
  await list(page).getByRole('checkbox').dispatchEvent('click')
  await page.getByRole('button', { name: 'Restore' }).click()
  await expect(list(page).getByRole('row')).toHaveCount(0)

  // Export: RIS of the whole library.
  await (await nav(page, 'References')).getByRole('button', { name: 'Export' }).click()
  d = page.getByRole('dialog', { name: 'Export' })
  await expect(d.getByText('The whole library')).toBeVisible()
  const dl = page.waitForEvent('download')
  await d.getByRole('link', { name: 'Export' }).click()
  const file = await (await dl).path()
  const ris = readFileSync(file, 'utf8')
  expect(ris).toContain('Rheumatic fever and rheumatic heart disease')
  expect(ris.match(/^TY {2}- /gm)).toHaveLength(5)

  // Dark.
  await page.emulateMedia({ colorScheme: 'dark' })
  await (await nav(page, 'References')).getByRole('link', { name: /^My library/ }).click()
  await openRecord(page, /^GenBank/)
  await shot(page, info, 'references-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  expect(policy).toEqual([])
})

test('PubMed offers Add for the selected destination and shows the pending paper', async ({ page, baseURL }, info) => {
  const who = unique(info, 'paper')
  await makeUser(baseURL!, who)
  const a = await api(baseURL!, who, password)
  const team = (await a.call('POST', '/teams', { name: 'Group ' + who }) as { team: { id: number } }).team
  const libs = (await a.call('GET', '/references/libraries') as { libraries: { id: number; team?: number }[] }).libraries
  const mine = libs.find(l => !l.team)!.id
  const group = libs.find(l => l.team === team.id)!.id
  const folder = (await a.call('POST', `/references/libraries/${group}/collections`, { name: 'Reading list' }) as { id: number }).id
  await a.call('POST', `/references/libraries/${mine}/identifiers`, { text: '23193287' })
  await a.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  await page.route('**/pubmed/abstracts?*', r => r.fulfill({ status: 503, json: { code: 'unavailable' } }), { times: 1 })
  await page.goto('/references/pubmed')
  const search = page.getByRole('search', { name: 'PubMed' })
  await search.getByLabel('Search PubMed').fill('GenBank[ti] AND Nucleic Acids Res[ta] AND 2013[dp]')
  const find = search.getByRole('button', { name: 'Search', exact: true })
  await find.click()
  const item = page.locator('.ref-pm-item').filter({ hasText: 'PMID 23193287' })
  const dest = page.getByLabel('Add to library')
  await dest.selectOption(String(mine))
  await expect(item.getByText('In library')).toBeVisible()
  await expect(page.getByText('Did you mean')).toHaveCount(0)
  await item.getByRole('button', { name: 'Abstract' }).click()
  await item.getByRole('button', { name: 'Try again' }).click()
  await expect(item.locator('.ref-pm-abstract')).toContainText('GenBank')
  await item.getByRole('button', { name: 'Abstract' }).click()
  await dest.selectOption(String(group))
  const add = item.getByRole('button', { name: 'Add', exact: true })
  await expect(add).toBeVisible()
  await page.route(`**/libraries/${group}/pubmed`, r => r.fulfill({ json: { papers: [] } }), { times: 1 })
  await add.click()
  await expect(page.getByRole('alert').filter({ hasText: 'Could not add PMID 23193287' })).toBeVisible()
  await dest.selectOption(String(mine))
  await expect(page.getByText(/Could not add PMID/)).toHaveCount(0)
  await dest.selectOption(String(group))
  let unblock!: () => void
  const delay = new Promise<void>(resolve => { unblock = resolve })
  let sent = 0
  await page.route(`**/libraries/${group}/pubmed`, async route => {
    sent++
    await delay
    await route.continue()
  })
  try {
    await add.click()
    await expect.poll(() => sent).toBe(1)
    await expect(item.getByRole('button', { name: /Adding/ })).toHaveAttribute('aria-busy', 'true')
    await expect(dest).toBeDisabled()
    await shot(page, info, 'refs-pubmed-busy')
  } finally {
    unblock()
  }
  await expect(item.getByText('In library')).toBeVisible()
  const collection = page.getByLabel('Add to collection')
  if (isPhone(info)) {
    const first = await dest.boundingBox()
    const second = await collection.boundingBox()
    expect(second!.width).toBeGreaterThanOrEqual(180)
    expect(second!.y).toBeGreaterThanOrEqual(first!.y + first!.height)
    expect(second!.height).toBeGreaterThanOrEqual(44)
  }
  await collection.selectOption(String(folder))
  await add.click()
  await expect(item.getByText('In collection')).toBeVisible()
  expect(sent).toBe(2)
  await page.goto(`/references/${group}/c/${folder}`)
  await expect(page.getByRole('grid', { name: 'References' }).getByRole('row').filter({ hasText: 'GenBank' })).toHaveCount(1)
})

test('PubMed search, add to the library, duplicates, a team library', async ({ page, baseURL }, info) => {
  const user = unique(info, 'refpm')
  const mate = unique(info, 'refmate')
  await makeUser(baseURL!, user)
  const m = await makeUser(baseURL!, mate)
  const a = await api(baseURL!, user, password)
  const team = (await a.call('POST', '/teams', { name: 'Cardiology ' + info.project.name }) as { team: { id: number } }).team
  await a.call('PUT', `/teams/${team.id}/members/${m.id}`, { role: 'member' })
  await signIn(page, user, password)
  await signedIn(page)
  await openApp(page, 'References')
  await (await nav(page, 'References')).getByRole('link', { name: 'Search PubMed' }).click()
  await page.getByLabel('Search PubMed').fill('GenBank[ti] AND Nucleic Acids Res[ta] AND 2013[dp]')
  if (isPhone(info)) await page.getByRole('button', { name: 'Filters', exact: true }).click()
  await page.getByLabel('Free full text').check()
  const started = Date.now()
  await page.getByRole('search', { name: 'PubMed' }).getByRole('button', { name: 'Search', exact: true }).click()
  const item = page.locator('.ref-pm-item').filter({ hasText: 'PMID 23193287' })
  await expect(item).toBeVisible({ timeout: 20_000 })
  info.annotations.push({ type: 'pubmed search ms', description: String(Date.now() - started) })
  await shot(page, info, 'references-pubmed')
  await item.getByRole('button', { name: 'Add' }).click()
  await expect(item.getByText('In library')).toBeVisible()
  // The same search again comes from the cache.
  const again = Date.now()
  await page.getByRole('search', { name: 'PubMed' }).getByRole('button', { name: 'Search', exact: true }).click()
  await expect(item.getByText('In library')).toBeVisible()
  info.annotations.push({ type: 'pubmed search again ms', description: String(Date.now() - again) })

  // A second copy made by hand (title, year and author the same): a duplicate.
  const libs = (await a.call('GET', '/references/libraries') as { libraries: { id: number; team?: number }[] }).libraries
  const mine = libs.find((l) => !l.team)!.id
  const teamLib = libs.find((l) => l.team === team.id)!.id
  await a.call('POST', `/references/libraries/${mine}/identifiers`, { text: '31194879' })
  await a.call('POST', `/references/libraries/${mine}/items`, { csl: { type: 'article-journal',
    title: 'Inhaled Corticosteroids in Children with Persistent Asthma: Effects of Different Drugs and Delivery Devices on Growth',
    author: [{ family: 'Axelsson', given: 'Inge' }], issued: { 'date-parts': [[2019, 6]] } } })
  await page.goto(`/references/${mine}/duplicates`)
  await expect(page.getByText('Same title, year and author')).toBeVisible()
  await shot(page, info, 'references-duplicates')
  await page.getByRole('button', { name: 'Merge' }).first().click()
  const md = page.getByRole('dialog', { name: 'Merge references' })
  await expect(md.getByRole('group', { name: 'Keep' })).toBeVisible()
  await md.getByRole('button', { name: 'Merge' }).last().click()
  await expect(page.getByText('No duplicates found')).toBeVisible()

  // The team's library: what one adds, the other sees.
  await a.call('POST', `/references/libraries/${teamLib}/identifiers`, { text: '31194879' })
  await a.dispose()
  const other = await page.context().browser()!.newContext({ viewport: page.viewportSize()! })
  const p2 = await other.newPage()
  await signIn(p2, mate, password)
  await signedIn(p2)
  await p2.goto(`/references/${teamLib}`)
  await expect(row(p2, 'Inhaled corticosteroids in children')).toBeVisible()
  await shot(p2, info, 'references-team')
  await other.close()
  console.log('references pubmed:', JSON.stringify(info.annotations))
})

test('Settings, References: one\'s own NCBI key is checked before it is kept', async ({ page, baseURL }, info) => {
  const user = unique(info, 'refkey')
  await makeUser(baseURL!, user)
  await signIn(page, user, password)
  await signedIn(page)
  await page.goto('/settings/references')
  await page.getByRole('button', { name: 'Add' }).click()
  await page.getByLabel('Key', { exact: true }).fill('0123456789abcdef0123456789abcdef0123')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('NCBI does not accept this key')).toBeVisible({ timeout: 20_000 })
  await shot(page, info, 'references-settings')
})

test('a library of 10,000 references', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'measured once, at desktop width')
  test.setTimeout(180_000)
  const user = unique(info, 'refbig')
  await makeUser(baseURL!, user)
  const a = await api(baseURL!, user, password)
  const libs = (await a.call('GET', '/references/libraries') as { libraries: { id: number }[] }).libraries
  const lib = libs[0].id
  // A RIS file of 10,000 made-up journal articles.
  let ris = ''
  for (let i = 0; i < 10000; i++) {
    ris += `TY  - JOUR\nAU  - Author${i % 97}, Given\nTI  - Study number ${i} of something in children ${i * 7919 % 10007}\nJO  - Journal ${i % 50}\nPY  - ${1990 + i % 35}\nER  - \n\n`
  }
  const r = await request.newContext({ baseURL })
  const signin = await r.post('/api/v1/auth/signin', { data: { login: user, password }, headers: { Origin: baseURL! } })
  const csrf = (await signin.json()).csrf
  const t0 = Date.now()
  const imp = await r.post(`/api/v1/references/libraries/${lib}/import?name=big.ris`, { data: Buffer.from(ris), headers: { 'X-CSRF-Token': csrf, Origin: baseURL!, 'Content-Type': 'application/octet-stream' } })
  expect(imp.status(), await imp.text()).toBe(200)
  info.annotations.push({ type: 'import 10000 ms', description: String(Date.now() - t0) })
  const { added, duplicates, problems } = await imp.json()
  expect({ added, duplicates, problems }).toEqual({ added: 10000, duplicates: 0, problems: [] })
  await r.dispose()
  await a.dispose()

  await signIn(page, user, password)
  await signedIn(page)
  const bytes: number[] = []
  page.on('response', async (res) => {
    if (res.url().includes('/items')) bytes.push(Number(res.headers()['content-length'] ?? (await res.body()).length))
  })
  const start = Date.now()
  await page.goto(`/references/${lib}`)
  await expect(page.getByText('10,000 references')).toBeVisible({ timeout: 30_000 })
  const ms = Date.now() - start
  const drawn = await list(page).getByRole('row').count()
  info.annotations.push({ type: 'open 10000 ms', description: String(ms) }, { type: 'rows drawn', description: String(drawn) }, { type: 'list bytes', description: String(bytes[0]) })
  expect(drawn).toBeLessThan(80)
  // Sorting is on the client: at once.
  const s0 = Date.now()
  await page.getByLabel('Sort').selectOption('title')
  await expect(list(page).getByRole('row').first()).toContainText('Study number 0 ')
  info.annotations.push({ type: 'sort 10000 ms', description: String(Date.now() - s0) })
  await page.getByRole('button', { name: 'Next', exact: true }).click()
  await expect(page.getByText('51-100 of 10,000')).toBeVisible()
  await shot(page, info, 'references-10000')
  console.log('references 10000:', JSON.stringify(info.annotations))
})
