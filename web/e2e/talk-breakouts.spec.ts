// Breakout rooms and the whiteboard in a call (docs/decisions.md, "Talk's
// breakout rooms", "A whiteboard in a call"), through a real LiveKit
// (E2E_CALLS=1), in an encrypted group chat of five: the host splits the
// call by hand, each moves to their own room (the LiveKit room each page
// is in, and who they see), a broadcast reaches every room, the host
// visits a room, someone who joined late is placed, Bring everyone back
// returns everyone; then at random with a one-minute timer, which brings
// everyone back by itself. Two people draw on one board in a breakout
// room and see each other's drawing; Undo takes back one's own stroke
// for both; back in the main room the host clears the board and saves
// it to the chat. Screenshots bb0-bb6 at each size.
import { chromium, expect, test, type Browser, type Page } from '@playwright/test'
import { chromeArgs, openTalk, person } from './calls'
import { isPhone, makeUser, shot, unique } from './helpers'

test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs the calls (a real LiveKit)')

let chrome: Browser
test.beforeAll(async () => {
  chrome = await chromium.launch({ args: chromeArgs })
})
// holdJoins holds a page's moves between rooms back until letGo, and keeps
// the rooms they asked for.
async function holdJoins(p: Page) {
  const rooms: number[] = []
  let letGo = () => {}
  const held = new Promise<void>((ok) => { letGo = ok })
  await p.route('**/breakouts/join', async (r) => {
    rooms.push(r.request().postDataJSON().room)
    await held
    await r.continue()
  })
  return { rooms, letGo: () => letGo(), done: () => p.unroute('**/breakouts/join') }
}

test.afterAll(async () => {
  await chrome?.close()
})

// A move exposes the new LiveKit room before it has a name, then before
// the call has finished reconnecting. Only report a room once both agree.
const lkRoom = (page: Page) => page.evaluate(() => {
  const room = (globalThis as { hearthCall?: { name: string; state: string } }).hearthCall
  if (room?.state !== 'connected') return room?.state ?? ''
  return document.querySelector('.call-status')?.textContent === 'Reconnecting' ? 'reconnecting' : room.name
})

// boardOf is what a page's board holds (board.ts's handle).
const boardOf = (page: Page) => page.evaluate(() => (globalThis as { hearthBoard?: () => string[] }).hearthBoard?.() ?? [])

// Keep the host's real broadcast on screen. Simulate the two LiveKit
// notices that can accompany it without disturbing the live connection.
// The sound button must still work in both board views.
async function checkBoardNotices(page: Page) {
  const { RoomEvent, ConnectionQuality } = await import('livekit-client')
  const call = page.locator('.call-full')
  const sound = call.getByRole('button', { name: 'Turn on sound' })
  const view = call.locator('.call-board-bar').getByRole('button', { name: /^(Full view|Beside the videos)$/ })
  const quality = RoomEvent.ConnectionQualityChanged
  await page.evaluate(({ audio, quality, poor }) => {
    const room = Reflect.get(window, 'hearthCall')
    const original = Object.getOwnPropertyDescriptor(room, 'canPlaybackAudio')
    Object.defineProperty(room, 'canPlaybackAudio', { value: false, configurable: true })
    try { room.emit(audio, false) } finally {
      if (original) Object.defineProperty(room, 'canPlaybackAudio', original)
      else Reflect.deleteProperty(room, 'canPlaybackAudio')
    }
    room.emit(quality, poor, room.localParticipant)
  }, { audio: RoomEvent.AudioPlaybackStatusChanged, quality, poor: ConnectionQuality.Poor })
  await expect(call.getByText('Your connection is weak')).toBeVisible()
  await expect(call.getByRole('log', { name: 'Messages to every room' })).toContainText('Five minutes left')
  for (let i = 0; i < 2; i++) {
    await expect(sound).toBeInViewport({ ratio: 1 })
    const rows = await call.evaluate((root) => ['top', 'status', 'sound', 'said', 'board', 'controls'].map((name) => {
      const { top, bottom } = root.querySelector(`:scope > .call-${name}`)!.getBoundingClientRect()
      return { name, top, bottom }
    }))
    for (const [n, row] of rows.entries()) {
      expect(row.bottom, row.name).toBeGreaterThan(row.top)
      if (n) expect(row.top, `${rows[n - 1].name} above ${row.name}`).toBeGreaterThanOrEqual(rows[n - 1].bottom)
    }
    const before = await view.getAttribute('aria-label')
    await view.click()
    await expect(view).toHaveAccessibleName(before === 'Full view' ? 'Beside the videos' : 'Full view')
  }
  await sound.click()
  await expect(sound).toBeHidden()
  await page.evaluate((quality) => {
    const room = Reflect.get(window, 'hearthCall')
    room.emit(quality, room.localParticipant.connectionQuality, room.localParticipant)
  }, quality)
}

