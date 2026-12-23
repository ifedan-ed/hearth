// The Copilot: a question answered from the person's files with a cited
// source, actions confirmed or declined, the panel beside other apps, the
// history (rename, share by link, delete), and the settings. Runs with the
// stand-in model (E2E_COPILOT_STANDIN=1: fixed answers, a word at a time)
// or, for real timings, the real LiteLLM (E2E_LITELLM_KEY_FILE and
// E2E_COPILOT_MODEL), where only the model-independent checks are made.
// Without either, the server has no Copilot and the tests skip.
//
// The time from Enter to the first word of the answer on the screen is
// printed. Screenshots p0-px.
import { expect, request, test, type Page } from '@playwright/test'
import { adminPassword, allowLarge, api, closeSteps, gotoSettings, isPhone, makeUser, nav, openApp, openCopilot, openSources, openSteps, password, sendChat, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

const standIn = !!process.env.E2E_COPILOT_STANDIN
const real = !!process.env.E2E_COPILOT_MODEL && !standIn

test.skip(!standIn && !real, 'no model for the Copilot (E2E_COPILOT_STANDIN or E2E_COPILOT_MODEL)')

// person makes an account with a few files and signs in.
async function person(page: Page, baseURL: string, name: string) {
  await makeUser(baseURL, name, { displayName: 'Cora Copilot' })
  const a = await api(baseURL, name, password)
  await a.call('POST', '/files/folder', { path: '/Trip' })
  await a.dispose()
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const res = await ctx.post('/api/v1/auth/signin', { data: { login: name, password } })
  const csrf = (await res.json()).csrf as string
  const put = (p: string, body: string) => ctx.put(`/api/v1/files/content?path=${encodeURIComponent(p)}`, { data: body, headers: { 'X-CSRF-Token': csrf } })
  await put('/Quarterly report.txt', 'Revenue rose by 12 percent in the third quarter.')
  await put('/Trip/day1.txt', 'We walked to the lake.')
  await put('/Trip/day2.md', '# Day two\n\nRain all day.')
  await ctx.dispose()
  await signIn(page, name, password)
  await signedIn(page)
}

// ask sends a message and returns how long the first word took to show.
async function ask(page: Page, text: string, scope = page.locator('body')) {
  const box = scope.getByRole('textbox', { name: 'Ask the Copilot' })
  // A question is sent only once the composer is free: while the last
  // turn is still being written (an answer after a confirmed action goes
  // on after its card says Done) Enter sends nothing and the words stay
  // in the box. Pressed then, the next question was never asked (the
  // Move card after the edit's Confirm, on GitHub).
  await expect(scope.locator('.cp-composer').getByRole('button', { name: 'Send', exact: true })).toBeVisible({ timeout: 30_000 })
  await box.fill(text)
  const answers = scope.locator('.cp-answer .cp-md')
  const before = await answers.count()
  const t0 = Date.now()
  await sendChat(page, scope.locator('.cp-composer'))
  return { t0, firstWord: async () => { await expect(answers.nth(before)).toBeVisible({ timeout: 30_000 }); return Date.now() - t0 } }
}

test('copilot: answers from files with a source, then reads the history', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'cp')
  await person(page, baseURL!, name)
  await openCopilot(page)
  await expect(page.getByRole('heading', { name: 'How can I help?' })).toBeVisible()
  await shot(page, info, 'p0-copilot-new')

  const q = real ? 'What does my quarterly report say about revenue?' : "Find my 'report'"
  const turn = await ask(page, q)
  const ms = await turn.firstWord()
  console.log(`[${info.project.name}] first word on screen after ${ms} ms (${real ? process.env.E2E_COPILOT_MODEL : 'stand-in'})`)
  const log = page.getByRole('log')
  // The steps are in the Summary under the answer (the folds' own test is below).
  const sheet = await openSteps(log)
  await expect(sheet.locator('.cp-step-done').first()).toBeVisible()
  await closeSteps(sheet)
  // The answer cites the file: a number in the text, and the numbered
  // list under the answer, opened from its row, its row the source's
  // number, title, kind and place.
  const cite = log.getByRole('link', { name: /^Source \d+: Quarterly report\.txt$/ }).first()
  await expect(cite).toBeVisible({ timeout: 30_000 })
  await openSources(log)
  // The row's own link (Show, the folder icon after it, goes to Files).
  const source = log.getByRole('list', { name: 'Sources' }).locator('.cp-src', { hasText: 'Quarterly report.txt' })
  await expect(source).toBeVisible()
  const n = (await cite.textContent())!
  await expect(source).toHaveText(new RegExp(`^${n}\\s*Quarterly report\\.txt\\s*File`))
  await expect(page).toHaveURL(/\/copilot\/c\/\d+$/)
  // Its thought is not in the chat, only in the Summary under the answer.
  if (!real) await expect(log.locator('.cp-details').first()).toHaveText('Summary')
  await shot(page, info, 'p1-copilot-answer')
  // On a computer the number previews its source and marks its row;
  // on a touch screen nothing is hover-only (the list says the same).
  if (!isPhone(info)) {
    await cite.hover()
    const card = page.getByRole('tooltip')
    await expect(card).toContainText('Quarterly report.txt')
    await expect(card).toContainText('File')
    await expect(source).toHaveClass(/cp-src-hot/)
    await shot(page, info, 'p1b-copilot-citation-preview')
    await page.mouse.move(0, 0)
    await expect(card).toBeHidden()
  }
  // The number opens the source, as its row does.
  await cite.click()
  await expect(page).toHaveURL(/\/files\/all\/Quarterly%20report\.txt$/)

  // Back: the chat is in the history, with its title; rename it. The
  // file opened over its folder can be a history entry of its own (Back
  // closes the viewer first), so back until the chat is there again:
  // one Back failed on the phone in both whole runs, landing on Files.
  for (let i = 0; i < 3 && !/\/copilot\/c\/\d+$/.test(page.url()); i++) await page.goBack()
  await expect(page).toHaveURL(/\/copilot\/c\/\d+$/)
  const chats = await nav(page, 'Chats')
  const row = chats.getByRole('link', { name: q })
  await expect(row).toBeVisible()
  await chats.getByRole('button', { name: `Actions for ${q}` }).click()
  await page.getByRole('menuitem', { name: 'Rename' }).click()
  const dlg = page.getByRole('dialog', { name: 'Rename chat' })
  await dlg.getByLabel('Title').fill('Revenue')
  await dlg.getByRole('button', { name: 'Rename' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Revenue' })).toBeVisible()
  // A second question continues the same chat.
  if (!real) {
    await (await ask(page, 'What is on my calendar?')).firstWord()
    // The step is said in the Summary's title, under the answer.
    await expect(page.getByRole('log').locator('.cp-details').last()).toHaveAttribute('title', /^Looked at the calendar/)
  }
  await shot(page, info, 'p2-copilot-history')
  expect(policy).toEqual([])
})

test('copilot: actions wait for a yes', async ({ page, baseURL }, info) => {
  test.skip(real, 'the stand-in proposes the same action every time')
  const policy = watchPolicy(page)
  const name = unique(info, 'ca')
  await person(page, baseURL!, name)
  await openCopilot(page)
  const log = page.getByRole('log')

  await ask(page, "add a task 'Call Sam'")
  const card = log.getByRole('group', { name: 'Add the task "Call Sam"' })
  await expect(card).toBeVisible()
  await expect(card.getByText('Inbox')).toBeVisible()
  await shot(page, info, 'p3-copilot-action')
  await card.getByRole('button', { name: 'Confirm' }).click()
  await expect(card.getByText('Done', { exact: true })).toBeVisible()
  await expect(log.locator('.cp-md').getByText('Done.')).toBeVisible()
  await card.getByRole('link', { name: 'Open' }).click()
  await expect(page.getByText('Call Sam').first()).toBeVisible()
  // On a touch screen the task's panel holds a history entry: back closes
  // it first (lib/viewport.ts), then leaves Tasks.
  if (isPhone(info)) {
    await page.goBack()
    await expect(page.getByRole('article', { name: 'Task Call Sam' })).toBeHidden()
  }
  await page.goBack()

  // Declined: nothing made.
  await ask(page, "schedule an event 'Planning'")
  const ev = page.getByRole('log').getByRole('group', { name: 'Add "Planning" to your calendar' })
  await expect(ev).toBeVisible()
  await ev.getByRole('button', { name: 'Decline' }).click()
  await expect(ev.getByText('Declined')).toBeVisible()
  await expect(page.getByRole('log').getByText('All right, I left it as it was.')).toBeVisible()

  // A draft of a file, confirmed, appears in Files.
  await ask(page, 'save a file /Trip/Summary.md')
  const f = page.getByRole('log').getByRole('group', { name: 'Create the file Summary.md' })
  await f.getByRole('button', { name: 'Confirm' }).click()
  await expect(f.getByText('Done', { exact: true })).toBeVisible()
  await shot(page, info, 'p4-copilot-actions-done')
  await f.getByRole('link', { name: 'Open' }).click()
  await expect(page.getByText('Summary.md').first()).toBeVisible()
  expect(policy).toEqual([])
})

test('copilot: file actions on demand, the difference before an edit', async ({ page, baseURL }, info) => {
  test.skip(real, 'the stand-in proposes the same action every time')
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'cf')
  await person(page, baseURL!, name)
  await openCopilot(page)
  const log = page.getByRole('log')

  // An edit: the card draws the difference line by line; the file is
  // unchanged until Confirm.
  await ask(page, "edit /Trip/day2.md 'Rain all day.'")
  const ed = log.getByRole('group', { name: 'Edit day2.md' })
  await expect(ed.locator('.cp-diff-del')).toHaveText('-Rain all day.')
  await expect(ed.locator('.cp-diff-add')).toHaveText('+Rain all day., edited by the stand-in')
  await shot(page, info, 'p12-copilot-edit-diff')
  const content = async () => (await page.request.get('/api/v1/files/content?path=' + encodeURIComponent('/Trip/day2.md'))).text()
  expect(await content()).toBe('# Day two\n\nRain all day.')
  await ed.getByRole('button', { name: 'Confirm' }).click()
  await expect(ed.getByText('Done', { exact: true })).toBeVisible()
  expect(await content()).toContain('edited by the stand-in')

  // A move, declined; then a share link, confirmed, opens as a link.
  await ask(page, 'move /Trip/day1.txt /')
  const mv = log.getByRole('group', { name: 'Move 1 item to /' })
  await expect(mv.getByText('/Trip/day1.txt')).toBeVisible()
  await mv.getByRole('button', { name: 'Decline' }).click()
  await expect(mv.getByText('Declined')).toBeVisible()
  // The answer after a decision ends its turn first; the next question is
  // sent once the composer is free again.
  await expect(log.getByText('All right, I left it as it was.')).toBeVisible()
  await expect(page.locator('.cp-composer').getByRole('button', { name: 'Send', exact: true })).toBeVisible()
  await ask(page, 'share /Trip')
  const sh = log.getByRole('group', { name: 'Share Trip' })
  await expect(sh.getByText('anyone with the link')).toBeVisible()
  await shot(page, info, 'p13-copilot-share')
  await sh.getByRole('button', { name: 'Confirm' }).click()
  await expect(sh.getByText('Done', { exact: true })).toBeVisible()
  await expect(sh.getByRole('link', { name: 'Open' })).toHaveAttribute('href', /\/s\//)
  const a = await api(baseURL!, name, password)
  expect(JSON.stringify(await a.call('GET', '/files/list?path=' + encodeURIComponent('/Trip')))).toContain('day1.txt')
  await a.dispose()
  await shot(page, info, 'p14-copilot-file-actions-done')
  expect(policy).toEqual([])
})

test('copilot: a contact saved after a confirm, the card at every size', async ({ page, baseURL }, info) => {
  test.skip(real, 'the stand-in proposes the same action every time')
  const policy = watchPolicy(page)
  const name = unique(info, 'cc')
  await person(page, baseURL!, name)
  await openCopilot(page)
  const log = page.getByRole('log')
  await ask(page, '/tool save_contact {"name":"Zelda Quill","emails":["zelda@example.com"],"phones":["+44 20 7946 0000"],"org":"Garden club"}')
  const card = log.locator('.cp-action[data-tool="save_contact"]')
  await expect(card.getByText('Zelda Quill').first()).toBeVisible({ timeout: 30_000 })
  await shot(page, info, 'p15-copilot-contact')
  await card.getByRole('button', { name: 'Confirm' }).click()
  await expect(card.getByText('Done', { exact: true })).toBeVisible()
  const a = await api(baseURL!, name, password)
  expect(JSON.stringify(await a.call('GET', '/contacts'))).toContain('Zelda Quill')
  await a.dispose()
  await shot(page, info, 'p16-copilot-contact-done')
  expect(policy).toEqual([])
})

test('copilot: a space page edit shows its difference; an answer saved as a file', async ({ page, baseURL }, info) => {
  test.skip(real, 'the stand-in proposes the same action every time')
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'cs')
  await person(page, baseURL!, name)
  const a = await api(baseURL!, name, password)
  const space = (await a.call('POST', '/spaces', { title: 'Garden club', template: 'blank' })) as { id: number }
  const pg = (await a.call('POST', `/spaces/${space.id}/pages`, { kind: 'page', title: 'Watering rota',
    content: { blocks: [{ id: 't1', kind: 'text', span: 3, text: 'Water the tomatoes on Mondays.\nWeed on Fridays.' }] } })) as { id: number }
  await a.call('POST', `/spaces/${space.id}/pages/${pg.id}/publish`, { comment: 'go' })
  await openCopilot(page)
  const log = page.getByRole('log')

  // The edit's card draws the difference; the page is unchanged until Confirm.
  await ask(page, `/tool edit_space_page {"space":${space.id},"page":${pg.id},"edits":[{"find":"Mondays","replace":"Mondays and Thursdays"}],"publish":true}`)
  const ed = log.locator('.cp-action[data-tool="edit_space_page"]')
  await expect(ed.locator('.cp-diff-del')).toHaveText('-Water the tomatoes on Mondays.', { timeout: 30_000 })
  await expect(ed.locator('.cp-diff-add')).toHaveText('+Water the tomatoes on Mondays and Thursdays.')
  await shot(page, info, 'p17-copilot-space-edit')
  const text = async () => JSON.stringify(await a.call('GET', `/spaces/${space.id}/pages/${pg.id}`))
  expect(await text()).not.toContain('Thursdays')
  await ed.getByRole('button', { name: 'Confirm' }).click()
  await expect(ed.getByText('Done', { exact: true })).toBeVisible()
  expect(await text()).toContain('Mondays and Thursdays')
  await expect(page.locator('.cp-composer').getByRole('button', { name: 'Send', exact: true })).toBeVisible()

  // An answer, saved as Markdown after a confirm.
  await ask(page, 'a rich answer please')
  await expect(log.getByRole('heading', { name: 'A rich answer' })).toBeVisible({ timeout: 30_000 })
  await expect(page.locator('.cp-composer').getByRole('button', { name: 'Send', exact: true })).toBeVisible()
  await ask(page, 'save the answer as markdown')
  const sv = log.locator('.cp-action[data-tool="save_answer"]')
  await expect(sv.getByText('A rich answer.md', { exact: true })).toBeVisible({ timeout: 30_000 })
  await shot(page, info, 'p18-copilot-save-answer')
  await sv.getByRole('button', { name: 'Confirm' }).click()
  await expect(sv.getByText('Done', { exact: true })).toBeVisible()
  // No folder was named: the Copilot folder, for the card's save and
  // for Save as below.
  const top = async () => JSON.stringify(await a.call('GET', '/files/list?path=%2FCopilot'))
  expect(await top()).toContain('A rich answer.md')

  // Save as under the rich answer: a menu of formats; a Word document at once.
  await expect(page.locator('.cp-composer').getByRole('button', { name: 'Send', exact: true })).toBeVisible()
  // The answer's own text (.cp-md), not the save card's, which shows the
  // same heading formatted.
  const rich = log.locator('.cp-turn').filter({ has: page.locator('.cp-md').getByRole('heading', { name: 'A rich answer' }) }).last()
  await rich.getByRole('button', { name: 'Save as' }).click()
  const menu = page.getByRole('menu')
  await expect(menu.getByRole('menuitem', { name: 'Word document' })).toBeVisible()
  await shot(page, info, 'p19-copilot-save-as')
  await menu.getByRole('menuitem', { name: 'Word document' }).click()
  await expect(page.getByText('Saved as /Copilot/A rich answer.docx')).toBeVisible()
  expect(await top()).toContain('A rich answer.docx')
  await a.dispose()
  expect(policy).toEqual([])
})

