// Passwords (phase 8): every screen and control at both widths, against
// the throwaway Vaultwarden that scripts/test.sh --keep starts. All the
// entries are made up. The vault's cryptography runs in the page; the
// tests also check that no secret ever reaches Hearth's server in the
// clear (every request captured) nor its database.
import { execFileSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { expect, test, type BrowserContext, type Page, type TestInfo } from '@playwright/test'
import { makeAccount } from '../src/screens/passwords/bw/account'
import { b64 } from '../src/screens/passwords/bw/bytes'
import { moveToV2, nodeArgon2, withTestPair } from '../src/screens/passwords/bw/testing.node'
import { api, isPhone, makeUser, nav, password, shot, signIn, signedIn, signOut, totp, unique, watchPolicy } from './helpers'

test.skip(!process.env.TEST_VAULTWARDEN_URL, 'no test Vaultwarden (scripts/test.sh --keep)')

const VAULT_PW = 'Fake vault pass phrase 1'
// Made-up secrets the tests type; none may ever reach Hearth in the clear.
const SECRETS = ['Fake-Login-Pa55word!', 'JBSWY3DPEHPK3PXP', '4111111111111111', 'pin-0420-fake', 'nothing real in this note', VAULT_PW]

// phrase matches a generated passphrase of five words joined by "-". A
// word of the EFF list may hold a hyphen itself (drop-down, felt-tip,
// t-shirt, yo-yo: 4 of its 7,776), so "word" is a plain word or one of
// those; matching [a-z]+ alone failed about one run in 300 (main,
// 2026-12-01: "Swoop-Battalion-Announcer-T-shirt-Parched").
function phrase(capital: boolean): RegExp {
  const plain = capital ? '[A-Z][a-z]+' : '[a-z]+'
  const hyphened = readFileSync(new URL('../src/screens/passwords/bw/eff-large-wordlist.txt', import.meta.url), 'utf8')
    .split('\n').filter((w) => w.includes('-'))
    .map((w) => (capital ? w[0].toUpperCase() + w.slice(1) : w))
  const word = `(?:${[...hyphened, plain].join('|')})`
  return new RegExp(`^${word}(-${word}){4}$`)
}

// capture records every request the page sends to Hearth (URL and body).
function capture(page: Page): string[] {
  const seen: string[] = []
  page.on('request', (r) => {
    if (new URL(r.url()).pathname.startsWith('/api/')) seen.push(`${r.method()} ${r.url()}\n${r.postData() ?? ''}`)
  })
  return seen
}

function expectNoSecrets(sent: string[], secrets = SECRETS) {
  expect(sent.length).toBeGreaterThan(5)
  for (const s of secrets) {
    for (const form of [s, Buffer.from(s).toString('base64'), encodeURIComponent(s)]) {
      expect(sent.filter((x) => x.includes(form)), `"${s}" was sent to Hearth`).toEqual([])
    }
  }
}

// navOf opens Passwords' navigation (an overlay on a phone, where an
// open item covers the list and its toggle: back to the list first).
async function navOf(page: Page) {
  const back = page.getByRole('button', { name: 'Back to the list' })
  const n = page.getByRole('navigation', { name: 'Passwords', exact: true })
  const toggle = page.getByRole('button', { name: 'Open navigation' })
  await expect(n.or(toggle).or(back).first()).toBeVisible()
  // The item may be closing already (after a delete): then there is no back.
  if (await back.isVisible()) await back.click({ timeout: 3_000 }).catch(() => {})
  return nav(page, 'Passwords')
}

async function newUserWithVault(page: Page, info: TestInfo, base: string, signinUnlock = true) {
  const name = unique(info, base)
  await makeUser(info.project.use.baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/passwords')
  await expect(page.getByRole('heading', { name: 'Set up Passwords' })).toBeVisible()
  await page.getByLabel('Vault password', { exact: true }).fill(VAULT_PW)
  await page.getByLabel('Repeat the vault password').fill(VAULT_PW)
  if (!signinUnlock) await page.getByRole('switch', { name: "Unlock with Hearth's sign-in", exact: true }).click()
  await page.getByRole('button', { name: 'Create vault' }).click()
  await expect(page.getByRole('heading', { name: 'All items', level: 1 })).toBeVisible({ timeout: 30_000 })
  return name
}

async function newItem(page: Page, type: 'Login' | 'Card' | 'Identity' | 'Secure note') {
  await (await navOf(page)).getByRole('button', { name: 'New item' }).click()
  await page.getByRole('menuitem', { name: type }).click()
}

async function save(page: Page) {
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Edit' })).toBeVisible()
}

// The clipboard, read back by the test. Chromium grants the permissions
// and reads the real clipboard. Playwright's WebKit knows neither
// permission ("Unknown permission: clipboard-write") and cannot read the
// clipboard without Safari's paste prompt, so there the page's own
// writes are recorded as navigator.clipboard.writeText accepts them (the
// engine's own write still runs, so a refused one shows) and the last one
// is the clipboard's content. What Passwords copies and when it clears it is
// tested the same in both.
const chromium = (info: TestInfo) => (info.project.use.browserName ?? info.project.use.defaultBrowserType) === 'chromium'
async function grantClipboard(ctx: BrowserContext, info: TestInfo) {
  if (chromium(info)) {
    await ctx.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: info.project.use.baseURL! })
    return
  }
  await ctx.addInitScript(() => {
    const w = window as unknown as { __copied: string[] }
    w.__copied = []
    const write = navigator.clipboard.writeText.bind(navigator.clipboard)
    // Recorded once the engine accepted the write: a write Safari refuses
    // (no user gesture, as a timer's clearing could be) is not counted.
    navigator.clipboard.writeText = (text: string) => write(text).then(() => { w.__copied.push(text) })
  })
}
const clipboard = (page: Page) => (chromium(test.info())
  ? page.evaluate(() => navigator.clipboard.readText())
  : page.evaluate(() => (window as unknown as { __copied: string[] }).__copied.at(-1) ?? ''))

