// Talk's phone dial-in, set in Administration > Talk and used without a
// restart (internal/talk dialin_settings.go), at desktop and phone size:
// the admin enters two numbers and the provider's addresses and saves;
// an event's new meeting then carries "Join by phone" with the numbers
// and its PIN in its description; the meeting's page shows the numbers
// (each dials and keys the PIN) and the PIN in threes; a phone caller,
// as Hearth's dial-in agent reports them (signed with LiveKit's key pair,
// as the agent signs), keys the PIN and waits in the lobby as
// "Phone ···0001", and the organiser lets them in. LiveKit must have the
// trunk and dispatch rule after saving and neither after turning it off.
// The real chain with a phone is TestTalkDialInChain. Screenshots d0-d3.
import { createHash, createHmac } from 'node:crypto'
import { expect, request, test } from '@playwright/test'
import { adminPassword, api, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1: dial-in needs calls (a real LiveKit)')

function token(grant: Record<string, unknown>) {
  const b64 = (o: unknown) => Buffer.from(JSON.stringify(o)).toString('base64url')
  const now = Math.floor(Date.now() / 1000)
  const claims = { iss: 'e2e-calls', exp: now + 60, ...grant }
  const head = `${b64({ alg: 'HS256', typ: 'JWT' })}.${b64(claims)}`
  return `${head}.${createHmac('sha256', process.env.E2E_CALLS_SECRET!).update(head).digest('base64url')}`
}

// Hearth keeps the settings even if LiveKit is unavailable. Check the
// actual provider as well, so an unavailable SIP store fails the test.
async function provisioned() {
  const root = `http://127.0.0.1:${process.env.E2E_CALLS_PORT}/twirp/livekit.SIP/`
  const list = async (method: string) => {
    const res = await fetch(root + method, {
      method: 'POST', body: '{}', redirect: 'error', signal: AbortSignal.timeout(10_000),
      headers: { Authorization: `Bearer ${token({ sip: { admin: true } })}`, 'Content-Type': 'application/json' },
    })
    expect(res.status, method).toBe(200)
    const { items } = await res.json() as { items?: { name: string; sip_trunk_id?: string }[] }
    return (items ?? []).filter((item) => item.name === 'hearth-dialin')
  }
  return { trunks: await list('ListSIPInboundTrunk'), rules: await list('ListSIPDispatchRule') }
}

// Each project shares the throwaway server. Restore dial-in to off
// even on failure, before the next browser or spec starts.
test.afterEach(async ({ baseURL }) => {
  const admin = await api(baseURL!, 'admin', adminPassword())
  try {
    await admin.call('POST', '/auth/confirm', { password: adminPassword() })
    await admin.call('PUT', '/admin/talk/dialin', { numbers: [], trunkAddresses: [] })
    expect(await provisioned()).toEqual({ trunks: [], rules: [] })
  } finally {
    await admin.dispose()
  }
})

// agent sends what Hearth's dial-in agent sends about a caller, signed
// as LiveKit signs its webhooks: a token of the key whose sha256 claim is
// the body's.
async function agent(baseURL: string, what: 'pin' | 'wait', body: Record<string, string>) {
  const raw = JSON.stringify(body)
  const tok = token({ sha256: createHash('sha256').update(raw).digest('base64') })
  const ctx = await request.newContext({ baseURL })
  const res = await ctx.post(`/api/v1/talk/dialin/${what}`, { data: raw, headers: { Authorization: `Bearer ${tok}`, 'Content-Type': 'application/webhook+json' } })
  expect(res.status(), await res.text()).toBe(200)
  const out = (await res.json()) as { state: string }
  await ctx.dispose()
  return out
}

test('phone dial-in: set by the admin, in the invitation, on the page, a caller in the lobby', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(120_000)
  // The admin's page: two numbers and the provider's addresses.
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/talk')
  const dial = page.getByRole('region', { name: 'Phone dial-in' })
  await dial.scrollIntoViewIfNeeded()
  await dial.getByLabel('Label').first().fill('United States')
  await dial.getByLabel('Number').first().fill('+1 555 010 0000')
  await dial.getByRole('button', { name: 'Number', exact: true }).click()
  await dial.getByLabel('Label').nth(1).fill('Nigeria')
  await dial.getByLabel('Number').nth(1).fill('+2342012345678')
  await dial.getByLabel('Provider addresses').fill('54.172.60.0/30\n192.0.2.10')
  await shot(page, info, 'd0-admin-dial-in')
  await dial.getByRole('button', { name: 'Save' }).click()
  // Saved as stored: the number tidied, the address as a range.
  await expect(dial.getByLabel('Number').first()).toHaveValue('+15550100000')
  await expect(dial.getByLabel('Provider addresses')).toHaveValue('54.172.60.0/30\n192.0.2.10/32')
  const { trunks, rules } = await provisioned()
  expect(trunks).toMatchObject([{
    sip_trunk_id: expect.any(String), numbers: ['+15550100000', '+2342012345678'],
    allowed_addresses: ['54.172.60.0/30', '192.0.2.10/32'],
  }])
  expect(rules).toMatchObject([{
    trunk_ids: [trunks[0].sip_trunk_id], hide_phone_number: true,
    rule: { dispatch_rule_individual: { room_prefix: 'hearth-dial' } },
  }])

  // An event with a new meeting: the invitation's text has the numbers
  // and the meeting's PIN.
  const ada = unique(info, 'dial')
  await makeUser(baseURL!, ada, { displayName: 'Ada Organiser', email: `${ada}@example.org` })
  const a = await api(baseURL!, ada, password)
  const cal = (await a.call('GET', '/pim/collections?kind=calendar')).collections[0].id as number
  const day = new Date(Date.now() + 7 * 86_400_000).toISOString().slice(0, 10)
  const title = `Dial ${ada}`
  const ev = await a.call('POST', `/pim/calendars/${cal}/events`, { title, start: `${day}T10:00:00`, end: `${day}T11:00:00`, timeZone: 'UTC', talkMeeting: 'new' })
  const desc = ev.description as string
  const m = /Join by phone: \+15550100000 \(United States\) or \+2342012345678 \(Nigeria\), PIN (\d{3}) (\d{3}) (\d{3}) then #/.exec(desc)
  expect(m, desc).not.toBeNull()
  const pin = m!.slice(1, 4).join('')

  // The meeting's page, as a guest sees it.
  const { defaultBrowserType: _, ...opts } = info.project.use as Record<string, unknown> & { defaultBrowserType?: string }
  const guestCtx = await browser.newContext({ ...opts, baseURL })
  const guest = await guestCtx.newPage()
  await guest.goto(`/meet/${ev.talkMeeting}`)
  const phone = guest.getByRole('region', { name: 'Join by phone' })
  await phone.scrollIntoViewIfNeeded()
  await expect(phone.getByText(`${pin.slice(0, 3)} ${pin.slice(3, 6)} ${pin.slice(6)} #`)).toBeVisible()
  await expect(phone.getByRole('link', { name: '+15550100000' })).toHaveAttribute('href', `tel:+15550100000,,,${pin}%23`)
  await expect(phone.getByRole('link', { name: '+2342012345678' })).toBeVisible()
  await shot(guest, info, 'd1-meeting-page')
  await guestCtx.close()

  // A phone caller keys the PIN and waits in the lobby; the organiser
  // sees them there and lets them in.
  const caller = { room: `hearth-dial_0001_${ada}`.slice(0, 60), identity: `sip_${createHash('sha256').update(ada).digest('hex').slice(0, 16)}`, name: 'Phone 0001' }
  expect((await agent(baseURL!, 'pin', { ...caller, pin })).state).toBe('waiting')
  const orgCtx = await browser.newContext({ ...opts, baseURL })
  const org = await orgCtx.newPage()
  await signIn(org, ada, password)
  await signedIn(org)
  await org.goto(`/meet/${ev.talkMeeting}`)
  const lobby = org.getByRole('region', { name: 'Waiting to join' })
  await expect(lobby.getByRole('button', { name: 'Let Phone ···0001 in' })).toBeVisible({ timeout: 15_000 })
  await shot(org, info, 'd2-lobby-phone')
  await lobby.getByRole('button', { name: 'Let Phone ···0001 in' }).click()
  await expect(lobby.getByRole('button', { name: 'Let Phone ···0001 in' })).toHaveCount(0)
  expect((await agent(baseURL!, 'wait', caller)).state).toBe('in')
  await shot(org, info, 'd3-let-in')
  await orgCtx.close()
  await a.dispose()
})
