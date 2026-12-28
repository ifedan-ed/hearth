// Group calls between three whole Hearths (scripts/fedbed), each with its
// own name, certificate, database and LiveKit, with a browser at each: the
// call starts at a server that does not carry it, everybody sees and hears
// both others, somebody is taken out during it and comes back in, the host
// moderates, and the servers go away for a while. Only when asked for by
// name (--project servers), as on the test machine: it starts fifteen containers.
import { execFileSync, spawn, type ChildProcess } from 'node:child_process'
import { mkdirSync, mkdtempSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium, expect, test, type Browser, type Page } from '@playwright/test'
import { chromeArgs, openTalk } from './calls'
import { shot, signedIn, signIn } from './helpers'

test.skip(process.env.E2E_SERVERS !== '1', '--project servers starts three servers')

const root = join(dirname(fileURLToPath(import.meta.url)), '../..')
const docker = (...args: string[]) => execFileSync('docker', args, { encoding: 'utf8' })

type Bed = { password: string; servers: Record<'harbor' | 'cedar' | 'birch', { host: string; port: string; app: string; caddy: string }> }
let bed: Bed
let running: ChildProcess
let chrome: Browser
let ben: Page, ivy: Page, kai: Page

test.beforeAll(async ({}, info) => {
  test.setTimeout(600_000)
  const under = process.env.TMPDIR ?? join(root, '.work')
  mkdirSync(under, { recursive: true })
  const dir = mkdtempSync(join(under, 'servers.'))
  for (const d of ['bin', 'bed']) mkdirSync(join(dir, d))
  const go = (out: string, ...what: string[]) => execFileSync('go', ['build', '-o', out, ...what], { cwd: root, env: { ...process.env, CGO_ENABLED: '0' }, stdio: ['ignore', 'inherit', 'inherit'] })
  go(join(dir, 'bin') + '/', './cmd/hearth', './cmd/hearth-jail')
  go(join(dir, 'fedbed'), './scripts/fedbed')
  running = spawn(join(dir, 'fedbed'), ['-dir', join(dir, 'bed'), '-bin', join(dir, 'bin'), '-livekit', join(root, 'deploy/livekit'), '-hold'], { cwd: root, stdio: ['pipe', 'pipe', 'inherit'] })
  bed = await new Promise<Bed>((ok, no) => {
    let said = ''
    running.stdout!.on('data', (b: Buffer) => {
      said += b.toString()
      const line = /^READY (.*)\n/m.exec(said)
      if (line) ok(JSON.parse(line[1]) as Bed)
    })
    running.on('exit', (code) => no(new Error(`the servers did not start: ${code} ${said}`)))
  })
  // Their names, and those of their calls, lead to each one's Caddy.
  const rules = Object.values(bed.servers).flatMap((s) => [s.host, `calls.${s.host}`].map((h) => `MAP ${h}:443 127.0.0.1:${s.port}`)).join(',')
  chrome = await chromium.launch({ args: [...chromeArgs, `--host-resolver-rules=${rules}`] })
  const at = async (server: keyof Bed['servers'], login: string) => {
    const { defaultBrowserType: _, ...use } = info.project.use as { defaultBrowserType?: string }
    const ctx = await chrome.newContext({ ...use, baseURL: `https://${bed.servers[server].host}`, ignoreHTTPSErrors: true, permissions: ['camera', 'microphone'] })
    const page = await ctx.newPage()
    page.on('pageerror', (e) => console.log(`[${login}] ${e.stack ?? e.message}`))
    page.on('console', (m) => m.type() === 'error' && console.log(`[${login}] ${m.text()}`))
    await signIn(page, login, bed.password)
    await signedIn(page)
    await openTalk(page)
    return page
  }
  ;[ben, ivy, kai] = [await at('harbor', 'ben'), await at('cedar', 'ivy'), await at('birch', 'kai')]
  for (const [page, address] of [[ivy, 'ivy@cedar.test'], [kai, 'kai@birch.test']] as const) {
    await newChat(ben, [address])
    await page.getByRole('list', { name: 'Wants to chat' }).getByRole('button', { name: 'Accept' }).click({ timeout: 30_000 })
    await expect(page.getByRole('heading', { name: 'Ben Okafor', level: 1 })).toBeVisible()
    await expect(ben.locator('.talk-room .talk-room-sub')).toHaveText(address, { timeout: 30_000 })
  }
})

test.afterAll(async () => {
  await chrome?.close()
  if (running?.exitCode === null) {
    const gone = new Promise((ok) => running.once('exit', ok))
    running.stdin!.end()
    await gone
  }
})

async function newChat(page: Page, addresses: string[], group?: { name: string; kind: string }) {
  await page.getByRole('button', { name: 'New', exact: true }).first().click()
  await page.getByRole('menuitem', { name: 'New chat' }).click()
  const dialog = page.getByRole('dialog', { name: 'New chat' })
  for (const a of addresses) {
    await dialog.getByLabel('Find people').fill(a)
    await dialog.getByRole('option').filter({ hasText: a }).getByRole('button').click()
  }
  if (group) {
    await dialog.getByLabel('Group name').fill(group.name)
    await dialog.getByRole('tab', { name: group.kind }).click()
  }
  await dialog.getByRole('button', { name: 'Start' }).click()
  await expect(dialog).toHaveCount(0)
}

