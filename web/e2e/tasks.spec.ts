// Tasks: quick add, subtasks, completing a parent with its subtasks, a
// repeating task moving on, details, views, lists. Screenshots c0-cx.
import { expect, test } from '@playwright/test'
import { api, isPhone, makeUser, nav, openApp, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

test('tasks: add, nest, complete, repeat, lists', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const name = unique(info, 'tk')
  await makeUser(baseURL!, name, { displayName: 'Tia Tasks' })
  await signIn(page, name, password)
  await signedIn(page)
  await page.evaluate(() => localStorage.clear())
  await openApp(page, 'Tasks')
  await expect(page.getByText('No tasks here')).toBeVisible()
  await shot(page, info, 'c0-tasks-empty')

  // Quick add, three tasks.
  const add = page.getByRole('textbox', { name: 'Add a task' })
  for (const t of ['Plan the trip', 'Book flights', 'Water the plants']) {
    await add.fill(t)
    await add.press('Enter')
  }
  const list = page.getByRole('list', { name: 'Tasks', exact: true })
  await expect(list.getByRole('listitem')).toHaveCount(3)
  await expect(list.locator('.trow.pending')).toHaveCount(0)

  // "Book flights" becomes a subtask of the trip (the row above).
  const row = (t: string) => list.getByRole('listitem').filter({ hasText: t })
  await row('Book flights').getByRole('button', { name: /Actions for/ }).click()
  await page.getByRole('menuitem', { name: 'Make a subtask' }).click()
  await expect(row('Plan the trip').getByText('0 of 1')).toBeVisible()
  await expect(row('Book flights')).toHaveCSS('padding-left', '36px')

  // Details: due tomorrow, high importance, repeat weekly, a note.
  await row('Water the plants').click()
  const panel = page.getByRole('article', { name: 'Task Water the plants' })
  const d = new Date()
  d.setDate(d.getDate() + 1)
  const tomorrow = d.toLocaleDateString('sv')
  await panel.getByLabel('Due date', { exact: true }).fill(tomorrow)
  await expect(panel.getByText('Due Tomorrow')).toBeVisible()
  await panel.getByLabel('Priority').selectOption({ label: 'Priority 1 (high)' })
  await panel.getByLabel('Repeat').selectOption({ label: 'Every week' })
  await panel.getByLabel('Notes').fill('The ferns on the balcony too')
  await panel.getByLabel('Add a subtask').click() // the note saves when it loses focus
  await expect(panel.getByLabel('Repeat')).toHaveValue('FREQ=WEEKLY')
  await shot(page, info, 'c1-task-details')

  // A note typed and the panel left at once (the back gesture on a phone,
  // with no blur before it) is kept.
  if (isPhone(info)) {
    await panel.getByLabel('Notes').fill('The ferns and the herbs')
    await page.goBack()
    await expect(panel).toBeHidden()
    await row('Water the plants').click()
    await expect(panel.getByLabel('Notes')).toHaveValue('The ferns and the herbs')
  }

  // Completing a repeating task moves it a week on.
  await panel.getByRole('checkbox', { name: 'Complete' }).click()
  await expect(page.getByText(/Done\. Next:/)).toBeVisible()
  const next = new Date(d)
  next.setDate(next.getDate() + 7)
  await expect(panel.getByLabel('Due date', { exact: true })).toHaveValue(next.toLocaleDateString('sv'))
  await panel.getByRole('button', { name: 'Close' }).click()
  await expect(row('Water the plants').locator('.tprio.high')).toBeVisible()

  // Completing the trip asks about its open subtask; complete both.
  await row('Plan the trip').getByRole('checkbox').click()
  const ask = page.getByRole('dialog', { name: 'Complete subtasks too?' })
  await shot(page, info, 'c2-complete-subtasks')
  await ask.getByRole('button', { name: 'Complete all' }).click()
  await expect(row('Plan the trip')).toHaveCount(0)
  await expect(row('Book flights')).toHaveCount(0)
  await page.getByRole('button', { name: /Show completed \(2\)/ }).click()
  await expect(row('Plan the trip')).toHaveClass(/done/)
  await shot(page, info, 'c3-tasks-completed')

  // Smart views: Important has the plants.
  await (await nav(page, 'Task lists')).getByRole('button', { name: /Important/ }).click()
  await expect(list.getByRole('listitem')).toHaveCount(1)
  await shot(page, info, 'c4-important')

  // A new list, and a task in it.
  await (await nav(page, 'Task lists')).getByRole('button', { name: 'New list' }).click()
  const dlg = page.getByRole('dialog', { name: 'New list' })
  await dlg.getByLabel('Name').fill('Groceries')
  await dlg.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByText('No tasks here')).toBeVisible()
  await add.fill('Oat milk')
  await add.press('Enter')
  await expect(list.getByRole('listitem')).toHaveCount(1)
  await shot(page, info, 'c5-list')
  expect(policy).toEqual([])
})

