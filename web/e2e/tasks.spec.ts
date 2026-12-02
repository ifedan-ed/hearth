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
  const list = page.getByRole('list', { name: 'Tasks' })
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
  await panel.getByLabel('Importance').selectOption({ label: 'High' })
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
