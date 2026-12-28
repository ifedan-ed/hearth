// A shared screen to somebody on a slow line, on a test machine with the
// deploy's LiveKit (slowline.ts; 50 ms each way to the viewer):
//   E2E_CALLS=1 NO_MAIL_SERVER=1 the test runner playwright <worktree> calls-slow.spec.ts --project calls-slow
// A file web/e2e/livekit-cc.yaml (not kept in git) takes the place of
// LiveKit's congestion_control settings, to try others
// (scripts/e2e-server.sh). It prints WEAK and SPEED lines and holds
// nothing to a budget.
import { existsSync, readFileSync } from 'node:fs'
import { chromium, test } from '@playwright/test'
import { chromeArgs, openTalk, person, startWith } from './calls'
import { probe, report, voice } from './calls-probe'
import { makeUser, unique } from './helpers'
import { here, line, page1080, relay, throughRelay, watched } from './slowline'

test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 and --project calls-slow run it')

test('a shared screen on slow lines', async ({ baseURL }, info) => {
  test.setTimeout(1_700_000)
  const cc = 'e2e/livekit-cc.yaml'
  const name = existsSync(cc) ? /bwe_pacer/.test(readFileSync(cc, 'utf8')) ? 'send side, paced' : 'send side' : 'as it is'
  const chrome = await chromium.launch({ args: [...chromeArgs, `--use-file-for-fake-audio-capture=${voice()}`] })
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
  try {
    const lines = [[0, 300], [1000, 300], [500, 300], [500, 1000]] as const
    await watched(ada.page, ben.page, [...lines, ...lines].map(([kbit, wait]) => [kbit, wait, name] as const))
  } finally {
    report(name)
    await chrome.close()
  }
})
