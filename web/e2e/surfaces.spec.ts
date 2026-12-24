// Solid surfaces on every main screen (AGENTS.md, "Surfaces"): at both
// widths, light and dark, with Hearth's blue and with another primary
// colour, every navigation column, sidebar, panel, dialog, menu, popover
// and card must stand on an opaque neutral colour (e2e/surfaces.ts). The
// signed-in page itself is plain: the theme's gradient is the signed-out
// pages' alone.
import { readFileSync } from 'node:fs'
import { test, type Page } from '@playwright/test'
import { api, makeUser, openNew, password, shot, signIn, signedIn, unique } from './helpers'
import { expectSolidSurfaces } from './surfaces'

const pdf = readFileSync(new URL('./fixtures/doc.pdf', import.meta.url))

// Each screen and what to open on it so its surfaces show: the
// navigation (on a phone it is behind the toggle), a sidebar, a menu.
type Step = { name: string; go: (page: Page) => Promise<void> }
// The screen's frame, then its navigation (behind the toggle on a phone).
// A screen may have no navigation (Mail before a mailbox is added, an app
// this server does not run): its frame is checked all the same.
const openNav = async (page: Page) => {
  await page.locator('.app-frame').first().waitFor()
  await page.waitForLoadState('networkidle', { timeout: 5_000 }).catch(() => {})
  const t = page.getByRole('button', { name: 'Open navigation' })
  if (await t.isVisible()) await t.click()
}
const screen = (name: string, path: string): Step => ({ name, go: async (page) => { await page.goto(path); await openNav(page) } })
const steps: Step[] = [
  { name: 'home', go: async (page) => { await page.goto('/'); await page.locator('[data-surface="card"]').first().waitFor() } },
  // The header's launcher, Files' New menu, the notifications list and
  // the account card (the header itself is a data-surface too, on every step).
  { name: 'launcher', go: async (page) => { await page.goto('/'); await page.getByRole('button', { name: 'Apps', exact: true }).click(); await page.locator('.popover.launcher').waitFor() } },
  { name: 'files-new-menu', go: async (page) => { await page.goto('/files'); await openNew(page) } },
  { name: 'notifications', go: async (page) => { await page.goto('/files'); await page.getByRole('button', { name: /^Notifications/ }).click(); await page.locator('.popover.notes').waitFor() } },
  { name: 'account-menu', go: async (page) => { await page.goto('/files'); await page.getByRole('button', { name: 'Account menu' }).click(); await page.locator('.popover.account').waitFor() } },
  screen('files', '/files'),
  { name: 'files-sharing', go: async (page) => {
    await page.goto('/files')
    // The row menu, as a phone has no share button on the row.
    await page.getByRole('button', { name: 'Actions for Sample.pdf' }).click()
    await page.getByRole('menuitem', { name: 'Details' }).click()
    await page.getByRole('complementary', { name: 'Details' }).getByRole('region', { name: 'Sharing' }).waitFor()
  } },
  { name: 'files-row-menu', go: async (page) => { await page.goto('/files'); await page.getByRole('button', { name: 'Actions for Sample.pdf' }).click(); await page.locator('[data-surface="menu"]').waitFor() } },
  { name: 'files-dialog', go: async (page) => {
    await page.goto('/files')
    await page.getByRole('button', { name: 'Actions for Sample.pdf' }).click()
    await page.getByRole('menuitem', { name: 'Rename' }).click()
    await page.locator('dialog[open]').waitFor()
  } },
  // The Copilot's panel, where the server has a model.
  { name: 'copilot-panel', go: async (page) => {
    await page.goto('/files')
    await openNav(page)
    const b = page.getByRole('button', { name: 'Copilot', exact: true })
    if (await b.isVisible()) { await b.click(); await page.locator('[data-surface="panel"]').waitFor() }
  } },
  screen('pdf', '/pdf'),
  screen('notes', '/notes'),
  screen('deck', '/deck'),
  screen('spaces', '/spaces'),
  screen('photos', '/photos'),
  screen('references', '/references'),
  screen('mail', '/mail'),
  screen('calendar', '/calendar'),
  screen('meetings', '/meetings'),
  screen('interviews', '/meetings/interviews'),
  screen('contacts', '/contacts'),
  screen('tasks', '/tasks'),
  screen('passwords', '/passwords'),
  screen('settings', '/settings'),
  // A page of grouped cards on the page's grey (ui/settings.tsx).
  screen('settings security', '/settings/security'),
  screen('admin', '/admin'),
  screen('admin security', '/admin/security'),
]

for (const primary of ['instance', '#c2410c']) {
  for (const theme of ['light', 'dark'] as const) {
    test(`surfaces are solid: ${primary === 'instance' ? 'blue' : 'orange'}, ${theme}`, async ({ page, baseURL }, info) => {
      test.setTimeout(180_000)
      const name = unique(info, 'surf')
      // An admin, so Administration's navigation is among the screens.
      await makeUser(baseURL!, name, { isAdmin: true })
      const a = await api(baseURL!, name, password)
      await a.call('PUT', '/me/theming', { theme: 'system', dyslexiaFont: false, primary, background: 'instance', apps: { custom: false, order: [], hidden: [] } })
      await a.call('PUT', '/files/content?path=%2FSample.pdf', pdf)
      await a.dispose()
      await page.emulateMedia({ colorScheme: theme })
      await signIn(page, name, password)
      await signedIn(page)
      for (const s of steps) {
        await s.go(page)
        await page.waitForLoadState('networkidle', { timeout: 5_000 }).catch(() => {})
        if (theme === 'light' && primary !== 'instance') await shot(page, info, `surfaces-${s.name}`)
        await expectSolidSurfaces(page, `${s.name} (${theme}, ${primary})`)
        await page.keyboard.press('Escape')
      }
    })
  }
}
