// Check each Add reference method using a disposable library. Observe
// a slow reply separately from the time it takes the UI to react.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, nav, openApp, password, shot, signIn, signedIn, unique } from './helpers'

async function open(page: Page, base: string, info: TestInfo) {
  const who = unique(info, 'bib')
  await makeUser(base, who)
  await signIn(page, who, password)
  await signedIn(page)
  await openApp(page, 'References')
  await expect(page.getByText('No references yet')).toBeVisible()
  const trigger = (await nav(page, 'References')).getByRole('button', { name: 'Add reference' })
  // Start at the browser click. The driver's wait for the phone drawer
  // to stop moving and the trip back to the test process are separate.
  await trigger.evaluate(button => button.addEventListener('click', () => {
    performance.mark('reference-click')
    const sample = () => {
      if (!document.querySelector('dialog[open] .ref-identifiers textarea')?.getClientRects().length) {
        requestAnimationFrame(sample)
        return
      }
      performance.measure('reference-open', 'reference-click')
    }
    requestAnimationFrame(sample)
  }, { capture: true, once: true }))
  await trigger.click()
  const d = page.getByRole('dialog', { name: 'Add references' })
  await expect(d.locator('textarea').first()).toBeVisible()
  await page.waitForFunction(() => performance.getEntriesByName('reference-open').length > 0)
  const ms = await page.evaluate(() => performance.getEntriesByName('reference-open')[0].duration)
  console.log(`References [${info.project.name}] browser click to first field frame ${ms.toFixed(1)}ms`)
  return d
}

test('adding from identifiers, switching methods and returning to a draft', async ({ page, baseURL }, info) => {
  const d = await open(page, baseURL!, info)
  await shot(page, info, 'refs-identifiers')
  const field = d.locator('textarea:visible').first()
  // Three visible lines even when the touch minimum overrides min-height.
  expect(await field.evaluate(e => {
    const css = getComputedStyle(e)
    return (e.clientHeight - parseFloat(css.paddingTop) - parseFloat(css.paddingBottom)) / parseFloat(css.lineHeight)
  })).toBeGreaterThanOrEqual(2.95)
  await field.fill('31194879\n23193287')
  await d.getByRole('tab', { name: 'Import a file' }).click()
  await shot(page, info, 'refs-file')
  await d.getByRole('tab', { name: 'By hand' }).click()
  await shot(page, info, 'refs-hand')
  await d.getByRole('tab', { name: 'Identifiers' }).click()
  await expect(field).toHaveValue('31194879\n23193287')
  const start = Date.now()
  const answer = page.waitForResponse(r => r.url().endsWith('/identifiers') && r.request().method() === 'POST')
  if (isPhone(info)) await d.getByRole('button', { name: 'Add', exact: true }).click()
  else await field.press('Control+Enter')
  const r = await answer
  const stop = Date.now()
  expect(r.ok()).toBeTruthy()
  await expect(d.getByText('2 references added')).toBeVisible()
  console.log(`References [${info.project.name}] submit to answer ${stop - start}ms, reply to result ${Date.now() - stop}ms`)
  const added = d.getByRole('list', { name: 'Added references' })
  await expect(added.getByRole('button')).toHaveCount(2)
  await expect(added.getByRole('button', { name: /Inhaled corticosteroids/ })).toBeVisible()
  await shot(page, info, 'refs-imported')
  await added.getByRole('button', { name: /Inhaled corticosteroids/ }).click()
  const record = page.getByRole('complementary', { name: 'Reference' })
  await expect(record).toContainText('Inhaled corticosteroids')
  await record.getByRole('button', { name: 'Close sidebar', exact: true }).click()
  await expect(page.getByRole('row').filter({ hasText: 'Inhaled corticosteroids in children' })).toBeVisible()
})

test('there is one visible submission and no second write while looking up an identifier', async ({ page, baseURL }, info) => {
  const d = await open(page, baseURL!, info)
  let unblock!: () => void
  const release = new Promise<void>(resolve => { unblock = resolve })
  let sent = 0
  await page.route('**/identifiers', async route => {
    sent++
    await release
    await route.continue()
  })
  try {
    const box = d.getByRole('textbox', { name: 'DOI, PMID, PMCID, arXiv or ISBN' })
    await box.fill('31194879')
    await d.getByRole('button', { name: 'Add', exact: true }).click()
    await expect.poll(() => sent).toBe(1)
    await page.screenshot({ path: `screenshots/${info.project.name}/refs-busy.png` })
    await expect(d.getByRole('status')).toHaveText('Looking up references…')
    await expect(d.getByRole('tab', { name: 'By hand' })).toBeDisabled()
    await expect(box).not.toBeEditable()
    await box.press('Control+Enter')
    await expect(d.getByRole('button', { name: 'Add', exact: true })).toBeDisabled()
  } finally {
    unblock()
  }
  await expect(d).toBeHidden({ timeout: 20_000 })
  await expect(page.getByRole('complementary', { name: 'Reference' })).toContainText('Inhaled corticosteroids in children')
  expect(sent).toBe(1)
})

