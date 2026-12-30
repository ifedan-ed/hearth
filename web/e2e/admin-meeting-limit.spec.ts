// How long meetings may last (internal/quota meetings.go): an admin sets
// it for the site (Administration, Meetings), a group and a person; the
// calendar refuses a longer meeting; and with E2E_CALLS=1 a call that
// reaches the limit says when it closes, without the button to keep it
// open, and is ended then for everyone, while its link stays. Desktop, phone and iPhone (WebKit). Screenshots limit-*.
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, makeUser, password, shot, shotThemes, signIn, signedIn, unique } from './helpers'

const LABEL = 'Longest meeting (minutes)'

// The site's limit is everyone's: only the desktop run saves one (so long
// that no other spec's meeting reaches it) and clears it again.
test('the longest meeting of the site', async ({ page, baseURL }, info) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/meetings')
  const field = page.getByLabel(LABEL)
  const save = page.getByRole('main').getByRole('button', { name: 'Save' })
  await expect(field).toBeVisible()
  await expect(save).toBeDisabled()
  await field.fill('0')
  await expect(save).toBeDisabled()
  await field.fill('10000')
  if (info.project.name !== 'desktop') {
    await shot(page, info, 'limit-1-site')
    return
  }
  const admin = await api(baseURL!, 'admin', adminPassword())
  try {
    await save.click()
    await expect(page.getByText('Saved', { exact: true })).toBeVisible()
    await expect(save).toBeDisabled()
    await shotThemes(page, info, 'limit-1-site')
    expect((await admin.call('GET', '/admin/meetings')).meetingLimit).toBe(10_000)
    await page.reload()
    await expect(field).toHaveValue('10000')
    await field.fill('')
    await save.click()
    await expect.poll(async () => (await admin.call('GET', '/admin/meetings')).meetingLimit).toBe(-1)
  } finally {
    await admin.call('PUT', '/admin/meeting-limit', { minutes: -1 })
    await admin.dispose()
  }
})

test('the longest meeting of a group and of a person', async ({ page, baseURL }, info) => {
  const member = unique(info, 'ml')
  const group = unique(info, 'Limit ')
  const u = await makeUser(baseURL!, member, { displayName: 'Mel Member' })
  const admin = await api(baseURL!, 'admin', adminPassword())
  const g = await admin.call('POST', '/admin/groups', { name: group })
  await admin.call('PATCH', `/admin/users/${u.id}`, { groupIds: [g.id] })
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)

  await page.goto('/admin/groups')
  await page.getByRole('button', { name: group }).click()
  const gd = page.getByRole('dialog', { name: group })
  await gd.getByLabel(LABEL).fill('45')
  await shotThemes(page, info, 'limit-2-group')
  await gd.locator('form').filter({ has: page.getByLabel(LABEL) }).getByRole('button', { name: 'Save' }).click()
  await expect(gd).toHaveCount(0)
  expect((await admin.call('GET', `/admin/users/${u.id}`)).effectiveMeetingLimit).toEqual({ limit: 45, source: 'group', group })

  await page.goto('/admin/users')
  await page.getByLabel('Search users').fill(member)
  await page.getByRole('button', { name: `Mel Member ${member}` }).click()
  const ud = page.getByRole('dialog', { name: 'Mel Member' })
  const choice = ud.getByLabel('Longest meeting', { exact: true })
  const save = ud.locator('form').filter({ has: page.getByLabel('Longest meeting', { exact: true }) }).getByRole('button', { name: 'Save' })
  await expect(choice.locator('option:checked')).toHaveText(`Group ${group}: 45 min`)
  await choice.selectOption('own')
  await ud.getByLabel('Longest meeting in min').fill('90')
  await choice.scrollIntoViewIfNeeded()
  await shotThemes(page, info, 'limit-3-person')
  await save.click()
  await expect(save).toBeDisabled()
  expect((await admin.call('GET', `/admin/users/${u.id}`)).effectiveMeetingLimit).toEqual({ limit: 90, source: 'own' })
  await choice.selectOption('nolimit')
  await save.click()
  await expect(save).toBeDisabled()
  expect((await admin.call('GET', `/admin/users/${u.id}`)).effectiveMeetingLimit).toEqual({ limit: -1, source: 'own' })
  await admin.dispose()
})

