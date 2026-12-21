// Hearth Talk's live check, the web's side: calls and messages with the
// phone apps on a running Hearth. The apps run on their own machines
// (hearth-native: LiveTalkMatrix on an Android emulator, TalkLiveTests on
// an iPhone simulator); every client follows one plan (hearth-native's
// ci/talk-live/plan.py, TALKQ_PLAN in run.env) and they meet on its clock:
// each waits for the plan's T0 and does its own steps at their times.
//
// This spec plays the plan's "web" (GOLIVE_B, "Callq Ben") and "web2"
// (GOLIVE_D, "Callq Dee", the third of a group call), two pages of one
// Chromium with the stand-in camera and microphone. "web" makes the group
// chat (Encrypted) once the others can be found; the apps make their
// direct chats with it. While a call lasts, each page is sampled every
// second (callq.ts: the status line, the others' sound and pictures, the
// path); each scenario ends in one "callq {...}" JSON line per page with
// its events and times (ci/talk-live/report.py in hearth-native joins
// them with the apps'). A step that fails is recorded and the scenario
// goes on; the test fails at the end naming every failed step.
//
// Run: scripts/golive-dell.sh https://HOST accounts.env talk-matrix.spec.ts --project desktop
// with GOLIVE_B, GOLIVE_D, GOLIVE_PASSWORD and TALKQ_PLAN in the accounts'
// file (without TALKQ_PLAN the test is skipped).
import { chromium, expect, test, type Browser, type Page } from '@playwright/test'
import { signIn, signedIn } from '../e2e/helpers'
import { sample, summary } from './callq'

type Step = { at: number; who: string; do: string; chat?: string; video?: boolean; text?: string; quote?: string; to?: string; preview?: boolean; unread?: boolean }
type Scenario = { id: string; at: number; len: number; steps: Step[] }
type Plan = { t0: number; names: Record<string, string>; group: string; chats: { by: string; with: string[]; name?: string }[]; scenarios: Scenario[]; end: number }

const PW = process.env.GOLIVE_PASSWORD!
const plan: Plan | null = process.env.TALKQ_PLAN ? JSON.parse(process.env.TALKQ_PLAN) : null

test.skip(({ browserName }) => browserName !== 'chromium', 'the calls run in a browser of their own; the desktop project only')
test.skip(!plan, 'only with a plan (TALKQ_PLAN), beside the apps')

const chromeArgs = [
  '--use-fake-ui-for-media-stream', '--use-fake-device-for-media-stream', '--autoplay-policy=no-user-gesture-required',
  // Share screen picks the whole screen without a picker.
  '--auto-select-desktop-capture-source=Entire screen',
]

const sleep = (ms: number) => new Promise((r) => setTimeout(r, Math.max(0, ms)))
const title = (chat: string) => (chat === 'group' ? plan!.group : plan!.names[chat])

// Runs in the page. A local lock alone can appear before anyone joins.
function connected(names: string[]) {
  const room = (window as unknown as { hearthCall?: {
    state: string; remoteParticipants: Map<string, { name: string }>
  } }).hearthCall
  const dialog = document.querySelector('.call-full')
  if (!dialog?.querySelector('.call-lock') || room?.state !== 'connected') return false
  if (/Connecting|Reconnecting|Calling|Waiting for|Call ended/i.test(dialog.querySelector('.call-status')?.textContent ?? '')) return false
  const here = [...room.remoteParticipants.values()].map((p) => p.name).sort()
  return here.length === names.length && names.every((name, i) => here[i] === name)
}

// Two consecutive increases on one live microphone stream. The phone
// emulator is silent, so audio energy alone cannot establish transport.
function audioProgress(rows: Record<string, any>[], after: number, before: number) {
  const span = rows.filter((r) => r.t >= after && r.t < before)
  for (let i = 2; i < span.length; i++) {
    const [a, b, c] = span.slice(i - 2, i + 1)
    if (a.audioStream && a.audioStream === b.audioStream && b.audioStream === c.audioStream &&
        a.audioBytes < b.audioBytes && b.audioBytes < c.audioBytes && c.t - a.t <= 4_000) return c.t as number
  }
  return 0
}

// One page playing one of the plan's clients.
class Actor {
  failures: string[] = []
  chatOpen = ''
  constructor(readonly who: string, readonly page: Page) {}

  log(o: Record<string, unknown>) {
    console.log(`callq ${JSON.stringify({ actor: this.who, ...o })}`)
  }

  call() { return this.page.locator('.call-full') }

