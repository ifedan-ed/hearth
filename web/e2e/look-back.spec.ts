// A copy to look back at (docs/look-back.md), as an administrator sees
// it: the test server is backed up with its own command and the run
// restored with --look-back beside it (scripts/e2e-look-back.sh). The line
// at the top of every page, signed out too; what was there that night;
// nothing that makes something new; a clear word for the rest. Needs
// restic (scripts/fetch-restic.sh).
import { spawn, type ChildProcess } from 'node:child_process'
import { existsSync } from 'node:fs'
import { createServer } from 'node:net'
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, fillSignIn, isPhone, shot, shotThemes, signedIn, unique, watchPolicy } from './helpers'
import { audit } from './phone-audit'

test.skip(!existsSync('../.work/bin/restic'), 'restic not fetched (scripts/fetch-restic.sh)')

const port = () => new Promise<number>((resolve) => {
  const s = createServer().listen(0, '127.0.0.1', () => {
    const p = (s.address() as { port: number }).port
    s.close(() => resolve(p))
  })
})

let copy: ChildProcess | undefined
test.afterEach(() => { copy?.kill('SIGTERM') })

// line is the banner, whole, over everything at the top of the page.
async function line(page: Page) {
  const l = page.getByText(/^Copy of .+ \d{4}, .+\. Nothing can be changed here\.$/)
  await expect(l).toBeVisible()
  const cut = await l.evaluate((el) => {
    const r = document.createRange()
    r.selectNodeContents(el)
    const t = r.getBoundingClientRect(), b = el.getBoundingClientRect()
    const over = document.elementFromPoint(b.width / 2, b.height - 3)
    return { out: t.bottom > b.bottom || t.top < b.top || t.left < 0 || t.right > innerWidth, at: b.top, covered: over !== el }
  })
  expect(cut).toEqual({ out: false, at: 0, covered: false })
}

test('a copy to look back at reads as that night and takes no change', async ({ page, baseURL }, info) => {
  test.setTimeout(300_000)
  const tag = unique(info, 'lb')
  // The first project's names are plain: its picture is the manual's.
  const mark = info.project.name === 'desktop' ? '' : ` ${tag}`
  const folder = `Contract${mark}`
  const a = await api(baseURL!, 'admin', adminPassword())
  await a.call('POST', '/admin/backups/places', { name: tag, kind: 'local', params: { path: `${process.env.E2E_BACKUP_ROOT}/${tag}` } })
  await a.call('POST', '/files/folder', { path: `/${folder}` })
  await a.raw('PUT', `/files/content?path=${encodeURIComponent(`/${folder}/letter.md`)}`, Buffer.from('# The letter\n\nAs it was that night.'), 'text/markdown')
  const cals = (await a.call('GET', '/pim/collections')).collections as { id: number; kind: string }[]
  const day = new Date().toISOString().slice(0, 10)
  await a.call('POST', `/pim/calendars/${cals.find((c) => c.kind === 'calendar')!.id}/events`, { title: `Hearing${mark}`, start: `${day}T10:00:00`, end: `${day}T11:00:00`, timeZone: 'UTC' })
  const book = (await a.call('POST', '/notes/notebooks', { name: `Case notes${mark}` })) as { sections: { id: string }[] }
  const note = (await a.call('POST', `/notes/sections/${book.sections[0].id}/pages`, { title: 'First interview' })) as { id: string }
  await a.dispose()

  const p = await port()
  const base = `http://localhost:${p}`
  let said = ''
  copy = spawn('../scripts/e2e-look-back.sh', [String(p), tag], { stdio: ['ignore', 'pipe', 'pipe'] })
  copy.stdout!.on('data', (d) => { said += d })
  copy.stderr!.on('data', (d) => { said += d })
  await expect(async () => {
    expect(copy!.exitCode, said).toBeNull()
    expect((await fetch(`${base}/readyz`)).status).toBe(200)
  }).toPass({ timeout: 180_000 })

  const refusals = watchPolicy(page)
  const abroad: string[] = []
  page.on('request', (r) => { if (/^(https?|wss?):/.test(r.url()) && !r.url().startsWith(base) && !r.url().startsWith(base.replace('http', 'ws'))) abroad.push(r.url()) })

  await page.goto(base + '/')
  await line(page)
  await shotThemes(page, info, 'look-back-1-signin')
  await fillSignIn(page, 'admin', adminPassword())
  await signedIn(page)

  const faults: string[] = []
  const look = async (path: string, name: string, ready: () => Promise<unknown>) => {
    await page.goto(base + path)
    // Every page is walked and what is wrong with each said at the end.
    await ready().catch((e) => faults.push(`${name}: ${String(e).slice(0, 400)}`))
    await line(page)
    const makes = await page.locator('.btn, .icon-btn').filter({ hasText: /^New( |$)/ }).filter({ visible: true }).count()
    if (makes) faults.push(`${name}: ${makes} buttons make something new`)
    await shot(page, info, `look-back-${name}`)
    if (isPhone(info)) for (const f of await audit(page, info, `look-back-${name}`)) faults.push(`${name}: ${f.kind} ${f.detail}`)
  }
  await look('/', '2-home', () => expect(page.getByRole('main').first()).toBeVisible())
  await look(`/files/all/${encodeURIComponent(folder)}`, '3-files', () => expect(page.getByRole('link', { name: 'letter.md', exact: true })).toBeVisible())
  await page.getByRole('link', { name: 'letter.md', exact: true }).click()
  await expect(page.getByText('As it was that night.')).toBeVisible()
  await line(page)
  await shot(page, info, 'look-back-4-file')
  await look(`/calendar/day/${day}`, '5-calendar', () => expect(page.getByText(`Hearing${mark}`).first()).toBeVisible())
  await look('/contacts', '6-contacts', () => page.waitForLoadState('networkidle'))
  await look('/tasks', '7-tasks', () => page.waitForLoadState('networkidle'))
  await look(`/notes/p/${note.id}`, '8-note', async () => {
    await expect(page.getByLabel('Page title')).toHaveValue('First interview')
    await expect(page.getByText('Read only')).toBeVisible()
  })
  await look('/admin/users', '9-people', () => expect(page.getByText('Ada Admin').first()).toBeVisible())
  await look('/admin/audit', '10-audit', () => expect(page.getByText(/Signed in/).first()).toBeVisible())
  await look('/admin/holds', '11-holds', () => expect(page.getByRole('heading', { name: 'Legal holds' }).first()).toBeVisible())
  await look('/admin/backups', '12-backups', () => page.waitForLoadState('networkidle'))
  await look('/settings', '13-settings', () => page.waitForLoadState('networkidle'))
  await look('/references', '14-references', () => page.waitForLoadState('networkidle'))

  // A file may be read and no more, so its menu offers no change of it;
  // what is still offered is refused with the copy's own words.
  await page.goto(`${base}/files/all/${encodeURIComponent(folder)}`)
  await page.getByRole('button', { name: 'Actions for letter.md' }).click()
  await expect(page.getByRole('menuitem', { name: 'Rename' })).toHaveCount(0)
  await expect(page.getByRole('menuitem', { name: 'Delete' })).toHaveCount(0)
  await page.getByRole('menuitem', { name: 'Add to favourites' }).click()
  await expect(page.getByText('This is a copy for looking back. Nothing can be changed here.').first()).toBeVisible()
  await shot(page, info, 'look-back-15-refused')
  await page.reload()
  await expect(page.getByRole('link', { name: 'letter.md', exact: true })).toBeVisible()

  expect(faults).toEqual([])
  expect(abroad).toEqual([])
  expect(refusals).toEqual([])
})
