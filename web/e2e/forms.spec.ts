// Forms: an owner makes a form in the editor (choices, a rule, a scale),
// opens it to anyone with the link, and a stranger answers it on the
// form's own page (the rule shows a question only after the right
// answer, what is missing is said before anything is sent); the owner
// reads the summary. A form for signed-in people takes a stranger
// through sign-in and back, a section at a time, and lets them change
// their answer; a deleted person's answer keeps their name. Desktop,
// phone and the iPhone (WebKit). Screenshots forms-*.
import { expect, test, type Browser, type TestInfo } from '@playwright/test'
import { adminPassword, api, fillSignIn, makeUser, openApp, password, shot, signedIn, signIn, unique, watchPolicy } from './helpers'

test.setTimeout(180_000)

// visitor is a fresh browser of someone else, with the project's screen.
async function visitor(browser: Browser, info: TestInfo, baseURL: string) {
  const { viewport, userAgent, deviceScaleFactor, isMobile, hasTouch } = info.project.use
  const ctx = await browser.newContext({ viewport, userAgent, deviceScaleFactor, isMobile, hasTouch, baseURL })
  return { ctx, page: await ctx.newPage() }
}

test('a form made in the editor, answered through its link, summed up', async ({ page, browser, baseURL }, info) => {
  const who = unique(info, 'form')
  await makeUser(baseURL!, who, { displayName: 'Ada Owner' })
  const a = await api(baseURL!, who, password)
  const policy = watchPolicy(page)
  await signIn(page, who, password)
  await signedIn(page)
  await openApp(page, 'Forms')
  await expect(page.getByRole('heading', { level: 1, name: 'Forms' })).toBeVisible()
  await page.getByRole('button', { name: 'New', exact: true }).click()
  await page.getByRole('dialog', { name: 'New form' }).getByLabel('Name').fill('Club survey')
  await page.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Club survey' })).toBeVisible()

  // The starter question: a choice of Yes and No, required.
  await page.getByRole('button', { name: /^Edit question/ }).click()
  await page.getByLabel('Question', { exact: true }).fill('Do you play?')
  await page.getByLabel('Choices: 1').fill('Yes')
  await page.getByRole('button', { name: 'Add choice' }).click()
  await page.getByLabel('Choices: 2').fill('No')
  await page.getByRole('switch', { name: 'Required' }).click()
  // A question shown only for Yes.
  // Add question offers the kinds; the kind can change once it is there.
  await page.getByRole('button', { name: 'Add question' }).click()
  await page.getByRole('menuitem', { name: 'One choice' }).click()
  await page.getByLabel('Question', { exact: true }).fill('Which position?')
  await page.getByLabel('Kind').selectOption('short')
  await page.getByRole('button', { name: 'Show this question only if…' }).click()
  const cond = page.getByRole('group', { name: 'Condition 1' })
  await expect(cond.getByLabel('Question')).toHaveValue(/q/)
  await expect(cond.getByLabel('Value')).toHaveValue('Yes')
  // A scale.
  await page.getByRole('button', { name: 'Add question' }).click()
  await page.getByRole('menuitem', { name: 'Linear scale' }).click()
  await page.getByLabel('Question', { exact: true }).fill('How much do you enjoy it?')
  await page.getByLabel('Label at the start').fill('Not at all')
  await page.getByLabel('Label at the end').fill('Very much')
  await expect(page.getByRole('status').filter({ hasText: /^Saved$/ })).toBeVisible({ timeout: 10_000 })
  await shot(page, info, 'forms-01-editor')

  // Settings: anyone with the link; then Open.
  await page.getByRole('navigation', { name: 'Form' }).getByRole('link', { name: 'Settings' }).click()
  await page.getByLabel('Anyone with the link').check()
  await page.getByLabel('Thank-you message').fill('Thanks, see you at training')
  // Saved by themselves, the status in the form's bar.
  await expect(page.getByRole('status').filter({ hasText: /^Saved$/ })).toBeVisible({ timeout: 10_000 })
  await shot(page, info, 'forms-02-settings')
  await page.getByRole('button', { name: 'Take answers', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Stop answers', exact: true })).toBeVisible()
  const form = (await a.call('GET', '/forms')).forms[0]
  const full = await a.call('GET', `/forms/${form.id}`)
  expect(full.settings.audience).toBe('anyone')
  const qs = full.body.sections[0].questions
  expect(qs.map((q: { title: string }) => q.title)).toEqual(['Do you play?', 'Which position?', 'How much do you enjoy it?'])
  expect(qs[1].showIf.conditions[0]).toMatchObject({ question: qs[0].id, op: 'is', value: 'Yes' })

  // A stranger answers on the form's own page.
  const v = await visitor(browser, info, baseURL!)
  const vp = watchPolicy(v.page)
  await v.page.goto(full.address)
  await expect(v.page.getByRole('heading', { level: 1, name: 'Club survey' })).toBeVisible()
  const position = v.page.getByLabel('Which position?')
  await expect(position).toBeHidden()
  await v.page.getByRole('button', { name: 'Send' }).click()
  await expect(v.page.getByText('This question needs an answer.')).toBeVisible()
  await shot(v.page, info, 'forms-03-fill-missing')
  await v.page.getByText('Yes', { exact: true }).click()
  await expect(v.page.getByText('This question needs an answer.')).toBeHidden()
  await expect(position).toBeVisible()
  await position.fill('Goalkeeper')
  await v.page.getByRole('radio', { name: '4', exact: true }).check()
  await shot(v.page, info, 'forms-04-fill')
  // One section: Send only, no Next or Back.
  await expect(v.page.getByRole('button', { name: 'Next' })).toBeHidden()
  await expect(v.page.getByRole('button', { name: 'Back' })).toBeHidden()
  // The page fits the phone: nothing wider than the screen, every field
  // 16 px or more (iOS zooms into smaller ones), every target 44 px.
  const fit = await v.page.evaluate(() => ({
    wide: document.documentElement.scrollWidth > window.innerWidth,
    small: [...document.querySelectorAll('input:not([type=radio]):not([type=checkbox]):not([type=hidden]), textarea, select')]
      .filter((e) => (e as HTMLElement).offsetParent && parseFloat(getComputedStyle(e).fontSize) < 16).length,
    low: [...document.querySelectorAll('button, .step span, .choice')]
      .filter((e) => (e as HTMLElement).offsetParent && e.getBoundingClientRect().height < 44).length,
  }))
  expect(fit).toEqual({ wide: false, small: 0, low: 0 })
  // No changes the rule back: the position is no longer asked or sent.
  await v.page.getByText('No', { exact: true }).click()
  await expect(position).toBeHidden()
  await v.page.getByText('Yes', { exact: true }).click()
  await v.page.getByRole('button', { name: 'Send' }).click()
  await expect(v.page.getByText('Thanks, see you at training')).toBeVisible()
  await shot(v.page, info, 'forms-05-done')
  expect(vp).toEqual([])
  await v.ctx.close()

  // The owner reads the summary.
  await page.getByRole('navigation', { name: 'Form' }).getByRole('link', { name: /^Answers/ }).click()
  await expect(page.getByText('1 answer', { exact: true })).toBeVisible()
  const play = page.getByRole('list', { name: 'Do you play?' })
  await expect(play.getByRole('listitem').filter({ hasText: 'Yes' })).toContainText('1 (100%)')
  await expect(page.getByRole('list', { name: 'Latest answers' })).toContainText('Goalkeeper')
  await shot(page, info, 'forms-06-answers')
  const rows = (await a.call('GET', `/tables/${full.tableId}/rows`)).rows
  expect(rows).toHaveLength(1)
  expect(Object.values(rows[0].data)).toEqual(expect.arrayContaining(['Yes', 'Goalkeeper', 4]))
  expect(policy).toEqual([])
  await a.dispose()
})

test('a form for signed-in people: sign in and back, sections, change the answer', async ({ browser, baseURL }, info) => {
  const owner = unique(info, 'fown')
  const member = unique(info, 'fmem')
  await makeUser(baseURL!, owner)
  await makeUser(baseURL!, member, { displayName: 'Sam Member' })
  const a = await api(baseURL!, owner, password)
  const made = await a.call('POST', '/forms', { title: 'Retreat' })
  const body = { sections: [
    { id: 's1', questions: [
      { id: 'come', kind: 'single', title: 'Coming?', required: true, choices: ['Yes', 'No'] },
      { id: 'nights', kind: 'number', title: 'Nights', min: 1, max: 7 },
    ] },
    { id: 's2', title: 'Food', showIf: { match: 'all', conditions: [{ question: 'come', op: 'is', value: 'Yes' }] }, questions: [
      { id: 'food', kind: 'grid', title: 'Meals', rows: ['Lunch', 'Dinner'], choices: ['Meat', 'Fish'], required: true },
    ] },
  ] }
  await a.call('PUT', `/forms/${made.id}`, { version: made.version, title: 'Retreat', body })
  await a.call('PUT', `/forms/${made.id}/settings`, { state: 'open', audience: 'signed_in', oneEach: true, allowEdit: true })

  const v = await visitor(browser, info, baseURL!)
  const p = v.page
  const policy = watchPolicy(p)
  await p.goto(made.address)
  // Sign in where the web app sent them, and come back to the form.
  await expect(p).toHaveURL(/\/forms\/answer\//)
  await fillSignIn(p, member, password)
  await expect(p.getByRole('heading', { level: 1, name: 'Retreat' })).toBeVisible()
  await expect(p.getByText('Answering as Sam Member')).toBeVisible()
  // A section at a time: Yes opens the second.
  await p.getByText('Yes', { exact: true }).click()
  await p.getByLabel('Nights').fill('9')
  await p.getByRole('button', { name: 'Next' }).click()
  await expect(p.getByText('Enter 7 or less.')).toBeVisible()
  await p.getByLabel('Nights').fill('2')
  await p.getByRole('button', { name: 'Next' }).click()
  await expect(p.getByRole('heading', { name: 'Food' })).toBeVisible()
  await p.getByRole('button', { name: 'Send' }).click()
  await expect(p.getByText('Answer every row.')).toBeVisible()
  await p.getByRole('row', { name: /^Lunch/ }).getByRole('radio', { name: /Fish/ }).check()
  await p.getByRole('row', { name: /^Dinner/ }).getByRole('radio', { name: /Meat/ }).check()
  await shot(p, info, 'forms-07-section')
  await expect(p.getByRole('button', { name: 'Next' })).toBeHidden()
  await p.getByRole('button', { name: 'Send' }).click()
  await expect(p.getByText('Your answer was sent.')).toBeVisible()
  // Their answer, to change.
  await p.getByRole('link', { name: 'Change your answer' }).click()
  await expect(p.getByLabel('Nights')).toHaveValue('2')
  await p.getByText('No', { exact: true }).click()
  await expect(p.getByRole('button', { name: 'Save changes' })).toBeVisible()
  await shot(p, info, 'forms-08-change')
  await p.getByRole('button', { name: 'Save changes' }).click()
  await expect(p.getByText('Your answer was sent.')).toBeVisible()
  const rows = (await a.call('GET', `/tables/${made.tableId}/rows`)).rows
  expect(rows).toHaveLength(1)
  expect(rows[0].data.title).toBe('Sam Member')
  expect(rows[0].data.coming).toBe('No')
  expect(rows[0].data.meals_lunch).toBeUndefined()
  expect(policy).toEqual([])
  await v.ctx.close()
  await a.dispose()
})

test('a pattern reads an emoji as one character, as the server does', async ({ browser, baseURL }, info) => {
  const owner = unique(info, 'fpat')
  await makeUser(baseURL!, owner)
  const a = await api(baseURL!, owner, password)
  const made = await a.call('POST', '/forms', { title: 'Three' })
  await a.call('PUT', `/forms/${made.id}`, { version: made.version, title: 'Three', body: { sections: [{ id: 's1', questions: [
    { id: 'code', kind: 'short', title: 'Code', pattern: '.{3}', message: 'Three characters' },
  ] }] } })
  await a.call('PUT', `/forms/${made.id}/settings`, { state: 'open', audience: 'anyone' })
  const v = await visitor(browser, info, baseURL!)
  await v.page.goto(made.address)
  await v.page.getByLabel('Code').fill('a😀b')
  await v.page.getByRole('button', { name: 'Send' }).click()
  await expect(v.page.getByText('Your answer was sent.')).toBeVisible()
  const rows = (await a.call('GET', `/tables/${made.tableId}/rows`)).rows
  expect(rows[0].data.code).toBe('a😀b')
  await v.ctx.close()
  await a.dispose()
})

test('a column deleted in Tables: the owner is told, Repair makes it again', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'fcol')
  await makeUser(baseURL!, owner)
  const a = await api(baseURL!, owner, password)
  const made = await a.call('POST', '/forms', { title: 'Kept' })
  await a.call('PUT', `/forms/${made.id}`, { version: made.version, title: 'Kept', body: { sections: [{ id: 's1', questions: [
    { id: 'name', kind: 'short', title: 'Name' },
  ] }] } })
  const cols = (await a.call('GET', `/tables/${made.tableId}/rows`)).columns as { id: number; title: string }[]
  await a.call('DELETE', `/tables/${made.tableId}/columns/${cols.find((c) => c.title === 'Name')!.id}`)
  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto(`/forms/${made.id}`)
  const box = page.getByRole('status', { name: "Answers' table" })
  await expect(box).toContainText('Name: no column in the table')
  await shot(page, info, 'forms-09-attention')
  await box.getByRole('button', { name: 'Repair' }).click()
  await expect(box).toBeHidden()
  expect((await a.call('GET', `/tables/${made.tableId}/rows`)).columns.map((c: { title: string }) => c.title)).toContain('Name')
  await a.dispose()
})

// Edits one at a time in the editor, each saved before the next: Other
// turned off and on again, a question removed and added again under its
// name. The answers' table keeps one column each, with no empty one left
// behind and no "(2)" (live, 2026-12-08: "Colour (Other)" stayed empty
// beside "Colour (Other) (2)").
test('Other off and on, a question removed and added again: one column each', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'fedit')
  await makeUser(baseURL!, owner)
  const a = await api(baseURL!, owner, password)
  await signIn(page, owner, password)
  await signedIn(page)
  await openApp(page, 'Forms')
  await page.getByRole('button', { name: 'New', exact: true }).click()
  await page.getByRole('dialog', { name: 'New form' }).getByLabel('Name').fill('Colours')
  await page.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Colours' })).toBeVisible()
  const form = (await a.call('GET', '/forms')).forms[0]
  // saved waits until the server's form has what the editor shows.
  const saved = async (want: (qs: { title: string; other?: boolean }[]) => boolean) => {
    await expect.poll(async () => want((await a.call('GET', `/forms/${form.id}`)).body.sections[0].questions), { timeout: 15_000 }).toBe(true)
  }
  await page.getByRole('button', { name: /^Edit question/ }).click()
  await page.getByLabel('Question', { exact: true }).fill('Colour')
  await page.getByLabel('Choices: 1').fill('Red')
  await page.getByRole('switch', { name: 'Offer Other' }).click()
  await saved((qs) => qs[0].title === 'Colour' && qs[0].other === true)
  await page.getByRole('switch', { name: 'Offer Other' }).click()
  await saved((qs) => !qs[0].other)
  await page.getByRole('switch', { name: 'Offer Other' }).click()
  await saved((qs) => qs[0].other === true)

  await page.getByRole('button', { name: 'Add question' }).click()
  await page.getByRole('menuitem', { name: 'Short answer' }).click()
  await page.getByLabel('Question', { exact: true }).fill('Name')
  await saved((qs) => qs.length === 2 && qs[1].title === 'Name')
  await page.getByRole('button', { name: 'Remove question' }).click()
  await saved((qs) => qs.length === 1)
  await page.getByRole('button', { name: 'Add question' }).click()
  await page.getByRole('menuitem', { name: 'Short answer' }).click()
  await page.getByLabel('Question', { exact: true }).fill('Name')
  await saved((qs) => qs.length === 2 && qs[1].title === 'Name')
  await shot(page, info, 'forms-10-edits')

  const cols = (await a.call('GET', `/tables/${form.tableId}/rows`)).columns.map((c: { title: string }) => c.title)
  expect(cols).toEqual(['Respondent', 'Colour', 'Colour (Other)', 'Name'])
  await a.dispose()
})

