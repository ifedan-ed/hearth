// The background behind a person's camera (screens/talk/call/background):
// blurred, one of Hearth's rooms, or their own picture. Before a meeting in
// Chromium and Firefox with their stand-in cameras, and in a call with a
// real LiveKit (E2E_CALLS=1). What matters: while a background is chosen
// no bare camera track is ever handed to the network. Every way a track
// reaches WebRTC is watched (__out) through joining, the camera off and
// on, another camera, a connection lost, a reload, and the drawing failing,
// where the camera goes off and it is said. Its files come from Hearth,
// only once a background is chosen, and the page's policy refuses nothing.
// Choosing it in the call: in the camera's menu, on a phone in Devices.
// Screenshots bg1-bg7.
import { expect, test as base, type Browser, type Page } from '@playwright/test'
import { chromeArgs, firefoxPrefs, framesOf } from './calls'
import { api, isPhone, makeUser, password, shot, shotThemes, unique, watchPolicy } from './helpers'

const test = base.extend<object, object>({
  launchOptions: [async ({ browserName }, use) => {
    await use(browserName === 'firefox' ? { firefoxUserPrefs: firefoxPrefs }
      : { args: chromeArgs.map((a) => (a === '--use-fake-device-for-media-stream' ? a + '=device-count=2' : a)) })
  }, { scope: 'worker' }],
})
test.beforeEach(({ browserName }) => {
  test.skip(browserName === 'chromium' && !process.env.E2E_CALLS_PORT, 'E2E_CALLS=1: Hearth allows the camera only where calls are on')
})

type Out = { cameras: string[]; sent: string[] }
// watchOut keeps each camera track the page got and each video track it
// gave to WebRTC.
const watchOut = (page: Page) => page.addInitScript(() => {
  const out: Out = { cameras: [], sent: [] }
  ;(window as unknown as { __out: Out }).__out = out
  const md = navigator.mediaDevices
  const open = md.getUserMedia.bind(md)
  md.getUserMedia = async (c) => {
    const s = await open(c)
    out.cameras.push(...s.getVideoTracks().map((t) => t.id))
    return s
  }
  const note = (t: unknown) => { if (t instanceof MediaStreamTrack && t.kind === 'video') out.sent.push(t.id) }
  const P = RTCPeerConnection.prototype, S = RTCRtpSender.prototype
  const { addTrack, addTransceiver } = P, { replaceTrack } = S
  P.addTrack = function (t, ...r) { note(t); return addTrack.call(this, t, ...r) }
  P.addTransceiver = function (t, ...r) { note(t); return addTransceiver.call(this, t, ...r) }
  S.replaceTrack = function (t) { note(t); return replaceTrack.call(this, t) }
})
// bare: camera tracks sent as they were captured.
const bare = (page: Page) => page.evaluate(() => {
  const { cameras, sent } = (window as unknown as { __out: Out }).__out
  return sent.filter((id) => cameras.includes(id))
})
const camerasOpened = (page: Page) => page.evaluate(() => (window as unknown as { __out: Out }).__out.cameras.length)

const background = (page: Page, name: string) => page.getByRole('group', { name: 'Background' }).getByRole('radio', { name, exact: true })
const choose = (page: Page, name: string) => background(page, name).check()
// moving is how many frames the person's own picture drew in a second.
const moving = (page: Page) => page.evaluate(async () => {
  const v = document.querySelector<HTMLVideoElement>('.meet-preview video')
  if (!v) return 0
  let frames = 0
  const seen = () => {
    frames++
    v.requestVideoFrameCallback(seen)
  }
  v.requestVideoFrameCallback(seen)
  await new Promise((r) => setTimeout(r, 1000))
  return frames
})
// corner is the colour of the picture's upper left corner, where nobody is.
const corner = (page: Page) => page.evaluate(() => {
  const v = document.querySelector<HTMLVideoElement>('.meet-preview video')
  if (!v?.videoWidth) return [0, 0, 0]
  const g = Object.assign(document.createElement('canvas'), { width: 32, height: 18 }).getContext('2d')!
  g.drawImage(v, 0, 0, 32, 18)
  return [...g.getImageData(1, 1, 1, 1).data.slice(0, 3)]
})

