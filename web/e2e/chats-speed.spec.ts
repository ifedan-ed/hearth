// How fast Talk's chats answer, measured: opening one, a letter typed, a
// message sent and seen by the other, scrolling back, searching. On a test
// machine, never the live server:
//   NO_MAIL_SERVER=1 the test runner playwright <worktree> chats-speed.spec.ts --project chats-speed
// (--project chats-speed-phone: a phone's size, the processor slowed four
// times.) -g trial is a short one, to see that the spec itself works.
//
// Two people, an Encrypted direct chat and Standard groups (one of 600
// messages, 40 more in the list), 100 ms there and back on each request;
// what the server pushes over the event stream already open is not
// delayed (nor is a request on its way there: the 100 ms are before its
// answer, so "to the other" lacks a real line's half trip). Times are taken inside the pages, from the key or press itself to
// the frame that shows the answer; both pages are on one machine, so on
// one clock. It prints SPEED lines (medians, least and most) and holds
// nothing to a budget.
import { chromium, expect, test, type Browser, type Page } from '@playwright/test'
import { openTalk, person, startWith } from './calls'
import { note, report } from './calls-probe'
import { api, isPhone, makeUser, password, unique } from './helpers'

test.skip(!process.env.E2E_CHATS_SPEED, '--project chats-speed runs it')

// plain is a Standard room's message (docs/talk-format.md), in base64.
function plain(room: number, sender: number, text: string, n: number): string {
  const head = Buffer.alloc(54)
  head.write('HRTC', 0, 'latin1')
  head[4] = 1
  head[5] = 1
  head.writeBigInt64BE(BigInt(room), 6)
  head.writeBigInt64BE(BigInt(sender), 18)
  head.writeUInt32BE(n + 1, 38)
  head.writeUInt32BE(room, 42)
  return Buffer.concat([head, Buffer.from(JSON.stringify({ v: 1, text }))]).toString('base64')
}

type Tools = {
  at: number
  shown(sel: string, text: string): Promise<number>
  scroll(dy: number, n: number): Promise<number[]>
}
// tools: at is the last key's or press's own time; shown gives the frame
// drawn after an element with that text is there; scroll moves the
// messages a step a frame and gives the time between frames.
function tools() {
  const now = () => performance.timeOrigin + performance.now()
  const t: Tools = {
    at: 0,
    shown: (sel, text) => new Promise((done, no) => {
      const from = now()
      const look = () => {
        if ([...document.querySelectorAll(sel)].some((e) => e.textContent?.includes(text))) return requestAnimationFrame(() => done(now()))
        if (now() - from > 20_000) return no(new Error(`never: ${sel} ${text}`))
        requestAnimationFrame(look)
      }
      look()
    }),
    scroll: (dy, n) => new Promise((done) => {
      const el = document.querySelector('.talk-messages')!
      const gaps: number[] = []
      let last = 0
      const step = (at: number) => {
        if (last) gaps.push(at - last)
        last = at
        if (gaps.length >= n) return done(gaps)
        el.scrollBy(0, dy)
        requestAnimationFrame(step)
      }
      requestAnimationFrame(step)
    }),
  }
  ;(window as unknown as { tools: Tools }).tools = t
  const mark = (e: Event) => { t.at = performance.timeOrigin + e.timeStamp }
  addEventListener('keydown', mark, true)
  addEventListener('click', mark, true)
}
const shown = (page: Page, sel: string, text: string) => page.evaluate(([s, x]) => (window as unknown as { tools: Tools }).tools.shown(s, x), [sel, text])
const at = (page: Page) => page.evaluate(() => (window as unknown as { tools: Tools }).tools.at)

let chrome: Browser
test.beforeAll(async () => { chrome = await chromium.launch() })
test.afterAll(async () => { await chrome?.close() })

