// A shared screen to somebody on a slow line, on a test machine with the
// deploy's LiveKit (slowline.ts; 50 ms each way to the viewer):
//   E2E_CALLS=1 NO_MAIL_SERVER=1 the test runner playwright <worktree> calls-slow.spec.ts --project calls-slow
// A file web/e2e/livekit-cc.yaml (not kept in git) takes the place of
// LiveKit's congestion_control settings, to try others
// (scripts/e2e-server.sh). It prints WEAK and SPEED lines and holds
// nothing to a budget.
import { existsSync, readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { chromium, expect, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { chromeArgs, openTalk, person, startWith } from './calls'
import { P, probe, report, voice } from './calls-probe'
import { makeUser, unique } from './helpers'
import { fresh, here, line, page1080, relay, throughRelay, watched, lossy, pictured, told, ways } from './slowline'

test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 and --project calls-slow run it')

// pair is two people in their chat, Ben behind the relay.
async function pair(chrome: Browser, baseURL: string | undefined, info: TestInfo) {
  fresh()
  const a = unique(info, 'sa'), b = unique(info, 'sb')
  await makeUser(baseURL!, a, { displayName: `Ada ${a}` })
  await makeUser(baseURL!, b, { displayName: `Ben ${b}` })
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const ada = await person(chrome, baseURL!, a, use)
  const ben = await person(chrome, baseURL!, b, use)
  await ben.ctx.exposeFunction('relayTo', relay)
  await ben.ctx.addInitScript(throughRelay, here)
  for (const { ctx, page } of [ada, ben]) {
    page.setDefaultTimeout(30_000)
    await ctx.addInitScript(() => { (window as unknown as { traced: boolean }).traced = true })
    await ctx.addInitScript(probe)
    await ctx.addInitScript(page1080)
  }
  line.late = 50
  await openTalk(ben.page)
  await openTalk(ada.page)
  await startWith(ada.page, b, `Ben ${b}`)
  return { ada, ben }
}

// connect has Ada call and Ben answer, until both see and hear.
async function connect(ada: Page, ben: Page) {
  await ada.getByRole('button', { name: 'Video call', exact: true }).click()
  await ben.getByRole('alertdialog').getByRole('button', { name: 'Answer' }).click()
  for (const page of [ada, ben]) await expect.poll(async () => { const m = await P(page); return !!m.sound && !!m['their picture'] }, { timeout: 12_000 }).toBe(true).catch(async (e) => {
    console.log(`${told()}\nAda ${JSON.stringify(await P(ada))}\n${await ways(ada)}\nBen ${JSON.stringify(await P(ben))}\n${await ways(ben)}`)
    throw e
  })
}

test('a shared screen on slow lines', async ({ baseURL }, info) => {
  test.setTimeout(1_700_000)
  const cc = 'e2e/livekit-cc.yaml'
  const name = existsSync(cc) ? /bwe_pacer/.test(readFileSync(cc, 'utf8')) ? 'send side, paced' : 'send side' : 'as it is'
  const chrome = await chromium.launch({ args: [...chromeArgs, `--use-file-for-fake-audio-capture=${voice()}`] })
  const { ada, ben } = await pair(chrome, baseURL, info)
  try {
    const lines = [[0, 300], [1000, 300], [500, 300], [500, 1000]] as const
    await watched(ada.page, ben.page, [...lines, ...lines].map(([kbit, wait]) => [kbit, wait, name] as const))
  } finally {
    report(name)
    await chrome.close()
  }
})

// Somebody speaking: a tone is music to the browser's encoder, which then
// mostly leaves out its own repair of lost speech (FEC).
const speech = fileURLToPath(new URL('./fixtures/dictate.wav', import.meta.url))

for (const [name, shares] of [
  ['a call on a line that loses packets', [0, 0.03, 0.1, 0.2, 0, 0.03, 0.1, 0.2]],
  // The same small loss for longer: the first seconds, or lasting?
  ['a call on a line that goes on losing a few packets', [0, ...Array<number>(8).fill(0.03)]],
] as const) test(name, async ({ baseURL }, info) => {
  test.setTimeout(400_000)
  const chrome = await chromium.launch({ args: [...chromeArgs, `--use-file-for-fake-audio-capture=${speech}`] })
  const { ada, ben } = await pair(chrome, baseURL, info)
  try {
    await connect(ada.page, ben.page)
    await lossy(ada.page, ben.page, shares)
  } finally {
    await chrome.close()
  }
})

test('why a picture stands still on a line that loses packets', async ({ baseURL }, info) => {
  test.setTimeout(400_000)
  const chrome = await chromium.launch({ args: [...chromeArgs, `--use-file-for-fake-audio-capture=${speech}`] })
  const { ada, ben } = await pair(chrome, baseURL, info)
  try {
    await connect(ada.page, ben.page)
    await ada.page.waitForTimeout(8000)
    for (const [share, seconds] of [[0, 4], [0.1, 30], [0, 10], [0.03, 25]] as const) await pictured(ada.page, ben.page, share, seconds)
  } finally {
    await chrome.close()
  }
})

test('a call through the relay connects', async ({ baseURL }, info) => {
  const chrome = await chromium.launch({ args: [...chromeArgs, `--use-file-for-fake-audio-capture=${voice()}`] })
  try {
    const { ada, ben } = await pair(chrome, baseURL, info)
    await connect(ada.page, ben.page)
  } finally {
    await chrome.close()
  }
})