test('copilot: the panel beside other apps', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const name = unique(info, 'cq')
  await person(page, baseURL!, name)
  await openApp(page, 'Files')
  await page.goto('/files/all/Trip')
  await expect(page.getByRole('link', { name: 'day1.txt' }).first()).toBeVisible()
  await page.getByRole('button', { name: 'Copilot', exact: true }).click()
  const panel = page.getByRole('complementary', { name: 'Copilot' })
  await expect(panel.getByRole('heading', { name: 'How can I help?' })).toBeVisible()
  if (!isPhone(info)) {
    // Docked: Files narrows beside it rather than going under it.
    const files = await page.locator('.shell-body').boundingBox()
    const p = await panel.boundingBox()
    expect(files!.x + files!.width).toBeLessThanOrEqual(p!.x + 1)
  }
  // "This folder" is the one open: the Copilot proposes reading /Trip
  // (a real model may list it first, then propose).
  await ask(page, real ? 'Summarise what is in this folder.' : 'summarise the folder /Trip', panel)
  const card = panel.getByRole('group', { name: 'Read the files in /Trip to summarise them' })
  await card.getByRole('button', { name: 'Confirm' }).click({ timeout: 30_000 })
  await expect(panel.getByRole('link', { name: /^Source \d+: day[12]\.(txt|md)$/ }).first()).toBeVisible({ timeout: 30_000 })
  await shot(page, info, 'p5-copilot-panel')
  // The panel stays with its chat in another app...
  // (On a phone it covers the app; it is closed and opened again there.)
  if (isPhone(info)) await panel.getByRole('button', { name: 'Close Copilot' }).click()
  await openApp(page, 'Calendar')
  if (isPhone(info)) await page.getByRole('button', { name: 'Copilot', exact: true }).click()
  await expect(page.getByRole('heading', { level: 1 }).first()).toBeVisible()
  await expect(panel.getByRole('log').locator('.cp-user')).toHaveCount(1)
  // ...and opens full screen, where the header has no panel button.
  await panel.getByRole('button', { name: 'Open full screen' }).click()
  await expect(page).toHaveURL(/\/copilot\/c\/\d+$/)
  await expect(page.getByRole('button', { name: 'Copilot', exact: true })).toHaveCount(0)
  expect(policy).toEqual([])
})

