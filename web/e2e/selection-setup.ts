// Sample data for the selection tests (selection.spec.ts and its
// screenshots): a person with a folder of files, a Photos timeline, mail,
// a notebook's pages, a space's library and list. Everything is made up;
// only the throwaway test mail server's mailboxes are written to.
import { execFileSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { expect, request, type TestInfo } from '@playwright/test'
import { makeUser, password, unique } from './helpers'
import { boxes, connect, deliver, message } from './mail'

/** A client signed in as login, with raw uploads as well as JSON calls. */
export async function client(baseURL: string, login: string) {
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const r = await ctx.post('/api/v1/auth/signin', { data: { login, password } })
  expect(r.status()).toBe(200)
  const headers = { 'X-CSRF-Token': (await r.json()).csrf as string }
  const call = async (method: string, path: string, data?: unknown) => {
    const res = await ctx.fetch('/api/v1' + path, { method, data, headers })
    if (res.status() >= 400) throw new Error(`${method} ${path}: ${res.status()} ${await res.text()}`)
    return res.status() === 204 ? null : res.json()
  }
  const put = async (path: string, body: string | Buffer) => {
    const res = await ctx.put(path, { data: body, headers })
    expect(res.status(), await res.text()).toBeLessThan(300)
  }
  return { call, put, dispose: () => ctx.dispose() }
}

const fx = (name: string) => readFileSync(join(import.meta.dirname, 'fixtures', name))

/** A person whose /Work folder holds a sub-folder and fourteen files, two of them pictures. */
export async function filesPerson(baseURL: string, info: TestInfo) {
  const name = unique(info, 'sel')
  await makeUser(baseURL, name)
  const c = await client(baseURL, name)
  await c.call('POST', '/files/folder', { path: '/Work' })
  await c.call('POST', '/files/folder', { path: '/Work/Archive' })
  for (let i = 1; i <= 12; i++) await c.put(`/api/v1/files/content?path=${encodeURIComponent(`/Work/report-${String(i).padStart(2, '0')}.txt`)}`, `Report ${i}\n`)
  await c.put(`/api/v1/files/content?path=${encodeURIComponent('/Work/photo.png')}`, fx('photo.png'))
  await c.put(`/api/v1/files/content?path=${encodeURIComponent('/Work/sunset.png')}`, fx('sunset.png'))
  await c.dispose()
  return name
}

/** A person with count files in /Many (for the speed figures). */
export async function manyFiles(baseURL: string, info: TestInfo, count: number) {
  const name = unique(info, 'big')
  await makeUser(baseURL, name)
  const c = await client(baseURL, name)
  await c.call('POST', '/files/folder', { path: '/Many' })
  let next = 0
  await Promise.all(Array.from({ length: 32 }, async () => {
    while (next < count) {
      const i = next++
      await c.put(`/api/v1/files/content?path=${encodeURIComponent(`/Many/file-${String(i).padStart(5, '0')}.txt`)}`, `${i}`)
    }
  }))
  await c.dispose()
  return name
}

/** A person with a Photos timeline of made-up pictures (scripts/photogen). */
export async function photosPerson(baseURL: string, info: TestInfo, count = 12) {
  const name = unique(info, 'phs')
  await makeUser(baseURL, name)
  const c = await client(baseURL, name)
  await c.call('POST', '/files/folder', { path: '/Photos' })
  const root = join(process.cwd(), '..', '.work', 'e2e')
  mkdirSync(root, { recursive: true })
  const dir = mkdtempSync(join(root, 'selphotos-'))
  try {
    execFileSync('go', ['run', './scripts/photogen', 'samples', dir, String(count)], { cwd: '..', stdio: 'ignore' })
    // Stills only: one tile per file.
    const files = readdirSync(dir).filter((f) => /\.(jpe?g|png)$/i.test(f))
    for (const f of files) await c.put(`/api/v1/files/content?path=${encodeURIComponent('/Photos/' + f)}`, readFileSync(join(dir, f)))
    await expect.poll(async () => (await c.call('GET', '/photos/timeline')).count, { timeout: 90_000 }).toBe(files.length)
    return { name, count: files.length }
  } finally {
    rmSync(dir, { recursive: true, force: true })
    await c.dispose()
  }
}

/** A person with a test mailbox connected and eight messages in its inbox. */
export async function mailPerson(baseURL: string, info: TestInfo) {
  const [box] = boxes()
  const name = unique(info, 'mls')
  await makeUser(baseURL, name)
  const tag = name.slice(-6)
  for (let i = 1; i <= 8; i++) {
    await deliver(box, message({ from: `sender${i}@example.org`, fromName: `Sender ${i}`, to: box.login, subject: `Selection ${tag} ${i}`, text: `Message ${i}` }))
  }
  await connect(baseURL, name, password, [box])
  return { name, tag }
}

/** A person with a notebook whose first section holds six pages. */
export async function notesPerson(baseURL: string, info: TestInfo) {
  const name = unique(info, 'nts')
  await makeUser(baseURL, name)
  const c = await client(baseURL, name)
  const nb = await c.call('POST', '/notes/notebooks', { name: 'Work' })
  const section = nb.sections[0].id as number
  for (let i = 1; i <= 6; i++) await c.call('POST', `/notes/sections/${section}/pages`, { title: `Page ${i}` })
  await c.dispose()
  return { name, section }
}

/** A person owning a team's space, with five files in its library and five items in a list. */
export async function spacesPerson(baseURL: string, info: TestInfo) {
  const name = unique(info, 'sts')
  await makeUser(baseURL, name)
  const c = await client(baseURL, name)
  const team = (await c.call('POST', '/teams', { name: unique(info, 'Sel ') })).team
  const space = await c.call('GET', `/space-of-team/${team.id}`)
  const lib = (await c.call('GET', `/spaces/${space.id}/contents`)).libraries[0].id as number
  for (let i = 1; i <= 5; i++) await c.put(`/api/v1/spaces/${space.id}/libraries/${lib}/content?path=${encodeURIComponent(`/minutes-${i}.txt`)}`, `Minutes ${i}`)
  const list = await c.call('POST', `/spaces/${space.id}/lists`, { title: 'Jobs', template: 'custom' })
  for (let i = 1; i <= 5; i++) await c.call('POST', `/spaces/${space.id}/lists/${list.id}/items`, { data: { title: `Job ${i}` } })
  await c.dispose()
  return { name, library: `/spaces/${space.slug}/libraries/${lib}`, list: `/spaces/${space.slug}/lists/${list.id}` }
}

/** A person whose own reference library holds six records. */
export async function referencesPerson(baseURL: string, info: TestInfo) {
  const name = unique(info, 'rfs')
  await makeUser(baseURL, name)
  const c = await client(baseURL, name)
  const lib = (await c.call('GET', '/references/libraries')).libraries[0].id as number
  for (let i = 1; i <= 6; i++) await c.call('POST', `/references/libraries/${lib}/items`, { csl: { type: 'article-journal', title: `Study ${i}`, issued: { 'date-parts': [[2020 + i]] } } })
  await c.dispose()
  return name
}
