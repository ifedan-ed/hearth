// A list opened while the network is away says so, and comes by itself
// when it is back: Files' Recent and Favourites, Deck's Upcoming cards.
import { expect, test } from '@playwright/test'
import { api, makeUser, password, signIn, signedIn, unique } from './helpers'

test('lists opened without a network come when it is back', async ({ page, context, baseURL }, info) => {
  const name = unique(info, 'net')
  await makeUser(baseURL!, name)
  const a = await api(baseURL!, name, password)
  await a.call('POST', '/deck/boards', { title: 'Garden', color: '#31CC7C' })
  await a.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  for (const [at, asked, there] of [
    ['/files/favourites', '**/api/v1/files/favourites', 'No favourites'],
    ['/files/recent', '**/api/v1/files/recent*', ''],
    ['/deck/upcoming', '**/api/v1/deck/upcoming*', 'No upcoming cards'],
  ]) {
    await page.route(asked, (r) => r.abort())
    await page.goto(at)
    await expect(page.getByRole('alert')).toBeVisible()
    await page.unroute(asked)
    await context.setOffline(true)
    await context.setOffline(false)
    await expect(page.getByRole('alert')).toHaveCount(0)
    if (there) await expect(page.getByText(there)).toBeVisible()
  }
})
