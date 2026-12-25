// Organisations (docs/plans/organisations.md): O1 invitations, O2
// required two-factor (always on a test group, never everyone: specs run
// side by side on one server). An admin
// invites by address from Administration, Invitations; the person opens
// the mailed link, chooses a username and a password and arrives signed
// in; the link then reads as used. A group's admin sees Administration
// with Invitations alone and invites into their group. The invitation
// needs the throwaway mail server (MAIL_TEST_DOVECOT=1, E2E_SMTP);
// skipped without it. Screenshots org-*.
import { execFileSync } from 'node:child_process'
import { readFile } from 'node:fs/promises'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, makeUser, nav, password, shot, signIn, signedIn, totp, unique, uploadFile } from './helpers'

const imap = process.env.MAIL_TEST_DOVECOT_IMAP ?? ''
const mailOn = !!process.env.E2E_SMTP && !!imap

// newest is the newest mail in a test mailbox whose subject matches.
function newest(addr: string, subject: RegExp): string {
  const list = execFileSync('curl', ['-s', `imap://${imap}/INBOX`, '-u', `${addr}:pass`, '-X', 'SEARCH ALL'], { encoding: 'utf8' })
  for (const id of (list.match(/\d+/g) ?? []).reverse()) {
    const msg = execFileSync('curl', ['-s', `imap://${imap}/INBOX;MAILINDEX=${id}`, '-u', `${addr}:pass`], { encoding: 'utf8' })
    if (subject.test(msg.match(/^Subject: (.*)$/m)?.[1] ?? '')) return msg
  }
  return ''
}

