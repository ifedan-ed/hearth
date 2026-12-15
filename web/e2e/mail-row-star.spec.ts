// The star of a conversation row (web/src/screens/mail/MessageList.tsx)
// follows the conversation's one star rule (core/actions.ts,
// threadFlagged): starred when any message in it is flagged, not only
// the newest. A conversation of three whose older message is starred
// shows the filled star on its row; on a computer, hovering the row
// gives a filled star labelled Unstar, which takes the flag off every
// message, and Star then flags the newest. Against the throwaway JMAP
// mailbox, at desktop and phone width (a phone has no hover: its row
// shows the star alone).
import { expect, test } from '@playwright/test'
import { isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { boxes, connect, jmap, jmapSession, openMail, releaseMail, roles, row, type Box } from './mail'

test.afterEach(async ({ baseURL }, info) => releaseMail(baseURL!, info.testId))

/** A message made straight in the Inbox of the test mailbox, read already; its JMAP id. */
async function put(box: Box, m: { from: string, subject: string, at: string, id: string, answers?: string, flagged?: boolean }) {
  const acct = await jmapSession(box)
  const inbox = (await roles(box)).inbox
  const refs = m.answers ? { inReplyTo: [m.answers], references: [m.answers] } : {}
  const r = await jmap(box, [['Email/set', { accountId: acct, create: { m: {
    mailboxIds: { [inbox]: true }, keywords: { $seen: true, ...(m.flagged ? { $flagged: true } : {}) },
    from: [{ name: m.from, email: `${m.from.toLowerCase()}@example.org` }], to: [{ name: 'Me', email: box.login }], ...refs,
    subject: m.subject, sentAt: m.at, receivedAt: m.at, messageId: [m.id],
    bodyValues: { t: { value: 'About the clinic dates.' } }, textBody: [{ partId: 't', type: 'text/plain' }] } } }, 'e']])
  expect(r.e.created?.m, JSON.stringify(r.e)).toBeTruthy()
  return r.e.created.m.id as string
}

/** Which of the ids carry $flagged on the mail server. */
async function flagged(box: Box, ids: string[]) {
  const r = await jmap(box, [['Email/get', { accountId: await jmapSession(box), ids, properties: ['keywords'] }, 'g']])
  return (r.g.list as { id: string, keywords: Record<string, boolean> }[]).filter((e) => e.keywords.$flagged).map((e) => e.id).sort()
}

test('row star: any starred message stars the row; hover shows Unstar, which clears all; Star flags the newest', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const policy = watchPolicy(page)
  const [box] = boxes()
  const who = unique(info, 'rs')
  const mark = unique(info, 's')
  const now = Date.now()
  const first = `${mark}.1@example.org`
  // Three in one conversation; the middle one, not the newest, is starred.
  const ids = [
    await put(box, { from: 'Ann', subject: `Clinic ${mark}`, at: new Date(now - 7_200_000).toISOString(), id: first }),
    await put(box, { from: 'Ben', subject: `Re: Clinic ${mark}`, at: new Date(now - 3_600_000).toISOString(), id: `${mark}.2@example.org`, answers: first, flagged: true }),
    await put(box, { from: 'Cal', subject: `Re: Clinic ${mark}`, at: new Date(now - 600_000).toISOString(), id: `${mark}.3@example.org`, answers: first }),
  ]

  await makeUser(baseURL!, who, { displayName: 'Row Star' })
  await connect(baseURL!, who, password, [box])
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)

  const r = row(page, `Clinic ${mark}`)
  await expect(r.locator('.mail-row-count')).toHaveText('3', { timeout: 30_000 })
  // At rest: the filled star, as for a conversation whose newest is starred.
  const still = r.getByRole('img', { name: 'Starred' })
  await expect(still).toBeVisible()
  const filledPath = await still.locator('path').getAttribute('d')
  await shot(page, info, 'row-star-rest')

  if (isPhone(info)) {
    expect(policy).toEqual([])
    return
  }

  // Hover: the star button is filled and says Unstar.
  await r.hover()
  const unstar = r.getByRole('button', { name: 'Unstar', exact: true })
  await expect(unstar).toBeVisible()
  await expect(r.getByRole('button', { name: 'Star', exact: true })).toHaveCount(0)
  expect(await unstar.locator('path').getAttribute('d')).toBe(filledPath)
  await shot(page, info, 'row-star-hover-unstar')

  // Unstar takes the flag off every flagged message of the conversation.
  await unstar.click()
  await expect(r.getByRole('button', { name: 'Star', exact: true })).toBeVisible()
  await expect.poll(() => flagged(box, ids)).toEqual([])
  await page.mouse.move(0, 0)
  await expect(r.getByRole('img', { name: 'Starred' })).toHaveCount(0)

  // Star flags the newest message only.
  await r.hover()
  await r.getByRole('button', { name: 'Star', exact: true }).click()
  await expect(r.getByRole('button', { name: 'Unstar', exact: true })).toBeVisible()
  await expect.poll(() => flagged(box, ids)).toEqual([ids[2]])
  await shot(page, info, 'row-star-hover-starred')
  expect(policy).toEqual([])
})
