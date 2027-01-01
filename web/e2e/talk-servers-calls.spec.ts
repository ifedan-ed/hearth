// Calls in chats with somebody of another server, which that server
// carries (docs/talk-servers.md, "Calls"; internal/talk farcalls.go), with
// a real LiveKit (E2E_CALLS=1): the page is let reach the other server's
// calls and loads again once for it, back into the call; pictures and
// sound go both ways; a call from there rings and is answered; and in an
// Encrypted chat the call's key is nowhere in the clear between the
// servers. The other server is a stand-in (other-calls.ts); two whole
// servers are TestCallsBetweenServers (internal/httpapi).
import { randomBytes } from 'node:crypto'
import { chromium, expect, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { chromeArgs, framesOf, openTalk, person, soundLevel } from './calls'
import { encryptedServer } from './encrypted-server'
import { isPhone, makeUser, shot, unique } from './helpers'
import { CALLS, carry, goIn } from './other-calls'
import { talkServer } from './other-server'

test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs the calls (a real LiveKit)')

let chrome: Browser
test.beforeAll(async () => {
  chrome = await chromium.launch({ args: chromeArgs })
})
test.afterAll(async () => {
  await chrome?.close()
})

const ringing = (page: Page) => page.getByRole('alertdialog', { name: 'Call from Ana Sousa' })
const inCall = (page: Page) => page.getByRole('dialog', { name: 'Call: Ana Sousa' })
const line = (page: Page) => page.locator('.talk-call-line').last()

// ben is somebody here with Ana's chat accepted; loads counts how often his
// page loads from then on.
async function ben(info: TestInfo, baseURL: string, ask: (login: string) => Promise<unknown>) {
  const login = unique(info, 'tsc')
  await makeUser(baseURL, login, { displayName: 'Ben Okafor' })
  await ask(login)
  const p = await person(chrome, baseURL, login, { ...info.project.use, permissions: ['camera', 'microphone'] })
  await carry(p.page)
  await openTalk(p.page)
  await p.page.getByRole('list', { name: 'Wants to chat' }).getByRole('button', { name: 'Accept' }).click()
  await expect(p.page.getByRole('heading', { name: 'Ana Sousa', level: 1 })).toBeVisible()
  const loads = { n: 0 }
  p.page.on('request', (r) => { if (r.isNavigationRequest() && r.frame() === p.page.mainFrame()) loads.n++ })
  return { ...p, loads }
}

// media: each sees and hears the other; the lock says what the chat's kind
// makes true.
async function media(page: Page, ana: { frames(): Promise<number>; sound(): Promise<number> }, lock: 'Encrypted' | 'Encrypted end to end') {
  await expect(inCall(page).getByLabel(lock, { exact: true })).toBeVisible({ timeout: 30_000 })
  await expect.poll(async () => (await framesOf(page, '501')).frames, { timeout: 30_000 }).toBeGreaterThan(5)
  await expect.poll(() => soundLevel(page), { timeout: 15_000 }).toBeGreaterThan(0.01)
  await expect.poll(() => ana.frames(), { timeout: 30_000 }).toBeGreaterThan(5)
  await expect.poll(() => ana.sound(), { timeout: 15_000 }).toBeGreaterThan(0.0001)
}

test('calls: a call the other server carries, from here and from there', async ({ baseURL }, info) => {
  test.setTimeout(180_000)
  const there = await talkServer(baseURL!)
  there.calls.state.on = true
  const { page, ctx, loads } = await ben(info, baseURL!, (login) => there.ask(login))
  try {
    await page.getByRole('button', { name: 'Video call' }).click()
    await expect(inCall(page).getByRole('status')).toHaveText('Calling', { timeout: 30_000 })
    expect(loads.n).toBe(1)
    // Loading again was not leaving.
    expect(there.calls.state.acts).toEqual(['start', 'join'])
    const policy = (await page.request.get('/talk')).headers()['content-security-policy']
    expect(policy).toContain(` ${CALLS} ${CALLS.replace('wss', 'https')}`)
    await shot(page, info, 'fc1-calling')

    const notice = JSON.parse(Buffer.from(there.state.messages[0].payload, 'base64').toString()) as { key: string }
    let ana = await goIn(chrome, there.calls.room(), notice.key)
    there.calls.act(there.ana, { do: 'join' })
    await there.told()
    await media(page, ana, 'Encrypted')
    await shot(page, info, 'fc2-in-call')
    await inCall(page).getByRole('button', { name: 'Leave' }).click()
    await expect(inCall(page)).toHaveCount(0)
    await expect(line(page)).toHaveText(/^Video call, \d/)
    expect(there.calls.state.acts.at(-1)).toBe('leave')
    await ana.close()

    // She calls: it rings, and the page need not load again.
    const key = randomBytes(32)
    await there.call(key)
    await expect(ringing(page)).toBeVisible({ timeout: 20_000 })
    await shot(page, info, 'fc3-ringing')
    ana = await goIn(chrome, there.calls.room(), key.toString('base64'))
    await ringing(page).getByRole('button', { name: 'Answer' }).click()
    await expect.poll(async () => (await framesOf(page, '501')).frames, { timeout: 30_000 }).toBeGreaterThan(5)
    expect(loads.n).toBe(1)
    // She hangs up.
    there.calls.act(there.ana, { do: 'leave' })
    await there.told()
    await expect(inCall(page)).toHaveCount(0, { timeout: 15_000 })
    await expect(line(page)).toHaveText(/^Call, \d/)
    await shot(page, info, 'fc4-after')
    await ana.close()
  } finally {
    await ctx.close()
    there.close()
  }
})

test('calls: an Encrypted chat with somebody elsewhere', async ({ baseURL }, info) => {
  test.setTimeout(180_000)
  const there = await encryptedServer(baseURL!)
  there.calls.state.on = true
  const { page, ctx } = await ben(info, baseURL!, (login) => there.ask(login))
  try {
    await there.say('Shall we talk?')
    await expect(page.locator('.talk-msg').filter({ hasText: 'Shall we talk?' })).toBeVisible()
    await page.getByRole('button', { name: 'Video call' }).click()
    await expect(inCall(page).getByRole('status')).toHaveText('Calling', { timeout: 30_000 })
    const { key } = there.read()[1] as { key: string }
    for (const g of there.got) expect(g.body).not.toContain(key.slice(0, 12))
    const ana = await goIn(chrome, there.calls.room(), key)
    there.calls.act(there.ana, { do: 'join' })
    await there.told()
    await media(page, ana, 'Encrypted end to end')
    // What goes over the data channel (reactions, the whiteboard) is under
    // the same key, and opens at both ends.
    if (!isPhone(info)) {
      await expect(async () => {
        await ana.send('hearth.react', '👏')
        await expect(inCall(page).getByRole('img', { name: 'Clapping' })).toBeVisible({ timeout: 2000 })
      }).toPass({ timeout: 20_000 })
      await inCall(page).getByRole('button', { name: 'React' }).click()
      await inCall(page).getByRole('button', { name: 'Heart' }).click()
      await expect.poll(() => ana.read()).toContain('hearth.react ❤️')
      await inCall(page).getByRole('button', { name: 'Whiteboard', exact: true }).click()
      await expect.poll(async () => (await ana.read()).filter((x) => x.startsWith('hearth.board ')).length).toBeGreaterThan(0)
    }
    await inCall(page).getByRole('button', { name: 'Leave' }).click()
    await expect(line(page)).toHaveText(/^Video call, \d/)
    await ana.close()
  } finally {
    await ctx.close()
    there.close()
  }
})
