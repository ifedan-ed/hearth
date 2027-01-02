// Building a form as a person does, key by key (typed and pasted, never
// filled in at once): choices taken over, listed and pasted, numbers and
// lists of file types, a choice's rule following its new name, removing
// and Undo, moving; what is typed kept through a reload, a lost network
// and someone else's save; a long form staying quick; a form past its
// closing date; and the form's own page: Enter, Back, no connection, a
// wide grid. Desktop, phone and the iPhone (WebKit). Screenshots
// forms-build-*.
import { expect, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { api, makeUser, password, shot, signedIn, signIn, unique } from './helpers'

test.setTimeout(180_000)

type Q = { id: string; kind: string; title: string; [k: string]: unknown }
const status = (p: Page) => p.locator('.forms-status')
const saved = (p: Page) => expect(status(p)).toHaveText('Saved', { timeout: 15_000 })
const tab = (p: Page, name: string) => p.getByRole('navigation', { name: 'Form' }).getByRole('link', { name })
const edit = (p: Page, title: string) => p.getByRole('button', { name: `Edit question: ${title}`, exact: true }).click()

// open makes an account and a form with these sections, and opens it.
async function open(page: Page, info: TestInfo, baseURL: string, sections?: { id: string; title?: string; questions: Q[] }[], settings?: object) {
  const who = unique(info, 'fbuild')
  await makeUser(baseURL, who, { displayName: 'Ada Owner' })
  const a = await api(baseURL, who, password)
  const made = await a.call('POST', '/forms', { title: 'Club day' })
  if (sections) await a.call('PUT', `/forms/${made.id}`, { version: made.version, title: 'Club day', body: { sections } })
  if (settings) await a.call('PUT', `/forms/${made.id}/settings`, settings)
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto(`/forms/${made.id}`)
  await expect(page.locator('#form-title')).toBeVisible()
  const get = () => a.call('GET', `/forms/${made.id}`)
  const questions = async (): Promise<Q[]> => (await get()).body.sections.flatMap((s: { questions: Q[] }) => s.questions)
  return { a, made, get, questions }
}

async function visitor(browser: Browser, info: TestInfo, baseURL: string) {
  const { viewport, userAgent, deviceScaleFactor, isMobile, hasTouch } = info.project.use
  const ctx = await browser.newContext({ viewport, userAgent, deviceScaleFactor, isMobile, hasTouch, baseURL })
  return { ctx, page: await ctx.newPage() }
}

const choices = (p: Page) => p.locator('.forms-list-row input').evaluateAll((es) => es.map((e) => (e as HTMLInputElement).value))

test('choices typed, repeated, pasted and taken out from the keyboard', async ({ page, baseURL }, info) => {
  const { questions } = await open(page, info, baseURL!)
  await edit(page, 'Untitled question')
  // The names the editor gives are typed over, in the first and in each
  // that Enter adds.
  await page.getByLabel('Choices: 1', { exact: true }).focus()
  await page.keyboard.type('Red')
  await page.keyboard.press('Enter')
  await expect(page.getByLabel('Choices: 2', { exact: true })).toBeFocused()
  await page.keyboard.type('Blue')
  await page.keyboard.press('Enter')
  await expect(page.getByLabel('Choices: 3', { exact: true })).toBeFocused()
  await page.keyboard.type('red')
  // The same name twice is said, not dropped without a word.
  await expect(page.getByText('The same name twice: only one is kept')).toBeVisible()
  // Backspace in an empty one takes it out.
  for (let i = 0; i < 4; i++) await page.keyboard.press('Backspace')
  await expect(page.getByLabel('Choices: 2', { exact: true })).toBeFocused()
  expect(await choices(page)).toEqual(['Red', 'Blue'])
  // A list copied from a document: a choice a line, without its bullets.
  await page.getByLabel('Choices: 2', { exact: true }).evaluate((el) => {
    const data = new DataTransfer()
    data.setData('text', '• Green\n• Light grey\r\n3. Black\n\n')
    el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }))
  })
  await expect.poll(() => choices(page)).toEqual(['Red', 'Blue', 'Green', 'Light grey', 'Black'])
  await shot(page, info, 'forms-build-01-choices')
  await saved(page)
  expect((await questions())[0].choices).toEqual(['Red', 'Blue', 'Green', 'Light grey', 'Black'])
})