test('set up a vault, every kind of item, generator, search, trash', async ({ page, context }, info) => {
  test.setTimeout(240_000)
  const policy = watchPolicy(page)
  const sent = capture(page)
  await grantClipboard(context, info)
  const name = unique(info, 'pwa')
  await makeUser(info.project.use.baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/passwords')
  await expect(page.getByRole('heading', { name: 'Set up Passwords' })).toBeVisible()
  await shot(page, info, 'passwords-setup')
  // A short password is refused before anything is made.
  await page.getByLabel('Vault password', { exact: true }).fill('short')
  await expect(page.getByText('At least 12 characters')).toBeVisible()
  await page.getByLabel('Vault password', { exact: true }).fill(VAULT_PW)
  await page.getByLabel('Repeat the vault password').fill(VAULT_PW)
  await page.getByRole('button', { name: 'Create vault' }).click()
  await expect(page.getByRole('heading', { name: 'All items', level: 1 })).toBeVisible({ timeout: 30_000 })
  await shot(page, info, 'passwords-empty')

  // A folder.
  const n = await navOf(page)
  await n.getByRole('button', { name: 'New folder' }).click()
  await page.getByRole('dialog').getByLabel('Name').fill('Fake work')
  await page.getByRole('dialog').getByRole('button', { name: 'Save' }).click()
  await expect((await navOf(page)).getByRole('link', { name: /^Fake work/ })).toBeVisible()
  if (isPhone(info)) await page.keyboard.press('Escape')

  // A login with every part: generated password, TOTP, websites, custom
  // fields.
  await newItem(page, 'Login')
  await page.getByLabel('Name', { exact: true }).fill('Fake mail account')
  await page.getByLabel('Folder', { exact: true }).selectOption({ label: 'Fake work' })
  await page.getByLabel('User name', { exact: true }).fill('ada@example.test')
  await page.getByRole('button', { name: 'Generate a password' }).click()
  const gen = page.getByRole('dialog', { name: 'Generator' })
  await expect(gen.getByLabel('Generated')).toHaveText(/.{20}/)
  await gen.getByRole('tab', { name: 'Passphrase' }).click()
  await expect(gen.getByLabel('Generated')).toHaveText(phrase(false))
  await gen.getByLabel('Capitalise').check()
  await expect(gen.getByLabel('Generated')).toHaveText(phrase(true))
  await shot(page, info, 'passwords-generator-dialog')
  await gen.getByRole('button', { name: 'Use' }).click()
  await expect(page.getByLabel('Password', { exact: true })).toHaveValue(/^[A-Z][a-z]+-/)
  await page.getByLabel('Password', { exact: true }).fill(SECRETS[0])
  await expect(page.getByText('Strong')).toBeVisible()
  await page.getByLabel('Authenticator key (TOTP)').fill(SECRETS[1])
  await page.getByRole('button', { name: 'Add website' }).click()
  await page.getByRole('textbox', { name: 'Website 1' }).fill('https://mail.example.test/login')
  await page.getByLabel('Match for website 1').selectOption({ label: 'Host' })
  await page.getByRole('button', { name: 'Add field' }).click()
  await page.getByLabel('Field 1 name').fill('PIN')
  await page.getByLabel('Field 1 kind').selectOption({ label: 'Hidden' })
  await page.getByLabel('Field 1 value').fill(SECRETS[3])
  await page.getByRole('textbox', { name: 'Notes' }).fill('Made up for the test')
  await shot(page, info, 'passwords-editor-login')
  await save(page)
  const view = page.getByRole('article', { name: 'Fake mail account' })
  await expect(view.getByText('ada@example.test')).toBeVisible()
  await expect(view.getByText(SECRETS[0])).toHaveCount(0)
  // The one-time code, live, with its countdown.
  await expect(view.getByText(/^\d{3} \d{3}$/)).toBeVisible()
  await expect(view.getByLabel(/seconds left/)).toBeVisible()
  await view.getByRole('button', { name: 'Show password' }).click()
  await expect(view.getByText(SECRETS[0])).toBeVisible()
  await shot(page, info, 'passwords-item-login')
  await view.getByRole('button', { name: 'Hide password' }).click()
  await view.getByRole('button', { name: 'Copy password' }).click()
  await expect.poll(() => clipboard(page)).toBe(SECRETS[0])
  await view.getByRole('button', { name: 'Copy one-time code' }).click()
  await expect.poll(() => clipboard(page)).toMatch(/^\d{6}$/)
  await expect(view.getByRole('link', { name: 'https://mail.example.test/login', exact: true })).toHaveAttribute('href', 'https://mail.example.test/login')

  // Edit: a new password puts the old one in the history.
  await view.getByRole('button', { name: 'Edit' }).click()
  await page.getByLabel('Password', { exact: true }).fill('Second-Fake-Pa55!')
  await save(page)
  await view.getByRole('button', { name: 'Password history' }).click()
  const hist = page.getByRole('dialog', { name: 'Password history' })
  await hist.getByRole('button', { name: /^Show/ }).click()
  await expect(hist.getByText(SECRETS[0])).toBeVisible()
  await shot(page, info, 'passwords-history')
  await hist.getByRole('button', { name: 'Close' }).click()

  // Favourite.
  await view.getByRole('button', { name: 'Add to favourites' }).click()
  await expect(view.getByRole('button', { name: 'Remove from favourites' })).toBeVisible()

  // A card, an identity and a secure note.
  await newItem(page, 'Card')
  await page.getByLabel('Name', { exact: true }).fill('Fake visa')
  await page.getByLabel('Cardholder name').fill('Ada Example')
  await page.getByLabel('Brand').fill('Visa')
  await page.getByLabel('Number').fill(SECRETS[2])
  await page.getByLabel('Expiry month').fill('7')
  await page.getByLabel('Expiry year').fill('2031')
  await page.getByLabel('Security code').fill('123')
  await save(page)
  await expect(page.getByRole('article', { name: 'Fake visa' }).getByText('Visa', { exact: true })).toBeVisible()
  await shot(page, info, 'passwords-item-card')
  await newItem(page, 'Identity')
  await page.getByLabel('Name', { exact: true }).fill('Fake identity')
  await page.getByLabel('First name').fill('Ada')
  await page.getByLabel('Last name').fill('Example')
  await page.getByLabel('City').fill('Lagos')
  await save(page)
  await newItem(page, 'Secure note')
  await page.getByLabel('Name', { exact: true }).fill('Fake note')
  await page.getByRole('textbox', { name: 'Notes' }).fill(SECRETS[4])
  await save(page)
  await shot(page, info, 'passwords-item-note')

  // The views.
  for (const [view, count] of [['Favourites', 1], ['Logins', 1], ['Cards', 1], ['Identities', 1], ['Secure notes', 1], ['Fake work', 1]] as const) {
    await (await navOf(page)).getByRole('link', { name: new RegExp(`^${view}`) }).click()
    await expect(page.getByRole('heading', { name: view, level: 1 })).toBeVisible()
    await expect(page.getByRole('list', { name: 'Items' }).getByRole('listitem')).toHaveCount(count)
  }
  await (await navOf(page)).getByRole('link', { name: /^All items/ }).click()
  await expect(page.getByRole('list', { name: 'Items' }).getByRole('listitem')).toHaveCount(4)
  await shot(page, info, 'passwords-list')

  // Search over the decrypted items, as one types.
  await page.getByLabel('Search the vault').fill('lagos')
  await expect(page.getByRole('list', { name: 'Items' }).getByRole('listitem')).toHaveCount(1)
  await expect(page.getByRole('list', { name: 'Items' })).toContainText('Fake identity')
  await page.getByLabel('Search the vault').fill('')
  // The header's search finds items while the vault is unlocked.
  if (isPhone(info)) await page.getByRole('button', { name: 'Search' }).click()
  await page.getByRole('combobox', { name: 'Search' }).fill('fake visa')
  await expect(page.getByRole('option', { name: /Fake visa/ })).toBeVisible()
  await shot(page, info, 'passwords-header-search')
  await page.getByRole('option', { name: /Fake visa/ }).click()
  await expect(page.getByRole('article', { name: 'Fake visa' })).toBeVisible()

  // Trash, restore, delete for good.
  const card = page.getByRole('article', { name: 'Fake visa' })
  await card.getByRole('button', { name: 'More' }).click()
  await page.getByRole('menuitem', { name: 'Move to trash' }).click()
  await (await navOf(page)).getByRole('link', { name: /^Trash/ }).click()
  await page.getByRole('list', { name: 'Items' }).getByRole('link', { name: /Fake visa/ }).click()
  await expect(page.getByText('In the trash')).toBeVisible()
  await shot(page, info, 'passwords-trash')
  await page.getByRole('article', { name: 'Fake visa' }).getByRole('button', { name: 'Restore' }).click()
  await expect(page.getByText('In the trash')).toHaveCount(0)
  await page.getByRole('article', { name: 'Fake visa' }).getByRole('button', { name: 'More' }).click()
  await page.getByRole('menuitem', { name: 'Move to trash' }).click()
  await (await navOf(page)).getByRole('link', { name: /^Trash/ }).click()
  await page.getByRole('list', { name: 'Items' }).getByRole('link', { name: /Fake visa/ }).click()
  await page.getByRole('article', { name: 'Fake visa' }).getByRole('button', { name: 'More' }).click()
  await page.getByRole('menuitem', { name: 'Delete for good' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Delete for good' }).click()
  await expect(page.getByText('Trash is empty')).toBeVisible()

  // An attachment, up and down again.
  await (await navOf(page)).getByRole('link', { name: /^All items/ }).click()
  await page.getByRole('list', { name: 'Items' }).getByRole('link', { name: /Fake note/ }).click()
  await page.getByRole('article', { name: 'Fake note' }).locator('input[type=file]').setInputFiles({ name: 'fake-recovery-codes.txt', mimeType: 'text/plain', buffer: Buffer.from('made-up codes 1234') })
  await expect(page.getByText('fake-recovery-codes.txt')).toBeVisible()
  const download = page.waitForEvent('download')
  await page.getByRole('button', { name: 'Download fake-recovery-codes.txt' }).click()
  expect(readFileSync(await (await download).path()).toString()).toBe('made-up codes 1234')

  // The generator page.
  await (await navOf(page)).getByRole('link', { name: 'Generator' }).click()
  // The kind last used stays (the dialog's passphrase).
  await expect(page.getByRole('tab', { name: 'Passphrase' })).toHaveAttribute('aria-selected', 'true')
  await page.getByRole('tab', { name: 'Password' }).click()
  await expect(page.getByLabel('Generated')).toHaveText(/.{20}/)
  // Typed a digit at a time, as a person does.
  await page.getByLabel('Length').last().fill('')
  await page.getByLabel('Length').last().pressSequentially('32')
  await expect(page.getByLabel('Generated')).toHaveText(/^.{32}$/)
  await page.getByLabel('!@#$%^&*').uncheck()
  await expect(page.getByLabel('Generated')).toHaveText(/^[A-Za-z0-9]{32}$/)
  await shot(page, info, 'passwords-generator')

  expectNoSecrets(sent)
  expect(policy).toEqual([])
})

test('settings, lock and unlock both ways, import and export', async ({ page }, info) => {
  test.setTimeout(240_000)
  const sent = capture(page)
  await newUserWithVault(page, info, 'pwb')
  await (await navOf(page)).getByRole('link', { name: 'Passwords settings' }).click()
  await expect(page.getByRole('heading', { name: 'Passwords settings' })).toBeVisible()
  await expect(page.getByText(process.env.TEST_VAULTWARDEN_PUBLIC_URL!)).toBeVisible()
  await shot(page, info, 'passwords-settings')

  // Import made-up exports in the documented formats.
  const nc = JSON.stringify({
    version: 3, encrypted: false,
    folders: [{ id: 'f1', label: 'Fake bank', parent: '00000000-0000-0000-0000-000000000000' }, { id: 'f2', label: 'Cards', parent: 'f1' }],
    tags: [{ id: 't1', label: 'money' }],
    passwords: [
      { label: 'Fake online bank', username: 'ada', password: 'Nc-Fake-Pa55', url: 'https://bank.example.test', notes: 'made up', folder: 'f2', favorite: true, tags: ['t1'],
        customFields: [{ label: 'Security answer', type: 'secret', value: 'fake-answer' }, { label: 'Branch', type: 'text', value: 'Ikeja' }] },
      { label: 'Fake router', username: 'admin', password: 'Router-Fake-1', url: '', notes: '', folder: '00000000-0000-0000-0000-000000000000', favorite: false, tags: [], customFields: [] },
    ],
  })
  const imp = page.getByLabel('Export file')
  await imp.setInputFiles({ name: 'Passwords.json', mimeType: 'application/json', buffer: Buffer.from(nc) })
  await expect(page.getByText(/2 items · Passwords export \(JSON\) · 1 folders/)).toBeVisible()
  await shot(page, info, 'passwords-import')
  await page.getByRole('button', { name: 'Import 2 items' }).click()
  await expect(page.getByText('2 imported').first()).toBeVisible()
  const csv = '"Label","Username","Password","Notes","Url","Custom Fields","Folder Label","Tag Labels","Favorite","Edited","Id","Revision","Folder Id"\n' +
    '"Fake forum","ada","Csv-Fake-Pa55","","https://forum.example.test","PIN, secret: 9999","Fake bank","money","false","2026-01-01","x","y","z"\n'
  await imp.setInputFiles({ name: 'Passwords.csv', mimeType: 'text/csv', buffer: Buffer.from(csv) })
  await page.getByRole('button', { name: 'Import 1 items' }).click()
  await expect(page.getByText('1 imported').first()).toBeVisible()
  const bwcsv = 'folder,favorite,type,name,notes,fields,reprompt,login_uri,login_username,login_password,login_totp\n,1,login,Fake shop,,Size: M,0,https://shop.example.test,ada,Bw-Fake-Pa55,\n,,note,Fake wifi note,The wifi is fake,,0,,,,\n'
  await imp.setInputFiles({ name: 'bitwarden.csv', mimeType: 'text/csv', buffer: Buffer.from(bwcsv) })
  await page.getByRole('button', { name: 'Import 2 items' }).click()
  await expect(page.getByText('2 imported').first()).toBeVisible()
  await (await navOf(page)).getByRole('link', { name: /^All items/ }).click()
  await expect(page.getByRole('list', { name: 'Items' }).getByRole('listitem')).toHaveCount(5)
  await page.getByRole('list', { name: 'Items' }).getByRole('link', { name: /Fake online bank/ }).click()
  const bank = page.getByRole('article', { name: 'Fake online bank' })
  await expect(bank.getByText('Fake bank/Cards')).toBeVisible()
  await expect(bank.getByText('Security answer')).toBeVisible()
  await expect(bank.getByText('money')).toBeVisible()

  // Export, with a password, then import that file again (as another
  // account would), and plain.
  await (await navOf(page)).getByRole('link', { name: 'Passwords settings' }).click()
  await page.getByLabel('File password', { exact: true }).fill('Fake export pass 1')
  await page.getByLabel('Repeat the file password').fill('Fake export pass 1')
  let dl = page.waitForEvent('download')
  await page.getByRole('button', { name: 'Export', exact: true }).click()
  const prot = readFileSync(await (await dl).path()).toString()
  expect(JSON.parse(prot)).toMatchObject({ encrypted: true, passwordProtected: true, kdfType: 0, kdfIterations: 600000 })
  expect(prot).not.toContain('Nc-Fake-Pa55')
  await imp.setInputFiles({ name: 'export.json', mimeType: 'application/json', buffer: Buffer.from(prot) })
  await page.getByLabel("The file's password").fill('Fake export pass 1')
  await page.getByRole('button', { name: 'Open', exact: true }).click()
  await expect(page.getByText(/5 items · Bitwarden \(password-protected JSON\)/)).toBeVisible()
  await page.getByRole('tab', { name: 'Not encrypted' }).click()
  await expect(page.getByText('Anyone with this file can read every password in it.')).toBeVisible()
  dl = page.waitForEvent('download')
  await page.getByRole('button', { name: 'Export', exact: true }).click()
  const plain = JSON.parse(readFileSync(await (await dl).path()).toString())
  expect(plain.encrypted).toBe(false)
  expect(plain.items.map((i: { name: string }) => i.name).sort()).toEqual(['Fake forum', 'Fake online bank', 'Fake router', 'Fake shop', 'Fake wifi note'])

  // Settings: auto-lock and clipboard choices are kept, also when the
  // second is changed before the first is saved (its answer held back
  // here): the second change used to send the first setting's old value
  // and undo it (failed now and then on the x86 test machine).
  let release = () => {}
  const held = new Promise<void>((ok) => { release = ok })
  let puts = 0
  await page.route('**/api/v1/passwords/settings', async (r) => {
    if (r.request().method() === 'PUT' && ++puts === 1) await held
    await r.continue()
  })
  await page.getByLabel('Lock after').selectOption({ label: '5 min without use' })
  await page.getByLabel('Clear copied values').selectOption({ label: 'After 10 s' })
  // Both saved before the reload, which would cut the second off (a trace
  // in Safari's engine: cancelled 4 ms after it was sent).
  let answered = 0
  page.on('response', (r) => { if (r.url().endsWith('/api/v1/passwords/settings') && r.request().method() === 'PUT') answered++ })
  release()
  await expect.poll(() => answered).toBe(2)
  await expect(page.getByLabel('Lock after')).toHaveValue('5')
  await expect(page.getByLabel('Clear copied values')).toHaveValue('10')
  await page.reload()
  await (await navOf(page)).getByRole('link', { name: 'Passwords settings' }).click().catch(() => {})
  await expect(page.getByLabel('Lock after')).toHaveValue('5')
  await expect(page.getByLabel('Clear copied values')).toHaveValue('10')

  // Lock, then unlock with Hearth's sign-in; lock, then with the vault
  // password (a wrong one first).
  await (await navOf(page)).getByRole('button', { name: 'Lock' }).click()
  await expect(page.getByRole('heading', { name: 'Passwords is locked' })).toBeVisible()
  await shot(page, info, 'passwords-locked')
  // Locked: the header's search knows nothing of the vault.
  if (isPhone(info)) await page.getByRole('button', { name: 'Search' }).click()
  await page.getByRole('combobox', { name: 'Search' }).fill('fake router')
  await expect(page.getByRole('option', { name: /Fake router/ })).toHaveCount(0)
  await page.keyboard.press('Escape')
  if (isPhone(info) && (await page.getByRole('button', { name: 'Close search' }).isVisible())) await page.getByRole('button', { name: 'Close search' }).click()
  await page.getByRole('button', { name: 'Unlock', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'All items', level: 1 })).toBeVisible()
  await (await navOf(page)).getByRole('button', { name: 'Lock' }).click()
  await page.getByLabel('Vault password').fill('Not the vault password')
  await page.getByRole('button', { name: 'Unlock with vault password' }).click()
  await expect(page.getByText('Wrong vault password')).toBeVisible()
  await page.getByLabel('Vault password').fill(VAULT_PW)
  await page.getByRole('button', { name: 'Unlock with vault password' }).click()
  await expect(page.getByRole('heading', { name: 'All items', level: 1 })).toBeVisible()

  // A reload opens with Hearth's sign-in by itself.
  await page.reload()
  await expect(page.getByRole('heading', { name: 'All items', level: 1 })).toBeVisible()

  // Turned off: only the vault password opens it, after a reload too.
  await (await navOf(page)).getByRole('link', { name: 'Passwords settings' }).click()
  await page.getByRole('switch', { name: "Unlock with Hearth's sign-in", exact: true }).click()
  await expect(page.getByRole('switch', { name: "Unlock with Hearth's sign-in", exact: true })).toHaveAttribute('aria-checked', 'false')
  await page.goto('/passwords')
  await expect(page.getByRole('heading', { name: 'Passwords is locked' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Unlock', exact: true })).toHaveCount(0)
  await shot(page, info, 'passwords-locked-password-only')
  await page.getByLabel('Vault password').fill(VAULT_PW)
  await page.getByRole('button', { name: 'Unlock with vault password' }).click()
  await expect(page.getByRole('heading', { name: 'All items', level: 1 })).toBeVisible()

  // A new vault password: the old one stops working.
  await (await navOf(page)).getByRole('link', { name: 'Passwords settings' }).click()
  await page.getByLabel('Current vault password').fill(VAULT_PW)
  await page.getByLabel('New vault password', { exact: true }).fill('Fake new vault pass 2')
  await page.getByLabel('Repeat the new vault password').fill('Fake new vault pass 2')
  await page.getByRole('button', { name: 'Change vault password' }).click()
  await expect(page.getByText('Vault password changed')).toBeVisible()
  await (await navOf(page)).getByRole('button', { name: 'Lock' }).click()
  await page.getByLabel('Vault password').fill(VAULT_PW)
  await page.getByRole('button', { name: 'Unlock with vault password' }).click()
  await expect(page.getByText('Wrong vault password')).toBeVisible()
  await page.getByLabel('Vault password').fill('Fake new vault pass 2')
  await page.getByRole('button', { name: 'Unlock with vault password' }).click()
  await expect(page.getByRole('heading', { name: 'All items', level: 1 })).toBeVisible()

  expectNoSecrets(sent, [...SECRETS, 'Nc-Fake-Pa55', 'fake-answer', 'Csv-Fake-Pa55', 'Bw-Fake-Pa55', 'Fake export pass 1', 'Fake new vault pass 2'])
})

// Two-factor, the owner's choice (decisions.md, "Passwords: two-factor is
// the owner's choice"): "Require two-factor to unlock with Hearth's
// sign-in" pointing to Security without a second factor, refusing the
// sign-in unlock to a password-only session and offering it again after a
// sign-in with a code; then two-step login for Bitwarden's apps on (QR,
// code, recovery code once) and off. The server's rule itself is tested in
// Go (internal/passwords, internal/httpapi).
test('two-factor: the sign-in unlock and Bitwarden apps', async ({ page, baseURL }, info) => {
  test.setTimeout(300_000)
  const sent = capture(page)
  const name = await newUserWithVault(page, info, 'pw2f')
  const settings = async () => {
    await (await navOf(page)).getByRole('link', { name: 'Passwords settings' }).click()
    await expect(page.getByRole('heading', { name: 'Two-factor' })).toBeVisible()
  }
  await settings()
  const require2fa = page.getByRole('switch', { name: "Require two-factor to unlock with Hearth's sign-in" })
  await expect(require2fa).toHaveAttribute('aria-checked', 'false')
  for (const method of ['Authenticator app', 'Security keys']) await expect(page.getByRole('group', { name: method }).getByText('Off', { exact: true })).toBeVisible()
  await page.getByRole('heading', { name: 'Two-factor' }).scrollIntoViewIfNeeded()
  await shot(page, info, 'passwords-two-factor')

  // No second factor yet: pointed to Security, nothing changed.
  await require2fa.click()
  await expect(page.getByRole('status').getByRole('link', { name: 'Settings, Security' })).toBeVisible()
  await expect(require2fa).toHaveAttribute('aria-checked', 'false')
  await shot(page, info, 'passwords-two-factor-setup-first')

  // An authenticator app for the Hearth account (this browser's session
  // stays a password-only sign-in).
  const acct = await api(baseURL!, name, password)
  const setup = await acct.call('POST', '/me/totp/begin') as { secret: string }
  await acct.call('POST', '/me/totp/confirm', { code: totp(setup.secret) })
  await acct.dispose()
  await page.reload()
  await expect(page.getByRole('heading', { name: 'Passwords settings' })).toBeVisible({ timeout: 30_000 })
  await require2fa.click()
  await expect(require2fa).toHaveAttribute('aria-checked', 'true')

  // Locked: this sign-in did not use two-factor, so only the vault password.
  await (await navOf(page)).getByRole('button', { name: 'Lock' }).click()
  await expect(page.getByRole('heading', { name: 'Passwords is locked' })).toBeVisible()
  await expect(page.getByText('This sign-in did not use two-factor, so the vault password is needed.')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Unlock', exact: true })).toHaveCount(0)
  await shot(page, info, 'passwords-locked-needs-two-factor')
  await page.getByLabel('Vault password').fill(VAULT_PW)
  await page.getByRole('button', { name: 'Unlock with vault password' }).click()
  await expect(page.getByRole('heading', { name: 'All items', level: 1 })).toBeVisible()
  // Its server refuses the key to this session too.
  const refused = await page.evaluate(async () => {
    const csrf = (await (await fetch('/api/v1/auth/me')).json()).csrf
    return (await fetch('/api/v1/passwords/unlock', { method: 'POST', headers: { 'X-CSRF-Token': csrf } })).status
  })
  expect(refused).toBe(403)

  // Off again from this session, with the open vault's key; then on.
  await settings()
  await require2fa.click()
  await expect(require2fa).toHaveAttribute('aria-checked', 'false')
  await require2fa.click()
  await expect(require2fa).toHaveAttribute('aria-checked', 'true')

  // A sign-in with the code: the vault opens with Hearth's sign-in again.
  await signOut(page)
  await signIn(page, name, password)
  await page.getByLabel('Code').fill(totp(setup.secret, 1))
  await page.getByRole('button', { name: 'Verify' }).click()
  await signedIn(page)
  await page.goto('/passwords')
  await expect(page.getByRole('heading', { name: 'All items', level: 1 })).toBeVisible({ timeout: 30_000 })

  // Two-step login for Bitwarden's apps with an authenticator app: a
  // wrong vault password, then the QR code and a code from it, then the
  // recovery code once.
  await settings()
  const app = page.getByRole('group', { name: 'Authenticator app' })
  await app.getByRole('button', { name: 'Turn on' }).click()
  const on = page.getByRole('dialog', { name: 'Authenticator app' })
  await on.getByLabel('Vault password').fill('Not the vault password')
  await on.getByRole('button', { name: 'Continue' }).click()
  await expect(on.getByText('Wrong vault password')).toBeVisible()
  await on.getByLabel('Vault password').fill(VAULT_PW)
  await on.getByRole('button', { name: 'Continue' }).click()
  await expect(on.getByRole('img', { name: 'QR code for the authenticator app' })).toBeVisible()
  await shot(page, info, 'passwords-two-step-qr')
  const secret = (await on.getByLabel('Secret').textContent())!
  await on.getByLabel('Code').fill('000000')
  await on.getByRole('button', { name: 'Turn on' }).click()
  await expect(on.getByText('That code is not right. Try the next one')).toBeVisible()
  await on.getByLabel('Code').fill(totp(secret))
  await on.getByRole('button', { name: 'Turn on' }).click()
  const recovery = on.getByLabel('Recovery code')
  await expect(recovery).toHaveText(/^([A-Z2-7]{4} ){7}[A-Z2-7]{4}$/)
  await shot(page, info, 'passwords-two-step-recovery')
  await on.getByRole('button', { name: 'Done' }).click()
  await expect(app.getByText('On', { exact: true })).toBeVisible()
  await shot(page, info, 'passwords-two-factor-on')

  // Reopened, the page reads the state from the server.
  await page.reload()
  await settings()
  await expect(app.getByText('On', { exact: true })).toBeVisible()
  await expect(page.getByRole('group', { name: 'Security keys' }).getByText('Off', { exact: true })).toBeVisible()
  await app.getByRole('button', { name: 'Turn off' }).click()
  const off = page.getByRole('dialog', { name: 'Turn off the authenticator app' })
  await off.getByLabel('Vault password').fill(VAULT_PW)
  await off.getByRole('button', { name: 'Turn off' }).click()
  await expect(app.getByText('Off', { exact: true })).toBeVisible()

  expectNoSecrets(sent)
})

// Security keys for Bitwarden's apps (decisions.md, "Passwords: security
// keys"), with Chromium's virtual authenticator: the key is added on the
// vault's own address (Hearth's key page, opened in a new tab by the
// dialog's link), its answer comes back to the dialog, and Vaultwarden
// keeps the key. Then a Bitwarden app's sign-in is replayed as far as a
// browser can: the password grant answered with a key challenge, the
// challenge answered by the same key on Bitwarden's own connector page
// (the page the desktop app and the browser extension frame) and the
// answer accepted by the token endpoint; a forged answer refused.
// Hearth's own access keeps working; turning keys off ends it.
// securityKey puts a virtual security key on a page. In Chromium it is
// the browser's own WebAuthn authenticator (DevTools' WebAuthn domain),
// so the browser's own checks (the address the key is for, frames) are
// in the test. Other engines have no DevTools session ("CDP session is
// only available in Chromium"): there Playwright's authenticator
// (context.credentials) answers navigator.credentials in the page, the
// same key for every page of the context; the vault's flow is the same,
// the engine's own WebAuthn checks are not tested there.
// made: the address (rpId) of the key the page registered, once it has.
// carry: the same key on another page, for signing in with it.
async function securityKey(context: BrowserContext, kp: Page, info: TestInfo) {
  if (!chromium(info)) {
    await context.credentials.install()
    return {
      made: async () => {
        await expect.poll(async () => (await context.credentials.get()).length, { timeout: 30_000 }).toBe(1)
        return (await context.credentials.get())[0].rpId
      },
      // Playwright's authenticator is the context's: every page has the key.
      carry: async (p: Page) => { void p },
    }
  }
  type Cred = { credentialId: string; privateKey: string; rpId?: string; userHandle?: string; signCount: number }
  const options = { protocol: 'ctap2', transport: 'usb', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true } as const
  const cdp = await context.newCDPSession(kp)
  await cdp.send('WebAuthn.enable')
  await cdp.send('WebAuthn.addVirtualAuthenticator', { options })
  // The key the page makes, private key included (the virtual
  // authenticator hands it out), for the sign-in below.
  const made = new Promise<Cred>((resolve) => cdp.on('WebAuthn.credentialAdded', (e: { credential: Cred }) => resolve(e.credential)))
  return {
    made: async () => (await made).rpId,
    carry: async (p: Page) => {
      const c = await context.newCDPSession(p)
      await c.send('WebAuthn.enable')
      const { authenticatorId } = await c.send('WebAuthn.addVirtualAuthenticator', { options })
      await c.send('WebAuthn.addCredential', { authenticatorId, credential: { ...(await made), isResidentCredential: false } })
    },
  }
}

test('two-factor: security keys for Bitwarden apps', async ({ page, context }, info) => {
  test.setTimeout(300_000)
  const vault = process.env.TEST_VAULTWARDEN_PUBLIC_URL!
  const sent = capture(page)
  // The vault password's hash, as the dialog sends it to the relay (never
  // the password): what a Bitwarden app sends to sign in.
  let hash = ''
  page.on('request', (r) => {
    if (r.url().endsWith('/passwords/vault/api/two-factor/get-webauthn')) hash = JSON.parse(r.postData()!).masterPasswordHash
  })
  const name = await newUserWithVault(page, info, 'pwkey')
  await (await navOf(page)).getByRole('link', { name: 'Passwords settings' }).click()
  const keys = page.getByRole('group', { name: 'Security keys' })
  await expect(keys.getByText('Off', { exact: true })).toBeVisible()
  await keys.getByRole('button', { name: 'Turn on' }).click()
  const dlg = page.getByRole('dialog', { name: 'Security key' })
  await dlg.getByLabel('Key name').fill('Desk key')
  await dlg.getByLabel('Vault password').fill('Not the vault password')
  await dlg.getByRole('button', { name: 'Continue' }).click()
  await expect(dlg.getByText('Wrong vault password')).toBeVisible()
  await shot(page, info, 'passwords-key-name')
  await dlg.getByLabel('Vault password').fill(VAULT_PW)
  await dlg.getByRole('button', { name: 'Continue' }).click()
  const use = dlg.getByRole('link', { name: 'Use security key' })
  await expect(use).toBeVisible()
  expect(await use.getAttribute('href')).toMatch(new RegExp('^' + vault + '/hearth-key\\.html#[A-Za-z0-9_-]+$'))
  await shot(page, info, 'passwords-key-use')

  // The key page, on the vault's address, with a virtual security key
  // (securityKey above: Chromium's own authenticator, Playwright's in
  // WebKit).
  const opened = context.waitForEvent('page')
  await use.click()
  const kp = await opened
  await expect(dlg.getByText('Waiting for the key')).toBeVisible()
  await kp.waitForLoadState()
  expect(new URL(kp.url()).origin).toBe(vault)
  const key = await securityKey(context, kp, info)
  await expect(kp.getByRole('heading', { name: 'Add a security key' })).toBeVisible()
  await shot(kp, info, 'passwords-key-page')
  await kp.emulateMedia({ colorScheme: 'dark' })
  await shot(kp, info, 'passwords-key-page-dark')
  await kp.emulateMedia({ colorScheme: 'light' })
  await kp.getByRole('button', { name: 'Use security key' }).click()
  expect(await key.made()).toBe(new URL(vault).hostname)

  // The answer reached the dialog through Hearth's return page (which
  // closed its tab), and Vaultwarden kept the key.
  const recovery = dlg.getByLabel('Recovery code')
  await expect(recovery).toHaveText(/^([A-Z2-7]{4} ){7}[A-Z2-7]{4}$/, { timeout: 30_000 })
  await expect.poll(() => kp.isClosed()).toBe(true)
  await shot(page, info, 'passwords-key-recovery')
  await dlg.getByRole('button', { name: 'Done' }).click()
  await expect(keys.getByText('On', { exact: true })).toBeVisible()
  await expect(keys.getByRole('button', { name: 'Add a key' })).toBeVisible()
  await shot(page, info, 'passwords-keys-on')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, 'passwords-keys-on-dark')
  await page.emulateMedia({ colorScheme: 'light' })

  // A Bitwarden app signs in: the vault password alone is answered with
  // a key challenge (method 7).
  expect(hash).not.toBe('')
  const grant = async (extra: Record<string, string> = {}) => {
    const form = new URLSearchParams({ grant_type: 'password', scope: 'api offline_access', client_id: 'desktop', username: `${name}@vault.hearth.test`,
      password: hash, device_identifier: '2b0c1a52-6a3e-4c1e-9a55-2d6f3a1b7c90', device_name: 'test', device_type: '8', ...extra })
    const res = await page.request.post(vault + '/identity/connect/token', { form: Object.fromEntries(form), headers: { 'Bitwarden-Client-Version': '2026.12.0' }, failOnStatusCode: false })
    return { status: res.status(), body: await res.json() }
  }
  const challenge = async () => {
    const r = await grant()
    expect(r.status).toBe(400)
    expect(r.body.TwoFactorProviders2['7'].challenge).toBeTruthy()
    return r.body.TwoFactorProviders2['7']
  }
  // Bitwarden's connector page answers it, framed by a page on the
  // vault's address as an app frames it, with the same key.
  const cp = await context.newPage()
  await key.carry(cp)
  const parent = vault + '/hearth-key.html'
  await cp.goto(parent)
  // Hearth's key page refuses to run inside another page (even one of
  // its own address; Caddy forbids other addresses on the live one).
  await cp.evaluate((src) => {
    const f = document.createElement('iframe')
    f.src = src
    document.body.append(f)
  }, parent + '#' + Buffer.from(JSON.stringify({ n: 'n'.repeat(32), o: {} })).toString('base64url'))
  await expect(cp.frameLocator('iframe').getByText('This page cannot run inside another page.')).toBeVisible()
  await expect(cp.frameLocator('iframe').getByRole('button', { name: 'Use security key' })).toBeDisabled()
  await cp.evaluate(() => document.querySelector('iframe')!.remove())
  const answer = async () => {
    const c = await challenge()
    // Vaultwarden adds the old U2F appid extension (<DOMAIN>/app-id.json),
    // which Chromium accepts only on https: the test's vault is
    // http://localhost, so it goes here; on the live https address it stays.
    delete c.extensions.appid
    const data = Buffer.from(JSON.stringify({ data: JSON.stringify(c), headerText: '', btnText: 'Read key', btnReturnText: 'Back' })).toString('base64')
    const src = `${vault}/webauthn-connector.html?data=${encodeURIComponent(data)}&parent=${encodeURIComponent(parent)}&v=2`
    const answered = cp.evaluate((src) => new Promise<string>((resolve, reject) => {
      // One connector at a time (the last answer's frame goes).
      document.querySelectorAll('iframe').forEach((f) => f.remove())
      addEventListener('message', (e) => {
        const m = String(e.data)
        if (m.startsWith('success|')) resolve(m.slice(8))
        else if (m.startsWith('error|')) reject(new Error(m))
      })
      const f = document.createElement('iframe')
      f.src = src
      document.body.append(f)
    }), src)
    // Safari asks for a security key only from a person's click, so in
    // its engine the connector shows its button (btnText) and waits for
    // it, as a person using a Bitwarden app on an iPhone presses it.
    if (!chromium(info)) await cp.frameLocator('iframe').getByRole('button', { name: 'Read key' }).click()
    return answered
  }
  const signed = await answer()
  const ok = await grant({ twoFactorProvider: '7', twoFactorToken: signed })
  expect(ok.status, JSON.stringify(ok.body)).toBe(200)
  expect(ok.body.access_token).toBeTruthy()
  // A forged answer (the signature changed) is refused.
  const forged = JSON.parse(await answer())
  forged.response.signature = forged.response.signature.slice(0, -4) + (forged.response.signature.endsWith('AAAA') ? 'BBBB' : 'AAAA')
  expect((await grant({ twoFactorProvider: '7', twoFactorToken: JSON.stringify(forged) })).status).toBe(400)
  await cp.close()

  // Hearth's own access still works (its API key is not asked for a key).
  await page.reload()
  await expect(page.getByRole('heading', { name: 'Passwords settings' })).toBeVisible({ timeout: 30_000 })
  await expect(keys.getByText('On', { exact: true })).toBeVisible()

  // Off: the vault password alone signs Bitwarden's apps in again.
  await keys.getByRole('button', { name: 'Turn off' }).click()
  const off = page.getByRole('dialog', { name: 'Turn off security keys' })
  await off.getByLabel('Vault password').fill(VAULT_PW)
  await off.getByRole('button', { name: 'Turn off' }).click()
  await expect(keys.getByText('Off', { exact: true })).toBeVisible()
  expect((await grant()).status).toBe(200)

  expectNoSecrets(sent)
})

// movableVault makes a person with a vault the test can move to Bitwarden's
// second encryption, as one of its apps would, straight at Vaultwarden.
async function movableVault(page: Page, info: TestInfo, base: string) {
  const name = unique(info, base), email = `${name}@vault.hearth.test`
  await makeUser(info.project.use.baseURL!, name)
  const a = await withTestPair(await makeAccount(VAULT_PW, email, { type: 0, iterations: 600_000 }, nodeArgon2))
  const me = await api(info.project.use.baseURL!, name, password)
  await me.call('POST', '/passwords/account', {
    authHash: a.authHash, wrappedUserKey: a.wrappedUserKey, publicKey: a.publicKey, wrappedPrivateKey: a.wrappedPrivateKey, kdf: a.kdf,
    unlockWithSignin: true, userKey: b64(a.userKey.raw),
  })
  await me.dispose()
  const vault = process.env.TEST_VAULTWARDEN_PUBLIC_URL!
  const res = await page.request.post(vault + '/identity/connect/token', {
    form: { grant_type: 'password', scope: 'api offline_access', client_id: 'web', username: email, password: a.authHash,
      device_identifier: crypto.randomUUID(), device_name: 'test', device_type: '14' },
    headers: { 'Bitwarden-Client-Version': '2026.11.2' },
  })
  expect(res.status()).toBe(200)
  const { access_token } = await res.json()
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/passwords')
  await expect(page.getByRole('heading', { name: 'All items', level: 1 })).toBeVisible({ timeout: 30_000 })
  const move = (keep: boolean) => moveToV2(async (method, path, data) => {
    const r = await page.request.fetch(vault + path, { method, data, headers: { Authorization: `Bearer ${access_token}` } })
    expect(r.ok(), await r.text()).toBe(true)
    const text = await r.text()
    return text ? JSON.parse(text) : undefined
  }, email, VAULT_PW, keep)
  return move
}

test('an app moves the open vault to the second encryption: the edit is saved', async ({ page }, info) => {
  test.setTimeout(240_000)
  const policy = watchPolicy(page)
  const move = await movableVault(page, info, 'pwmove')
  await newItem(page, 'Login')
  await page.getByLabel('Name', { exact: true }).fill('Fake mail')
  await page.getByLabel('Password', { exact: true }).fill('Fake-Login-Pa55word!')
  await save(page)
  // An edit begun before the move and saved after it.
  await page.getByRole('button', { name: 'Edit' }).click()
  await page.getByLabel('Notes').fill('typed before the move')
  await move(true)
  const resealed = page.waitForResponse((r) => r.request().method() === 'PUT' && r.url().endsWith('/passwords/settings'))
  await save(page)
  expect((await resealed).status()).toBe(200)
  await expect(page.getByText('typed before the move')).toBeVisible()

  // What is made now is sealed whole; Hearth's sign-in opens the vault
  // with the new key.
  const made = page.waitForRequest((r) => r.method() === 'POST' && r.url().endsWith('/api/ciphers'))
  await newItem(page, 'Card')
  await page.getByLabel('Name', { exact: true }).fill('Fake card')
  await page.getByLabel('Number', { exact: true }).fill('4111111111111111')
  await save(page)
  expect(JSON.parse((await made).postData()!)).toMatchObject({ name: null, data: expect.stringContaining('format_version') })
  await page.goto('/passwords')
  const list = page.getByRole('list', { name: 'Items' })
  await expect(list.getByRole('listitem')).toHaveCount(2, { timeout: 30_000 })
  await list.getByRole('link', { name: /Fake card/ }).click()
  await expect(page.getByText('Changed ')).toBeVisible()
  await page.getByRole('button', { name: 'Show number' }).click()
  await expect(page.getByText('4111111111111111')).toBeVisible()
  expect(policy).toEqual([])
})

test('an app gives the vault a new key: the vault password is asked once', async ({ page }, info) => {
  test.setTimeout(240_000)
  const move = await movableVault(page, info, 'pwrekey')
  await newItem(page, 'Secure note')
  await page.getByLabel('Name', { exact: true }).fill('Fake note')
  await save(page)
  await move(false)
  await page.getByRole('button', { name: 'Add to favourites' }).click()
  await expect(page.getByRole('heading', { name: 'Passwords is locked' })).toBeVisible()
  await page.getByLabel('Vault password').fill(VAULT_PW)
  const resealed = page.waitForResponse((r) => r.request().method() === 'PUT' && r.url().endsWith('/passwords/settings'))
  await page.getByRole('button', { name: 'Unlock with vault password' }).click()
  expect((await resealed).status()).toBe(200)
  await page.goto('/passwords')
  await expect(page.getByRole('list', { name: 'Items' }).getByRole('link', { name: /Fake note/ })).toBeVisible({ timeout: 30_000 })
})

test('sharing through an organisation between two people', async ({ page, browser }, info) => {
  test.setTimeout(240_000)
  // Bea first, so Ada can find her (only people with a vault are offered).
  const bctx = await browser.newContext({ ...info.project.use })
  const bpage = await bctx.newPage()
  const bea = await newUserWithVault(bpage, info, 'pwbea')
  await newUserWithVault(page, info, 'pwada')

  await (await navOf(page)).getByRole('button', { name: 'New organisation' }).click()
  const dlg = page.getByRole('dialog', { name: 'New organisation' })
  await dlg.getByLabel('Name').fill('Fake family')
  await dlg.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { name: 'Fake family', level: 1 })).toBeVisible()
  await page.getByRole('button', { name: 'Add people' }).click()
  const add = page.getByRole('dialog', { name: 'Add people' })
  await add.getByLabel('Find people').fill(bea.slice(0, 6))
  await add.getByRole('button', { name: new RegExp(bea) }).click()
  await add.getByLabel('Access to Shared').selectOption({ label: 'Can view, not passwords' })
  await shot(page, info, 'passwords-org-add')
  await add.getByRole('button', { name: 'Add', exact: true }).click()
  await expect(page.getByRole('listitem').filter({ hasText: `${bea}@vault.hearth.test` })).toContainText(bea[0].toUpperCase() + bea.slice(1))
  await shot(page, info, 'passwords-org')
  await page.getByRole('tab', { name: 'Collections' }).click()
  await expect(page.locator('.pw-members').getByText('Shared', { exact: true })).toBeVisible()

  // An item in the organisation's collection.
  await (await navOf(page)).getByRole('link', { name: /^Shared/ }).click()
  await newItem(page, 'Login')
  await page.getByLabel('Name', { exact: true }).fill('Fake family router')
  await page.getByLabel('User name', { exact: true }).fill('family')
  await page.getByLabel('Password', { exact: true }).fill('Family-Fake-Pa55')
  await page.getByRole('button', { name: 'Add field' }).click()
  await page.getByLabel('Field 1 name').fill('Door code')
  await page.getByLabel('Field 1 value').fill('Fake-Door-4711')
  await page.getByLabel('Field 1 kind').selectOption({ label: 'Hidden' })
  await save(page)
  await expect(page.getByRole('article', { name: 'Fake family router' }).getByText('Fake family › Shared')).toBeVisible()

  // Bea sees it, without its password.
  await bpage.reload()
  await (await navOf(bpage)).getByRole('link', { name: /^Shared/ }).click()
  await bpage.getByRole('list', { name: 'Items' }).getByRole('link', { name: /Fake family router/ }).click()
  const seen = bpage.getByRole('article', { name: 'Fake family router' })
  await expect(seen.getByText('family', { exact: true })).toBeVisible()
  await expect(seen.getByText('Hidden by the organisation')).toHaveCount(2)
  await expect(seen.getByText('Door code')).toBeVisible()
  await expect(seen.getByText('Fake-Door-4711')).toHaveCount(0)
  await expect(seen.getByRole('button', { name: 'Edit' })).toHaveCount(0)
  await shot(bpage, info, 'passwords-shared-view')
  // The editor's address shows the same view.
  const item = new URL(bpage.url()).pathname
  await bpage.goto(item.replace('/item/', '/edit/'))
  await expect(seen.getByText('Hidden by the organisation')).toHaveCount(2)
  await expect(bpage.getByRole('button', { name: 'Save', exact: true })).toHaveCount(0)
  await bpage.goto(item)

  // Ada lets her edit; Bea now sees the password.
  await (await navOf(page)).getByRole('link', { name: /^Fake family/ }).click()
  await page.getByRole('button', { name: new RegExp(`Change .*${bea}`, 'i') }).click()
  await page.getByRole('dialog', { name: 'Member' }).getByLabel('Access to Shared').selectOption({ label: 'Can edit' })
  await page.getByRole('dialog', { name: 'Member' }).getByRole('button', { name: 'Save' }).click()
  await bpage.reload()
  await (await navOf(bpage)).getByRole('link', { name: /^Shared/ }).click()
  await bpage.getByRole('list', { name: 'Items' }).getByRole('link', { name: /Fake family router/ }).click()
  await seen.getByRole('button', { name: 'Show password' }).click()
  await expect(seen.getByText('Family-Fake-Pa55')).toBeVisible()

  // An editor with changes asks before a link takes its place.
  if (!isPhone(info)) {
    await seen.getByRole('button', { name: 'Edit' }).click()
    const user = bpage.getByLabel('User name', { exact: true })
    await user.fill('not saved yet')
    await bpage.getByRole('link', { name: /^Favourites/ }).click()
    const sure = bpage.getByRole('dialog').filter({ hasText: 'Discard your changes to this item?' })
    await sure.getByRole('button', { name: 'Cancel' }).click()
    await expect(user).toHaveValue('not saved yet')
    await bpage.getByRole('link', { name: /^Favourites/ }).click()
    await sure.getByRole('button', { name: 'Discard' }).click()
    await expect(bpage).toHaveURL(/\/passwords\/favourites$/)
  }

  // A User sees the collections, not the members, and can leave.
  await (await navOf(bpage)).getByRole('link', { name: /^Fake family/ }).click()
  await expect(bpage.locator('.pw-members').getByText('Shared', { exact: true })).toBeVisible()
  await expect(bpage.getByRole('tab', { name: 'Members' })).toHaveCount(0)
  await expect(bpage.getByText('The password server did not answer')).toHaveCount(0)
  await bpage.getByRole('button', { name: 'Leave organisation' }).click()
  await bpage.getByRole('dialog').getByRole('button', { name: 'Leave organisation' }).click()
  await expect(bpage).toHaveURL(/\/passwords$/)
  await expect((await navOf(bpage)).getByRole('link', { name: /^Fake family/ })).toHaveCount(0)

  // Its owner deletes it.
  await (await navOf(page)).getByRole('link', { name: /^Fake family/ }).click()
  await page.getByRole('button', { name: 'Delete organisation' }).click()
  const del = page.getByRole('dialog', { name: 'Delete organisation' })
  await del.getByLabel('Vault password').fill(VAULT_PW)
  await del.getByRole('button', { name: 'Delete organisation' }).click()
  await expect(page).toHaveURL(/\/passwords$/)
  await expect((await navOf(page)).getByRole('link', { name: /^Fake family/ })).toHaveCount(0)
  await bctx.close()
})

test('security: headers, the relay\'s list, nothing in the clear in the database', async ({ page, request }, info) => {
  test.skip(isPhone(info), 'server checks, once')
  const name = await newUserWithVault(page, info, 'pwsec')
  const res = await page.goto('/passwords')
  const h = res!.headers()
  expect(h['x-frame-options']).toBe('DENY')
  expect(h['content-security-policy']).toContain("frame-ancestors 'none'")
  expect(h['content-security-policy']).toContain("script-src 'self'")
  expect(h['content-security-policy']).toContain("require-trusted-types-for 'script'")
  // Vaultwarden's own sign-in and admin page are not reachable through
  // Hearth, even signed in.
  const me = await api(info.project.use.baseURL!, name, password)
  for (const p of ['/identity/connect/token', '/admin/invite', '/api/accounts/api-key', '/api/accounts/verify-password', '/api/accounts/delete']) {
    await expect(me.call('POST', `/passwords/vault${p}`, {})).rejects.toThrow(/: 404 .*not_relayed/)
  }
  await expect(me.call('GET', '/passwords/vault/admin', undefined)).rejects.toThrow(/: 404 /)
  await me.dispose()
  // Signed out: nothing.
  expect((await request.get('/api/v1/passwords/vault/api/sync')).status()).toBe(401)
  // The database: no vault password, item password or note text in it.
  await newItem(page, 'Login')
  await page.getByLabel('Name', { exact: true }).fill('Fake db check')
  await page.getByLabel('Password', { exact: true }).fill('Db-Fake-Pa55-zz')
  await save(page)
  const url = new URL(process.env.TEST_DATABASE_URL!)
  const pg = execFileSync('docker', ['ps', '--filter', `publish=${url.port}`, '--format', '{{.Names}}'], { encoding: 'utf8' }).trim().split('\n')[0]
  const dump = execFileSync('docker', ['exec', pg, 'pg_dump', '-U', url.username, '-d', url.pathname.slice(1), '--data-only'], { encoding: 'utf8', maxBuffer: 256 << 20 })
  for (const s of [VAULT_PW, 'Db-Fake-Pa55-zz', 'Fake db check']) expect(dump.includes(s), s).toBe(false)
})

test('auto-lock and the clipboard cleared', async ({ page, context }, info) => {
  test.skip(isPhone(info), 'timers, once')
  test.setTimeout(180_000)
  await grantClipboard(context, info)
  await newUserWithVault(page, info, 'pwlock')
  await newItem(page, 'Login')
  await page.getByLabel('Name', { exact: true }).fill('Fake timer')
  await page.getByLabel('Password', { exact: true }).fill('Timer-Fake-Pa55')
  await save(page)
  await (await navOf(page)).getByRole('link', { name: 'Passwords settings' }).click()
  await page.getByLabel('Clear copied values').selectOption({ label: 'After 10 s' })
  await page.getByLabel('Lock after').selectOption({ label: '1 min without use' })
  await (await navOf(page)).getByRole('link', { name: /^All items/ }).click()
  await page.getByRole('list', { name: 'Items' }).getByRole('link', { name: /Fake timer/ }).click()
  await page.getByRole('button', { name: 'Copy password', exact: true }).click()
  await expect.poll(() => clipboard(page)).toBe('Timer-Fake-Pa55')
  await page.waitForTimeout(11_000)
  // Emptied at the chosen time, or, where the browser refuses a write
  // nobody pressed for (Safari always; Chromium when the person is in
  // another window), at the next press on the page: never left in the
  // clipboard.
  await page.getByRole('heading', { name: 'Fake timer' }).click()
  await expect.poll(() => clipboard(page)).toBe('')
  // A minute without use locks the vault.
  await expect(page.getByRole('heading', { name: 'Passwords is locked' })).toBeVisible({ timeout: 70_000 })
})

test('speed: unlock and the first list of 1,000 items', async ({ page }, info) => {
  test.skip(isPhone(info), 'measured at desktop width')
  test.setTimeout(300_000)
  await newUserWithVault(page, info, 'pwspeed', false)
  const items = Array.from({ length: 1000 }, (_, i) => ({
    type: 1, name: `Fake site ${String(i).padStart(4, '0')}`, notes: i % 3 ? null : 'made up', favorite: i % 50 === 0,
    login: { username: `user${i}@example.test`, password: `Fake-${i}-pass-word`, totp: null, uris: [{ uri: `https://site${i}.example.test`, match: null }] },
    fields: [{ name: 'Fake', value: String(i), type: 0 }],
  }))
  await (await navOf(page)).getByRole('link', { name: 'Passwords settings' }).click()
  await page.getByLabel('Export file').setInputFiles({ name: 'big.json', mimeType: 'application/json', buffer: Buffer.from(JSON.stringify({ encrypted: false, folders: [], items })) })
  await page.getByRole('button', { name: 'Import 1000 items' }).click()
  await expect(page.getByText('1000 imported').first()).toBeVisible({ timeout: 120_000 })
  await (await navOf(page)).getByRole('button', { name: 'Lock' }).click()
  const times: number[] = []
  for (let i = 0; i < 3; i++) {
    await page.getByLabel('Vault password').fill(VAULT_PW)
    const t0 = Date.now()
    await page.getByRole('button', { name: 'Unlock with vault password' }).click()
    await expect(page.getByRole('list', { name: 'Items' }).getByRole('link', { name: /Fake site 0000/ })).toBeVisible({ timeout: 30_000 })
    times.push(Date.now() - t0)
    await (await navOf(page)).getByRole('button', { name: 'Lock' }).click()
  }
  // With Hearth's sign-in: no Argon2id, so this is the sync and the
  // decryption of 1,000 items.
  await page.getByLabel('Vault password').fill(VAULT_PW)
  await page.getByRole('button', { name: 'Unlock with vault password' }).click()
  await (await navOf(page)).getByRole('link', { name: 'Passwords settings' }).click()
  await page.getByRole('switch', { name: "Unlock with Hearth's sign-in", exact: true }).click()
  await expect(page.getByRole('switch', { name: "Unlock with Hearth's sign-in", exact: true })).toHaveAttribute('aria-checked', 'true')
  await (await navOf(page)).getByRole('link', { name: /^All items/ }).click()
  await (await navOf(page)).getByRole('button', { name: 'Lock' }).click()
  const bySignin: number[] = []
  for (let i = 0; i < 3; i++) {
    const t0 = Date.now()
    await page.getByRole('button', { name: 'Unlock', exact: true }).click()
    await expect(page.getByRole('list', { name: 'Items' }).getByRole('link', { name: /Fake site 0000/ })).toBeVisible({ timeout: 30_000 })
    bySignin.push(Date.now() - t0)
    await (await navOf(page)).getByRole('button', { name: 'Lock' }).click()
  }
  const chunk = await page.evaluate(() => performance.getEntriesByType('resource').filter((e) => /PasswordsScreen.*\.js$/.test(e.name)).map((e) => Math.round((e as PerformanceResourceTiming).transferSize)))
  console.log(`PASSWORDS_SPEED unlock+list of 1000 (ms), vault password: ${times.join(', ')}; Hearth's sign-in: ${bySignin.join(', ')}; screen chunk bytes: ${chunk.join(', ')}`)
  await shot(page, info, 'passwords-1000-locked')
})

test('dark mode', async ({ page }, info) => {
  test.setTimeout(120_000)
  await page.emulateMedia({ colorScheme: 'dark' })
  await newUserWithVault(page, info, 'pwdark')
  await newItem(page, 'Login')
  await page.getByLabel('Name', { exact: true }).fill('Fake dark login')
  await page.getByLabel('User name', { exact: true }).fill('ada@example.test')
  await page.getByLabel('Password', { exact: true }).fill('Dark-Fake-Pa55!')
  await page.getByLabel('Authenticator key (TOTP)').fill('JBSWY3DPEHPK3PXP')
  await save(page)
  await shot(page, info, 'passwords-dark-item')
  await (await navOf(page)).getByRole('link', { name: /^All items/ }).click()
  await shot(page, info, 'passwords-dark-list')
  await (await navOf(page)).getByRole('button', { name: 'Lock' }).click()
  await expect(page.getByRole('heading', { name: 'Passwords is locked' })).toBeVisible()
  await shot(page, info, 'passwords-dark-locked')
})

test('a vault deleted in a Bitwarden app is set up again', async ({ page }, info) => {
  test.setTimeout(120_000)
  const name = await newUserWithVault(page, info, 'pwgone')
  // Deleted at the vault server, as a Bitwarden app's Delete account does.
  const vw = process.env.TEST_VAULTWARDEN_URL!
  const admin = await fetch(`${vw}/admin`, { method: 'POST', redirect: 'manual', body: new URLSearchParams({ token: process.env.TEST_VAULTWARDEN_ADMIN_TOKEN! }) })
  const cookie = admin.headers.getSetCookie().map((c) => c.split(';')[0]).join('; ')
  const user = await (await fetch(`${vw}/admin/users/by-mail/${encodeURIComponent(`${name}@vault.hearth.test`)}`, { headers: { cookie } })).json() as { id: string }
  const gone = await fetch(`${vw}/admin/users/${user.id}/delete`, { method: 'POST', headers: { cookie, 'content-type': 'application/json' }, body: '{}' })
  expect(gone.status).toBe(200)

  await page.reload()
  await expect(page.getByRole('heading', { name: 'Set up Passwords' })).toBeVisible()
  await expect(page.getByText('Your old vault was deleted in a Bitwarden app.')).toBeVisible()
  expect(await page.evaluate(() => document.scrollingElement!.scrollWidth - document.scrollingElement!.clientWidth)).toBeLessThanOrEqual(0)
  await shot(page, info, 'passwords-deleted-elsewhere')
  await page.getByLabel('Vault password', { exact: true }).fill(VAULT_PW)
  await page.getByLabel('Repeat the vault password').fill(VAULT_PW)
  await page.getByRole('button', { name: 'Create vault' }).click()
  await expect(page.getByRole('heading', { name: 'All items', level: 1 })).toBeVisible({ timeout: 30_000 })
})
