// How fast a call answers each press on a running Hearth, over the real
// line from the test machine: e2e/calls-speed.spec.ts's times (the same
// probe), between two temporary accounts, run by scripts/golive-dell.sh
// as calls.spec.ts beside it is (its accounts too: "Callq Ada" and
// "Callq Ben"). Five direct video calls, the first with nothing of calls
// fetched yet. Both pages are on the test machine, so the media goes to
// the server and back over one line. Prints SPEED lines; no budget.
import { chromium, expect, test, type Browser, type Page } from '@playwright/test'
import { chromeArgs, openTalk, startWith } from '../e2e/calls'
import { clear, myId, note, P, probe, report, voice, when } from '../e2e/calls-probe'
import { signIn, signedIn } from '../e2e/helpers'

const CALLS = 5
let chrome: Browser
test.beforeAll(async () => { chrome = await chromium.launch({ args: [...chromeArgs, `--use-file-for-fake-audio-capture=${voice()}`] }) })
test.afterAll(async () => { await chrome?.close() })

test('a call of two, press by press, live', async ({ browserName }) => {
  test.skip(browserName !== 'chromium', 'the desktop project only')
  test.setTimeout(300_000)
  const person = async (login: string) => {
    const ctx = await chrome.newContext({ baseURL: process.env.E2E_BASE_URL, viewport: { width: 1440, height: 900 }, permissions: ['camera', 'microphone'] })
    const page = await ctx.newPage()
    page.on('pageerror', (e) => console.log(`[${login}] ${e.message}`))
    await signIn(page, login, process.env.GOLIVE_PASSWORD!)
    await signedIn(page)
    await ctx.addInitScript(probe)
    await openTalk(page)
    return { ctx, page }
  }
  const ben = await person(process.env.GOLIVE_B!)
  const ada = await person(process.env.GOLIVE_A!)
  const trip = await ada.page.evaluate(async () => {
    const l: number[] = []
    for (let i = 0; i < 7; i++) { const at = performance.now(); await fetch('/healthz', { cache: 'no-store' }); l.push(performance.now() - at) }
    return l.map(Math.round).sort((a, b) => a - b)
  })
  console.log('SPEED live a small request, there and back, ms', JSON.stringify(trip))
  await startWith(ada.page, process.env.GOLIVE_B!, 'Callq Ben')
  const press = async (page: Page, name: string) => {
    await clear(page)
    await page.locator('.call-full').getByRole('button', { name, exact: true }).click()
    return (await P(page))[`press ${name}`]
  }
  // What was timed is told even when a later call fails.
  try {
    for (let i = 0; i < CALLS; i++) {
      const kind = i === 0 ? 'first call: ' : ''
      await clear(ada.page)
      await clear(ben.page)
      await ada.page.getByRole('button', { name: 'Video call', exact: true }).click()
      const ring = ben.page.getByRole('alertdialog')
      await expect(ring).toBeVisible()
      await when(ada.page, 'button', 'Mute')
      await ada.page.waitForTimeout(1000)
      await ring.getByRole('button', { name: 'Answer' }).click()
      for (const { page } of [ada, ben]) await expect.poll(async () => { const m = await P(page); return !!m.sound && !!m['their picture'] }, { timeout: 30_000 }).toBe(true)
      const A = await P(ada.page), B = await P(ben.page)
      const call = A['press Video call'], answer = B['press Answer']
      note(`${kind}Call to the call's screen`, A['call shown'] - call)
      note(`${kind}Call to the other's ring`, B['ring shown'] - call)
      note(`${kind}Call to controls (Connecting gone)`, A.controls - call)
      note(`${kind}Answer to the call's screen`, B['call shown'] - answer)
      note(`${kind}Answer to controls (Connecting gone)`, B.controls - answer)
      note(`${kind}Answer to hearing the caller`, B.sound - answer)
      note(`${kind}Answer to the caller hearing`, A.sound - answer)
      note(`${kind}Answer to seeing the caller`, B['their picture'] - answer)
      note(`${kind}Answer to the caller seeing`, A['their picture'] - answer)
      const me = await myId(ada.page)
      let at = await press(ada.page, 'Mute')
      note('Mute to silence at the other', (await when(ben.page, 'silent')) - at)
      await press(ada.page, 'Unmute')
      const seen = when(ben.page, 'noPicture', me)
      await press(ada.page, 'Turn camera off')
      await seen
      await ben.page.waitForTimeout(500)
      await clear(ben.page)
      at = await press(ada.page, 'Turn camera on')
      await expect.poll(async () => (await P(ben.page))['their picture']).toBeTruthy()
      note('Camera on to seen by the other', (await P(ben.page))['their picture'] - at)
      await clear(ben.page)
      at = await press(ada.page, 'Share screen')
      await expect.poll(async () => (await P(ben.page))['their screen']).toBeTruthy()
      note('Share to seen by the other', (await P(ben.page))['their screen'] - at)
      await press(ada.page, 'Stop sharing')
      await ada.page.locator('.call-full').getByRole('button', { name: 'Leave', exact: true }).click()
      for (const { page } of [ada, ben]) await expect(page.locator('.call-full')).toHaveCount(0)
      await ada.page.waitForTimeout(1500)
    }
  } finally {
    report('live')
  }
  await ada.ctx.close()
  await ben.ctx.close()
})