test('copilot: a chat shared by link, and the settings', async ({ page, browser, baseURL }, info) => {
  test.skip(real, 'one model run is enough with the real model')
  const name = unique(info, 'cs')
  await person(page, baseURL!, name)
  await openCopilot(page)
  await (await ask(page, "Find my 'report'")).firstWord()
  // The address moves to the new chat first (on a phone that closes the
  // navigation).
  await expect(page).toHaveURL(/\/copilot\/c\/\d+$/)
  const chats = await nav(page, 'Chats')
  await chats.getByRole('button', { name: /^Actions for / }).first().click()
  await page.getByRole('menuitem', { name: 'Share link' }).click()
  await expect(page.getByText('Link copied')).toBeVisible()
  const me = await api(baseURL!, name, password)
  const list = await me.call('GET', '/copilot/chats') as { chats: { share?: string }[] }
  await me.dispose()
  const token = list.chats[0].share!
  expect(token).toBeTruthy()

  // Someone else opens the link: the chat, read only.
  const other = unique(info, 'co')
  await makeUser(baseURL!, other)
  const ctx = await browser.newContext({ viewport: page.viewportSize()! })
  const p2 = await ctx.newPage()
  await signIn(p2, other, password)
  await signedIn(p2)
  await p2.goto(`/copilot/shared/${token}`)
  await expect(p2.getByText('Cora Copilot')).toBeVisible()
  await expect(p2.getByRole('log').getByText(/Found Quarterly report\.txt/)).toBeVisible()
  await expect(p2.getByRole('textbox', { name: 'Ask the Copilot' })).toHaveCount(0)
  await shot(p2, info, 'p6-copilot-shared')
  await ctx.close()

  // Settings: the person's model (one the admins allow); the admins'
  // switches and model.
  await allowLarge(baseURL!)
  await gotoSettings(page, 'Copilot')
  await page.getByRole('combobox', { name: 'Model', exact: true }).selectOption('standin-large')
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  await shot(page, info, 'p7-copilot-settings')
  // Delete the chat.
  await openCopilot(page)
  const n2 = await nav(page, 'Chats')
  await n2.getByRole('button', { name: /^Actions for / }).first().click()
  await page.getByRole('menuitem', { name: 'Delete' }).click()
  await expect(page.getByText('Chat deleted')).toBeVisible()
  await expect((await nav(page, 'Chats')).getByText('No chats yet')).toBeVisible()
})

