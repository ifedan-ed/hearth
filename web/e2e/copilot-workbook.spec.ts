// A workbook the Copilot makes (make_workbook), with the stand-in model:
// saved at once in the Copilot folder and shown as one card with Show in
// Files and Download, no workings above it. At desktop, phone and iPhone.
// Screenshot wb0.
import { expect, test } from '@playwright/test'
import { makeUser, openCopilot, password, sendChat, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'the stand-in model only (E2E_COPILOT_STANDIN=1)')

test('copilot: a workbook saved in the Copilot folder', async ({ page, baseURL }, info) => {
  test.setTimeout(90_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'wb')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await openCopilot(page)
  await page.getByRole('textbox', { name: 'Ask the Copilot' }).fill("make a budget 'Household budget'")
  await sendChat(page, page.locator('.cp-composer'))
  const card = page.getByRole('log').locator('section[aria-label="Household budget.xlsx"]')
  await expect(card).toBeVisible({ timeout: 30_000 })
  await expect(card).toContainText('/Copilot/Household budget.xlsx')
  await expect(card.getByRole('link', { name: 'Show in Files' })).toBeVisible()
  await expect(page.getByRole('log').locator('.cp-step')).toHaveCount(0)
  await shot(page, info, 'wb0-copilot-workbook')
  expect(policy).toEqual([])
})