for (const round of ['trial', 'far']) {
  test(`chats, press by press, ${round}`, async ({ baseURL }, info) => {
    test.setTimeout(600_000)
    const trial = round === 'trial', times = trial ? 3 : 20
    const a = unique(info, 'ca'), b = unique(info, 'cb')
    const ua = await makeUser(baseURL!, a, { displayName: `Ada ${a}` })
    const ub = await makeUser(baseURL!, b, { displayName: `Ben ${b}` })
    const by = await api(baseURL!, a, password)
    const group = async (name: string, said: number) => {
      const id = (await by.call('POST', '/talk/rooms', { kind: 'group', name, description: '', members: [ub.id], standard: true })).id as number
      for (let i = 1; i <= said; i++) await by.call('POST', `/talk/rooms/${id}/messages`, { body: plain(id, ua.id, `${name} says ${i}: the quick brown fox jumps over the lazy dog`, i) })
    }
    for (let i = 10; i < (trial ? 14 : 50); i++) await group(`Room ${i}`, 3)
    await group('Long', trial ? 150 : 600)
    await group('Other', 80)
    await by.dispose()

    const ada = await person(chrome, baseURL!, a, info.project.use)
    const ben = await person(chrome, baseURL!, b, info.project.use)
    for (const { ctx, page } of [ada, ben]) {
      await ctx.addInitScript(tools)
      const cdp = await ctx.newCDPSession(page)
      await cdp.send('Network.emulateNetworkConditions', { offline: false, latency: 100, downloadThroughput: 20e6 / 8, uploadThroughput: 10e6 / 8 })
      if (isPhone(info)) await cdp.send('Emulation.setCPUThrottlingRate', { rate: 4 })
    }
    await openTalk(ben.page)
    await openTalk(ada.page)
    const page = ada.page
    const list = async (p: Page) => { if (isPhone(info)) { await p.goBack(); await expect(p.getByRole('list', { name: 'Chats' })).toBeVisible() } }
    const row = (p: Page, name: string) => p.getByRole('list', { name: 'Chats' }).getByRole('listitem').filter({ hasText: name }).getByRole('link')
    const openOne = async (name: string, last: string, what: string) => {
      const seen = shown(page, '.talk-messages .talk-msg', last)
      await row(page, name).first().click()
      note(what, (await seen) - (await at(page)))
    }

    // On a phone Enter is a new line: the Send button sends.
    const send = async () => {
      if (isPhone(info)) await page.getByRole('button', { name: 'Send', exact: true }).click()
      else await page.getByRole('textbox', { name: 'Message', exact: true }).press('Enter')
    }
    // Opening a chat: the first time (its messages asked for), then again.
    await openOne('Other', 'Other says 80:', 'Open a chat, first time')
    await list(page)
    await openOne('Long', `Long says ${trial ? 150 : 600}:`, 'Open a chat, first time')
    for (let i = 0; i < (trial ? 2 : 6); i++) {
      await list(page)
      await openOne('Other', 'Other says 80:', 'Open a chat, again')
      await list(page)
      await openOne('Long', `Long says ${trial ? 150 : 600}:`, 'Open a chat, again')
    }

    // Scrolling back through the long chat, its older pages coming in. A
    // frame is 17 ms; one over 34 is a picture missed, over 100 a stutter.
    await page.waitForTimeout(500)
    await page.mouse.move(0, 0)
    const gaps = await page.evaluate((n) => (window as unknown as { tools: Tools }).tools.scroll(-60, n), trial ? 100 : 400)
    console.log('SPEED', round, 'scrolling back', JSON.stringify({ frames: gaps.length, over34: gaps.filter((g) => g > 34).length, over100: gaps.filter((g) => g > 100).length, worst: Math.round(Math.max(...gaps)), messagesDrawn: await page.locator('.talk-messages .talk-msg').count() }))

    // Finding in the chat, and in the list of chats, a letter at a time.
    if (!isPhone(info)) {
      await page.getByRole('button', { name: 'Find in chat' }).click()
      const find = page.getByRole('searchbox', { name: 'Find in chat' })
      await expect(find).toBeVisible()
      // Only messages with it stay: the newest, which has not, goes.
      const gone = page.evaluate((n) => new Promise<number>((done) => {
        const look = () => [...document.querySelectorAll('.talk-messages .talk-msg')].some((e) => e.textContent?.includes(`says ${n}:`)) ? requestAnimationFrame(look) : requestAnimationFrame(() => done(performance.timeOrigin + performance.now()))
        look()
      }), trial ? 150 : 600)
      await find.press('7')
      note('Find in chat, a letter', (await gone) - (await at(page)))
      await find.fill('')
      await page.getByRole('button', { name: 'Find in chat' }).click()
    }
    await list(page)
    const search = page.getByRole('searchbox', { name: 'Search chats' })
    const only = page.evaluate(() => new Promise<number>((done) => {
      const look = () => [...document.querySelectorAll('[aria-label="Chats"] .talk-row-name')].some((e) => e.textContent === 'Long') ? requestAnimationFrame(look) : requestAnimationFrame(() => done(performance.timeOrigin + performance.now()))
      look()
    }))
    await search.press('h')
    note('Search chats, a letter (drawn)', (await only) - (await at(page)))
    await search.fill('')

    // Sending, in a Standard group and in an Encrypted direct chat, the
    // other person with the same chat open.
    for (const kind of ['Standard', 'Encrypted']) {
      if (kind === 'Standard') {
        await row(page, 'Other').first().click()
        await row(ben.page, 'Other').first().click()
      } else {
        await list(page)
        await list(ben.page)
        await startWith(page, b, `Ben ${b}`)
        // The first message makes the chat's keys, and puts it in Ben's list.
        const box = page.getByRole('textbox', { name: 'Message', exact: true })
        const seen = shown(page, '.talk-msg.mine:not(.pending)', 'hello first')
        await box.fill('hello first')
        await send()
        note(`${kind}: a new chat's first message, Send to sent`, (await seen) - (await at(page)))
        await row(ben.page, `Ada ${a}`).first().click()
        await expect(ben.page.locator('.talk-messages')).toContainText('hello first')
      }
      const box = page.getByRole('textbox', { name: 'Message', exact: true })
      await expect(box).toBeVisible()
      await page.waitForTimeout(500)
      for (let i = 0; i < times; i++) {
        const text = `${kind} number ${i} end`
        // A letter: from its key to the next frame drawn.
        await box.fill(text.slice(0, -1))
        const letter = page.evaluate(() => new Promise<number>((done) => addEventListener('keydown', (e) => requestAnimationFrame(() => {
          const c = new MessageChannel()
          c.port1.onmessage = () => done(performance.now() - e.timeStamp)
          c.port2.postMessage(0)
        }), { once: true, capture: true })))
        await page.waitForTimeout(50)
        await box.press('d')
        note(`${kind}: a letter typed to drawn`, await letter)
        const mine = shown(page, '.talk-msg.mine', text), sent = shown(page, '.talk-msg.mine:not(.pending)', text), theirs = shown(ben.page, '.talk-msg', text)
        await page.waitForTimeout(50)
        await send()
        const t = await at(page)
        note(`${kind}: Send to it in the chat`, (await mine) - t)
        note(`${kind}: Send to sent`, (await sent) - t)
        note(`${kind}: Send to seen by the other`, (await theirs) - t)
      }
    }
    report(round)
    await ada.ctx.close()
    await ben.ctx.close()
  })
}