// Todoist's way: quick add reads dates, repeats, /section, @labels and
// p1-p4 as typed (highlighted, with chips), a list's sections, a subtask,
// a reminder, Today with what is overdue, Upcoming by day, a repeating
// task completed. Screenshots t0-t6.
test('tasks: quick add, sections, reminders, Today and Upcoming', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const name = unique(info, 'tq')
  await makeUser(baseURL!, name, { displayName: 'Quinn Quick' })
  await signIn(page, name, password)
  await signedIn(page)
  await page.evaluate(() => localStorage.clear())
  await openApp(page, 'Tasks')
  // The default list, Personal.
  await (await nav(page, 'Task lists')).getByRole('button', { name: /^Personal/ }).click()
  await expect(page.getByText('No tasks here')).toBeVisible()

  // A section.
  await page.getByRole('button', { name: 'Add section' }).click()
  const sd = page.getByRole('dialog', { name: 'New section' })
  await sd.getByLabel('Name').fill('Phone')
  await sd.getByRole('button', { name: 'Add' }).click()
  await expect(page.getByRole('heading', { name: 'Phone', level: 2 })).toBeVisible()

  // Quick add: the parts are marked as typed and read back as chips.
  const add = page.getByRole('textbox', { name: 'Add a task' }).first()
  await add.fill('Call the bank tomorrow 9am /phone p1 @money')
  const chips = page.getByLabel('Read as')
  await expect(chips.getByText('Priority 1')).toBeVisible()
  await expect(chips.getByText(/^Tomorrow/)).toBeVisible()
  await expect(chips.getByText('Phone')).toBeVisible()
  await expect(chips.getByText('money')).toBeVisible()
  await expect(page.locator('.qa-mark.qa-date')).toHaveCount(2)
  await expect(page.locator('.qa-mark.qa-priority')).toHaveText('p1')
  await shot(page, info, 't0-quick-add')
  await add.press('Enter')
  const phone = page.getByRole('list', { name: 'Tasks: Phone' })
  const bank = phone.getByRole('listitem').filter({ hasText: 'Call the bank' })
  await expect(bank).toBeVisible()
  await expect(bank.locator('.trow.pending, .pending')).toHaveCount(0)
  await expect(bank.locator('.tcheck.p-high')).toBeVisible()
  await expect(bank.getByText(/Tomorrow/)).toBeVisible()
  await expect(bank.getByText('money')).toBeVisible()

  for (const t of ['Water the plants every day', 'Buy milk today', 'File the old receipts 2020-01-05', 'Pay the rent in 3 days']) {
    await add.fill(t)
    await expect(page.getByLabel('Read as')).toBeVisible()
    await add.press('Enter')
  }
  const all = page.getByRole('list', { name: 'Tasks', exact: true })
  await expect(all.getByRole('listitem')).toHaveCount(4)
  await expect(all.locator('.pending')).toHaveCount(0)
  await shot(page, info, 't1-list-sections')

  // Details: a subtask and a reminder.
  await bank.click()
  const panel = page.getByRole('article', { name: 'Task Call the bank' })
  await expect(panel.getByLabel('Section')).toHaveValue('Phone')
  await panel.getByLabel('Add a subtask').fill('Find the account number')
  await panel.getByLabel('Add a subtask').press('Enter')
  await expect(panel.getByRole('button', { name: 'Find the account number' })).toBeVisible()
  await panel.getByLabel('Add a reminder').selectOption({ label: '15 minutes before' })
  await expect(panel.locator('.chip', { hasText: '15 minutes before' })).toBeVisible()
  await shot(page, info, 't2-task-reminder')
  await panel.getByRole('button', { name: 'Close' }).click()
  await expect(bank.getByText('0 of 1')).toBeVisible()

  // Today: Overdue first, then today's.
  await (await nav(page, 'Task lists')).getByRole('button', { name: /^Today/ }).click()
  await expect(page.getByRole('heading', { name: 'Overdue', level: 2 })).toBeVisible()
  await expect(page.getByRole('list', { name: 'Tasks: Overdue' }).getByText('File the old receipts')).toBeVisible()
  const todayList = page.getByRole('list', { name: /^Tasks: Today/ })
  await expect(todayList.getByText('Buy milk')).toBeVisible()
  await expect(todayList.getByText('Water the plants')).toBeVisible()
  await shot(page, info, 't3-today')

  // Completing the repeating task moves it to tomorrow.
  await todayList.getByRole('listitem').filter({ hasText: 'Water the plants' }).getByRole('checkbox').click()
  await expect(page.getByText(/Done\. Next: Tomorrow/)).toBeVisible()
  await expect(todayList.getByText('Water the plants')).toHaveCount(0)

  // Upcoming: a heading a day.
  await (await nav(page, 'Task lists')).getByRole('button', { name: /^Upcoming/ }).click()
  const tomorrow = page.getByRole('list', { name: /^Tasks: Tomorrow/ })
  await expect(tomorrow.getByText('Call the bank')).toBeVisible()
  await expect(tomorrow.getByText('Water the plants')).toBeVisible()
  const in3 = new Date()
  in3.setDate(in3.getDate() + 3)
  const in3Title = in3.toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short', year: in3.getFullYear() === new Date().getFullYear() ? undefined : 'numeric' })
  await expect(page.getByRole('list', { name: `Tasks: ${in3Title}` }).getByText('Pay the rent')).toBeVisible()
  await shot(page, info, 't4-upcoming')

  // A #list moves a quick-added task there.
  await (await nav(page, 'Task lists')).getByRole('button', { name: 'New list' }).click()
  const dlg = page.getByRole('dialog', { name: 'New list' })
  await dlg.getByLabel('Name').fill('Errands')
  await dlg.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByText('No tasks here')).toBeVisible()
  await (await nav(page, 'Task lists')).getByRole('button', { name: /^Personal/ }).click()
  await add.fill('Post the parcel #errands every mon')
  await expect(page.getByLabel('Read as').getByText('Errands')).toBeVisible()
  await expect(page.getByLabel('Read as').getByText('Every week on Mon')).toBeVisible()
  await shot(page, info, 't5-quick-list')
  await add.press('Enter')
  await expect(page.getByText('Added to Errands')).toBeVisible()
  await (await nav(page, 'Task lists')).getByRole('button', { name: /^Errands/ }).click()
  await expect(page.getByRole('list', { name: 'Tasks', exact: true }).getByText('Post the parcel')).toBeVisible()
  await shot(page, info, 't6-errands')
  expect(policy).toEqual([])
})

