// Getting ready before a Talk meeting (screens/meet/Ready.tsx): opening
// the page never makes the browser ask for anything; a press shows the
// person's picture; the level bar hears the microphone; the speaker is
// tried; what is off stays off the next time; a refusal, a missing or a
// pulled out device is a sentence and joining still works; the devices
// are let go of. The page's answers are stood in for, but Chromium's
// camera needs a server with LiveKit (E2E_CALLS=1): without one Hearth
// forbids it on its pages (Permissions-Policy, camera=()), and these tests
// skip there. With it
// the picture also goes on into a real call without the camera opening
// again, and the call's own Devices are looked at.
// Chromium and Firefox have a stand-in camera and microphone; Safari's
// engine on Linux has none, so there the page makes them (safariDevices).
// Screenshots rd1-rd8.
import { expect, test as base, type Page } from '@playwright/test'
import { mdiPhoneOutline } from '@mdi/js'
import { chromeArgs, firefoxPrefs, framesOf } from './calls'
import { api, isPhone, makeUser, password, shot, shotThemes, unique, watchPolicy } from './helpers'

const test = base.extend<object, object>({
  launchOptions: [async ({ browserName }, use) => {
    // Without the calls' autoplay switch: the bar and the test sound must
    // work under the browser's own rules.
    await use(browserName === 'chromium' ? { args: chromeArgs.filter((a) => !a.startsWith('--autoplay')) }
      : browserName === 'firefox' ? { firefoxUserPrefs: { ...firefoxPrefs, 'media.autoplay.default': 1 } } : {})
  }, { scope: 'worker' }],
})

// needsCamera skips where Hearth forbids the camera and the browser obeys:
// Chromium. Firefox does not know the header, and for Safari's engine the
// page makes the camera itself.
const needsCamera = (browserName: string) =>
  test.skip(browserName === 'chromium' && !process.env.E2E_CALLS_PORT, 'E2E_CALLS=1: Hearth allows the camera only where calls are on')

type Media = { asked: MediaStreamConstraints[]; tracks: MediaStreamTrack[]; refuse: string; sinks: string[] }
const media = (page: Page) => page.evaluate(() => {
  const m = (window as unknown as { __media: Media }).__media
  return { asked: m.asked.length, live: m.tracks.filter((t) => t.readyState === 'live').map((t) => t.kind).sort(), sinks: m.sinks }
})
// watchMedia keeps every question the page asks the browser and every
// track it was given; refuse makes the next questions fail.
const watchMedia = (page: Page, refuse = '') => page.addInitScript((refuse) => {
  const m: Media = { asked: [], tracks: [], refuse, sinks: [] }
  ;(window as unknown as { __media: Media }).__media = m
  const sink = HTMLMediaElement.prototype.setSinkId
  if (sink) HTMLMediaElement.prototype.setSinkId = function (id) {
    m.sinks.push(id)
    return sink.call(this, id)
  }
  const md = navigator.mediaDevices
  if (!md?.getUserMedia) return
  const open = md.getUserMedia.bind(md)
  md.getUserMedia = async (c) => {
    m.asked.push(c ?? {})
    if (m.refuse) throw new DOMException('refused', m.refuse)
    const s = await open(c)
    m.tracks.push(...s.getTracks())
    return s
  }
}, refuse)