// meeting is one whose door is open.
async function meeting(baseURL: string, who: string) {
  await makeUser(baseURL, who)
  const a = await api(baseURL, who, password)
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  const day = new Date(Date.now() + 7 * 86_400_000).toISOString().slice(0, 10)
  const title = `Background ${who}`
  const ev = await a.call('POST', `/pim/calendars/${cal}/events`, { title, start: `${day}T10:00:00`, end: `${day}T11:00:00`, timeZone: 'UTC', talkMeeting: 'new' })
  await a.call('PUT', `/talk/meet/${ev.talkMeeting}/door`, { open: true })
  await a.dispose()
  return { title, enter: async (page: Page, name: string, browserName: string) => {
    if (browserName === 'chromium') await page.context().grantPermissions(['camera', 'microphone'])
    await page.goto(`/meet/${ev.talkMeeting}`)
    await page.getByLabel('Your name').fill(name)
    await page.getByRole('button', { name: 'Continue' }).click()
    // Firefox has no leave to read here: a press opens the camera.
    const on = page.getByRole('button', { name: 'Turn camera on' })
    await expect(on.or(page.getByRole('button', { name: 'Turn camera off' }))).toBeVisible()
    await page.waitForTimeout(1000)
    if (await on.isVisible()) await on.click()
  } }
}

test('before a meeting: every background, the person\'s own picture, and the camera let go of', async ({ page, baseURL, browserName }, info) => {
  const { enter } = await meeting(baseURL!, unique(info, 'bg'))
  const policy = watchPolicy(page)
  await watchOut(page)
  const asked: string[] = []
  page.on('request', (r) => { if (/^https?:/.test(r.url())) asked.push(r.url()) })
  await enter(page, 'Gail Guest', browserName)
  await expect.poll(() => moving(page)).toBeGreaterThan(3)
  const parts = () => asked.filter((u) => /tflite/.test(u))
  expect(parts(), 'nothing of it before it is wanted').toEqual([])

  await choose(page, 'Blur')
  await expect.poll(() => moving(page), { timeout: 20_000 }).toBeGreaterThan(3)
  expect(parts()).toHaveLength(2)
  await shotThemes(page, info, 'bg1-blur')
  // The study's wall is a pale grey-green, the hills' sky blue.
  await choose(page, 'Study')
  await expect.poll(async () => Math.min(...await corner(page))).toBeGreaterThan(190)
  await choose(page, 'Hills')
  await expect.poll(async () => { const [r, , b] = await corner(page); return b - r }).toBeGreaterThan(50)
  await shot(page, info, 'bg2-hills')

  const red = await page.evaluate(() => {
    const c = Object.assign(document.createElement('canvas'), { width: 300, height: 900 })
    const g = c.getContext('2d')!
    g.fillStyle = '#d01020'
    g.fillRect(0, 0, 300, 900)
    return c.toDataURL('image/png').split(',')[1]
  })
  await page.getByLabel('Background picture').setInputFiles({ name: 'red.png', mimeType: 'image/png', buffer: Buffer.from(red, 'base64') })
  await expect(background(page, 'Your picture')).toBeChecked()
  await expect.poll(async () => { const [r, g] = await corner(page); return r - g }).toBeGreaterThan(120)
  await page.getByLabel('Background picture').setInputFiles({ name: 'no.png', mimeType: 'image/png', buffer: Buffer.from('not a picture') })
  await expect(page.getByText('The picture could not be used.')).toBeVisible()

  // Kept for the next time, and drawn from the first picture on.
  await page.reload()
  const on = page.getByRole('button', { name: 'Turn camera on' })
  await page.waitForTimeout(1000)
  if (await on.isVisible()) await on.click()
  await expect(background(page, 'Your picture')).toBeChecked()
  await expect.poll(async () => { const [r, g] = await corner(page); return r - g }, { timeout: 20_000 }).toBeGreaterThan(120)
  await page.getByRole('button', { name: 'Remove picture' }).click()
  await expect(background(page, 'None')).toBeChecked()
  await expect(background(page, 'Your picture')).toHaveCount(0)
  await expect.poll(() => moving(page)).toBeGreaterThan(3)

  // It cannot start: no picture, and it is said.
  await page.reload()
  await page.route(/tflite/, (r) => r.abort())
  await page.waitForTimeout(1000)
  if (await on.isVisible()) await on.click()
  await expect.poll(() => moving(page)).toBeGreaterThan(3)
  await choose(page, 'Blur')
  await expect(page.getByText('The background could not start, so the camera is off.')).toBeVisible({ timeout: 20_000 })
  await expect(on).toBeVisible()
  await expect(page.locator('.meet-preview video')).toHaveCount(0)
  await shot(page, info, 'bg3-failed')
  const origin = new URL(baseURL!).origin
  expect(asked.filter((u) => new URL(u).origin !== origin)).toEqual([])
  expect(policy).toEqual([])
})