// inviteLink is the path of the invitation's link in a mail.
function inviteLink(msg: string): string {
  const flat = msg.replace(/=\r?\n/g, '')
  return flat.match(/\/invite#[A-Za-z0-9_-]{43}/)![0]
}

async function section(page: Page, name: string) {
  await (await nav(page, 'Administration')).getByRole('link', { name, exact: true }).click()
  await expect(page.getByRole('heading', { name, level: 1 })).toBeVisible()
}

test('an admin invites by address and the person makes their own account', async ({ page, browser, baseURL }, info) => {
  test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  const who = unique(info, 'inv')
  const addr = `${who}@hearth.test`
  const group = unique(info, 'Ward ')
  const admin = await api(baseURL!, 'admin', adminPassword())
  await admin.call('POST', '/admin/groups', { name: group })
  await admin.dispose()

  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/invites')
  await expect(page.getByRole('heading', { name: 'Invitations', level: 1 })).toBeVisible()
  await page.getByRole('button', { name: 'Invite', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Invite' })
  await dialog.getByLabel('Email').fill(addr)
  await dialog.getByLabel('Name', { exact: true }).fill('Ines Invited')
  await dialog.getByLabel(group).check()
  await dialog.getByLabel('Valid for').selectOption('3')
  await shot(page, info, 'org-invite-dialog')
  await dialog.getByRole('button', { name: 'Send' }).click()
  const row = page.getByRole('listitem').filter({ hasText: addr })
  await expect(row).toContainText(group)
  await shot(page, info, 'org-invites')

  let mail = ''
  await expect.poll(() => (mail = newest(addr, /invited you to Hearth Suite/)), { timeout: 20_000 }).not.toBe('')
  const link = inviteLink(mail)

  // The person, in a browser of their own.
  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const p = await ctx.newPage()
  await p.goto(link)
  await expect(p.getByRole('heading', { name: 'Create your account' })).toBeVisible()
  await expect(p.getByLabel('Email')).toHaveValue(addr)
  await expect(p.getByLabel('Username')).toHaveValue(who)
  await expect(p.getByLabel('Name', { exact: true })).toHaveValue('Ines Invited')
  expect(new URL(p.url()).hash).toBe('')
  await p.getByLabel('Password', { exact: true }).fill(password)
  await shot(p, info, 'org-invite-page')
  await p.getByRole('button', { name: 'Create account' }).click()
  await signedIn(p)
  await shot(p, info, 'org-invite-signed-in')

  // Used: the link reads as gone, and the list no longer has it.
  const again = await ctx.newPage()
  await again.goto(link)
  await expect(again.getByRole('alert')).toContainText('This invitation can no longer be used')
  await shot(again, info, 'org-invite-gone')
  await ctx.close()
  await page.reload()
  await expect(page.getByRole('listitem').filter({ hasText: addr })).toHaveCount(0)
})

test("a group's admin sees Invitations alone and invites into their group", async ({ page, baseURL }, info) => {
  const lead = unique(info, 'lead')
  const group = unique(info, 'Lab ')
  const admin = await api(baseURL!, 'admin', adminPassword())
  const g = await admin.call('POST', '/admin/groups', { name: group }) as { id: number }
  const u = await makeUser(baseURL!, lead, { displayName: 'Lea Lead', groupIds: [g.id] })
  await admin.call('PUT', `/admin/groups/${g.id}/admins/${u.id}`, { admin: true })
  await admin.dispose()

  await signIn(page, lead, password)
  await signedIn(page)
  await page.goto('/admin')
  await expect(page.getByRole('heading', { name: 'Invitations', level: 1 })).toBeVisible()
  await page.getByRole('button', { name: 'Invite', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Invite' })
  // Their one group is chosen for them.
  await expect(dialog.getByLabel(group)).toBeChecked()
  await shot(page, info, 'org-group-admin-invite')
  await dialog.getByRole('button', { name: 'Close' }).click()
  // Administration's navigation holds Invitations and nothing else.
  await expect((await nav(page, 'Administration')).getByRole('link')).toHaveCount(1)
  await section(page, 'Invitations')
})

// testGroup makes a group with one new member in it.
async function testGroup(baseURL: string, info: Parameters<typeof unique>[0], base: string) {
  const who = unique(info, base)
  const name = unique(info, 'Ward ')
  const admin = await api(baseURL, 'admin', adminPassword())
  const g = await admin.call('POST', '/admin/groups', { name }) as { id: number }
  await makeUser(baseURL, who, { groupIds: [g.id] })
  return { who, name, id: g.id, admin }
}

test('an admin requires two-factor for a group; its member sets it up at sign-in', async ({ page, browser, baseURL }, info) => {
  const t = await testGroup(baseURL!, info, 'tf')
  try {
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/security')
    await expect(page.getByRole('heading', { name: 'Security', level: 1 })).toBeVisible()
    await page.getByRole('button', { name: 'Add policy' }).click()
    const dialog = page.getByRole('dialog', { name: 'Add policy' })
    await dialog.getByLabel('For').selectOption({ label: t.name })
    await dialog.getByLabel('Sign-ins allowed').fill('0')
    await dialog.getByLabel('Days allowed').fill('0')
    await shot(page, info, 'org-policy-dialog')
    await dialog.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('button', { name: new RegExp(t.name) })).toContainText('Two-factor · no grace')
    await shot(page, info, 'org-security')

    // The member, in a browser of their own: the setup step.
    const ctx = await browser.newContext({ ...info.project.use, baseURL })
    const p = await ctx.newPage()
    await signIn(p, t.who, password)
    await expect(p.getByRole('heading', { name: 'Set up two-factor' })).toBeVisible()
    await shot(p, info, 'org-setup')
    await p.getByRole('button', { name: 'Authenticator app' }).click()
    const secret = (await p.getByLabel('Secret').textContent())!
    await shot(p, info, 'org-setup-totp')
    await p.getByLabel('Code').fill(totp(secret))
    await p.getByRole('button', { name: 'Turn on' }).click()
    await expect(p.getByRole('list', { name: 'Backup codes' }).getByRole('listitem')).toHaveCount(10)
    await shot(p, info, 'org-setup-codes')
    await p.getByRole('button', { name: 'Continue' }).click()
    await signedIn(p)
    await ctx.close()
  } finally {
    await t.admin.call('DELETE', `/admin/security/policies/${t.id}`).catch(() => {})
    await t.admin.dispose()
  }
})

test('inside the grace period a member is asked once to set up two-factor', async ({ page, baseURL }, info) => {
  const t = await testGroup(baseURL!, info, 'tg')
  try {
    await t.admin.call('PUT', `/admin/security/policies/${t.id}`, { twoFactor: true, graceSignins: 3, graceDays: 14 })
    await signIn(page, t.who, password)
    await signedIn(page)
    const due = page.getByRole('dialog', { name: 'Two-factor required' })
    await expect(due).toContainText('2 sign-ins left')
    await shot(page, info, 'org-grace')
    await due.getByRole('button', { name: 'Later' }).click()
    await expect(due).toHaveCount(0)
    // Once per sign-in: not again on the next page.
    await page.reload()
    await signedIn(page)
    await expect(page.getByRole('dialog', { name: 'Two-factor required' })).toHaveCount(0)
  } finally {
    await t.admin.call('DELETE', `/admin/security/policies/${t.id}`).catch(() => {})
    await t.admin.dispose()
  }
})

test('an idle limit warns a minute before and signs out', async ({ page, baseURL }, info) => {
  const t = await testGroup(baseURL!, info, 'ti')
  try {
    await t.admin.call('PUT', `/admin/security/policies/${t.id}`, { twoFactor: false, graceSignins: 0, graceDays: 0, idleMinutes: 5 })
    await page.clock.install()
    await signIn(page, t.who, password)
    await signedIn(page)
    // Four minutes on: the warning, with the time left.
    await page.clock.fastForward('04:05')
    const warn = page.getByRole('dialog', { name: 'Signing out' })
    await expect(warn).toBeVisible()
    await expect(warn.getByRole('timer')).toHaveText(/^0:[0-5]\d$/)
    await shot(page, info, 'org-idle-warning')
    await warn.getByRole('button', { name: 'Stay signed in' }).click()
    await expect(warn).toHaveCount(0)
    // Left alone past the limit: signed out.
    await page.clock.fastForward('05:05')
    await expect(page.getByLabel('Username or email')).toBeVisible()
  } finally {
    await t.admin.call('DELETE', `/admin/security/policies/${t.id}`).catch(() => {})
    await t.admin.dispose()
  }
})

// O4: the encryption policy. Under "required" the member's New folder at
// the top of their files is end to end with no way to make it plain; the
// folder is end to end from its birth and takes its first metadata, with
// its key, on the member's own device. The server's refusals of a plain
// one (the web, WebDAV, the sync API) are TestE2EEPolicy's.
test('under an encryption policy a new top folder is end to end', async ({ page, browser, baseURL }, info) => {
  const t = await testGroup(baseURL!, info, 'te')
  try {
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/security')
    await page.getByRole('button', { name: 'Add policy' }).click()
    const dialog = page.getByRole('dialog', { name: 'Add policy' })
    await dialog.getByLabel('For').selectOption({ label: t.name })
    await dialog.getByRole('switch', { name: 'Two-factor required' }).click()
    await dialog.getByLabel('New folders').selectOption('required')
    await expect(dialog.getByText('No previews, search, Copilot or Office in end-to-end folders.')).toBeVisible()
    await shot(page, info, 'org-policy-e2ee')
    await dialog.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('button', { name: new RegExp(t.name) })).toContainText('End-to-end required')
    await shot(page, info, 'org-security-e2ee')

    const ctx = await browser.newContext({ ...info.project.use, baseURL })
    const p = await ctx.newPage()
    await signIn(p, t.who, password)
    await signedIn(p)
    // Keys first, then Files without a reload (a reload locks them).
    await p.goto('/settings/encryption')
    await p.getByLabel('Passphrase', { exact: true }).fill('correct horse battery staple')
    await p.getByLabel('Passphrase again').fill('correct horse battery staple')
    await p.getByRole('button', { name: 'Set up keys' }).click()
    await expect(p.getByTestId('recovery-key')).toHaveText(/[0-9A-Z]/, { timeout: 30_000 })
    await p.getByLabel('I have kept my recovery key').check()
    await p.getByRole('button', { name: 'Done' }).click()
    await p.evaluate(() => { history.pushState(null, '', '/files'); dispatchEvent(new PopStateEvent('popstate')) })
    await p.getByRole('button', { name: 'New', exact: true }).click()
    await p.getByRole('menuitem', { name: 'New folder' }).click()
    const nf = p.getByRole('dialog', { name: 'New folder' })
    const sw = nf.getByRole('switch', { name: 'End-to-end encrypted' })
    await expect(sw).toHaveAttribute('aria-checked', 'true')
    await expect(sw).toBeDisabled()
    await nf.getByLabel('Name').fill('Ward notes')
    await shot(p, info, 'org-new-folder-e2ee')
    await nf.getByRole('button', { name: 'Create' }).click()
    // In the new folder: its key is made here, then it is an empty
    // encrypted folder.
    await p.getByRole('button', { name: 'Turn on end-to-end encryption' }).click()
    await expect(p.getByText('Empty encrypted folder')).toBeVisible({ timeout: 20_000 })
    await shot(p, info, 'org-e2ee-folder')
    await ctx.close()
  } finally {
    await t.admin.call('DELETE', `/admin/security/policies/${t.id}`).catch(() => {})
    await t.admin.dispose()
  }
})

// O5: the sharing policy. The admin's switches and the member's share
// dialog under them: a link only with its password, ending at the
// policy's limit; no guests or other servers offered; under "no public
// links" no links at all. The server's refusals and the links made before
// stopping are TestSharingPolicy's.
test('under a sharing policy links need a password and end in time', async ({ page, browser, baseURL }, info) => {
  const t = await testGroup(baseURL!, info, 'ts')
  try {
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/security')
    await page.getByRole('button', { name: 'Add policy' }).click()
    const dialog = page.getByRole('dialog', { name: 'Add policy' })
    await dialog.getByLabel('For').selectOption({ label: t.name })
    await dialog.getByRole('switch', { name: 'Two-factor required' }).click()
    await dialog.getByRole('switch', { name: 'Links need a password' }).click()
    await dialog.getByLabel('Links end within (days)').fill('7')
    await dialog.getByRole('switch', { name: 'Guests' }).click()
    await dialog.getByRole('switch', { name: 'Other servers' }).click()
    await shot(page, info, 'org-policy-sharing')
    await dialog.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('button', { name: new RegExp(t.name) })).toContainText('Links need a password · Links end within 7 days')
    await shot(page, info, 'org-security-sharing')

    const person = await api(baseURL!, t.who, password)
    await person.call('POST', '/files/folder', { path: '/Rota' })
    await person.dispose()
    const ctx = await browser.newContext({ ...info.project.use, baseURL })
    const p = await ctx.newPage()
    await signIn(p, t.who, password)
    await signedIn(p)
    await p.goto('/files')
    await p.getByRole('button', { name: 'Actions for Rota' }).click()
    await p.getByRole('menuitem', { name: 'Details' }).click()
    const sharing = p.getByRole('complementary', { name: 'Details' }).getByRole('region', { name: 'Sharing' })
    await expect(sharing.getByLabel('Link password')).toBeVisible()
    await sharing.getByLabel('Link password').fill('rota pass')
    await sharing.getByRole('button', { name: 'Create link', exact: true }).click()
    const link = sharing.getByRole('article', { name: 'Link' })
    await expect(link.getByLabel('Link address')).toContainText('/s/')
    await expect(link.getByText('On', { exact: true })).toBeVisible()
    await expect(link.getByLabel('Expiry date')).toHaveValue(/^\d{4}-\d{2}-\d{2}$/)
    await shot(p, info, 'org-share-policy')
    // No public links: the Links part is gone.
    await t.admin.call('PUT', `/admin/security/policies/${t.id}`, { twoFactor: false, graceSignins: 0, graceDays: 0, noLinks: true })
    await p.reload()
    await p.getByRole('button', { name: 'Actions for Rota' }).click()
    await p.getByRole('menuitem', { name: 'Details' }).click()
    const again = p.getByRole('complementary', { name: 'Details' }).getByRole('region', { name: 'Sharing' })
    await expect(again.getByRole('list', { name: 'People with access' })).toBeVisible()
    await expect(again.getByRole('region', { name: 'Links' })).toHaveCount(0)
    await ctx.close()
  } finally {
    await t.admin.call('DELETE', `/admin/security/policies/${t.id}`).catch(() => {})
    await t.admin.dispose()
  }
})

// O5's watermarks: the admin marks a group's links and view-only files
// (and Office's secure view); a member's link then shows and downloads
// its PDF and picture with the link's mark. Who is marked, previews,
// zips, the cache and end-to-end files are TestWatermarkPolicy's; the
// marks' text is read there by pdftotext.
test("an admin watermarks a group's links and view-only files", async ({ page, browser, baseURL }, info) => {
  const t = await testGroup(baseURL!, info, 'tw')
  try {
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/security')
    await page.getByRole('button', { name: 'Add policy' }).click()
    const dialog = page.getByRole('dialog', { name: 'Add policy' })
    await dialog.getByLabel('For').selectOption({ label: t.name })
    await dialog.getByRole('switch', { name: 'Two-factor required' }).click()
    await expect(dialog.getByRole('switch', { name: 'Watermark in Office' })).toHaveCount(0)
    await dialog.getByRole('switch', { name: 'Watermark links' }).click()
    await dialog.getByRole('switch', { name: 'Watermark view-only files' }).click()
    await dialog.getByRole('switch', { name: 'Watermark in Office' }).click()
    await expect(dialog.getByText('PDFs and pictures only; never end-to-end files.')).toBeVisible()
    await dialog.getByRole('switch', { name: 'Watermark links' }).scrollIntoViewIfNeeded()
    await shot(page, info, 'org-policy-watermarks')
    await dialog.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('button', { name: new RegExp(t.name) })).toContainText('Links watermarked · Views watermarked · Office watermarked')
    await shot(page, info, 'org-security-watermarks')

    const pdf = readFileSync(fileURLToPath(new URL('./fixtures/brochure.pdf', import.meta.url)))
    const jpg = readFileSync(fileURLToPath(new URL('./fixtures/bg-light.jpg', import.meta.url)))
    await uploadFile(baseURL!, t.who, '/Leaflet.pdf', pdf)
    await uploadFile(baseURL!, t.who, '/Ward.jpg', jpg)
    const person = await api(baseURL!, t.who, password)
    const pdfLink = await person.call('POST', '/shares', { path: '/Leaflet.pdf', type: 'link' }) as { token: string }
    const jpgLink = await person.call('POST', '/shares', { path: '/Ward.jpg', type: 'link' }) as { token: string }
    await person.dispose()

    const ctx = await browser.newContext({ ...info.project.use, baseURL })
    const visitor = await ctx.newPage()
    await visitor.goto(`/s/${pdfLink.token}`)
    await expect(visitor.getByRole('heading', { name: 'Leaflet.pdf' })).toBeVisible()
    const dl = visitor.waitForEvent('download')
    await visitor.getByRole('link', { name: 'Download' }).click()
    const saved = readFileSync((await (await dl).path())!)
    expect(saved.subarray(0, 5).toString()).toBe('%PDF-')
    expect(saved.equals(pdf)).toBe(false)
    await shot(visitor, info, 'org-watermark-pdf')
    await visitor.goto(`/s/${jpgLink.token}`)
    await expect(visitor.getByRole('heading', { name: 'Ward.jpg' })).toBeVisible()
    const shown = await visitor.request.get(`/api/v1/public/${jpgLink.token}/content`)
    expect(shown.headers()['cache-control']).toBe('private, no-store')
    expect((await shown.body()).equals(jpg)).toBe(false)
    await expect(visitor.locator('.pub-stage img')).toBeVisible()
    await shot(visitor, info, 'org-watermark-picture')
    await ctx.close()
  } finally {
    await t.admin.call('DELETE', `/admin/security/policies/${t.id}`).catch(() => {})
    await t.admin.dispose()
  }
})

// O6: the audit of reads. The admin turns it on for a group; a member's
// download appears under Reads (written in a batch within seconds); the
// log and the reads export as a file; how long entries are kept is one
// number. Who is covered, the batch, the exports' rows and the prune are
// TestReadAudit's.
test('an audit of reads lists what a member opened and exports it', async ({ page, baseURL }, info) => {
  const t = await testGroup(baseURL!, info, 'ta')
  try {
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/security')
    await page.getByRole('button', { name: 'Add policy' }).click()
    const dialog = page.getByRole('dialog', { name: 'Add policy' })
    await dialog.getByLabel('For').selectOption({ label: t.name })
    await dialog.getByRole('switch', { name: 'Two-factor required' }).click()
    await dialog.getByRole('switch', { name: 'Audit reads' }).click()
    await dialog.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('button', { name: new RegExp(t.name) })).toContainText('Reads audited')

    const person = await api(baseURL!, t.who, password)
    await person.call('PUT', '/files/content?path=%2Fward-rota.txt', 'Monday: day shift')
    // The switch reaches the recorder within a policy version's seconds.
    await expect(async () => {
      await person.call('GET', '/files/content?path=%2Fward-rota.txt&download=true').catch(() => {}) // not JSON
      await page.goto('/admin/audit')
      await page.getByRole('tab', { name: 'Reads' }).click()
      await expect(page.getByRole('list', { name: 'Reads' }).getByText(t.who).first()).toBeVisible({ timeout: 3000 })
    }).toPass({ timeout: 30_000 })
    await person.dispose()
    await expect(page.getByRole('list', { name: 'Reads' })).toContainText('ward-rota.txt')
    await shot(page, info, 'org-audit-reads')

    await page.getByRole('button', { name: 'Export' }).click()
    const ex = page.getByRole('dialog', { name: 'Export' })
    await ex.getByLabel('What').selectOption('reads')
    await shot(page, info, 'org-audit-export')
    const [download] = await Promise.all([page.waitForEvent('download'), ex.getByRole('link', { name: 'Download' }).click()])
    expect(download.suggestedFilename()).toMatch(/^hearth-audit-reads-\d{4}-\d{2}-\d{2}-\d{4}-\d{2}-\d{2}\.csv$/)

    await page.getByRole('button', { name: 'Keep entries' }).click()
    const keep = page.getByRole('dialog', { name: 'Keep entries' })
    await expect(keep.getByLabel('Keep for (days)')).toBeVisible()
    await shot(page, info, 'org-audit-keep')
    await keep.getByRole('button', { name: 'Close' }).click().catch(() => page.keyboard.press('Escape'))
  } finally {
    await t.admin.call('DELETE', `/admin/security/policies/${t.id}`).catch(() => {})
    await t.admin.dispose()
  }
})