// The Inbox: every account has one, above the views; quick add from a
// view goes there until another default list is chosen in Settings,
// Tasks. A long quick-add line wraps and grows instead of scrolling
// sideways (phones too), its marks over their words. Screenshots i0-i4.
test('tasks: the Inbox, the default list, a long quick-add line', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const name = unique(info, 'ti')
  await makeUser(baseURL!, name, { displayName: 'Ines Inbox' })
  await signIn(page, name, password)
  await signedIn(page)
  await page.evaluate(() => localStorage.clear())
  await openApp(page, 'Tasks')
  const navInbox = async () => (await nav(page, 'Task lists')).getByRole('button', { name: /^Inbox/ })
  await expect(await navInbox()).toBeVisible()
  if (isPhone(info)) await page.keyboard.press('Escape')

  // From Today, a task goes to the Inbox.
  await (await nav(page, 'Task lists')).getByRole('button', { name: /^Today/ }).click()
  const add = page.getByRole('textbox', { name: 'Add a task' }).first()
  await expect(add).toHaveAttribute('placeholder', 'Add a task to Inbox')
  await add.fill('Buy stamps')
  await add.press('Enter')
  await expect(page.getByRole('listitem').filter({ hasText: 'Buy stamps' }).getByText('Inbox')).toBeVisible()
  await (await navInbox()).click()
  await expect(page.getByRole('list', { name: 'Tasks', exact: true }).getByText('Buy stamps')).toBeVisible()
  await shot(page, info, 'i0-inbox')

  // A long line: wrapped from its first word to its last, no sideways
  // scroll, the marks over their words; Enter adds it, no newline in it.
  const long = 'Phone the insurance company about the claim for the broken kitchen window tomorrow 9am p1 @house'
  await add.fill(long)
  await expect(page.getByLabel('Read as').getByText('Priority 1')).toBeVisible()
  const geo = await add.evaluate((ta: HTMLTextAreaElement) => {
    const field = ta.parentElement!.getBoundingClientRect()
    const mirror = ta.parentElement!.querySelector('.qa-mirror') as HTMLElement
    const cs = (el: Element) => getComputedStyle(el)
    const same = ['fontSize', 'fontFamily', 'lineHeight', 'paddingTop', 'paddingLeft', 'paddingRight', 'width', 'letterSpacing', 'whiteSpace']
      .filter((k) => cs(ta)[k as never] !== cs(mirror)[k as never])
    const marks = [...mirror.querySelectorAll('.qa-mark')].map((m) => m.getBoundingClientRect())
    return {
      sideways: ta.scrollWidth - ta.clientWidth, heightGap: Math.abs(ta.scrollHeight - mirror.offsetHeight), differ: same,
      lines: Math.round((mirror.offsetHeight - parseFloat(cs(mirror).paddingTop) * 2) / parseFloat(cs(mirror).lineHeight)),
      outside: marks.filter((r) => r.left < field.left - 1 || r.right > field.right + 1 || r.top < field.top - 1 || r.bottom > field.bottom + 1).length,
      fontSize: parseFloat(cs(ta).fontSize), marks: marks.length,
    }
  })
  expect(geo.sideways).toBeLessThanOrEqual(0)
  expect(geo.heightGap).toBeLessThanOrEqual(1)
  expect(geo.differ).toEqual([])
  expect(geo.outside).toBe(0)
  expect(geo.marks).toBe(4) // tomorrow, 9am, p1, @house
  if (isPhone(info)) {
    expect(geo.lines).toBeGreaterThan(1)
    expect(geo.fontSize).toBeGreaterThanOrEqual(16)
  }
  await shot(page, info, 'i1-long-line')
  await add.press('Enter')
  await expect(add).toHaveValue('')
  await expect(page.getByRole('listitem').filter({ hasText: 'Phone the insurance company about the claim' })).toBeVisible()
  await add.fill('one\ntwo')
  await expect(add).toHaveValue('one two')
  await add.fill('')

  // Settings, Tasks: Personal as the default; Today's quick add goes there.
  await page.goto('/settings/tasks')
  const def = page.getByLabel('Default list')
  await expect(def).toHaveValue('0')
  await def.selectOption({ label: 'Personal' })
  await shot(page, info, 'i2-settings')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  await page.goto('/tasks')
  await (await nav(page, 'Task lists')).getByRole('button', { name: /^Today/ }).click()
  await expect(add).toHaveAttribute('placeholder', 'Add a task to Personal')
  await add.fill('Call the plumber today')
  await add.press('Enter')
  await expect(page.getByRole('listitem').filter({ hasText: 'Call the plumber' }).getByText('Personal')).toBeVisible()
  await shot(page, info, 'i3-default-personal')
  expect(policy).toEqual([])
})

