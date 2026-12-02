// Temporary: Tasks' header drawn at each width, for a look.
import { test } from '@playwright/test'
import { makeUser, password, signIn, signedIn, unique } from './helpers'
for (const vp of [null, { width: 1440, height: 900 }, { width: 390, height: 844 }]) test(`tasks header shots ${vp?.width ?? 'device'}`, async ({ page, baseURL }, info) => {
  if (vp) await page.setViewportSize(vp)
  const name = unique(info, 'ts' + (vp?.width ?? ''))
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/tasks')
  await page.getByLabel('Add a task').fill('Book train tickets for the long weekend away')
  await page.keyboard.press('Enter')
  await page.waitForTimeout(800)
  await info.attach('tasks', { body: await page.screenshot(), contentType: 'image/png' })
})
