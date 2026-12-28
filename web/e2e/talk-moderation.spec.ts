// A host's say in a call, and reactions (docs/decisions.md, "Talk's calls:
// moderation"), through a real LiveKit (E2E_CALLS=1), in an encrypted group
// call of three: a reaction shows over its sender's tile, the host sees how
// long each has spoken, mutes one person (who may unmute), takes the
// microphone from the others (LiveKit refuses it even past the page, a
// reload brings nothing back, a hand can still be raised), lets one speak
// all the same, and removes one, who comes back only when let in again. A
// direct call has reactions and no host. Screenshots mod0-mod3.
import { chromium, expect, test, type Browser, type Page } from '@playwright/test'
import { chromeArgs, openTalk, person, startWith } from './calls'
import { makeUser, shot, shotThemes, unique, watchPolicy } from './helpers'

test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs the calls (a real LiveKit)')

let chrome: Browser
test.beforeAll(async () => {
  chrome = await chromium.launch({ args: chromeArgs })
})
test.afterAll(async () => {
  await chrome?.close()
})

const tile = (page: Page, id: string) => page.locator(`.call-tile[data-identity="${id}"]:not([data-screen])`)

// speaks gives a page a microphone with a steady tone: the browser's own
// stand-in beeps too briefly for LiveKit to call it speaking.
const speaks = (page: Page) => page.addInitScript(() => {
  const real = navigator.mediaDevices.getUserMedia.bind(navigator.mediaDevices)
  navigator.mediaDevices.getUserMedia = async (c) => {
    if (!c?.audio || c.video) return real(c)
    const ctx = new AudioContext()
    const tone = ctx.createOscillator()
    const out = ctx.createMediaStreamDestination()
    tone.connect(out)
    tone.start()
    return out.stream
  }
})

async function react(page: Page, name: string) {
  await page.getByRole('button', { name: 'React', exact: true }).click()
  await page.getByRole('group', { name: 'Reactions' }).getByRole('button', { name }).click()
}

// sneak has LiveKit's own client send the microphone, past all that the
// page allows, and says whether the server took it.
const sneak = (page: Page) => page.evaluate(async () => {
  const room = (globalThis as unknown as { hearthCall: { localParticipant: { setMicrophoneEnabled(on: boolean): Promise<unknown> } } }).hearthCall
  return room.localParticipant.setMicrophoneEnabled(true).then(() => 'sent', () => 'refused')
})

