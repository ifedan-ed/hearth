// Administration, Meetings (internal/httpapi admin_meetings.go): the eight
// meeting services, each On or Not set up; a service in the server
// settings (this run's plugNmeet) is read-only, a service not set up names its
// settings, Zoom, Google Meet, Teams and Webex their callback to register with a
// Copy button, and a server that is on (Talk's LiveKit, when the run has
// one: E2E_CALLS) passes its connection test. A service can be set up
// from the page (its secrets never shown again; applied at the next
// start): desktop saves and removes BigBlueButton's settings, the other
// projects (which share the server) see a bad address refused and the
// Discard question, changing nothing. For admins only. Desktop, phone and
// iPhone (WebKit). Screenshots meetings-*.
import { expect, test, type Locator, type Page } from '@playwright/test'
import { adminPassword, makeUser, password, shot, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

const SERVICES = ['Hearth Talk', 'BigBlueButton', 'Jitsi Meet', 'plugNmeet', 'Zoom', 'Google Meet', 'Microsoft Teams', 'Webex']

// testConnection presses Test connection and waits for its answer. The
// server spaces one service's tests by a few seconds and the projects run
// at once against one server, so a "tested a moment ago" is waited out.
async function testConnection(page: Page, card: Locator) {
  for (let i = 0; i < 6; i++) {
    await card.getByRole('button', { name: 'Test connection' }).click()
    const answer = card.getByRole('status')
    const busy = card.getByRole('alert').filter({ hasText: 'Tested a moment ago' })
    await expect(answer.or(busy)).toBeVisible({ timeout: 15_000 })
    if (await answer.isVisible()) return answer
    await page.waitForTimeout(5_500)
  }
  throw new Error('the connection test stayed busy')
}

test('admin: the meeting services and a connection test', async ({ page }, info) => {
  const policy = watchPolicy(page)
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/meetings')
  await expect(page.getByRole('heading', { name: 'Meetings', level: 1 })).toBeVisible()
  for (const name of SERVICES) {
    await expect(page.getByRole('region', { name })).toBeVisible()
  }
  // Only the longest meeting is typed on the page itself: a service's
  // settings are edited in a dialog.
  await expect(page.getByRole('main').getByRole('textbox')).toHaveCount(1)

  // plugNmeet is in this run's server settings (scripts/e2e-server.sh), at
  // a server that is not there: On, its address, read-only here.
  const pnm = page.getByRole('region', { name: 'plugNmeet' })
  await expect(pnm.getByText('On', { exact: true })).toBeVisible()
  await expect(pnm.getByText('https://plugnmeet.hearth.invalid')).toBeVisible()
  await expect(pnm.getByText('Server settings', { exact: true })).toBeVisible()
  await expect(pnm.getByRole('button', { name: 'Test connection' })).toBeVisible()
  await expect(pnm.getByRole('button', { name: /^(Set up|Change)$/ })).toHaveCount(0)
  // Neither BigBlueButton, Jitsi Meet nor a provider's app is set up.
  const bbb = page.getByRole('region', { name: 'BigBlueButton' })
  await expect(bbb.getByText('BIGBLUEBUTTON_URL, BIGBLUEBUTTON_SECRET_FILE')).toBeVisible()
  await expect(bbb.getByRole('button', { name: 'Test connection' })).toHaveCount(0)
  const zoom = page.getByRole('region', { name: 'Zoom' })
  await expect(zoom.getByText('CONFERENCE_ZOOM_CLIENT_ID, CONFERENCE_ZOOM_CLIENT_SECRET_FILE')).toBeVisible()
  const callback = zoom.getByLabel('Zoom callback')
  await expect(callback).toHaveText(/^https?:\/\/[^/]+\/api\/v1\/meeting-connections\/zoom\/callback$/)
  await expect(zoom.getByRole('button', { name: 'Copy' })).toBeVisible()

  const talk = page.getByRole('region', { name: 'Hearth Talk' })
  if (process.env.E2E_CALLS_PORT) {
    await expect(talk.getByText('On', { exact: true })).toBeVisible()
    await expect(talk.getByText(`ws://127.0.0.1:${process.env.E2E_CALLS_PORT}`)).toBeVisible()
    const answer = await testConnection(page, talk)
    await expect(answer.getByText('OK', { exact: true })).toBeVisible()
    await expect(answer.getByText(/^\d+ ms$/)).toBeVisible()
  } else {
    await expect(talk.getByText('Not set up', { exact: true })).toBeVisible()
    await expect(talk.getByText(/CALLS_LIVEKIT_URL/)).toBeVisible()
  }
  // Nothing on the page is wider than the screen (a phone's 320 to 430 px).
  const over = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
  expect(over).toBeLessThanOrEqual(0)
  await shot(page, info, 'meetings-1')
  expect(policy).toEqual([])
})

test('admin: setting up a meeting service', async ({ page }, info) => {
  const policy = watchPolicy(page)
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/meetings')
  if (info.project.name === 'desktop') {
    const bbb = page.getByRole('region', { name: 'BigBlueButton' })
    await bbb.getByRole('button', { name: 'Set up' }).click()
    const dialog = page.getByRole('dialog', { name: 'BigBlueButton' })
    await dialog.getByLabel('Server address').fill('https://bbb.example.org')
    const secret = 'a-sample-shared-secret-for-the-test'
    await dialog.getByRole('textbox', { name: 'Shared secret' }).fill(secret)
    await shot(page, info, 'meetings-2-setup')
    await dialog.getByRole('button', { name: 'Save' }).click()
    await expect(dialog).toBeHidden()
    await expect(bbb.getByText('Applies after restart')).toBeVisible()
    await expect(bbb.getByText('Not set up', { exact: true })).toBeVisible()
    await expect(page.getByText(secret)).toHaveCount(0)
    // Again: the address shown, the secret only as saved.
    await bbb.getByRole('button', { name: 'Change' }).click()
    await expect(dialog.getByLabel('Server address')).toHaveValue('https://bbb.example.org')
    await expect(dialog.getByRole('textbox', { name: 'Shared secret' })).toHaveValue('')
    await expect(dialog.getByRole('textbox', { name: 'Shared secret' })).toHaveAttribute('placeholder', 'Saved')
    await dialog.getByRole('button', { name: 'Remove', exact: true }).click()
    await page.getByRole('dialog', { name: 'Remove' }).getByRole('button', { name: 'Remove' }).click()
    await expect(dialog).toBeHidden()
    await expect(bbb.getByRole('button', { name: 'Set up' })).toBeVisible()
    await expect(bbb.getByText('Applies after restart')).toHaveCount(0)
  } else {
    const jitsi = page.getByRole('region', { name: 'Jitsi Meet' })
    await jitsi.getByRole('button', { name: 'Set up' }).click()
    const dialog = page.getByRole('dialog', { name: 'Jitsi Meet' })
    await dialog.getByLabel('Server address').fill('http://jitsi.example.org')
    await dialog.getByRole('button', { name: 'Save' }).click()
    await expect(dialog.getByRole('alert')).toContainText('JITSI_URL')
    await shot(page, info, 'meetings-2-refused')
    await dialog.getByRole('button', { name: 'Close' }).click()
    await page.getByRole('dialog', { name: 'Discard' }).getByRole('button', { name: 'Discard' }).click()
    await expect(dialog).toBeHidden()
    await expect(jitsi.getByRole('button', { name: 'Set up' })).toBeVisible()
  }
  expect(policy).toEqual([])
})

test('someone not an admin cannot read it', async ({ page, baseURL }, info) => {
  const name = unique(info, 'meetnot')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  expect((await page.request.get('/api/v1/admin/meetings')).status()).toBe(403)
  await page.goto('/admin/meetings')
  await expect(page.getByRole('region', { name: 'plugNmeet' })).toHaveCount(0)
})

// The pictures of every service in each state, light and dark, from
// made-up answers (page.route): nothing is saved and no server is asked.
// Not set up (meetings-states-off), set up (meetings-states-on, with
// each account service's form) and failing (meetings-states-failing:
// each server's test failing a different way). Desktop, phone, iPhone.
const ACCOUNT = { zoom: 'ZOOM', google_meet: 'GOOGLE', teams: 'MICROSOFT', webex: 'WEBEX' } as const
const SERVER_SETTINGS: Record<string, string[]> = {
  talk: ['TALK', 'CALLS_LIVEKIT_URL', 'CALLS_LIVEKIT_KEY', 'CALLS_LIVEKIT_SECRET'],
  plugnmeet: ['PLUGNMEET_URL', 'PLUGNMEET_API_KEY_FILE', 'PLUGNMEET_API_SECRET_FILE'],
  bigbluebutton: ['BIGBLUEBUTTON_URL', 'BIGBLUEBUTTON_SECRET_FILE', 'BIGBLUEBUTTON_JOIN_HOSTS'],
  jitsi: ['JITSI_URL', 'JITSI_APP_ID', 'JITSI_APP_SECRET_FILE'],
}

function services(origin: string, on: boolean) {
  const server = (id: string, address: string, extra: Record<string, unknown> = {}) => ({
    id, kind: 'server', on, settings: SERVER_SETTINGS[id], fields: id === 'talk' ? [] : SERVER_SETTINGS[id],
    ...(on ? { address, ...extra } : {}),
  })
  const account = (id: keyof typeof ACCOUNT, people: number, extra: Record<string, unknown> = {}) => {
    const settings = [`CONFERENCE_${ACCOUNT[id]}_CLIENT_ID`, `CONFERENCE_${ACCOUNT[id]}_CLIENT_SECRET_FILE`]
    return {
      id, kind: 'account', on, settings, fields: settings, callback: `${origin}/api/v1/meeting-connections/${id}/callback`,
      ...(on ? { people, ...extra } : {}),
    }
  }
  const saved = (values: Record<string, string>, secrets: string[]) =>
    ({ source: 'saved', saved: { values, secrets, updatedAt: '2026-12-22T09:00:00Z' } })
  return [
    server('talk', 'wss://calls.example.org', { source: 'env' }),
    server('bigbluebutton', 'https://class.example.org',
      saved({ BIGBLUEBUTTON_URL: 'https://class.example.org' }, ['BIGBLUEBUTTON_SECRET_FILE'])),
    server('jitsi', 'https://meet.jit.si', { public: true, restart: true, ...saved({ JITSI_URL: 'https://meet.jit.si' }, []) }),
    server('plugnmeet', 'https://meet.example.org', { source: 'env' }),
    account('zoom', 3, saved({ CONFERENCE_ZOOM_CLIENT_ID: 'Zk3x9-sample' }, ['CONFERENCE_ZOOM_CLIENT_SECRET_FILE'])),
    account('google_meet', 1, { source: 'env' }),
    account('teams', 0, { restart: true, ...saved({ CONFERENCE_MICROSOFT_CLIENT_ID: '11111111-2222-3333-4444-555555555555' }, ['CONFERENCE_MICROSOFT_CLIENT_SECRET_FILE']) }),
    account('webex', 2, saved({ CONFERENCE_WEBEX_CLIENT_ID: 'C0a1b2c3-sample' }, ['CONFERENCE_WEBEX_CLIENT_SECRET_FILE'])),
  ]
}

test('admin: the meeting services in each state, for the pictures', async ({ page, baseURL }, info) => {
  test.skip(!['desktop', 'phone', 'iphone'].includes(info.project.name), 'pictures on desktop, phone and iPhone')
  const origin = new URL(baseURL!).origin
  let on = false
  await page.route('**/api/v1/admin/meetings', (route) => route.fulfill({ json: { services: services(origin, on) } }))
  const failures: Record<string, string> = { talk: 'timeout', plugnmeet: 'refused', bigbluebutton: 'certificate', jitsi: 'unreachable' }
  await page.route('**/api/v1/admin/meetings/*/test', (route) => {
    const id = route.request().url().split('/').at(-2)!
    return route.fulfill({ json: { ok: false, millis: id === 'talk' ? 4000 : 120, problem: failures[id] } })
  })
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/meetings')
  for (const name of SERVICES) await expect(page.getByRole('region', { name }).getByText('Not set up', { exact: true })).toBeVisible()
  await shotThemes(page, info, 'meetings-states-off')

  on = true
  await page.reload()
  for (const name of SERVICES) await expect(page.getByRole('region', { name }).getByText('On', { exact: true })).toBeVisible()
  await expect(page.getByRole('region', { name: 'Jitsi Meet' }).getByText('Public server')).toBeVisible()
  await shotThemes(page, info, 'meetings-states-on')
  // Each account service's form, its saved secret shown only as Saved.
  for (const [id, name] of [['zoom', 'Zoom'], ['teams', 'Microsoft Teams'], ['webex', 'Webex'], ['bigbluebutton', 'BigBlueButton']] as const) {
    await page.getByRole('region', { name }).getByRole('button', { name: 'Change' }).click()
    const dialog = page.getByRole('dialog', { name })
    await expect(dialog.getByRole('textbox', { name: /secret/i })).toHaveValue('')
    await expect(dialog.getByRole('textbox', { name: /secret/i })).toHaveAttribute('placeholder', 'Saved')
    // The form as the screen shows it: a full-page picture would stretch
    // the page under a dialog that stays put.
    for (const scheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme: scheme })
      await page.screenshot({ path: `screenshots/${info.project.name}/meetings-form-${id}-${scheme}.png` })
    }
    await page.emulateMedia({ colorScheme: 'light' })
    await dialog.getByRole('button', { name: 'Close' }).click()
    await expect(dialog).toBeHidden()
  }

  for (const name of ['Hearth Talk', 'plugNmeet', 'BigBlueButton', 'Jitsi Meet']) {
    const card = page.getByRole('region', { name })
    await card.getByRole('button', { name: 'Test connection' }).click()
    await expect(card.getByRole('status')).toBeVisible()
  }
  await expect(page.getByRole('region', { name: 'Hearth Talk' }).getByText('No answer in time')).toBeVisible()
  await expect(page.getByRole('region', { name: 'plugNmeet' }).getByText('Refused')).toBeVisible()
  await expect(page.getByRole('region', { name: 'BigBlueButton' }).getByText('Certificate not trusted')).toBeVisible()
  await expect(page.getByRole('region', { name: 'Jitsi Meet' }).getByText('Could not connect')).toBeVisible()
  await shotThemes(page, info, 'meetings-states-failing')

  // Behind a load balancer: the server a test meeting opened on, and one
  // that people would be sent to but is not listed.
  const card = page.getByRole('region', { name: 'BigBlueButton' })
  for (const [answer, says] of [
    [{ ok: true, millis: 900, host: 'bbb1.class.example.org' }, 'OK'],
    [{ ok: false, millis: 900, problem: 'joinHost', host: 'a-server-with-a-long-name-02.meetings.class.example.org' }, 'Server not listed'],
    [{ ok: false, millis: 300, problem: 'busy' }, 'No server is free']] as const) {
    await page.route('**/api/v1/admin/meetings/bigbluebutton/test', (route) => route.fulfill({ json: answer }), { times: 1 })
    await card.getByRole('button', { name: 'Test connection' }).click()
    await expect(card.getByRole('status')).toContainText(says)
    if ('host' in answer) await expect(card.getByRole('status')).toContainText(answer.host)
    if ('problem' in answer && answer.problem === 'joinHost') await shotThemes(page, info, 'meetings-server-not-listed')
  }
})