test('a call that reaches the limit says when it closes, is ended, and can be started again', async ({ page, browser, baseURL }, info) => {
  test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs meetings with a real LiveKit')
  test.setTimeout(300_000)
  const ada = unique(info, 'mla')
  const u = await makeUser(baseURL!, ada, { displayName: 'Ada Organiser' })
  const admin = await api(baseURL!, 'admin', adminPassword())
  await admin.call('PATCH', `/admin/users/${u.id}`, { meetingLimit: 9 })
  const a = await api(baseURL!, ada, password)
  const title = `Limited ${ada}`
  const { token } = await a.call('POST', '/meetings', { title, service: 'talk' })
  await a.call('PUT', `/talk/meet/${token}/door`, { open: true })

  const inCall = async (p: Page) => {
    const call = p.getByRole('dialog', { name: `Call: ${title}` })
    await expect(call).toBeVisible()
    await expect(call.getByRole('status').filter({ hasText: 'Connecting' })).toHaveCount(0, { timeout: 30_000 })
  }
  const { defaultBrowserType: _, ...opts } = info.project.use as Record<string, unknown> & { defaultBrowserType?: string }
  const ctx = await browser.newContext({ ...opts, baseURL, timezoneId: 'Europe/Berlin', locale: 'en-GB' })
  if (browser.browserType().name() === 'chromium') await ctx.grantPermissions(['camera', 'microphone'])
  const guest = await ctx.newPage()
  await guest.goto(`/meet/${token}`)
  await guest.getByLabel('Your name').fill('Gail Guest')
  await guest.getByRole('button', { name: 'Continue' }).click()
  await guest.getByRole('button', { name: 'Join', exact: true }).click()
  await inCall(guest)
  await signIn(page, ada, password)
  await signedIn(page)
  await page.goto(`/meet/${token}`)
  await page.getByRole('button', { name: /^(Start|Join)$/ }).click()
  await inCall(page)

  const view = await a.call('GET', `/talk/meet/${token}`)
  expect(Date.parse(view.callEnds) - Date.parse(view.call.startedAt)).toBe(9 * 60_000)
  expect(Date.parse(view.until)).toBeGreaterThan(Date.parse(view.callEnds))
  for (const p of [page, guest]) {
    const said = p.getByRole('region', { name: 'Closing time' })
    const at = await p.evaluate((iso) => new Date(iso).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }), view.callEnds as string)
    await expect(said.getByRole('status')).toHaveText(`This meeting closes at ${at}`)
    await expect(said.getByRole('button', { name: 'Keep open another hour' })).toHaveCount(0)
  }
  await shot(page, info, 'limit-4-closing-organiser')
  await shot(guest, info, 'limit-5-closing-guest')

  // A limit it has already reached: the job of each minute ends the call.
  await admin.call('PATCH', `/admin/users/${u.id}`, { meetingLimit: 1 })
  await admin.dispose()
  await expect(guest.getByText('The call has ended')).toBeVisible({ timeout: 150_000 })
  const over = Date.now() - Date.parse(view.call.startedAt)
  expect(over).toBeGreaterThanOrEqual(60_000)
  for (const p of [page, guest]) await expect(p.getByRole('dialog', { name: `Call: ${title}` })).toHaveCount(0)
  const after = await a.call('GET', `/talk/meet/${token}`)
  expect([after.ended, after.call]).toEqual([false, undefined])
  await shot(guest, info, 'limit-6-ended-guest')
  await guest.getByRole('button', { name: 'Join again' }).click()
  await guest.getByRole('button', { name: 'Join', exact: true }).click()
  await inCall(guest)
  console.log(`LIMIT of 1 minute: ended after ${Math.round(over / 1000)} s, joined again`)
  await a.dispose()
  await ctx.close()
})