// watching is someone else in the meeting's call.
async function watching(browser: Browser, baseURL: string, m: Awaited<ReturnType<typeof meeting>>, browserName: string) {
  const ctx = await browser.newContext({ baseURL })
  const page = await ctx.newPage()
  await m.enter(page, 'Hal Host', browserName)
  await page.getByRole('button', { name: 'Turn camera off' }).click()
  await page.getByRole('button', { name: 'Join', exact: true }).click()
  await expect(page.getByRole('dialog', { name: `Call: ${m.title}` }).getByRole('button', { name: 'Leave' })).toBeVisible({ timeout: 30_000 })
  return { ctx, page }
}
const me = (page: Page) => page.evaluate(() => (globalThis as unknown as { hearthCall?: { localParticipant: { identity: string } } }).hearthCall?.localParticipant.identity ?? '')

test('in a call: no bare picture leaves, whatever happens to the camera or the call', async ({ page, browser, baseURL, browserName }, info) => {
  test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs the calls (a real LiveKit)')
  test.setTimeout(240_000)
  const m = await meeting(baseURL!, unique(info, 'bgcall'))
  const { ctx, page: watcher } = await watching(browser, baseURL!, m, browserName)
  const policy = watchPolicy(page)
  await watchOut(page)
  await m.enter(page, 'Gail Guest', browserName)
  await choose(page, 'Blur')
  await expect.poll(() => moving(page), { timeout: 20_000 }).toBeGreaterThan(3)

  const seen = async (why: string) => {
    await expect.poll(async () => (await framesOf(watcher, await me(page))).frames, { timeout: 40_000, message: why }).toBeGreaterThan(3)
    expect(await bare(page), why).toEqual([])
  }
  await page.getByRole('button', { name: 'Join', exact: true }).click()
  const call = page.getByRole('dialog', { name: `Call: ${m.title}` })
  await expect(call.getByRole('button', { name: 'Turn camera off' })).toBeVisible({ timeout: 30_000 })
  await seen('joining')
  await shot(page, info, 'bg4-call')

  await call.getByRole('button', { name: 'Turn camera off' }).click()
  await page.waitForTimeout(1000)
  await call.getByRole('button', { name: 'Turn camera on' }).click()
  await seen('the camera off and on')

  const before = await camerasOpened(page)
  await page.evaluate(async () => {
    const room = (globalThis as unknown as { hearthCall: { switchActiveDevice(k: string, id: string): Promise<unknown>; getActiveDevice(k: string): string } }).hearthCall
    const all = (await navigator.mediaDevices.enumerateDevices()).filter((d) => d.kind === 'videoinput')
    await room.switchActiveDevice('videoinput', (all.find((d) => d.deviceId !== room.getActiveDevice('videoinput')) ?? all[0]).deviceId)
  })
  // Firefox has one stand-in camera, which is not opened again.
  if (browserName === 'chromium') expect(await camerasOpened(page)).toBeGreaterThan(before)
  await seen('another camera')

  await page.evaluate(() => (globalThis as unknown as { hearthCall: { simulateScenario(s: string): Promise<void> } }).hearthCall.simulateScenario('server-leave'))
  await page.waitForTimeout(3000)
  await seen('a connection lost')

  await page.reload()
  await expect(call.getByRole('button', { name: 'Turn camera off' })).toBeVisible({ timeout: 40_000 })
  await seen('a reload')

  // It cannot start again: no picture, and it is said; nor does another
  // press send the camera bare.
  await page.route(/tflite/, (r) => r.abort())
  await call.getByRole('button', { name: 'Turn camera off' }).click()
  await page.waitForTimeout(500)
  for (const press of ['the first', 'the second']) {
    await call.getByRole('button', { name: 'Turn camera on' }).click()
    await expect(page.getByText('The background could not start, so the camera is off.').last()).toBeVisible({ timeout: 40_000 })
    await expect(call.getByRole('button', { name: 'Turn camera on' })).toBeVisible()
    expect(await bare(page), press).toEqual([])
    if (press === 'the first') await page.waitForTimeout(9000)
  }
  await expect(watcher.locator(`.call-tile[data-identity="${await me(page)}"] video`)).toHaveCount(0)
  await shot(page, info, 'bg5-failed')
  // And with it, the camera is there again.
  await page.unroute(/tflite/)
  await call.getByRole('button', { name: 'Turn camera on' }).click()
  await seen('it works again')
  await ctx.close()
  expect(policy).toEqual([])
})

