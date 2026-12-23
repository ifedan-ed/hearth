// Theming: the admins' name, slogan, colour and images,
// each person's Appearance, and the sync apps' capabilities. The
// tests share one server, so each puts the defaults back at its end.
import { expect, test, type Page } from '@playwright/test'
import { join } from 'node:path'
import { adminPassword, gotoSettings, isPhone, makeUser, nav, openUserMenu, password, shot, signIn, signedIn, signOut, unique } from './helpers'

const fx = (name: string) => join(import.meta.dirname, 'fixtures', name)
// The primary colour in use, as the page resolves it. (The header no
// longer carries it: it is an accent, read here from the theme's token.)
const primaryColour = (page: Page) => page.evaluate(() => {
  const probe = document.body.appendChild(document.createElement('span'))
  probe.style.color = 'var(--brand)'
  const c = getComputedStyle(probe).color
  probe.remove()
  return c
})

test('admins theme the instance', async ({ page }, info) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  // The default theme needs no stylesheet of its own.
  await expect(page.locator('link[rel="stylesheet"][href^="/api/v1/theming/"]')).toHaveCount(0)
  expect(await primaryColour(page)).toBe('rgb(0, 130, 201)')

  await (await openUserMenu(page)).getByRole('link', { name: 'Administration' }).click()
  await (await nav(page, 'Administration')).getByRole('link', { name: 'Theming' }).click()
  await expect(page.getByRole('heading', { name: 'Theming', level: 1 })).toBeVisible()
  // The values in use are shown, Hearth's defaults included.
  await expect(page.getByLabel('Name')).toHaveValue('Hearth')
  await expect(page.getByLabel('Primary colour')).toHaveValue('#0082c9')
  await shot(page, info, '48-admin-theming')

  await page.getByLabel('Name').fill('Taylor Cloud')
  await page.getByLabel('Slogan').fill('Our files')
  await page.getByLabel('Primary colour').fill('#2e7d32')
  await page.getByLabel('Privacy policy link').fill('https://example.org/privacy')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  // The page takes the new colour at once, and keeps it after a reload.
  await expect.poll(() => primaryColour(page)).toBe('rgb(46, 125, 50)')
  await page.reload()
  expect(await primaryColour(page)).toBe('rgb(46, 125, 50)')
  // (A phone's header shows one name at a time, the open app's: the
  // instance's is on the dashboard.)
  if (isPhone(info)) await page.goto('/')
  await expect(page.getByRole('link', { name: 'Taylor Cloud home' })).toBeVisible()
  if (isPhone(info)) {
    await page.goto('/admin/theming')
    await expect(page.getByLabel('Name')).toHaveValue('Taylor Cloud')
  }

  // A logo replaces the name in the header.
  await page.getByLabel('Upload logo').setInputFiles(fx('photo.png'))
  await expect(page.getByRole('button', { name: 'Remove logo' })).toBeVisible()
  await page.reload()
  if (isPhone(info)) await page.goto('/')
  await expect(page.getByRole('link', { name: 'Taylor Cloud home' }).locator('img')).toBeVisible()
  const logo = await page.getByRole('link', { name: 'Taylor Cloud home' }).locator('img').getAttribute('src')
  const img = await page.request.get(logo!)
  expect(img.headers()['cache-control']).toContain('immutable')
  expect(img.headers()['content-security-policy']).toContain('sandbox')
  if (isPhone(info)) {
    await page.goto('/admin/theming')
    await expect(page.getByRole('button', { name: 'Remove logo' })).toBeVisible()
  }
  await shot(page, info, '49-admin-theming-changed')

  // An SVG logo with only a viewBox (no size of its own) is drawn at the
  // header's height too, never 0 wide.
  if (isPhone(info)) await page.goto('/admin/theming')
  await page.getByLabel('Upload logo').setInputFiles(join(import.meta.dirname, '..', 'public', 'favicon.svg'))
  await page.reload()
  if (isPhone(info)) await page.goto('/')
  const svgLogo = page.getByRole('link', { name: 'Taylor Cloud home' }).locator('img')
  await expect(svgLogo).toHaveAttribute('src', /theming\/images\/logo/)
  await expect.poll(async () => (await svgLogo.boundingBox())?.width ?? 0).toBeGreaterThan(20)
  expect((await svgLogo.boundingBox())!.height).toBeGreaterThan(20)
  await shot(page, info, '49b-svg-logo')
  if (isPhone(info)) await page.goto('/admin/theming')

  // The sync apps read the same values.
  const caps = await (await page.request.get('/ocs/v1.php/cloud/capabilities?format=json', { headers: { 'OCS-APIRequest': 'true' } })).json()
  const t = caps.ocs.data.capabilities.theming
  expect(t.name).toBe('Taylor Cloud')
  expect(t.color).toBe('#2e7d32')
  expect(t['color-element']).toMatch(/^#[0-9a-f]{6}$/)
  expect(t.logo).toContain('/api/v1/theming/images/logo?v=')

  // A background photo, for the sign-in page below.
  await page.getByLabel('Upload background image').setInputFiles(fx('sunset.png'))
  await expect(page.getByRole('button', { name: 'Remove background image' })).toBeVisible()
  await page.getByRole('radio', { name: 'Background image' }).check()
  await page.getByRole('button', { name: 'Save' }).click()
  await expect.poll(() => page.evaluate(() => getComputedStyle(document.documentElement).getPropertyValue('--page'))).toContain('/theming/images/background')

  // Signed out: the sign-in page in the instance's colours, with its logo,
  // slogan and privacy link.
  await signOut(page)
  await expect(page.locator('.sx-lockup').getByRole('img', { name: 'Taylor Cloud' })).toBeVisible()
  await expect(page.locator('.sx-mark')).toHaveCount(0)
  await expect(page.getByText('Our files')).toBeVisible()
  await expect(page.getByRole('link', { name: 'Privacy' })).toHaveAttribute('href', 'https://example.org/privacy')
  const photo = page.locator('.sx-picture')
  await expect(photo).toHaveAttribute('data-state', /^(cached|loaded)$/)
  await expect(photo).toHaveCSS('opacity', '1')
  await shot(page, info, '03-sign-in-themed')
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.waitForTimeout(400) // colours change over 150 ms
  await shot(page, info, '03-sign-in-themed-dark')
  await page.emulateMedia({ colorScheme: 'light' })

  // The photo never holds the form back: while it is still on its way the
  // page stands on the background's colour and the form takes typing; the
  // photo comes in when it arrives.
  let arrive!: () => void
  const onItsWay = new Promise<void>((r) => { arrive = r })
  await page.route('**/api/v1/theming/images/background**', async (route) => { await onItsWay; await route.continue() })
  // (The window's load event waits for the photo; the page does not.)
  await page.reload({ waitUntil: 'domcontentloaded' })
  await expect(page.getByLabel('Username or email')).toBeFocused()
  await page.getByLabel('Username or email').fill('typed while loading')
  await expect(photo).toHaveAttribute('data-state', 'loading')
  await expect(photo).toHaveCSS('opacity', '0')
  expect(await page.evaluate(() => getComputedStyle(document.body).backgroundImage)).not.toContain('url(')
  await shot(page, info, '03-sign-in-themed-loading')
  arrive()
  await expect(photo).toHaveAttribute('data-state', 'loaded')
  await expect(photo).toHaveCSS('opacity', '1')
  await expect(page.getByLabel('Username or email')).toHaveValue('typed while loading')
  await page.unroute('**/api/v1/theming/images/background**')

  // Back to the defaults.
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/theming')
  await page.getByRole('button', { name: 'Remove logo' }).click()
  await page.getByRole('button', { name: 'Remove background image' }).click()
  await expect(page.getByRole('button', { name: 'Remove background image' })).toHaveCount(0)
  await page.getByRole('radio', { name: "The design's own" }).check()
  await page.getByLabel('Name').fill('Hearth')
  await page.getByLabel('Slogan').fill('')
  await page.getByRole('button', { name: 'Reset to #0082c9' }).first().click()
  await page.getByLabel('Privacy policy link').fill('')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect.poll(() => primaryColour(page)).toBe('rgb(0, 130, 201)')
  await expect(page.locator('link[rel="stylesheet"][href^="/api/v1/theming/"]')).toHaveCount(0)
})

