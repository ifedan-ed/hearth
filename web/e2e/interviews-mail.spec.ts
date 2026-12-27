// An applicant's mails about their interview date, sent by Hearth through a
// real mail server and read in Mail: the invitation's link, and the entry in
// Calendar that is added, moved and taken out (internal/interviews
// datemail.go). Needs MAIL_TEST_DOVECOT=1. Pictures interviews-mail-*.
import { expect, test } from '@playwright/test'
import { api, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { connectDovecot, openMail, row } from './mail'
import { mailOn, newest } from './mailbox'

test.use({ locale: 'en-US', timezoneId: 'America/New_York' })

test('an applicant’s date by mail, and in their calendar', async ({ page, baseURL }, info) => {
  test.skip(!mailOn, 'needs the test mail server: MAIL_TEST_DOVECOT=1')
  test.setTimeout(180_000)
  const policy = watchPolicy(page)
  const boss = unique(info, 'ivb'), who = unique(info, 'ivm')
  const to = `${who}@hearth.test`
  await makeUser(baseURL!, boss, { displayName: 'Alex Morgan', email: `${boss}@hearth.test` })
  await makeUser(baseURL!, who, { displayName: 'Amara Osei', email: to })
  await connectDovecot(baseURL!, who, password, [to])
  const a = await api(baseURL!, boss, password)
  const title = `Pediatrics ${who}`
  const season = await a.call('POST', '/interview-seasons', { title })
  const at = `/interview-seasons/${season.id}`
  for (const day of ['2032-01-14', '2032-01-21']) {
    const d = await a.call('POST', '/interviews', { title: 'Interviews', day, zone: 'America/New_York', season: season.id })
    await a.call('PUT', `${at}/days/${d.id}`, { places: 4 })
  }
  const listed = await a.call('POST', `${at}/applicants`, { people: [{ name: 'Amara Osei', email: to }] })
  expect((await a.call('POST', `${at}/invite`, {})).sent).toBe(1)

  // The mail that came has their own link, and answers go to the organiser.
  const mail = async (subject: RegExp) => {
    await expect.poll(() => newest(to, subject), { timeout: 30_000 }).not.toBe('')
    return newest(to, subject).replace(/=\r?\n/g, '').replace(/=3D/g, '=')
  }
  const invited = await mail(/^Choose your interview date/)
  const link = listed.applicants[0].link as string
  expect(invited).toContain(link)
  expect(invited).toMatch(new RegExp(`^Reply-To: .*${boss}@hearth\\.test`, 'm'))
  const theirs = await page.context().newPage()
  await theirs.goto(new URL(link).pathname)
  await theirs.getByRole('button', { name: 'Choose Wednesday, January 14, 2032' }).click()
  await expect(theirs.getByRole('region', { name: 'Your date' })).toContainText('Wednesday, January 14, 2032')

  const inCalendar = () => page.evaluate(async (of) => {
    const got = await (await fetch('/api/v1/pim/events?from=2032-01-01T00:00:00Z&to=2032-02-01T00:00:00Z')).json()
    return got.events.filter((e: { title: string }) => e.title === of).map((e: { start: string; allDay: boolean }) => `${e.start.slice(0, 10)} ${e.allDay}`)
  }, `Interviews: ${title}`)
  await signIn(page, who, password)
  await signedIn(page)
  const reader = page.getByRole('region', { name: 'Conversation' })
  const card = reader.getByRole('region', { name: 'Invitation' })
  const open = async (subject: string) => {
    await openMail(page)
    await expect(row(page, subject)).toBeVisible({ timeout: 45_000 })
    await row(page, subject).click()
    await expect(card.getByText(`Interviews: ${title}`)).toBeVisible()
  }

  const first = await mail(/^Your interview date: Wednesday 14 January 2032/)
  expect(first).toMatch(/text\/calendar[^\n]*(\r?\n[ \t][^\n]*)*method="?REQUEST/i)
  await open('Your interview date: Wednesday')
  await expect(card.getByText('Invitation', { exact: true })).toBeVisible()
  await shot(page, info, 'interviews-mail-date')
  await card.getByRole('button', { name: 'Accept' }).click()
  await expect.poll(inCalendar).toEqual(['2032-01-14 true'])

  await theirs.reload()
  await theirs.getByRole('button', { name: /January 21, 2032/ }).click()
  const sure = theirs.getByRole('dialog').getByRole('button', { name: /change|choose/i })
  if (await sure.waitFor({ timeout: 3000 }).then(() => true, () => false)) await sure.last().click()
  await mail(/^Your new interview date: Wednesday 21 January 2032/)
  await open('Your new interview date')
  await expect(card.getByText('Updated invitation', { exact: true })).toBeVisible()
  await card.getByRole('button', { name: 'Accept' }).click()
  await expect.poll(inCalendar).toEqual(['2032-01-21 true'])
  await page.goto('/calendar/day/2032-01-21')
  await expect(page.getByText(`Interviews: ${title}`).first()).toBeVisible()
  await shot(page, info, 'interviews-mail-calendar')

  await theirs.reload()
  await theirs.getByRole('button', { name: 'Cancel interviews' }).click()
  await theirs.getByRole('button', { name: 'Cancel interviews' }).last().click()
  await expect(theirs.getByRole('heading', { name: 'You’re not coming to the interviews' })).toBeVisible()
  await mail(/^Interview date cancelled: Wednesday 21 January 2032/)
  await open('Interview date cancelled')
  await shot(page, info, 'interviews-mail-cancelled')
  await card.getByRole('button', { name: 'Remove from calendar' }).click()
  await expect.poll(inCalendar).toEqual([])
  expect(policy).toEqual([])
  await theirs.close()
  await a.dispose()
})