// O6's tamper evidence: Verify checks the log's hash chain and says it
// holds, with the number of entries; the log's export carries the hashes.
// Tampering, pruning to an anchor and the export's own check are
// TestChainSealsAndVerifies, TestVerifyLines and TestReadAudit's.
test('an admin verifies the audit log is intact', async ({ page }, info) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/audit')
  await expect(page.getByRole('heading', { name: 'Audit log', level: 1 })).toBeVisible()
  await page.getByRole('button', { name: 'Verify' }).click()
  const dialog = page.getByRole('dialog', { name: 'Verify' })
  await expect(dialog.getByText('Intact', { exact: true })).toBeVisible()
  await expect(dialog).toContainText(/\d+ entries/)
  await shot(page, info, 'org-audit-verify')
  await dialog.getByRole('button', { name: 'Verify again' }).click()
  await expect(dialog.getByText('Intact', { exact: true })).toBeVisible()
  await page.keyboard.press('Escape')

  await page.getByRole('button', { name: 'Export' }).click()
  const ex = page.getByRole('dialog', { name: 'Export' })
  await ex.getByLabel('Format').selectOption('jsonl')
  const [download] = await Promise.all([page.waitForEvent('download'), ex.getByRole('link', { name: 'Download' }).click()])
  const lines = (await readFile(await download.path(), 'utf8')).trim().split('\n')
  const last = JSON.parse(lines[lines.length - 1])
  expect(last.seq).toBeGreaterThan(0)
  expect(last.hash).toMatch(/^[0-9a-f]{64}$/)
  expect(last.prevHash).toMatch(/^[0-9a-f]{64}$/)
})

