// A Talk call staying up (docs/decisions.md, "Talk's calls: staying in"),
// through a real LiveKit (E2E_CALLS=1) with the browsers' stand-in camera
// and microphone: two people in a direct video call while one side's
// connection breaks in each of the ways LiveKit's own client is tested
// with (its simulated scenarios: the signalling dropped, an ICE restart, a
// full reconnect, the server sending it away, media forced over TCP), the
// browser going offline, a reload in the middle of the call, the
// microphone's device going, little bandwidth, and a shared screen through
// a reconnect and stopped from the browser. After each, both sides see and
// hear each other again and the call never ended. Join and recovery times
// are measured and printed (the figures in docs/performance.md, "Talk:
// calls staying up"). Screenshots r0-r4.
import { chromium, expect, test, type Browser, type Page } from '@playwright/test'
import { chromeArgs, framesOf, openTalk, person, soundLevel, startWith } from './calls'
import { isPhone, makeUser, shot, unique } from './helpers'

test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs the calls (a real LiveKit)')

// Screen sharing chooses the whole (stand-in) screen without asking.
const args = [...chromeArgs, '--auto-select-desktop-capture-source=Entire screen', '--enable-usermedia-screen-capturing']

let chrome: Browser
test.beforeAll(async () => {
  chrome = await chromium.launch({ args })
})
test.afterAll(async () => {
  await chrome?.close()
})

// scenario asks LiveKit's client in the page to go through one of its
// simulated failures (Room.simulateScenario, through the call's
// diagnostic handle).
async function scenario(page: Page, name: string, arg?: number) {
  await page.evaluate(async ({ name, arg }) => {
    const room = (globalThis as unknown as { hearthCall: { simulateScenario(s: string, a?: number): Promise<void> } }).hearthCall
    await room.simulateScenario(name, arg)
  }, { name, arg })
}

// endTrack makes one of the page's own tracks end as when its device goes
// (a headset pulled out) or the browser's Stop sharing is pressed.
async function endTrack(page: Page, source: 'microphone' | 'screen_share') {
  await page.evaluate((source) => {
    type Pub = { source: string; track?: { mediaStreamTrack: MediaStreamTrack } }
    const room = (globalThis as unknown as { hearthCall: { localParticipant: { trackPublications: Map<string, Pub> } } }).hearthCall
    const pub = [...room.localParticipant.trackPublications.values()].find((p) => p.source === source)
    const t = pub?.track?.mediaStreamTrack
    if (!t) throw new Error(`no ${source} track`)
    t.stop()
    t.dispatchEvent(new Event('ended'))
  }, source)
}

// mediaProtocol is the transport of the connection a page receives on
// ('udp' or 'tcp'), from a received track's statistics.
async function mediaProtocol(page: Page): Promise<string> {
  return page.evaluate(async () => {
    type Room = { remoteParticipants: Map<string, { trackPublications: Map<string, { track?: { getRTCStatsReport(): Promise<RTCStatsReport | undefined> } }> }> }
    const room = (globalThis as unknown as { hearthCall: Room }).hearthCall
    for (const p of room.remoteParticipants.values()) {
      for (const pub of p.trackPublications.values()) {
        const stats = await pub.track?.getRTCStatsReport()
        if (!stats) continue
        // The transport names the pair in use; its local candidate says how.
        const all = [...stats.values()]
        const transport = all.find((s) => s.type === 'transport' && s.selectedCandidatePairId)
        const pair = all.find((s) => s.id === transport?.selectedCandidatePairId)
        const local = pair && all.find((s) => s.id === pair.localCandidateId)
        if (local) return local.protocol as string
      }
    }
    return ''
  })
}

