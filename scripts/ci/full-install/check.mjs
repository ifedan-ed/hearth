// check.mjs PART: the installed Hearth used in a browser, as people would.
import { chromium } from 'playwright'
import { expect } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import { readFileSync, writeFileSync } from 'node:fs'
const { BASE, OUT, AGE } = process.env
const part = process.argv[2]
const pw = readFileSync('pw', 'utf8').trim()
const chrome = await chromium.launch({ args: ['--use-fake-ui-for-media-stream', '--use-fake-device-for-media-stream', '--autoplay-policy=no-user-gesture-required', '--ignore-certificate-errors'] })
const pages = {}
const wait = (ms) => new Promise((r) => setTimeout(r, ms))
async function until(what, f, ms = 60000) {
  const t = Date.now(); let last
  while (Date.now() - t < ms) { try { const v = await f(); if (v) return v } catch (e) { last = e } await wait(500) }
  throw new Error(`${what}: not after ${ms} ms ${last?.message ?? ''}`)
}
async function person(login) {
  const p = await (await chrome.newContext({ baseURL: BASE, viewport: { width: 1280, height: 800 }, locale: 'en-GB', permissions: ['camera', 'microphone'], ignoreHTTPSErrors: true })).newPage()
  pages[login] = p
  p.on('pageerror', (e) => console.log(`[${login}] page error: ${e.message}`))
  p.on('console', (m) => m.type() === 'error' && console.log(`[${login}] ${m.text().slice(0, 300)}`))
  await p.goto('/')
  await p.getByLabel('Username or email').fill(login)
  await p.getByRole('button', { name: 'Next', exact: true }).click()
  await p.getByLabel('Password', { exact: true }).fill(pw)
  await p.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(p.getByRole('heading', { level: 1, name: /^Good (morning|afternoon|evening)/ })).toBeVisible({ timeout: 30000 })
  return p
}
const ask = (p, method, path, body) => p.evaluate(async ({ method, path, body }) => {
  const me = await (await fetch('/api/v1/auth/me')).json()
  const text = typeof body === 'string'
  const r = await fetch(`/api/v1${path}`, { method, headers: { 'X-CSRF-Token': me.csrf, ...(body && !text ? { 'Content-Type': 'application/json' } : {}) }, body: body && !text ? JSON.stringify(body) : body })
  const said = await r.text()
  if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${said.slice(0, 300)}`)
  try { return JSON.parse(said) } catch { return said }
}, { method, path, body })
const words = async (p, path) => {
  const b = await p.evaluate(async (path) => { const r = await fetch('/api/v1/files/content?path=' + encodeURIComponent(path)); return Array.from(new Uint8Array(await r.arrayBuffer())) }, path)
  writeFileSync('doc.zip', Buffer.from(b))
  try { return execFileSync('unzip', ['-p', 'doc.zip', 'word/document.xml'], { stdio: ['ignore', 'pipe', 'ignore'] }).toString().replace(/<[^>]+>/g, '') } catch { return '' }
}
// Into the open document, at its start, and saved.
async function typed(a, line) {
  await expect(a.locator('.office-stage[data-loaded-ms]')).toBeVisible({ timeout: 120000 })
  await wait(5000)
  for (let i = 0; i < 4; i++) for (const f of a.frames()) for (const s of ['button:has-text("Got it")', 'button:has-text("Skip")', 'button[aria-label="Close dialog"]']) { const e = f.locator(s).first(); if (await e.isVisible().catch(() => false)) await e.click({ timeout: 2000 }).catch(() => {}) }
  const box = await a.locator('.office-frame').boundingBox()
  await a.mouse.click(box.x + box.width / 2, box.y + box.height * 0.55)
  await a.keyboard.press('Control+Home'); await a.keyboard.type(line, { delay: 30 }); await a.keyboard.press('Control+s')
}
const openTalk = async (p) => { await p.goto('/talk'); await expect(p.getByRole('list', { name: 'Chats' }).or(p.getByText('No chats yet')).first()).toBeVisible({ timeout: 20000 }) }
const GROUP = 'Clinic'
async function group(p) {
  await openTalk(p)
  if (await p.getByRole('list', { name: 'Chats' }).getByText(GROUP).count()) return p.getByRole('list', { name: 'Chats' }).getByText(GROUP).first().click()
  await p.getByRole('button', { name: 'New', exact: true }).first().click()
  await p.getByRole('menuitem', { name: 'New chat' }).click()
  const d = p.getByRole('dialog', { name: 'New chat' })
  for (const l of ['ana', 'ben']) { await d.getByLabel('Find people').fill(l); await d.getByRole('option').first().getByRole('button').click() }
  await d.getByLabel('Group name').fill(GROUP)
  await d.getByRole('tab', { name: 'Standard' }).click()
  await d.getByRole('button', { name: 'Start' }).click()
  await expect(d).toHaveCount(0, { timeout: 30000 })
}
const media = (p) => p.evaluate(async () => {
  const out = { others: 0, frames: 0, sound: 0 }
  for (const o of globalThis.hearthCall?.remoteParticipants.values() ?? []) {
    out.others++
    for (const pub of o.trackPublications.values()) (await pub.track?.getRTCStatsReport())?.forEach((s) => { if (s.type === 'inbound-rtp') { out.frames += s.framesDecoded ?? 0; out.sound += s.totalAudioEnergy ?? 0 } })
  }
  return out
})
const callOf = (p) => p.getByRole('dialog', { name: `Call: ${GROUP}` })
async function calling() {
  const a = await person('admin'), b = await person('ana')
  await openTalk(b); await group(a)
  await b.getByRole('list', { name: 'Chats' }).getByText(GROUP).first().click()
  await a.getByRole('button', { name: 'Video call' }).click({ timeout: 30000 })
  await b.getByRole('alertdialog', { name: `Video call from ${GROUP}` }).getByRole('button', { name: 'Answer' }).click({ timeout: 45000 })
  for (const p of [a, b]) await until('picture and sound', async () => { const m = await media(p); return m.others === 1 && m.frames > 5 && m.sound > 0 })
  console.log('call: picture and sound both ways', JSON.stringify([await media(a), await media(b)]))
  return [a, b]
}
const leave = async (...ps) => { for (const p of ps) await callOf(p).getByRole('button', { name: 'Leave' }).click({ timeout: 8000 }).catch(() => {}) }

const parts = {
  async plain() {
    const a = await person('admin')
    await ask(a, 'POST', '/files/folder', { path: '/Papers' })
    await ask(a, 'PUT', '/files/content?path=' + encodeURIComponent('/Papers/note.txt'), 'by train')
    await a.goto('/files'); await expect(a.getByText('Papers').first()).toBeVisible()
    await a.goto('/admin'); await expect(a.getByRole('heading', { level: 1 }).first()).toBeVisible()
    await a.screenshot({ path: `${OUT}/admin.png` })
    await person('ana')
  },
  async office() {
    const a = await person('admin'), name = `Minutes${Date.now()}`, line = 'Written in the browser'
    await a.goto('/files')
    await a.getByRole('button', { name: 'New', exact: true }).click()
    await a.getByRole('menuitem', { name: 'New document' }).click()
    const d = a.getByRole('dialog', { name: 'New document' })
    await d.getByLabel('Name').fill(name); await d.getByRole('button', { name: 'Create' }).click()
    await typed(a, line)
    await a.screenshot({ path: `${OUT}/office.png` })
    await until('the saved words', async () => (await words(a, `/${name}.docx`)).includes(line), 90000)
    writeFileSync('minutes', name)
    try { writeFileSync('minutes-first', name, { flag: 'wx' }) } catch { /* the first one stays */ }
    console.log('office: typed, saved and read back from', name + '.docx')
  },
  // The first document, made before an update: opened, added to, saved.
  async reopen() {
    const a = await person('admin'), path = `/${readFileSync('minutes-first', 'utf8')}.docx`, line = `Added ${Date.now()} `
    const file = (await ask(a, 'GET', '/files/list?path=%2F')).children.find((f) => `/${f.name}` === path)
    await a.goto(`/office/${file.id}`); await typed(a, line)
    await a.screenshot({ path: `${OUT}/reopen.png` })
    const both = (t) => t.includes(line.trim()) && t.includes('Written in the browser')
    await until('the old words and the new', async () => both(await words(a, path)), 90000)
    console.log('reopen: the first document opened, added to and saved')
  },
  async call() {
    const [a, b] = await calling()
    await a.screenshot({ path: `${OUT}/call.png` }); await leave(a, b)
  },
  async record() {
    const [a, b] = await calling()
    await callOf(a).getByRole('button', { name: 'Record', exact: true }).click({ timeout: 30000 })
    await expect(b.getByRole('status').filter({ hasText: /^Recording$/ })).toBeVisible({ timeout: 60000 })
    await wait(15000); await a.screenshot({ path: `${OUT}/recording.png` }); await leave(a, b)
    const got = await until('the video in Files', async () => (await ask(a, 'GET', '/files/list?path=/Recordings')).children?.[0], 180000)
    console.log('recording:', got.name, got.size, 'bytes'); if (!(got.size > 100000)) throw new Error('the video is empty')
  },
  async backup() {
    const p = await person('admin')
    await p.goto('/admin/backups')
    const where = p.getByRole('region', { name: 'Where' })
    await where.getByRole('button', { name: 'Add a place' }).click()
    const add = p.getByRole('dialog', { name: 'Add a place' })
    await add.getByLabel('Name').fill('Office'); await add.getByLabel('Kind').selectOption('local'); await add.getByLabel('Folder').fill('/data/backups/hearth')
    await add.getByRole('button', { name: 'Save' }).click(); await expect(add).toBeHidden()
    const row = where.getByRole('listitem', { name: 'Office', exact: true })
    await row.getByRole('button', { name: 'Check' }).click(); await expect(row.getByText('Working')).toBeVisible({ timeout: 60000 })
    const plan = p.getByRole('form', { name: 'When' })
    await plan.getByLabel('Master key copy: age public key').fill(AGE); await plan.getByRole('button', { name: 'Save' }).click()
    await expect(p.getByText('Saved', { exact: true }).first()).toBeVisible()
    await p.getByRole('button', { name: 'Back up now' }).click()
    const last = p.getByRole('region', { name: 'State' }).locator('.setting').filter({ hasText: 'Last backup' }).locator('.badge')
    await expect(last).toHaveText('Done', { timeout: 180000 })
    await p.reload(); await expect(row.locator('.badge')).toHaveText('Done', { timeout: 30000 })
    await p.screenshot({ path: `${OUT}/backups.png` })
  },
  // Through another proxy, on what `plain` made.
  async proxy() {
    const a = await person('admin'), path = '/files/content?path=' + encodeURIComponent('/Papers/note.txt')
    if (await ask(a, 'GET', path) !== 'by train') throw new Error('the note changed')
    await ask(a, 'PUT', '/files/content?path=' + encodeURIComponent(`/Papers/proxy-${Date.now()}.txt`), 'x'.repeat(20 << 20))
    await a.goto('/files'); await expect(a.getByText('Papers').first()).toBeVisible()
    await person('ana')
    console.log('proxy: sign-in, reading, and 20 MiB written')
  },
  async after() {
    const a = await person('admin'), name = readFileSync('minutes', 'utf8')
    if (await ask(a, 'GET', '/files/content?path=' + encodeURIComponent('/Papers/note.txt')) !== 'by train') throw new Error('the note changed')
    if (!(await words(a, `/${name}.docx`)).includes('Written in the browser')) throw new Error('the document changed')
    await openTalk(a); await a.getByRole('list', { name: 'Chats' }).getByText(GROUP).first().click()
    await expect(a.getByRole('button', { name: 'Video call' })).toBeVisible({ timeout: 30000 })
    const b = await person('ana'); await openTalk(b); await expect(b.getByRole('list', { name: 'Chats' }).getByText(GROUP).first()).toBeVisible()
    console.log('after: the note, the document, the people and the chat are there')
  },
  async clamav() {
    const a = await person('admin')
    const seen = await until('the scanner answers', async () => { const v = JSON.stringify(await ask(a, 'GET', '/admin/scan')); return /"answering":true/i.test(v) && v }, 120000).catch(async (e) => { console.log(JSON.stringify(await ask(a, 'GET', '/admin/scan')).slice(0, 600)); throw e })
    console.log(seen.slice(0, 400))
    // The test file every scanner knows; in two halves, so this file is not one.
    await ask(a, 'PUT', '/files/content?path=' + encodeURIComponent('/Papers/eicar.txt'), 'X5O!P%@AP[4\\PZX54(P^)7CC)7}$' + 'EICAR-STANDARD-ANTIVIRUS-TEST-FILE!$H+H*')
    await until('the finding', async () => JSON.stringify(await ask(a, 'GET', '/admin/scan')).includes('eicar.txt'), 120000)
    console.log('virus scan: the test file was found')
  },
  async languagetool() {
    const a = await person('admin')
    const got = JSON.stringify(await ask(a, 'GET', '/office/proofing/languages'))
    if (!got.includes('en')) throw new Error(got.slice(0, 300)); console.log('proofing: languages', got.length, 'characters')
  },
  async vault() {
    const a = await person('admin')
    console.log('passwords:', JSON.stringify(await ask(a, 'GET', '/passwords')).slice(0, 400))
    await a.goto('/passwords'); await wait(4000); await a.screenshot({ path: `${OUT}/passwords.png` })
  },
  async signer() {
    const a = await person('admin')
    console.log('signer:', JSON.stringify(await ask(a, 'GET', '/admin/profile-signing')).slice(0, 600))
    await a.goto('/admin/profile-signing'); await expect(a.getByRole('heading', { name: 'Profile signing', level: 1 })).toBeVisible()
    await wait(2000); await a.screenshot({ path: `${OUT}/signer.png` })
    if (await a.getByText('No signing service').isVisible()) throw new Error('Hearth sees no signer')
  },
  async mail() {
    const a = await person('admin')
    await a.goto('/admin/mailboxes')
    await expect(a.getByText('Hearth Mail connected').first()).toBeVisible({ timeout: 60000 })
    await a.screenshot({ path: `${OUT}/mailboxes.png`, fullPage: true })
  },
}
try { await parts[part]() } catch (e) {
  console.log('FAILED', part, String(e.message).split('\n').slice(0, 12).join('\n'))
  for (const [n, p] of Object.entries(pages)) await p.screenshot({ path: `${OUT}/fail-${part}-${n}.png` }).catch(() => {})
  process.exitCode = 1
}
await chrome.close()