// What stands above and under an answer, folded (Maintainer, 2026-11-29: the
// steps filled the screen and the sources list took a lot of room;
// 2026-12-02: no workings in the chat at all): the thoughts and tool
// steps are in a Summary sheet opened from under the answer, a failed
// step not listed; while the answer is written, one live line, never the
// list growing; the
// sources one row ("2 sources") that opens into the numbered list. Each
// answer keeps what the person opened or shut, in this browser. Settings,
// Copilot, Show steps: Summary (the default: the answer alone, the steps
// in a sheet from Summary under it), Listed (the list from the start),
// or hidden (the answer alone; the steps from its ⋯ menu).
test('copilot: steps in a summary and sources folded under one line', async ({ page, baseURL }, info) => {
  test.skip(!standIn, 'the stand-in makes a step fail on request')
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'cf')
  await person(page, baseURL!, name)
  await openCopilot(page)
  const log = page.getByRole('log')
  // Every step line drawn while the answer is written is counted.
  await page.evaluate(() => {
    const w = window as unknown as { stepLines: number }
    w.stepLines = 0
    new MutationObserver(() => { w.stepLines = Math.max(w.stepLines, document.querySelectorAll('.cp-step').length) })
      .observe(document.body, { childList: true, subtree: true })
  })
  await (await ask(page, "Find my 'report' and a missing file")).firstWord()
  await expect(page.locator('.cp-composer').getByRole('button', { name: 'Send', exact: true })).toBeVisible({ timeout: 30_000 })
  expect(await page.evaluate(() => (window as unknown as { stepLines: number }).stepLines), 'step lines while written').toBe(0)
  const turn = log.locator('.cp-turn').last()
  // Summary (the default): no workings in the chat, one quiet Summary
  // under the answer whose title says what was done.
  await expect(turn.locator('.cp-activity')).toHaveCount(0)
  await expect(turn.locator('.cp-step')).toHaveCount(0)
  await expect(turn.locator('.cp-details')).toHaveText('Summary')
  await expect(turn.locator('.cp-details')).toHaveAttribute('title', /^Searched files( · \d+ s)?$/)
  const row = turn.locator('.cp-sources-row')
  await expect(row).toHaveText(/^1 source$/)
  await expect(row).toHaveAttribute('aria-expanded', 'false')
  await expect(turn.getByRole('list', { name: 'Sources' })).toBeHidden()
  // The number in the text opens nothing of the list: it is a link to the source.
  await expect(turn.getByRole('link', { name: /^Source 1: Quarterly report\.txt$/ })).toBeVisible()
  await shot(page, info, 'p40-copilot-folded')
  // The Summary: the step that worked and the thought; the failed one is
  // not listed (the Copilot was told and went on).
  const sheet = await openSteps(turn)
  await expect(sheet.locator('.cp-sum-row[data-tool="search_files"]')).toHaveClass(/cp-step-done/)
  await expect(sheet.locator('.cp-sum-row[data-tool="read_file"]')).toHaveCount(0)
  await expect(sheet.locator('.cp-sum-thought')).not.toHaveCount(0)
  await shot(page, info, 'p41-copilot-summary')
  await closeSteps(sheet)
  await openSources(turn)
  await expect(turn.getByRole('list', { name: 'Sources' }).locator('.cp-src')).toHaveText([/^1\s*Quarterly report\.txt/])
  // The sources' fold is remembered for this answer.
  await page.reload()
  await expect(log.locator('.cp-turn').last().locator('.cp-sources-row')).toHaveAttribute('aria-expanded', 'true')
  await log.locator('.cp-turn').last().locator('.cp-sources-row').click()
  await page.reload()
  await expect(log.locator('.cp-turn').last().locator('.cp-sources-row')).toHaveAttribute('aria-expanded', 'false')
  const chat = page.url()

  // Expanded: a new answer's steps are listed from the start.
  const steps = async (choice: string) => {
    await gotoSettings(page, 'Copilot')
    await page.getByRole('combobox', { name: 'Show steps' }).selectOption(choice)
    await expect(page.getByText('Saved', { exact: true })).toBeVisible()
    await page.goto(chat)
    await expect(log.locator('.cp-turn').first()).toBeVisible()
  }
  await steps('expanded')
  await (await ask(page, "Find my 'report'")).firstWord()
  const second = log.locator('.cp-turn').last()
  await expect(second.locator('.cp-activity-head')).toHaveAttribute('aria-expanded', 'true')
  await expect(second.locator('.cp-step[data-tool="search_files"]')).toHaveClass(/cp-step-done/)
  await shot(page, info, 'p42-copilot-steps-expanded')
  // Opened by hand here, it is still hidden once steps are.
  await log.locator('.cp-turn').first().locator('.cp-activity-head').click()

  // Hidden: the answers alone; the ⋯ menu shows an answer's steps.
  await steps('hidden')
  await expect(log.locator('.cp-turn').last().locator('.cp-md')).toBeVisible()
  await expect(log.locator('.cp-activity')).toHaveCount(0)
  await expect(log.locator('.cp-step')).toHaveCount(0)
  await shot(page, info, 'p43-copilot-steps-hidden')
  const last = log.locator('.cp-turn').last()
  await last.getByRole('button', { name: 'More' }).click()
  await page.getByRole('menuitemcheckbox', { name: 'Show steps' }).click()
  await expect(last.locator('.cp-step[data-tool="search_files"]')).toBeVisible()
  await expect(log.locator('.cp-turn').first().locator('.cp-activity')).toHaveCount(0)
  await last.getByRole('button', { name: 'More' }).click()
  await expect(page.getByRole('menuitemcheckbox', { name: 'Show steps' })).toHaveAttribute('aria-checked', 'true')
  await page.getByRole('menuitemcheckbox', { name: 'Show steps' }).click()
  await expect(last.locator('.cp-activity')).toHaveCount(0)
  const mine = await api(baseURL!, name, password)
  expect(((await mine.call('GET', '/me/copilot')) as { steps: string }).steps).toBe('hidden')
  await mine.dispose()
  expect(policy).toEqual([])
})