// safariDevices gives Safari's engine a moving picture and a tone of the
// page's own making, behind the same questions a real iPhone answers.
const safariDevices = (page: Page) => page.addInitScript(() => {
  const label = { audioinput: 'iPhone Microphone', videoinput: 'Front Camera' }
  let given = false
  const md = Object.assign(new EventTarget(), {
    async enumerateDevices() {
      return (['audioinput', 'videoinput'] as const).map((kind) => ({ kind, deviceId: given ? kind : '', groupId: '', label: given ? label[kind] : '' }))
    },
    async getUserMedia(c: MediaStreamConstraints) {
      const tracks: MediaStreamTrack[] = []
      if (c.audio) {
        const ctx = new AudioContext()
        const tone = ctx.createOscillator()
        const out = ctx.createMediaStreamDestination()
        tone.connect(out)
        tone.start()
        tracks.push(...out.stream.getAudioTracks())
      }
      if (c.video) {
        const canvas = document.createElement('canvas')
        canvas.width = 1280
        canvas.height = 720
        const g = canvas.getContext('2d')!
        let n = 0
        const draw = () => {
          g.fillStyle = '#3a6ea5'
          g.fillRect(0, 0, 1280, 720)
          g.fillStyle = '#f2d7b6'
          g.beginPath()
          g.arc(640 + 40 * Math.sin(n++ / 10), 330, 150, 0, 7)
          g.fill()
        }
        draw()
        setInterval(draw, 50)
        tracks.push(...canvas.captureStream(20).getVideoTracks())
      }
      given = true
      for (const t of tracks) t.getSettings = () => ({ deviceId: t.kind === 'audio' ? 'audioinput' : 'videoinput' })
      return new MediaStream(tracks)
    },
  })
  Object.defineProperty(navigator, 'mediaDevices', { configurable: true, value: md })
})

const link = '/meet/abcdefghijklmnopqrstuv'
// standIn answers for the server: a Talk meeting the person may knock at.
async function standIn(page: Page, view: object = {}) {
  await page.route((url) => url.pathname.startsWith('/api/v1/talk' + link), (route) => {
    if (route.request().method() === 'POST') return route.fulfill({ status: 409, json: { code: 'talk_meeting_lobby' } })
    return route.fulfill({ json: {
      title: 'Planning for the new year', startsAt: '2027-01-05T10:00:00Z', endsAt: '2027-01-05T11:00:00Z', organiser: 'Alex Morgan', me: 'Gail Guest',
      calls: true, door: false, ended: false, admits: false, organising: false, untilSet: false, lobby: 'ask', ...view,
    } })
  })
}
const on = (page: Page) => {
  const camera = page.getByRole('region', { name: 'Your camera' })
  const devices = page.getByRole('region', { name: 'Devices' })
  return {
    camera, devices, join: page.getByRole('button', { name: 'Join', exact: true }),
    level: devices.getByRole('meter', { name: 'Microphone level' }),
    press: (name: string) => camera.getByRole('button', { name, exact: true }).click(),
  }
}
// loudest is the highest the level bar reached in two seconds. Chromium's
// stand-in microphone beeps once a second: a look now and then can fall
// between the beeps every time.
const loudest = (page: Page) => page.evaluate(async () => {
  let top = 0
  for (const until = performance.now() + 2000; performance.now() < until; await new Promise((r) => setTimeout(r, 20))) {
    top = Math.max(top, Number(document.querySelector('.mic-level')?.getAttribute('aria-valuenow') ?? 0))
  }
  return top
})
// joinShows is the drawing on Join: a camera only while theirs is on.
const joinShows = async (page: Page, camera: boolean) => {
  const drawn = on(page).join.locator('svg path')
  if (camera) await expect(drawn).not.toHaveAttribute('d', mdiPhoneOutline)
  else await expect(drawn).toHaveAttribute('d', mdiPhoneOutline)
}
// moving is how many new frames the person's own picture drew in half a
// second. Not its time: that goes on while the picture stands still.
const moving = (page: Page) => page.evaluate(async () => {
  const v = document.querySelector<HTMLVideoElement>('.meet-preview video')
  if (!v) return 0
  let frames = 0
  const seen = () => {
    frames++
    v.requestVideoFrameCallback(seen)
  }
  v.requestVideoFrameCallback(seen)
  await new Promise((r) => setTimeout(r, 500))
  return Math.max(0, frames - 1)
})