test('calls: mute and camera off during a rejoin survive the rejoin and a reload', async ({ baseURL }, info) => {
  test.setTimeout(150_000)
  const a = unique(info, 'mutea')
  const b = unique(info, 'muteb')
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  const ada0 = await makeUser(baseURL!, a, { displayName: adaName })
  await makeUser(baseURL!, b, { displayName: benName })
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const ben = await person(chrome, baseURL!, b, use)
  const ada = await person(chrome, baseURL!, a, use)
  const { page } = ada
  let release!: () => void
  const gate = new Promise<void>((done) => { release = done })
  try {
    await openTalk(ben.page)
    await openTalk(page)
    await startWith(page, b, benName)
    await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()
    await page.getByRole('button', { name: 'Video call' }).click()
    const ring = ben.page.getByRole('alertdialog', { name: `Video call from ${adaName}` })
    await ring.getByRole('button', { name: 'Answer' }).click({ timeout: 20_000 })
    const call = page.getByRole('dialog', { name: `Call: ${benName}` })
    const tile = ben.page.locator(`.call-tile[data-identity="${ada0.id}"]:not([data-screen])`)
    const button = (name: string) => call.getByRole('button', { name, exact: true })
    const pictures = () => expect.poll(async () => (await framesOf(ben.page, String(ada0.id))).frames, { timeout: 20_000 }).toBeGreaterThan(3)
    const sound = () => expect.poll(() => soundLevel(ben.page), { timeout: 20_000 }).toBeGreaterThan(0.01)
    await pictures()
    await sound()

    // Count even a brief device request that stops before Ben sees it.
    type Captures = { mic: number; camera: number; denyCamera?: boolean }
    const watch = () => {
      const calls: Captures = { mic: 0, camera: 0 }
      ;(globalThis as unknown as { captures: Captures }).captures = calls
      const capture = navigator.mediaDevices.getUserMedia.bind(navigator.mediaDevices)
      navigator.mediaDevices.getUserMedia = async (options) => {
        if (options?.audio) calls.mic++
        if (options?.video) {
          calls.camera++
          if (calls.denyCamera) throw new DOMException('Refused', 'NotAllowedError')
        }
        return capture(options)
      }
    }
    const captures = () => page.evaluate(() => (globalThis as unknown as { captures: Captures }).captures)
    await page.evaluate(watch)
    await page.addInitScript(watch)
    const stayedOff = async () => {
      await expect(button('Unmute')).toBeEnabled({ timeout: 20_000 })
      await expect(button('Turn camera on')).toBeEnabled()
      await expect(call.getByRole('status').filter({ hasText: 'Reconnecting' })).toHaveCount(0, { timeout: 20_000 })
      await expect(tile.getByLabel('Muted')).toBeVisible({ timeout: 15_000 })
      await expect(tile.locator('video')).toHaveCount(0)
      expect(await captures()).toEqual({ mic: 0, camera: 0 })
    }

    // The server accepted the rejoin, but this tab has yet to open its
    // replacement connection. Change both choices in that interval.
    let held = false
    const join = /\/talk\/rooms\/\d+\/calls\/\d+\/join$/
    await page.route(join, async (route) => {
      const response = await route.fetch()
      if (response.ok()) {
        held = true
        await gate
      }
      await route.fulfill({ response })
    }, { times: 1 })
    await scenario(page, 'server-leave')
    await expect.poll(() => held, { timeout: 15_000 }).toBe(true)
    await expect(call.getByRole('status')).toHaveText('Reconnecting')
    await button('Mute').click()
    await button('Turn camera off').click()
    release()
    await stayedOff()
    await page.reload()
    await stayedOff()

    // A denied camera stays off through another rejoin. The microphone
    // comes back because Ada enabled it explicitly.
    await button('Unmute').click()
    await sound()
    await page.evaluate(() => { (globalThis as unknown as { captures: Captures }).captures.denyCamera = true })
    await button('Turn camera on').click()
    await expect.poll(async () => (await captures()).camera).toBe(1)
    await expect(button('Turn camera on')).toBeEnabled()
    await page.evaluate(() => { (globalThis as unknown as { captures: Captures }).captures.denyCamera = false })
    await Promise.all([page.waitForResponse(join), scenario(page, 'server-leave')])
    await expect(call.getByRole('status').filter({ hasText: 'Reconnecting' })).toHaveCount(0, { timeout: 20_000 })
    await sound()
    expect((await captures()).camera).toBe(1)
    await button('Turn camera on').click()
    await pictures()
    await button('Leave').click()
    await expect(tile).toHaveCount(0, { timeout: 10_000 })
  } finally {
    release()
    await Promise.all([ada.ctx.close(), ben.ctx.close()])
  }
})

