// Tasks: quick add, subtasks, completing a parent with its subtasks, a
// repeating task moving on, details, views, lists. Screenshots c0-cx.
import { expect, test } from '@playwright/test'
import { isPhone, makeUser, nav, openApp, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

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
  await expect(row('Book flights')).toHaveAttribute('style', /padding-left: 36px/)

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
  await expect(page.getByText('Saved')).toBeVisible()
  await page.goto('/tasks')
  await (await nav(page, 'Task lists')).getByRole('button', { name: /^Today/ }).click()
  await expect(add).toHaveAttribute('placeholder', 'Add a task to Personal')
  await add.fill('Call the plumber today')
  await add.press('Enter')
  await expect(page.getByRole('listitem').filter({ hasText: 'Call the plumber' }).getByText('Personal')).toBeVisible()
  await shot(page, info, 'i3-default-personal')
  expect(policy).toEqual([])
})