test('ready: the person sees, hears and chooses before joining, and nothing is asked without a press', async ({ page, browserName }, info) => {
  needsCamera(browserName)
  const policy = watchPolicy(page)
  if (browserName === 'webkit') await safariDevices(page)
  await watchMedia(page)
  await standIn(page)
  await page.goto(link)
  const { camera, devices, join, level, press } = on(page)
  await expect(camera.getByRole('button', { name: 'Turn camera on' })).toBeVisible()
  await expect(join).toBeEnabled()
  await page.waitForTimeout(500)
  expect(await media(page)).toMatchObject({ asked: 0, live: [] })
  await joinShows(page, false)
  await shotThemes(page, info, 'rd1-before-leave')
  const place = await join.boundingBox()

  await press('Turn camera on')
  await expect.poll(() => moving(page)).toBeGreaterThan(0)
  expect(await media(page)).toMatchObject({ asked: 1, live: ['audio', 'video'] })
  // Firefox starts no sound where the computer has none (the test
  // machine): its bar is there and stays still.
  const hears = () => browserName === 'firefox' ? expect(level).toBeVisible()
    : expect.poll(() => loudest(page), { timeout: 10_000 }).toBeGreaterThan(20)
  await hears()
  await expect(devices.getByLabel('Microphone', { exact: true })).not.toHaveValue('')
  await expect(devices.getByLabel('Camera', { exact: true })).not.toHaveValue('')
  expect(await join.boundingBox(), 'Join stays where it was').toEqual(place)
  await expect(join).toBeInViewport({ ratio: 1 })
  await joinShows(page, true)
  await shotThemes(page, info, 'rd2-ready')

  // The speaker, where there is one to choose.
  if (browserName === 'chromium') {
    const speaker = devices.getByLabel('Speaker')
    const last = await speaker.locator('option').last().getAttribute('value')
    await speaker.selectOption(last)
    await devices.getByRole('button', { name: 'Test' }).click()
    await expect.poll(async () => (await media(page)).sinks).toEqual([last])
    await expect(devices.getByRole('button', { name: 'Test' })).toBeEnabled()
    await expect(devices.getByText('The speaker could not play')).toHaveCount(0)
  }
  // Another microphone, and it still hears.
  const mics = devices.getByLabel('Microphone', { exact: true }).locator('option')
  if (await mics.count() > 1) {
    const other = await mics.last().getAttribute('value')
    await devices.getByLabel('Microphone', { exact: true }).selectOption(other)
    await expect.poll(async () => (await media(page)).live).toEqual(['audio', 'video'])
    await expect(devices.getByLabel('Microphone', { exact: true })).toHaveValue(other!)
    await hears()
  }

  // Off is off: the device is let go of, and stays off the next time.
  await press('Mute')
  await expect(level).toHaveCount(0)
  await expect(devices.getByText('Microphone is off')).toBeVisible()
  expect((await media(page)).live).toEqual(['video'])
  await press('Turn camera off')
  expect((await media(page)).live).toEqual([])
  await expect(camera.getByText('Camera is off')).toBeVisible()
  await joinShows(page, false)
  await shot(page, info, 'rd3-off')
  if (browserName === 'chromium') await page.context().grantPermissions(['camera', 'microphone'])
  await page.reload()
  await expect(camera.getByRole('button', { name: 'Unmute' })).toBeVisible()
  await page.waitForTimeout(500)
  expect(await media(page)).toMatchObject({ asked: 0, live: [] })

  if (browserName === 'chromium') {
    // On, with leave already given: there on opening, by itself.
    await press('Unmute')
    await press('Turn camera on')
    await expect.poll(async () => (await media(page)).live).toEqual(['audio', 'video'])
    await page.reload()
    await expect.poll(() => moving(page)).toBeGreaterThan(0)
    await expect.poll(() => loudest(page), { message: 'heard without any press on the page', timeout: 10_000 }).toBeGreaterThan(20)
  } else {
    await press('Unmute')
    await press('Turn camera on')
    await expect.poll(async () => (await media(page)).live).toEqual(['audio', 'video'])
  }
  // Still there while waiting to be let in, and let go of with the page.
  await join.click()
  await expect(page.getByText('Waiting for someone to let you in')).toBeVisible()
  await expect.poll(() => moving(page)).toBeGreaterThan(0)
  await shotThemes(page, info, 'rd4-waiting')
  await page.getByRole('button', { name: 'Cancel' }).click()
  await page.evaluate(() => dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true })))
  expect((await media(page)).live).toEqual([])
  expect(policy).toEqual([])
})