// A person's settings within what the admins allow: the image model
// (the default, off, or one listed), web search, the voice answers are
// read aloud in, and what of theirs the Copilot may reach, each saved as
// it changes and applied to the next question; Read aloud under an
// answer plays it in that voice.
test('copilot: a person\'s own settings', async ({ page, baseURL }, info) => {
  test.skip(real, 'stand-in models only')
  test.setTimeout(120_000)
  await allowLarge(baseURL!)
  const admin = await api(baseURL!, 'admin', adminPassword())
  await admin.call('PUT', '/admin/copilot/image-model', { model: 'standin-image' })
  await admin.call('PUT', '/admin/copilot/web-search', { tool: 'standin-search' })
  try {
    const name = unique(info, 'pia')
    await makeUser(baseURL!, name)
    await signIn(page, name, password)
    await signedIn(page)
    await gotoSettings(page, 'Copilot')
    await expect(page.getByRole('combobox', { name: 'Model', exact: true }).locator('option')).toHaveText(['Default (standin)', 'standin-large'])
    // Pictures are off until turned on; then the image model can be chosen.
    const pics = page.getByRole('switch', { name: 'Make pictures' })
    await expect(pics).toHaveAttribute('aria-checked', 'false')
    await expect(page.getByRole('combobox', { name: 'Image model' })).toHaveCount(0)
    await pics.click()
    await expect(page.getByRole('combobox', { name: 'Image model' }).locator('option')).toHaveText(['Default (standin-image)'])
    await pics.click()
    await expect(pics).toHaveAttribute('aria-checked', 'false')
    await page.getByRole('switch', { name: 'Web search' }).click()
    await expect(page.getByRole('switch', { name: 'Web search' })).toHaveAttribute('aria-checked', 'false')
    await page.getByRole('switch', { name: 'Mail', exact: true }).click()
    await expect(page.getByRole('switch', { name: 'Mail', exact: true })).toHaveAttribute('aria-checked', 'false')
    await expect(page.getByRole('combobox', { name: 'Read answers aloud' })).toHaveValue('instance')
    await shot(page, info, 'p9-copilot-personal')
    await page.emulateMedia({ colorScheme: 'dark' })
    await shot(page, info, 'p9-copilot-personal-dark')
    await page.emulateMedia({ colorScheme: 'light' })
    const mine = await api(baseURL!, name, password)
    const got = await mine.call('GET', '/me/copilot') as Record<string, unknown>
    expect([got.makePictures, got.webSearch, got.mail, got.files]).toEqual([false, false, false, true])

    // The composer's menu turns pictures on for this chat only.
    await openCopilot(page)
    await page.getByRole('button', { name: /^Model: / }).click()
    const chatPics = page.getByRole('dialog', { name: 'Choose a model' }).getByRole('switch', { name: 'Make pictures' })
    await expect(chatPics).toHaveAttribute('aria-checked', 'false')
    await chatPics.click()
    await expect(chatPics).toHaveAttribute('aria-checked', 'true')
    await shot(page, info, 'p9-copilot-chat-pictures')
    await page.keyboard.press('Escape')
    const asked = page.waitForRequest((r) => r.url().endsWith('/api/v1/copilot/send'))
    // Read aloud: the answer's words through the person's voice.
    await page.getByRole('textbox', { name: 'Ask the Copilot' }).fill('hello')
    await sendChat(page)
    expect((await asked).postDataJSON().pictures).toBe(true)
    const read = page.getByRole('button', { name: 'Read aloud' }).last()
    await expect(read).toBeVisible()
    const spoken = page.waitForResponse((r) => r.url().endsWith('/api/v1/copilot/speech') && r.status() === 200)
    await read.click()
    await spoken
    await page.getByRole('button', { name: 'Stop reading' }).last().click()
    await expect(page.getByRole('button', { name: 'Read aloud' }).last()).toBeVisible()
    await mine.call('PUT', '/me/copilot', { webSearch: true, mail: true })
    await mine.dispose()
  } finally {
    // The server's settings as the other tests expect them, by a fresh
    // sign-in (an admin change needs a recent one).
    await admin.dispose()
    const again = await api(baseURL!, 'admin', adminPassword())
    await again.call('PUT', '/admin/copilot/image-model', { model: '' })
    await again.call('PUT', '/admin/copilot/web-search', { tool: '' })
    await again.dispose()
  }
})

