// Hearth's native apps show the screens they do not draw themselves yet
// in a web view whose user agent ends with "HearthApp/<version>"
// (lib/inApp.ts). There the page leaves out its own header (the app's bar
// stands in its place), the frame meets the view's edges, and the theme
// follows the device's.
import { expect, test } from '@playwright/test'
import { makeUser, password, shot, signIn, signedIn, unique } from './helpers'

test.use({ userAgent: 'Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Mobile Safari/537.36 HearthApp/1.1.0' })

test('in the native app: no header, the app draws the frame', async ({ page, baseURL }, info) => {
  const name = unique(info, 'na')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/calendar')
  await expect(page.locator('html')).toHaveAttribute('data-app', 'native')
  await expect(page.locator('.topbar')).toHaveCount(0)
  // The screen itself is there, from the top of the view.
  const frame = page.locator('.app-frame').first()
  await expect(frame).toBeVisible()
  expect((await frame.boundingBox())!.y).toBeLessThanOrEqual(1)
  // The device's light or dark, not the account's choice.
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'system')
  await page.emulateMedia({ colorScheme: 'dark' })
  expect(await page.evaluate(() => getComputedStyle(document.body).colorScheme)).toContain('dark')
  await shot(page, info, '90-native-app-calendar')
})
