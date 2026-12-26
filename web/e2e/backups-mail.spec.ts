// Administration, Backups, Hearth Mail: the mail backed up from the page
// against the throwaway mail server's real database, at a time of its own
// while Hearth's nightly backup is off, then switched off. And the page's
// forms: Save on one keeps what is typed in the others. Needs restic
// (scripts/fetch-restic.sh) and Hearth Mail (scripts/mail-server.sh).
import { expect, test } from '@playwright/test'
import { adminPassword, confirming, isPhone, shot, shotThemes, signIn, signedIn } from './helpers'
import { needHearthMail } from './mail'

test('the mail is backed up on its own', async ({ page }, info) => {
  test.setTimeout(240_000)
  needHearthMail('its database is what is backed up')
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/backups')
  const where = page.getByRole('region', { name: 'Where' })
  await expect(where).toBeVisible()
  test.skip(await page.getByText('Backups are off on this server (BACKUP_RESTIC).').isVisible(), 'restic not fetched (scripts/fetch-restic.sh)')
  const plan = page.getByRole('form', { name: 'When' })
  const mail = page.getByRole('form', { name: 'Hearth Mail' })
  // A change needs a recent sign-in (a minute, on the test server): the
  // password is given again whenever it is asked for.
  await confirming(page)
  const saved = async (form: typeof plan) => {
    const answer = page.waitForResponse((r) => r.request().method() === 'PUT' && r.url().includes('/admin/backups/') && r.ok())
    await form.getByRole('button', { name: 'Save' }).click()
    await expect(form.getByRole('button', { name: 'Save' })).toBeEnabled()
    await answer
  }

  // Adding a place keeps what is typed under When and for the mail, and
  // Save on one of these what is typed in the other.
  const weeks = String(5 + (Date.now() % 40))
  await plan.getByLabel('Weeks').fill(weeks)
  const how = mail.getByLabel('When the mail is backed up')
  const on = mail.getByRole('switch', { name: 'Back up the mail' })
  if (await on.getAttribute('aria-checked') !== 'true') await on.click()
  await how.selectOption('apart')
  await mail.getByLabel('Time for the mail').fill('03:10')
  await where.getByRole('button', { name: 'Add a place' }).click()
  const add = page.getByRole('dialog', { name: 'Add a place' })
  const name = `Mail ${info.project.name} ${Date.now()}`
  await add.getByLabel('Name').fill(name)
  await add.getByLabel('Kind').selectOption('local')
  await add.getByLabel('Folder').fill(`${process.env.E2E_BACKUP_ROOT}/${name.replaceAll(' ', '-')}`)
  await add.getByRole('button', { name: 'Save' }).click()
  await expect(where.getByRole('listitem', { name })).toBeVisible()
  await expect(plan.getByLabel('Weeks')).toHaveValue(weeks)
  await expect(how).toHaveValue('apart')
  await expect(mail.getByLabel('Time for the mail')).toHaveValue('03:10')
  const nightly = plan.getByRole('switch', { name: 'Every night' })
  if (await nightly.getAttribute('aria-checked') === 'true') await nightly.click()
  await saved(plan)
  await expect(how).toHaveValue('apart')
  await saved(mail)
  await expect(mail.getByText(/^Next .*3:10/)).toBeVisible()
  await page.reload()
  await expect(plan.getByLabel('Weeks')).toHaveValue(weeks)
  await expect(how).toHaveValue('apart')
  await expect(nightly).toHaveAttribute('aria-checked', 'false')

  // Back up now: a line of its own in the history, with its size.
  const history = page.getByRole('region', { name: 'History' })
  const rows = history.getByRole('button', { name: /^Mail · / })
  const before = (await history.count()) ? await rows.count() : 0
  await mail.getByRole('button', { name: 'Back up the mail now' }).click()
  await expect(rows).toHaveCount(before + 1, { timeout: 120_000 })
  await expect(rows.first().getByText('Done')).toBeVisible({ timeout: 120_000 })
  await expect(rows.first()).toContainText(/ new/)
  const last = mail.locator('.setting').filter({ hasText: 'Last backup' })
  await expect(last.locator('.badge')).toHaveText('Done')
  await expect(last.locator('.badge')).toHaveClass(/badge-ok/)
  await expect(last).toContainText(/ new/)
  const wide = await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)
  expect(wide).toBeLessThanOrEqual(0)
  await mail.scrollIntoViewIfNeeded()
  await shotThemes(page, info, 'backupmail-1-own-time')
  if (isPhone(info)) await mail.screenshot({ path: `screenshots/${info.project.name}/backupmail-card.png` })

  // The restore test reads it.
  const tests = history.getByRole('button', { name: /^Restore test · / })
  const had = await tests.count()
  await page.getByRole('button', { name: 'Test restore now' }).click()
  await expect(tests).toHaveCount(had + 1, { timeout: 120_000 })
  await expect(tests.first().getByText('Done')).toBeVisible({ timeout: 120_000 })
  await expect(tests.first()).toContainText('Mail read through')

  // With Hearth's backup, which is off: the card says so.
  await how.selectOption('with')
  await expect(mail.getByText('nightly backup is off')).toBeVisible()
  await saved(mail)
  await expect(mail.getByText(/^Next /)).toHaveCount(0)
  await expect(last.locator('.badge')).not.toHaveClass(/badge-ok/)
  await shot(page, info, 'backupmail-2-with')

  // Off.
  await on.click()
  await expect(how).toHaveCount(0)
  await saved(mail)
  await page.reload()
  await expect(on).toHaveAttribute('aria-checked', 'false')
  await on.click()
  await saved(mail)
  await where.getByRole('listitem', { name }).getByRole('button', { name: 'Remove' }).click()
  await page.getByRole('dialog', { name: 'Remove' }).getByRole('button', { name: 'Remove' }).click()
  await expect(where.getByRole('listitem', { name })).toHaveCount(0)
})
