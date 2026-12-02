// Temporary: repeats the calendar's discard question to catch its flake.
import { expect, test } from '@playwright/test'
import { isPhone, makeUser, password, signIn, signedIn, unique } from './helpers'
test.use({ timezoneId: 'Europe/Berlin', locale: 'en-GB' })
test('discard question, again and again', async ({ page, baseURL }, info) => {
  test.setTimeout(300_000)
  const logs: string[] = []
  page.on('console', (m) => { if (m.text().startsWith('DBG')) logs.push(`${Date.now() % 100000} ${m.text()}`) })
  const phone = isPhone(info)
  const name = unique(info, 'dr')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/calendar/week/2026-12-07')
  const fresh = page.getByRole('dialog', { name: 'New event' })
  const asked = page.getByRole('dialog', { name: 'Discard' })
  const leave = () => (phone ? page.goBack() : page.keyboard.press('Escape'))
  let fails = 0
  for (let i = 0; i < 25; i++) {
    logs.push(`--- round ${i}`)
    await page.getByRole('main').getByRole('button', { name: 'New event' }).click()
    await fresh.getByLabel('Title').fill('Half typed')
    await leave()
    await expect(asked).toBeVisible()
    await asked.getByRole('button', { name: 'Cancel' }).click()
    await expect(fresh.getByLabel('Title')).toHaveValue('Half typed')
    logs.push('--- second leave')
    await leave()
    const ok = await asked.getByRole('button', { name: 'Discard' }).waitFor({ timeout: 3000 }).then(() => true, () => false)
    if (!ok) {
      fails++
      console.log(`[${info.project.name}] round ${i} FAILED\n` + logs.slice(-30).join('\n'))
      await page.goto('/calendar/week/2026-12-07')
      continue
    }
    await asked.getByRole('button', { name: 'Discard' }).click()
    await expect(fresh).toBeHidden()
  }
  console.log(`[${info.project.name}] fails ${fails} of 25`)
  expect(fails).toBe(0)
})