test('tasks: a read-only share opens from the keyboard and returns to the same task', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const owner = unique(info, 'to')
  const reader = await makeUser(baseURL!, unique(info, 'tr'))
  await makeUser(baseURL!, owner, { displayName: 'Alex' })
  const a = await api(baseURL!, owner, password)
  const list = (await a.call('POST', '/pim/collections', { kind: 'calendar', name: 'Publication', components: ['VTODO'] })).id
  await a.call('POST', '/tasks', { list, task: { summary: 'Check the proof' } })
  await a.call('POST', `/pim/collections/${list}/shares`, { type: 'user', withId: reader.id, writable: false })
  await a.dispose()
  await signIn(page, reader.username, password)
  await signedIn(page)
  await openApp(page, 'Tasks')
  await (await nav(page, 'Task lists')).getByRole('button', { name: /^Publication/ }).click()
  const row = page.getByRole('listitem').filter({ hasText: 'Check the proof' })
  await expect(row.getByRole('checkbox')).toBeDisabled()
  await expect(row.getByRole('button', { name: /Actions for/ })).toHaveCount(0)
  await row.dispatchEvent('contextmenu')
  await expect(page.getByRole('menu')).toHaveCount(0)
  const open = row.getByRole('button', { name: 'Open “Check the proof”' })
  await open.focus()
  await page.keyboard.press('Enter')
  const panel = page.getByRole('article', { name: 'Task Check the proof' })
  await expect(panel.getByRole('button', { name: 'Close' })).toBeFocused()
  await expect(panel.getByText('Read only')).toBeVisible()
  await expect(panel.getByRole('checkbox')).toBeDisabled()
  await expect(panel.getByLabel('Title')).not.toBeEditable()
  await expect(panel.getByRole('button', { name: 'Delete' })).toHaveCount(0)
  await shot(page, info, 'task-read-only')
  await page.keyboard.press('Escape')
  await expect(panel).toBeHidden()
  await expect(open).toBeFocused()
  expect(policy).toEqual([])
})

