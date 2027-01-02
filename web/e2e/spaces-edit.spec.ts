// A page of blocks being written is not lost to a link beside or in it, and
// a day in a list block is that day west of Greenwich too.
import { expect, test } from '@playwright/test'
import { api, makeUser, password, signIn, signedIn, unique } from './helpers'

test.use({ locale: 'en-US', timezoneId: 'America/New_York' })

test('a page being written is kept, and its list shows the right day', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'spe')
  await makeUser(baseURL!, owner, { displayName: 'Wanda Writer' })
  const o = await api(baseURL!, owner, password)
  const team = (await o.call('POST', '/teams', { name: `Plans ${owner}` })).team
  const space = await o.call('GET', `/space-of-team/${team.id}`)
  const sp = `/spaces/${space.id}`
  const list = await o.call('POST', `${sp}/lists`, { title: 'Jobs' })
  await o.call('POST', `${sp}/columns`, { listId: list.id, title: 'Due', kind: 'date' })
  await o.call('POST', `${sp}/lists/${list.id}/items`, { data: { title: 'Paint the fence', due: '2027-01-15' } })
  const plan = await o.call('POST', `${sp}/pages`, { kind: 'page', title: 'Plan', content: { blocks: [{ id: 'jobs', kind: 'list', span: 3, listId: list.id, limit: 5 }] } })

  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto(`/spaces/${space.slug}/pages/${plan.id}`)
  await expect(page.locator('.blk-rows li').filter({ hasText: 'Paint the fence' })).toContainText('Jan 15, 2027')

  await page.getByRole('button', { name: 'Edit', exact: true }).click()
  const title = page.getByLabel('Title')
  await title.fill('My plan')
  const away = page.getByRole('link', { name: 'See all' })
  const question = page.getByRole('dialog', { name: 'Discard' })
  await away.click()
  await question.getByRole('button', { name: 'Cancel' }).click()
  await expect(title).toHaveValue('My plan')
  await away.click()
  await question.getByRole('button', { name: 'Discard' }).click()
  await expect(page).toHaveURL(new RegExp(`/lists/${list.id}$`))
  expect((await o.call('GET', `${sp}/pages/${plan.id}`)).title).toBe('Plan')
  await o.dispose()
})
