// A call recorded for real (recorder.config.ts: LiveKit with its recorder
// in a container, as deployed): in a Standard group's call and in a
// meeting's. The host has Record and the others do not, everyone sees that
// it is recorded, it goes on when the one who began it leaves and ends
// with the call, and the video lands in Files under Recordings, in the
// chat and on the meeting's page. The video itself is looked at: length,
// a moving picture and sound (ffprobe, ffmpeg); in the meeting a screen is
// shared too. Its cost is printed as a RECORDER line. Screenshots tr0-tr6.
import { execFileSync } from 'node:child_process'
import { mkdirSync, writeFileSync } from 'node:fs'
import { chromium, expect, request, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { chromeArgs, openTalk, person } from './calls'
import { api, isPhone, makeUser, password, shot, unique } from './helpers'

test.skip(!process.env.E2E_RECORDER_PORT, 'recorder.config.ts runs it with a real recorder')
test.use({ actionTimeout: 30_000 })

let chrome: Browser
test.beforeAll(async () => {
  chrome = await chromium.launch({ args: chromeArgs })
})
test.afterAll(async () => {
  await chrome?.close()
})

const recorded = (page: Page) => page.getByRole('status').filter({ hasText: /^Recording$/ })
const run = (cmd: string, ...args: string[]) => execFileSync(cmd, args, { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] })

// cost says what the recorder's container takes while it records.
function cost(what: string) {
  const seen = Array.from({ length: 5 }, () => run('docker', 'stats', '--no-stream', '--format', '{{.CPUPerc}} {{.MemUsage}}', `hearth-e2e-recorder-${process.env.E2E_RECORDER_PORT}`).trim())
  console.log('RECORDER', what, seen.join(' | '))
}

// watch checks a recording a person can open: it plays for at least so
// long, its picture is not still and it is not silent. A frame of it is
// kept beside the screenshots.
async function watch(baseURL: string, login: string, path: string, seconds: number, info: TestInfo, name: string) {
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  await ctx.post('/api/v1/auth/signin', { data: { login, password } })
  const got = await ctx.get(`/api/v1/files/content?path=${encodeURIComponent(path)}`)
  expect(got.status()).toBe(200)
  const file = info.outputPath(name + '.mp4')
  writeFileSync(file, await got.body())
  await ctx.dispose()
  const probe = JSON.parse(run('ffprobe', '-v', 'error', '-show_format', '-show_streams', '-of', 'json', file)) as
    { format: { duration: string; size: string }; streams: { codec_type: string; codec_name: string; width?: number; height?: number; avg_frame_rate: string }[] }
  console.log('RECORDER', name, probe.format.duration, 's', probe.format.size, 'bytes', probe.streams.map((s) => `${s.codec_type} ${s.codec_name} ${s.width ?? ''}x${s.height ?? ''} ${s.avg_frame_rate}`).join(', '))
  expect(Number(probe.format.duration)).toBeGreaterThan(seconds)
  expect(probe.streams.map((s) => s.codec_type).sort()).toEqual(['audio', 'video'])
  // Frames that differ from the one before, over the whole video, and its
  // loudest moment.
  const log = execFileSync('sh', ['-c', 'ffmpeg -hide_banner -i "$1" -vf "select=\'gt(scene,0.0005)\',metadata=print" -af volumedetect -f null - 2>&1', 'sh', file], { encoding: 'utf8', maxBuffer: 1 << 28 })
  expect((log.match(/scene_score/g) ?? []).length).toBeGreaterThan(seconds)
  expect(Number(/max_volume: (-?[\d.]+) dB/.exec(log)?.[1] ?? -91)).toBeGreaterThan(-40)
  const dir = `screenshots/${info.project.name}`
  mkdirSync(dir, { recursive: true })
  for (const at of [3, Math.floor(Number(probe.format.duration)) - 4]) run('ffmpeg', '-v', 'error', '-y', '-ss', String(at), '-i', file, '-frames:v', '1', `${dir}/${name}-at-${at}.png`)
}

// shareText stands in for the screen picker: a page of text as somebody
// would share it, with a line that changes.
function shareText() {
  if (!navigator.mediaDevices) return
  navigator.mediaDevices.getDisplayMedia = async () => {
    const canvas = document.createElement('canvas')
    canvas.width = 1920
    canvas.height = 1080
    const g = canvas.getContext('2d')!
    let n = 0
    const draw = () => {
      g.fillStyle = 'white'
      g.fillRect(0, 0, 1920, 1080)
      g.fillStyle = 'black'
      g.font = '24px sans-serif'
      for (let i = 0; i < 30; i++) g.fillText(`Line ${i + 1}: the quick brown fox jumps over the lazy dog, 0123456789`, 60, 60 + i * 34)
      g.fillText(`Shared for ${++n}`, 1500, 60)
    }
    draw()
    setInterval(draw, 200)
    return canvas.captureStream(10)
  }
}