// A synced list can have long unbroken labels and arbitrarily deep tasks.
// Check the clipped row itself, as it cannot cause a page-wide scrollbar.
test('tasks: deep rows, long labels and a subtask retry fit the list and details', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const name = unique(info, 'tl')
  await makeUser(baseURL!, name)
  const a = await api(baseURL!, name, password)
  const listName = 'VeranstaltungsplanungInternationalerFachkongress'
  const section = 'VeranstaltungsstättenverwaltungUndBesucherkoordination'
  const tag = 'AusstellungsunterlagenUndBestellbestätigungen'
  const newList = async (label: string) => (await a.call('POST', '/pim/collections', {
    kind: 'calendar', name: label, components: ['VTODO'],
  })).id as number
  const list = await newList(listName)
  await newList('OrganisationskomiteeUndVeranstaltungsmanagement')
  const create = (task: Record<string, unknown>) => a.call('POST', '/tasks', { list, task })
  let parent = ''
  for (const summary of ['Plan the conference', 'Book a venue', 'Reserve rooms', 'Main hall', 'Stage', 'Lighting', 'Equipment']) {
    parent = (await create({ summary, parent, section })).uid
  }
  const task = await create({ summary: 'Confirm delivery', parent, section, categories: [tag], due: '2032-03-04T15:15:00Z',
    priority: 1, status: 'IN-PROCESS', percent: 50, alarms: [{ action: 'DISPLAY', trigger: '-PT15M', relatedEnd: true }] })
  await create({ summary: 'VeranstaltungstechnikUndBühnenbeleuchtung', parent: task.uid, section })
  await a.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  await openApp(page, 'Tasks')
  if (isPhone(info)) await page.setViewportSize({ width: 320, height: 720 })
  await (await nav(page, 'Task lists')).getByRole('button', { name: /^Veranstaltungsplanung/ }).click()
  await expect(page.getByRole('heading', { name: section })).toBeVisible()
  const row = page.getByRole('listitem').filter({ hasText: 'Confirm delivery' })
  await expect(row).toHaveAttribute('aria-level', '8')
  const open = row.getByRole('button', { name: 'Open “Confirm delivery”' })
  await open.scrollIntoViewIfNeeded()
  const overflow = await page.locator('.tmain').evaluate((main) =>
    [...main.querySelectorAll('.tgroup-head, .tlist, .trow, .ttext, .tmeta, .ttag')]
      .filter((el) => el.scrollWidth > el.clientWidth + 1).map((el) => el.className))
  expect(overflow).toEqual([])
  await shot(page, info, 'task-deep-list')
  await open.click()
  const panel = page.getByRole('article', { name: 'Task Confirm delivery' })
  await expect(panel.getByLabel('Section', { exact: true })).toHaveValue(section)
  await expect(panel.getByLabel('Due time')).not.toHaveValue('')
  await expect(panel.getByRole('button', { name: 'No due date' })).toBeVisible()
  await expect(panel.getByRole('button', { name: `Remove tag ${tag}` })).toBeVisible()
  await expect(panel.getByRole('button', { name: /^Remove reminder/ })).toBeVisible()
  await expect(panel.getByRole('slider', { name: 'Progress' })).toHaveValue('50')
  const input = panel.getByLabel('Add a subtask')
  await input.fill('Check dispatch time')
  const submit = panel.getByRole('button', { name: 'Add', exact: true })
  await expect(submit).toBeVisible()
  const geometry = await panel.evaluate((root) => {
    const box = root.getBoundingClientRect()
    const controls = [...root.querySelectorAll('button, input, select, textarea')]
    const small = root.querySelectorAll('.tcheck, .tsubadd button, .chip button, .tdate button, .tprogress input')
    return {
      sideways: root.scrollWidth - root.clientWidth,
      outside: controls.filter((e) => {
        const r = e.getBoundingClientRect()
        return r.left < box.left + 15 || r.right > box.right - 15
      }).map((e) => e.getAttribute('aria-label') || e.className),
      small: [...small].filter((e) => {
        const r = e.getBoundingClientRect()
        return r.width < 44 || r.height < 44
      }).map((e) => e.getAttribute('aria-label') || e.className),
    }
  })
  expect(geometry.sideways).toBeLessThanOrEqual(1)
  expect(geometry.outside).toEqual([])
  if (isPhone(info)) expect(geometry.small).toEqual([])
  await shot(page, info, 'task-details-long')

  // Fail just the first write. The retry reaches the real server.
  await page.route('**/api/v1/tasks', (route) =>
    route.fulfill({ status: 503, json: { message: 'Task list temporarily unavailable' } }), { times: 1 })
  await submit.click()
  await expect(panel.getByRole('alert')).toHaveText('Task list temporarily unavailable')
  await expect(input).toHaveValue('Check dispatch time')
  await shot(page, info, 'task-subtask-retry')
  await submit.click()
  await expect(panel.getByRole('button', { name: 'Check dispatch time', exact: true })).toBeVisible()
  await expect(input).toHaveValue('')
  await expect(panel.getByRole('alert')).toHaveCount(0)
  expect(policy).toEqual([])
})

test('tasks: a late refresh keeps the new list selected for quick add', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const name = unique(info, 'tnl')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)

  // The screen reads lists, tasks and settings together. Let the first
  // read see the old lists, but finish it only after the new list opens.
  let release!: () => void
  const held = new Promise<void>((ready) => { release = ready })
  await page.route('**/api/v1/tasks/settings', async (route) => {
    await held
    await route.continue()
  }, { times: 1 })
  const lists = page.waitForResponse('**/api/v1/tasks/lists')
  const settings = page.waitForRequest('**/api/v1/tasks/settings')
  const heading = page.getByRole('heading', { name: 'Groceries', level: 1 })
  try {
    await openApp(page, 'Tasks')
    expect((await lists).ok()).toBe(true)
    await (await nav(page, 'Task lists')).getByRole('button', { name: 'New list' }).click()
    const dialog = page.getByRole('dialog', { name: 'New list' })
    await dialog.getByLabel('Name').fill('Groceries')
    await dialog.getByRole('button', { name: 'Create' }).click()
    await expect(heading).toBeVisible()
    await expect(page.getByText('No tasks here')).toBeVisible()
  } finally {
    release()
  }
  const late = await (await settings).response()
  expect(late?.ok()).toBe(true)
  await late!.finished()
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))))
  await expect(heading).toBeVisible()

  // Falling back to All tasks would put the next task in the Inbox.
  const add = page.getByRole('textbox', { name: 'Add a task' })
  const milk = page.getByRole('button', { name: 'Open “Oat milk”' })
  await add.fill('Oat milk')
  await add.press('Enter')
  await expect(milk).toBeEnabled()
  await page.reload()
  await expect(heading).toBeVisible()
  await expect(milk).toBeEnabled()
  expect(policy).toEqual([])
})

