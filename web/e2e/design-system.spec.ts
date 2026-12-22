// The design system's catalogue (Administration, Design system;
// docs/design-system.md): every shared component drawn, in light and dark,
// with its menu, dialog and toast open, at the size of the project it runs
// in (desktop, phone, and the iPhone in WebKit). The pictures are the
// review of a change to the tokens or the components; the checks are that
// each group is there, nothing sticks out sideways, every colour token has
// a value in both schemes, and axe finds nothing serious (contrast among
// it) in the components in either scheme.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { audit } from './a11y'
import { adminPassword, signIn, signedIn } from './helpers'

// settle waits for every running transition and one-off animation to end
// (the spinner and the placeholder's shimmer loop, and are left alone).
const settle = (page: Page) => page.evaluate(() => Promise.all(document.getAnimations()
  .filter((a) => a.effect?.getComputedTiming().iterations !== Infinity).map((a) => a.finished.catch(() => {})))).then(() => {})

async function picture(page: Page, info: TestInfo, name: string) {
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    await settle(page)
    await page.screenshot({ path: `screenshots/${info.project.name}/design-${name}-${scheme}.png`, fullPage: name === 'catalogue' })
  }
  await page.emulateMedia({ colorScheme: 'light' })
}

test('the catalogue draws every shared component', async ({ page }, info) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/design')
  for (const group of ['Colour', 'Type', 'Corners and elevation', 'Buttons', 'Fields', 'Choices', 'Tabs', 'Badges, avatars, chips', 'Menus, dialogs, toasts', 'Tooltips', 'Settings pages', 'Lists and cards']) {
    await expect(page.getByRole('region', { name: group })).toBeVisible()
  }
  // The outline tree is loaded apart: audited only once it is drawn.
  await expect(page.getByRole('region', { name: 'Outline tree' }).getByRole('tree', { name: 'Contents' })).toBeVisible()
  // Every colour token resolves to a colour in both schemes.
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    // The buttons' colours fade (--duration-faster): measured mid-fade,
    // WebKit's dark buttons read as their light ones.
    await settle(page)
    const empty = await page.locator('.ds-swatch code').evaluateAll((els) => els.map((e) => e.textContent!).filter((t) => !getComputedStyle(document.documentElement).getPropertyValue(t).trim()))
    expect(empty, `${scheme}: tokens without a value`).toEqual([])
    const r = await audit(page, info, `design-${scheme}`, [], '.ds')
    expect(r.fresh, `${scheme}: serious accessibility findings`).toEqual([])
  }
  // No sideways scroll at any width.
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  await picture(page, info, 'catalogue')

  await page.getByRole('button', { name: 'Open menu' }).click()
  await expect(page.getByRole('menu')).toBeVisible()
  await picture(page, info, 'menu')
  await page.keyboard.press('Escape')

  await page.getByRole('button', { name: 'Open dialog' }).click()
  await expect(page.getByRole('dialog', { name: 'Rename' })).toBeVisible()
  await picture(page, info, 'dialog')
  await page.getByRole('button', { name: 'Cancel' }).click()

  await page.getByRole('button', { name: 'Show toast' }).click()
  await expect(page.getByText('Moved to Trash')).toBeVisible()
  await picture(page, info, 'toast')
})
