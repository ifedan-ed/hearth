// Plain text files in Files (screens/files/plaintext/PlainText.tsx): a
// .txt opened, edited in the plain editor, saved, its old text kept as a
// version, opened again with the new text, and written back with its own
// byte-order mark and CRLF line endings; lines wrapped or not; unsaved
// changes asked about; a change made meanwhile met with the three ways
// out; a lock's refusal shown; a file that is not UTF-8 or too large to
// edit shown read-only with a note; a read-only share without Edit; a
// settings file (.ini) is text too. On a
// phone, a keyboard told through --kb (as the phone audit simulates one)
// leaves the text being typed and Save above it. Desktop, phone and both
// in WebKit (desktop-webkit, iphone).
import { readFile } from 'node:fs/promises'
import { expect, request, test, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, password, placeShare, section, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

// person makes an account and returns an API client signed in as it.
async function person(baseURL: string, info: TestInfo, base: string) {
  const name = unique(info, base)
  const u = await makeUser(baseURL, name)
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const r = await ctx.post('/api/v1/auth/signin', { data: { login: name, password } })
  const h = { 'X-CSRF-Token': (await r.json()).csrf as string }
  const q = (p: string) => encodeURIComponent(p)
  return {
    name, id: u.id,
    put: async (path: string, body: string | Buffer) => {
      const res = await ctx.put(`/api/v1/files/content?path=${q(path)}`, { data: body, headers: h })
      expect(res.status(), await res.text()).toBe(200)
      return await res.json() as { id: number; etag: string }
    },
    replacePath: async (path: string) => {
      const move = await ctx.post('/api/v1/files/move', { data: { from: path, to: '/moved.txt' }, headers: h })
      expect(move.status(), await move.text()).toBe(200)
      const put = await ctx.put(`/api/v1/files/content?path=${q(path)}`, { data: 'Private replacement', headers: h })
      expect(put.status(), await put.text()).toBe(200)
    },
    mkdir: (path: string) => ctx.post('/api/v1/files/folder', { data: { path }, headers: h }),
    bytes: async (path: string) => (await ctx.get(`/api/v1/files/content?path=${q(path)}`)).body(),
    versions: async (path: string) => ((await (await ctx.get(`/api/v1/files/versions?path=${q(path)}`)).json()).versions ?? []) as unknown[],
    list: async (path: string) => ((await (await ctx.get(`/api/v1/files/list?path=${q(path)}`)).json()).children ?? []) as { name: string; path: string }[],
    share: async (body: Record<string, unknown>) => {
      const res = await ctx.post('/api/v1/shares', { data: body, headers: h })
      expect(res.status(), await res.text()).toBe(201)
      return (await res.json()) as { id: number; token: string }
    },
    // lock takes a WebDAV lock on a file, as a desktop program does,
    // through an app password.
    lock: async (path: string) => {
      const res = await ctx.post('/api/v1/me/app-passwords', { data: { name: 'Editor', scope: 'dav' }, headers: h })
      expect(res.status(), await res.text()).toBe(200)
      const { secret, loginName } = (await res.json()) as { secret: string; loginName: string }
      const auth = 'Basic ' + Buffer.from(`${loginName}:${secret}`).toString('base64')
      const lk = await ctx.fetch(`/remote.php/dav/files/${encodeURIComponent(name)}${path.split('/').map(encodeURIComponent).join('/')}`, {
        method: 'LOCK',
        headers: { Authorization: auth, 'Content-Type': 'application/xml', Timeout: 'Second-600', Depth: '0' },
        data: '<?xml version="1.0"?><d:lockinfo xmlns:d="DAV:"><d:lockscope><d:exclusive/></d:lockscope><d:locktype><d:write/></d:locktype><d:owner>Editor</d:owner></d:lockinfo>',
      })
      expect(lk.status(), await lk.text()).toBe(200)
    },
    dispose: () => ctx.dispose(),
  }
}

const BOM = Buffer.from([0xef, 0xbb, 0xbf])
const crlf = (s: string) => Buffer.concat([BOM, Buffer.from(s.replace(/\n/g, '\r\n'))])

// The sample: a list, and one line too long for any screen.
const sample = 'Colleges to visit\n\n1. Lakeside University\nGood location, about 27k a year.\n\n2. Hill College\n' +
  'Scholarship: full tuition with 800 for books if the grade average is 3.5 or more and the test score at least 1200 out of 1600; ' +
  'room and board fees are covered for residents who apply before the first of April, and the merit award is renewed each year while the average stays above 3.0.\n'

function watchPage(page: Page) {
  const bad = watchPolicy(page)
  page.on('pageerror', (e) => { if (!/Trusted|Content Security/i.test(e.message)) bad.push(e.message) })
  return bad
}

async function openFile(page: Page, name: string) {
  await page.getByRole('link', { name, exact: true }).click()
  const v = page.getByRole('dialog', { name })
  await expect(v.locator('pre')).toBeVisible()
  return v
}

test('a text file is edited, saved as a version and opened again', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const a = await person(baseURL!, info, 'txt')
  await a.mkdir('/Plans')
  await a.put('/Plans/colleges.txt', crlf(sample))
  await a.put('/Plans/settings.json', '{\n  "theme": "dark"\n}\n')
  await a.put('/Plans/app.ini', '[server]\nport = 8080\n')
  const bad = watchPage(page)
  await signIn(page, a.name, password)
  await signedIn(page)
  await page.goto('/files/all/Plans')

  let v = await openFile(page, 'colleges.txt')
  await expect(v.locator('pre')).toContainText('Lakeside University')
  await shot(page, info, 'txt-01-view')
  // Wrapping off: the long line runs on, scrolled inside the sheet.
  const pre = v.locator('pre')
  expect(await pre.evaluate((e) => e.scrollWidth > e.clientWidth)).toBe(false)
  await v.getByRole('button', { name: 'Wrap lines' }).click()
  await expect(v.getByRole('button', { name: 'Wrap lines' })).toHaveAttribute('aria-pressed', 'false')
  expect(await pre.evaluate((e) => e.scrollWidth > e.clientWidth)).toBe(true)
  await shot(page, info, 'txt-02-nowrap')
  await v.getByRole('button', { name: 'Wrap lines' }).click()

  // Edit: the text with plain "\n" endings, unchanged until typed in.
  await v.getByRole('button', { name: 'Edit' }).click()
  const box = v.getByRole('textbox', { name: 'Text' })
  await expect(box).toHaveValue(sample)
  await expect(v.getByRole('button', { name: 'Save' })).toBeDisabled()
  const edited = sample.replace('about 27k a year.', 'about 27k a year, campus tour in May.') + '\n3. River Institute\n'
  await box.fill(edited)
  // The font on a phone is the shared 16 px (iOS zooms in on smaller).
  if (isPhone(info)) {
    expect(await box.evaluate((e) => parseFloat(getComputedStyle(e).fontSize))).toBeGreaterThanOrEqual(16)
    // A keyboard over the lower part of the window: the text area and
    // Save end above it.
    await box.evaluate((e) => { (e as HTMLTextAreaElement).setSelectionRange(e.value.length, e.value.length); e.focus() })
    const kb = 320
    await page.evaluate((k) => document.documentElement.style.setProperty('--kb', `${k}px`), kb)
    const seen = await page.evaluate((k) => innerHeight - k, kb)
    await expect.poll(async () => (await box.boundingBox())!.y + (await box.boundingBox())!.height).toBeLessThanOrEqual(seen + 1)
    const save = (await v.getByRole('button', { name: 'Save' }).boundingBox())!
    expect(save.height).toBeGreaterThanOrEqual(44)
    expect(save.y + save.height).toBeLessThanOrEqual(seen)
    await shot(page, info, 'txt-03-edit-keyboard')
    await page.evaluate(() => document.documentElement.style.removeProperty('--kb'))
  }
  await shot(page, info, 'txt-04-edit')
  const saved = page.waitForResponse((r) => r.url().includes('/api/v1/files/content') && r.request().method() === 'PUT')
  await v.getByRole('button', { name: 'Save' }).click()
  expect((await saved).status()).toBe(200)
  await expect(v.getByRole('button', { name: 'Save' })).toBeDisabled()
  // Written back as the file was: its byte-order mark, CRLF throughout.
  expect((await a.bytes('/Plans/colleges.txt')).equals(crlf(edited))).toBe(true)
  // The text before the save is a version.
  expect((await a.versions('/Plans/colleges.txt')).length).toBeGreaterThanOrEqual(1)
  await page.getByRole('dialog', { name: 'colleges.txt' }).getByRole('button', { name: 'Close' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)

  // Opened again: the new text.
  v = await openFile(page, 'colleges.txt')
  await expect(v.locator('pre')).toContainText('campus tour in May')
  await expect(v.locator('pre')).toContainText('3. River Institute')
  // Details closes the viewer; its Versions list the text kept.
  await v.getByRole('button', { name: 'Details' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  const details = page.getByRole('complementary', { name: 'Details' })
  await section(details, 'Versions')
  await expect(details.getByRole('button', { name: 'Restore version' })).toHaveCount(1)
  await shot(page, info, 'txt-05-versions')
  await details.getByRole('button', { name: 'Close details' }).click()

  // Unsaved changes are asked about before they are dropped.
  v = await openFile(page, 'colleges.txt')
  await v.getByRole('button', { name: 'Edit' }).click()
  await v.getByRole('textbox', { name: 'Text' }).fill('changed')
  await v.getByRole('button', { name: 'Close' }).click()
  await expect(page.getByRole('dialog', { name: 'Discard changes' })).toBeVisible()
  await page.getByRole('dialog', { name: 'Discard changes' }).getByRole('button', { name: 'Cancel' }).click()
  await expect(v.getByRole('textbox', { name: 'Text' })).toHaveValue('changed')
  await v.getByRole('button', { name: 'Close' }).click()
  await page.getByRole('dialog', { name: 'Discard changes' }).getByRole('button', { name: 'Discard changes' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)

  // Source code and data files are text too.
  v = await openFile(page, 'settings.json')
  await expect(v.getByRole('button', { name: 'Edit' })).toBeVisible()
  await v.getByRole('button', { name: 'Close' }).click()
  // So are settings files: an .ini (once offered only as a download) is
  // shown, edited and saved.
  v = await openFile(page, 'app.ini')
  await expect(v.locator('pre')).toContainText('port = 8080')
  await v.getByRole('button', { name: 'Edit' }).click()
  await v.getByRole('textbox', { name: 'Text' }).fill('[server]\nport = 9090\n')
  const iniSaved = page.waitForResponse((r) => r.url().includes('/api/v1/files/content') && r.request().method() === 'PUT')
  await v.getByRole('button', { name: 'Save' }).click()
  expect((await iniSaved).status()).toBe(200)
  await expect(v.getByRole('button', { name: 'Save' })).toBeDisabled()
  expect((await a.bytes('/Plans/app.ini')).toString()).toBe('[server]\nport = 9090\n')
  await shot(page, info, 'txt-05b-ini')
  expect(bad).toEqual([])
  await a.dispose()
})

test('a change made meanwhile is never lost, and a lock is said', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const a = await person(baseURL!, info, 'txc')
  await a.put('/plan.txt', 'Day one.\n')
  await signIn(page, a.name, password)
  await signedIn(page)
  await page.goto('/files/all')
  const conflictOnce = async (mine = 'Mine.\n') => {
    const v = await openFile(page, 'plan.txt')
    await v.getByRole('button', { name: 'Edit' }).click()
    await v.getByRole('textbox', { name: 'Text' }).fill(mine)
    // Someone else saves first.
    await a.put('/plan.txt', 'Theirs.\n')
    await v.getByRole('button', { name: 'Save' }).click()
    await expect(v.getByRole('alert')).toContainText('The file changed meanwhile')
    return v
  }

  // Keep both: mine goes beside it, theirs stays.
  let v = await conflictOnce()
  await shot(page, info, 'txt-06-conflict')
  await v.getByRole('button', { name: 'Keep both' }).click()
  await expect(page.getByRole('dialog', { name: 'plan (2).txt' })).toBeVisible()
  expect((await a.bytes('/plan.txt')).toString()).toBe('Theirs.\n')
  expect((await a.bytes('/plan (2).txt')).toString()).toBe('Mine.\n')
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog')).toHaveCount(0)

  // Replace: mine wins.
  v = await conflictOnce()
  await v.getByRole('button', { name: 'Replace' }).click()
  await expect(v.getByRole('alert')).toHaveCount(0)
  expect((await a.bytes('/plan.txt')).toString()).toBe('Mine.\n')
  await v.getByRole('button', { name: 'Close' }).click()

  // Discard mine: theirs comes into the editor.
  v = await conflictOnce('Mine again.\n')
  await v.getByRole('button', { name: 'Discard mine' }).click()
  await expect(v.getByRole('textbox', { name: 'Text' })).toHaveValue('Theirs.\n')
  expect((await a.bytes('/plan.txt')).toString()).toBe('Theirs.\n')
  await v.getByRole('button', { name: 'Close' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)

  // Locked by a desktop program: the save is refused, and the bar says why.
  await a.lock('/plan.txt')
  v = await openFile(page, 'plan.txt')
  await v.getByRole('button', { name: 'Edit' }).click()
  await v.getByRole('textbox', { name: 'Text' }).fill('Not saved.\n')
  await v.getByRole('button', { name: 'Save' }).click()
  // (The bar and its message are both alerts: the message itself.)
  await expect(v.getByText('The file is locked')).toBeVisible()
  await shot(page, info, 'txt-07-locked')
  expect((await a.bytes('/plan.txt')).toString()).toBe('Theirs.\n')
  await a.dispose()
})

test('opening a changed text file needs an explicit reload and downloads the new version by id', async ({ page, baseURL }, info) => {
  const a = await person(baseURL!, info, 'txreload')
  const file = await a.put('/plan.txt', 'First')
  await signIn(page, a.name, password)
  await signedIn(page)
  await page.goto('/files/all')
  const link = page.getByRole('link', { name: 'plan.txt', exact: true })
  await expect(link).toBeVisible()
  let latest = ''
  await page.route(/\/api\/v1\/files\/content\?/, async (r) => {
    latest = (await a.put('/plan.txt', 'A later version')).etag
    await r.continue()
  }, { times: 1 })
  await link.click()
  const viewer = page.getByRole('dialog', { name: 'plan.txt' })
  await expect(viewer.getByRole('button', { name: 'Reload' })).toBeVisible()
  await expect(viewer.locator('pre')).toHaveCount(0)
  await expect(viewer.getByRole('button', { name: 'Download' })).toBeDisabled()
  await viewer.getByRole('button', { name: 'Reload' }).click()
  await expect(viewer.locator('pre')).toHaveText('A later version')
  const [download] = await Promise.all([page.waitForEvent('download'), viewer.getByRole('button', { name: 'Download' }).click()])
  const query = new URL(download.url()).searchParams
  expect(query.get('expectedFileId')).toBe(String(file.id))
  expect(query.get('expectedEtag')).toBe(latest)
  expect(await readFile((await download.path())!, 'utf8')).toBe('A later version')
  await a.dispose()
})

test('a different file at the selected path never opens in the text editor', async ({ page, baseURL }, info) => {
  const a = await person(baseURL!, info, 'txswap')
  await a.put('/plan.txt', 'Selected')
  await signIn(page, a.name, password)
  await signedIn(page)
  await page.goto('/files/all')
  const link = page.getByRole('link', { name: 'plan.txt', exact: true })
  await expect(link).toBeVisible()
  await page.route(/\/api\/v1\/files\/content\?/, async (r) => {
    await a.replacePath('/plan.txt')
    await r.continue()
  }, { times: 1 })
  await link.click()
  const viewer = page.getByRole('dialog', { name: 'plan.txt' })
  await expect(viewer.getByText('The file is no longer available here.')).toBeVisible()
  await expect(viewer.locator('pre')).toHaveCount(0)
  await expect(viewer.getByRole('button', { name: 'Edit', exact: true })).toHaveCount(0)
  await expect(viewer.getByRole('button', { name: 'Download' })).toBeDisabled()
  await a.dispose()
})

for (const choice of ['Replace', 'Discard mine']) {
  test(`${choice} cannot switch to a different file during a text conflict`, async ({ page, baseURL }, info) => {
    const a = await person(baseURL!, info, 'txmove')
    await a.put('/plan.txt', 'Selected')
    await signIn(page, a.name, password)
    await signedIn(page)
    await page.goto('/files/all')
    const v = await openFile(page, 'plan.txt')
    await v.getByRole('button', { name: 'Edit' }).click()
    const draft = v.getByRole('textbox', { name: 'Text' })
    await draft.fill('My draft')
    await a.put('/plan.txt', 'Their change')
    await v.getByRole('button', { name: 'Save' }).click()
    await expect(v.getByRole('alert')).toContainText('The file changed meanwhile')
    await a.replacePath('/plan.txt')
    await v.getByRole('button', { name: choice }).click()
    await expect(v.getByRole('alert')).toContainText('The file moved or was replaced')
    await expect(draft).toHaveValue('My draft')
    await expect(v.getByRole('button', { name: 'Replace' })).toHaveCount(0)
    await expect(v.getByRole('button', { name: 'Discard mine' })).toHaveCount(0)
    await v.getByRole('button', { name: 'Keep both' }).click()
    await expect(page.getByRole('dialog', { name: 'plan (2).txt' }).locator('pre')).toHaveText('My draft')
    expect((await a.bytes('/moved.txt')).toString()).toBe('Their change')
    expect((await a.bytes('/plan.txt')).toString()).toBe('Private replacement')
    await a.dispose()
  })
}

test('not UTF-8, too large and read-only shares are shown, not edited', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const owner = await person(baseURL!, info, 'txo')
  const reader = await person(baseURL!, info, 'txr')
  await owner.mkdir('/Shared')
  await owner.put('/Shared/list.txt', 'Read only here.\n')
  // Latin-1: "café" with a lone 0xe9.
  await owner.put('/latin.txt', Buffer.from([0x63, 0x61, 0x66, 0xe9, 0x0a]))
  await owner.put('/big.log', Buffer.alloc(5 * 1024 * 1024 + 10, 'log line\n'))
  const toReader = await owner.share({ path: '/Shared', type: 'user', withId: reader.id, permissions: 1 })
  await placeShare(baseURL!, reader.name, toReader.id)
  const bad = watchPage(page)

  await signIn(page, owner.name, password)
  await signedIn(page)
  await page.goto('/files/all')
  let v = await openFile(page, 'latin.txt')
  await expect(v.getByRole('note')).toHaveText('Not UTF-8 text: shown read-only.')
  await expect(v.getByRole('button', { name: 'Edit' })).toHaveCount(0)
  await shot(page, info, 'txt-08-not-utf8')
  await v.getByRole('button', { name: 'Close' }).click()
  v = await openFile(page, 'big.log')
  await expect(v.getByRole('note')).toContainText('shown read-only')
  await expect(v.getByRole('button', { name: 'Edit' })).toHaveCount(0)
  await v.getByRole('button', { name: 'Close' }).click()

  await page.context().clearCookies()
  await signIn(page, reader.name, password)
  await signedIn(page)
  const where = (await reader.list('/')).find((c) => c.name === 'Shared')!.path
  await page.goto('/files/all/' + where.split('/').filter(Boolean).map(encodeURIComponent).join('/'))
  v = await openFile(page, 'list.txt')
  await expect(v.locator('pre')).toContainText('Read only here.')
  await expect(v.getByRole('button', { name: 'Edit' })).toHaveCount(0)
  expect(bad).toEqual([])
  await owner.dispose()
  await reader.dispose()
})