// O7: retention and legal hold. The admin keeps a group's deleted files
// for a number of days, and puts a hold on a member and releases it. What
// is kept and refused is TestRetentionPolicy's.
test('an admin keeps deleted files and puts a legal hold on a member', async ({ page, baseURL }, info) => {
  const t = await testGroup(baseURL!, info, 'tr')
  try {
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/security')
    await page.getByRole('button', { name: 'Add policy' }).click()
    const dialog = page.getByRole('dialog', { name: 'Add policy' })
    await dialog.getByLabel('For').selectOption({ label: t.name })
    await dialog.getByRole('switch', { name: 'Two-factor required' }).click()
    await dialog.getByLabel('Keep deleted files (days)').fill('90')
    await dialog.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('button', { name: new RegExp(t.name) })).toContainText('Deleted files kept 90 days')

    await page.goto('/admin/holds')
    await expect(page.getByRole('heading', { name: 'Legal holds', level: 1 })).toBeVisible()
    await page.getByRole('combobox', { name: 'Put a hold on' }).fill(t.who)
    await page.getByRole('option', { name: new RegExp(t.who, 'i') }).click()
    const hold = page.getByRole('dialog', { name: 'Legal hold' })
    await hold.getByLabel('Reason').fill(`Case ${t.who}`)
    await shot(page, info, 'org-hold-dialog')
    await hold.getByRole('button', { name: 'Put on hold' }).click()
    const row = page.getByRole('list', { name: 'Holds' }).getByRole('listitem').filter({ hasText: `Case ${t.who}` })
    await expect(row).toBeVisible()
    await shot(page, info, 'org-holds')
    await row.getByRole('button', { name: 'Release' }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Release' }).click()
    await expect(row).toHaveCount(0)

    // Deleted while the policy keeps their deleted files: the account
    // waits, disabled, until the days pass, and Undo brings it back.
    await page.goto('/admin/users')
    await page.getByLabel('Search users').fill(t.who)
    await page.getByRole('button', { name: new RegExp(t.who) }).first().click()
    // The dialog is titled with the display name, which capitalises the
    // username: matched without case.
    const ud = page.getByRole('dialog', { name: new RegExp(t.who, 'i') })
    await ud.getByRole('button', { name: 'Delete user' }).click()
    await page.getByRole('dialog', { name: 'Delete user' }).getByRole('button', { name: 'Delete user' }).click()
    await expect(page.getByText(/^Kept until /)).toBeVisible()
    await expect(ud.getByText(/^Deleted /)).toBeVisible()
    await expect(ud.getByRole('button', { name: 'Delete user' })).toHaveCount(0)
    await shot(page, info, 'org-user-deletion-kept')
    await ud.getByRole('button', { name: 'Close' }).click()
    await expect(page.getByRole('listitem').filter({ hasText: t.who }).getByText('Deleted', { exact: true })).toBeVisible()
    await page.getByRole('button', { name: new RegExp(t.who) }).first().click()
    await ud.getByRole('button', { name: 'Undo' }).click()
    await expect(ud.getByRole('switch', { name: 'Disabled' })).toHaveAttribute('aria-checked', 'false')
  } finally {
    await t.admin.call('DELETE', `/admin/security/policies/${t.id}`).catch(() => {})
    await t.admin.dispose()
  }
})

