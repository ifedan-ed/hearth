// Forms' extras: a quiz with an answer key, the choice Other, a ranking
// and a header picture made in the editor; the QR code of its link; a
// stranger answering on a phone or a computer (Other's words, the
// ranking moved with its buttons, the score after sending); the owner's
// summary of Other's words, the ranking's places and the scores; answers
// imported from a CSV file; and a form inside a space's page, answered
// there. Desktop, phone and the iPhone (WebKit). Screenshots forms-x-*.
import { expect, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { api, makeUser, openApp, password, shot, signedIn, signIn, unique, watchPolicy } from './helpers'

test.setTimeout(180_000)

// A small picture (a PNG of 1 by 1), for the header.
const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==', 'base64')

async function visitor(browser: Browser, info: TestInfo, baseURL: string) {
  const { viewport, userAgent, deviceScaleFactor, isMobile, hasTouch } = info.project.use
  const ctx = await browser.newContext({ viewport, userAgent, deviceScaleFactor, isMobile, hasTouch, baseURL })
  return { ctx, page: await ctx.newPage() }
}

// fits is the fill page's fit on the screen: nothing wider than it,
// every field 16 px or more, every target 44 px or more.
async function fits(p: Page) {
  return p.evaluate(() => ({
    wide: document.documentElement.scrollWidth > window.innerWidth,
    small: [...document.querySelectorAll('input:not([type=radio]):not([type=checkbox]):not([type=hidden]), textarea, select')]
      .filter((e) => (e as HTMLElement).offsetParent && parseFloat(getComputedStyle(e).fontSize) < 16).length,
    low: [...document.querySelectorAll('button, .step span, .choice')]
      .filter((e) => (e as HTMLElement).offsetParent && (e.getBoundingClientRect().height < 44 || (e.tagName === 'BUTTON' && e.getBoundingClientRect().width < 44))).length,
  }))
}

test('a quiz with Other, a ranking and a header picture, answered and summed up', async ({ page, browser, baseURL }, info) => {
  const who = unique(info, 'fx')
  await makeUser(baseURL!, who, { displayName: 'Ada Owner' })
  const a = await api(baseURL!, who, password)
  const policy = watchPolicy(page)
  await signIn(page, who, password)
  await signedIn(page)
  await openApp(page, 'Forms')
  await page.getByRole('button', { name: 'New', exact: true }).click()
  await page.getByRole('dialog', { name: 'New form' }).getByLabel('Name').fill('Club quiz')
  await page.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Club quiz' })).toBeVisible()

  // One choice with Other.
  await page.getByRole('button', { name: /^Edit question/ }).click()
  await page.getByLabel('Question', { exact: true }).fill('Capital of Ghana')
  await page.getByLabel('Choices: 1').fill('Accra')
  await page.getByRole('button', { name: 'Add choice' }).click()
  await page.getByLabel('Choices: 2').fill('Kumasi')
  await page.getByRole('switch', { name: 'Offer Other' }).click()
  // A ranking of three.
  await page.getByRole('button', { name: 'Add question' }).click()
  await page.getByRole('menuitem', { name: 'Ranking' }).click()
  await page.getByLabel('Question', { exact: true }).fill('What matters most')
  await page.getByLabel('Items: 1').fill('Price')
  await page.getByLabel('Items: 2').fill('Place')
  await page.getByRole('button', { name: 'Add item' }).click()
  await page.getByLabel('Items: 3').fill('Food')
  await expect(page.getByRole('status').filter({ hasText: /^Saved$/ })).toBeVisible({ timeout: 10_000 })

  // The header picture, uploaded.
  await page.locator('.forms-header-pic input[type=file]').setInputFiles({ name: 'banner.png', mimeType: 'image/png', buffer: png })
  await expect(page.locator('.forms-header-pic img')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Remove picture' })).toBeVisible()

  // Settings: anyone, a quiz scored at once; the QR code to download.
  await page.getByRole('navigation', { name: 'Form' }).getByRole('link', { name: 'Settings' }).click()
  await page.getByLabel('Anyone with the link').check()
  await page.getByRole('switch', { name: 'This is a quiz' }).click()
  await expect(page.getByLabel('Show each person their score')).toHaveValue('now')
  // Saved by themselves, the status in the form's bar.
  await expect(page.getByRole('status').filter({ hasText: /^Saved$/ })).toBeVisible({ timeout: 10_000 })
  const qr = page.getByRole('img', { name: /^QR code of the link/ })
  await expect(qr).toBeVisible()
  expect(await qr.evaluate((img: HTMLImageElement) => img.complete && img.naturalWidth > 0)).toBe(true)
  await expect(page.getByRole('link', { name: 'Download PNG' })).toHaveAttribute('href', /format=png&download=true/)
  await shot(page, info, 'forms-x-01-settings')
  await page.getByRole('button', { name: 'Take answers', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Stop answers', exact: true })).toBeVisible()

  // The answer key: Accra, worth two points.
  await page.getByRole('navigation', { name: 'Form' }).getByRole('link', { name: 'Questions' }).click()
  await page.getByRole('button', { name: /^Edit question: Capital of Ghana/ }).click()
  await page.getByRole('group', { name: 'Answer key' }).getByLabel('Accra').check()
  await page.getByLabel('Points').fill('2')
  await expect(page.getByRole('status').filter({ hasText: /^Saved$/ })).toBeVisible({ timeout: 10_000 })
  await shot(page, info, 'forms-x-02-editor')
  const form = (await a.call('GET', '/forms')).forms[0]
  const full = await a.call('GET', `/forms/${form.id}`)
  expect(full.body.sections[0].questions[0]).toMatchObject({ other: true, correct: ['Accra'], points: 2 })
  expect(full.body.sections[0].questions[1]).toMatchObject({ kind: 'ranking', choices: ['Price', 'Place', 'Food'] })

  // A stranger answers: Other's words, the ranking moved, the score.
  const v = await visitor(browser, info, baseURL!)
  const vp = watchPolicy(v.page)
  await v.page.goto(full.address)
  await expect(v.page.getByRole('heading', { level: 1, name: 'Club quiz' })).toBeVisible()
  const banner = v.page.locator('img.header-pic')
  await expect(banner).toBeVisible()
  expect((await banner.boundingBox())!.width).toBeLessThanOrEqual(v.page.viewportSize()!.width)
  await v.page.getByLabel('Other answer to Capital of Ghana').fill('Cape Coast')
  await expect(v.page.getByRole('radio', { name: 'Other' })).toBeChecked()
  await v.page.getByRole('button', { name: 'Move Food up' }).click()
  await v.page.getByRole('button', { name: 'Move Food up' }).click()
  await expect(v.page.getByRole('button', { name: 'Move Food up' })).toBeDisabled()
  await expect(v.page.locator('.rank-label')).toHaveText(['Food', 'Price', 'Place'])
  expect(await fits(v.page)).toEqual({ wide: false, small: 0, low: 0 })
  await shot(v.page, info, 'forms-x-03-fill')
  await v.page.getByRole('button', { name: 'Send' }).click()
  await expect(v.page.getByRole('heading', { name: 'Your score' })).toBeVisible()
  await expect(v.page.getByText('0 of 2 points')).toBeVisible()
  await expect(v.page.getByRole('listitem').filter({ hasText: 'Capital of Ghana' })).toContainText('wrong')
  await shot(v.page, info, 'forms-x-04-score')
  expect(vp).toEqual([])
  await v.ctx.close()

  // The owner's summary: Other's words, the ranking's places, the scores.
  await page.getByRole('navigation', { name: 'Form' }).getByRole('link', { name: /^Answers/ }).click()
  await expect(page.getByText('1 answer', { exact: true })).toBeVisible()
  await expect(page.getByRole('list', { name: 'Other answers to Capital of Ghana' })).toContainText('Cape Coast')
  await expect(page.getByRole('list', { name: 'What matters most, by average place' }).getByRole('listitem').first()).toContainText('Food')
  await expect(page.getByRole('region', { name: 'Scores' })).toContainText('Out of 2 points')
  await expect(page.getByText('0 of 1 right')).toBeVisible()
  await shot(page, info, 'forms-x-05-answers')

  // Answers from a file: its column goes into the question's by name.
  await page.getByRole('button', { name: 'Import answers' }).click()
  const dialog = page.getByRole('dialog', { name: 'Import answers' })
  await dialog.getByLabel('File').setInputFiles({ name: 'paper.csv', mimeType: 'text/csv', buffer: Buffer.from('Capital of Ghana\nAccra\nKumasi\n') })
  await expect(dialog.getByLabel('Capital of Ghana: goes into')).not.toHaveValue('')
  await shot(page, info, 'forms-x-06-import')
  await dialog.getByRole('button', { name: 'Import', exact: true }).click()
  await expect(dialog.getByRole('status')).toHaveText('2 rows imported', { timeout: 30_000 })
  await dialog.getByRole('button', { name: 'Done' }).click()
  await expect(page.getByText('3 answers', { exact: true })).toBeVisible()
  await expect(page.getByRole('region', { name: 'Scores' })).toContainText('3 scored')
  expect(policy).toEqual([])
  await a.dispose()
})

test('a form inside a space page, answered there', async ({ page, browser, baseURL }, info) => {
  const owner = unique(info, 'fsp')
  const member = unique(info, 'fsm')
  await makeUser(baseURL!, owner, { displayName: 'Olive Owner' })
  const m = await makeUser(baseURL!, member, { displayName: 'Milo Member' })
  const o = await api(baseURL!, owner, password)
  const team = (await o.call('POST', '/teams', { name: `Crew ${owner}` })).team
  await o.call('PUT', `/teams/${team.id}/members/${m.id}`, { role: 'member' })
  const space = await o.call('GET', `/space-of-team/${team.id}`)
  const made = await o.call('POST', '/forms', { title: 'Boat sign-up' })
  await o.call('PUT', `/forms/${made.id}`, { version: made.version, title: 'Boat sign-up', body: { sections: [{ id: 's1', questions: [
    { id: 'seat', kind: 'single', title: 'Seat', required: true, choices: ['Bow', 'Stern'] },
  ] }] } })
  await o.call('PUT', `/forms/${made.id}/settings`, { state: 'open', audience: 'signed_in' })

  // The owner puts the form on a page.
  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto(`/spaces/${space.slug}/pages`)
  await page.getByRole('button', { name: 'New page' }).click()
  await page.getByRole('dialog', { name: 'New page' }).getByLabel('Title').fill('Sailing day')
  await page.getByRole('dialog', { name: 'New page' }).getByRole('button', { name: 'Create' }).click()
  await page.getByRole('button', { name: 'Add a block' }).click()
  await page.getByRole('dialog', { name: 'Add a block' }).getByRole('button', { name: 'Form' }).click()
  const settings = page.getByRole('complementary', { name: 'Block settings' })
  await settings.getByLabel('Heading').fill('Sign up')
  const picker = settings.getByLabel('Form', { exact: true })
  await expect(picker).toHaveRole('combobox')
  await picker.selectOption({ label: 'Boat sign-up' })
  await settings.getByRole('button', { name: 'Close sidebar' }).click()
  await page.getByRole('button', { name: 'Save as draft' }).click()
  await page.getByRole('button', { name: 'Publish', exact: true }).click()
  await expect(page.locator('.pg-state').getByText('Published')).toBeVisible()
  const url = page.url()

  // A member answers inside the page; the frame grows to the form.
  const v = await visitor(browser, info, baseURL!)
  const p = v.page
  const policy = watchPolicy(p)
  await signIn(p, member, password)
  await signedIn(p)
  await p.goto(url)
  const frame = p.frameLocator('iframe.blk-form')
  await expect(frame.getByRole('heading', { level: 1, name: 'Boat sign-up' })).toBeVisible()
  await expect(frame.getByText('Answering as Milo Member')).toBeVisible()
  await expect.poll(async () => (await p.locator('iframe.blk-form').boundingBox())!.height).toBeGreaterThan(200)
  await frame.getByText('Stern', { exact: true }).click()
  await shot(p, info, 'forms-x-07-space')
  await frame.getByRole('button', { name: 'Send' }).click()
  await expect(frame.getByText('Your answer was sent.')).toBeVisible()
  expect(await p.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)).toBe(false)
  const rows = (await o.call('GET', `/tables/${made.tableId}/rows`)).rows
  expect(rows).toHaveLength(1)
  expect(rows[0].data.seat).toBe('Stern')
  expect(policy).toEqual([])
  await v.ctx.close()
  await o.dispose()
})

// Forms' screens at rest (pictures forms-look-*): the list, the editor
// with a choice question open, the settings, the form's own page and the
// answers. A choice's field is drawn as every other field; Settings'
// headings share one weight and its rows one rhythm; the QR code's two
// downloads are one kind of button; the save status sits in the form's
// bar; and settings save by themselves, a change left at once too.
test("Forms' screens at rest; settings save by themselves", async ({ page, browser, baseURL }, info) => {
  const who = unique(info, 'flook')
  await makeUser(baseURL!, who)
  const a = await api(baseURL!, who, password)
  const made = await a.call('POST', '/forms', { title: 'Team lunch' })
  await a.call('PUT', `/forms/${made.id}`, { version: made.version, title: 'Team lunch', description: 'Friday at one', body: { sections: [{ id: 's1', questions: [
    { id: 'dish', kind: 'single', title: 'Main dish', required: true, choices: ['Jollof', 'Salad'] },
    { id: 'diet', kind: 'long', title: 'Anything we should know?' },
    { id: 'hungry', kind: 'scale', title: 'How hungry', min: 1, max: 5, lowLabel: 'A little', highLabel: 'Very' },
  ] }] } })
  await a.call('PUT', `/forms/${made.id}/settings`, { state: 'open', audience: 'anyone' })
  const policy = watchPolicy(page)
  await signIn(page, who, password)
  await signedIn(page)

  await page.goto('/forms')
  await expect(page.getByRole('list', { name: 'Forms' })).toContainText('Team lunch')
  await shot(page, info, 'forms-look-01-list')

  // The editor: a choice's field as tall as the question's, in the same
  // type; the status in the bar, not a row of its own.
  await page.goto(`/forms/${made.id}`)
  await page.getByRole('button', { name: /^Edit question: Main dish/ }).click()
  const looks = (sel: string) => page.locator(sel).first().evaluate((e) => {
    const s = getComputedStyle(e)
    return { h: Math.round(e.getBoundingClientRect().height), font: s.fontSize, border: s.borderTopWidth, radius: s.borderTopLeftRadius }
  })
  await expect(page.getByLabel('Choices: 1')).toBeVisible()
  await shot(page, info, 'forms-look-02-editor')
  expect.soft(await looks('input[aria-label="Choices: 1"]')).toEqual(await looks('input[id$="-title"]:not(#form-title)'))
  const status = page.locator('.page-head').getByRole('status')
  await expect.soft(status).toHaveText('Saved')

  // Settings.
  await page.getByRole('navigation', { name: 'Form' }).getByRole('link', { name: 'Settings' }).click()
  await expect(page.getByRole('img', { name: /^QR code of the link/ })).toBeVisible()
  await shot(page, info, 'forms-look-03-settings')
  const weights = await page.locator('.forms-settings .section-title').evaluateAll((es) => es.map((e) => getComputedStyle(e).fontWeight))
  expect.soft(new Set(weights).size, `headings' weights ${weights}`).toBe(1)
  // Each heading inside its card, at one place below the card's top edge
  // (a fieldset's legend was drawn on the edge in WebKit).
  const tops = await page.locator('.forms-settings .section-title').evaluateAll((es) =>
    es.map((e) => Math.round(e.getBoundingClientRect().top - e.closest('.card')!.getBoundingClientRect().top)))
  expect.soft(Math.min(...tops), `headings' tops ${tops}`).toBeGreaterThan(8)
  expect.soft(new Set(tops).size, `headings' tops ${tops}`).toBe(1)
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, 'forms-look-03-settings-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  const png = page.getByRole('link', { name: 'Download PNG' })
  const svg = page.getByRole('link', { name: 'Download SVG' })
  expect.soft(await svg.getAttribute('class')).toBe(await png.getAttribute('class'))
  expect.soft((await svg.boundingBox())!.height).toBe((await png.boundingBox())!.height)
  // The rows of Who can answer: one pitch for radios and switches.
  const pitch = await page.getByRole('group', { name: 'Who can answer' }).locator('label.check-row').evaluateAll((es) =>
    es.slice(1).map((e, i) => Math.round(e.getBoundingClientRect().top - es[i].getBoundingClientRect().top)))
  expect.soft(new Set(pitch).size, `pitch ${pitch}`).toBe(1)

  // The form's own page, answered.
  const v = await visitor(browser, info, baseURL!)
  await v.page.goto(made.address)
  await expect(v.page.getByRole('heading', { level: 1, name: 'Team lunch' })).toBeVisible()
  await v.page.getByText('Jollof', { exact: true }).click()
  await v.page.getByLabel('Anything we should know?').fill('No nuts, please')
  expect(await fits(v.page)).toEqual({ wide: false, small: 0, low: 0 })
  await shot(v.page, info, 'forms-look-04-fill')
  await v.page.getByRole('button', { name: 'Send' }).click()
  await expect(v.page.getByText('Your answer was sent.')).toBeVisible()
  await v.ctx.close()
  await page.getByRole('navigation', { name: 'Form' }).getByRole('link', { name: /^Answers/ }).click()
  await expect(page.getByText('1 answer', { exact: true })).toBeVisible()
  await shot(page, info, 'forms-look-05-answers')

  // Settings save by themselves, with no Save button.
  await page.getByRole('navigation', { name: 'Form' }).getByRole('link', { name: 'Settings' }).click()
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toHaveCount(0)
  await page.getByLabel('Thank-you message').fill('See you on Friday')
  await page.getByRole('switch', { name: 'Email me each answer' }).click()
  await expect(status).toHaveText('Saved', { timeout: 10_000 })
  const saved = async () => (await a.call('GET', `/forms/${made.id}`)).settings
  await expect.poll(async () => (await saved()).thanks).toBe('See you on Friday')
  expect(await saved()).toMatchObject({ state: 'open', audience: 'anyone', notifyMail: true })
  // A change left at once, before the pause is over, is saved too.
  await page.getByLabel('Most answers').fill('25')
  await page.getByRole('navigation', { name: 'Form' }).getByRole('link', { name: 'Questions' }).click()
  await expect.poll(async () => (await saved()).maxAnswers).toBe(25)
  // Closing from the bar and a setting changed after it: neither undoes
  // the other.
  await page.getByRole('button', { name: 'Stop answers', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Take answers', exact: true })).toBeVisible()
  await page.getByRole('navigation', { name: 'Form' }).getByRole('link', { name: 'Settings' }).click()
  await page.getByLabel('Thank-you message').fill('Closed now, thanks')
  await expect(status).toHaveText('Saved', { timeout: 10_000 })
  await expect.poll(async () => (await saved()).thanks).toBe('Closed now, thanks')
  expect(await saved()).toMatchObject({ state: 'closed', notifyMail: true, maxAnswers: 25 })
  // A refused change says so and is kept to fix: dates the wrong way round.
  await page.getByLabel('Opens').fill('2031-05-02T10:00')
  await page.getByLabel('Closes').fill('2031-05-01T10:00')
  await expect(status).toHaveText('Not saved', { timeout: 10_000 })
  await expect(page.getByText('The form must close after it opens')).toBeVisible()
  await page.getByLabel('Closes').fill('2031-05-03T10:00')
  await expect(status).toHaveText('Saved', { timeout: 10_000 })
  await expect.poll(async () => (await saved()).closesAt).toMatch(/^2031-05-0[23]/)
  expect(policy).toEqual([])
  await a.dispose()
})
