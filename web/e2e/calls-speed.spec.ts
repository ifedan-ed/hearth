// How fast a call answers each press, measured (docs/performance.md, "Talk:
// calls, press by press"). On a test machine, never the live server:
//   E2E_CALLS=1 NO_MAIL_SERVER=1 the test runner playwright <worktree> calls-speed.spec.ts --project calls-speed
// (--project calls-speed-phone: a phone's size, the processor slowed four
// times.)
//
// Two people in a direct chat call each other with pictures, over and over;
// the first call of each round is one with nothing of calls fetched yet.
// The times are taken inside the pages, not by the test's own waiting: the
// press is the click event's, first sound is the first loud sample out of
// the element playing the other person, first picture the first frame of
// theirs given to the screen. Both pages run on one machine, so their
// clocks are the same.
//
//   near  nothing in the way
//   far   100 ms there and back on each request and on LiveKit's
//         signalling (relay, below). The sound and pictures themselves, and
//         the handshakes of their connection, are not delayed: a real line
//         adds a few round trips to those.
//
// It prints SPEED lines (medians, and the least and most) and holds
// nothing to a budget.
import { connect, createServer, type Server, type Socket } from 'node:net'
import { chromium, expect, test, type Browser, type BrowserContext, type Page } from '@playwright/test'
import { chromeArgs, openTalk, person, startWith } from './calls'
import { clear, myId, note, P, probe, report, voice, when } from './calls-probe'
import { isPhone, makeUser, unique } from './helpers'

test.skip(!process.env.E2E_CALLS_RELAY_PORT, 'E2E_CALLS=1 and --project calls-speed run it')

const CALLS = 8
const FAR = 100

// relay carries LiveKit's signalling, each piece held back by half of
// delay in each direction; a new connection waits for a whole one, as
// TCP's own greeting would.
let delay = 0
function relay(): Server {
  const pipe = (from: Socket, to: Socket) => {
    from.on('data', (d) => setTimeout(() => to.writable && to.write(d), delay / 2))
    from.on('close', () => setTimeout(() => to.destroy(), delay / 2))
    from.on('error', () => {})
  }
  const s = createServer((c) => {
    c.pause()
    setTimeout(() => {
      const up = connect(Number(process.env.E2E_CALLS_PORT), '127.0.0.1')
      c.setNoDelay(true)
      up.setNoDelay(true)
      pipe(c, up)
      pipe(up, c)
      c.resume()
    }, delay)
  })
  s.listen(Number(process.env.E2E_CALLS_RELAY_PORT), '127.0.0.1')
  return s
}

let chrome: Browser
let server: Server
test.beforeAll(async () => {
  server = relay()
  chrome = await chromium.launch({ args: [...chromeArgs, `--use-file-for-fake-audio-capture=${voice()}`] })
})
test.afterAll(async () => {
  await chrome?.close()
  server?.close()
})

