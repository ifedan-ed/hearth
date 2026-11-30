// Teams, the live notification it sends, and a guest's limited view.
import { expect, test } from '@playwright/test'
import { api, isPhone, makeUser, openApp, password, shot, signIn, signedIn, unique } from './helpers'

test('teams, live notifications and guests', async ({ page, browser, baseURL }, info) => {
  const owner = unique(info, 'ow')
  const member = unique(info, 'mb')
  const guest = unique(info, 'gu')
  await makeUser(baseURL!, owner, { displayName: 'Olive Owner' })
  await makeUser(baseURL!, member, { displayName: 'Milo Member' })
  // Home lists one's teams in the overview layout only (modules/teams.ts),
  // so the member uses that one.
  const ma = await api(baseURL!, member, password)
  await ma.call('PUT', '/me/theming', { ...(await ma.call('GET', '/me/theming')), homeLayout: 'overview' })
  await ma.dispose()
  await makeUser(baseURL!, guest, { displayName: 'Gus Guest', kind: 'guest' })

  // The member is signed in elsewhere and will hear of the team live.
  const other = await browser.newContext()
  const mp = await other.newPage()
  await signIn(mp, member, password)
  await expect(mp.getByRole('heading', { level: 1, name: 'Overview' })).toBeVisible()

  await signIn(page, owner, password)
  await signedIn(page)
  // The apps sit behind the launcher button.
  await openApp(page, 'Teams')
  await expect(page.getByText('No teams')).toBeVisible()
  await shot(page, info, '50-teams-empty')
  await page.getByRole('button', { name: 'New team' }).click()
  const d = page.getByRole('dialog', { name: 'New team' })
  await d.getByLabel('Name').fill('Book club')
  await d.getByLabel('Description').fill('Monthly reads')
  await shot(page, info, '51-new-team')
  await d.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { name: 'Book club' })).toBeVisible()

  await page.locator('.page-action').getByRole('button', { name: 'Add' }).click()
  const add = page.getByRole('dialog', { name: 'Add to team' })
  await add.getByLabel('Name or username').fill(member)
  await add.getByRole('button', { name: 'Add' }).click()
  await expect(add).toBeHidden()
  // A guest is found by exact username only.
  await page.locator('.page-action').getByRole('button', { name: 'Add' }).click()
  await add.getByLabel('Name or username').fill('Gus')
  await expect(add.locator('li')).toHaveCount(0)
  await add.getByLabel('Name or username').fill(guest)
  await add.getByRole('button', { name: 'Add' }).click()
  await expect(page.locator('.list').getByText('Gus Guest')).toBeVisible()
  await page.getByRole('combobox', { name: `Role of ${member}` }).selectOption('admin')
  await shot(page, info, '52-team')

  // The member's bell lit up without a reload.
  await expect(mp.getByRole('button', { name: /Notifications, 1 unread/ })).toBeVisible()
  // Home's data comes with the page (AGENTS.md, "Home"): the team is
  // listed there on the next load.
  await mp.reload()
  await expect(mp.getByRole('region', { name: 'Teams' }).getByText('Book club')).toBeVisible()
  await mp.getByRole('button', { name: /Notifications/ }).click()
  await expect(mp.getByText('Olive Owner added you to the team Book club')).toBeVisible()
  await shot(mp, info, '53-notifications')
  await mp.getByRole('button', { name: 'Mark all read' }).click()
  await expect(mp.getByRole('button', { name: 'Notifications', exact: true })).toBeVisible()
  await other.close()

  // The guest sees the team, cannot make one, finds no people.
  const gctx = await browser.newContext()
  const gp = await gctx.newPage()
  await signIn(gp, guest, password)
  await signedIn(gp)
  await gp.goto('/teams')
  await expect(gp.getByRole('main').getByText('Book club')).toBeVisible()
  await expect(gp.getByRole('button', { name: 'New team' })).toHaveCount(0)
  await shot(gp, info, '54-guest-teams')
  await gctx.close()
})
