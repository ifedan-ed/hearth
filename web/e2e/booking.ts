// What the specs of booking pages share: the steps a visitor takes on the
// public page (internal/appointments/public.html), and the ways to meet
// in the owner's editor.
import { expect, type Page } from '@playwright/test'

// pickDay opens the first day with more than n free times, turning the
// month when this one has none, and gives its times.
export async function pickDay(page: Page, n = 0) {
  const free = page.locator('.days .free')
  for (let month = 0; month < 3; month++) {
    await expect(page.locator('.days')).toBeVisible()
    const counts = await free.evaluateAll((days) => days.map((d) => (d.getAttribute('data-times') ?? '').split('|').length))
    const day = counts.findIndex((c) => c > n)
    if (day >= 0) {
      await free.nth(day).click()
      await expect(page.locator('.slots li').first()).toBeVisible()
      return page.locator('.slots .slot')
    }
    const now = await page.locator('#month').innerText()
    await page.getByRole('link', { name: 'Next month' }).click()
    await expect(page.locator('#month')).not.toHaveText(now)
  }
  throw new Error('no day with free times')
}

// pickTime goes from the calendar to the form with the day's nth time,
// and gives the time as the page wrote it.
export async function pickTime(page: Page, n = 0) {
  const times = await pickDay(page, n)
  const time = (await times.nth(n).innerText()).trim()
  await times.nth(n).click()
  await page.locator('.slots .next').click()
  await expect(page.locator('main')).toHaveAttribute('data-step', 'details')
  return time
}

// way is the tick box of a way to meet in the editor.
export const way = (page: Page, name: string | RegExp) =>
  page.getByRole('group', { name: 'How to meet' }).getByRole('checkbox', { name, exact: typeof name === 'string' })