test('a host mutes, sets what others may use, lets one speak and removes one', async ({ baseURL }, info) => {
  test.setTimeout(300_000)
  const tag = unique(info, 'mod')
  const names = ['Ada', 'Ben', 'Cleo']
  const logins = names.map((n) => `${n.toLowerCase()}${tag}`)
  const users = await Promise.all(logins.map((l, i) => makeUser(baseURL!, l, { displayName: `${names[i]} ${tag}` })))
  const [, benId, cleoId] = users.map((u) => String(u.id))
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const people = await Promise.all(logins.map(async (l) => {
    const p = await person(chrome, baseURL!, l, use)
    if (l === logins[1]) await speaks(p.page)
    await openTalk(p.page)
    return p
  }))
  const [ada, ben, cleo] = people.map((p) => p.page)
  const policies = [ada, ben, cleo].map((p) => watchPolicy(p))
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
  for (const p of [ben, cleo]) {
    const ring = p.getByRole('alertdialog', { name: `Call from ${group}` })
    await expect(ring).toBeVisible({ timeout: 30_000 })
    await ring.getByRole('button', { name: 'Answer' }).click()
  }
  const call = (p: Page) => p.getByRole('dialog', { name: `Call: ${group}` })
  const unmute = (p: Page) => call(p).getByRole('button', { name: 'Unmute', exact: true })
  const mute = (p: Page) => call(p).getByRole('button', { name: 'Mute', exact: true })
  for (const id of [benId, cleoId]) await expect(tile(ada, id)).toBeVisible({ timeout: 30_000 })
  await expect(tile(cleo, benId)).toBeVisible()

  for (const p of [ada, ben, cleo]) await expect(p.getByRole('button', { name: 'React', exact: true })).toBeEnabled()

  // A reaction, over its sender's tile and nobody else's.
  await react(ben, 'Clapping')
  await Promise.all([ada, ben, cleo].map((p, i) => expect(tile(p, benId).getByRole('img', { name: 'Clapping' }), `Ben's reaction, for ${names[i]}`).toBeVisible()))
  await expect(tile(ada, cleoId).getByRole('img', { name: 'Clapping' })).toHaveCount(0)
  // Not shot(), which waits for the page to rest: it is gone by then.
  await ada.screenshot({ path: `screenshots/${info.project.name}/mod0-reaction.png` })
  await expect(ada.locator('.call-reaction')).toHaveCount(0, { timeout: 8_000 })

  // The people, for the host alone.
  await expect(call(ben).getByRole('button', { name: 'People', exact: true })).toHaveCount(0)
  await call(ada).getByRole('button', { name: 'People', exact: true }).click()
  const panel = ada.getByRole('region', { name: 'People' })
  const row = (id: string) => panel.locator(`li[data-who="${id}"]`)
  await expect(panel.locator('li[data-who]')).toHaveCount(3)
  await expect(row(benId)).toContainText(/Spoke 0:0[1-9]/, { timeout: 20_000 })
  await shotThemes(ada, info, 'mod1-people')

  // Mute alone may be undone by the person.
  await row(benId).getByRole('button', { name: `Mute Ben ${tag}` }).click()
  await expect(unmute(ben)).toBeVisible()
  await expect(call(ben).getByText('The host turned off your microphone')).toBeVisible()
  await expect(mute(cleo)).toBeVisible()
  await unmute(ben).click()
  await expect(row(benId).getByRole('button', { name: `Mute Ben ${tag}` })).toBeEnabled()

  // The microphone is the hosts' alone.
  await panel.getByRole('switch', { name: 'Microphone' }).click()
  for (const p of [ben, cleo]) {
    await expect(unmute(p)).toBeVisible()
    await expect(call(p).getByText('The host turned off your microphone')).toBeVisible()
  }
  await expect(mute(ada)).toBeVisible()
  expect(await sneak(cleo)).toBe('refused')
  await unmute(cleo).click()
  await expect(unmute(cleo)).toBeVisible()
  await shot(cleo, info, 'mod2-turned-off')
  await call(cleo).getByRole('button', { name: 'Raise hand' }).click()
  await expect(row(cleoId).getByLabel('Hand raised')).toBeVisible()

  // One may speak all the same.
  await row(benId).getByRole('button', { name: `Actions for Ben ${tag}` }).click()
  await ada.getByRole('menuitemcheckbox', { name: 'May speak' }).click()
  await expect(call(ben).getByText('The host turned off your microphone')).toHaveCount(0)
  await unmute(ben).click()
  await expect(row(benId).getByRole('button', { name: `Mute Ben ${tag}` })).toBeEnabled()

  // A reload gives nothing back.
  await cleo.reload()
  await expect(call(cleo).getByText('The host turned off your microphone')).toBeVisible({ timeout: 30_000 })
  expect(await sneak(cleo)).toBe('refused')

  // Mute everyone, and the microphone for all again.
  await panel.getByRole('button', { name: 'Mute everyone' }).click()
  await expect(unmute(ben)).toBeVisible()
  await expect(mute(ada)).toBeVisible()
  await panel.getByRole('switch', { name: 'Microphone' }).click()
  await expect(call(cleo).getByText('The host turned off your microphone')).toHaveCount(0)
  await unmute(cleo).click()
  await expect(row(cleoId).getByRole('button', { name: `Mute Cleo ${tag}` })).toBeEnabled()

  // Removed: out, not back in by themselves, and back when let in.
  await row(cleoId).getByRole('button', { name: `Actions for Cleo ${tag}` }).click()
  await ada.getByRole('menuitem', { name: 'Remove from the call' }).click()
  await expect(call(cleo).getByText('You were removed from the call')).toBeVisible()
  await expect(call(cleo)).toHaveCount(0, { timeout: 15_000 })
  await expect(row(cleoId)).toHaveCount(0)
  await shot(ada, info, 'mod3-removed')
  // The reload opened Talk itself, not the chat.
  await cleo.getByRole('list', { name: 'Chats' }).getByText(group).click()
  await cleo.getByRole('button', { name: 'Join', exact: true }).first().click()
  await expect(call(cleo).getByText('The host removed you from this call')).toBeVisible()
  await expect(call(cleo)).toHaveCount(0, { timeout: 15_000 })
  await panel.getByRole('button', { name: `Let Cleo ${tag} back in` }).click()
  await cleo.getByRole('button', { name: 'Join', exact: true }).first().click()
  await expect(row(cleoId)).toBeVisible({ timeout: 20_000 })
  for (const p of policies) expect(p).toEqual([])
  for (const p of people) await p.ctx.close()
})

test('a direct call has reactions and nobody hosts it', async ({ baseURL }, info) => {
  test.setTimeout(120_000)
  const tag = unique(info, 'modd')
  const [a, b] = [`ann${tag}`, `bob${tag}`]
  const bob = await makeUser(baseURL!, b, { displayName: `Bob ${tag}` })
  await makeUser(baseURL!, a, { displayName: `Ann ${tag}` })
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const people = await Promise.all([a, b].map((l) => person(chrome, baseURL!, l, use)))
  const [one, two] = people.map((p) => p.page)
  await openTalk(two)
  await openTalk(one)
  await startWith(one, b, `Bob ${tag}`)
  await one.getByRole('button', { name: 'Call', exact: true }).click()
  const ring = two.getByRole('alertdialog', { name: `Call from Ann ${tag}` })
  await expect(ring).toBeVisible({ timeout: 30_000 })
  await ring.getByRole('button', { name: 'Answer' }).click()
  await expect(tile(one, String(bob.id))).toBeVisible({ timeout: 30_000 })
  await two.getByRole('button', { name: 'React', exact: true }).click()
  await two.keyboard.press('ArrowRight')
  await two.keyboard.press('Enter')
  await expect(tile(one, String(bob.id)).getByRole('img', { name: 'Clapping' })).toBeVisible()
  await expect(one.getByRole('button', { name: 'People', exact: true })).toHaveCount(0)
  for (const p of people) await p.ctx.close()
})
