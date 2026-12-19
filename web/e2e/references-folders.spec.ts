// References as folders, duplicates done well and PubMed's abstracts
// (docs/plans/references-folders.md): the collection tree folding, Show
// items from subcollections, Unfiled, a search limited to chosen
// collections, moving a collection, dragging records onto one (desktop);
// duplicates in a collection, merging with the best fields picked, Not
// duplicates with undo, an import into a collection that names what was
// there already; a PubMed result's abstract in a popover (desktop) and
// under the result (every width); a misspelt PubMed search offered
// PubMed's own spelling. Desktop, phone and the iPhone (WebKit).
// Screenshots references-folders-*.
import { expect, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, nav, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

const list = (page: Page) => page.getByRole('grid', { name: 'References' })
const rows = (page: Page) => list(page).getByRole('row')

type Api = Awaited<ReturnType<typeof api>>

/** A person with a library, signed in through the API to fill it. */
async function person(baseURL: string, info: Parameters<typeof unique>[0], base: string) {
  const user = unique(info, base)
  await makeUser(baseURL, user)
  const a = await api(baseURL, user, password)
  const libs = (await a.call('GET', '/references/libraries') as { libraries: { id: number; team?: number }[] }).libraries
  return { user, a, lib: libs.find((l) => !l.team)!.id }
}

async function collection(a: Api, lib: number, name: string, parent?: number) {
  return (await a.call('POST', `/references/libraries/${lib}/collections`, { name, parent }) as { id: number }).id
}

async function record(a: Api, lib: number, csl: Record<string, unknown>, coll?: number) {
  return (await a.call('POST', `/references/libraries/${lib}/items`, { csl: { type: 'article-journal', ...csl }, collection: coll }) as { id: number }).id
}

test('collections as folders: the tree, subcollections, Unfiled, a search in chosen collections, moving', async ({ page, baseURL }, info) => {
  const { user, a, lib } = await person(baseURL!, info, 'reffold')
  const thesis = await collection(a, lib, 'Thesis')
  const ch1 = await collection(a, lib, 'Chapter 1', thesis)
  const methods = await collection(a, lib, 'Methods', ch1)
  const grant = await collection(a, lib, 'Grant')
  await record(a, lib, { title: 'Valve repair in children with rheumatic disease' }, thesis)
  await record(a, lib, { title: 'Valve replacement outcomes in young adults' }, ch1)
  await record(a, lib, { title: 'Handheld echocardiography for valve screening' }, methods)
  await record(a, lib, { title: 'Budget notes for the screening programme' }, grant)
  await record(a, lib, { title: 'An unfiled paper on valve surgery' })
  await a.dispose()
  void methods

  const policy = watchPolicy(page)
  await signIn(page, user, password)
  await signedIn(page)
  await page.goto(`/references/${lib}`)
  await expect(rows(page)).toHaveCount(5)

  // The tree folds: Chapter 1 is inside Thesis, closed at first.
  let n = await nav(page, 'References')
  await expect(n.getByRole('link', { name: /^Thesis/ })).toBeVisible()
  await expect(n.getByRole('link', { name: /^Chapter 1/ })).toHaveCount(0)
  await n.getByRole('button', { name: 'Open Thesis' }).click()
  await n.getByRole('button', { name: 'Open Chapter 1' }).click()
  await expect(n.getByRole('link', { name: /^Methods/ })).toBeVisible()
  await shot(page, info, 'references-folders-tree')
  await n.getByRole('link', { name: /^Thesis/ }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Thesis' })).toBeVisible()
  await expect(rows(page)).toHaveCount(1)

  // Show items from subcollections: Thesis with Chapter 1 and Methods.
  await page.getByRole('button', { name: 'View' }).click()
  await page.getByRole('menuitemcheckbox', { name: 'Show items from subcollections' }).click()
  await expect(rows(page)).toHaveCount(3)
  await shot(page, info, 'references-folders-subcollections')
  // Kept after a reload, and the open collection's parents stay open.
  await page.reload()
  await expect(rows(page)).toHaveCount(3)

  // A search here, in the whole library, or in chosen collections.
  await page.getByLabel('Search references').fill('valve')
  await expect(rows(page)).toHaveCount(3)
  const scope = page.getByLabel('Search in')
  await scope.selectOption({ label: 'All references' })
  await expect(rows(page)).toHaveCount(4)
  await scope.selectOption({ label: 'Choose collections…' })
  const d = page.getByRole('dialog', { name: 'Search in' })
  // The collection open is ticked to start with, and covers those in it.
  await expect(d.getByLabel('Thesis')).toBeChecked()
  await expect(d.getByLabel('Chapter 1')).toBeDisabled()
  await d.getByLabel('Thesis').uncheck()
  await d.getByLabel('Chapter 1').check()
  await d.getByLabel('Grant').check()
  // Ticking Chapter 1 covers Methods.
  await expect(d.getByLabel('Methods')).toBeDisabled()
  await shot(page, info, 'references-folders-scope-dialog')
  await d.getByRole('button', { name: 'Search' }).click()
  await expect(scope).toHaveValue('chosen')
  await expect(rows(page)).toHaveCount(2)
  await page.getByLabel('Search references').fill('screening')
  await expect(rows(page)).toHaveCount(2)
  await shot(page, info, 'references-folders-scope')
  await page.getByLabel('Search references').fill('')

  // Unfiled: the record in no collection.
  n = await nav(page, 'References')
  await n.getByRole('link', { name: 'Unfiled' }).click()
  await expect(rows(page)).toHaveCount(1)
  await expect(rows(page).first()).toContainText('An unfiled paper')

  // Move Grant into Thesis from its menu.
  n = await nav(page, 'References')
  await n.getByRole('button', { name: 'Actions for Grant' }).click()
  await page.getByRole('menuitem', { name: 'Move to' }).click()
  await page.getByRole('dialog', { name: 'Move Grant' }).getByRole('button', { name: 'Thesis' }).click()
  await expect(page.getByText('Moved Grant')).toBeVisible()
  // Thesis is open, so Grant shows inside it, one level in.
  n = await nav(page, 'References')
  await expect(n.locator('.nav-depth-1').filter({ has: page.getByRole('link', { name: /^Grant/ }) })).toBeVisible()

  // On a computer, a record dragged onto a collection joins it.
  if (!isPhone(info) && info.project.name.includes('desktop')) {
    await n.getByRole('link', { name: 'Unfiled' }).click()
    await expect(rows(page)).toHaveCount(1)
    await rows(page).first().dragTo(n.getByRole('link', { name: /^Grant/ }))
    await expect(page.getByText('1 reference added to Grant')).toBeVisible()
    await expect(page.getByText('Every reference is in a collection')).toBeVisible()
  }
  expect(policy).toEqual([])
})

test('duplicates: in a collection, merged with the best fields, Not duplicates, an import into a collection', async ({ page, baseURL }, info) => {
  const { user, a, lib } = await person(baseURL!, info, 'refdup')
  const review = await collection(a, lib, 'Review')
  // Two copies in Review, edited by hand to add the same DOI. Supplying
  // the DOI on creation would reuse the first verified Crossref record
  // and lose the distinct PubMed fields we need to exercise merging.
  async function editedCopy(csl: Record<string, unknown>) {
    const id = await record(a, lib, { title: csl.title }, review)
    await a.call('PATCH', `/references/items/${id}`, { csl: { type: 'article-journal', ...csl } })
    return id
  }
  const pubmed = await editedCopy({ title: 'Secondary antibiotic prophylaxis for latent rheumatic heart disease', author: [{ family: 'Beaton', given: 'A' }, { family: 'Okello', given: 'E' }],
    'container-title': 'N Engl J Med', issued: { 'date-parts': [[2022, 1]] }, PMID: '34767324', DOI: '10.1056/NEJMoa2102074', page: '230-240' })
  const crossref = await editedCopy({ title: 'Secondary Antibiotic Prophylaxis for Latent Rheumatic Heart Disease', author: [{ family: 'Beaton', given: 'Andrea' }, { family: 'Okello', given: 'Emmy' }, { family: 'Sable', given: 'Craig' }],
    'container-title': 'New England Journal of Medicine', issued: { 'date-parts': [[2022, 1, 20]] }, DOI: '10.1056/nejmoa2102074', abstract: 'Latent rheumatic heart disease is common.' })
  expect(crossref).not.toBe(pubmed)
  // Two different papers that share a title, year and author.
  for (let i = 0; i < 2; i++) await record(a, lib, { title: 'Annual report of the national rheumatic heart disease register', author: [{ family: 'Mensah', given: 'K' }], issued: { 'date-parts': [[2021]] } })
  await a.dispose()

  const policy = watchPolicy(page)
  await signIn(page, user, password)
  await signedIn(page)
  await page.goto(`/references/${lib}/duplicates`)
  await expect(page.locator('.ref-dupe')).toHaveCount(2)
  await shot(page, info, 'references-folders-duplicates')

  // In Review: only the pair there.
  await page.getByLabel('Find duplicates in').selectOption({ label: 'Review' })
  await expect(page.locator('.ref-dupe')).toHaveCount(1)
  await expect(page.getByText('Same DOI')).toBeVisible()

  // Merge: the fuller record kept, the best values picked.
  await page.getByRole('button', { name: 'Merge' }).click()
  const md = page.getByRole('dialog', { name: 'Merge references' })
  const authors = md.getByRole('group', { name: 'Authors' })
  await expect(authors.getByRole('radio', { name: /Andrea Beaton/ })).toBeChecked()
  await expect(md.getByRole('group', { name: 'Journal or book' }).getByRole('radio', { name: 'New England Journal of Medicine' })).toBeChecked()
  await expect(md.getByText(/Also from the others: .*Abstract/)).toBeVisible()
  await shot(page, info, 'references-folders-merge')
  await md.getByRole('button', { name: 'Merge' }).last().click()
  await expect(page.getByText('1 copy merged and moved to the trash')).toBeVisible()
  await expect(page.getByText('No duplicates found')).toBeVisible()

  // The kept record has both identifiers and the abstract.
  await page.goto(`/references/${lib}/c/${review}`)
  await expect(rows(page)).toHaveCount(1)
  await rows(page).first().getByRole('button').first().click()
  const side = page.getByRole('complementary', { name: 'Reference' })
  await expect(side.getByRole('link', { name: /^10\.1056\/nejmoa2102074$/i })).toBeVisible()
  await expect(side.getByRole('link', { name: '34767324' })).toBeVisible()
  await expect(side.getByText('Latent rheumatic heart disease is common.')).toBeVisible()

  // Not duplicates, and undo.
  await page.goto(`/references/${lib}/duplicates`)
  await expect(page.locator('.ref-dupe')).toHaveCount(1)
  await page.getByRole('button', { name: 'Not duplicates' }).click()
  await expect(page.getByText('No duplicates found')).toBeVisible()
  await page.getByRole('button', { name: 'Undo' }).click()
  await expect(page.locator('.ref-dupe')).toHaveCount(1)
  await page.getByRole('button', { name: 'Not duplicates' }).click()
  await expect(page.getByText('No duplicates found')).toBeVisible()

  // An import into Review: the paper already there is named and put into
  // Review, never added twice or dropped unseen.
  await page.goto(`/references/${lib}/c/${review}`)
  await (await nav(page, 'References')).getByRole('button', { name: 'Import' }).click()
  const d = page.getByRole('dialog', { name: 'Add references' })
  await expect(d.getByLabel('References already in the library')).toHaveValue('use')
  const ris = 'TY  - JOUR\nTI  - Annual report of the national rheumatic heart disease register\nAU  - Mensah, K\nPY  - 2021\nER  - \n\n' +
    'TY  - JOUR\nTI  - Echocardiographic screening in Ugandan schools\nAU  - Okello, Emmy\nPY  - 2020\nER  - \n'
  await d.locator('input[type=file]').setInputFiles({ name: 'review.ris', mimeType: 'application/x-research-info-systems', buffer: Buffer.from(ris) })
  await expect(d.getByText('1 reference added')).toBeVisible()
  await d.getByText('1 was already in the library, added to Review').click()
  await expect(d.getByRole('button', { name: 'Annual report of the national rheumatic heart disease register' })).toBeVisible()
  await expect(d.getByText('same title, year and author')).toBeVisible()
  await shot(page, info, 'references-folders-import')
  await d.getByRole('button', { name: 'Done' }).click()
  await expect(rows(page)).toHaveCount(3)
  expect(policy).toEqual([])
})

test('PubMed: the abstract in a popover and under the result', async ({ page, baseURL }, info) => {
  const { user, a } = await person(baseURL!, info, 'refabs')
  await a.dispose()
  const policy = watchPolicy(page)
  await signIn(page, user, password)
  await signedIn(page)
  await page.goto('/references/pubmed')
  await page.getByLabel('Search PubMed').fill('GenBank[ti] AND Nucleic Acids Res[ta] AND 2013[dp]')
  await page.getByRole('search', { name: 'PubMed' }).getByRole('button', { name: 'Search', exact: true }).click()
  const item = page.locator('.ref-pm-item').filter({ hasText: 'PMID 23193287' })
  await expect(item).toBeVisible({ timeout: 20_000 })
  await expect(item.getByRole('button', { name: 'Abstract' })).toBeVisible({ timeout: 20_000 })
  if (!isPhone(info) && !info.project.name.includes('iphone')) {
    await item.locator('.ref-pm-title').hover()
    const peek = page.getByRole('tooltip')
    await expect(peek).toContainText('GenBank')
    await shot(page, info, 'references-folders-abstract-peek')
    await page.mouse.move(0, 0)
    await expect(peek).toHaveCount(0)
  }
  await item.getByRole('button', { name: 'Abstract' }).click()
  await expect(item.locator('.ref-pm-abstract')).toContainText('GenBank')
  await expect(item.getByRole('button', { name: 'Abstract' })).toHaveAttribute('aria-expanded', 'true')
  await shot(page, info, 'references-folders-abstract')
  expect(policy).toEqual([])
})

test('PubMed: a misspelt search offers Did you mean, which searches again', async ({ page, baseURL }, info) => {
  // The suggestion is NCBI's own speller's (ESpell), asked live. When it
  // is down (it answers its failure with an ERROR element, as on
  // 2026-12-10: "Couldn't resolve #PubmedSpellSrv") there is nothing to
  // offer; that case is internal/ncbi's TestSpellFailureNotKept.
  const espell = await fetch('https://eutils.ncbi.nlm.nih.gov/entrez/eutils/espell.fcgi?db=pubmed&term=rheumatik+hart+desease+childen').then((r) => r.text(), (e) => `<ERROR>${e}</ERROR>`)
  const down = /<ERROR>([^<]*)<\/ERROR>/.exec(espell)
  test.skip(!!down, `NCBI's ESpell is down: ${down?.[1]}`)
  const { user, a } = await person(baseURL!, info, 'refspell')
  await a.dispose()
  const policy = watchPolicy(page)
  await signIn(page, user, password)
  await signedIn(page)
  await page.goto('/references/pubmed')
  const search = page.getByRole('search', { name: 'PubMed' })
  // The field comes first and Search after it, at every width (a phone
  // rule of the list's head once put the button first).
  const field = await page.getByLabel('Search PubMed').boundingBox()
  const button = await search.getByRole('button', { name: 'Search', exact: true }).boundingBox()
  expect(field!.x).toBeLessThan(button!.x)
  expect(Math.abs(field!.y + field!.height / 2 - (button!.y + button!.height / 2))).toBeLessThan(4)
  await page.getByLabel('Search PubMed').fill('rheumatik hart desease childen')
  await search.getByRole('button', { name: 'Search', exact: true }).click()
  const fix = page.getByRole('button', { name: 'rheumatic heart disease children' })
  await expect(fix).toBeVisible({ timeout: 20_000 })
  await expect(page.getByText('Did you mean')).toBeVisible()
  await shot(page, info, 'references-pubmed-spelling')
  await fix.click()
  await expect(page.getByLabel('Search PubMed')).toHaveValue('rheumatic heart disease children')
  await expect(page.locator('.ref-pm-item').first()).toBeVisible({ timeout: 20_000 })
  // Plenty found now: no suggestion.
  await expect(page.getByText('Did you mean')).toHaveCount(0)
  expect(policy).toEqual([])
})
