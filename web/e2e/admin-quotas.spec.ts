// Storage quotas (roadmap, Phase 12; internal/quota): the default under
// Users, a group's quota, a person's own and own No limit, the Users list
// saying where each quota comes from, and the person's own storage view.
import { expect, test } from '@playwright/test'
import { adminPassword, api, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

const GB = 1_000_000_000

// The default quota is everyone's: only the desktop run changes it (and
// clears it again), so the phone and iPhone runs, at the same time, never
// see their people's quotas move under them. They look at the form only.
test('the default storage quota', async ({ page, baseURL }, info) => {
  const member = unique(info, 'dq')
  await makeUser(baseURL!, member, { displayName: 'Dora Default' })
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/users')
  const field = page.getByLabel('Default quota in GB')
  await expect(field).toBeVisible()
  if (info.project.name !== 'desktop') {
    await shot(page, info, '50-admin-default-quota')
    return
  }
  const admin = await api(baseURL!, 'admin', adminPassword())
  try {
    // So large that nothing another spec does at the same time reaches it.
    await field.fill('9000')
    await page.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByText('Saved', { exact: true })).toBeVisible()
    await page.getByLabel('Search users').fill(member)
    const row = page.getByRole('listitem').filter({ hasText: member })
    await expect(row).toContainText('9 TB · default')
    await shot(page, info, '50-admin-default-quota')
    expect((await admin.call('GET', '/admin/users?q=' + member)).defaultQuota).toBe(9000 * GB)
    // The person's own storage view has the limit too.
    const me = await api(baseURL!, member, password)
    expect((await me.call('GET', '/auth/me')).quota.limit).toBe(9000 * GB)
    await me.dispose()
  } finally {
    await admin.call('PUT', '/admin/default-quota', { quota: -1 })
    await admin.dispose()
  }
})

test('group quotas and a person\'s own', async ({ page, baseURL }, info) => {
  const member = unique(info, 'gq')
  const groupName = unique(info, 'Quota ')
  const small = unique(info, 'Little ')
  const u = await makeUser(baseURL!, member, { displayName: 'Gail Group' })
  const admin = await api(baseURL!, 'admin', adminPassword())
  const g = await admin.call('POST', '/admin/groups', { name: groupName })
  const s = await admin.call('POST', '/admin/groups', { name: small })
  await admin.call('PUT', `/admin/groups/${s.id}/quota`, { quota: 5 * GB })
  await admin.call('PATCH', `/admin/users/${u.id}`, { groupIds: [g.id, s.id] })

  await signIn(page, 'admin', adminPassword())
  await signedIn(page)

  // A group's quota, set in its dialog and shown in the list.
  await page.goto('/admin/groups')
  await page.getByRole('button', { name: groupName }).click()
  const gd = page.getByRole('dialog', { name: groupName })
  await gd.getByLabel('Quota (GB)').fill('20')
  await shot(page, info, '51-admin-group-quota')
  await gd.locator('form').filter({ has: page.getByLabel('Quota (GB)') }).getByRole('button', { name: 'Save' }).click()
  await expect(gd).toHaveCount(0)
  await expect(page.getByRole('button', { name: groupName })).toContainText('20 GB')
  await shot(page, info, '52-admin-groups-quota')

  // The Users list: the larger of the two groups applies.
  await page.goto('/admin/users')
  await page.getByLabel('Search users').fill(member)
  const row = page.getByRole('listitem').filter({ hasText: member })
  await expect(row).toContainText(`20 GB · group ${groupName}`)
  await shot(page, info, '53-admin-users-quota')

  // Her own No limit wins over the groups; then her own size.
  await row.getByRole('button', { name: /Gail Group/ }).click()
  const ud = page.getByRole('dialog', { name: 'Gail Group' })
  const choice = ud.getByLabel('Quota', { exact: true })
  const save = ud.locator('form').filter({ has: page.getByLabel('Quota', { exact: true }) }).getByRole('button', { name: 'Save' })
  await expect(choice.locator('option:checked')).toHaveText(`Group ${groupName}: 20 GB`)
  await shot(page, info, '54-admin-user-quota-inherited')
  await choice.selectOption('nolimit')
  await save.click()
  await expect(save).toBeDisabled()
  expect((await admin.call('GET', `/admin/users/${u.id}`)).effectiveQuota).toEqual({ limit: -1, source: 'own' })
  await choice.selectOption('own')
  await ud.getByLabel('Quota in GB').fill('3')
  await shot(page, info, '55-admin-user-quota-own')
  await save.click()
  await expect(save).toBeDisabled()
  await ud.getByRole('button', { name: 'Close' }).click()
  await expect(row).toContainText('3 GB · own')

  // Her own storage view says the same limit.
  const me = await api(baseURL!, member, password)
  expect((await me.call('GET', '/auth/me')).quota.limit).toBe(3 * GB)
  await me.dispose()

  // Back to the groups: with her own taken away, and the larger group's
  // quota gone, the smaller group's applies.
  await admin.call('PATCH', `/admin/users/${u.id}`, { quota: -1 })
  await admin.call('PUT', `/admin/groups/${g.id}/quota`, { quota: -1 })
  await page.reload()
  await page.getByLabel('Search users').fill(member)
  await expect(row).toContainText(`5 GB · group ${small}`)
  await admin.dispose()
})