  async openChat(chat: string) {
    const name = title(chat)
    if (this.chatOpen === name && await this.page.getByRole('heading', { name, level: 1 }).isVisible()) return
    if (!this.page.url().includes('/talk')) await this.page.goto('/talk')
    const row = this.page.getByRole('list', { name: 'Chats' }).getByRole('listitem').filter({ hasText: name })
    await expect(row.first()).toBeVisible({ timeout: 120_000 })
    await row.first().click()
    await expect(this.page.getByRole('heading', { name, level: 1 })).toBeVisible({ timeout: 30_000 })
    this.chatOpen = name
  }

  messages() { return this.page.getByRole('log', { name: 'Messages' }) }
  message(text: string) { return this.messages().locator('.talk-msg').filter({ hasText: text }).last() }

  // The group chat: Encrypted, with the plan's members, tried again until
  // every one of them can be found (their Talk set up by their app).
  async makeGroup(c: { with: string[]; name?: string }) {
    const until = Date.now() + 1_500_000
    for (;;) {
      await this.page.goto('/talk')
      // The list loaded first: a group from an earlier run of this plan is
      // used, never made twice.
      await expect(this.page.getByRole('list', { name: 'Chats' }).or(this.page.getByText('No chats yet'))).toBeVisible({ timeout: 30_000 })
      const row = this.page.getByRole('list', { name: 'Chats' }).getByRole('listitem').filter({ hasText: c.name! })
      if (await row.count()) return
      await this.page.getByRole('button', { name: 'New', exact: true }).first().click()
      await this.page.getByRole('menuitem', { name: 'New chat' }).click()
      const dlg = this.page.getByRole('dialog', { name: 'New chat' })
      let all = true
      for (const w of c.with) {
        await dlg.getByLabel('Find people').fill(title(w))
        const opt = dlg.getByRole('option').filter({ hasText: title(w) }).getByRole('button')
        if (!(await opt.first().waitFor({ timeout: 15_000 }).then(() => true, () => false))) { all = false; break }
        await opt.first().click()
      }
      if (all) {
        await dlg.getByLabel('Group name').fill(c.name!)
        await dlg.getByRole('tab', { name: 'Encrypted' }).click()
        await dlg.getByRole('button', { name: 'Start' }).click()
        const made = await this.page.getByRole('heading', { name: c.name!, level: 1 }).waitFor({ timeout: 30_000 }).then(() => true, () => false)
        if (made) {
          this.log({ event: 'chat', with: c.name, t: Date.now() })
          return
        }
      } else {
        await this.page.keyboard.press('Escape')
      }
      if (Date.now() > until) throw new Error(`no group ${c.name} in 25 minutes`)
      await sleep(15_000)
    }
  }

  // appReady waits (up to ten hours) for the app's chat with this page
  // and its "callq ready <tag>" there.
  async appReady(app: string, tag: string) {
    await this.page.goto('/talk')
    const row = this.page.getByRole('list', { name: 'Chats' }).getByRole('listitem').filter({ hasText: title(app) })
    await expect(row.first()).toBeVisible({ timeout: 36_000_000 })
    await this.openChat(app)
    await expect(this.message(`callq ready ${tag}`)).toBeVisible({ timeout: 36_000_000 })
    this.log({ event: 'ready said', app, t: Date.now() })
  }

  // sayStart tells the app the plan's start.
  async sayStart(app: string, tag: string, t0: number) {
    await this.openChat(app)
    const box = this.page.getByRole('textbox', { name: 'Message' })
    await box.fill(`callq start ${tag} ${t0}`)
    await box.press('Enter')
    await expect(this.message(`callq start ${tag} ${t0}`)).toBeVisible({ timeout: 30_000 })
  }