test('a grid\'s rows keep their columns when rows come and go', async ({ page, baseURL }, info) => {
  const { questions } = await open(page, info, baseURL!, [{ id: 's1', questions: [
    { id: 'g', kind: 'grid', title: 'Food', rows: ['Lunch', 'Dinner', 'Supper'], choices: ['Meat', 'Fish'] },
  ] }])
  const were = (await questions())[0].columns as number[]
  await edit(page, 'Food')
  await page.getByRole('button', { name: 'Remove Lunch' }).click()
  await page.getByLabel('Rows: 1', { exact: true }).press('Enter')
  await expect(page.getByLabel('Rows: 2', { exact: true })).toBeFocused()
  await page.keyboard.type('Snack')
  await saved(page)
  const [g] = await questions()
  const now = g.columns as number[]
  expect(g.rows).toEqual(['Dinner', 'Snack', 'Supper'])
  expect([now[0], now[2]]).toEqual([were[1], were[2]])
  expect(were).not.toContain(now[1])
})

test('numbers, file types and points as they are typed', async ({ page, baseURL }, info) => {
  const { questions } = await open(page, info, baseURL!, [{ id: 's1', questions: [
    { id: 'n', kind: 'number', title: 'Degrees', correct: ['3'] }, { id: 'f', kind: 'file', title: 'Papers', maxMb: 10 },
  ] }], { state: 'draft', audience: 'signed_in', quiz: true })
  const type = async (label: string, text: string) => {
    await page.getByLabel(label).focus()
    await page.getByLabel(label).press('ControlOrMeta+a')
    await page.keyboard.press('Backspace')
    await page.keyboard.type(text)
  }
  await edit(page, 'Degrees')
  await type('Least', '-3.5')
  await type('Most', '1,5')
  await type('Points', '20')
  await expect(page.getByLabel('Least')).toHaveValue('-3.5')
  await expect(page.getByLabel('Most')).toHaveValue('1.5')
  await edit(page, 'Papers')
  await type('File types', '.PDF, docx, jpg')
  await type('Largest file (MB)', '25')
  await expect(page.getByLabel('File types')).toHaveValue('pdf, docx, jpg')
  await saved(page)
  const [n, f] = await questions()
  expect(n).toMatchObject({ min: -3.5, max: 1.5, points: 20 })
  expect(f).toMatchObject({ types: ['pdf', 'docx', 'jpg'], maxMb: 25 })
})

const ruled = (value: string) => ({ match: 'all', conditions: [{ question: 'c', op: 'is', value }] })
const three: { id: string; title?: string; questions: Q[] }[] = [
  { id: 's1', questions: [
    { id: 'c', kind: 'single', title: 'Coming?', choices: ['Yes', 'No'] },
    { id: 'h', kind: 'number', title: 'How many', showIf: ruled('Yes') },
    { id: 'n', kind: 'short', title: 'Name' },
  ] },
  { id: 's2', title: 'Food', questions: [{ id: 'd', kind: 'short', title: 'Diet' }] },
]