// saved waits for the minute job to put so many recordings in Files, and
// gives the name of the longest.
async function saved(a: Awaited<ReturnType<typeof api>>, n = 1) {
  let files: { name: string; size: number }[] = []
  await expect.poll(async () => {
    files = await a.call('GET', '/files/list?path=/Recordings').then((r) => r.children, () => [])
    return files.length
  }, { timeout: 150_000, intervals: [3000] }).toBe(n)
  return files.sort((x, y) => y.size - x.size)[0].name
}

test('a Standard group\'s call is recorded into its owner\'s Files and linked in the chat', async ({ baseURL }, info) => {
  test.setTimeout(420_000)
  const tag = unique(info, 'tr')
  const [ada, ben, cleo] = [`ada${tag}`, `ben${tag}`, `cleo${tag}`]
  await makeUser(baseURL!, ada, { displayName: `Ada ${tag}` })
  await makeUser(baseURL!, ben, { displayName: `Ben ${tag}` })
  await makeUser(baseURL!, cleo, { displayName: `Cleo ${tag}` })
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const a = await person(chrome, baseURL!, ada, use)
  const b = await person(chrome, baseURL!, ben, use)
  await openTalk(a.page)
  await openTalk(b.page)
  const group = `Clinic ${tag}`
  await a.page.getByRole('button', { name: 'New', exact: true }).first().click()
  await a.page.getByRole('menuitem', { name: 'New chat' }).click()
  const dlg = a.page.getByRole('dialog', { name: 'New chat' })
  for (const l of [ben, cleo]) {
    await dlg.getByLabel('Find people').fill(l)
    await dlg.getByRole('option').first().getByRole('button').click()
  }
  await dlg.getByLabel('Group name').fill(group)
  await dlg.getByRole('tab', { name: 'Standard' }).click()
  await dlg.getByRole('button', { name: 'Start' }).click()
  await b.page.getByRole('list', { name: 'Chats' }).getByText(group).click()
  await a.page.getByRole('button', { name: 'Video call' }).click()
  await b.page.getByRole('alertdialog', { name: `Video call from ${group}` }).getByRole('button', { name: 'Answer' }).click()
  const call = (p: Page) => p.getByRole('dialog', { name: `Call: ${group}` })
  await expect(call(a.page).locator('.call-tile[data-identity]')).toHaveCount(2, { timeout: 30_000 })

  // The owner has the control, the other does not.
  const record = call(a.page).getByRole('button', { name: 'Record', exact: true })
  await expect(record).toBeVisible()
  // The server holds a Standard chat's key: encrypted, not end to end.
  const lock = (p: Page) => call(p).getByLabel('Encrypted', { exact: true })
  for (const p of [a.page, b.page]) await expect(lock(p)).toBeVisible({ timeout: 30_000 })
  await shot(a.page, info, 'tr0-record')
  await record.click()
  for (const p of [a.page, b.page]) await expect(recorded(p)).toBeVisible({ timeout: 45_000 })
  for (const p of [a.page, b.page]) await expect(call(p).locator('.call-lock')).toHaveCount(0)
  await expect(call(b.page).getByRole('button', { name: /^(Record|Stop recording)$/ })).toHaveCount(0)
  await expect(call(a.page).getByRole('button', { name: 'Stop recording' })).toBeEnabled()
  await shot(a.page, info, 'tr1-recording-host')
  await shot(b.page, info, 'tr2-recording-other')
  // Stopped after a while, the lock is back; recorded again, it goes.
  await a.page.waitForTimeout(6_000)
  await call(a.page).getByRole('button', { name: 'Stop recording' }).click()
  for (const p of [a.page, b.page]) await expect(lock(p)).toBeVisible({ timeout: 45_000 })
  await shot(b.page, info, 'tr2-stopped')
  await record.click()
  for (const p of [a.page, b.page]) await expect(recorded(p)).toBeVisible({ timeout: 45_000 })
  for (const p of [a.page, b.page]) await expect(call(p).locator('.call-lock')).toHaveCount(0)
  cost('call of two')

  // It goes on when the owner leaves (and the call has a new key), and
  // ends with the call.
  await call(a.page).getByRole('button', { name: 'Leave' }).click()
  await expect(call(a.page)).toBeHidden()
  await b.page.waitForTimeout(10_000)
  await expect(recorded(b.page)).toBeVisible()
  await call(b.page).getByRole('button', { name: 'Leave' }).click()

  const files = await api(baseURL!, ada, password)
  const name = await saved(files, 2)
  await files.dispose()
  expect(name).toContain(group)
  await watch(baseURL!, ada, `/Recordings/${name}`, 15, info, 'tr-chat')
  // The chat says who began it; the other opens it from the message.
  await expect(b.page.locator('.talk-msg').getByText(`Ada ${tag} started recording the call`)).toHaveCount(2)
  const card = b.page.getByRole('button', { name: new RegExp(name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')) })
  await expect(card).toBeVisible({ timeout: 20_000 })
  await shot(b.page, info, 'tr3-in-chat')
  await card.click()
  await expect(b.page.locator('video')).toBeVisible({ timeout: 20_000 })
  await shot(b.page, info, 'tr4-opened')
  await a.ctx.close()
  await b.ctx.close()
})

test('a meeting is recorded for its organiser and shown on its page', async ({ baseURL }, info) => {
  test.setTimeout(420_000)
  const ada = unique(info, 'trm')
  await makeUser(baseURL!, ada, { displayName: 'Ada Organiser', email: `${ada}@example.org` })
  const own = await api(baseURL!, ada, password)
  const cal = (await own.call('GET', '/pim/collections?kind=calendar')).collections[0].id as number
  const start = new Date(Date.now() + 3_600_000).toISOString().slice(0, 17) + '00'
  const end = new Date(Date.now() + 7_200_000).toISOString().slice(0, 17) + '00'
  const title = `Planning ${ada}`
  const made = await own.call('POST', `/pim/calendars/${cal}/events`, { title, start, end, timeZone: 'UTC', talkMeeting: 'new' })
  const ev = await own.call('GET', `/pim/calendars/${cal}/events/${encodeURIComponent(made.uri)}`)
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const a = await person(chrome, baseURL!, ada, use)
  await a.ctx.addInitScript(shareText)
  const { defaultBrowserType: _, ...opts } = use as { defaultBrowserType?: string }
  const guestCtx = await chrome.newContext({ ...opts, baseURL })
  const guest = await guestCtx.newPage()
  const url = `/meet/${ev.talkMeeting}`
  await guest.goto(url)
  await expect(guest.getByText('This meeting may be recorded')).toBeVisible()
  await shot(guest, info, 'tr5-join')
  await a.page.goto(url)
  await a.page.getByRole('button', { name: /^(Start|Join)$/ }).click()
  const call = (p: Page) => p.getByRole('dialog', { name: `Call: ${title}` })
  await expect(call(a.page).getByRole('toolbar', { name: 'Call controls' })).toBeVisible({ timeout: 30_000 })
  await guest.getByLabel('Your name').fill('Gail Guest')
  await guest.getByRole('button', { name: 'Continue' }).click()
  await guest.getByRole('button', { name: 'Join', exact: true }).click()
  await a.page.getByRole('button', { name: 'Let Gail Guest in' }).click()
  await expect(call(a.page).locator('.call-tile[data-identity]')).toHaveCount(2, { timeout: 30_000 })
  await call(a.page).getByRole('button', { name: 'Record', exact: true }).click()
  for (const p of [a.page, guest]) await expect(recorded(p)).toBeVisible({ timeout: 45_000 })
  await expect(call(guest).getByRole('button', { name: /^(Record|Stop recording)$/ })).toHaveCount(0)
  // The meeting's own chat says who began it, to the others too.
  await call(guest).getByRole('button', { name: /^Chat/ }).click()
  await expect(guest.getByRole('complementary', { name: 'Meeting chat' }).getByText('Ada Organiser started recording the call')).toBeVisible()
  await shot(guest, info, 'tr5-meeting-chat')
  await a.page.waitForTimeout(6_000)
  // A shared screen takes the picture (phones cannot share one).
  if (!isPhone(info)) await call(a.page).getByRole('button', { name: 'Share screen' }).click()
  await a.page.waitForTimeout(12_000)
  // Stopped by the host while the call goes on.
  await call(a.page).getByRole('button', { name: 'Stop recording' }).click()
  for (const p of [a.page, guest]) await expect(recorded(p)).toBeHidden({ timeout: 45_000 })
  await expect(call(a.page).getByRole('button', { name: 'Record', exact: true })).toBeEnabled()
  const name = await saved(own)
  await own.dispose()
  expect(name).toContain(title)
  await watch(baseURL!, ada, `/Recordings/${name}`, 8, info, 'tr-meeting')
  await call(a.page).getByRole('button', { name: 'Leave' }).click()
  await a.page.goto(url)
  await expect(a.page.getByRole('switch', { name: 'Allow recording' })).toHaveCount(0)
  await expect(a.page.getByRole('region', { name: 'Recordings' }).getByRole('link', { name })).toBeVisible()
  await shot(a.page, info, 'tr6-meeting-page')
  await a.ctx.close()
  await guestCtx.close()
})