// tilesOf is who a page's call shows, by identity.
const tilesOf = (page: Page) => page.evaluate(() => [...document.querySelectorAll<HTMLElement>('.call-tile:not([data-screen])')].map((t) => t.dataset.identity).sort())

// tool picks one of the board's tools (Excalidraw's toolbar: its radio is
// hidden under its label, which takes the press).
const tool = (page: Page, name: string) => page.locator(`.call-board label:has([data-testid="toolbar-${name}"])`).click()

// drag draws on a page's board from one point to another (fractions of
// its canvas, right of Excalidraw's properties panel on a computer).
async function drag(page: Page, from: [number, number], to: [number, number]) {
  const box = (await page.locator('.call-board-canvas canvas.interactive').boundingBox())!
  const at = (f: [number, number]) => [box.x + box.width * f[0], box.y + box.height * f[1]] as const
  await page.mouse.move(...at(from))
  await page.mouse.down()
  for (let i = 1; i <= 8; i++) await page.mouse.move(at(from)[0] + (at(to)[0] - at(from)[0]) * i / 8, at(from)[1] + (at(to)[1] - at(from)[1]) * i / 8)
  await page.mouse.up()
}

test('breakout rooms: split, move, broadcast, visit, late joiner, timer, return; two people on one board', async ({ baseURL }, info) => {
  test.setTimeout(420_000)
  const tag = unique(info, 'bk')
  const names = ['Ada', 'Ben', 'Cleo', 'Dan', 'Eve']
  const logins = names.map((n) => `${n.toLowerCase()}${tag}`)
  const users = await Promise.all(logins.map((l, i) => makeUser(baseURL!, l, { displayName: `${names[i]} ${tag}` })))
  const id = Object.fromEntries(names.map((n, i) => [n, String(users[i].id)]))
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const people = await Promise.all(logins.map(async (l) => {
    const p = await person(chrome, baseURL!, l, use)
    await openTalk(p.page)
    return p
  }))
  const [ada, ben, cleo, dan, eve] = people.map((p) => p.page)
  const group = `Workshop ${tag}`

  // Ada makes an encrypted group of the five and calls.
  await ada.getByRole('button', { name: 'New', exact: true }).first().click()
  await ada.getByRole('menuitem', { name: 'New chat' }).click()
  const dlg = ada.getByRole('dialog', { name: 'New chat' })
  for (const l of logins.slice(1)) {
    await dlg.getByLabel('Find people').fill(l)
    await dlg.getByRole('option').first().getByRole('button').click()
  }
  await dlg.getByLabel('Group name').fill(group)
  await dlg.getByRole('tab', { name: 'Encrypted' }).click()
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(ada.getByRole('heading', { name: group, level: 1 })).toBeVisible()
  await ada.getByRole('button', { name: 'Call', exact: true }).click()
  // Ben, Cleo and Dan answer; Eve comes later.
  for (const p of [ben, cleo, dan]) {
    const ring = p.getByRole('alertdialog', { name: `Call from ${group}` })
    await expect(ring).toBeVisible({ timeout: 30_000 })
    await ring.getByRole('button', { name: 'Answer' }).click()
  }
  const call = (p: Page) => p.getByRole('dialog', { name: `Call: ${group}` })
  await expect.poll(() => tilesOf(ada), { timeout: 30_000 }).toEqual([id.Ada, id.Ben, id.Cleo, id.Dan].sort())
  const main = await lkRoom(ada)
  expect(main).toMatch(/^hearth-call-\d+$/)
  // Only the host has Breakout rooms.
  await expect(call(ben).getByRole('button', { name: 'Breakout rooms' })).toHaveCount(0)

  // By hand into two rooms: Ben and Cleo in Room 1, Dan in Room 2.
  await call(ada).getByRole('button', { name: 'Breakout rooms' }).click()
  const panel = ada.getByRole('region', { name: 'Breakout rooms' })
  await panel.getByLabel('Rooms').fill('2')
  await panel.getByLabel('By hand').check()
  await shot(ada, info, 'bb0-split')
  await panel.getByRole('button', { name: 'Open rooms' }).click()
  for (const [who, room] of [['Ben', '1'], ['Cleo', '1'], ['Dan', '2']]) {
    await panel.getByLabel(`Room for ${who} ${tag}`).selectOption({ label: `Room ${room}` })
  }
  await expect.poll(() => lkRoom(ben), { timeout: 20_000 }).toBe(`${main}-r1`)
  await expect.poll(() => lkRoom(cleo), { timeout: 20_000 }).toBe(`${main}-r1`)
  await expect.poll(() => lkRoom(dan), { timeout: 20_000 }).toBe(`${main}-r2`)
  expect(await lkRoom(ada)).toBe(main)
  // Each sees the people of their own room alone.
  await expect.poll(() => tilesOf(ben), { timeout: 20_000 }).toEqual([id.Ben, id.Cleo].sort())
  await expect.poll(() => tilesOf(dan), { timeout: 20_000 }).toEqual([id.Dan])
  await expect(call(ben).getByRole('status').filter({ hasText: 'Room 1' })).toBeVisible()
  await expect(call(dan).getByRole('status').filter({ hasText: 'Room 2' })).toBeVisible()
  await shot(ada, info, 'bb1-rooms-host')
  await shot(ben, info, 'bb2-room-1')

  // A broadcast reaches every room.
  await panel.getByLabel('Message to every room').fill('Five minutes left')
  await panel.getByRole('button', { name: 'Send' }).click()
  for (const p of [ben, cleo, dan]) await expect(p.getByRole('log', { name: 'Messages to every room' })).toContainText('Five minutes left', { timeout: 20_000 })
  await shot(dan, info, 'bb3-broadcast')

  // The host visits Room 2: Dan sees her; Return takes her back.
  await panel.locator('[data-room="2"]').getByRole('button', { name: 'Join' }).click()
  await expect.poll(() => lkRoom(ada), { timeout: 20_000 }).toBe(`${main}-r2`)
  await expect.poll(() => tilesOf(dan), { timeout: 20_000 }).toEqual([id.Ada, id.Dan].sort())
  // A plan that comes while she is on her way (here the timer's, set while
  // the join is held back) does not take her into Room 2 again.
  const back = await holdJoins(ada)
  await panel.locator('[data-room="0"]').getByRole('button', { name: 'Return' }).click()
  await expect.poll(() => back.rooms).toEqual([0])
  const timed = ada.waitForResponse((r) => r.url().endsWith('/breakouts/timer'))
  await panel.getByRole('button', { name: 'Set', exact: true }).click()
  await (await timed).finished()
  back.letGo()
  await expect.poll(() => lkRoom(ada), { timeout: 20_000 }).toBe(main)
  await ada.waitForTimeout(2000)
  expect(back.rooms).toEqual([0])
  expect(await lkRoom(ada)).toBe(main)
  await back.done()

  // Eve joins late: in the main room until the host places her in Room 2.
  await eve.getByRole('listitem').filter({ hasText: group }).click()
  await eve.getByRole('status', { name: 'Call going on' }).getByRole('button', { name: 'Join' }).click()
  await expect.poll(() => lkRoom(eve), { timeout: 20_000 }).toBe(main)
  await expect(panel.locator('[data-room="0"]')).toContainText(`Eve ${tag}`, { timeout: 20_000 })
  // On her way to Room 2 she is placed in Room 1: the newer plan holds.
  const moved = await holdJoins(eve)
  await panel.getByLabel(`Room for Eve ${tag}`).selectOption({ label: 'Room 2' })
  await expect.poll(() => moved.rooms, { timeout: 20_000 }).toEqual([2])
  const newer = eve.waitForResponse(async (r) => r.request().method() === 'GET' && r.url().endsWith('/breakouts') && (await r.json()).room === 1)
  await panel.getByLabel(`Room for Eve ${tag}`).selectOption({ label: 'Room 1' })
  await newer
  moved.letGo()
  await expect.poll(() => lkRoom(eve), { timeout: 20_000 }).toBe(`${main}-r1`)
  await eve.waitForTimeout(2000)
  expect(moved.rooms).toEqual([2, 1])
  expect(await lkRoom(eve)).toBe(`${main}-r1`)
  await moved.done()
  await panel.getByLabel(`Room for Eve ${tag}`).selectOption({ label: 'Room 2' })
  await expect.poll(() => lkRoom(eve), { timeout: 20_000 }).toBe(`${main}-r2`)

  // Two people on one board in Room 1: Ben opens it, Cleo sees it open;
  // each draws, each sees both drawings.
  await call(ben).getByRole('button', { name: 'Whiteboard', exact: true }).click()
  await expect(cleo.locator('.call-board')).toBeVisible({ timeout: 20_000 })
  await expect(ben.locator('.call-board-canvas canvas.interactive')).toBeVisible({ timeout: 30_000 })
  await expect(cleo.locator('.call-board-canvas canvas.interactive')).toBeVisible({ timeout: 30_000 })
  await tool(ben, 'rectangle')
  await drag(ben, [0.45, 0.4], [0.65, 0.6])
  await expect.poll(() => boardOf(ben), { timeout: 10_000 }).toEqual(['rectangle'])
  await tool(cleo, 'freedraw')
  await drag(cleo, [0.7, 0.4], [0.92, 0.7])
  for (const p of [ben, cleo]) await expect.poll(async () => (await boardOf(p)).sort(), { timeout: 20_000 }).toEqual(['freedraw', 'rectangle'])
  // Dan, in another room, has none of it.
  expect(await boardOf(dan)).toEqual([])
  await shot(ben, info, 'bb4-board-ben')
  await shot(cleo, info, 'bb5-board-cleo')
  // Ben's Undo takes back his rectangle, for both; Cleo's stroke stays
  // (twice: a selection change may be a step of its own).
  const undo = ben.locator('.call-board [data-testid="button-undo"]')
  for (let i = 0; i < 2 && (await boardOf(ben)).includes('rectangle') && await undo.isEnabled(); i++) await undo.click()
  for (const p of [ben, cleo]) await expect.poll(() => boardOf(p), { timeout: 20_000 }).toEqual(['freedraw'])
  await checkBoardNotices(ben)

  // Bring everyone back: all in the main room again.
  await panel.getByRole('button', { name: 'Bring everyone back' }).click()
  for (const p of [ben, cleo, dan, eve]) await expect.poll(() => lkRoom(p), { timeout: 30_000 }).toBe(main)
  await expect.poll(() => tilesOf(ada), { timeout: 20_000 }).toEqual([id.Ada, id.Ben, id.Cleo, id.Dan, id.Eve].sort())
  await expect(call(ben).getByRole('status').filter({ hasText: 'Room 1' })).toHaveCount(0)

  // The main room's board: Ada draws, the host clears it for everyone,
  // and saves it to the chat. The host's panel is closed first (on a
  // phone it covers the call).
  await panel.getByRole('button', { name: 'Close' }).click()
  await call(ada).getByRole('button', { name: 'Whiteboard', exact: true }).click()
  await expect(ada.locator('.call-board-canvas canvas.interactive')).toBeVisible({ timeout: 30_000 })
  await tool(ada, 'ellipse')
  await drag(ada, [0.45, 0.4], [0.7, 0.65])
  await expect.poll(() => boardOf(dan), { timeout: 20_000 }).toEqual(['ellipse'])
  await expect(call(ben).getByRole('button', { name: 'Clear the whiteboard' })).toHaveCount(0)
  await ada.getByRole('button', { name: 'Save to the chat' }).click()
  await expect(ada.getByText('Whiteboard saved to the chat')).toBeVisible({ timeout: 20_000 })
  await ada.getByRole('button', { name: 'Clear the whiteboard' }).click()
  for (const p of [ada, dan]) await expect.poll(() => boardOf(p), { timeout: 20_000 }).toEqual([])
  // Dan did not open the board: hiding it is his own choice, and it must
  // survive reopening the call while Ada still has the board open.
  await call(dan).getByRole('button', { name: 'Hide the whiteboard' }).click()
  await call(dan).getByRole('button', { name: 'Minimise the call' }).click()
  await dan.getByRole('button', { name: 'Open the call', exact: true }).click()
  await expect(call(dan).getByRole('button', { name: 'Whiteboard', exact: true })).toHaveAttribute('aria-pressed', 'false')
  await expect(dan.locator('.call-board')).toHaveCount(0)
  await expect(dan.locator('.call-stage')).toBeVisible()
  await expect(ada.locator('.call-board')).toBeVisible()
  await call(dan).getByRole('button', { name: 'Whiteboard', exact: true }).click()
  await expect(dan.locator('.call-board')).toBeVisible()
  // Ada opened it: closing it closes it for everyone.
  await call(ada).getByRole('button', { name: 'Hide the whiteboard' }).click()
  for (const p of [ada, dan]) await expect(p.locator('.call-board')).toHaveCount(0)
  await call(ada).getByRole('button', { name: 'Breakout rooms' }).click()

  // At random into two rooms with a one-minute timer: everyone but the
  // host placed, two and two; the time shows; at its end all come back.
  await panel.getByLabel('Rooms').fill('2')
  await panel.getByLabel('At random').check()
  await panel.getByLabel('Timer (minutes)').fill('1')
  await panel.getByRole('button', { name: 'Open rooms' }).click()
  // Check the host's actual draw, then each connection in that same order.
  // Two people in each room alone wouldn't detect a pair of swapped seats.
  const assigned = await Promise.all(names.slice(1).map((who) =>
    panel.getByLabel(`Room for ${who} ${tag}`, { exact: true }).inputValue({ timeout: 30_000 })))
  expect([...assigned].sort()).toEqual(['1', '1', '2', '2'])
  const rooms = () => Promise.all(people.map(({ page }) => lkRoom(page)))
  await expect.poll(rooms, { timeout: 30_000 }).toEqual([main, ...assigned.map((n) => `${main}-r${n}`)])
  await Promise.all(assigned.map((n, i) =>
    expect(call(people[i + 1].page).getByRole('status').filter({ hasText: new RegExp(`Room ${n}\\s*[01]:\\d\\d`) })).toBeVisible()))
  await shot(ben, info, 'bb6-timer')
  await expect.poll(rooms, { timeout: 100_000, intervals: [2_000] }).toEqual(people.map(() => main))

  if (!isPhone(info)) await shot(ada, info, 'bb7-back')
  for (const p of people) await p.ctx.close()
})