test('tasks: a quick tap on a saving row opens the real task, unless another was chosen', async ({ page, baseURL }, info) => {
  const who = unique(info, 'tqt')
  await makeUser(baseURL!, who)
  await signIn(page, who, password)
  await signedIn(page)
  await openApp(page, 'Tasks')
  const add = page.getByRole('textbox', { name: 'Add a task' })
  const pending = page.locator('.trow.pending')
  const details = (title: string) => page.getByRole('article', { name: 'Task ' + title })
  const title = (text: string) => page.getByRole('button', { name: `Open “${text}”`, exact: true })
  const tapWhileSaving = async (text: string, chooseOther: boolean) => {
    let release!: () => void
    const held = new Promise<void>(r => { release = r })
    await page.route('**/api/v1/tasks/quick', async r => { await held; await r.continue() }, { times: 1 })
    try {
      const first = page.waitForRequest('**/api/v1/tasks/quick')
      await add.fill(text)
      await add.press('Enter')
      await first
      await expect(pending).toContainText(text)
      await expect(title(text)).toBeEnabled()
      if (chooseOther) await title(text).press('Enter')
      else await title(text).click()
      await expect(pending.getByRole('status')).toHaveText('Opening…')
      await expect(details(text)).toHaveCount(0)
      await expect(page).not.toHaveURL(/\/tasks\/t\//)
      if (chooseOther) {
        await title('First task').click()
        await expect(details('First task')).toBeVisible()
      }
    } finally { release() }
    await expect(pending).toHaveCount(0)
    await expect(title(text)).toHaveCount(1)
  }

  await tapWhileSaving('First task', false)
  const first = details('First task')
  await expect(first).toBeVisible()
  expect(new URL(page.url()).pathname).toMatch(/^\/tasks\/t\/\d+\/(?!new-)/)
  await first.getByRole('button', { name: 'Close', exact: true }).click()
  await expect(first).toHaveCount(0)
  await tapWhileSaving('Second task', true)
  await expect(first).toBeVisible()
  await expect(details('Second task')).toHaveCount(0)
})

test('tasks: a live refresh keeps a pending add and merges its saved row once', async ({ page, baseURL }, info) => {
  const who = unique(info, 'tlq')
  await makeUser(baseURL!, who)
  const other = await api(baseURL!, who, password)
  const list = (await other.call('GET', '/tasks/settings')).defaultList
  await signIn(page, who, password)
  await signedIn(page)
  await openApp(page, 'Tasks')
  await expect(page.getByText('No tasks here')).toBeVisible()

  // Hold both sides of the POST. A second session changes the list
  // first while the task is local, then after it has reached the server.
  type Created = { uri: string; etag: string }
  let send!: () => void, reply!: () => void, saved!: (task: Created) => void
  const sending = new Promise<void>(r => { send = r })
  const replying = new Promise<void>(r => { reply = r })
  const committed = new Promise<Created>(r => { saved = r })
  await page.route('**/api/v1/tasks/quick', async route => {
    await sending
    const response = await route.fetch()
    saved(await response.json())
    await replying
    await route.fulfill({ response })
  }, { times: 1 })
  const title = (text: string) => page.getByRole('button', { name: `Open “${text}”`, exact: true })
  const pending = page.locator('.trow.pending')
  try {
    const add = page.getByRole('textbox', { name: 'Add a task' })
    await add.fill('Local task')
    await add.press('Enter')
    await expect(pending).toContainText('Local task')
    await title('Local task').focus()
    await other.call('POST', '/tasks', { list, task: { summary: 'Another task' } })
    await expect(title('Another task')).toBeVisible()
    await expect(title('Local task')).toBeFocused()
    await title('Local task').press('Enter')
    await expect(pending.getByRole('status')).toHaveText('Opening…')
    send()
    const task = await committed
    // A read that already holds the task shows it once, not beside its
    // own pending row.
    await other.call('POST', '/tasks', { list, task: { summary: 'Third task' } })
    await expect(title('Third task')).toBeVisible()
    await expect(title('Local task')).toHaveCount(1)
    // The reply still says "Local task". The live version must win.
    await other.call('PATCH', `/tasks/${list}/${encodeURIComponent(task.uri)}`, { etag: task.etag, task: { summary: 'Revised task' } })
    await expect(title('Revised task')).toBeVisible()
    await expect(page).not.toHaveURL(/\/tasks\/t\//)
  } finally {
    send()
    reply()
    await other.dispose()
  }
  const details = page.getByRole('article', { name: 'Task Revised task' })
  await expect(details).toBeVisible()
  await expect(pending).toHaveCount(0)
  await expect(title('Local task')).toHaveCount(0)
  await expect(title('Revised task')).toHaveCount(1)
  await expect(page.locator('.trow')).toHaveCount(3)
  await details.getByRole('button', { name: 'Close', exact: true }).click()
  await expect(title('Revised task')).toBeFocused()
})

test('tasks: a live refresh keeps a pending add saved after its snapshot', async ({ page, baseURL }, info) => {
  const who = unique(info, 'tls')
  await makeUser(baseURL!, who)
  const other = await api(baseURL!, who, password)
  const list = (await other.call('GET', '/tasks/settings')).defaultList
  await signIn(page, who, password)
  await signedIn(page)
  await openApp(page, 'Tasks')
  await expect(page.getByText('No tasks here')).toBeVisible()

  // This read already saw the other device's change when the local save
  // completed. Both rows must appear together as soon as the read lands.
  let captured!: () => void, release!: () => void
  const snapshot = new Promise<void>(r => { captured = r })
  const held = new Promise<void>(r => { release = r })
  await page.route('**/api/v1/tasks?*', async route => {
    const response = await route.fetch()
    captured()
    await held
    await route.fulfill({ response })
  }, { times: 1 })
  const local = page.getByRole('checkbox', { name: 'Complete “Local task”', exact: true })
  try {
    await other.call('POST', '/tasks', { list, task: { summary: 'Remote task' } })
    await snapshot
    const add = page.getByRole('textbox', { name: 'Add a task' })
    await add.fill('Local task')
    await add.press('Enter')
    await expect(local).toBeEnabled()
  } finally {
    release()
    await other.dispose()
  }
  await expect(page.getByRole('button', { name: 'Open “Remote task”' })).toBeVisible()
  // A later push from the save itself would mask the missing row on retry.
  expect(await local.count()).toBe(1)
})

test('tasks: a delayed quick-add failure keeps later tasks and new typing', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const name = unique(info, 'tf')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await openApp(page, 'Tasks')
  const add = page.getByRole('textbox', { name: 'Add a task' })
  const open = (title: string) => page.getByRole('button', { name: `Open “${title}”` })
  let release!: () => void
  const held = new Promise<void>((ready) => { release = ready })
  await page.route('**/api/v1/tasks/quick', async (route) => {
    await held
    await route.fulfill({ status: 503, json: { message: 'Task could not be saved' } })
  }, { times: 1 })
  try {
    const first = page.waitForRequest('**/api/v1/tasks/quick')
    await add.fill('Check the contract')
    await add.press('Enter')
    await first
    await add.fill('Book the venue')
    await add.press('Enter')
    await expect(open('Book the venue')).toBeEnabled()
    await add.fill('Order the equipment')
  } finally {
    release()
  }
  await expect(page.getByText('Task could not be saved', { exact: true })).toBeVisible()
  await expect(add).toHaveValue('Order the equipment')
  await expect(open('Book the venue')).toBeEnabled()
  await expect(open('Check the contract')).toHaveCount(0)
  await add.press('Enter')
  await expect(add).toHaveValue('Check the contract')
  await expect(open('Order the equipment')).toBeEnabled()
  await add.press('Enter')
  await expect(open('Check the contract')).toBeEnabled()
  await expect(page.locator('.trow.pending')).toHaveCount(0)
  await page.reload()
  await expect(page.locator('.trow')).toHaveCount(3)
  expect(policy).toEqual([])
})

test('tasks: a failed edit, completion or deletion keeps tasks saved in the meantime', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const name = unique(info, 'tr')
  await makeUser(baseURL!, name)
  const a = await api(baseURL!, name, password)
  const list = (await a.call('GET', '/tasks/settings')).defaultList
  const create = (summary: string, parent?: string) => a.call('POST', '/tasks', { list, task: { summary, parent } })
  const single = await create('Check invoices')
  const parent = await create('Order equipment')
  await create('Choose a printer', parent.uid)
  await a.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  await openApp(page, 'Tasks')
  const open = (title: string) => page.getByRole('button', { name: `Open “${title}”` })
  const add = page.getByRole('textbox', { name: 'Add a task' })
  const panel = page.getByRole('article', { name: /^Task / })
  for (const [action, title] of [['edit', 'File receipts'], ['complete', 'Check returns'], ['delete', 'Pay suppliers']]) {
    await test.step(action, async () => {
      const target = action === 'delete' ? parent : single
      const path = `/api/v1/tasks/${list}/${encodeURIComponent(target.uri)}` + (action === 'complete' ? '/complete' : '')
      const message = `Could not ${action} this task`
      let release!: () => void
      const held = new Promise<void>((ready) => { release = ready })
      await page.route((url) => url.pathname === path, async (route) => {
        await held
        await route.fulfill({ status: 503, json: { message } })
      }, { times: 1 })
      try {
        const request = page.waitForRequest((r) => new URL(r.url()).pathname === path)
        if (action === 'complete') {
          await page.getByRole('checkbox', { name: 'Complete “Check invoices”' }).click()
        } else {
          await open(target.summary).click()
          if (action === 'edit') {
            await panel.getByLabel('Priority').selectOption('1')
            await panel.getByRole('button', { name: 'Close' }).click()
          } else {
            await panel.getByRole('button', { name: 'Delete' }).click()
            await page.getByRole('dialog', { name: 'Delete' }).getByRole('button', { name: 'Delete' }).click()
            await expect(open('Choose a printer')).toHaveCount(0)
          }
        }
        await request
        if (action === 'edit') await expect(page.locator('.tcheck.p-high')).toHaveCount(1)
        else await expect(open(target.summary)).toHaveCount(0)
        await add.fill(title)
        await add.press('Enter')
        await expect(open(title)).toBeEnabled()
      } finally {
        release()
      }
      await expect(page.getByText(message, { exact: true })).toBeVisible()
      await expect(open(title)).toBeEnabled()
      await expect(open(target.summary)).toBeEnabled()
      await expect(open('Choose a printer')).toBeEnabled()
      await expect(page.locator('.tcheck.p-high')).toHaveCount(0)
    })
  }
  await expect(page.locator('.trow')).toHaveCount(6)
  await page.reload()
  await expect(page.locator('.trow')).toHaveCount(6)
  expect(policy).toEqual([])
})

