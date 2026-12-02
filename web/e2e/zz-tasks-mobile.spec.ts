// Temporary: Tasks' header drawn at each width, for a look.
import { test } from '@playwright/test'
import { makeUser, password, signIn, signedIn, unique } from './helpers'
test('tasks header shots', async ({ page, baseURL }, info) => {
  const name = unique(info, 'ts')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/tasks')
  await page.getByLabel('Add a task').fill('Book train tickets for the long weekend away')
  await page.keyboard.press('Enter')
  await page.waitForTimeout(800)
  await info.attach('tasks', { body: await page.screenshot(), contentType: 'image/png' })
})