// Someone who answered a members' form is deleted (Maintainer, 2026-12-09):
// the answer stays, and the answers' table names them as they were named
// when they answered, in the Respondent column and in Created by (by
// the name kept with the answer, the account being gone); never blank.
// Desktop grid, phone cards, the iPhone.
test("a deleted person's answer keeps their name", async ({ page, browser, baseURL }, info) => {
  const owner = unique(info, 'fkeep')
  const member = unique(info, 'fgone')
  await makeUser(baseURL!, owner)
  const gone = await makeUser(baseURL!, member, { displayName: 'Rita Gone' })
  const a = await api(baseURL!, owner, password)
  const made = await a.call('POST', '/forms', { title: 'Colours' })
  await a.call('PUT', `/forms/${made.id}`, { version: made.version, title: 'Colours', body: { sections: [{ id: 's1', questions: [
    { id: 'c', kind: 'short', title: 'Colour' },
  ] }] } })
  await a.call('PUT', `/forms/${made.id}/settings`, { state: 'open', audience: 'signed_in' })

  const v = await visitor(browser, info, baseURL!)
  await v.page.goto(made.address)
  await fillSignIn(v.page, member, password)
  await expect(v.page.getByText('Answering as Rita Gone')).toBeVisible()
  await v.page.getByRole('textbox', { name: 'Colour' }).fill('Blue')
  await v.page.getByRole('button', { name: 'Send' }).click()
  await expect(v.page.getByText('Your answer was sent.')).toBeVisible()
  await v.ctx.close()

  const admin = await api(baseURL!, 'admin', adminPassword())
  await admin.call('DELETE', `/admin/users/${gone.id}`)
  await admin.dispose()

  // A view with Created by beside the Respondent column.
  await a.call('POST', `/tables/${made.tableId}/views`, { title: 'People', columns: ['title', 'created_by', 'colour'], isDefault: true })
  const rows = (await a.call('GET', `/tables/${made.tableId}/rows`)).rows
  expect(rows).toHaveLength(1)
  expect(rows[0].data.title).toBe('Rita Gone')
  expect(rows[0].createdBy).toBeUndefined()
  expect(rows[0].createdByName).toBe('Rita Gone')

  const policy = watchPolicy(page)
  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto(`/tables/${made.tableId}`)
  const grid = page.getByRole('grid', { name: /^Colours( rows)?$/ })
  await expect(grid.getByRole('gridcell').filter({ hasText: 'Rita Gone' })).toHaveCount(2)
  await expect(grid).toContainText('Blue')
  await shot(page, info, 'forms-11-deleted-respondent')
  expect(policy).toEqual([])
  await a.dispose()
})