// trial is two calls, to see that the spec itself works (-g trial, which
// needs no machine alone); -g 'near|far|devices' measures: no delay, FAR,
// and FAR with devices that take their time to open.
// -g compare: the same calls with end-to-end encryption and without, in
// the order with, without, without, with, so a machine growing slower
// weighs on both alike. The app has no such switch: without is this
// spec's own change to the call's script on its way to the page (bare).
// The call's key is made and sent all the same; what that takes is the
// lines about the key and "Call to the call asked for".
for (const [n, round] of ['trial', 'near', 'far', 'devices', 'trial bare', 'compare 1 with', 'compare 2 bare', 'compare 3 bare', 'compare 4 with'].entries()) {
  const calls = round.startsWith('trial') ? 2 : CALLS
  const compare = round.startsWith('compare') || round === 'trial bare'
  test(`a call of two, press by press, ${round}`, async ({ baseURL }, info) => {
    test.setTimeout(600_000)
    delay = round === 'near' ? 0 : FAR
    const a = unique(info, `v${n}a`), b = unique(info, `v${n}b`)
    const [adaName, benName] = [`Ada ${a}`, `Ben ${b}`]
    await makeUser(baseURL!, a, { displayName: adaName })
    await makeUser(baseURL!, b, { displayName: benName })
    const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
    const ada = await person(chrome, baseURL!, a, use)
    const ben = await person(chrome, baseURL!, b, use)
    if (round === 'devices') for (const { ctx } of [ada, ben]) await ctx.addInitScript(() => { (window as unknown as { slowDevices: boolean }).slowDevices = true })
    await ada.ctx.addInitScript(probe)
    await ben.ctx.addInitScript(probe)
    for (const { ctx, page } of [ada, ben]) {
      const cdp = await ctx.newCDPSession(page)
      if (delay) await cdp.send('Network.emulateNetworkConditions', { offline: false, latency: delay, downloadThroughput: 20e6 / 8, uploadThroughput: 10e6 / 8 })
      if (isPhone(info)) await cdp.send('Emulation.setCPUThrottlingRate', { rate: 4 })
    }
    const changed = compare ? [await bare(ada.ctx, round.endsWith('bare')), await bare(ben.ctx, round.endsWith('bare'))] : []
    await openTalk(ben.page)
    await openTalk(ada.page)
    await startWith(ada.page, b, benName)

    const dialog = ada.page.getByRole('dialog', { name: `Call: ${benName}` })
    const press = async (page: Page, name: string) => {
      await clear(page)
      await page.locator('.call-full').getByRole('button', { name, exact: true }).click()
      return (await P(page))[`press ${name}`]
    }
    for (let i = 0; i < calls; i++) {
      // The first call of a round fetches the call's code; it is told apart.
      const kind = i === 0 ? 'first call: ' : ''
      await clear(ada.page)
      await clear(ben.page)
      await ada.page.getByRole('button', { name: 'Video call' }).click()
      const ring = ben.page.getByRole('alertdialog')
      await expect(ring).toBeVisible({ timeout: 20_000 })
      // The caller is through before the answer, as when a phone rings.
      await when(ada.page, 'button', 'Mute')
      await ada.page.waitForTimeout(1000)
      await ring.getByRole('button', { name: 'Answer' }).click()
      for (const { page } of [ada, ben]) await expect.poll(async () => { const m = await P(page); return !!m.sound && !!m['their picture'] }, { timeout: 30_000 }).toBe(true)
      const A = await P(ada.page), B = await P(ben.page)
      const call = A['press Video call'], answer = B['press Answer']
      if (compare) {
        // The lock says LiveKit's frames are encrypted; without, it is not there.
        for (const { page } of [ada, ben]) await expect(page.locator('.call-full .call-lock')).toHaveCount(round.endsWith('bare') ? 0 : 1)
        if (round.endsWith('bare')) for (const c of changed) expect([...c].sort()).toEqual(['off', 'options'])
        // The key's notice goes to the chat first; the call is asked for after it.
        const [sent, took, asked] = await ada.page.evaluate((from) => {
          const l = (performance.getEntriesByType('resource') as PerformanceResourceTiming[]).filter((r) => performance.timeOrigin + r.startTime >= from)
          const of = (end: RegExp) => l.find((r) => end.test(new URL(r.name).pathname + new URL(r.name).search))
          const key = of(/\/talk\/rooms\/\d+\/messages$/), start = of(/\/talk\/rooms\/\d+\/calls$/)
          return [key && performance.timeOrigin + key.startTime, key?.duration, start && performance.timeOrigin + start.startTime]
        }, call)
        if (!sent || !took || !asked) throw new Error('the key and the call were not seen being sent')
        note(`${kind}Call to the key made, on its way`, sent - call)
        note(`${kind}Sending the key`, took)
        note(`${kind}Call to the call asked for`, asked - call)
      }
      note(`${kind}Call to the call's screen`, A['call shown'] - call)
      note(`${kind}Call to the other's ring`, B['ring shown'] - call)
      note(`${kind}Call to controls (Connecting gone)`, A.controls - call)
      note(`${kind}Answer to the call's screen`, B['call shown'] - answer)
      note(`${kind}Answer to controls (Connecting gone)`, B.controls - answer)
      note(`${kind}Answer to hearing the caller`, B.sound - answer)
      note(`${kind}Answer to the caller hearing`, A.sound - answer)
      note(`${kind}Answer to seeing the caller`, B['their picture'] - answer)
      note(`${kind}Answer to the caller seeing`, A['their picture'] - answer)
      // Where the time goes, each from the press.
      for (const [who, m, from] of [['caller', A, call], ['answerer', B, answer]] as const) {
        for (const [k, at] of Object.entries(m)) if (/asked|open|made|up$|own picture/.test(k)) note(`${kind}  ${who}, ${k}`, at - from)
      }
      if (i === 0) {
        const bytes = (page: Page, from: number) => page.evaluate((from) => (performance.getEntriesByType('resource') as PerformanceResourceTiming[]).filter((r) => performance.timeOrigin + r.startTime >= from)
          .map((r) => ({ name: new URL(r.name).pathname.replace(/\d{3,}/g, 'N'), at: Math.round(performance.timeOrigin + r.startTime - from), took: Math.round(r.duration), kb: Math.round(r.transferSize / 102.4) / 10 })), from)
        console.log('SPEED', round, 'fetched by the caller', JSON.stringify(await bytes(ada.page, call)))
        console.log('SPEED', round, 'fetched by the answerer', JSON.stringify(await bytes(ben.page, answer)))
      }

      const me = await myId(ada.page)
      let at = await press(ada.page, 'Mute')
      note('Mute to the button changed', (await when(ada.page, 'button', 'Unmute')) - at)
      note('Mute to silence at the other', (await when(ben.page, 'silent')) - at)
      await ben.page.waitForTimeout(500)
      let heard = when(ben.page, 'heard')
      at = await press(ada.page, 'Unmute')
      note('Unmute to heard by the other', (await heard) - at)

      let seen = when(ben.page, 'noPicture', me)
      at = await press(ada.page, 'Turn camera off')
      note('Camera off to gone at the other', (await seen) - at)
      await ben.page.waitForTimeout(500)
      await clear(ben.page)
      at = await press(ada.page, 'Turn camera on')
      note('Camera on to the button changed', (await when(ada.page, 'button', 'Turn camera off')) - at)
      await expect.poll(async () => (await P(ben.page))['their picture'], { timeout: 20_000 }).toBeTruthy()
      note('Camera on to seen by the other', (await P(ben.page))['their picture'] - at)
      const own = (await P(ada.page))['own picture']
      if (own) note('Camera on to own picture', own - at)

      if (!isPhone(info)) {
        await clear(ben.page)
        at = await press(ada.page, 'Share screen')
        await expect.poll(async () => (await P(ben.page))['their screen'], { timeout: 20_000 }).toBeTruthy()
        note('Share to seen by the other', (await P(ben.page))['their screen'] - at)
        seen = when(ben.page, 'gone', '.call-tile[data-screen]')
        at = await press(ada.page, 'Stop sharing')
        note('Stop sharing to gone at the other', (await seen) - at)
      }
      // On a computer the devices are in the microphone's own menu, and the
      // dialog behind its last line; a phone has the Devices button.
      let opens = 'Devices'
      if (isPhone(info)) {
        heard = when(ada.page, 'shown', '#call-audioinput')
        at = await press(ada.page, opens)
      } else {
        heard = when(ada.page, 'shown', '[role="menuitemradio"]')
        at = await press(ada.page, 'Choose microphone')
        note(`${kind}Choose microphone to its menu, filled`, (await heard) - at)
        opens = 'Test microphone and speaker'
        heard = when(ada.page, 'shown', '#call-audioinput')
        await clear(ada.page)
        await ada.page.getByRole('menuitem', { name: opens }).click()
        at = (await P(ada.page))[`press ${opens}`]
      }
      note(`${kind}${opens} to the devices, filled`, (await heard) - at)
      await ada.page.keyboard.press('Escape')
      await expect(ada.page.getByRole('dialog', { name: 'Devices' })).toHaveCount(0)

      if (i === calls - 1) await cost(ada.page, round, round.startsWith('trial') ? 1000 : compare ? 20_000 : 10_000)

      const gone = when(ben.page, 'gone', '.call-full button[aria-label="Mute"]:not(:disabled), .call-full button[aria-label="Unmute"]:not(:disabled)')
      const left = when(ada.page, 'gone', '.call-full')
      at = await ada.page.evaluate(() => {
        const b = document.querySelector<HTMLElement>('.call-full button[aria-label="Leave"]')!
        const at = performance.timeOrigin + performance.now()
        b.click()
        return at
      })
      note('Leave to the call gone', (await left) - at)
      note('Leave to over at the other', (await gone) - at)
      await expect(dialog).toHaveCount(0)
      await expect(ben.page.locator('.call-full')).toHaveCount(0, { timeout: 20_000 })
      await ada.page.waitForTimeout(600)
    }
    report(round)
    await ada.ctx.close()
    await ben.ctx.close()
  })
}