  async run(s: Scenario, mine: Step[], start: number) {
    const end = start + s.len * 1000
    const events: Record<string, unknown>[] = []
    const ev = (what: string, extra: Record<string, unknown> = {}) => events.push({ t: Date.now(), what, ...extra })
    let answered = 0, joinMs = -1, endedSeenAt = 0
    const peers = s.steps.filter((x) => ['answer', 'call'].includes(x.do) && x.who !== this.who)
      .map((x) => title(x.who)).sort()
    const at = (action: string) => start + s.steps.find((x) => x.do === action)!.at * 1000
    const seen = { pics: 0, voices: 0 }
    const counts = async () => ({ pics: await this.messages().locator('.talk-msg img').count(), voices: await this.messages().locator('.talk-voice').count() })
    await sleep(start - Date.now())
    // The sampler lives in the page: a page loaded again (opening Talk
    // anew) has it started again.
    await sample(this.page)
    ev('start')
    const step = async (st: Step) => {
      const page = this.page
      const dlg = this.call()
      switch (st.do) {
        case 'call': {
          await this.openChat(st.chat!)
          await page.getByRole('button', { name: st.video ? 'Video call' : 'Call', exact: true }).first().click()
          ev('tapped')
          await expect(dlg).toBeVisible({ timeout: 30_000 })
          answered = Date.now()
          break
        }
        case 'answer': {
          const ring = page.getByRole('alertdialog', { name: /^(Video call|Call) from / })
          await expect(ring).toBeVisible({ timeout: Math.max(5_000, Math.min(end - Date.now(), 120_000)) })
          ev('ringing')
          await ring.getByRole('button', { name: 'Answer' }).click()
          answered = Date.now()
          ev('answered')
          break
        }
        case 'mute': await dlg.getByRole('button', { name: 'Mute', exact: true }).click(); break
        case 'unmute': await dlg.getByRole('button', { name: 'Unmute', exact: true }).click(); break
        case 'cameraOn': await dlg.getByRole('button', { name: 'Turn camera on' }).click(); break
        case 'cameraOff': await dlg.getByRole('button', { name: 'Turn camera off' }).click(); break
        case 'share': {
          await dlg.getByRole('button', { name: 'Share screen' }).click()
          await expect(dlg.getByRole('button', { name: 'Stop sharing' })).toBeVisible({ timeout: 15_000 })
          break
        }
        case 'unshare': await dlg.getByRole('button', { name: 'Stop sharing' }).click(); break
        case 'netOff': await page.context().setOffline(true); break
        case 'netOn': await page.context().setOffline(false); break
        case 'hangup':
        case 'endAll': {
          const button = dlg.getByRole('button', { name: st.do === 'endAll' ? 'End for everyone' : 'Leave', exact: true }).first()
          await expect(button).toBeVisible()
          expect(await page.evaluate(connected, peers), 'the call is still connected at hang-up').toBe(true)
          ev('endPressed')
          await button.click()
          await expect(dlg).toHaveCount(0, { timeout: 45_000 })
          ev('closed')
          break
        }
        case 'expectEnded': {
          // Every status line until the call's screen closes (50 ms apart):
          // Call ended must be among them, never "come back".
          const r = await page.evaluate(() => new Promise<{ said: string[]; endedAt: number }>((done) => {
            const said: string[] = []
            let endedAt = 0
            const t = setInterval(() => {
              const s = document.querySelector('.call-status')?.textContent ?? ''
              if (s && said[said.length - 1] !== s) said.push(s)
              if (!endedAt && /Call ended/.test(s)) endedAt = Date.now()
              if (!document.querySelector('.call-full')) {
                clearInterval(t)
                done({ said, endedAt })
              }
            }, 50)
            setTimeout(() => (clearInterval(t), done({ said, endedAt })), 45_000)
          }))
          endedSeenAt = r.endedAt
          ev('closed', { said: r.said })
          if (await dlg.count()) throw new Error(`the call did not end: ${r.said.join(' | ')}`)
          if (r.said.some((x) => /come back/.test(x))) throw new Error(`said "come back": ${r.said.join(' | ')}`)
          if (!r.endedAt) throw new Error(`closed without Call ended: ${r.said.join(' | ')}`)
          break
        }
        case 'send': {
          await this.openChat(st.chat!)
          const box = page.getByRole('textbox', { name: 'Message' })
          await box.fill(st.text!)
          ev('submit')
          await box.press('Enter')
          await expect(this.message(st.text!)).toBeVisible({ timeout: 30_000 })
          ev('sent', { text: st.text })
          if (st.unread) {
            const own = this.messages().locator('.talk-msg.mine[data-seq]').filter({ hasText: st.text! })
            await expect(own.getByLabel('Sent', { exact: true })).toBeVisible({ timeout: 8_000 })
            ev('unread')
          }
          break
        }
        case 'waitText': {
          await this.openChat(st.chat!)
          const m = this.message(st.text!)
          await expect(m).toBeVisible({ timeout: 90_000 })
          ev('arrived', { text: st.text })
          if (st.quote) await expect(m.locator('.talk-quote-text')).toContainText(st.quote, { timeout: 10_000 })
          if (st.preview) {
            await expect(m.locator('.talk-linkcard')).toBeVisible({ timeout: 60_000 })
            ev('preview')
          }
          break
        }
        case 'gif': {
          await this.openChat(st.chat!)
          const before = await counts()
          await page.getByRole('button', { name: 'GIFs and stickers' }).click()
          const picker = page.getByRole('dialog', { name: 'GIFs and stickers' })
          const first = picker.getByRole('list', { name: 'GIFs' }).getByRole('listitem').first()
          await expect(first).toBeVisible({ timeout: 30_000 })
          await first.click()
          await expect.poll(async () => (await counts()).pics, { timeout: 30_000 }).toBeGreaterThan(before.pics)
          seen.pics = (await counts()).pics
          ev('sent')
          break
        }
        case 'voice': {
          await this.openChat(st.chat!)
          const before = await counts()
          await page.getByRole('button', { name: 'Record voice message' }).click()
          await sleep(3_000)
          await page.getByRole('button', { name: 'Send voice message' }).click()
          await expect.poll(async () => (await counts()).voices, { timeout: 30_000 }).toBeGreaterThan(before.voices)
          seen.voices = (await counts()).voices
          ev('sent')
          break
        }
        case 'waitPicture':
        case 'waitVoice': {
          await this.openChat(st.chat!)
          const k = st.do === 'waitPicture' ? 'pics' : 'voices'
          if (!seen[k]) seen[k] = (await counts())[k]
          await expect.poll(async () => (await counts())[k], { timeout: 90_000 }).toBeGreaterThan(seen[k])
          seen[k] = (await counts())[k]
          ev('arrived')
          break
        }
        case 'waitRead': {
          await this.openChat(st.chat!)
          // One's own bubble (a reply quoting it holds the same words).
          const own = this.messages().locator('.talk-msg.mine[data-seq]').filter({ hasText: st.text! })
          await expect(own.getByLabel('Read', { exact: true })).toBeVisible({ timeout: 90_000 })
          ev('read')
          break
        }
        default: throw new Error(`unknown step ${st.do}`)
      }
    }
    for (const st of mine) {
      await sleep(start + st.at * 1000 - Date.now())
      // A step whose time is long gone (an earlier step held up, or this
      // page started late) is not done: the plan's clock is what the other
      // clients follow.
      if (Date.now() > start + st.at * 1000 + 30_000 || Date.now() > end) {
        ev('late', { step: st.do })
        this.failures.push(`${s.id}: ${this.who} ${st.do}: late`)
        continue
      }
      // Counts kept from the scenario's first look at the chat, so a
      // picture or voice note that came early is not missed.
      if (st.chat && (st.do === 'waitPicture' || st.do === 'waitVoice')) await this.openChat(st.chat).catch(() => {})
      ev(st.do)
      try {
        await step(st)
        if ((st.do === 'answer' || st.do === 'call') && joinMs < 0) {
          const until = Date.now() + 60_000
          await this.page.waitForFunction(connected, peers, { timeout: 60_000, polling: 150 })
          await expect(this.call().getByLabel('Encrypted end to end')).toBeVisible({ timeout: Math.max(1, until - Date.now()) })
          joinMs = Date.now() - answered
          ev('live')
        }
      } catch (e) {
        const why = (e as Error).message.split('\n')[0]
        ev('failed', { step: st.do, why })
        this.failures.push(`${s.id}: ${this.who} ${st.do}: ${why}`)
        await this.page.screenshot({ path: `screenshots/desktop/talkq-fail-${s.id}-${this.who}-${st.do}.png` }).catch(() => {})
      }
    }
    // The rest of the scenario's time, still in the call if it lasts.
    while (Date.now() < end && (await this.call().count())) await sleep(500)
    if (await this.call().count()) {
      this.failures.push(`${s.id}: ${this.who}: still in the call at the scenario's end`)
      await this.call().getByRole('button', { name: 'Leave' }).first().click().catch(() => {})
      await sleep(3_000)
    }
    await this.page.context().setOffline(false)
    const sum = await summary(this.page, this.who, start, end, true)
    // How the call's screen went, second by second: in or out of a call
    // and its status line, each change with its time from the start.
    const rows = ((await this.page.evaluate(() => (window as unknown as { callq?: Record<string, any>[] }).callq)) ?? [])
      .filter((r) => r.t >= start && r.t < end)
      .sort((a, b) => a.t - b.t)
    const together = rows.filter((r) => peers.length > 0 && r.present?.length === peers.length &&
      peers.every((name, i) => r.present[i] === name))
    const lastLiveAt = together.at(-1)?.t ?? 0
    const fail = (step: string, why: string) => {
      ev('failed', { step, why })
      this.failures.push(`${s.id}: ${this.who} ${step}: ${why}`)
    }
    if (peers.length) {
      const endAt = at(s.steps.some((x) => x.do === 'endAll') ? 'endAll' : 'hangup')
      if (lastLiveAt < endAt - 3_000) fail('end', 'lost the other callers before the scheduled hang-up')
      if (peers.length === 2 && together.length < 3) fail('group', 'no sustained three-person call')
    }
    const recovery: Record<string, number> = {}
    if (s.steps.some((x) => x.who === 'android' && x.do === 'netOn')) {
      recovery.beforeAudioAt = audioProgress(together, start, at('netOff'))
      recovery.audioAt = audioProgress(together, at('netOn'), at('background'))
      recovery.foregroundAudioAt = audioProgress(together, at('foreground'), at('hangup'))
      if (!recovery.beforeAudioAt || !recovery.audioAt || !recovery.foregroundAudioAt) {
        fail('recovery', 'missing advancing audio before the drop or after network or foreground return')
      }
    }
    const screen: string[] = []
    let was = ''
    for (const r of rows) {
      const now = r.inCall ? `call ${r.status || r.state || ''}`.trim() : 'no call'
      if (now !== was) screen.push(`+${((r.t - start) / 1000).toFixed(0)}s ${now}`)
      was = now
    }
    this.log({ scenario: s.id, plannedAt: start, events, joinMs, endedSeenAt, lastLiveAt, screen, recovery,
      together: peers.length === 2 ? together.map((r) => r.t) : [], ...sum })
  }
}

