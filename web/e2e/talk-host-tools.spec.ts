// What else a host has in a call (docs/decisions.md, "Talk's calls: lock,
// polls, who draws"), through a real LiveKit (E2E_CALLS=1), in an encrypted
// group call: a poll is asked, voted in, and closed with its results on
// every screen and in the chat; the whiteboard is kept to the hosts and
// given back; a locked call turns somebody new away, lets back in who was
// there, and opens again. Screenshots tools0-tools5.
import { chromium, expect, test, type Browser, type Page } from '@playwright/test'
import { chromeArgs, openTalk, person } from './calls'
import { makeUser, shot, shotThemes, unique, watchPolicy } from './helpers'

test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs the calls (a real LiveKit)')

let chrome: Browser
test.beforeAll(async () => {
  chrome = await chromium.launch({ args: chromeArgs })
})
test.afterAll(async () => {
  await chrome?.close()
})

// drawn is what this page holds of the board; stroke draws a rectangle.
const drawn = (page: Page) => page.evaluate(() => (globalThis as unknown as { hearthBoard: () => string[] }).hearthBoard().length)
// Its place is part of the canvas, right of the properties on a computer.
async function stroke(page: Page, x: number, allowed = true) {
  const canvas = page.locator('.call-board-canvas canvas.interactive')
  await expect(canvas).toBeVisible({ timeout: 30_000 })
  if (allowed) await page.locator('.call-board label:has([data-testid="toolbar-rectangle"])').click()
  const b = (await canvas.boundingBox())!
  await page.mouse.move(b.x + b.width * x, b.y + b.height * 0.4)
  await page.mouse.down()
  await page.mouse.move(b.x + b.width * (x + 0.08), b.y + b.height * 0.5, { steps: 8 })
  await page.mouse.up()
}