// bare passes the app's scripts to a context's pages, without the call's
// frame encryption when off. It gives the names of the changes made: a
// build whose script reads otherwise fails the round, never measures the
// wrong thing.
async function bare(ctx: BrowserContext, off: boolean) {
  const changed = new Set<string>()
  await ctx.route('**/assets/*.js', async (route) => {
    const res = await route.fetch()
    let body = await res.text()
    if (off) {
      body = body.replace(/encryption:[\w$]+\?(\{keyProvider:)/g, (_, rest: string) => { changed.add('options'); return `encryption:0?${rest}` })
        .replace(/[\w$]+\.setE2EEEnabled\(!0\)/g, () => { changed.add('off'); return '0' })
    }
    await route.fulfill({ response: res, body })
  })
  return changed
}

// cost is what a steady call of two with both cameras takes: the page's
// main thread and memory, and the whole browser's processor (both pages,
// the stand-in cameras included) in cores.
async function cost(page: Page, round: string, ms: number) {
  const cdp = await page.context().newCDPSession(page)
  const all = await chrome.newBrowserCDPSession()
  await cdp.send('Performance.enable')
  const look = async () => {
    const { metrics } = await cdp.send('Performance.getMetrics')
    const get = (n: string) => metrics.find((m) => m.name === n)?.value ?? 0
    const { processInfo } = await all.send('SystemInfo.getProcessInfo')
    return { at: Date.now(), main: get('TaskDuration'), heap: get('JSHeapUsedSize'), cpu: processInfo.reduce((n, p) => n + p.cpuTime, 0) }
  }
  await page.waitForTimeout(Math.min(ms, 3000))
  const a = await look()
  await page.waitForTimeout(ms)
  const b = await look()
  const sec = (b.at - a.at) / 1000
  console.log('SPEED', round, 'steady call of two', JSON.stringify({ mainThreadPercent: Math.round(1000 * (b.main - a.main) / sec) / 10, heapMB: Math.round(b.heap / 1e5) / 10, browserCoresBothPages: Math.round(100 * (b.cpu - a.cpu) / sec) / 100 }))
}
