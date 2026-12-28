// A shared screen to somebody on a weak line, on a running Hearth: the app
// as it is, and other ways of sending it (docs/performance.md has what was
// tried). Run as calls-speed.spec.ts is.
import { chromium, expect, test } from '@playwright/test'
import { chromeArgs, openTalk, startWith } from '../e2e/calls'
import { probe, report, voice } from '../e2e/calls-probe'
import { signIn, signedIn } from '../e2e/helpers'
import { here, page1080, relay, throughRelay, watched } from '../e2e/slowline'

// Tried and worse (2026-12-28): one VP8 size (simulcast false) showed
// nothing at 1000 and 500 kbit/s; a lighter small size (200 kbit/s), alone
// or with a sharp one of 700 between, was sharp later on an open line.
// VP9 never reached full size and AV1 showed nothing, on any line.
const WAYS = {
  'as it is': '',
  'vp9': `,videoCodec:'vp9'`,
  'av1': `,videoCodec:'av1'`,
}

test('a shared screen on a weak line, live', async ({ browserName }) => {
  test.skip(browserName !== 'chromium', 'the desktop project only')
  test.setTimeout(1_700_000)
  const chrome = await chromium.launch({ args: [...chromeArgs, `--use-file-for-fake-audio-capture=${voice()}`] })
  const person = async (login: string) => {
    const ctx = await chrome.newContext({ baseURL: process.env.E2E_BASE_URL, viewport: { width: 1440, height: 900 }, permissions: ['camera', 'microphone'] })
    const page = await ctx.newPage()
    page.setDefaultTimeout(30_000)
    await signIn(page, login, process.env.GOLIVE_PASSWORD!)
    await signedIn(page)
    await ctx.addInitScript(() => { (window as unknown as { traced: boolean }).traced = true })
    if (login === process.env.GOLIVE_B) {
      await ctx.exposeFunction('relayTo', relay)
      await ctx.addInitScript(throughRelay, here)
    }
    await ctx.addInitScript(probe)
    await ctx.addInitScript(page1080)
    await openTalk(page)
    return { ctx, page }
  }
  const ben = await person(process.env.GOLIVE_B!)
  const { page } = await person(process.env.GOLIVE_A!)
  await startWith(page, process.env.GOLIVE_B!, 'Callq Ben')
  let way = '', changed = 0
  await page.context().route('**/assets/live-*.js', async (route) => {
    const res = await route.fetch()
    const body = (await res.text()).replace(/\{(source:[\w$.]+\.ScreenShare)\}/g, (_, src: string) => { changed++; return `{${src}${way}}` })
    await route.fulfill({ response: res, body })
  })
  try {
    const cells = ([[0, 300], [1000, 300], [500, 300], [500, 1000]] as const).flatMap(([kbit, wait]) => (Object.keys(WAYS) as (keyof typeof WAYS)[]).map((name) => [kbit, wait, name] as const))
    await watched(page, ben.page, [...cells, ...[...cells].reverse()], (name) => { way = WAYS[name as keyof typeof WAYS]; changed = 0 }, () => expect(changed).toBe(1))
  } finally {
    report('live')
    await chrome.close()
  }
})