// A call that started while the page heard nothing (its network changed, a
// computer waking, a deploy) rings as soon as it hears again, on any
// screen (who it does not ring for: TestTalkCallsRingOnReconnect).
test('calls: a call missed by a lost connection rings when it is back', async ({ baseURL }, info) => {
  const a = unique(info, 'ra'), b = unique(info, 'rb')
  const ann = `Ann ${a}`, bea = `Bea ${b}`
  await makeUser(baseURL!, a, { displayName: ann })
  await makeUser(baseURL!, b, { displayName: bea })
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const A = await person(chrome, baseURL!, a, use), B = await person(chrome, baseURL!, b, use)
  // Bea's Talk is opened once, so she has keys to be called with.
  await openTalk(B.page)
  await openTalk(A.page)
  await startWith(A.page, b, bea)
  await B.page.route('**/api/v1/events', (r) => r.abort())
  await B.page.goto('/files')
  await A.page.getByRole('button', { name: 'Video call' }).click()
  await expect(A.page.locator('.call-full').getByRole('button', { name: 'Mute', exact: true })).toBeVisible({ timeout: 20_000 })
  const ring = B.page.getByRole('alertdialog')
  await expect(ring).toHaveCount(0)
  await B.page.unroute('**/api/v1/events')
  await expect(ring).toBeVisible({ timeout: 20_000 })
  await ring.getByRole('button', { name: 'Answer' }).click()
  await expect.poll(async () => (await framesOf(B.page, await A.page.evaluate(() => (window as unknown as { hearthCall: { localParticipant: { identity: string } } }).hearthCall.localParticipant.identity))).frames, { timeout: 20_000 }).toBeGreaterThan(0)
  await B.page.locator('.call-full').getByRole('button', { name: 'Leave', exact: true }).click()
  await A.ctx.close()
  await B.ctx.close()
})

// The list of chats asked for before a call began, and there after it: the
// call stays, in the group and to be joined.
test('calls: a list from before a call does not take it away', async ({ baseURL }, info) => {
  test.setTimeout(120_000)
  const a = unique(info, 'la'), b = unique(info, 'lb'), c = unique(info, 'lc')
  await makeUser(baseURL!, a, { displayName: `Ann ${a}` })
  await makeUser(baseURL!, b, { displayName: `Bea ${b}` })
  await makeUser(baseURL!, c, { displayName: `Cal ${c}` })
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const A = await person(chrome, baseURL!, a, use), B = await person(chrome, baseURL!, b, use)
  await openTalk(B.page)
  await openTalk(A.page)
  const group = `Late ${a}`
  await A.page.getByRole('button', { name: 'New', exact: true }).first().click()
  await A.page.getByRole('menuitem', { name: 'New chat' }).click()
  const dlg = A.page.getByRole('dialog', { name: 'New chat' })
  for (const [login, name] of [[b, `Bea ${b}`], [c, `Cal ${c}`]]) {
    await dlg.getByLabel('Find people').fill(login)
    await dlg.getByRole('option').filter({ hasText: name }).getByRole('button').click()
  }
  await dlg.getByLabel('Group name').fill(group)
  await dlg.getByRole('tab', { name: 'Standard' }).click()
  await dlg.getByRole('button', { name: 'Start' }).click()
  await B.page.getByRole('list', { name: 'Chats' }).getByText(group).click()
  await expect(B.page.getByRole('heading', { name: group, level: 1 })).toBeVisible()
  const room = Number(/\/talk\/r\/(\d+)/.exec(B.page.url())![1])
  // Everything the new group set off has been fetched.
  await B.page.waitForTimeout(2000)
  const list = /\/api\/v1\/talk\/rooms\?/
  let held = 0, letGo = () => {}
  const released = new Promise<void>((ok) => { letGo = ok })
  await B.page.route(list, async (r) => {
    const res = await r.fetch()
    if (!held++) await released
    await r.fulfill({ response: res })
  })
  // Something of Bea's own that has her page ask for the list.
  await B.page.evaluate(async (room) => {
    const me = await (await fetch('/api/v1/auth/me')).json() as { csrf: string }
    const res = await fetch(`/api/v1/talk/rooms/${room}/favourite`, { method: 'PUT', headers: { 'X-CSRF-Token': me.csrf, 'Content-Type': 'application/json' }, body: '{"on":true}' })
    if (!res.ok) throw new Error(`favourite: ${res.status} ${await res.text()}`)
  }, room)
  await expect.poll(() => held).toBe(1)
  await A.page.getByRole('button', { name: 'Video call' }).click()
  const ring = B.page.getByRole('alertdialog', { name: `Video call from ${group}` })
  await expect(ring).toBeVisible({ timeout: 20_000 })
  await ring.getByRole('button', { name: 'Decline' }).click()
  const join = B.page.getByRole('status', { name: 'Video call going on' }).getByRole('button', { name: 'Join' })
  await expect(join).toBeVisible()
  const answered = B.page.waitForResponse(list)
  letGo()
  await answered
  await B.page.waitForTimeout(1500)
  await expect(join).toBeVisible()
  await A.page.locator('.call-full').getByRole('button', { name: 'Leave', exact: true }).click()
  await A.ctx.close()
  await B.ctx.close()
})