test('a rule follows its choice; removing and Undo; moving stays in place', async ({ page, baseURL }, info) => {
  const { questions, get } = await open(page, info, baseURL!, three)
  await edit(page, 'Coming?')
  await page.getByLabel('Choices: 1', { exact: true }).press('End')
  await page.keyboard.type(', gladly', { delay: 20 })
  await saved(page)
  expect((await questions())[1].showIf).toEqual(ruled('Yes, gladly'))

  // Removed, with the rule that used it; Undo brings both back and keeps
  // what was typed since.
  await page.getByRole('button', { name: 'Remove question' }).click()
  await expect(page.getByText('Question removed, with the rules that used it')).toBeVisible()
  await shot(page, info, 'forms-build-02-removed')
  await page.locator('#form-title').press('End')
  await page.keyboard.type(' out')
  await page.getByRole('button', { name: 'Undo' }).click()
  await saved(page)
  expect((await questions()).map((q) => q.title)).toEqual(['Coming?', 'How many', 'Name', 'Diet'])
  expect((await questions())[1].showIf).toEqual(ruled('Yes, gladly'))
  expect((await get()).title).toBe('Club day out')

  // Moved down twice, into the next section, the focus kept on the button
  // pressed (on Move up at the end).
  await edit(page, 'Name')
  const down = page.getByRole('button', { name: 'Move down' })
  await down.press('Enter')
  await expect(down).toBeFocused()
  await down.press('Enter')
  await expect(page.getByRole('button', { name: 'Move up' })).toBeFocused()
  await saved(page)
  expect((await get()).body.sections.map((s: { questions: Q[] }) => s.questions.map((q) => q.id))).toEqual([['c', 'h'], ['d', 'n']])
  await shot(page, info, 'forms-build-03-moved')

  // A section taken away and brought back with its questions.
  await page.getByRole('button', { name: 'Remove section 2' }).click()
  await page.getByRole('button', { name: 'Undo' }).last().click()
  await saved(page)
  expect((await get()).body.sections.map((s: { title?: string; questions: Q[] }) => [s.title ?? '', s.questions.length])).toEqual([['', 2], ['Food', 2]])
})

