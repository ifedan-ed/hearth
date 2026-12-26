// Administration, Backups: two places set up and checked, the schedule and
// what is kept saved, a backup run while one place is broken (the other is
// whole, the broken one named), tested from the
// page, one person's folder restored into a new "Restored" folder of their files, their
// calendars and contacts restored beside their own, and the restore kit
// downloaded. Needs restic (scripts/fetch-restic.sh); skipped
// without it, as the page then says backups are off.
import { mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { expect, request, test } from '@playwright/test'
import { adminPassword, confirming, isPhone, makeUser, password, shot, shotThemes, signIn, signedIn, unique } from './helpers'

// A public key only: nothing in the test can open the key copy, and need
// not (the Go tests restore the key with its identity).
const recipient = 'age1hwfzm3umrql9esw34r3hzmngsdekw8wz7l8ar5jhgf6cdyk3vpmqlfrxqs'

test('admin sets up backups, backs up, tests and restores a folder', async ({ page, baseURL }, info) => {
  test.setTimeout(360_000)
  const who = unique(info, 'bk')
  await makeUser(baseURL!, who)
  // The person's files: two in a folder and one beside it, written
  // through the API.
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL! } })
  const signin = await ctx.post('/api/v1/auth/signin', { data: { login: who, password } })
  const csrf = (await signin.json()).csrf as string
  expect((await ctx.post('/api/v1/files/folder', { data: { path: '/Reports' }, headers: { 'X-CSRF-Token': csrf } })).status()).toBe(201)
  for (const [p, body] of [['/Reports/q1.md', '# Quarter one'], ['/Reports/q2.md', '# Quarter two'], ['/top.txt', 'top']]) {
    const r = await ctx.put(`/api/v1/files/content?path=${encodeURIComponent(p)}`, { data: body, headers: { 'X-CSRF-Token': csrf } })
    expect(r.status(), await r.text()).toBeLessThan(300)
  }
  // Their first listing makes their calendar and address book.
  expect((await ctx.get('/api/v1/pim/collections')).status()).toBe(200)

  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/backups')
  await expect(page.getByRole('heading', { name: 'Backups', level: 1 })).toBeVisible()
  // Its answer is here once Where is: only then is it known whether backups are off.
  const where = page.getByRole('region', { name: 'Where' })
  await expect(where).toBeVisible()
  if (await page.getByText('Backups are off on this server (BACKUP_RESTIC).').isVisible()) {
    test.skip(true, 'restic not fetched (scripts/fetch-restic.sh)')
  }
  // Where: two folders on this server, what earlier projects left removed.
  const placeRow = (name: string) => where.getByRole('listitem', { name, exact: true })
  const places = where.getByRole('listitem')
  await expect(where.getByRole('button', { name: 'Add a place' })).toBeVisible()
  for (let n = await places.count(); n > 0; n--) {
    await places.first().getByRole('button', { name: 'Remove' }).click()
    await page.getByRole('dialog', { name: 'Remove' }).getByRole('button', { name: 'Remove' }).click()
    await expect(places).toHaveCount(n - 1)
  }
  const root = `${process.env.E2E_BACKUP_ROOT}/${info.project.name}-${Date.now()}`
  // The second one's folder is inside a file: nothing can be written there.
  mkdirSync(root, { recursive: true })
  writeFileSync(`${root}/attic`, 'in the way')
  for (const [name, path] of [['Office', `${root}/office`], ['Attic', `${root}/attic/hearth`]]) {
    await where.getByRole('button', { name: 'Add a place' }).click()
    const add = page.getByRole('dialog', { name: 'Add a place' })
    await add.getByLabel('Name').fill(name)
    await add.getByLabel('Kind').selectOption('local')
    await add.getByLabel('Folder').fill(path)
    if (name === 'Attic') await shotThemes(page, info, 'backups-0-add-place')
    await add.getByRole('button', { name: 'Save' }).click()
    await expect(add).toBeHidden()
    await expect(placeRow(name).locator('.badge')).toHaveText('Never')
  }
  await placeRow('Office').getByRole('button', { name: 'Check' }).click()
  await expect(placeRow('Office').getByText('Working')).toBeVisible({ timeout: 30_000 })
  await placeRow('Attic').getByRole('button', { name: 'Check' }).click()
  await expect(placeRow('Attic').getByRole('alert')).toContainText('does not answer', { timeout: 90_000 })

  // When: nightly at 02:30, keep 7 days and 4 weeks, the key's copy.
  const plan = page.getByRole('form', { name: 'When' })
  const nightly = plan.getByRole('switch', { name: 'Every night' })
  if (await nightly.getAttribute('aria-checked') !== 'true') await nightly.click()
  await plan.getByLabel('Time').fill('02:30')
  await plan.getByLabel('Days').fill('7')
  await plan.getByLabel('Master key copy: age public key').fill(recipient)
  await plan.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Saved', { exact: true }).first()).toBeVisible()
  await expect(page.getByText(/^Backup .* · Test /)).toBeVisible()
  const state = page.getByRole('region', { name: 'State' })
  const nightlyRow = state.locator('.setting').filter({ hasText: 'Nightly backups' })
  await expect(nightlyRow.locator('.badge')).toHaveText('On')
  await shotThemes(page, info, 'backups-1-settings')

  // Back up now; the history shows it done.
  const history = page.getByRole('region', { name: 'History' })
  // finished waits for a new row of a kind (earlier projects of the same
  // run left theirs) and for it to be done.
  const rows = (kind: RegExp) => history.getByRole('button', { name: kind })
  const before = async (kind: RegExp) => ((await history.count()) ? rows(kind).count() : 0)
  const finished = async (kind: RegExp, n: number) => {
    await expect(rows(kind)).toHaveCount(n + 1, { timeout: 120_000 })
    await expect(rows(kind).first().getByText('Done')).toBeVisible({ timeout: 120_000 })
  }
  const backups = await before(/^Backup · /)
  await page.reload()
  await page.getByRole('button', { name: 'Back up now' }).click()
  await expect(rows(/^Backup · /)).toHaveCount(backups + 1, { timeout: 120_000 })
  await expect(rows(/^Backup · /).first().getByText('Failed')).toBeVisible({ timeout: 120_000 })
  await expect(rows(/^Backup · /).first()).toContainText('Attic: ')
  await expect(placeRow('Office').locator('.badge')).toHaveText('Done')
  await expect(placeRow('Office')).toContainText(' new')
  await expect(placeRow('Attic').locator('.badge')).toHaveText('Failed')
  await where.scrollIntoViewIfNeeded()
  await shotThemes(page, info, 'backups-1b-one-failed')
  // Mended: the next backup is whole at both.
  rmSync(`${root}/attic`)
  await page.getByRole('button', { name: 'Back up now' }).click()
  await finished(/^Backup · /, backups + 1)
  await expect(placeRow('Attic').locator('.badge')).toHaveText('Done')
  await expect(page.getByRole('region', { name: 'In each backup' }).getByText('Encrypted to your age key, in its own repository')).toBeVisible()

  // The restore test.
  const tests = await before(/^Restore test · /)
  await page.getByRole('button', { name: 'Test restore now' }).click()
  await finished(/^Restore test · /, tests)
  // Whose turn it is depends on whether the weekly one has just run.
  await expect(rows(/^Restore test · /).first()).toContainText(/(Office|Attic) · \d+ tables/)
  await shot(page, info, 'backups-2-history')

  // A restore needs a recent sign-in (CONFIRM_MINUTES is 1 in the test
  // server): on a slow machine the minute has passed when one is asked
  // for, and the password is asked again over the dialog, which stays
  // open until the restore is queued.
  const prompt = page.getByRole('dialog', { name: 'Confirm your password' })
  const confirmIfAsked = async () => {
    await expect.poll(async () => (await prompt.isVisible()) || !(await dialog.isVisible()), { timeout: 30_000 }).toBe(true)
    if (await prompt.isVisible()) {
      await prompt.getByLabel('Password').fill(adminPassword())
      await prompt.getByRole('button', { name: 'Confirm' }).click()
      await expect(dialog).toBeHidden()
    }
  }

  // Restore the person's Reports folder into their own files.
  await page.getByRole('button', { name: 'Restore files' }).click()
  const dialog = page.getByRole('dialog', { name: 'Restore files' })
  // From the second place.
  await dialog.getByLabel('Place').selectOption('Attic')
  await dialog.getByLabel('Files of', { exact: true }).selectOption({ label: `${who[0].toUpperCase()}${who.slice(1)} (${who})` })
  await dialog.getByRole('button', { name: 'Reports' }).click()
  await expect(dialog.getByText('q1.md')).toBeVisible()
  await expect(dialog.getByLabel('Into the files of')).not.toHaveValue('0')
  await shot(page, info, 'backups-3-restore')
  const restores = await before(/^Restore · /)
  await dialog.getByRole('button', { name: 'Restore Reports' }).click()
  await confirmIfAsked()
  await finished(/^Restore · /, restores)

  // The person finds the folder beside their own, the files in it.
  const list = await ctx.get('/api/v1/files/list?path=%2F')
  expect(list.status(), await list.text()).toBe(200)
  const names = ((await list.json()).children as { name: string }[]).map((i) => i.name)
  const restored = names.find((n) => n.startsWith('Restored '))
  expect(restored, names.join(', ')).toBeTruthy()
  const back = await ctx.get(`/api/v1/files/content?path=${encodeURIComponent(`/${restored}/q2.md`)}`)
  expect(await back.text()).toBe('# Quarter two')

  // Their calendars and contacts, beside their own.
  await page.getByRole('button', { name: 'Restore files' }).click()
  await dialog.getByLabel('Files of', { exact: true }).selectOption({ label: `${who[0].toUpperCase()}${who.slice(1)} (${who})` })
  await dialog.getByLabel('Restore', { exact: true }).selectOption({ label: 'Calendars and contacts' })
  await expect(dialog.getByText('q1.md')).toHaveCount(0)
  await expect(dialog.getByLabel('Into the calendars and contacts of')).not.toHaveValue('0')
  await shot(page, info, 'backups-4-restore-calendars')
  const pimRestores = await before(/^Restore · /)
  await dialog.getByRole('button', { name: 'Restore calendars and contacts' }).click()
  await confirmIfAsked()
  await finished(/^Restore · /, pimRestores)
  await expect(rows(/^Restore · /).first()).toContainText('calendars and address books')
  await shot(page, info, 'backups-5-restored-calendars')
  const colls = ((await (await ctx.get('/api/v1/pim/collections')).json()).collections as { name: string, kind: string }[])
  expect(colls.filter((c) => /^Personal \(backup \d{4}-\d{2}-\d{2}\)$/.test(c.name)), colls.map((c) => c.name).join(', ')).toHaveLength(1)
  expect(colls.filter((c) => c.kind === 'addressbook')).toHaveLength(2)
  await ctx.dispose()

  // The restore kit downloads.
  if (!isPhone(info)) {
    const download = page.waitForEvent('download')
    await page.getByRole('button', { name: 'Restore kit' }).click()
    expect((await download).suggestedFilename()).toBe('hearth-restore-kit.json')
  }

  // Nightly backups switched off: the page says so, and the last backup's
  // "Done" is history, not the healthy green (review 2026-12-15, B3).
  await confirming(page)
  await nightly.click()
  await expect(nightly).toHaveAttribute('aria-checked', 'false')
  await plan.getByRole('button', { name: 'Save' }).click()
  await expect(nightlyRow.locator('.badge')).toHaveText('Off')
  await expect(nightlyRow.locator('.badge')).toHaveClass(/badge-warn/)
  const last = state.locator('.setting').filter({ hasText: 'Last backup' }).locator('.badge')
  await expect(last).toHaveText('Done')
  await expect(last).not.toHaveClass(/badge-ok/)
  await expect(page.getByText(/^Backup .* · Test /)).toHaveCount(0)
  await shotThemes(page, info, 'backups-6-off')

  // Removed: the place goes from the list, what is stored there stays.
  await placeRow('Attic').getByRole('button', { name: 'Remove' }).click()
  const remove = page.getByRole('dialog', { name: 'Remove' })
  await expect(remove).toContainText('The backups stored there stay.')
  await shot(page, info, 'backups-7-remove')
  await remove.getByRole('button', { name: 'Remove' }).click()
  await expect(places).toHaveCount(1)
})