// The browser's network goes and comes back: the ring follows within
// moments, not at the event stream's next try.
test('calls: a call missed offline rings soon after the network is back', async ({ baseURL }, info) => {
  const a = unique(info, 'oa'), b = unique(info, 'ob')
  const bea = `Bea ${b}`
  await makeUser(baseURL!, a, { displayName: `Ann ${a}` })
  await makeUser(baseURL!, b, { displayName: bea })
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const A = await person(chrome, baseURL!, a, use), B = await person(chrome, baseURL!, b, use)
  await openTalk(B.page)
  await openTalk(A.page)
  await startWith(A.page, b, bea)
  await B.ctx.setOffline(true)
  await A.page.getByRole('button', { name: 'Video call' }).click()
  await expect(A.page.locator('.call-full').getByRole('button', { name: 'Mute', exact: true })).toBeVisible({ timeout: 20_000 })
  await B.page.waitForTimeout(8000)
  const ring = B.page.getByRole('alertdialog')
  await expect(ring).toHaveCount(0)
  const back = Date.now()
  await B.ctx.setOffline(false)
  await expect(ring).toBeVisible({ timeout: 20_000 })
  const took = Date.now() - back
  console.log(`calls: rang ${took} ms after the network was back`)
  expect(took).toBeLessThan(3000)
  // And can be answered: what opens the call's key was not there to load.
  await ring.getByRole('button', { name: 'Answer' }).click()
  await expect.poll(async () => (await framesOf(B.page, await A.page.evaluate(() => (window as unknown as { hearthCall: { localParticipant: { identity: string } } }).hearthCall.localParticipant.identity))).frames, { timeout: 20_000 }).toBeGreaterThan(0)
  await A.page.locator('.call-full').getByRole('button', { name: 'Leave', exact: true }).click()
  await A.ctx.close()
  await B.ctx.close()
})

// The worker's part for calls' keys could not be fetched as a call rang
// (the network went at that moment): the call is answered all the same
// once it can be.
test('calls: answered though the code for its key failed to load as it rang', async ({ baseURL }, info) => {
  const a = unique(info, 'ka'), b = unique(info, 'kb')
  const bea = `Bea ${b}`
  await makeUser(baseURL!, a, { displayName: `Ann ${a}` })
  await makeUser(baseURL!, b, { displayName: bea })
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const A = await person(chrome, baseURL!, a, use), B = await person(chrome, baseURL!, b, use)
  let failed = 0
  await B.ctx.route(/\/callcrypt-/, (r) => { failed++; return r.abort('internetdisconnected') })
  await openTalk(B.page)
  await openTalk(A.page)
  await startWith(A.page, b, bea)
  await A.page.getByRole('button', { name: 'Video call' }).click()
  const ring = B.page.getByRole('alertdialog')
  await expect(ring).toBeVisible({ timeout: 20_000 })
  await expect.poll(() => failed, { timeout: 10_000 }).toBeGreaterThan(0)
  await B.ctx.unroute(/\/callcrypt-/)
  await ring.getByRole('button', { name: 'Answer' }).click()
  await expect.poll(async () => (await framesOf(B.page, await A.page.evaluate(() => (window as unknown as { hearthCall: { localParticipant: { identity: string } } }).hearthCall.localParticipant.identity))).frames, { timeout: 20_000 }).toBeGreaterThan(0)
  await A.page.locator('.call-full').getByRole('button', { name: 'Leave', exact: true }).click()
  await A.ctx.close()
  await B.ctx.close()
})