test('copilot: the admins\' settings', async ({ page }, info) => {
  test.skip(real, 'stand-in models only')
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/copilot')
  await expect(page.getByRole('heading', { name: 'Copilot', level: 1 })).toBeVisible()
  await expect(page.getByLabel('Default model')).toHaveValue('standin')
  // Web search: off until a search tool LiteLLM offers is chosen.
  const search = page.getByLabel('Web search')
  await expect(search).toHaveValue('')
  await expect(search.locator('option')).toHaveText(['Off', 'standin-search'])
  // The image model: the proxy's image_generation models only.
  await expect(page.getByRole('combobox', { name: 'Image model' }).locator('option')).toHaveText(['Off', 'standin-image'])
  // What people may choose besides the default.
  await expect(page.getByRole('heading', { name: 'Models people may choose' })).toBeVisible()
  await expect(page.getByRole('checkbox', { name: 'standin-large' })).toBeVisible()
  await shot(page, info, 'p8-copilot-admin')
  await page.goto('/admin/office')
  await expect(page.getByRole('link', { name: 'Copilot settings' })).toBeVisible()
})

// The tool views (web/src/screens/copilot/views): every tool so far is
// drawn by the generic pieces, the step line and the confirmation card,
// in light and dark; a deployment's limit shows as a failed step with its
// reason; opening the panel fetches no tool view's code.
test('copilot: tool steps and the confirmation card, light and dark', async ({ page, baseURL }, info) => {
  test.skip(real, 'stand-in models only')
  const policy = watchPolicy(page)
  const name = unique(info, 'cv')
  await person(page, baseURL!, name)
  const scripts: string[] = []
  page.on('request', (r) => { if (r.resourceType() === 'script') scripts.push(new URL(r.url()).pathname) })
  await page.getByRole('button', { name: 'Copilot', exact: true }).click()
  const panel = page.getByRole('complementary', { name: 'Copilot' })
  await expect(panel.getByRole('heading', { name: 'How can I help?' })).toBeVisible()
  // The panel's code only: no view (they load when a chat shows their
  // tool) and nothing of the full screen.
  expect(scripts.filter((s) => /\/(Step|Confirm|views?)[-.]/i.test(s))).toEqual([])

  const admin = await api(baseURL!, 'admin', adminPassword())
  try {
    for (const scheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme: scheme })
      await panel.getByRole('button', { name: 'New chat' }).click()
      // A read: the generic step line, done, with its note.
      await (await ask(page, "Find my 'report'", panel)).firstWord()
      // The answer ended (Send is back) before its steps are opened: while
      // it is written the thread follows its end, so the line under the
      // tap can move between Playwright's aim and the tap, which then
      // misses (the steps stayed folded once on GitHub's iPhone).
      await expect(panel.getByRole('button', { name: 'Send' })).toBeVisible()
      const sheet = await openSteps(panel.locator('.cp-turn').last())
      const step = sheet.locator('.cp-sum-row[data-tool="search_files"]')
      await expect(step).toHaveClass(/cp-step-done/)
      await expect(step).toContainText('Searched files')
      await expect(step).toContainText('Searching files for report · 1 found')
      await closeSteps(sheet)
      // An action: the one confirmation card, every field shown (ask
      // waits for the composer to be free).
      await ask(page, "add a task 'Water the plants'", panel)
      const card = panel.getByRole('group', { name: 'Add the task "Water the plants"' })
      await expect(card).toHaveAttribute('data-tool', 'create_task')
      await expect(card.getByText('Water the plants', { exact: true })).toBeVisible()
      await expect(card.getByRole('button', { name: 'Confirm' })).toBeVisible()
      await expect(card.getByRole('button', { name: 'Decline' })).toBeVisible()
      await shot(page, info, `p9-copilot-tools-${scheme}`)
      await card.getByRole('button', { name: 'Decline' }).click()
      await expect(card.getByText('Declined')).toBeVisible()
      // The turn goes on after the decision; the next question waits
      // for it to end.
      await expect(panel.getByText('All right, I left it as it was.')).toBeVisible()
      await expect(panel.getByRole('button', { name: 'Send' })).toBeVisible()
    }
    // A limit set by the admins: the second search of the day is refused
    // to the model, which answers without it; the person sees no error,
    // and the refused step is not in the Summary (Maintainer, 2026-12-02).
    await admin.call('PUT', '/admin/copilot/limits', { limits: { search_files: 1 } })
    await (await ask(page, "Find my 'report'", panel)).firstWord()
    // The Summary is under an answer once it is written.
    await expect(panel.getByRole('button', { name: 'Send' })).toBeVisible()
    let sheet = await openSteps(panel.locator('.cp-turn').last())
    await expect(sheet.locator('.cp-sum-row[data-tool="search_files"]').last()).toHaveClass(/cp-step-done/)
    await closeSteps(sheet)
    await expect(panel.getByRole('button', { name: 'Send' })).toBeVisible()
    await (await ask(page, "Find my 'report'", panel)).firstWord()
    await expect(panel.getByRole('button', { name: 'Send' })).toBeVisible()
    await expect(panel.getByText(/allows 1 of these a day/)).toHaveCount(0)
    if (await panel.locator('.cp-turn').last().locator('.cp-details').count()) {
      sheet = await openSteps(panel.locator('.cp-turn').last())
      await expect(sheet.locator('.cp-step-failed')).toHaveCount(0)
      await closeSteps(sheet)
    }
    await shot(page, info, 'p10-copilot-limit-dark')
  } finally {
    await admin.call('PUT', '/admin/copilot/limits', { limits: {} })
    await admin.dispose()
    await page.emulateMedia({ colorScheme: 'light' })
  }
  expect(policy).toEqual([])
})