test('ready: the picture moves every time the camera is turned on', async ({ page, browserName }) => {
  needsCamera(browserName)
  // Safari's engine left two in five standing until the picture was given
  // to the element again (Ready.tsx, showOn).
  test.setTimeout(90_000)
  if (browserName === 'webkit') await safariDevices(page)
  await standIn(page)
  await page.goto(link)
  const { press } = on(page)
  for (let i = 0; i < 6; i++) {
    await press('Turn camera on')
    await expect.poll(() => moving(page), { message: `time ${i + 1}` }).toBeGreaterThan(0)
    await press('Turn camera off')
  }
})

test('ready: refused, missing or pulled out is a sentence, and Join still works', async ({ page, browserName }, info) => {
  needsCamera(browserName)
  const policy = watchPolicy(page)
  if (browserName === 'webkit') await safariDevices(page)
  await watchMedia(page, 'NotAllowedError')
  await standIn(page)
  await page.goto(link)
  const { camera, devices, join, press } = on(page)
  await press('Turn camera on')
  await expect(camera.getByText('The browser blocks the camera. You can join without it.')).toBeVisible()
  await joinShows(page, false)
  await shotThemes(page, info, 'rd5-blocked')
  await join.click()
  await expect(page.getByText('Waiting for someone to let you in')).toBeVisible()
  await page.getByRole('button', { name: 'Cancel' }).click()

  const refuse = (name: string) => page.evaluate((name) => { (window as unknown as { __media: Media }).__media.refuse = name }, name)
  await refuse('NotFoundError')
  await press('Turn camera on')
  await expect(camera.getByText('No camera was found. You can join without one.')).toBeVisible()
  await expect(devices.getByText('No microphone was found. You can join and listen.')).toBeVisible()
  await expect(join).toBeEnabled()

  await refuse('')
  await press('Unmute')
  await press('Turn camera on')
  await expect.poll(async () => (await media(page)).live).toEqual(['audio', 'video'])
  // Firefox hands no made-up 'ended' to the page's listeners: pulling a
  // device out is not proven there.
  if (browserName === 'firefox') return
  await refuse('NotFoundError')
  await page.evaluate(() => {
    for (const t of (window as unknown as { __media: Media }).__media.tracks) {
      t.stop()
      t.dispatchEvent(new Event('ended'))
    }
  })
  await expect(camera.getByText('The camera was disconnected. You can join without it.')).toBeVisible()
  await expect(devices.getByText('The microphone was disconnected. You can join and listen.')).toBeVisible()
  await expect(join).toBeEnabled()
  await joinShows(page, false)
  await shot(page, info, 'rd6-disconnected')
  expect(policy).toEqual([])
})

test('ready: a meeting on another service shows none of it', async ({ page }) => {
  await watchMedia(page)
  await standIn(page, { provider: 'plugnmeet' })
  await page.goto(link)
  await expect(page.getByText('Joining as Gail Guest')).toBeVisible()
  await expect(on(page).camera).toHaveCount(0)
  await expect(on(page).devices).toHaveCount(0)
})