test('tasks: queued failures restore the last saved version, and Delete waits for a pending edit', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const name = unique(info, 'tq')
  await makeUser(baseURL!, name)
  const a = await api(baseURL!, name, password)
  const list = (await a.call('GET', '/tasks/settings')).defaultList
  const task = await a.call('POST', '/tasks', { list, task: { summary: 'Arrange delivery' } })
  await signIn(page, name, password)
  await signedIn(page)
  await openApp(page, 'Tasks')
  const open = page.getByRole('button', { name: 'Open “Arrange delivery”' })
  await open.click()
  const panel = page.getByRole('article', { name: 'Task Arrange delivery' })
  const priority = panel.getByLabel('Priority')
  const status = panel.getByLabel('Status')
  const path = `/api/v1/tasks/${list}/${encodeURIComponent(task.uri)}`
  let release!: () => void
  const held = new Promise<void>((ready) => { release = ready })
  let calls = 0
  await page.route((url) => url.pathname === path, async (route) => {
    if (++calls === 1) {
      await held
      return route.continue()
    }
    await route.fulfill({ status: 503, json: { message: `Failed save ${calls}` } })
  }, { times: 3 })
  try {
    const first = page.waitForRequest((r) => new URL(r.url()).pathname === path)
    await priority.selectOption('1')
    await first
    await status.selectOption('IN-PROCESS')
    await priority.selectOption('5')
    await expect(status).toHaveValue('IN-PROCESS')
    expect(calls).toBe(1)
  } finally {
    release()
  }
  await expect(page.getByText('Failed save 3', { exact: true })).toBeVisible()
  await expect(priority).toHaveValue('1')
  await expect(status).toHaveValue('NEEDS-ACTION')
  const saving = new Promise<void>((ready) => { release = ready })
  await page.route((url) => url.pathname === path, async (route) => {
    await saving
    await route.continue()
  }, { times: 1 })
  const deleted = page.waitForResponse((r) => new URL(r.url()).pathname === path && r.request().method() === 'DELETE')
  try {
    const edit = page.waitForRequest((r) => new URL(r.url()).pathname === path && r.method() === 'PATCH')
    await priority.selectOption('9')
    await edit
    await panel.getByRole('button', { name: 'Delete' }).click()
    await page.getByRole('dialog', { name: 'Delete' }).getByRole('button', { name: 'Delete' }).click()
    await expect(open).toHaveCount(0)
  } finally {
    release()
  }
  expect((await deleted).ok()).toBe(true)
  await expect(open).toHaveCount(0)
  expect((await a.call('GET', '/tasks')).tasks ?? []).toHaveLength(0)
  await a.dispose()
  expect(policy).toEqual([])
})