test('copilot: the admins\' limits', async ({ page, baseURL }, info) => {
  test.skip(real, 'stand-in models only')
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/copilot')
  await expect(page.getByRole('heading', { name: 'Limits per person per day' })).toBeVisible()
  const field = page.getByLabel('Add a task')
  await expect(field).toHaveValue('')
  await expect(field).toHaveAttribute('placeholder', 'No limit')
  try {
    await field.fill('20')
    await field.press('Enter')
    await expect(page.getByText('Saved', { exact: true })).toBeVisible()
    await page.reload()
    await expect(page.getByLabel('Add a task')).toHaveValue('20')
    await shot(page, info, 'p11-copilot-limits')
    await page.getByLabel('Add a task').fill('')
    await page.getByLabel('Add a task').blur()
    await expect(page.getByText('Saved', { exact: true }).first()).toBeVisible()
  } finally {
    // Whatever happened above, no limit is left for the other tests.
    const admin = await api(baseURL!, 'admin', adminPassword())
    const v = await admin.call('GET', '/admin/copilot') as { limits: Record<string, number> }
    await admin.call('PUT', '/admin/copilot/limits', { limits: {} })
    await admin.dispose()
    expect(v.limits).toEqual({})
  }
})

// Home's Today has "Summarise my day": a link to the Copilot with the
// question in the field, ready to send or change, never sent by itself;
// the address drops it at once.
test("copilot: Home's question waits in the field", async ({ page, baseURL }) => {
  const name = unique(test.info(), 'cq')
  await makeUser(baseURL!, name)
  const a = await api(baseURL!, name, password)
  await a.call('PUT', '/me/theming', { ...(await a.call('GET', '/me/theming')), homeLayout: 'today' })
  await a.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  const chats: string[] = []
  page.on('request', (r) => { if (r.method() === 'POST' && /\/api\/v1\/copilot\/(send|chats)/.test(r.url())) chats.push(r.url()) })
  await page.getByRole('link', { name: 'Summarise my day' }).click()
  const box = page.getByRole('textbox', { name: 'Ask the Copilot' })
  await expect(box).toHaveValue(/^Summarise my day: /)
  await expect(page).toHaveURL(/\/copilot$/)
  await expect(page.locator('.cp-composer').getByRole('button', { name: 'Send', exact: true })).toBeEnabled()
  expect(chats).toEqual([])
})