let browser: Browser
test.afterAll(async () => {
  await browser?.close()
})

test('Talk with the phone apps, on the plan\'s clock', async () => {
  const began = Date.now()
  test.setTimeout(plan!.t0 === 0 ? 12 * 3_600_000 : (plan!.t0 * 1000 - Date.now()) + plan!.end * 1000 + 1_800_000)
  browser = await chromium.launch({ args: chromeArgs })
  const logins: Record<string, string | undefined> = { web: process.env.GOLIVE_B, web2: process.env.GOLIVE_D }
  const actors: Actor[] = []
  for (const who of ['web', 'web2']) {
    if (!plan!.names[who]) continue
    const ctx = await browser.newContext({ baseURL: process.env.E2E_BASE_URL, viewport: { width: 1280, height: 800 }, permissions: ['camera', 'microphone'] })
    // Every action and wait has a limit: a control that never shows (the
    // other client absent) fails its step instead of holding up the rest.
    ctx.setDefaultTimeout(20_000)
    const page = await ctx.newPage()
    page.on('pageerror', (e) => console.log(`[${who}] pageerror: ${e.message}`))
    await signIn(page, logins[who]!, PW)
    await signedIn(page)
    // Talk opened here sets this person's Talk up, so the apps find them.
    await page.goto('/talk')
    await expect(page.getByRole('list', { name: 'Chats' }).or(page.getByText('No chats yet'))).toBeVisible({ timeout: 30_000 })
    await sample(page)
    actors.push(new Actor(who, page))
  }
  for (const a of actors) {
    for (const c of plan!.chats) if (c.by === a.who && c.name) await a.makeGroup(c)
  }
  if (plan!.t0 === 0) {
    // Every app said ready in its chat with "web" (each gets its machine
    // when it does); then the start, two and a half minutes on, to each.
    const tag = (plan as Plan & { tag: string }).tag
    const apps = ['android', 'iphone'].filter((a) => plan!.names[a])
    for (const app of apps) await actors[0].appReady(app, tag)
    plan!.t0 = Math.round(Date.now() / 1000) + 150
    for (const app of apps) await actors[0].sayStart(app, tag, plan!.t0)
    actors[0].log({ event: 'start said', t0: plan!.t0, t: Date.now() })
  }
  // A test's timeout counts from its start: the hours spent waiting for the
  // apps are added, or a long wait ended the run as it began.
  test.setTimeout((Date.now() - began) + (plan!.t0 * 1000 - Date.now()) + plan!.end * 1000 + 1_800_000)
  const t0 = plan!.t0 * 1000
  for (const a of actors) a.log({ event: 'ready', t: Date.now(), waitS: Math.round((t0 - Date.now()) / 1000) })
  await Promise.all(actors.map(async (a) => {
    for (const s of plan!.scenarios) {
      const mine = s.steps.filter((x) => x.who === a.who).sort((x, y) => x.at - y.at)
      if (mine.length) await a.run(s, mine, t0 + s.at * 1000)
    }
  }))
  const failed = actors.flatMap((a) => a.failures)
  expect(failed, failed.join('\n')).toEqual([])
})

