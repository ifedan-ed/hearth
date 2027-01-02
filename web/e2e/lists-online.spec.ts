// A list opened while the network is away says so, and comes by itself
// when it is back: Files' Recent and Favourites, Deck's Upcoming cards.
import { expect, test } from '@playwright/test'
import { api, isPhone, makeUser, password, signIn, signedIn, openApp, unique } from './helpers'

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
    ['/references', '**/api/v1/references/libraries', 'My library'],
    ['/talk', '**/api/v1/talk/rooms?*', 'No chats yet'],
    ['/deck/upcoming', '**/api/v1/deck/upcoming*', 'No upcoming cards'],
  ]) {
    await page.route(asked, (r) => r.abort())
    await page.goto(at)
    await expect(page.getByRole('alert')).toBeVisible()
    await page.unroute(asked)
    await context.setOffline(true)
    await context.setOffline(false)
    await expect(page.getByRole('alert')).toHaveCount(0)
    if (there) await expect(page.getByText(there).last()).toBeVisible()
  }
})

test('Home and Mail, opened without a network from another screen, come when it is back', async ({ page, context, baseURL }, info) => {
  test.skip(isPhone(info), 'the way to Home is another there, the screens are the same')
  const name = unique(info, 'net')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  for (const [app, asked] of [['Home', '**/api/v1/home?*'], ['Mail', '**/api/v1/mail/boot']]) {
    if (app === 'Home' && isPhone(info)) continue // a phone's bar in Files has no link home
    await page.goto('/files/favourites')
    await page.route(asked, (r) => r.abort())
    if (app === 'Mail') await openApp(page, app)
    else await page.locator('a[href="/"]').first().click()
    await expect(page.getByRole('button', { name: 'Try again' })).toBeVisible()
    await page.unroute(asked)
    await context.setOffline(true)
    await context.setOffline(false)
    await expect(page.getByRole('button', { name: 'Try again' })).toHaveCount(0)
  }
})
