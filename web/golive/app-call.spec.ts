// A Talk call between a phone app and the web on a running Hearth: the
// browser's side of hearth-native's LiveTalkCall (ci/lanes/android.sh,
// live with HN_ONLY=talk-call), run beside it from the test machine with
// two temporary accounts (scripts/golive-dell.sh, as calls.spec.ts). The
// app signs in as GOLIVE_A ("Callq Ada"), this page as GOLIVE_B ("Callq
// Ben"), which opens Talk (setting B's Talk up) and waits, up to 30
// minutes, for the app: it makes the Encrypted direct chat with B and
// calls twice:
//   1. this page answers and the call goes on until the app hangs up
//      (after CALLQ_SECONDS, default 300): the page must never say
//      Reconnecting, the app's sound must keep arriving, and the app's
//      hang-up must read Call ended here, never "come back";
//   2. this page answers and hangs up after 20 seconds (the app then has
//      to say Call ended).
// The app's microphone on an emulator hears silence: its sound counts by
// the bytes that keep arriving, not their loudness.
//
// Run: scripts/golive-dell.sh https://HOST accounts.env app-call.spec.ts --project desktop
// with GOLIVE_APPCALL=1 in the accounts' file: without it this test is
// skipped (a go-live run without the app would wait for its call).
import { chromium, expect, test, type Page } from '@playwright/test'
import { signIn, signedIn } from '../e2e/helpers'

const PW = process.env.GOLIVE_PASSWORD!
const B = process.env.GOLIVE_B!
const LONG = Number(process.env.CALLQ_SECONDS || 300)

test.skip(({ browserName }) => browserName !== 'chromium', 'the call runs in a browser of its own; the desktop project only')
test.skip(!process.env.GOLIVE_APPCALL, 'only beside the app (GOLIVE_APPCALL=1)')

// answer waits for the app's ring and answers it: the call's dialog.
async function answer(page: Page, timeout: number) {
  const ring = page.getByRole('alertdialog', { name: /^(Video call|Call) from Callq Ada/ })
  await expect(ring).toBeVisible({ timeout })
  await ring.getByRole('button', { name: 'Answer' }).click()
  const call = page.getByRole('dialog', { name: /^Call: Callq Ada/ })
  await expect(call.getByLabel('Encrypted end to end')).toBeVisible({ timeout: 30_000 })
  return call
}

// watch notes every status line the call shows (every 50 ms) and, each
// second, the bytes of the app's sound received so far, until the call's
// screen closes.
async function watch(page: Page, timeout: number) {
  return page.evaluate((limit) => new Promise<{ said: string[]; bytes: number[] }>((done) => {
    const said: string[] = []
    const bytes: number[] = []
    const w = window as unknown as { hearthCall?: any }
    const tick = setInterval(() => {
      const s = document.querySelector('.call-status')?.textContent ?? ''
      if (s && said[said.length - 1] !== s) said.push(s)
      if (!document.querySelector('.call-full')) {
        clearInterval(tick)
        clearInterval(count)
        done({ said, bytes })
      }
    }, 50)
    const count = setInterval(async () => {
      let total = 0
      for (const p of w.hearthCall?.remoteParticipants.values() ?? []) {
        for (const pub of p.trackPublications.values()) {
          if (pub.kind !== 'audio' || !pub.track) continue
          const rep: RTCStatsReport | undefined = await pub.track.getRTCStatsReport().catch(() => undefined)
          rep?.forEach((s: any) => { if (s.type === 'inbound-rtp') total += s.bytesReceived ?? 0 })
        }
      }
      bytes.push(total)
    }, 1000)
    setTimeout(() => { clearInterval(tick); clearInterval(count); done({ said, bytes }) }, limit)
  }), timeout)
}

test('a call with the phone app', async () => {
  test.setTimeout((LONG + 3_000) * 1000)
  const browser = await chromium.launch({ args: ['--use-fake-ui-for-media-stream', '--use-fake-device-for-media-stream', '--autoplay-policy=no-user-gesture-required'] })
  const ctx = await browser.newContext({ baseURL: process.env.E2E_BASE_URL, viewport: { width: 1280, height: 800 }, permissions: ['camera', 'microphone'] })
  const page = await ctx.newPage()
  page.on('pageerror', (e) => console.log(`[web] pageerror: ${e.message}`))
  await signIn(page, B, PW)
  await signedIn(page)

  // Talk opened here sets B's Talk up; the app then makes the Encrypted
  // direct chat with B and calls.
  await page.goto('/talk')
  await expect(page.getByRole('list', { name: 'Chats' }).or(page.getByText('No chats yet'))).toBeVisible({ timeout: 30_000 })

  // 1. The long call, ended by the app.
  await answer(page, 1_800_000)
  const long = await watch(page, (LONG + 240) * 1000)
  const reconnecting = long.said.filter((s) => /Reconnecting/.test(s))
  // The app's sound grew in each ten-second stretch (the first ten seconds
  // are the connection settling).
  const b = long.bytes
  const stalls = [] as number[]
  for (let i = 20; i < b.length; i += 10) if (b[i] <= b[i - 10]) stalls.push(i)
  console.log(`appcall long ${JSON.stringify({ seconds: b.length, said: long.said, audioBytes: b[b.length - 1] ?? 0, stalls })}`)
  expect.soft(reconnecting, 'Reconnecting shown on the web').toEqual([])
  expect.soft(b.length, 'the call lasted').toBeGreaterThan(LONG - 30)
  expect.soft(stalls, "the app's sound arriving all along").toEqual([])
  expect.soft(long.said.some((s) => /come back/.test(s)), `ending: ${long.said.join(' | ')}`).toBe(false)
  expect.soft(long.said, 'the app hung up: Call ended').toContain('Call ended')

  // 2. This page answers and hangs up.
  const call = await answer(page, 180_000)
  await page.waitForTimeout(20_000)
  await call.getByRole('button', { name: 'Leave' }).click()
  await expect(call).toHaveCount(0, { timeout: 20_000 })
  await ctx.close()
  await browser.close()
})