test('a host asks a poll, keeps the whiteboard to the hosts and locks the call', async ({ baseURL }, info) => {
  test.setTimeout(300_000)
  const tag = unique(info, 'tools')
  const names = ['Ada', 'Ben', 'Cleo', 'Dan']
  const logins = names.map((n) => `${n.toLowerCase()}${tag}`)
  await Promise.all(logins.map((l, i) => makeUser(baseURL!, l, { displayName: `${names[i]} ${tag}` })))
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const people = await Promise.all(logins.map(async (l) => {
    const p = await person(chrome, baseURL!, l, use)
    await openTalk(p.page)
    return p
  }))
  const [ada, ben, cleo, dan] = people.map((p) => p.page)
  const policies = people.map((p) => watchPolicy(p.page))
  const group = `Seminar ${tag}`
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
  await ada.getByRole('button', { name: 'Call', exact: true }).click()
  const call = (p: Page) => p.getByRole('dialog', { name: `Call: ${group}` })
  const ring = (p: Page) => p.getByRole('alertdialog', { name: `Call from ${group}` })
  for (const p of [ben, cleo]) {
    await expect(ring(p)).toBeVisible({ timeout: 30_000 })
    await ring(p).getByRole('button', { name: 'Answer' }).click()
  }
  await expect(ada.locator('.call-tile')).toHaveCount(3, { timeout: 30_000 })
  const press = (p: Page, name: string) => call(p).getByRole('button', { name, exact: true }).click()
  const polls = (p: Page) => p.getByRole('region', { name: 'Polls' })

  // Polls: a host's alone to ask, then everyone's.
  await expect(call(ben).getByRole('button', { name: 'Whiteboard', exact: true })).toBeEnabled()
  await expect(call(ben).getByRole('button', { name: 'Polls', exact: true })).toHaveCount(0)
  await press(ada, 'Polls')
  await polls(ada).getByLabel('Question').fill('Where do we meet next?')
  await polls(ada).getByLabel('Choice 1').fill('Here')
  await polls(ada).getByLabel('Choice 2').fill('Online')
  await shot(ada, info, 'tools0-ask')
  await polls(ada).getByRole('button', { name: 'Ask', exact: true }).click()
  for (const p of [ben, cleo]) {
    await expect(p.getByRole('log', { name: 'Messages in the call' })).toContainText('Where do we meet next?')
    if (p === ben) await shot(p, info, 'tools1-asked')
    await p.getByRole('button', { name: 'Vote', exact: true }).click()
    await expect(p.getByRole('log', { name: 'Messages in the call' })).toHaveCount(0)
    await polls(p).getByRole('radio', { name: p === ben ? 'Here' : 'Online' }).check()
    await polls(p).getByRole('button', { name: 'Vote', exact: true }).click()
    await expect(polls(p).getByRole('button', { name: 'Voted' })).toBeVisible()
  }
  await expect(polls(ada)).toContainText('2 people voted')
  // Ben thinks again.
  await polls(ben).getByRole('radio', { name: 'Online' }).check()
  await polls(ben).getByRole('button', { name: 'Change vote' }).click()
  await expect(polls(ada)).toContainText('2 (100%)')
  await expect(polls(ada)).toContainText('2 people voted')
  await shot(ada, info, 'tools1-votes')
  await polls(ada).getByRole('button', { name: 'Close and share results' }).click()
  for (const p of [ben, cleo]) await expect(polls(p)).toContainText('2 (100%)')
  await expect(polls(cleo)).toContainText(`Ben ${tag}`)
  await shotThemes(cleo, info, 'tools2-results')
  for (const p of [ada, ben, cleo]) await polls(p).getByRole('button', { name: 'Close', exact: true }).click()

  // The whiteboard: everyone draws, then the hosts alone, then everyone.
  await press(ada, 'Whiteboard')
  await stroke(ada, 0.5)
  await expect.poll(() => drawn(ben), { timeout: 30_000 }).toBe(1)
  await stroke(ben, 0.62)
  await expect.poll(() => drawn(ada)).toBe(2)
  await ada.getByRole('button', { name: 'Let only hosts draw' }).click()
  await expect(ben.getByText('Only hosts draw')).toBeVisible()
  await expect(ben.getByRole('button', { name: 'Let everyone draw' })).toHaveCount(0)
  await stroke(ben, 0.74, false)
  await stroke(ada, 0.74)
  await expect.poll(() => drawn(ben)).toBe(3)
  expect(await drawn(ada)).toBe(3)
  await shot(ben, info, 'tools3-hosts-draw')
  await ada.getByRole('button', { name: 'Let everyone draw' }).click()
  await expect(ben.getByText('Only hosts draw')).toHaveCount(0)
  await stroke(ben, 0.86)
  await expect.poll(() => drawn(ada)).toBe(4)
  await press(ada, 'Hide the whiteboard')

  // Locked: everyone sees it, Dan is turned away, Cleo comes back.
  await press(ada, 'People')
  const panel = ada.getByRole('region', { name: 'People' })
  await panel.getByRole('switch', { name: 'Lock the call' }).click()
  for (const p of [ada, ben, cleo]) await expect(call(p).getByText('Locked', { exact: true })).toBeVisible()
  await shotThemes(ada, info, 'tools4-locked')
  await dan.getByRole('list', { name: 'Chats' }).getByText(group).click()
  const join = (p: Page) => p.getByRole('button', { name: 'Join', exact: true }).first().click()
  if (await ring(dan).isVisible()) await ring(dan).getByRole('button', { name: 'Answer' }).click()
  else await join(dan)
  await expect(call(dan).getByText('The host locked this call. Nobody new can join.')).toBeVisible()
  await shot(dan, info, 'tools5-turned-away')
  await expect(call(dan)).toHaveCount(0, { timeout: 15_000 })
  await press(cleo, 'Leave')
  await expect(call(cleo)).toHaveCount(0, { timeout: 15_000 })
  // The chat has the poll's results.
  await cleo.getByRole('list', { name: 'Chats' }).getByText(group).click()
  await expect(cleo.getByText('2 people voted', { exact: true })).toBeVisible()
  await join(cleo)
  await expect(call(cleo).getByText('Locked', { exact: true })).toBeVisible({ timeout: 30_000 })
  await panel.getByRole('switch', { name: 'Lock the call' }).click()
  await expect(call(ben).getByText('Locked', { exact: true })).toHaveCount(0)
  await join(dan)
  await expect(panel.locator('li[data-who]')).toHaveCount(4, { timeout: 30_000 })
  for (const p of policies) expect(p).toEqual([])
  for (const p of people) await p.ctx.close()
})
