// Meetings with the real server: an event's own link listed for the person
// whose calendar holds it, opened from the page and from its event; nobody
// else's; Meet now, where the server makes meetings; then, answered by the
// test, what needs meetings that are over: paging, finding, sharing a
// recording and deleting. Each line's Delete, with the real server: off the
// page, out of Calendar, a series' times, a meeting made here and one
// somebody was invited to. The pictures are meetings-look.spec's.
import { expect, test } from '@playwright/test'
import { api, makeUser, password, signIn, signedIn, unique, watchPolicy } from './helpers'
import { opened, past } from './meetings-sample'

test.use({ locale: 'en-GB', timezoneId: 'UTC' })

test('coming meetings, one of them, and a meeting started now', async ({ page, context, baseURL }, info) => {
  const who = unique(info, 'mta'), other = unique(info, 'mtb')
  await makeUser(baseURL!, who, { displayName: 'Alex Morgan', email: `${who}@hearth.test` })
  await makeUser(baseURL!, other, { displayName: 'Sam Okafor', email: `${other}@hearth.test` })
  const a = await api(baseURL!, who, password), b = await api(baseURL!, other, password)
  await a.call('PUT', '/me/timezone', { timeZone: 'UTC' })
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  const day = new Date(Date.now() + 2 * 86_400_000).toISOString().slice(0, 10)
  const link = 'https://us02web.zoom.us/j/5550100'
  await a.call('POST', `/pim/calendars/${cal}/events`, { title: 'Kitchen plans', start: `${day}T14:00:00`, end: `${day}T14:30:00`, timeZone: 'UTC', location: link })
  await a.call('POST', `/pim/calendars/${cal}/events`, { title: 'Dentist', start: `${day}T09:00:00`, end: `${day}T10:00:00`, timeZone: 'UTC' })
  const policy = watchPolicy(page)
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/meetings')
  await expect(page.locator('.mtg-row')).toHaveCount(1)
  const row = page.locator('.mtg-row').filter({ hasText: 'Kitchen plans' })
  await expect(row).toContainText('14:00')
  await expect(row).toContainText('30 min')
  await expect(row).toContainText('Zoom')
  await expect(row.getByRole('link', { name: 'Join Kitchen plans' })).toHaveAttribute('href', link)

  // The name opens all about it, and the way on to its event.
  await row.getByRole('link', { name: 'Kitchen plans', exact: true }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Kitchen plans' })).toBeVisible()
  await expect(page.getByLabel('Meeting link')).toHaveText(link)
  const key = new URL(page.url()).pathname.split('/').at(-1)!
  await expect(b.call('GET', `/meetings/${key}`)).rejects.toThrow()
  expect((await b.call('GET', '/meetings/coming')).meetings).toEqual([])
  await page.getByRole('link', { name: 'Open in Calendar' }).click()
  await expect(page.getByRole('dialog', { name: 'Edit event' }).getByLabel('Title')).toHaveValue('Kitchen plans')

  // Meet now: with the services there are, or saying there is none.
  await page.goto('/meetings')
  await page.getByRole('button', { name: 'Meet now' }).click()
  const start = page.getByRole('dialog', { name: 'Meet now' })
  await expect(start.getByLabel('Name')).toHaveValue('Alex Morgan’s meeting')
  if (await start.getByText('No meeting service is ready').isVisible()) {
    await expect(start.getByRole('button', { name: 'Start', exact: true })).toBeDisabled()
  } else {
    await start.getByLabel('Name').fill('Quick word')
    const [tab] = await Promise.all([context.waitForEvent('page'), start.getByRole('button', { name: 'Start', exact: true }).click()])
    await expect(tab).toHaveURL(/\/(meet|join)\/[\w-]{22}$/)
    await expect(tab.getByText('Quick word').first()).toBeVisible()
    await expect(tab.getByRole('button', { name: 'End meeting' })).toBeVisible()
    await tab.close()
    await expect(page.locator('.mtg-group').first().getByRole('heading', { level: 2 })).toHaveText('Now')
    await expect(page.locator('.mtg-row').first()).toContainText('Quick word')
  }
  await a.dispose()
  await b.dispose()
  expect(policy).toEqual([])
})

test('every meeting can be deleted from its line and from its page', async ({ page, baseURL }, info) => {
  const who = unique(info, 'mtd'), other = unique(info, 'mte')
  await makeUser(baseURL!, who, { displayName: 'Alex Morgan', email: `${who}@hearth.test` })
  await makeUser(baseURL!, other, { displayName: 'Sam Okafor', email: `${other}@hearth.test` })
  const a = await api(baseURL!, who, password), b = await api(baseURL!, other, password)
  await a.call('PUT', '/me/timezone', { timeZone: 'UTC' })
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  const day = (n: number) => new Date(Date.now() + n * 86_400_000).toISOString().slice(0, 10)
  const event = (title: string, days: number, more: object = { location: 'https://teams.microsoft.com/l/meetup-join/19' }) =>
    a.call('POST', `/pim/calendars/${cal}/events`, { title, start: `${day(days)}T14:00:00`, end: `${day(days)}T14:30:00`, timeZone: 'UTC', ...more })
  const inCalendar = async () => ((await a.call('GET', `/pim/events?from=${day(-3)}T00:00:00Z&to=${day(12)}T00:00:00Z`)).events as { title: string; start: string }[])
    .map((e) => `${e.title} ${e.start.slice(0, 10)}`)
  await event('Supplier review', 2)
  await event('Roof survey', 3)
  await event('Weekly numbers', 1, { url: 'https://teams.microsoft.com/l/meetup-join/20', rrule: 'FREQ=WEEKLY' })
  await event('Budget call', -2)
  const policy = watchPolicy(page)
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/meetings')
  const rows = page.locator('.mtg-row'), dialog = page.getByRole('dialog', { name: 'Delete' })
  const row = (title: string) => rows.filter({ hasText: title })
  const bin = (title: string) => page.getByRole('button', { name: `Delete ${title}`, exact: true })
  await expect(rows).toHaveCount(3)

  // By the keyboard: opened, left with Escape, opened again. Off the page
  // it stays in Calendar.
  await bin('Supplier review').focus()
  await page.keyboard.press('Enter')
  await expect(dialog.getByRole('button', { name: 'Remove from Meetings' })).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await expect(bin('Supplier review')).toBeFocused()
  await page.keyboard.press('Enter')
  await dialog.getByRole('button', { name: 'Remove from Meetings' }).click()
  await expect(rows).toHaveCount(2)
  await expect(dialog).toBeHidden()
  expect(await inCalendar()).toContain(`Supplier review ${day(2)}`)
  await page.reload()
  await expect(rows).toHaveCount(2)

  // Out of Calendar too, from its own page.
  await row('Roof survey').getByRole('link', { name: 'Roof survey', exact: true }).click()
  await page.getByRole('button', { name: 'Delete', exact: true }).click()
  await dialog.getByRole('button', { name: 'Delete from Calendar too' }).click()
  await expect(page).toHaveURL(/\/meetings$/)
  await expect(rows).toHaveCount(1)
  expect((await inCalendar()).join()).not.toContain('Roof survey')

  // A series asks which ones, as Calendar does: this one, then all.
  await bin('Weekly numbers').click()
  await dialog.getByRole('button', { name: 'Delete from Calendar too' }).click()
  await expect(dialog.getByText('This event repeats. Which ones?')).toBeVisible()
  await dialog.getByRole('button', { name: 'This event', exact: true }).click()
  await expect(dialog).toBeHidden()
  expect((await inCalendar()).filter((e) => e.startsWith('Weekly'))).toEqual([`Weekly numbers ${day(8)}`])
  await bin('Weekly numbers').click()
  await dialog.getByRole('button', { name: 'Delete from Calendar too' }).click()
  await dialog.getByRole('button', { name: 'All events' }).click()
  await expect(page.getByText('No coming meetings')).toBeVisible()

  // A past one.
  await page.goto('/meetings/past')
  await bin('Budget call').click()
  await dialog.getByRole('button', { name: 'Remove from Meetings' }).click()
  await expect(page.getByText('No past meetings')).toBeVisible()
  expect(await inCalendar()).toEqual([`Budget call ${day(-2)}`, `Supplier review ${day(2)}`])

  // Made in Hearth, where the server makes meetings: the one invited takes
  // it off their list alone; its organiser cancels it for everyone.
  if ((await a.call('GET', '/appointments/pages')).talkMeetings) {
    const invited = { talkMeeting: 'new', attendees: [{ email: `${other}@hearth.test` }] }
    const titles = async (p: typeof a) => ((await p.call('GET', '/meetings/coming')).meetings as { title: string }[]).map((m) => m.title)
    await event('Garden plans', 2, invited)
    await event('Kitchen plans', 3, invited)
    await event('Paint colours', 4, invited)
    await expect.poll(() => titles(b)).toEqual(['Garden plans', 'Kitchen plans', 'Paint colours'])
    await page.goto('/meetings')
    await bin('Kitchen plans').click()
    await dialog.getByRole('button', { name: 'Cancel meeting' }).click()
    await expect(rows).toHaveCount(2)
    expect(await inCalendar()).toContain(`Kitchen plans ${day(3)}`)
    await bin('Paint colours').click()
    await dialog.getByRole('button', { name: 'Delete from Calendar too' }).click()
    await expect(rows).toHaveCount(1)
    await expect.poll(() => titles(b)).toEqual(['Garden plans'])
    await page.context().clearCookies()
    await signIn(page, other, password)
    await signedIn(page)
    await page.goto('/meetings')
    await bin('Garden plans').click()
    await expect(dialog.locator('.scope-choices').getByRole('button')).toHaveCount(1)
    await dialog.getByRole('button', { name: 'Remove from Meetings' }).click()
    await expect(page.getByText('No coming meetings')).toBeVisible()
    expect(await titles(a)).toEqual(['Garden plans'])
  } else info.annotations.push({ type: 'not tried', description: 'meetings made in Hearth: this server makes none' })
  await a.dispose()
  await b.dispose()
  expect(policy).toEqual([])
})

test('past meetings are paged and found; a recording is shared; one is deleted', async ({ page, baseURL }, info) => {
  const who = unique(info, 'mtp')
  await makeUser(baseURL!, who)
  const policy = watchPolicy(page)
  await signIn(page, who, password)
  await signedIn(page)
  let shared = false, gone = false
  const asked: string[] = []
  await page.route((u) => u.pathname.startsWith('/api/v1/meetings/'), (r) => {
    const u = new URL(r.request().url()), method = r.request().method()
    if (method === 'DELETE') { gone = true; return r.fulfill({ status: 204 }) }
    if (method === 'POST') shared = u.pathname.endsWith('/recordings/41/share')
    if (!u.pathname.endsWith('/past')) return r.fulfill({ json: { ...opened, files: opened.files.map((f) => ({ ...f, ...(shared ? { shared: 3, waiting: 0 } : {}) })) } })
    const q = u.searchParams.get('q')!, after = u.searchParams.get('after')!
    asked.push(`${q}|${after}`)
    const rows = past.filter((m) => m.title.toLowerCase().includes(q.toLowerCase()) && !(gone && m.key === opened.key))
    return r.fulfill({ json: { zone: 'Europe/London', ...(q ? { meetings: rows } : after ? { meetings: rows.slice(4) } : { meetings: rows.slice(0, 4), next: 'n1' }) } })
  })
  await page.goto('/meetings/past')
  await expect(page.locator('.mtg-row')).toHaveCount(4)
  await page.getByRole('button', { name: 'Next', exact: true }).click()
  await expect(page.locator('.mtg-row')).toHaveCount(past.length - 4)
  await expect(page).toHaveURL(/page=2/)
  await expect(page.getByRole('button', { name: 'Next', exact: true })).toBeDisabled()
  await page.getByLabel('Find a past meeting').fill('book')
  await expect(page.locator('.mtg-row')).toHaveCount(1)
  await page.getByLabel('Find a past meeting').fill('nothing like it')
  await expect(page.getByText('No meeting found')).toBeVisible()
  await expect(page.getByLabel('Find a past meeting')).toBeFocused()
  await page.getByLabel('Find a past meeting').fill('')
  await expect(page.locator('.mtg-row')).toHaveCount(4)
  expect(asked).toContain('|n1')
  expect(asked).toContain('book|')

  await page.getByRole('link', { name: opened.title, exact: true }).click()
  const recordings = page.getByRole('region', { name: 'Recordings' })
  await expect(recordings.getByRole('link', { name: opened.files[0].name })).toHaveAttribute('href', '/files/id/41')
  await expect(page.getByRole('region', { name: 'Joined from Hearth' }).getByRole('listitem')).toHaveCount(4)
  await recordings.getByRole('button', { name: /^Share / }).click()
  const question = page.getByRole('dialog', { name: 'Share' })
  await expect(question).toContainText('Sam Okafor, Priya Nair and Jo Bright')
  await question.getByRole('button', { name: 'Share', exact: true }).click()
  await expect(recordings.getByText('Shared with everyone invited')).toBeVisible()
  await expect(recordings.getByRole('button', { name: /^Share / })).toHaveCount(0)

  await page.getByRole('button', { name: 'Delete', exact: true }).click()
  await expect(page.getByRole('dialog', { name: 'Delete' })).toContainText('from everyone’s past meetings')
  await page.getByRole('dialog', { name: 'Delete' }).getByRole('button', { name: 'Delete', exact: true }).click()
  await expect(page).toHaveURL(/\/meetings\/past$/)
  await expect(page.getByRole('link', { name: opened.title, exact: true })).toHaveCount(0)
  expect(policy).toEqual([])
})
