// Home's dates and times in the person's Hearth time zone (Settings,
// Time zone), as Calendar's (web/src/home/parts.tsx; HomeData.zone):
// with the device in New York and the person's zone Lagos, the Next
// card, To do's Today and Yesterday, the date over the greeting and the
// counted line follow Lagos; with no zone set, the device's. Then the
// Copilot's "what's my day" (internal/copilot/tools/day) answers with
// the same things, cited. Desktop, phone and iPhone (WebKit).
// Screenshots hz0-hz1.
import { expect, test, type Page } from '@playwright/test'
import { api, makeUser, openCopilot, password, sendChat, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

const zone = 'Africa/Lagos'
test.use({ timezoneId: 'America/New_York' })

// person makes an account in the Lagos zone with two events tonight
// (Lagos time), a task due today and one due yesterday (Lagos days).
async function person(baseURL: string, name: string, hearthZone: string) {
  await makeUser(baseURL, name, { displayName: 'Adaeze Okafor' })
  const a = await api(baseURL, name, password)
  await a.call('PUT', '/me/timezone', { timeZone: hearthZone })
  const cols = await a.call('GET', '/pim/collections')
  const cal = (cols.collections as { id: number; kind: string }[]).find((c) => c.kind === 'calendar')!.id
  const today = new Date().toLocaleDateString('sv', { timeZone: zone })
  const yesterday = new Date(Date.now() - 86400_000).toLocaleDateString('sv', { timeZone: zone })
  await a.call('POST', `/pim/calendars/${cal}/events`, { title: 'Quarterly budget review', start: `${today}T23:00`, end: `${today}T23:30`, timeZone: zone, location: 'Board room' })
  await a.call('POST', '/tasks', { list: cal, task: { summary: 'Send the venue deposit', due: today } })
  await a.call('POST', '/tasks', { list: cal, task: { summary: 'Renew the domain', due: yesterday } })
  await a.call('PUT', '/me/theming', { ...(await a.call('GET', '/me/theming')), homeLayout: 'today' })
  await a.dispose()
}

const clockOf = (page: Page) => page.evaluate(() => !!new Intl.DateTimeFormat([], { hour: 'numeric' }).resolvedOptions().hour12)
const at = (h12: boolean, h: number, m: number) => (h12 ? `${h > 12 ? h - 12 : h}:${String(m).padStart(2, '0')} ${h >= 12 ? 'PM' : 'AM'}` : `${h}:${String(m).padStart(2, '0')}`)

test("home: cards in the person's Hearth zone, not the device's", async ({ page, baseURL }, info) => {
  // Lagos' last half hour of the day: the event would be over.
  test.skip(Number(new Date().toLocaleTimeString('en-GB', { hour: '2-digit', timeZone: zone }).slice(0, 2)) >= 23, 'late in Lagos')
  const policy = watchPolicy(page)
  const name = unique(info, 'hz')
  await person(baseURL!, name, zone)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/')
  const h12 = await clockOf(page)
  // 23:00 in Lagos is 17:00 or 18:00 in New York.
  await expect(page.getByRole('region', { name: 'Next' }).locator('.hmc-lead-meta')).toContainText(`${at(h12, 23, 0)} – ${at(h12, 23, 30)}`)
  const todo = page.getByRole('region', { name: 'To do' })
  await expect(todo.getByRole('link', { name: /Send the venue deposit/ })).toContainText('Today')
  await expect(todo.getByRole('link', { name: /Renew the domain/ })).toContainText('Yesterday')
  const weekday = new Date().toLocaleDateString('en-US', { weekday: 'long', timeZone: zone })
  await expect(page.locator('.hmc-date')).toContainText(weekday, { ignoreCase: true })
  await expect(page.locator('.hmc-sum')).toContainText('1 event today')
  await shot(page, info, 'hz0-home-other-zone')

  // No zone set: the device's (New York) is used.
  const a = await api(baseURL!, name, password)
  await a.call('PUT', '/me/timezone', { timeZone: '' })
  await a.dispose()
  await page.goto('/')
  const ny = new Date(new Date().toLocaleDateString('sv', { timeZone: zone }) + 'T23:00:00+01:00')
  await expect(page.getByRole('region', { name: 'Next' }).locator('.hmc-lead-meta'))
    .toContainText(ny.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit', timeZone: 'America/New_York' }))
  expect(policy, 'no policy violations').toEqual([])
})

test("copilot: what's my day, in the person's zone and clock", async ({ page, baseURL }, info) => {
  test.skip(!process.env.E2E_COPILOT_STANDIN, 'the stand-in model only (E2E_COPILOT_STANDIN=1)')
  test.skip(Number(new Date().toLocaleTimeString('en-GB', { hour: '2-digit', timeZone: zone }).slice(0, 2)) >= 23, 'late in Lagos')
  const name = unique(info, 'hzc')
  await person(baseURL!, name, zone)
  await signIn(page, name, password)
  await signedIn(page)
  await openCopilot(page)
  await page.getByRole('textbox', { name: 'Ask the Copilot' }).fill("What's my day?")
  await sendChat(page)
  const answer = page.locator('.cp-turn').last()
  await expect(answer).toContainText('Quarterly budget review', { timeout: 30_000 })
  await expect(answer).toContainText('Send the venue deposit')
  await expect(answer).toContainText('Renew the domain')
  await shot(page, info, 'hz1-copilot-my-day')
})