// Chromium's extra named devices are aliases of its test mic and camera.
// Probe the actual capture constraints and the receiving element's sink,
// keeping real encrypted media flowing through LiveKit during both calls.
test('calls: selected devices last through a rejoin and into the next call', async ({ baseURL }, info) => {
  test.setTimeout(180_000)
  const a = unique(info, 'devicea')
  const b = unique(info, 'deviceb')
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  const ada0 = await makeUser(baseURL!, a, { displayName: adaName })
  await makeUser(baseURL!, b, { displayName: benName })
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const ben = await person(chrome, baseURL!, b, use)
  const ada = await person(chrome, baseURL!, a, use)
  const { page } = ada
  type Probe = {
    hearthCall: { state: string; getActiveDevice(kind: string): string | undefined }
    routing: {
      plugged: boolean; requests: string[]; tracks: MediaStreamTrack[]
      previous?: Probe['hearthCall']; old: MediaStreamTrack[]
    }
  }
  try {
    await openTalk(ben.page)
    await openTalk(page)
    await startWith(page, b, benName)
    await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()
    await page.evaluate(() => {
      const probe = globalThis as unknown as Probe
      probe.routing = { plugged: true, requests: [], tracks: [], old: [] }
      const state = probe.routing
      const md = navigator.mediaDevices
      const list = md.enumerateDevices.bind(md)
      const capture = md.getUserMedia.bind(md)
      const alias = (kind: MediaDeviceKind, deviceId: string): MediaDeviceInfo =>
        ({ kind, deviceId, groupId: 'qa', label: deviceId, toJSON: () => ({ kind, deviceId }) })
      const extra = [alias('audioinput', 'qa-mic'), alias('videoinput', 'qa-camera'),
        alias('audiooutput', 'qa-speaker'), alias('audiooutput', 'qa-denied')]
      md.enumerateDevices = async () => [...await list(), ...(state.plugged ? extra : [])]
      md.getUserMedia = async (options) => {
        const constraints = structuredClone(options ?? {})
        const choices = new Map<string, string>()
        for (const kind of ['audio', 'video'] as const) {
          const opts = constraints[kind]
          if (!opts || typeof opts !== 'object') continue
          const c = opts.deviceId
          const id = typeof c === 'string' ? c : Array.isArray(c) ? c[0] : c?.exact ?? c?.ideal
          if (typeof id !== 'string' || !id.startsWith('qa-')) continue
          state.requests.push(id)
          if (kind === 'video' && opts.facingMode && c && typeof c === 'object' && 'ideal' in c) {
            state.requests.push('qa-competing-camera-preferences')
          }
          if (!state.plugged) throw new DOMException('Unplugged', 'NotFoundError')
          choices.set(kind, id)
          delete opts.deviceId
        }
        const stream = await capture(constraints)
        for (const track of stream.getTracks()) {
          const deviceId = choices.get(track.kind)
          if (!deviceId) continue
          const settings = track.getSettings.bind(track)
          track.getSettings = () => ({ ...settings(), deviceId })
          state.tracks.push(track)
        }
        return stream
      }
      const sink = HTMLMediaElement.prototype.setSinkId
      HTMLMediaElement.prototype.setSinkId = async function (id) {
        if (!id.startsWith('qa-')) return sink.call(this, id)
        state.requests.push(id)
        if (!state.plugged || id === 'qa-denied') throw new DOMException('Unavailable', 'NotFoundError')
        this.dataset.testSink = id
      }
    })
    const call = page.getByRole('dialog', { name: `Call: ${benName}` })
    const button = (name: string) => call.getByRole('button', { name, exact: true })
    const within = { timeout: 20_000 }
    const flowing = async () => {
      await expect(call.getByLabel('Encrypted end to end')).toBeVisible(within)
      await expect.poll(async () => (await framesOf(ben.page, String(ada0.id))).frames, within).toBeGreaterThan(3)
      await expect.poll(() => soundLevel(ben.page), within).toBeGreaterThan(0.01)
      await expect.poll(() => soundLevel(page), within).toBeGreaterThan(0.01)
      await expect(call.getByRole('status').filter({ hasText: 'Reconnecting' })).toHaveCount(0, within)
    }
    const dial = async () => {
      await page.getByRole('button', { name: 'Video call', exact: true }).click()
      const ring = ben.page.getByRole('alertdialog', { name: `Video call from ${adaName}` })
      await ring.getByRole('button', { name: 'Answer' }).click(within)
      await flowing()
    }
    const leave = async () => {
      await button('Leave').click()
      await expect(call).toHaveCount(0, within)
      expect(await page.evaluate(() => 'hearthCall' in globalThis)).toBe(false)
      await expect(ben.page.getByRole('dialog', { name: `Call: ${adaName}` })).toHaveCount(0, within)
    }
    const requests = () => page.evaluate(() => [...new Set((globalThis as unknown as Probe).routing.requests)].sort())
    // These contexts use the project's browser identity. LiveKit
    // disallows setSinkId on Safari even when outputs are enumerated.
    const systemSpeaker = info.project.name.includes('webkit') || info.project.name === 'iphone'
    const choose = async () => {
      // The window with every kind of device (the arrows' menus are call-bar.spec's).
      if (isPhone(info)) await button('Devices').click()
      else {
        await button('Choose microphone').click()
        await page.getByRole('menuitem', { name: /^Test microphone/ }).click()
      }
      const panel = page.getByRole('dialog', { name: 'Devices' })
      const choices = [['Microphone', 'audioinput', 'qa-mic'], ['Camera', 'videoinput', 'qa-camera']]
      if (!systemSpeaker) choices.push(['Speaker', 'audiooutput', 'qa-speaker'])
      for (const [label, kind, id] of choices) {
        await panel.getByLabel(label, { exact: true }).selectOption(id)
        await expect.poll(() => page.evaluate((k) =>
          (globalThis as unknown as Probe).hearthCall.getActiveDevice(k), kind), within).toBe(id)
      }
      if (systemSpeaker) {
        await expect(panel.getByLabel('Speaker')).toHaveCount(0)
        await expect(panel.getByText(/device’s audio controls/)).toBeVisible()
      } else {
        // A refused selection must not override the working speaker.
        await panel.getByLabel('Speaker').selectOption('qa-denied')
        await expect.poll(requests, within).toContain('qa-denied')
        await expect(panel.getByRole('status')).toContainText('Speaker unavailable')
        await expect(panel.getByLabel('Speaker')).toHaveValue('qa-speaker')
      }
      await page.keyboard.press('Escape')
      await expect(panel).toHaveCount(0)
    }
    const rejoin = async (plugged: boolean) => {
      await page.evaluate((plugged) => {
        const { hearthCall, routing: r } = globalThis as unknown as Probe
        r.plugged = plugged
        r.previous = hearthCall
        r.requests = []
        r.old = r.tracks.splice(0)
      }, plugged)
      await Promise.all([page.waitForResponse(/\/talk\/rooms\/\d+\/calls\/\d+\/join$/), scenario(page, 'server-leave')])
      await expect.poll(() => page.evaluate(() => {
        const { hearthCall, routing } = globalThis as unknown as Probe
        return hearthCall !== routing.previous && hearthCall?.state === 'connected'
      }), within).toBe(true)
      await flowing()
      // Every capture from before is let go of: one of each, or two where a
      // device was chosen again during the call.
      expect(await page.evaluate(() => [...new Set((globalThis as unknown as Probe).routing.old
        .map((t) => t.kind + ':' + t.readyState))].sort())).toEqual(['audio:ended', 'video:ended'])
    }

    await dial()
    await choose()
    await rejoin(true)
    if (systemSpeaker) {
      expect(await requests()).toEqual(['qa-camera', 'qa-mic'])
      await expect(page.locator('audio[data-test-sink]')).toHaveCount(0)
    } else {
      expect(await requests()).toEqual(['qa-camera', 'qa-mic', 'qa-speaker'])
      await expect(page.locator('audio[data-call-audio="microphone"]')).toHaveAttribute('data-test-sink', 'qa-speaker')
    }
    await leave()

    // All the devices are still present. A new call starts with them.
    expect(await page.evaluate(() => {
      const r = (globalThis as unknown as Probe).routing
      r.requests = []
      return r.tracks.splice(0).map((t) => t.readyState)
    })).toEqual(['ended', 'ended'])
    await dial()
    expect(await requests()).toEqual(systemSpeaker ? ['qa-camera', 'qa-mic'] : ['qa-camera', 'qa-mic', 'qa-speaker'])
    await choose()
    await rejoin(false)
    expect(await requests()).toEqual([])
    await leave()

    // Still gone at the next call: the browser's own choice, and the call
    // works.
    await dial()
    expect(await requests()).toEqual([])
    await leave()
  } finally {
    await Promise.all([ada.ctx.close(), ben.ctx.close()])
  }
})