test('choosing it in the call: in the camera\'s menu, on a phone in Devices', async ({ page, browser, baseURL, browserName }, info) => {
  test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs the calls (a real LiveKit)')
  test.setTimeout(120_000)
  const m = await meeting(baseURL!, unique(info, 'bgpick'))
  const { ctx, page: watcher } = await watching(browser, baseURL!, m, browserName)
  const policy = watchPolicy(page)
  await watchOut(page)
  await m.enter(page, 'Gail Guest', browserName)
  await page.getByRole('button', { name: 'Join', exact: true }).click()
  const call = page.getByRole('dialog', { name: `Call: ${m.title}` })
  await expect(call.getByRole('button', { name: 'Turn camera off' })).toBeVisible({ timeout: 30_000 })
  const arrives = (why: string) => expect.poll(async () => (await framesOf(watcher, await me(page))).frames, { timeout: 40_000, message: why }).toBeGreaterThan(3)
  await arrives('none')
  await page.evaluate(() => { (window as unknown as { __out: Out }).__out.sent = [] })

  const phone = isPhone(info)
  await page.getByRole('button', { name: phone ? 'Devices' : 'Choose camera' }).click()
  const entry = (name: string) => page.getByRole('group', { name: 'Background' }).getByRole(phone ? 'radio' : 'menuitemradio', { name, exact: true })
  const pick = async (name: string) => {
    await (phone ? entry(name).check() : entry(name).click())
    await expect(entry(name)).toBeChecked()
  }
  await expect(entry('None')).toBeChecked()
  await pick('Blur')
  await page.waitForTimeout(2000)
  await arrives('blur')
  await shotThemes(page, info, 'bg6-menu')
  await pick('Hills')
  await page.waitForTimeout(1000)
  await arrives('hills')
  await shot(watcher, info, 'bg7-seen')
  expect(await bare(page)).toEqual([])
  await pick('None')
  await page.waitForTimeout(1000)
  await arrives('none again')
  await ctx.close()
  expect(policy).toEqual([])
})
