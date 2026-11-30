// Repair a copy (internal/officerepair): a damaged .docx gets a repaired
// copy beside it from its menu in Files, the dialog names the copy and
// lists what it lacks, the original stays as it was; an intact file says
// so and makes no copy. At desktop, phone and iPhone (WebKit) widths. The
// repair needs no engine running: Office only has to be set up so the
// file counts as an office file. The editor's own Repair a copy (shown
// when the engine reports a failed load) has no file to show it with
// yet: the test below is marked fixme (docs/todo.md).
import { readFileSync } from 'node:fs'
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { session, setOffice } from './office-helpers'

const original = readFileSync(new URL('../../internal/officerepair/testdata/originals/pylib-document.docx', import.meta.url))
// The last tenth cut off, as an interrupted download leaves it.
const truncated = original.subarray(0, Math.floor(original.length * 0.9))

// rowAction opens a file's menu in Files and picks an entry.
async function rowAction(page: Page, name: string, action: string) {
  await page.getByRole('button', { name: `Actions for ${name}` }).click()
  await page.getByRole('menuitem', { name: action }).click()
}

test('a damaged document is repaired as a copy; an intact one is left alone', async ({ page, baseURL }, info) => {
  const admin = await session(baseURL!, 'admin', adminPassword())
  const view = await admin.json('GET', '/admin/office')
  const who = unique(info, 'orp')
  await makeUser(baseURL!, who)
  const me = await session(baseURL!, who)
  try {
    // Office set up with an engine nobody answers at: files count as
    // office files; the repair runs in Hearth alone.
    if (!view.settings.enabled || !view.settings.hearthOffice.url) {
      await setOffice(admin, { ...view.settings, enabled: true,
        hearthOffice: { url: 'http://127.0.0.1:9', internalUrl: 'http://127.0.0.1:9' }, wopiUrl: baseURL })
    }
    await me.put('/Report.docx', truncated)
    await me.put('/Intact.docx', original)
    await signIn(page, who, password)
    await signedIn(page)
    await page.goto('/files')
    await expect(page.getByText('Report.docx', { exact: true })).toBeVisible()

    await rowAction(page, 'Report.docx', 'Repair a copy')
    const dlg = page.getByRole('dialog', { name: 'Repair a copy' })
    await expect(dlg.getByText('Report (repaired).docx')).toBeVisible({ timeout: 30_000 })
    await expect(dlg.getByRole('list', { name: 'Not recovered' })).toContainText('1 picture missing')
    await expect(dlg.getByRole('button', { name: 'Open' })).toBeVisible()
    await shot(page, info, 'office-repair-01-done')
    await dlg.getByRole('button', { name: 'Done' }).click()
    await expect(page.getByText('Report (repaired).docx', { exact: true })).toBeVisible()
    await shot(page, info, 'office-repair-02-files')

    // The original is untouched, and the copy is a whole document.
    expect(Buffer.compare(await me.bytes('/Report.docx'), truncated)).toBe(0)
    const copy = await me.bytes('/Report (repaired).docx')
    expect(copy.subarray(0, 4).toString('latin1')).toBe('PK\u0003\u0004')

    // An intact file: said so, no copy.
    await rowAction(page, 'Intact.docx', 'Repair a copy')
    await expect(dlg.getByText('No damage found')).toBeVisible({ timeout: 30_000 })
    await shot(page, info, 'office-repair-03-intact')
    await dlg.getByRole('button', { name: 'Done' }).click()
    await expect(page.getByText('Intact (repaired).docx', { exact: true })).toHaveCount(0)
  } finally {
    await setOffice(admin, view.settings)
    await admin.ctx.dispose()
    await me.ctx.dispose()
  }
})

test('a file that is not a document at all is refused plainly', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'the refusal is the same at every width')
  const admin = await session(baseURL!, 'admin', adminPassword())
  const view = await admin.json('GET', '/admin/office')
  const who = unique(info, 'orx')
  await makeUser(baseURL!, who)
  const me = await session(baseURL!, who)
  try {
    if (!view.settings.enabled || !view.settings.hearthOffice.url) {
      await setOffice(admin, { ...view.settings, enabled: true,
        hearthOffice: { url: 'http://127.0.0.1:9', internalUrl: 'http://127.0.0.1:9' }, wopiUrl: baseURL })
    }
    await me.put('/Noise.docx', Buffer.from('not a zip, only words '.repeat(50)))
    await signIn(page, who, password)
    await signedIn(page)
    await page.goto('/files')
    await rowAction(page, 'Noise.docx', 'Repair a copy')
    const dlg = page.getByRole('dialog', { name: 'Repair a copy' })
    await expect(dlg.getByText('Nothing of this file could be recovered')).toBeVisible({ timeout: 30_000 })
    await shot(page, info, 'office-repair-04-nothing')
  } finally {
    await setOffice(admin, view.settings)
    await admin.ctx.dispose()
    await me.ctx.dispose()
  }
})

test('the editor offers Repair a copy when the engine cannot open a file', async ({ page, baseURL }, info) => {
  // Hearth Office opens a damaged .docx (cut short, not a zip, a zip of
  // junk) as plain text, asking for its encoding, so it never reports a
  // failed load for these; only Collabora did, and it is gone
  // (decisions.md, 2026-11-28). Fixed in the engine, not here.
  test.fixme(true, 'Hearth Office opens damaged documents as plain text instead of reporting a failed load')
  test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engine (scripts/office-engines.sh up)')
  test.skip(info.project.name !== 'desktop', 'the engine path is checked once')
  test.setTimeout(180_000)
  const who = unique(info, 'ore')
  await makeUser(baseURL!, who)
  const me = await session(baseURL!, who)
  try {
    // The engine reports a failed load (Action_Load_Resp with success
    // false) for a file it cannot read.
    const f = await me.put('/Broken.docx', Buffer.concat([Buffer.from('PK\u0003\u0004'), Buffer.alloc(2000, 7)]))
    await signIn(page, who, password)
    await signedIn(page)
    await page.goto('/office/' + f.id)
    await expect(page.locator('.office-bar').getByRole('button', { name: 'Repair a copy' })).toBeVisible({ timeout: 90_000 })
    await shot(page, info, 'office-repair-05-editor')
  } finally {
    await me.ctx.dispose()
  }
})
