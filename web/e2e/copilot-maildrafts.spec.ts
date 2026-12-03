// Settings, Copilot: "Draft replies to new mail", off until switched on,
// kept after a reload, and gone while Mail is off under Uses. The drafts
// themselves are the Go test's (TestCopilotDraftReplies, on a real mail
// server). At desktop, phone and iPhone. Screenshot md0.
import { expect, test } from '@playwright/test'
import { gotoSettings, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'the stand-in model only (E2E_COPILOT_STANDIN=1)')

test('copilot: the drafted replies switch', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const name = unique(info, 'md')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await gotoSettings(page, 'Copilot')
  const drafts = page.getByRole('switch', { name: 'Draft replies to new mail' })
  await expect(drafts).not.toBeChecked()
  await drafts.click()
  await expect(page.getByText('Saved')).toBeVisible()
  await page.reload()
  await expect(drafts).toBeChecked()
  await drafts.scrollIntoViewIfNeeded()
  await shot(page, info, 'md0-copilot-draft-replies')
  // Mail off: the switch goes with it.
  await page.getByRole('switch', { name: 'Mail', exact: true }).click()
  await expect(drafts).toHaveCount(0)
  expect(policy).toEqual([])
})
