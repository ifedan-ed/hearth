// The first call's screen on a running Hearth: from the press on Video
// call to the call on the screen, with nothing of calls fetched yet (the
// browser's cache emptied and the page loaded again each time), and what
// was fetched for it. Six times, between the two temporary accounts of
// calls-speed.spec.ts and run the same way; each is hung up at once.
import { chromium, expect, test } from '@playwright/test'
import { chromeArgs, openTalk, startWith } from '../e2e/calls'
import { clear, note, P, probe, report, voice } from '../e2e/calls-probe'
import { signIn, signedIn } from '../e2e/helpers'

test('the first call, its screen, live', async ({ browserName }) => {
  test.skip(browserName !== 'chromium', 'the desktop project only')
  test.setTimeout(300_000)
  const chrome = await chromium.launch({ args: [...chromeArgs, `--use-file-for-fake-audio-capture=${voice()}`] })
  const person = async (login: string) => {
    const ctx = await chrome.newContext({ baseURL: process.env.E2E_BASE_URL, viewport: { width: 1440, height: 900 }, permissions: ['camera', 'microphone'] })
    const page = await ctx.newPage()
    await signIn(page, login, process.env.GOLIVE_PASSWORD!)
    await signedIn(page)
    await ctx.addInitScript(probe)
    await openTalk(page)
    return { ctx, page }
  }
  const ben = await person(process.env.GOLIVE_B!)
  const { ctx, page } = await person(process.env.GOLIVE_A!)
  await ben.page.goto('/files')
  await startWith(page, process.env.GOLIVE_B!, 'Callq Ben')
  const chat = page.url()
  const cdp = await ctx.newCDPSession(page)
  try {
    for (let i = 0; i < 6; i++) {
      await cdp.send('Network.clearBrowserCache')
      await page.goto(chat)
      const call = page.getByRole('button', { name: 'Video call', exact: true })
      await expect(call).toBeVisible()
      await page.waitForTimeout(2500)
      await clear(page)
      await call.click()
      await expect.poll(async () => (await P(page)).controls, { timeout: 20_000 }).toBeTruthy()
      const m = await P(page), at = m['press Video call']
      note('Call to the screen, nothing fetched', m['call shown'] - at)
      note('Call to Connecting gone, nothing fetched', m.controls - at)
      const got = await page.evaluate((from) => (performance.getEntriesByType('resource') as PerformanceResourceTiming[])
        .filter((r) => performance.timeOrigin + r.startTime >= from - 60)
        .map((r) => `${Math.round(performance.timeOrigin + r.startTime - from)}+${Math.round(r.duration)} ${Math.round(r.transferSize / 102.4) / 10}KB ${new URL(r.name).pathname.replace(/^\/assets\//, '').replace(/\d{3,}/g, 'N')}`), at)
      console.log('FIRST', i, Math.round(m['call shown'] - at), JSON.stringify(got))
      await page.locator('.call-full').getByRole('button', { name: 'Leave', exact: true }).click()
      await expect(page.locator('.call-full')).toHaveCount(0)
      await page.waitForTimeout(1000)
    }
  } finally {
    report('live')
    await chrome.close()
  }
})
