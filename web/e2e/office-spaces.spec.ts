// Office documents in a space's library, in the real engine
// (scripts/office-engines.sh): the editor for the owner and editors, the
// same editor read only for readers, the approved version under content
// approval, saves that land in the library, and the way back to it.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { makeUser, isPhone, password, shot, signIn, signedIn, unique } from './helpers'
import { canvasHash, dismiss, docText, editor, loaded, session, type, until, withParts, zipPart } from './office-helpers'

test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engine (scripts/office-engines.sh up)')
test.setTimeout(240_000)

type Session = Awaited<ReturnType<typeof session>>

// put writes to a library as its screen does, and returns the file.
async function put(s: Session, base: string, name: string, data: Buffer) {
  const csrf = (await (await s.ctx.get('/api/v1/auth/me')).json()).csrf as string
  const r = await s.ctx.put(`/api/v1${base}/content?path=${encodeURIComponent('/' + name)}`, { data, headers: { 'X-CSRF-Token': csrf } })
  expect(r.status()).toBe(200)
  return r.json() as Promise<{ id: number; approval?: string }>
}
const read = async (s: Session, base: string, name: string) => {
  const r = await s.ctx.get(`/api/v1${base}/content?path=${encodeURIComponent('/' + name)}`)
  expect(r.status()).toBe(200)
  return r.body()
}

async function world(baseURL: string, info: TestInfo, library: Record<string, unknown>) {
  const names = { owner: unique(info, 'xo'), editor: unique(info, 'xe'), reader: unique(info, 'xr') }
  await makeUser(baseURL, names.owner)
  const e = await makeUser(baseURL, names.editor)
  const r = await makeUser(baseURL, names.reader)
  const o = await session(baseURL, names.owner)
  const team = await o.json('POST', '/teams', { name: unique(info, 'Club ') })
  await o.json('PUT', `/teams/${team.team.id}/members/${e.id}`, { role: 'member' })
  const space = await o.json('GET', `/space-of-team/${team.team.id}`)
  const root = `/spaces/${space.id}`
  const perms = await o.json('GET', `${root}/permissions?kind=space&object=${space.id}`)
  await o.json('PUT', `${root}/permissions`, { object: { kind: 'space', id: space.id }, grants: [...perms.grants, { kind: 'user', id: r.id, level: 'read' }] })
  const lib = await o.json('POST', `${root}/libraries`, { title: 'Budgets', ...library })
  // The blank files Office makes, given their words.
  const blank = async (kind: string, name: string) => {
    await o.json('POST', '/office/new', { folder: '/', kind, name: name.replace(/\.\w+$/, '') })
    return o.bytes('/' + name)
  }
  return { o, names, blank, base: `${root}/libraries/${lib.id}`, url: `/spaces/${space.slug}/libraries/${lib.id}` }
}

async function open(page: Page, who: string, url: string, name: string) {
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto(url)
  await page.getByRole('grid', { name: 'Files' }).getByRole('button', { name, exact: true }).click()
  await loaded(page)
  const frame = await editor(page)
  await dismiss(page)
  return frame
}

const back = (page: Page) => page.getByRole('button', { name: 'Back', exact: true }).click()

