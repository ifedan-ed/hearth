// Guests by address (docs/plans/sharing-and-sites.md, step S3): a member
// shares a folder with an address that is no account; the guest gets the
// invitation by mail, follows its link to the code form (the address
// filled in), asks for a code, reads it from their mailbox, signs in and
// sees only Shared, With you. Needs the throwaway mail server
// (MAIL_TEST_DOVECOT=1, E2E_SMTP); skipped without it. Screenshots
// guest-*.
import { execFileSync } from 'node:child_process'
import { expect, test } from '@playwright/test'
import { api, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

const imap = process.env.MAIL_TEST_DOVECOT_IMAP ?? ''
const mailOn = !!process.env.E2E_SMTP && !!imap

// newest is the newest mail in a test mailbox (any address signs in to
// the throwaway Dovecot with "pass") whose subject matches, or "".
function newest(addr: string, subject: RegExp): string {
  const list = execFileSync('curl', ['-s', `imap://${imap}/INBOX`, '-u', `${addr}:pass`, '-X', 'SEARCH ALL'], { encoding: 'utf8' })
  for (const id of (list.match(/\d+/g) ?? []).reverse()) {
    const msg = execFileSync('curl', ['-s', `imap://${imap}/INBOX;MAILINDEX=${id}`, '-u', `${addr}:pass`], { encoding: 'utf8' })
    const subj = msg.match(/^Subject: (.*)$/m)?.[1] ?? ''
    if (subject.test(subj)) return msg
  }
  return ''
}

test('a guest invited by address signs in with a mailed code', async ({ page, browser, baseURL }, info) => {
  test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  const who = unique(info, 'gst')
  const guest = `${who}g@hearth.test`
  await makeUser(baseURL!, who, { displayName: 'Hana Host' })
  const a = await api(baseURL!, who, password)
  await a.call('POST', '/files/folder', { path: '/Paper' })
  await a.dispose()

  // The member shares with the address from the Sharing section.
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files')
  await page.getByRole('button', { name: 'Actions for Paper' }).click()
  await page.getByRole('menuitem', { name: 'Details' }).click()
  const sharing = page.getByRole('complementary', { name: 'Details' }).getByRole('region', { name: 'Sharing' })
  await sharing.getByRole('combobox').fill(guest)
  await sharing.getByRole('option', { name: new RegExp(`${guest}.*Guest`) }).click()
  const row = sharing.getByRole('listitem').filter({ hasText: guest })
  await expect(row).toContainText('Guest')
  await shot(page, info, 'guest-invited')

  // The invitation, and its link.
  let invite = ''
  await expect.poll(() => (invite = newest(guest, /shared Paper with you/)), { timeout: 20_000 }).not.toBe('')
  const link = invite.replace(/=\r?\n/g, '').match(/https?:\/\/\S+?guest=[^\s"<]+/)?.[0]?.replace(/=3D/g, '=')
  expect(link).toBeTruthy()

  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const g = await ctx.newPage()
  await g.goto(new URL(link!).pathname + new URL(link!).search)
  await expect(g.getByLabel('Email')).toHaveValue(guest)
  await shot(g, info, 'guest-code-address')
  await g.getByRole('button', { name: 'Send code' }).click()
  let codeMail = ''
  await expect.poll(() => (codeMail = newest(guest, /is your Hearth sign-in code/)), { timeout: 20_000 }).not.toBe('')
  const code = codeMail.match(/^Subject: (\d{6})/m)![1]
  await expect(g.getByRole('button', { name: /Send again/ })).toBeDisabled()
  // A wrong code first.
  await g.getByLabel('Code').fill(code === '000000' ? '111111' : '000000')
  await g.getByRole('button', { name: 'Sign in' }).click()
  await expect(g.getByRole('alert')).toContainText('Wrong or expired code')
  // Typing the next code takes the message away.
  await g.getByLabel('Code').pressSequentially(code.slice(0, 1))
  await expect(g.getByText('Wrong or expired code')).toHaveCount(0)
  await g.getByLabel('Code').fill(code)
  await shot(g, info, 'guest-code')
  await g.getByRole('button', { name: 'Sign in' }).click()

  // Signed in where the invitation pointed: a guest's Files is Shared,
  // With you (and /files is the same).
  await expect(g.getByRole('list', { name: 'Shared with you' })).toBeVisible()
  await g.goto('/files')
  await expect(g.getByRole('list', { name: 'Shared with you' }).getByRole('listitem').filter({ hasText: 'Paper' })).toContainText('Hana Host · Can view')
  await expect(g.getByRole('link', { name: 'By you' })).toHaveCount(0)
  await shot(g, info, 'guest-files')
  await ctx.close()
})

// A mailed sign-in link comes back where the sign-in began: opened in
// the browser that asked, it signs in by itself; opened in another, it
// says to continue there, shows the code and offers to sign in here; a
// link from a sign-in begun in the app, opened where the app is not,
// says to continue in the app. Screenshots guest-link-*.
test('a sign-in link comes back where the sign-in began', async ({ page, browser, baseURL }, info) => {
  test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  const guest = `${unique(info, 'gsl')}g@hearth.test`
  await makeUser(baseURL!, guest, { kind: 'guest', email: guest })
  const linkOf = (msg: string) => {
    const raw = msg.replace(/=\r?\n/g, '').replace(/=3D/g, '=').match(/https?:\/\/\S+\/signin\/code#\S+/)?.[0]
    expect(raw).toBeTruthy()
    const u = new URL(raw!)
    return u.pathname + u.hash
  }
  const ask = async (p: typeof page) => {
    await p.goto('/')
    await p.getByRole('button', { name: 'Sign in with a code' }).click()
    await p.getByLabel('Email').fill(guest)
    await p.getByRole('button', { name: 'Send code' }).click()
    await expect(p.getByLabel('Code')).toBeVisible()
  }

  // Another browser: told where to continue, then signs in here.
  await ask(page)
  let mail = ''
  await expect.poll(() => (mail = newest(guest, /is your Hearth sign-in code/)), { timeout: 20_000 }).not.toBe('')
  const first = linkOf(mail)
  expect(first.startsWith('/signin/code#')).toBe(true)
  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const other = await ctx.newPage()
  await other.goto(first)
  await expect(other.getByRole('heading', { name: 'Continue in the other browser' })).toBeVisible()
  await expect(other.getByLabel('Code')).toHaveText(new URLSearchParams(first.split('#')[1]).get('c')!)
  await expect(other).toHaveURL(/\/$/)
  await shot(other, info, 'guest-link-elsewhere')
  await other.getByRole('button', { name: 'Sign in here' }).click()
  await signedIn(other)

  // A link begun in the app, opened in a browser.
  await other.context().clearCookies()
  await other.goto('/app' + first)
  await expect(other.getByRole('heading', { name: 'Continue in the Hearth app' })).toBeVisible()
  await shot(other, info, 'guest-link-app')
  await ctx.close()

  // The browser that asked: the link signs in by itself.
  await expect.poll(async () => {
    await ask(page)
    return newest(guest, /is your Hearth sign-in code/) !== mail
  }, { timeout: 60_000, intervals: [31_000] }).toBe(true)
  const own = linkOf(newest(guest, /is your Hearth sign-in code/))
  const tab = await page.context().newPage()
  await tab.goto(own)
  await signedIn(tab)
  await shot(tab, info, 'guest-link-own')
})