// ask is a request of the page's own server, as its person.
const ask = (page: Page, method: string, path: string) => page.evaluate(async ({ method, path }) => {
  const me = await (await fetch('/api/v1/auth/me')).json() as { csrf: string }
  const res = await fetch(`/api/v1${path}`, { method, headers: { 'X-CSRF-Token': me.csrf } })
  const said = await res.text()
  if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${said}`)
  return (said ? JSON.parse(said) : {}) as Record<string, unknown>
}, { method, path })

type Heard = Record<string, { frames: number; sound: number }>
type Room = { remoteParticipants: Map<string, { identity: string; trackPublications: Map<string, { track?: { getRTCStatsReport(): Promise<RTCStatsReport | undefined> } }> }> }

// media is what the page has decoded of each other person so far: a frame
// sealed with a key it has not is not decoded.
const media = (page: Page) => page.evaluate(async () => {
  const room = (globalThis as unknown as { hearthCall?: Room }).hearthCall
  const out: Heard = {}
  for (const p of room?.remoteParticipants.values() ?? []) {
    const got = (out[p.identity] = { frames: 0, sound: 0 })
    for (const pub of p.trackPublications.values()) {
      (await pub.track?.getRTCStatsReport())?.forEach((s: { type: string; framesDecoded?: number; totalAudioEnergy?: number }) => {
        if (s.type !== 'inbound-rtp') return
        got.frames += s.framesDecoded ?? 0
        got.sound += s.totalAudioEnergy ?? 0
      })
    }
  }
  return out
})

// flows: these people, and nobody else, are in the call at each other's,
// and new pictures and sound come from each to each.
async function flows(when: string, people: Record<string, Page>) {
  for (const [who, page] of Object.entries(people)) {
    await expect.poll(async () => Object.keys(await media(page)).length, { timeout: 60_000, message: `${when}: how many others at ${who}'s` }).toBe(Object.keys(people).length - 1)
    const before = await media(page)
    await expect.poll(async () => {
      const now = await media(page)
      return Object.keys(before).filter((id) => (now[id]?.frames ?? 0) - before[id].frames > 5 && (now[id]?.sound ?? 0) > before[id].sound).length
    }, { timeout: 60_000, message: `${when}: pictures and sound at ${who}'s` }).toBe(Object.keys(people).length - 1)
  }
}

