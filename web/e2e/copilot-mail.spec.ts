// The Copilot opened over Mail (the header's Copilot button): a question
// of several lines is sent with the panel's own Send and answered. On a
// phone the panel covers Mail, and Mail's New message button (the
// pencil, fixed at the bottom right) once sat on top of Send and took
// the tap (2026-12-07). At desktop and iPhone. Screenshot cm0.
import { expect, test } from '@playwright/test'
import { isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { connectDovecot, openMail } from './mail'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'the stand-in model only (E2E_COPILOT_STANDIN=1)')

test('copilot over mail: Send is Send and the question goes', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const policy = watchPolicy(page)
  const who = unique(info, 'cm')
  await makeUser(baseURL!, who)
  await connectDovecot(baseURL!, who, password, [`${who}@dovecot.test`])
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  if (isPhone(info)) await expect(page.getByRole('button', { name: 'New message' })).toBeVisible()

  await page.getByRole('button', { name: 'Copilot', exact: true }).click()
  const panel = page.getByRole('complementary', { name: 'Copilot' })
  const box = panel.getByRole('textbox', { name: 'Ask the Copilot' })
  await expect(box).toBeVisible()
  await box.fill('Your answer was good\nHow do ANS drugs change the pupils?\nAnd morphine on the heart')
  const send = panel.getByRole('button', { name: 'Send', exact: true })
  await expect(send).toBeEnabled()
  // What a tap at Send's middle reaches is Send itself, not anything of
  // Mail's floating over it.
  const hit = await send.evaluate((el) => {
    const r = el.getBoundingClientRect()
    const top = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)
    return !!top && el.contains(top)
  })
  expect(hit).toBe(true)
  await shot(page, info, 'cm0-copilot-over-mail')
  if (info.project.use.hasTouch) await send.tap()
  else await send.click()
  await expect(panel.locator('.cp-turn')).toHaveCount(1)
  await expect(panel.locator('.cp-turn').first()).toContainText('morphine on the heart')
  await expect(panel.locator('.cp-turn').first().locator('.cp-md')).toContainText('stand-in model', { timeout: 60_000 })
  await expect(panel.getByRole('button', { name: 'Send', exact: true })).toBeVisible({ timeout: 30_000 })
  await shot(page, info, 'cm1-copilot-over-mail-answered')
  expect(policy).toEqual([])
})
