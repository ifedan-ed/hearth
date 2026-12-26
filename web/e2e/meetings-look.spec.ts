// Meetings as people see it: both lists, one meeting opened, and the empty
// page, in light and dark, with sample answers from the test (what the
// server gives is meetings.spec and internal/httpapi TestMeetingsPage). Holds
// the layout: nothing sticks out, nothing scrolls sideways, every action is
// a finger's size on a phone. Screenshots meetings-*.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { audit, type Known } from './a11y'
import { atRest, expectInside, isPhone, makeUser, password, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'
import { coming, past, showSamples } from './meetings-sample'

test.use({ locale: 'en-GB', timezoneId: 'Europe/London' })

// The suite's own avatars (ui/ui.tsx) are too light in some colours for the
// letters on them; hidden from readers, and the name stands beside each.
const known: Known[] = [{ rule: 'color-contrast', target: /\.avatar/, reason: 'the shared avatar, beside its name' }]

async function open(page: Page, info: TestInfo, baseURL: string, lists: { coming: object[]; past: object[] }) {
  const who = unique(info, 'mt')
  await makeUser(baseURL, who, { displayName: 'Alex Morgan' })
  await signIn(page, who, password)
  await signedIn(page)
  await showSamples(page, lists)
}

async function tidy(page: Page, info: TestInfo) {
  for (const card of await page.locator('.mtg .card').all()) await expectInside(card)
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)
  if (isPhone(info)) for (const b of await page.locator('.mtg .btn').all()) expect((await b.boundingBox())!.height).toBeGreaterThanOrEqual(43.5)
  await atRest(page)
  expect((await audit(page, info, 'meetings', known, '.mtg')).fresh).toEqual([])
}

test('coming, past and one meeting, in light and dark', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  await open(page, info, baseURL!, { coming, past })
  await page.goto('/meetings')
  await expect(page.locator('.mtg-row')).toHaveCount(coming.length)
  await expect(page.locator('.mtg-group > h2').first()).toHaveText('Now')
  await expect(page.getByRole('link', { name: 'Join Garden project: weekly catch-up' })).toBeVisible()
  await expect(page.getByRole('link', { name: 'Start Kitchen plans with Sam' })).toHaveAttribute('href', new RegExp('/join/a+$'))
  await expect(page.getByRole('link', { name: 'Join Book club' })).toHaveAttribute('href', 'https://meet.example.net/book-club')
  await shotThemes(page, info, 'meetings-1-coming')
  await tidy(page, info)

  // Delete, on a line: what it can mean for that one.
  for (const [title, name, ways] of [
    ['Book club', 'meetings-6-delete', ['Remove from Meetings', 'Delete from Calendar too']],
    ['Kitchen plans with Sam', 'meetings-7-cancel', ['Cancel meeting', 'Delete from Calendar too']],
    ['Annual general meeting', 'meetings-8-invited', ['Remove from Meetings']],
  ] as const) {
    await page.getByRole('button', { name: `Delete ${title}`, exact: true }).click()
    const dialog = page.getByRole('dialog', { name: 'Delete' })
    await expect(dialog.locator('.scope-choices').getByRole('button')).toHaveCount(ways.length)
    for (const way of ways) await expect(dialog.getByRole('button', { name: way })).toBeVisible()
    await shotThemes(page, info, name)
    await tidy(page, info)
    await dialog.getByRole('button', { name: 'Close' }).click()
    await expect(dialog).toBeHidden()
  }

  await page.getByRole('navigation', { name: 'Meetings' }).getByRole('link', { name: 'Past' }).click()
  await expect(page.locator('.mtg-row')).toHaveCount(past.length)
  await expect(page.locator('.mtg-group > h2')).toHaveText(['January 2027', 'December 2026'])
  await shotThemes(page, info, 'meetings-2-past')
  await expect(page.locator('.mtg-row').nth(1)).toContainText('4 joined')
  await tidy(page, info)

  await page.getByRole('link', { name: 'Extension: first look at the drawings', exact: true }).click()
  // Beside the list on a computer, in its place on a phone.
  await expect(page).toHaveURL(/\/meetings\/past\/m\d+$/)
  await expect(page.getByRole('heading', { level: isPhone(info) ? 1 : 2, name: 'Extension: first look at the drawings' })).toBeVisible()
  await expect(page.locator('.mtg-row')).toHaveCount(isPhone(info) ? 0 : past.length)
  if (!isPhone(info)) await expect(page.locator('.mtg-row [aria-current]')).toHaveText('Extension: first look at the drawings')
  await expect(page.getByText('Only you')).toBeVisible()
  await shotThemes(page, info, 'meetings-3-one')
  await tidy(page, info)
  expect(policy).toEqual([])
})

test('nothing yet, and meeting now', async ({ page, baseURL }, info) => {
  await open(page, info, baseURL!, { coming: [], past: [] })
  await page.goto('/meetings')
  await expect(page.getByText('No coming meetings')).toBeVisible()
  await shotThemes(page, info, 'meetings-4-empty')
  await tidy(page, info)
  await page.getByRole('button', { name: 'Meet now' }).click()
  await expect(page.getByRole('dialog', { name: 'Meet now' }).getByLabel('Name')).toHaveValue('Alex Morgan’s meeting')
  await shotThemes(page, info, 'meetings-5-start')
})