for (const kind of ['Standard', 'Encrypted']) test(`a group call of three servers: ${kind}`, async ({}, info) => {
  test.setTimeout(900_000)
  const group = `Harbour ${kind}`
  const call = (p: Page) => p.getByRole('dialog', { name: `Call: ${group}` })
  const open = async (p: Page) => {
    await p.getByRole('list', { name: 'Chats' }).getByText(group).click({ timeout: 60_000 })
    await expect(p.getByRole('heading', { name: group, level: 1 })).toBeVisible()
  }
  const all = { Ben: ben, Ivy: ivy, Kai: kai }
  for (const p of Object.values(all)) await openTalk(p)
  await newChat(ben, ['ivy@cedar.test', 'kai@birch.test'], { name: group, kind })
  await expect(ben.getByRole('heading', { name: group, level: 1 })).toBeVisible()
  for (const p of [ivy, kai]) await open(p)
  const room = Number(/\/talk\/r\/(\d+)/.exec(ben.url())![1])

  await test.step('called from a server that does not carry it', async () => {
    await expect(ivy.getByRole('button', { name: 'Video call' })).toBeVisible({ timeout: 60_000 })
    await ivy.getByRole('button', { name: 'Video call' }).click()
    for (const p of [ben, kai]) {
      const ring = p.getByRole('alertdialog', { name: `Video call from ${group}` })
      await expect(ring).toBeVisible({ timeout: 45_000 })
      await ring.getByRole('button', { name: 'Answer' }).click()
    }
    for (const p of Object.values(all)) await expect(call(p).getByLabel(kind === 'Encrypted' ? 'Encrypted end to end' : 'Encrypted', { exact: true })).toBeVisible({ timeout: 60_000 })
    await flows('three', all)
    await shot(ivy, info, `sc-${kind}-three`)
  })

  const keyAt = async () => ((await ask(ben, 'GET', '/talk/rooms')).rooms as Array<{ id: number; call?: { keySeq: number } }>).find((r) => r.id === room)?.call?.keySeq ?? 0

  await test.step('one is taken out: a new key, and the others go on', async () => {
    const was = await keyAt()
    const members = (await ask(ben, 'GET', `/talk/rooms/${room}`)).members as Array<{ user: number; username: string }>
    await ask(ben, 'DELETE', `/talk/rooms/${room}/members/${members.find((m) => m.username === '@kai@birch.test')!.user}`)
    await expect(call(kai)).toHaveCount(0, { timeout: 30_000 })
    await expect.poll(keyAt, { timeout: 60_000, message: 'a new key' }).toBeGreaterThan(was)
    await flows('two', { Ben: ben, Ivy: ivy })
    await expect(kai.getByRole('list', { name: 'Chats' }).getByText(group)).toHaveCount(0, { timeout: 30_000 })
    await shot(kai, info, `sc-${kind}-taken-out`)
  })

  await test.step('added during the call, they come in', async () => {
    const at = Date.now()
    // Beside the call, as a person would: from another page of Ben's.
    const beside = await ben.context().newPage()
    await beside.goto(`/talk/r/${room}`)
    await beside.getByRole('button', { name: 'Chat details' }).click()
    await beside.getByRole('button', { name: 'Add people' }).click()
    const dialog = beside.getByRole('dialog', { name: 'Add people' })
    await dialog.getByLabel('Find people').fill('Kai')
    await dialog.getByRole('option').filter({ hasText: 'Kai Lindqvist' }).getByRole('button').click()
    await dialog.getByRole('button', { name: 'Add', exact: true }).click()
    await expect(dialog).toHaveCount(0)
    await beside.close()
    await open(kai)
    const join = kai.getByRole('status', { name: 'Video call going on' }).getByRole('button', { name: 'Join' })
      .or(kai.getByRole('alertdialog', { name: `Video call from ${group}` }).getByRole('button', { name: 'Answer' }))
    await expect(join).toBeVisible({ timeout: 90_000 })
    console.log(`${kind}: added during the call, offered it after ${Date.now() - at} ms`)
    await join.click()
    await flows('three again', all)
  })

  await test.step('the host moderates people of other servers', async () => {
    // Ivy started it, but only the server that carries it hears its hosts.
    for (const p of [ivy, kai]) await expect(call(p).getByRole('button', { name: 'People', exact: true })).toHaveCount(0)
    await expect(call(ben).getByRole('button', { name: 'Breakout rooms' })).toHaveCount(0)
    await call(ben).getByRole('button', { name: 'People', exact: true }).click()
    const panel = ben.getByRole('region', { name: 'People' })
    const his = panel.locator('li[data-who]').filter({ hasText: 'Kai Lindqvist' })
    await expect(panel.locator('li[data-who]')).toHaveCount(3)
    await panel.getByRole('switch', { name: 'Microphone' }).click()
    await expect(call(kai).getByText('The host turned off your microphone')).toBeVisible({ timeout: 15_000 })
    await expect(call(kai).getByRole('button', { name: 'Unmute', exact: true })).toBeVisible()
    await shot(ben, info, `sc-${kind}-people`)
    await panel.getByRole('switch', { name: 'Microphone' }).click()
    await expect(call(kai).getByText('The host turned off your microphone')).toHaveCount(0)
    await call(kai).getByRole('button', { name: 'Unmute', exact: true }).click()
    await his.getByRole('button', { name: 'Actions for Kai Lindqvist' }).click()
    await ben.getByRole('menuitem', { name: 'Remove from the call' }).click()
    await expect(call(kai)).toHaveCount(0, { timeout: 30_000 })
    await flows('one removed by the host', { Ben: ben, Ivy: ivy })
    const join = kai.getByRole('status', { name: 'Video call going on' }).getByRole('button', { name: 'Join' })
    await join.click()
    await expect(call(kai).getByText('The host removed you from this call')).toBeVisible({ timeout: 15_000 })
    await expect(call(kai)).toHaveCount(0, { timeout: 15_000 })
    await panel.getByRole('button', { name: 'Let Kai Lindqvist back in' }).click()
    await join.click()
    await flows('let back in', all)
    await panel.getByRole('button', { name: 'Close' }).click()
  })

  await test.step('a server hangs, and one starts again: the call goes on', async () => {
    const { harbor, cedar } = bed.servers
    // The one that carries it is behind this Caddy too, its signalling with it.
    for (const [name, caddy] of [['a follower hangs', cedar.caddy], ['the host hangs', harbor.caddy]]) {
      docker('pause', caddy)
      await ben.waitForTimeout(12_000)
      docker('unpause', caddy)
      await flows(name, all)
    }
    docker('restart', harbor.app)
    await flows('the host started again', all)
    for (const p of Object.values(all)) await expect(call(p)).toBeVisible()
  })

  await test.step('hung up, it is over everywhere', async () => {
    for (const p of Object.values(all)) {
      // The last one's may be over by itself.
      await call(p).getByRole('button', { name: 'Leave' }).click({ timeout: 10_000 }).catch(() => {})
      await expect(call(p)).toHaveCount(0, { timeout: 15_000 })
    }
    for (const p of Object.values(all)) await expect(p.getByRole('status', { name: 'Video call going on' })).toHaveCount(0, { timeout: 60_000 })
  })
})