// O7 extended: an admin's legal hold on a space (its libraries' trash and
// versions kept, the space not deletable), put on from Legal holds and
// released. What is kept and refused, and the mail and Talk holds, are
// TestRetentionLibraries' and TestRetentionMailAndTalk's.
test('an admin puts a legal hold on a space', async ({ page, baseURL }, info) => {
  const title = unique(info, 'Records ')
  const admin = await api(baseURL!, 'admin', adminPassword())
  const space = await admin.call('POST', '/spaces', { title, template: 'blank' }) as { id: number }
  try {
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/holds')
    await expect(page.getByRole('heading', { name: 'Legal holds', level: 1 })).toBeVisible()
    await page.getByRole('button', { name: 'Hold a space' }).click()
    await page.getByLabel('Hold a space').selectOption({ label: title })
    const hold = page.getByRole('dialog', { name: 'Legal hold' })
    await expect(hold).toContainText(title)
    await hold.getByLabel('Reason').fill(`Case ${title}`)
    await shot(page, info, 'org-space-hold-dialog')
    await hold.getByRole('button', { name: 'Put on hold' }).click()
    const row = page.getByRole('list', { name: 'Held spaces' }).getByRole('listitem').filter({ hasText: title })
    await expect(row).toContainText(`Case ${title}`)
    await shot(page, info, 'org-space-holds')
    const refused = await admin.call('DELETE', `/spaces/${space.id}`).then(() => 'deleted', (e: Error) => e.message)
    expect(refused).toContain('409')
    await row.getByRole('button', { name: 'Release' }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Release' }).click()
    await expect(row).toHaveCount(0)
  } finally {
    await admin.call('DELETE', `/admin/holds/spaces/${space.id}`).catch(() => {})
    await admin.call('DELETE', `/spaces/${space.id}`).catch(() => {})
    await admin.dispose()
  }
})

// O8: the AI policy as the admin sets it: web search off, files kept out,
// the provider's agreement noted; switched off, the rest goes. What a
// turn is refused or narrowed to is TestAIPolicy's.
test('an admin limits the Copilot for a group', async ({ page, baseURL }, info) => {
  const t = await testGroup(baseURL!, info, 'tc')
  try {
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/security')
    await page.getByRole('button', { name: 'Add policy' }).click()
    const dialog = page.getByRole('dialog', { name: 'Add policy' })
    await dialog.getByLabel('For').selectOption({ label: t.name })
    await dialog.getByRole('switch', { name: 'Two-factor required' }).click()
    await dialog.getByRole('switch', { name: 'Web search' }).click()
    await dialog.getByRole('group', { name: 'Copilot may reach' }).getByLabel('Files').uncheck()
    await expect(dialog.getByText("Health data needs an agreement with each model's provider (a BAA or a DPA).")).toBeVisible()
    await shot(page, info, 'org-policy-ai')
    await dialog.getByRole('button', { name: 'Save' }).click()
    const row = page.getByRole('button', { name: new RegExp(t.name) })
    await expect(row).toContainText('No web search · Copilot kept out of files')
    await row.click()
    const edit = page.getByRole('dialog', { name: t.name })
    await edit.getByRole('switch', { name: 'Copilot' }).click()
    await expect(edit.getByRole('switch', { name: 'Web search' })).toHaveCount(0)
    await edit.getByRole('button', { name: 'Save' }).click()
    await expect(row).toContainText('Copilot off')
    await shot(page, info, 'org-security-ai')
  } finally {
    await t.admin.call('DELETE', `/admin/security/policies/${t.id}`).catch(() => {})
    await t.admin.dispose()
  }
})

// O9: remote wipe. An admin wipes a member's devices from their account
// dialog; the member wipes their own from Settings, Sessions, and is
// signed out. That the apps are told device_wiped, and that sync devices
// and app passwords end, is TestWipe's.
test('an admin and a member wipe the member\'s devices', async ({ page, browser, baseURL }, info) => {
  const who = unique(info, 'tw')
  await makeUser(baseURL!, who, { displayName: 'Wanda Wipe' })
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/users')
  await page.getByLabel('Search users').fill(who)
  await page.getByRole('button', { name: new RegExp(who) }).click()
  const ud = page.getByRole('dialog', { name: 'Wanda Wipe' })
  await ud.getByRole('button', { name: 'Wipe', exact: true }).click()
  await shot(page, info, 'org-wipe-ask')
  await page.getByRole('dialog').getByRole('button', { name: 'Wipe devices' }).click()
  await expect(page.getByText('Signed out everywhere')).toBeVisible()

  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const p = await ctx.newPage()
  await signIn(p, who, password)
  await signedIn(p)
  await p.goto('/settings/sessions')
  await p.getByRole('button', { name: 'Wipe all my devices' }).click()
  await shot(p, info, 'org-wipe-self')
  await p.getByRole('dialog').getByRole('button', { name: 'Wipe', exact: true }).click()
  await expect(p.getByLabel('Username or email')).toBeVisible()
  await ctx.close()
})

// O10: SCIM provisioning. The admin switches it on and makes a token
// (shown once); a directory with it makes an account; switched off, the
// token stops working. Every resource and PATCH shape is TestSCIM's.
test('an admin switches on SCIM provisioning and a directory makes an account', async ({ page, baseURL, playwright }, info) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/signin')
  const part = page.getByRole('region', { name: 'Provisioning' })
  const sw = part.getByRole('switch', { name: 'Accounts and groups from the directory' })
  if ((await sw.getAttribute('aria-checked')) !== 'true') await sw.click()
  await expect(sw).toHaveAttribute('aria-checked', 'true')
  await part.getByRole('button', { name: /token/ }).click()
  const ok = page.getByRole('dialog').getByRole('button', { name: 'New token' })
  if (await ok.count()) await ok.click()
  const token = (await part.getByLabel('Token').textContent())!.trim()
  expect(token).toMatch(/^hscim_/)
  await part.scrollIntoViewIfNeeded()
  await shot(page, info, 'org-scim')
  const dir = await playwright.request.newContext({ baseURL, extraHTTPHeaders: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/scim+json' } })
  try {
    const name = `${unique(info, 'scim')}@example.org`
    const made = await dir.post('/api/v1/scim/v2/Users', { data: { userName: name, displayName: 'Sam Scim', active: true } })
    expect(made.status(), await made.text()).toBe(201)
    const id = (await made.json()).id
    expect((await dir.delete(`/api/v1/scim/v2/Users/${id}`)).status()).toBe(204)
  } finally {
    await sw.click()
    await expect(sw).toHaveAttribute('aria-checked', 'false')
    expect((await dir.get('/api/v1/scim/v2/Users')).status()).toBe(401)
    await dir.dispose()
  }
})

// O11: the regulated preset says what it sets before it is applied. It is
// not applied here: everyone's policy would hold every other test's
// people to two-factor and a 15-minute idle limit mid-run. Applying it,
// and that every value stays editable, is TestRegulatedPreset's.
test('the regulated preset says what it sets', async ({ page }, info) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/security')
  await page.getByRole('button', { name: 'Regulated preset' }).click()
  const d = page.getByRole('dialog', { name: 'Regulated preset' })
  const lines = d.getByRole('list', { name: 'What it sets' })
  await expect(lines.getByRole('listitem').first()).toContainText('Two-factor required')
  await expect(lines).toContainText('Reads audited; audit entries kept 6 years')
  await expect(d.getByRole('button', { name: 'Apply to everyone' })).toBeVisible()
  await shot(page, info, 'org-regulated')
})