// Citations are numbered in the order the answer cites them, as
// Perplexity and ChatGPT do, whatever numbers the chat gave its sources:
// the stand-in cites the files it found last one first, then a pair
// mixing a new source with one already cited ("[3]. ... [2][3]. ...
// [1]."), which reads [1], [1][2], [3]. The numbers never change while
// the answer is written, nor when the chat is opened again, and the
// answer saved as a file numbers them the same way.
test('copilot: citations in reading order', async ({ page, baseURL, browserName }, info) => {
  test.skip(!standIn, 'the stand-in cites out of order on request')
  test.setTimeout(90_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'co')
  await person(page, baseURL!, name)
  const a = await api(baseURL!, name, password)
  for (const f of ['Alpha report.txt', 'Beta report.txt']) await a.raw('PUT', `/files/content?path=${encodeURIComponent('/' + f)}`, Buffer.from(`The ${f} says sales grew.`), 'text/plain')
  await openCopilot(page)
  // Every set of chips drawn while the answer is written.
  await page.evaluate(() => {
    const w = window as unknown as { chipSets: string[] }
    w.chipSets = []
    new MutationObserver(() => {
      const now = [...document.querySelectorAll('.cp-answer .cp-cite')].map((c) => c.textContent).join(' ')
      if (now && now !== w.chipSets[w.chipSets.length - 1]) w.chipSets.push(now)
    }).observe(document.body, { childList: true, subtree: true, characterData: true })
  })
  await (await ask(page, "Find my 'report' files, cited out of order")).firstWord()
  const log = page.getByRole('log')
  const answer = log.locator('.cp-answer').last()
  await openSources(answer)
  await expect(answer.getByRole('list', { name: 'Sources' })).toBeVisible({ timeout: 30_000 })
  const chips = answer.locator('.cp-cite')
  await expect(chips).toHaveText(['1', '1', '2', '3'])
  const labels = await chips.evaluateAll((cs) => cs.map((c) => c.getAttribute('aria-label') ?? ''))
  const title = (l: string) => l.replace(/^Source \d+: /, '')
  const [first, second, third] = [title(labels[0]), title(labels[2]), title(labels[3])]
  expect(labels).toEqual([`Source 1: ${first}`, `Source 1: ${first}`, `Source 2: ${second}`, `Source 3: ${third}`])
  expect(new Set([first, second, third]).size).toBe(3)
  // The text reads as numbered: the pair upwards.
  await expect(answer.locator('.cp-md')).toContainText(`Found ${first} 1. Found ${second} and ${first} 12. Found ${third} 3.`)
  // While it was written, each set of chips began the final one.
  const sets = await page.evaluate(() => (window as unknown as { chipSets: string[] }).chipSets)
  for (const s of sets) expect('1 1 2 3'.startsWith(s), `chips "${s}" while writing`).toBe(true)
  // The list follows the same numbers, one row per source.
  const list = answer.getByRole('list', { name: 'Sources' }).locator('.cp-src')
  await expect(list).toHaveText([new RegExp(`^1.*${first}`), new RegExp(`^2.*${second}`), new RegExp(`^3.*${third}`)])
  await shot(page, info, 'p30-copilot-citations-in-order')
  // Opened again, the same.
  await page.reload()
  await expect(log.locator('.cp-answer').last().locator('.cp-cite')).toHaveText(['1', '1', '2', '3'])
  await expect(log.locator('.cp-answer').last().locator('.cp-cite').first()).toHaveAttribute('aria-label', `Source 1: ${first}`)
  // The list, drawn from its own chunk after the chat opens at the
  // bottom, is in view, not below it.
  await expect(log.locator('.cp-answer').last().getByRole('list', { name: 'Sources' })).toBeInViewport()
  await expect(log.locator('.cp-turn').last().getByRole('button', { name: 'Copy answer' })).toBeInViewport()
  // Copied, the same numbers, and the sources under them as a numbered
  // list with whole addresses (Chromium: WebKit's clipboard is not read
  // by a test).
  if (browserName === 'chromium') {
    await page.context().grantPermissions(['clipboard-read', 'clipboard-write'])
    await log.locator('.cp-turn').last().getByRole('button', { name: 'Copy answer' }).click()
    const copied = await page.evaluate(() => navigator.clipboard.readText())
    expect(copied).toContain(`Found ${first} [1]. Found ${second} and ${first} [1][2]. Found ${third} [3].`)
    const esc = (t: string) => t.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
    const row = (n: number, t: string) => `\\[${n}\\] ${esc(t)}(, [^\n]*)? <${esc(baseURL!)}/files/all/[^>]*>`
    expect(copied).toMatch(new RegExp(`\n\nSources\n${row(1, first)}\n${row(2, second)}\n${row(3, third)}$`))
  }
  // Saved as Markdown, the same numbers and list.
  await log.locator('.cp-turn').last().getByRole('button', { name: 'Save as' }).click()
  await page.getByRole('menu').getByRole('menuitem', { name: 'Markdown' }).click()
  const saved = page.getByText(/Saved .+\.md/)
  await expect(saved).toBeVisible()
  const file = /Saved as (\/.+\.md)/.exec((await saved.textContent())!)![1]
  const md = await (await page.request.get(`/api/v1/files/content?path=${encodeURIComponent(file)}`)).text()
  expect(md).toContain(`Found ${first} [1]. Found ${second} and ${first} [1][2]. Found ${third} [3].`)
  expect(md).toMatch(new RegExp(`## Sources\\n\\n- \\[1\\] \\[${first.replace(/\./g, '\\.')}\\]`))
  await a.dispose()
  expect(policy).toEqual([])
})
