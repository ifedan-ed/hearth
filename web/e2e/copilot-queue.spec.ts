// A question written while an answer is being written waits its turn
// (Composer, queued): Send queues it under a chip, the chip takes it
// back, and it goes by itself when the answer ends. With the stand-in
// model's long answer ("at length"). At desktop, phone and iPhone.
// Screenshot q0.
import { expect, test } from '@playwright/test'
import { makeUser, openCopilot, password, sendChat, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'the stand-in model only (E2E_COPILOT_STANDIN=1)')

test('copilot: a question queued while an answer is written', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'queue')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await openCopilot(page)
  const box = page.getByRole('textbox', { name: 'Ask the Copilot' })
  const composer = page.locator('.cp-composer')
  await box.fill('tell me at length')
  await sendChat(page, composer)
  await expect(composer.getByRole('button', { name: 'Stop' })).toBeVisible()
  // Written while it answers: queued, not sent; the chip takes it back.
  await box.fill('one more thing')
  await composer.getByRole('button', { name: 'Send', exact: true }).click()
  const chip = composer.locator('.cp-queued')
  await expect(chip).toContainText('one more thing')
  await chip.getByRole('button', { name: 'Take back' }).click()
  await expect(chip).toBeHidden()
  await expect(box).toHaveValue('one more thing')
  await composer.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(chip).toBeVisible()
  await shot(page, info, 'q0-copilot-queued')
  // The answer ends: the queued question goes by itself.
  await expect(page.getByRole('log').locator('.cp-turn')).toHaveCount(2, { timeout: 60_000 })
  await expect(chip).toBeHidden()
  await expect(page.getByRole('log').locator('.cp-turn').last()).toContainText('one more thing')
  expect(policy).toEqual([])
})