test('manual fields survive changing method and cancelling Discard, including at 320px', async ({ page, baseURL }, info) => {
  const d = await open(page, baseURL!, info)
  if (isPhone(info)) await page.setViewportSize({ width: 320, height: 592 })
  await page.emulateMedia({ colorScheme: 'dark' })
  const tabs = d.getByRole('tablist')
  const ids = tabs.getByRole('tab', { name: 'Identifiers' })
  await ids.press('End')
  const manual = tabs.getByRole('tab', { name: 'By hand' })
  await expect(manual).toBeFocused()
  await expect(manual).toHaveAttribute('aria-controls', (await d.getByRole('tabpanel', { name: 'By hand' }).getAttribute('id'))!)
  await expect(manual).toHaveAttribute('aria-selected', 'true')
  await d.getByRole('combobox', { name: 'Type', exact: true }).selectOption('book')
  const title = d.getByRole('textbox', { name: 'Title', exact: true })
  await title.fill('The library catalogue')
  await d.getByLabel('Authors', { exact: false }).fill('Mensah, Anna')
  await d.getByLabel('Year', { exact: true }).fill('2011')
  await d.getByLabel('Series', { exact: true }).fill('Reference books')
  await d.getByLabel('ISBN', { exact: true }).fill('9780306406157')
  await d.getByText('More details').click()
  const month = d.getByLabel('Month', { exact: true })
  const day = d.getByLabel('Day', { exact: true })
  await month.fill('17')
  await expect(d.getByRole('alert')).toHaveText('Enter a month from 1 to 12.')
  await month.fill('2')
  await day.fill('29')
  await expect(d.getByRole('alert')).toHaveText('Enter a day from 1 to 28.')
  await expect(d.getByRole('button', { name: 'Add', exact: true })).toBeDisabled()
  await day.fill('28')
  await expect(d.getByRole('alert')).toHaveCount(0)
  await d.getByLabel('Publisher', { exact: true }).fill('Example Press')
  await shot(page, info, 'refs-book-dark')
  expect(await d.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1)
  await expect(d.getByRole('button', { name: 'Add', exact: true })).toBeInViewport()
  await ids.click()
  await manual.click()
  await expect(title).toHaveValue('The library catalogue')
  await d.getByRole('button', { name: 'Close', exact: true }).click()
  await page.getByRole('dialog', { name: 'Discard' }).getByRole('button', { name: 'Cancel' }).click()
  await expect(title).toHaveValue('The library catalogue')
  const request = page.waitForRequest(r => r.method() === 'POST' && /\/references\/libraries\/\d+\/items$/.test(r.url()))
  await d.getByRole('button', { name: 'Add', exact: true }).click()
  expect((await request).postDataJSON().csl).toMatchObject({
    type: 'book', title: 'The library catalogue', issued: { 'date-parts': [[2011, 2, 28]] }, author: [{ family: 'Mensah', given: 'Anna' }], publisher: 'Example Press',
  })
  await expect(d).toBeHidden()
  const record = page.getByRole('complementary', { name: 'Reference' })
  await expect(record).toContainText('The library catalogue')
  await page.reload()
  await expect(record.getByText('Series', { exact: true })).toBeVisible()
  await expect(record.getByText('Reference books', { exact: true })).toBeVisible()
  await expect(record.getByText('ISBN', { exact: true })).toBeVisible()
  await expect(record.getByText('9780306406157', { exact: true })).toBeVisible()
})

test('a lost success reply keeps the paste and the saved record is visible after a retry', async ({ page, baseURL }, info) => {
  const d = await open(page, baseURL!, info)
  const field = d.locator('textarea:visible').first()
  let writes = 0
  await page.route('**/identifiers', async route => {
    const reply = await route.fetch()
    expect(reply.ok()).toBe(true)
    if (++writes === 1) {
      expect((await reply.json()).added).toBe(1)
      await route.fulfill({ status: 502, body: '' })
    } else await route.fulfill({ response: reply })
  })
  await field.fill('31194879')
  const add = d.getByRole('button', { name: 'Add', exact: true })
  await add.click()
  await expect(d.getByRole('alert')).toContainText('Could not confirm')
  await expect(field).toHaveValue('31194879')
  expect(writes).toBe(1)
  await add.click()
  await expect(d.getByText('1 was already in the library')).toBeVisible()
  await d.getByRole('button', { name: 'Done' }).click()
  await expect(d).toBeHidden()
  const rows = page.getByRole('grid', { name: 'References' }).getByRole('row')
  await expect(rows).toHaveCount(1)
  await expect(rows.first()).toContainText('Inhaled corticosteroids')
  expect(writes).toBe(2)
})

