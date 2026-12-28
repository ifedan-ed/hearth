// Three people in one call (E2E_CALLS=1: a real LiveKit), one of them on
// the project's own browser, in every order of coming in, in an Encrypted
// group and a Standard one: everyone lists the other two, and gets moving
// pictures and sound from each (decoded frames and sound energy per
// person, from the browser's own statistics). Ada and Cleo are on
// Chromium. Screenshots gc-*.
//
// On an iPhone project Ben's browser is Playwright's WebKit for Linux,
// which has no encoded transforms (RTCRtpScriptTransform: WebKit turns
// WebRTCEncodedTransformEnabled on only on Apple's systems). It cannot
// join any chat's call, all of which are encrypted, and must say so; the
// other two carry on without him. Real Safari's group call is
// e2e-safari/group-call.spec.ts, on a Mac.
import { chromium, expect, test, type Browser, type Page } from '@playwright/test'
import { chromeArgs, openTalk, person } from './calls'
import { isPhone, makeUser, shot, unique } from './helpers'

test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs the calls (a real LiveKit)')

let chrome: Browser
test.beforeAll(async () => {
  chrome = await chromium.launch({ args: chromeArgs })
})
test.afterAll(async () => {
  await chrome?.close()
})

type Stats = { frames: number; sound: number }
type Room = { remoteParticipants: Map<string, { identity: string; trackPublications: Map<string, { kind: string; track?: { getRTCStatsReport(): Promise<RTCStatsReport | undefined> } }> }> }

// media is what this page has decoded from each other person so far.
const media = (page: Page) => page.evaluate(async () => {
  const room = (globalThis as unknown as { hearthCall?: Room }).hearthCall
  const out: Record<string, Stats> = {}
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

const tilesOf = (page: Page) => page.locator('.call-tile[data-identity]:not([data-screen])').evaluateAll((els) => els.map((e) => (e as HTMLElement).dataset.identity!).sort())

for (const kind of ['Encrypted', 'Standard']) test(`three people in one call, each order of coming in: ${kind}`, async ({ baseURL, browser }, info) => {
  test.setTimeout(300_000)
  const tag = unique(info, 'gc')
  const names = ['Ada', 'Ben', 'Cleo']
  const logins = names.map((n) => `${n.toLowerCase()}${tag}`)
  const users = await Promise.all(logins.map((l, i) => makeUser(baseURL!, l, { displayName: `${names[i]} ${tag}` })))
  const ids = users.map((u) => String(u.id))
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const webkit = browser.browserType().name() === 'webkit'
  const people = await Promise.all(logins.map((l, i) => person(webkit && i === 1 ? browser : chrome, baseURL!, l, use)))
  const pages = people.map((p) => p.page)
  await Promise.all(pages.map(openTalk))
  const [ada, ben] = pages
  const group = `Clinic ${tag}`
  await ada.getByRole('button', { name: 'New', exact: true }).first().click()
  await ada.getByRole('menuitem', { name: 'New chat' }).click()
  const dlg = ada.getByRole('dialog', { name: 'New chat' })
  for (const l of logins.slice(1)) {
    await dlg.getByLabel('Find people').fill(l)
    await dlg.getByRole('option').first().getByRole('button').click()
  }
  await dlg.getByLabel('Group name').fill(group)
  await dlg.getByRole('tab', { name: kind }).click()
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(ada.getByRole('heading', { name: group, level: 1 })).toBeVisible()
  for (const p of pages.slice(1)) {
    await p.getByRole('list', { name: 'Chats' }).getByText(group).click()
    await expect(p.getByRole('heading', { name: group, level: 1 })).toBeVisible()
  }
  const call = (p: Page) => p.getByRole('dialog', { name: `Call: ${group}` })
  const answer = async (p: Page) => {
    const ring = p.getByRole('alertdialog', { name: `Video call from ${group}` })
    await expect(ring).toBeVisible({ timeout: 30_000 })
    await ring.getByRole('button', { name: 'Answer' }).click()
  }

  if (webkit) {
    // The missing part is this build's, never Hearth's reading of it: a
    // WebKit that has it takes the whole test below.
    const able = await ben.evaluate(() => 'RTCRtpScriptTransform' in window)
    if (!able) {
      expect(process.platform, 'only the Linux build lacks encoded transforms').toBe('linux')
      // A call of his own says so too, and rings nobody.
      await ben.getByRole('button', { name: 'Video call' }).click()
      await expect(call(ben).getByRole('status')).toHaveText('This browser cannot make encrypted calls')
      await shot(ben, info, `gc-${kind}-cannot-start`)
      // There long enough to be read, then gone.
      await ben.waitForTimeout(3500)
      await expect(call(ben).getByRole('status')).toBeVisible()
      await expect(call(ben)).toHaveCount(0, { timeout: 15_000 })
      await expect(ada.getByRole('alertdialog')).toHaveCount(0)
      await ada.getByRole('button', { name: 'Video call' }).click()
      await answer(pages[2])
      await answer(ben)
      await expect(call(ben).getByRole('status')).toHaveText('This browser cannot join encrypted calls')
      await shot(ben, info, `gc-${kind}-unsupported`)
      for (const i of [0, 2]) await expect.poll(() => tilesOf(pages[i]), { timeout: 30_000 }).toEqual([ids[0], ids[2]].sort())
      for (const p of people) await p.ctx.close()
      return
    }
  }

  // Ben last, in the middle, first.
  for (const order of [[0, 2, 1], [0, 1, 2], [1, 0, 2]]) {
    const said = order.map((i) => names[i]).join(', ')
    await test.step(said, async () => {
      const [first, ...rest] = order.map((i) => pages[i])
      await first.getByRole('button', { name: 'Video call' }).click()
      for (const p of rest) {
        await answer(p)
        await expect(call(p).getByLabel(kind === 'Encrypted' ? 'Encrypted end to end' : 'Encrypted', { exact: true })).toBeVisible({ timeout: 30_000 })
      }
      for (const i of order) {
        await expect.poll(() => tilesOf(pages[i]), { timeout: 30_000, message: `${names[i]} lists all three (${said})` }).toEqual([...ids].sort())
        const others = ids.filter((id) => id !== ids[i])
        const before = await media(pages[i])
        for (const id of others) {
          const who = `${names[i]} from ${names[ids.indexOf(id)]} (${said})`
          await expect.poll(async () => ((await media(pages[i]))[id]?.frames ?? 0) - (before[id]?.frames ?? 0), { timeout: 30_000, message: `pictures: ${who}` }).toBeGreaterThan(5)
          await expect.poll(async () => ((await media(pages[i]))[id]?.sound ?? 0) - (before[id]?.sound ?? 0), { timeout: 30_000, message: `sound: ${who}` }).toBeGreaterThan(0)
        }
      }
      if (order[0] === 1) await shot(ben, info, `gc-${kind}-three`)
      for (const p of pages) {
        await call(p).getByRole('button', { name: 'Leave' }).click()
        await expect(call(p)).toHaveCount(0, { timeout: 15_000 })
      }
      await expect(ada.getByRole('status', { name: 'Video call going on' })).toHaveCount(0, { timeout: 30_000 })
      // On a phone the chat is still the page under the call.
      if (isPhone(info)) await expect(ada.getByRole('heading', { name: group, level: 1 })).toBeVisible()
    })
  }
  for (const p of people) await p.ctx.close()
})