test('kept through a reload, a lost network and another tab', async ({ page, context, baseURL }, info) => {
  const { get, made } = await open(page, info, baseURL!, three)
  const title = page.locator('#form-title')
  // Reloaded before the pause is over.
  await title.fill('Before the reload')
  await page.reload()
  await expect.poll(async () => (await get()).title).toBe('Before the reload')
  await page.reload()
  await expect(title).toHaveValue('Before the reload')

  // Typed without a network: said, kept on the way through the tabs, and
  // saved by itself when it is back. A setting too.
  await tab(page, 'Settings').click()
  await expect(page.getByLabel('Thank-you message')).toBeVisible()
  await tab(page, 'Questions').click()
  await context.setOffline(true)
  await title.fill('Typed offline')
  await expect(status(page)).toHaveText('Not saved', { timeout: 10_000 })
  await expect(page.getByText('No connection. Your changes are kept')).toBeInViewport()
  await shot(page, info, 'forms-build-04-offline')
  await tab(page, 'Settings').click()
  await page.getByLabel('Thank-you message').fill('Thanks, all')
  await tab(page, 'Questions').click()
  await expect(title).toHaveValue('Typed offline')
  await context.setOffline(false)
  await expect.poll(async () => (await get()).title, { timeout: 20_000 }).toBe('Typed offline')
  await tab(page, 'Settings').click()
  await expect.poll(async () => (await get()).settings.thanks, { timeout: 20_000 }).toBe('Thanks, all')

  // Two tabs: each one's change is kept and shown in the other.
  await tab(page, 'Questions').click()
  const two = await context.newPage()
  await two.goto(`/forms/${made.id}`)
  await edit(two, 'Name')
  await two.getByRole('textbox', { name: 'Question', exact: true }).fill('Your full name')
  await saved(two)
  await edit(page, 'How many')
  await page.getByRole('textbox', { name: 'Question', exact: true }).fill('How many of you')
  await expect(page.getByText('Someone else changed this form too. Their changes were added.')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Edit question: Your full name' })).toBeVisible()
  await saved(page)
  await expect.poll(async () => (await get()).body.sections[0].questions.map((q: Q) => q.title)).toEqual(['Coming?', 'How many of you', 'Your full name'])
  // A setting changed on the page that was behind does not close what
  // the other opened.
  await two.getByRole('button', { name: 'Take answers' }).click()
  await expect(two.getByRole('button', { name: 'Stop answers' })).toBeVisible()
  await tab(page, 'Settings').click()
  await page.getByLabel('Thank-you message').fill('See you there')
  await expect.poll(async () => (await get()).settings.thanks).toBe('See you there')
  expect((await get()).settings.state).toBe('open')
  await two.close()
})

test('a form of eighty questions stays quick', async ({ page, baseURL }, info) => {
  const kinds = ['single', 'short', 'multiple', 'scale', 'grid', 'long']
  await open(page, info, baseURL!, [{ id: 's1', questions: Array.from({ length: 80 }, (_, i): Q => {
    const kind = kinds[i % 6]
    return { id: `q${i}`, kind, title: `Question ${i}`, choices: ['single', 'multiple', 'grid'].includes(kind) ? ['A', 'B', 'C', 'D', 'E'] : undefined, rows: kind === 'grid' ? ['Row a', 'Row b'] : undefined,
      showIf: kind === 'short' ? { match: 'all', conditions: [{ question: `q${i - 1}`, op: 'is', value: 'B' }] } : undefined }
  }) }])
  // Opened where it was pressed, though the one above it closed.
  await edit(page, 'Question 40')
  const card = page.getByRole('button', { name: 'Edit question: Question 42', exact: true })
  await card.scrollIntoViewIfNeeded()
  const y = (await card.boundingBox())!.y
  await card.click()
  await expect(page.getByRole('textbox', { name: 'Question', exact: true })).toBeFocused()
  expect(Math.abs((await page.locator('#q42-card').boundingBox())!.y - y)).toBeLessThan(60)
  // Moved, it stays under the pointer: the cards round it change places.
  const up = page.getByRole('button', { name: 'Move up' })
  await up.scrollIntoViewIfNeeded()
  const top = (await up.boundingBox())!.y
  for (let i = 0; i < 3; i++) await up.press('Enter')
  await expect(up).toBeFocused()
  expect(Math.abs((await up.boundingBox())!.y - top)).toBeLessThanOrEqual(2)
  await saved(page)

  let puts = 0
  page.on('request', (r) => { if (r.method() === 'PUT') puts++ })
  // The time a keystroke keeps the page busy (the draft, its rules and
  // the cards drawn again). Not the wait for the next frame: that is the
  // test machine's load (once 1.2 s in WebKit beside other jobs).
  await page.evaluate(() => {
    const w = window as unknown as { took: number[] }
    w.took = []
    addEventListener('input', () => { const t = performance.now(); setTimeout(() => w.took.push(performance.now() - t)) }, true)
  })
  await page.getByRole('textbox', { name: 'Question', exact: true }).press('End')
  await page.keyboard.type(' and some more words typed at speed', { delay: 60 })
  await saved(page)
  const took = (await page.evaluate(() => (window as unknown as { took: number[] }).took)).sort((a, b) => a - b)
  console.log(`forms-build ${info.project.name}: a keystroke's work, median ${Math.round(took[took.length >> 1])} ms, slowest ${Math.round(took[took.length - 1])} ms, ${puts} saves`)
  expect(took[took.length >> 1]).toBeLessThan(50)
  expect(puts).toBeLessThanOrEqual(3)
})

test('Preview shows what was just typed; a share taken away while editing is said', async ({ page, browser, baseURL }, info) => {
  const { a, made, get } = await open(page, info, baseURL!, three)
  await edit(page, 'Name')
  await page.getByRole('textbox', { name: 'Question', exact: true }).fill('Just typed')
  const [preview] = await Promise.all([page.waitForEvent('popup'), page.getByRole('link', { name: 'Preview' }).click()])
  await expect(preview.getByText('Just typed')).toBeVisible()
  await preview.close()

  const mate = unique(info, 'fmate')
  const m = await makeUser(baseURL!, mate, { displayName: 'Bo Mate' })
  const own = (await a.call('GET', `/tables/${made.tableId}/permissions`)).grants
  await a.call('PUT', `/tables/${made.tableId}/permissions`, { grants: [...own, { kind: 'user', id: m.id, level: 'edit' }] })
  const v = await visitor(browser, info, baseURL!)
  await signIn(v.page, mate, password)
  await signedIn(v.page)
  await v.page.goto(`/forms/${made.id}`)
  const title = v.page.locator('#form-title')
  await title.fill('With Bo')
  await saved(v.page)
  expect((await get()).title).toBe('With Bo')
  await a.call('PUT', `/tables/${made.tableId}/permissions`, { grants: own })
  await title.fill('After the share')
  await expect(status(v.page)).toHaveText('Not saved', { timeout: 10_000 })
  await expect(v.page.getByText('You can no longer edit this form')).toBeInViewport()
  await shot(v.page, info, 'forms-build-07-share-gone')
  // What was typed is still there to copy; nothing of it was saved.
  await expect(title).toHaveValue('After the share')
  expect((await get()).title).toBe('With Bo')
  await v.ctx.close()
})

test('a form past its closing date says Closed, and Take answers opens it', async ({ page, baseURL }, info) => {
  const { get } = await open(page, info, baseURL!, undefined, { state: 'open', audience: 'signed_in', closesAt: '2025-01-01T10:00:00Z' })
  await expect(page.locator('.page-head .badge')).toHaveText('Closed')
  await expect(page.getByRole('link', { name: 'Preview' })).toBeVisible()
  await page.goto('/forms')
  await expect(page.locator('.forms-item .badge')).toHaveText('Closed')
  await page.locator('.forms-item').click()
  await page.getByRole('button', { name: 'Take answers' }).click()
  await expect(page.locator('.page-head .badge')).toHaveText('Open')
  expect((await get()).settings.closesAt).toBeUndefined()
})

test("the form's page: Enter, Back, no connection, a wide grid", async ({ page, browser, baseURL }, info) => {
  const { made, a } = await open(page, info, baseURL!, [
    { id: 's1', questions: [{ id: 'nm', kind: 'short', title: 'Your name' }, { id: 'x', kind: 'single', title: '<script>alert(1)</script>', choices: ['<img src=x onerror=alert(1)>', 'B'] }] },
    { id: 's2', title: 'Days', questions: [
      { id: 'g', kind: 'grid', title: 'When', rows: ['Morning', 'Evening'], choices: ['Monday to Wednesday', 'Thursday and Friday', 'The weekend', 'Never', 'Do not know yet'] },
      { id: 'r', kind: 'short', title: 'Remarks' },
    ] },
  ], { state: 'open', audience: 'anyone' })
  const v = await visitor(browser, info, baseURL!)
  const p = v.page
  const alerts: string[] = []
  p.on('dialog', (d) => { alerts.push(d.message()); void d.dismiss() })
  await p.goto(made.address)
  await expect(p.getByText('<script>alert(1)</script>')).toBeVisible()
  // Enter goes on to the next section; the form is not sent unseen.
  await p.getByLabel('Your name').fill('=1+1')
  await p.keyboard.press('Enter')
  await expect(p.getByRole('heading', { name: 'Days' })).toBeVisible()
  expect((await a.call('GET', `/tables/${made.tableId}/rows`)).rows).toHaveLength(0)
  // The grid scrolls in its own place: the page is as wide as the screen.
  expect(await p.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0)
  await shot(p, info, 'forms-build-05-grid')
  // The browser's Back goes a section back, with everything typed.
  await p.getByLabel('Remarks').fill('Vegetarian')
  await p.goBack()
  await expect(p.getByLabel('Your name')).toHaveValue('=1+1')
  await p.getByRole('button', { name: 'Next' }).click()
  await expect(p.getByLabel('Remarks')).toHaveValue('Vegetarian')
  await p.getByRole('button', { name: 'Back' }).click()
  await expect(p.getByLabel('Your name')).toBeVisible()
  await p.getByRole('button', { name: 'Next' }).click()
  // Without a connection it says so and keeps the page.
  await v.ctx.setOffline(true)
  await p.getByRole('button', { name: 'Send' }).click()
  await expect(p.getByText('There is no connection. Your answers are still here')).toBeVisible()
  await shot(p, info, 'forms-build-06-offline')
  await v.ctx.setOffline(false)
  await p.getByRole('button', { name: 'Send' }).click()
  await expect(p.getByText('Your answer was sent.')).toBeVisible()
  expect(alerts).toEqual([])
  // What looks like a formula is kept as text in the CSV.
  const csv = await page.request.get(`/api/v1/tables/${made.tableId}/export?format=csv`)
  expect(await csv.text()).toContain("'=1+1")
  await v.ctx.close()
})