test('a slow previous count cannot undo the second addition', async ({ page, baseURL }, info) => {
  const d = await open(page, baseURL!, info)
  const field = d.locator('textarea:visible').first()
  const add = d.getByRole('button', { name: 'Add', exact: true })
  let release!: () => void
  const pause = new Promise<void>(resolve => { release = resolve })
  let held = false
  await page.route('**/references/libraries', async route => {
    const reply = await route.fetch()
    if ((await reply.json()).libraries[0].items === 1) {
      held = true
      await pause
    }
    await route.fulfill({ response: reply })
  })
  try {
    await field.fill('31194879\nnot-an-id')
    await add.click()
    await d.getByRole('button', { name: 'Edit list' }).click()
    await expect.poll(() => held).toBe(true)
    await field.fill('23193287')
    await add.click()
    await expect(d).toBeHidden()
    const record = page.getByRole('complementary', { name: 'Reference' })
    await expect(record).toContainText('GenBank')
    await record.getByRole('button', { name: 'Close sidebar' }).click()
    await expect(record).toBeHidden()
    const library = (await nav(page, 'References')).getByRole('link', { name: /My library/ })
    await expect(library).toContainText('2')
    const delayed = page.waitForResponse(r => r.url().endsWith('/references/libraries'))
    release()
    await (await delayed).finished()
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
    await expect(library).toContainText('2')
  } finally { release() }
})

test('an unresolved identifier can be corrected and an existing record opens from the result', async ({ page, baseURL }, info) => {
  const d = await open(page, baseURL!, info)
  const field = d.locator('textarea:visible').first()
  const add = d.getByRole('button', { name: 'Add', exact: true })
  await field.fill('31194879\nnot-an-id')
  await add.click()
  await expect(d.getByText('1 problem')).toBeVisible()
  await expect(d.getByText(/not-an-id/)).toBeVisible()
  await shot(page, info, 'refs-problem')
  await d.getByRole('button', { name: 'Edit list' }).click()
  await expect(field).toHaveValue('not-an-id')
  await field.fill('23193287')
  const retry = page.waitForRequest(r => r.method() === 'POST' && r.url().endsWith('/identifiers'))
  await add.click()
  expect((await retry).postDataJSON().text).toBe('23193287')
  await expect(d).toBeHidden()
  await expect(page.getByRole('complementary', { name: 'Reference' })).toContainText('GenBank')
  await expect(page.getByRole('grid', { name: 'References' }).getByRole('row')).toHaveCount(2)
})

test('a submitted list is no longer a draft, including a duplicate and a rejected entry', async ({ page, baseURL }, info) => {
  const d = await open(page, baseURL!, info)
  const field = d.getByRole('textbox')
  const add = d.getByRole('button', { name: 'Add', exact: true })
  await field.fill('31194879\nnot-an-id')
  await add.click()
  await d.getByRole('button', { name: 'Edit list' }).click()
  await field.fill('31194879\nnot-an-id')
  await d.getByRole('button', { name: 'Add', exact: true }).click()
  await expect(d.getByText('1 problem')).toBeVisible()
  await d.getByText('1 was already in the library').click()
  await d.getByRole('button', { name: /Inhaled corticosteroids/ }).click()
  await expect(d).toBeHidden()
  await expect(page.getByRole('complementary', { name: 'Reference' })).toContainText('Inhaled corticosteroids')
  await expect(page.getByRole('grid', { name: 'References' }).getByRole('row')).toHaveCount(1)
})