test('tasks: completing a task asks about descendants outside the current view', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const name = unique(info, 'tc')
  await makeUser(baseURL!, name)
  const a = await api(baseURL!, name, password)
  const list = (await a.call('GET', '/tasks/settings')).defaultList
  const parent = await a.call('POST', '/tasks', { list, task: { summary: 'Publish', priority: 1 } })
  const child = await a.call('POST', '/tasks', { list, task: { summary: 'Edit', parent: parent.uid, status: 'COMPLETED' } })
  await a.call('POST', '/tasks', { list, task: { summary: 'Check captions', parent: child.uid } })
  await a.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  await openApp(page, 'Tasks')
  await (await nav(page, 'Task lists')).getByRole('button', { name: /^Important/ }).click()
  await expect(page.locator('.trow')).toHaveCount(1)
  const prompt = page.getByRole('dialog', { name: 'Complete subtasks too?' })
  await page.getByRole('checkbox', { name: 'Complete “Publish”' }).click()
  await expect(prompt).toContainText('has an open subtask')
  await prompt.getByRole('button', { name: 'Cancel' }).click()
  await page.getByRole('button', { name: 'Open “Publish”' }).click()
  const panel = page.getByRole('article', { name: 'Task Publish' })
  await panel.getByRole('checkbox', { name: 'Complete', exact: true }).click()
  await expect(prompt).toContainText('has an open subtask')
  await prompt.getByRole('button', { name: 'Cancel' }).click()
  await panel.getByLabel('Status').selectOption({ label: 'Completed' })
  await expect(prompt).toContainText('has an open subtask')
  await prompt.getByRole('button', { name: 'Complete all' }).click()
  await expect(panel.getByLabel('Status')).toHaveValue('COMPLETED')
  await panel.getByRole('button', { name: 'Close' }).click()
  await (await nav(page, 'Task lists')).getByRole('button', { name: /^All tasks/ }).click()
  await expect(page.getByRole('button', { name: 'Show completed (3)' })).toBeVisible()
  expect(policy).toEqual([])
})