test('ready: the picture goes on into the call, and the camera is let go of after it', async ({ page, baseURL, browserName }, info) => {
  test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs meetings with a real LiveKit')
  test.skip(browserName !== 'chromium', 'the stand-in devices')
  const ada = unique(info, 'ready')
  await makeUser(baseURL!, ada)
  const a = await api(baseURL!, ada, password)
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id
  const day = new Date(Date.now() + 7 * 86_400_000).toISOString().slice(0, 10)
  const title = `Ready ${ada}`
  const ev = await a.call('POST', `/pim/calendars/${cal}/events`, { title, start: `${day}T10:00:00`, end: `${day}T11:00:00`, timeZone: 'UTC', talkMeeting: 'new' })
  await a.call('PUT', `/talk/meet/${ev.talkMeeting}/door`, { open: true })
  const policy = watchPolicy(page)
  await watchMedia(page)
  await page.context().grantPermissions(['camera', 'microphone'])
  await page.goto(`/meet/${ev.talkMeeting}`)
  await page.getByLabel('Your name').fill('Gail Guest')
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect.poll(() => moving(page)).toBeGreaterThan(0)
  const { camera, join } = on(page)
  const other = await page.context().newPage()
  await other.goto(`/meet/${ev.talkMeeting}`)
  // Another person watches: they come in with nothing on.
  await other.evaluate(() => localStorage.clear())
  await other.reload()
  await other.getByLabel('Your name').fill('Hal Host')
  await other.getByRole('button', { name: 'Continue' }).click()
  await expect.poll(() => moving(other)).toBeGreaterThan(0)
  await other.getByRole('button', { name: 'Turn camera off' }).click()
  await other.getByRole('button', { name: 'Join', exact: true }).click()
  const seen = other.getByRole('dialog', { name: `Call: ${title}` })
  await expect(seen.getByRole('button', { name: 'Turn camera on' })).toBeVisible({ timeout: 30_000 })
  await expect(seen.locator('.call-tile video')).toHaveCount(0)

  const before = await media(page)
  await join.click()
  const call = page.getByRole('dialog', { name: `Call: ${title}` })
  await expect(call.locator('.call-tile[data-identity] video')).toHaveCount(1, { timeout: 30_000 })
  // The same capture, not a second one.
  expect((await media(page)).asked).toBe(before.asked)
  expect((await media(page)).live).toEqual(['audio', 'video'])
  const gail = await page.evaluate(() => (globalThis as unknown as { hearthCall: { localParticipant: { identity: string } } }).hearthCall.localParticipant.identity)
  await expect.poll(async () => (await framesOf(other, gail)).frames, { timeout: 20_000 }).toBeGreaterThan(3)

  // In the call: the arrows' menus (a computer) and Devices, with the level.
  if (!isPhone(info)) {
    await shot(page, info, 'rd7-call')
    await call.getByRole('button', { name: 'Choose camera' }).click()
    const cameras = page.getByRole('menu', { name: 'Camera' })
    await expect(cameras.getByRole('menuitemradio').first()).toBeFocused()
    await page.keyboard.press('Escape')
    await expect(cameras).toHaveCount(0)
    await call.getByRole('button', { name: 'Choose microphone' }).click()
    await page.getByRole('menuitem', { name: 'Test microphone and speaker' }).click()
  } else {
    await expect(call.getByRole('button', { name: 'Choose camera' })).toHaveCount(0)
    await call.getByRole('button', { name: 'Devices' }).click()
  }
  const dialog = page.getByRole('dialog', { name: 'Devices' })
  await expect(dialog.getByLabel('Speaker')).toBeVisible()
  await dialog.getByRole('button', { name: 'Test' }).click()
  await expect.poll(() => loudest(page), { timeout: 10_000 }).toBeGreaterThan(20)
  await shotThemes(page, info, 'rd8-devices')
  await page.keyboard.press('Escape')

  // Off and on again in the call, then out: no light stays on, and the
  // page does not turn it on by itself.
  await call.getByRole('button', { name: 'Turn camera off' }).click()
  await expect.poll(async () => (await media(page)).live).toEqual(['audio'])
  await call.getByRole('button', { name: 'Turn camera on' }).click()
  await expect.poll(async () => (await media(page)).live).toEqual(['audio', 'video'])
  await call.getByRole('button', { name: 'Leave' }).click()
  await expect(call).toHaveCount(0)
  await page.getByRole('button', { name: 'Join again' }).click()
  await expect(camera.getByRole('button', { name: 'Turn camera on' })).toBeVisible()
  await page.waitForTimeout(500)
  expect((await media(page)).live).toEqual([])
  await other.close()
  await a.dispose()
  expect(policy).toEqual([])
})