// -g look: what the first chat opened waits for (pressed as soon as the
// list is there, then again in a page left alone for three seconds), and
// what a long chat scrolled back keeps the page busy with.
test('chats, what they wait for, look', async ({ baseURL }, info) => {
  test.setTimeout(300_000)
  const a = unique(info, 'la')
  const ua = await makeUser(baseURL!, a, { displayName: `Ada ${a}` })
  const by = await api(baseURL!, a, password)
  for (const [name, said] of [['Other', 80], ['Long', 400]] as const) {
    const id = (await by.call('POST', '/talk/rooms', { kind: 'group', name, description: '', members: [], standard: true })).id as number
    for (let i = 1; i <= said; i++) await by.call('POST', `/talk/rooms/${id}/messages`, { body: plain(id, ua.id, `${name} says ${i}: the quick brown fox jumps over the lazy dog`, i) })
  }
  await by.dispose()
  const { ctx, page } = await person(chrome, baseURL!, a, info.project.use)
  await ctx.addInitScript(tools)
  const cdp = await ctx.newCDPSession(page)
  await cdp.send('Network.emulateNetworkConditions', { offline: false, latency: 100, downloadThroughput: 20e6 / 8, uploadThroughput: 10e6 / 8 })
  if (isPhone(info)) await cdp.send('Emulation.setCPUThrottlingRate', { rate: 4 })
  const row = (name: string) => page.getByRole('list', { name: 'Chats' }).getByRole('listitem').filter({ hasText: name }).getByRole('link')
  for (const wait of [0, 0, 3000, 3000]) {
    await cdp.send('Network.clearBrowserCache')
    await page.goto('/talk')
    await expect(row('Other')).toBeVisible()
    await page.waitForTimeout(wait)
    const seen = shown(page, '.talk-messages .talk-msg', 'Other says 80:')
    await row('Other').click()
    const took = (await seen) - (await at(page))
    const got = await page.evaluate((from) => (performance.getEntriesByType('resource') as PerformanceResourceTiming[])
      .map((r) => [Math.round(performance.timeOrigin + r.startTime - from), Math.round(r.duration), new URL(r.name).pathname.replace(/^\/assets\//, '')] as const)
      .filter(([t, d]) => t + d > -300).map((x) => x.join(' ')), await at(page))
    console.log('LOOK', wait, Math.round(took), JSON.stringify(got))
  }
  if (isPhone(info)) await page.goBack()
  await row('Long').click()
  await expect(page.locator('.talk-messages')).toContainText('Long says 400:')
  await page.waitForTimeout(1500)
  // A phone has no mouse: a pointer left over the messages by a click made
  // each one passing under it draw its React button (17 layouts became 287
  // in 300 frames, 2026-12-28). So the pointer is away, then over them.
  const box = (await page.locator('.talk-messages').boundingBox())!
  for (const [name, x, y, rate] of [['no mouse', 0, 0, 1], ['no mouse, slowed 4 times', 0, 0, 4], ['mouse over them', box.x + box.width - 60, box.y + box.height / 2, 1], ['mouse over them, slowed 4 times', box.x + box.width - 60, box.y + box.height / 2, 4]] as const) {
    await cdp.send('Emulation.setCPUThrottlingRate', { rate: 1 })
    await page.reload()
    await expect(page.locator('.talk-messages')).toContainText('Long says 400:')
    await page.mouse.move(x, y)
    await page.waitForTimeout(1500)
    await cdp.send('Emulation.setCPUThrottlingRate', { rate })
    const gaps = await page.evaluate(() => (window as unknown as { tools: Tools }).tools.scroll(-60, 300))
    console.log('LOOK scroll', name, JSON.stringify({ over20: gaps.filter((g) => g > 20).length, over34: gaps.filter((g) => g > 34).length, worst: Math.round(Math.max(...gaps)) }))
  }
  await ctx.close()
})
