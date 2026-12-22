// Before and after pictures of the main screens for a change to the
// design system (docs/design-system.md): light and dark, at the size of
// the project it runs in (desktop 1440x900, phone 390x844, the iPhone in
// WebKit with E2E_WEBKIT=1). Only when DESIGN_SHOTS names the set
// (before, after, or a step's name); the pictures go to
// screenshots/design-shots/<set> (the test runner brings web/screenshots back).
//
//   DESIGN_SHOTS=before npx playwright test design-shots --project=desktop --project=phone
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { mkdirSync } from 'node:fs'
import { adminPassword, password, signIn, signedIn } from './helpers'
import { filesPerson, mailPerson } from './selection-setup'

const set = process.env.DESIGN_SHOTS ?? ''
test.skip(!set, 'DESIGN_SHOTS not set')
const dir = `screenshots/design-shots/${set}`

/** One picture per colour scheme of the screen as it is now. */
async function snap(page: Page, info: TestInfo, name: string) {
  mkdirSync(dir, { recursive: true })
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    await page.waitForLoadState('networkidle', { timeout: 5_000 }).catch(() => {})
    await page.waitForTimeout(250)
    await page.screenshot({ path: `${dir}/${name}-${info.project.name}-${scheme}.png` })
  }
  await page.emulateMedia({ colorScheme: 'light' })
}

const login = async (page: Page, name: string, pw = password) => {
  await signIn(page, name, pw)
  await signedIn(page)
}

test('files, home and the shell', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const name = await filesPerson(baseURL!, info)
  await login(page, name)
  await snap(page, info, 'home')
  await page.goto('/files/all/Work')
  await expect(page.getByText('report-01.txt')).toBeVisible()
  await snap(page, info, 'files')
  await page.getByText('report-01.txt').click({ button: 'right' })
  await snap(page, info, 'files-menu')
  await page.keyboard.press('Escape')
  for (const [route, shot] of [['/calendar', 'calendar'], ['/contacts', 'contacts'], ['/tasks', 'tasks'], ['/settings', 'settings'], ['/copilot', 'copilot'], ['/passwords', 'passwords'], ['/notes', 'notes'], ['/deck', 'deck']] as const) {
    await page.goto(route)
    await page.waitForTimeout(500)
    await snap(page, info, shot)
  }
})

test('mail', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const { name, tag } = await mailPerson(baseURL!, info)
  await login(page, name)
  await page.goto('/mail')
  await expect(page.getByRole('option').filter({ hasText: `Selection ${tag} 8` })).toBeVisible({ timeout: 30_000 })
  await snap(page, info, 'mail')
})

test('administration', async ({ page }, info) => {
  await login(page, 'admin', adminPassword())
  await page.goto('/admin')
  await page.waitForTimeout(500)
  await snap(page, info, 'admin')
})

// Settings and Administration (docs/design.md, "Settings and admin
// pages"): the pages most people open, as an admin so both lists show.
test('settings and administration', async ({ page }, info) => {
  test.setTimeout(240_000)
  await login(page, 'admin', adminPassword())
  for (const path of ['/settings/profile', '/settings/security', '/settings/appearance', '/settings/sessions', '/settings/meetings',
    '/admin/users', '/admin/system', '/admin/security', '/admin/office', '/admin/theming', '/admin/digest', '/admin/design']) {
    await page.goto(path)
    await page.waitForTimeout(800)
    await snap(page, info, path.slice(1).replace('/', '-'))
  }
})
