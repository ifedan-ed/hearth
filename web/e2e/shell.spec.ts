// The header: the launcher and its New menu, menus that close
// on a press outside, grouped search, the theme kept with the account, the
// phone's navigation; and dark mode on screens.
import { expect, test } from '@playwright/test'
import { adminPassword, isPhone, makeUser, openUserMenu, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

test('search, theme and navigation', async ({ page, baseURL }, info) => {
  const name = unique(info, 'sh')
  await makeUser(baseURL!, name, { displayName: 'Shelly Shell' })
  await signIn(page, name, password)
  await signedIn(page)

  // The header: the launcher's button, the instance's name, search and
  // the right-hand buttons; no row of apps. The apps are in the launcher,
  // with the Create row.
  const bar = page.locator('.topbar')
  await expect(bar.getByRole('link', { name: 'Hearth home' })).toBeVisible()
  await expect(page.getByRole('navigation', { name: 'Apps', exact: true })).toHaveCount(0)
  // The Copilot's button stays in the header (its panel) though the
  // Copilot is an app in the launcher too (launcher.spec.ts).
  if (await page.evaluate(() => JSON.parse(document.getElementById('boot')!.textContent!).copilot)) await expect(bar.getByRole('button', { name: 'Copilot', exact: true })).toBeVisible()
  // No colour of its own: the header has the page's.
  expect(await bar.evaluate((el) => getComputedStyle(el).backgroundColor === getComputedStyle(document.body).backgroundColor)).toBe(true)
  await bar.screenshot({ path: `screenshots/${info.project.name}/11-header.png` })
  await page.getByRole('button', { name: 'Apps', exact: true }).click()
  const menu = page.getByRole('navigation', { name: 'All apps' })
  await expect(menu.getByRole('link', { name: 'Contacts' })).toBeVisible()
  await expect(menu.getByRole('link', { name: 'Tasks' })).toBeVisible()
  await shot(page, info, '11-apps-launcher')
  // Nothing that can be made is offered in the launcher; Escape closes it.
  await expect(page.locator('.launcher').getByRole('button', { name: 'New', exact: true })).toHaveCount(0)
  await page.keyboard.press('Escape')
  await expect(menu).toBeHidden()

  if (isPhone(info)) await page.getByRole('button', { name: 'Search' }).click()
  await page.getByRole('combobox', { name: 'Search' }).fill('pass')
  await expect(page.getByRole('option', { name: /App passwords/ })).toBeVisible()
  // Results are grouped under what they are.
  await expect(page.getByRole('listbox', { name: 'Search results' }).getByRole('group', { name: 'Settings' })).toBeVisible()
  await shot(page, info, '12-search')
  await page.getByRole('option', { name: /App passwords/ }).click()
  await expect(page.getByRole('heading', { name: 'App passwords', level: 1 })).toBeVisible()

  // On a phone the navigation is an overlay: the toggle opens it, a pick
  // closes it.
  if (isPhone(info)) {
    const settingsNav = page.getByRole('navigation', { name: 'Settings', exact: true })
    await expect(settingsNav).toBeHidden()
    await page.getByRole('button', { name: 'Open navigation' }).click()
    await expect(settingsNav).toBeVisible()
    await shot(page, info, '16-navigation-open')
    await settingsNav.getByRole('link', { name: 'Sessions' }).click()
    await expect(settingsNav).toBeHidden()
    await expect(page.getByRole('heading', { name: 'Sessions', level: 1 })).toBeVisible()
  }

  // Dark mode, kept with the account (the server sends it with the page,
  // on any device).
  // The account card is a small dialog: the focus moves into it, Tab
  // walks its links and buttons, and Escape hands the focus back.
  const card = await openUserMenu(page)
  await expect(card.getByRole('link', { name: 'Manage account' })).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('button', { name: 'Account menu' })).toBeFocused()
  await openUserMenu(page)
  // The switch shows the theme at once and saves it in the background
  // (lib/theme.ts: the settings read, then written): wait for the write,
  // or the navigation below can cut it off and the page comes back in
  // the old theme (failed so on GitHub's runners).
  const saved = page.waitForResponse((r) => r.url().endsWith('/api/v1/me/theming') && r.request().method() === 'PUT')
  await page.getByRole('button', { name: 'Dark' }).click()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  expect((await saved).ok()).toBe(true)
  await page.keyboard.press('Escape')
  await page.goto('/')
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  await shot(page, info, '13-home-dark')
  const other = await page.context().browser()!.newContext()
  const second = await other.newPage()
  await signIn(second, name, password)
  await signedIn(second)
  await expect(second.locator('html')).toHaveAttribute('data-theme', 'dark')
  await other.close()
  await page.goto('/settings/security')
  await shot(page, info, '14-settings-dark')
  await page.goto('/teams')
  await shot(page, info, '15-teams-dark')
  await openUserMenu(page)
  await page.getByRole('button', { name: 'System' }).click()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'system')
})