test('adding a web page brings its website and address into the short form', async ({ page, baseURL }, info) => {
  const d = await open(page, baseURL!, info)
  await d.getByRole('tab', { name: 'By hand' }).click()
  await d.getByRole('combobox', { name: 'Type', exact: true }).selectOption('webpage')
  await d.getByRole('textbox', { name: 'Title', exact: true }).fill('Venue notes')
  await d.getByLabel('Website', { exact: true }).fill('Meeting guide')
  await d.getByLabel('Web address', { exact: true }).fill('https://example.org/venue')
  await expect(d.getByLabel('DOI', { exact: true })).toBeHidden()
  const posted = page.waitForRequest(r => r.method() === 'POST' && /\/references\/libraries\/\d+\/items$/.test(r.url()))
  await d.getByRole('button', { name: 'Add', exact: true }).click()
  expect((await posted).postDataJSON().csl).toMatchObject({
    type: 'webpage', title: 'Venue notes', 'container-title': 'Meeting guide', URL: 'https://example.org/venue',
  })
  await expect(d).toBeHidden()
})

test('an oversized file is refused before upload, then a smaller file imports', async ({ page, baseURL }, info) => {
  const d = await open(page, baseURL!, info)
  await d.getByRole('tab', { name: 'Import a file' }).click()
  const sent: string[] = []
  page.on('request', r => {
    if (r.method() === 'POST' && /\/import\?/.test(r.url())) sent.push(new URL(r.url()).searchParams.get('name') ?? '')
  })
  const file = d.locator('input[type="file"]')
  await file.evaluate(input => {
    const picked = new DataTransfer()
    const block = new Blob([new Uint8Array(1024 * 1024)])
    picked.items.add(new File([...Array(50).fill(block), 'x'], 'large.ris'))
    ;(input as HTMLInputElement).files = picked.files
    input.dispatchEvent(new Event('change', { bubbles: true }))
  })
  await expect(d.getByRole('alert')).toHaveText('The file is larger than 50 MB')
  expect(sent).toEqual([])
  await file.setInputFiles({
    name: 'one.ris', mimeType: 'application/x-research-info-systems',
    buffer: Buffer.from('TY  - BOOK\nTI  - A smaller file\nAU  - Doe, Alex\nPY  - 2003\nER  - \n'),
  })
  await expect(d.getByText('1 reference added')).toBeVisible({ timeout: 20_000 })
  await expect(d.getByRole('alert')).toHaveCount(0)
  expect(sent).toEqual(['one.ris'])
  await d.getByRole('button', { name: 'Done' }).click()
  await expect(d).toBeHidden()
})

test('Back offers to discard the draft and keeps the selected team and collection on Cancel', async ({ page, baseURL }, info) => {
  const who = unique(info, 'dest')
  await makeUser(baseURL!, who)
  const a = await api(baseURL!, who, password)
  const name = 'Team ' + who
  const team = (await a.call('POST', '/teams', { name }) as { team: { id: number } }).team
  const libs = (await a.call('GET', '/references/libraries') as { libraries: { id: number; team?: number }[] }).libraries
  const mine = libs.find(l => !l.team)!.id
  const group = libs.find(l => l.team === team.id)!.id
  const folder = (await a.call('POST', `/references/libraries/${group}/collections`, { name: 'Research' }) as { id: number }).id
  await a.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto(`/references/${mine}`)
  await expect(page.getByText('No references yet')).toBeVisible()
  await (await nav(page, 'References')).getByRole('link', { name: new RegExp(name) }).click()
  await (await nav(page, 'References')).getByText('Research', { exact: true }).click()
  await (await nav(page, 'References')).getByRole('link', { name: 'Search PubMed' }).click()
  await expect(page.getByLabel('Add to library')).toHaveValue(String(group))
  await expect(page.getByLabel('Add to collection')).toHaveValue(String(folder))
  await (await nav(page, 'References')).getByRole('button', { name: 'Add reference', exact: true }).click()
  const d = page.getByRole('dialog', { name: 'Add references' })
  const dest = d.getByRole('group', { name: 'Destination' })
  await expect(dest).toContainText('Research')
  await d.getByRole('tab', { name: 'By hand' }).click()
  const title = d.getByRole('textbox', { name: 'Title', exact: true })
  await title.fill('Initial notes')
  await page.goBack()
  await page.getByRole('dialog', { name: 'Discard' }).getByRole('button', { name: 'Cancel' }).click()
  await expect(title).toHaveValue('Initial notes')
  await expect(dest).toContainText(name)
  await expect(dest).toContainText('Research')
  const posted = page.waitForRequest(r => r.method() === 'POST' && /\/references\/libraries\/\d+\/items$/.test(r.url()))
  await d.getByRole('button', { name: 'Add', exact: true }).click()
  const saved = await posted
  expect(saved.url()).toContain(`/libraries/${group}/items`)
  expect(saved.postDataJSON().collection).toBe(folder)
  await expect(d).toBeHidden()
  const record = page.getByRole('complementary', { name: 'Reference' })
  await expect(record).toContainText('Initial notes')
  await expect(record.getByLabel('Collections', { exact: true })).toContainText('Research')
  await record.getByRole('button', { name: 'Close sidebar' }).click()
  await expect(record).toBeHidden()
  await (await nav(page, 'References')).getByRole('link', { name: /My library/ }).click()
  await (await nav(page, 'References')).getByRole('link', { name: 'Search PubMed' }).click()
  await expect(page.getByLabel('Add to library')).toHaveValue(String(mine))
})