for (const role of ['owner', 'editor', 'reader'] as const) {
  test(`a workbook and a document open in Office for the ${role}`, async ({ page, baseURL }, info) => {
    const w = await world(baseURL!, info, { showInFiles: role !== 'reader' })
    await put(w.o, w.base, 'Budget 2027.xlsx', await w.blank('spreadsheet', 'Budget 2027.xlsx'))
    const words = withParts(await w.blank('document', 'Rules.docx'), { 'word/document.xml': (x) => x.replace(/<w:body>/, '<w:body><w:p><w:r><w:t>KEEPTHEGATESHUT</w:t></w:r></w:p>') })
    await put(w.o, w.base, 'Rules.docx', words)
    for (const name of ['Budget 2027.xlsx', 'Rules.docx']) {
      const frame = name.endsWith('xlsx') ? await open(page, w.names[role], w.url, name) : await (async () => {
        await page.getByRole('grid', { name: 'Files' }).getByRole('button', { name, exact: true }).click()
        await loaded(page)
        return editor(page)
      })()
      // The engine, on its own page, with the document drawn; never the
      // PDF rendering in a dialog.
      await expect(page).toHaveURL(/\/office\/\d+\?from=/)
      await expect(page.getByRole('dialog', { name })).toHaveCount(0)
      expect(await canvasHash(frame)).not.toBe(0)
      await expect(page.locator('.office-badge')).toHaveCount(role === 'reader' ? 1 : 0)
      await expect(page.getByRole('button', { name: 'Edit', exact: true })).toHaveCount(0)
      await shot(page, info, `office-spaces-${role}-${name.endsWith('xlsx') ? 'xlsx' : 'docx'}`)
      await back(page)
      await expect(page).toHaveURL(w.url)
    }
    await w.o.ctx.dispose()
  })
}

test('an editor changes a workbook in the library and finds it changed', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'typing into a workbook is checked at desktop width')
  const w = await world(baseURL!, info, { showInFiles: false })
  const name = 'Budget 2027.xlsx'
  await put(w.o, w.base, name, await w.blank('spreadsheet', name))
  await open(page, w.names.editor, w.url, name)
  // The sheet opens on A1.
  await page.locator('.office-frame').click({ position: { x: 400, y: 400 } })
  await page.keyboard.press('Control+Home')
  await page.keyboard.type('SEEDMONEY', { delay: 30 })
  await page.keyboard.press('Enter')
  await page.keyboard.press('Control+s')
  const saved = async () => (zipPart(await read(w.o, w.base, name), 'xl/sharedStrings.xml')).includes('SEEDMONEY')
  expect(await until(saved), 'the library has the change').toBe(true)
  expect((await w.o.json('GET', `${w.base}/versions?path=${encodeURIComponent('/' + name)}`)).versions.length).toBeGreaterThan(0)
  await back(page)
  await expect(page).toHaveURL(w.url)
  await page.getByRole('grid', { name: 'Files' }).getByRole('button', { name, exact: true }).click()
  await loaded(page)
  await editor(page)
  await shot(page, info, 'office-spaces-reopened')
  expect(await saved()).toBe(true)
  await w.o.ctx.dispose()
})

test('a reader opens the approved document while an editor writes the next', async ({ page, browser, baseURL }, info) => {
  test.skip(isPhone(info), 'typing into a document is checked at desktop width')
  const w = await world(baseURL!, info, { contentApproval: true })
  const name = 'Rules.docx'
  await put(w.o, w.base, name, await w.blank('document', name))
  await open(page, w.names.editor, w.url, name)
  const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 } })
  const reader = await ctx.newPage()
  const seen = await open(reader, w.names.reader, w.url, name)
  await expect(reader.locator('.office-badge')).toBeVisible()
  await reader.waitForTimeout(2000)
  const before = await canvasHash(seen)
  await type(page, 'SECRETDRAFT')
  await page.keyboard.press('Control+s')
  expect(await until(async () => docText(await read(w.o, w.base, name)).includes('SECRETDRAFT')), 'the draft is saved').toBe(true)
  expect((await w.o.json('GET', `${w.base}/doc?path=/${name}`)).approval).toBe('pending')
  // The reader is not in the editor's session, and opening it again still
  // brings the approved words.
  await reader.waitForTimeout(3000)
  expect(await canvasHash(seen), 'the reader sees nothing of the draft').toBe(before)
  const r = await session(baseURL!, w.names.reader)
  expect(docText(await read(r, w.base, name))).not.toContain('SECRETDRAFT')
  await back(reader)
  await expect(reader).toHaveURL(w.url)
  await reader.getByRole('grid', { name: 'Files' }).getByRole('button', { name, exact: true }).click()
  await loaded(reader)
  await shot(reader, info, 'office-spaces-approved')
  await r.ctx.dispose()
  await w.o.ctx.dispose()
  await ctx.close()
})