test('calls: a call stays up through network trouble, a reload and a lost device', async ({ baseURL }, info) => {
  test.setTimeout(600_000)
  const phone = isPhone(info)
  const a = unique(info, 'ra')
  const b = unique(info, 'rb')
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  const ada0 = await makeUser(baseURL!, a, { displayName: adaName })
  const ben0 = await makeUser(baseURL!, b, { displayName: benName })
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const ben = await person(chrome, baseURL!, b, use)
  await openTalk(ben.page)
  const ada = await person(chrome, baseURL!, a, use)
  await openTalk(ada.page)
  // LiveKit's own word on leaving and reconnecting, for a failing step.
  for (const [who, p] of [['ada', ada.page], ['ben', ben.page]] as const) {
    p.on('console', (m) => m.type() === 'warning' && /leave|disconnect|reconnect|resum/i.test(m.text()) && console.log(`[${who}] ${m.text().slice(0, 300)}`))
  }
  await startWith(ada.page, b, benName)
  await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()

  const adaCall = ada.page.getByRole('dialog', { name: `Call: ${benName}` })
  const benCall = () => ben.page.getByRole('dialog', { name: `Call: ${adaName}` })
  const figures: Record<string, number> = {}
  const note = (k: string, ms: number) => {
    figures[k] = ms
    console.log(`recovery: ${k} ${ms} ms`)
    info.annotations.push({ type: 'figure', description: `${k}: ${ms} ms` })
  }
  // flowing: each decodes the other's pictures and hears the other, and
  // neither says it is mending its connection.
  const flowing = async (within = 30_000) => {
    await expect.poll(async () => (await framesOf(ben.page, String(ada0.id))).frames, { timeout: within }).toBeGreaterThan(3)
    await expect.poll(async () => (await framesOf(ada.page, String(ben0.id))).frames, { timeout: within }).toBeGreaterThan(3)
    await expect.poll(() => soundLevel(ben.page), { timeout: within }).toBeGreaterThan(0.01)
    await expect.poll(() => soundLevel(ada.page), { timeout: within }).toBeGreaterThan(0.01)
    await expect(adaCall.getByRole('status').filter({ hasText: /Reconnecting|Waiting for/ })).toHaveCount(0, { timeout: within })
    await expect(benCall().getByRole('status').filter({ hasText: /Reconnecting|Waiting for/ })).toHaveCount(0, { timeout: within })
  }
  // recovered times one trouble from its start until both sides flow
  // again, and checks the call is the same one, still going on.
  const callId = async () => ada.page.evaluate(() => (globalThis as unknown as { hearthCall?: { name: string } }).hearthCall?.name ?? '')
  // state says what each side's LiveKit room has, when a step fails.
  const state = (page: Page) => page.evaluate(() => {
    type Pub = { source: string; isMuted: boolean; track?: { mediaStreamTrack: MediaStreamTrack } }
    type R = { state: string; localParticipant: { trackPublications: Map<string, Pub> }; remoteParticipants: Map<string, { identity: string; trackPublications: Map<string, Pub> }> }
    const r = (globalThis as unknown as { hearthCall?: R }).hearthCall
    if (!r) return 'no room'
    const pubs = (m: Map<string, Pub>) => [...m.values()].map((p) => `${p.source}${p.isMuted ? ' muted' : ''}${p.track ? ' ' + p.track.mediaStreamTrack.readyState : ' no track'}`).join(', ')
    return `${r.state}; local: ${pubs(r.localParticipant.trackPublications)}; remote: ${[...r.remoteParticipants.values()].map((p) => `${p.identity} [${pubs(p.trackPublications)}]`).join(' ')}`
  })
  const recovered = async (k: string, trouble: () => Promise<void>) => {
    const before = await callId()
    const t0 = Date.now()
    await trouble()
    await flowing().catch(async (e) => {
      console.log(`after ${k}: Ada ${await state(ada.page)}`)
      console.log(`after ${k}: Ben ${await state(ben.page)}`)
      throw e
    })
    note(k, Date.now() - t0)
    expect(await callId(), `${k}: the same call`).toBe(before)
  }

  // Joining: Ada calls, Ben answers; timed from Answer to both seeing and
  // hearing each other.
  await ada.page.getByRole('button', { name: 'Video call' }).click()
  const ring = ben.page.getByRole('alertdialog', { name: `Video call from ${adaName}` })
  await expect(ring).toBeVisible({ timeout: 20_000 })
  const answered = Date.now()
  await ring.getByRole('button', { name: 'Answer' }).click()
  await flowing()
  note('join', Date.now() - answered)

  // LiveKit's client mending things itself.
  await recovered('signalling dropped', () => scenario(ada.page, 'signal-reconnect'))
  await recovered('ICE restart', () => scenario(ada.page, 'resume-reconnect'))
  await recovered('full reconnect', async () => {
    await scenario(ada.page, 'full-reconnect')
    await expect(adaCall.getByRole('status')).toHaveText('Reconnecting', { timeout: 5_000 })
    await shot(ada.page, info, 'r0-reconnecting')
  })
  // Media over TCP, as on a network that blocks UDP.
  await recovered('switched to TCP', () => scenario(ben.page, 'force-tcp'))
  expect(await mediaProtocol(ben.page)).toBe('tcp')
  // The server sending this side away: the call is joined again by the
  // page itself, with a new token, the same call.
  await recovered('server sent it away', () => scenario(ada.page, 'server-leave'))

  // The browser offline for a while (a train's tunnel, Wi-Fi to mobile):
  // Reconnecting shows, and the call comes back with the network.
  await recovered('offline 8 s', async () => {
    await ada.ctx.setOffline(true)
    await ada.page.waitForTimeout(8_000)
    await ada.ctx.setOffline(false)
  })

  // A reload in the middle of the call: the other side waits for them,
  // and the page comes back into the same call by itself.
  await recovered('reload', async () => {
    await ben.page.reload()
    await expect(adaCall.getByRole('status')).toHaveText(`Waiting for ${benName} to reconnect`, { timeout: 10_000 })
    await shot(ada.page, info, 'r1-waiting-for-reload')
    await expect(benCall()).toBeVisible({ timeout: 15_000 })
  })

  // The microphone's device goes (a headset pulled out): LiveKit takes
  // the default one, and Ben hears Ada again.
  await recovered('microphone device gone', () => endTrack(ada.page, 'microphone'))
  await expect(adaCall.getByRole('button', { name: 'Mute' })).toBeVisible()

  // Little bandwidth for Ben: speech still comes through.
  await scenario(ben.page, 'subscriber-bandwidth', 60_000)
  for (let i = 0; i < 5; i++) {
    expect(await soundLevel(ben.page), 'Ada heard on 60 kbit/s').toBeGreaterThan(0.01)
    await ben.page.waitForTimeout(1_000)
  }
  await shot(ben.page, info, 'r2-little-bandwidth')
  await scenario(ben.page, 'subscriber-bandwidth', 10_000_000)
  await flowing()

  // A shared screen (computers): through a reconnect that LiveKit gave up
  // on, then stopped from the browser's own bar.
  if (!phone) {
    await adaCall.getByRole('button', { name: 'Share screen' }).click()
    const screenTile = benCall().locator(`.call-tile[data-identity="${ada0.id}"][data-screen]`)
    await expect(screenTile).toBeVisible({ timeout: 15_000 })
    await recovered('server sent it away, sharing', () => scenario(ada.page, 'server-leave'))
    await expect(screenTile).toBeVisible({ timeout: 15_000 })
    await expect(adaCall.getByRole('button', { name: 'Stop sharing' })).toBeVisible()
    await shot(ben.page, info, 'r3-screen-after-reconnect')
    await endTrack(ada.page, 'screen_share')
    await expect(adaCall.getByRole('button', { name: 'Share screen' })).toBeVisible({ timeout: 10_000 })
    await expect(screenTile).toHaveCount(0, { timeout: 10_000 })
  }
  await shot(ada.page, info, 'r4-after-everything')
  console.log(`recovery figures: ${JSON.stringify(figures)}`)

  // Hanging up still ends it for both.
  await adaCall.getByRole('button', { name: 'Leave' }).click()
  await expect(benCall()).toHaveCount(0, { timeout: 10_000 })
  await ada.ctx.close()
  await ben.ctx.close()
})