test('a verified paper entered by hand keeps new draft details visible until the user decides', async ({ page, baseURL }, info) => {
  const d = await open(page, baseURL!, info)
  const add = d.getByRole('button', { name: 'Add', exact: true })
  await d.getByRole('textbox').fill('31194879\nwrong')
  await add.click()
  const original = d.getByRole('list', { name: 'Added references' }).getByRole('button')
  await expect(original).toContainText('Inhaled corticosteroids')
  const title = await original.innerText()
  await d.getByRole('button', { name: 'Edit list' }).click()
  await d.getByRole('textbox').fill('')
  await d.getByRole('tab', { name: 'By hand' }).click()
  await d.getByRole('textbox', { name: 'Title', exact: true }).fill(title)
  await d.getByText('More details').click()
  await d.getByLabel('PMID', { exact: true }).fill('31194879')
  const tags = d.getByLabel('Tags, separated by commas')
  await tags.fill('unsaved draft tag')
  await add.click()
  await expect(d.getByRole('alert')).toContainText('already in My library')
  await expect(tags).toHaveValue('unsaved draft tag')
  await d.getByRole('button', { name: 'Open existing reference' }).click()
  await page.getByRole('dialog', { name: 'Discard' }).getByRole('button', { name: 'Discard' }).click()
  await expect(d).toBeHidden()
  const record = page.getByRole('complementary', { name: 'Reference' })
  await expect(record).toContainText('Inhaled corticosteroids')
  await expect(record).not.toContainText('unsaved draft tag')
  await expect(page.getByRole('grid', { name: 'References' }).getByRole('row')).toHaveCount(1)
})

test('changing tags leaves imported name parts and date ranges intact', async ({ page, baseURL }, info) => {
  const d = await open(page, baseURL!, info)
  const author = [{ family: 'Merwe', 'non-dropping-particle': 'van der', given: 'Tessa', suffix: 'Jr' }]
  const issued = { 'date-parts': [[2018, 1, 15], [2019, 6, 18]] }
  const input = [{ type: 'book', title: 'The archive', author, issued }]
  await d.getByRole('tab', { name: 'Import a file' }).click()
  await d.locator('input[type="file"]').setInputFiles({
    name: 'archive.json', mimeType: 'application/json', buffer: Buffer.from(JSON.stringify(input)),
  })
  await d.getByRole('button', { name: 'The archive' }).click()
  const side = page.getByRole('complementary', { name: 'Reference' })
  await side.getByRole('button', { name: 'Edit' }).click()
  await side.getByLabel('Tags, separated by commas').fill('history')
  const patch = page.waitForRequest(r => r.method() === 'PATCH' && /\/references\/items\/\d+$/.test(r.url()))
  await side.getByRole('button', { name: 'Save' }).click()
  expect((await patch).postDataJSON().csl).toMatchObject({ author, issued })
  await expect(side.getByLabel('Tags').getByText('history')).toBeVisible()
})

test('a late reply cannot open a record behind a Close question', async ({ page, baseURL }, info) => {
  const d = await open(page, baseURL!, info)
  let unblock!: () => void
  const release = new Promise<void>(resolve => { unblock = resolve })
  let sent = 0
  await page.route('**/identifiers', async (route) => {
    sent++
    await release
    await route.continue()
  })
  try {
    await d.getByRole('textbox').fill('31194879')
    await d.getByRole('button', { name: 'Add', exact: true }).click()
    await expect.poll(() => sent).toBe(1)
    await d.getByRole('button', { name: 'Close', exact: true }).click()
    const question = page.getByRole('dialog', { name: 'Close', exact: true })
    await expect(question).toBeVisible()
    const reply = page.waitForResponse(r => r.url().endsWith('/identifiers') && r.request().method() === 'POST')
    unblock()
    expect((await reply).ok()).toBeTruthy()
    await expect(d).toBeVisible()
    await question.getByRole('button', { name: 'Cancel' }).click()
    await expect(page.getByRole('complementary', { name: 'Reference' })).toContainText('Inhaled corticosteroids in children')
    expect(sent).toBe(1)
  } finally {
    unblock()
  }
})