test('everyone chooses their own appearance', async ({ page, baseURL }, info) => {
  const name = unique(info, 'ap')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await gotoSettings(page, 'Appearance')
  await page.getByRole('radio', { name: 'Dark high contrast' }).check()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark-contrast')
  await page.getByRole('checkbox', { name: 'Dyslexia font' }).check()
  await expect(page.locator('html')).toHaveAttribute('data-font', 'dyslexia')
  await page.getByLabel('Primary colour').fill('#6a1b9a')
  await expect.poll(() => primaryColour(page)).toBe('rgb(106, 27, 154)')
  await shot(page, info, '17-appearance')
  // All of it comes with the page.
  await page.reload()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark-contrast')
  await expect(page.locator('html')).toHaveAttribute('data-font', 'dyslexia')
  expect(await primaryColour(page)).toBe('rgb(106, 27, 154)')
  // Others keep the instance's look.
  const other = await page.context().browser()!.newContext()
  const second = await other.newPage()
  await signIn(second, 'admin', adminPassword())
  await signedIn(second)
  expect(await primaryColour(second)).toBe('rgb(0, 130, 201)')
  await other.close()
})

// The sign-in design: one setting, previewed live as the real page in a
// frame, saved for the signed-out pages.
test('admins choose the sign-in design, with a live preview', async ({ page, baseURL }, info) => {
  const { plain } = await import('./signin-designs')
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/theming')
  const choice = page.getByRole('group', { name: 'Sign-in design' })
  await expect(choice.getByRole('radio', { name: 'Split', exact: true })).toBeChecked()
  // The preview is the real page: the design's own frame, with the
  // instance's name, drawn inside a frame of its own and taking no focus.
  const frame = page.frameLocator('iframe[title="Sign-in page preview"]')
  await expect(frame.locator('.sx-split')).toBeVisible()
  await expect(frame.getByRole('heading', { level: 1, name: 'Sign in' })).toBeVisible()
  await expect(frame.locator('.sx-wordmark')).toHaveText('Hearth')
  expect(await frame.locator('.sx-split').evaluate((el) => el.closest('[inert]') !== null)).toBe(true)
  await shot(page, info, '48-admin-theming-signin-split')
  // Choosing another shows it at once, before saving.
  // The background's setting says where the design puts it.
  await expect(page.getByRole('group', { name: 'Background beside the form' })).toBeVisible()
  for (const [label, cls, where] of [['Card', '.sx-card', 'Background behind the card'], ['Photo', '.sx-photo', 'Background in place of the photo']] as const) {
    await choice.getByRole('radio', { name: label, exact: true }).check()
    await expect(page.getByRole('group', { name: where })).toBeVisible()
    await expect(frame.locator(cls)).toBeVisible()
    await expect(frame.locator('.sx-split')).toHaveCount(0)
    await page.locator('.signin-preview').scrollIntoViewIfNeeded()
    await shot(page, info, `48-admin-theming-signin-${label.toLowerCase()}`)
  }
  // The phone's size: the frame is a phone's width, so the page lays
  // itself out as on a phone (the photo design's sheet spans it).
  await page.getByRole('tab', { name: 'Phone' }).click()
  await expect.poll(() => frame.locator('.sx-photo-card').evaluate((el) => Math.round(el.getBoundingClientRect().width))).toBe(390)
  await shot(page, info, '48-admin-theming-signin-photo-phone')
  expect(await page.evaluate(() => document.activeElement?.closest('iframe, .sx'))).toBeNull()

  // Saved, it is the signed-out page.
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  try {
    await signOut(page)
    await expect(page.locator('.sx-photo')).toBeVisible()
  } finally {
    await plain(baseURL!)
  }
})