// The top bar's menus close on a press on the page itself (the file list
// here, where Maintainer found them staying open) and on Escape, which puts
// the focus back on the menu's button.
test('top bar menus close on a press outside and on Escape', async ({ page, baseURL }, info) => {
  const name = unique(info, 'mn')
  await makeUser(baseURL!, name, { displayName: 'Menu Mover' })
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/files')
  await expect(page.getByText('Empty folder')).toBeVisible()
  // A point at the window's right edge near the bottom: on the empty
  // Files screen, not the top bar or the navigation, and clear of every
  // menu, which hang from the top bar inside the window's margin.
  const vp = page.viewportSize()!
  const at = { x: vp.width - 4, y: vp.height - 40 }
  const onScreen = () => page.evaluate(({ x, y }) => {
    const el = document.elementFromPoint(x, y)
    return !!el && !el.closest('.topbar') && !!el.closest('.shell')
  }, at)
  expect(await onScreen()).toBe(true)
  const menus = [
    { button: page.getByRole('button', { name: 'Apps', exact: true }), popover: page.getByRole('navigation', { name: 'All apps' }) },
    { button: page.getByRole('button', { name: /^Notifications/ }), popover: page.getByRole('dialog', { name: 'Notifications' }) },
    { button: page.getByRole('button', { name: 'Account menu' }), popover: page.getByRole('dialog', { name: 'Account' }) },
  ]
  for (const m of menus) {
    await m.button.click()
    await expect(m.popover).toBeVisible()
    await expect(m.button).toHaveAttribute('aria-expanded', 'true')
    if (isPhone(info) && m === menus[0]) {
      // The launcher is the whole screen on a phone: nothing outside it
      // to press; its own Close button closes it.
      await page.getByRole('button', { name: 'Close' }).click()
    } else {
      expect(await onScreen()).toBe(true)
      await page.mouse.click(at.x, at.y)
    }
    await expect(m.popover).toBeHidden()
    await expect(m.button).toHaveAttribute('aria-expanded', 'false')
    await m.button.click()
    await expect(m.popover).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(m.popover).toBeHidden()
    await expect(m.button).toBeFocused()
  }
})

test('sign-in screen in dark mode', async ({ page }, info) => {
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.goto('/')
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible()
  await shot(page, info, '04-sign-in-dark')
})

// Every screen works under the strict policy (no inline script, no eval,
// Trusted Types required): nothing is refused.
test('no policy violations on any screen', async ({ page }) => {
  const seen = watchPolicy(page)
  await page.goto('/')
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  for (const p of ['/teams', '/mail', '/mail/settings', '/mail/settings/add', '/contacts', '/contacts/new', '/contacts/duplicates', '/tasks', '/settings/profile', '/settings/security', '/settings/app-passwords', '/settings/sessions',
    '/settings/storage', '/settings/appearance', '/admin/theming', '/admin/users', '/admin/groups', '/admin/spaces', '/admin/storage', '/admin/jobs', '/admin/audit']) {
    await page.goto(p)
    await page.waitForLoadState('networkidle')
  }
  await openUserMenu(page)
  expect(seen).toEqual([])
})

// A phone held sideways, or a short one, has less height than the launcher
// needs once there are many apps: it must end inside the window and
// scroll within itself, so its last entry can always be reached.
test('the launcher scrolls inside a short window', async ({ page, baseURL }, info) => {
  const name = unique(info, 'menu')
  await makeUser(baseURL!, name)
  await page.goto('/')
  await signIn(page, name, password)
  await signedIn(page)
  for (const [width, height] of [[390, 568], [667, 375]] as const) {
    await page.setViewportSize({ width, height })
    await page.getByRole('button', { name: 'Apps', exact: true }).click()
    const pop = page.locator('.launcher')
    await expect(pop).toBeVisible()
    await page.getByRole('navigation', { name: 'All apps' }).getByRole('button', { name: 'All apps' }).click()
    const fit = await pop.evaluate((el) => {
      const r = el.getBoundingClientRect(), body = el.querySelector('.launcher-body')!
      return { bottom: r.bottom, window: window.innerHeight, scrolls: body.scrollHeight > body.clientHeight }
    })
    expect(fit.bottom).toBeLessThanOrEqual(fit.window)
    expect(fit.scrolls).toBe(true)
    // The last entry is reached by scrolling the launcher, not the page.
    const last = pop.locator('.launcher-files a, .launcher-tile').last()
    await last.scrollIntoViewIfNeeded()
    await expect(last).toBeInViewport({ ratio: 1 })
    expect(await page.evaluate(() => window.scrollY)).toBe(0)
    await page.screenshot({ path: `screenshots/${info.project.name}/11-apps-launcher-short-${width}x${height}.png` })
    await page.keyboard.press('Escape')
    await expect(pop).toBeHidden()
  }
})
