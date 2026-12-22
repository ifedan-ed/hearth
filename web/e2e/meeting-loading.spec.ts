// Check what the browser asks for, independently of the size budgets.
// A knock at the door must leave the call client unloaded until admission.
import { readFileSync } from 'node:fs'
import { expect, test } from '@playwright/test'
import { makeUser, openApp, password, signIn, signedIn, unique, watchPolicy } from './helpers'

test('Calendar, Appointments and the meeting lobby load on demand without the call client', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  // Several screens have an Editor. Use the same build manifest as the
  // server so we can identify Calendar's own chunk by source file.
  const path = new URL('../../internal/web/dist/.vite/manifest.json', import.meta.url)
  const manifest: Record<string, { file: string; isDynamicEntry?: boolean }> = JSON.parse(readFileSync(path, 'utf8'))
  const chunk = (source: string) => {
    const entry = manifest['src/screens/' + source]
    expect(entry, source).toMatchObject({ isDynamicEntry: true })
    return '/' + entry.file
  }
  const calendar = chunk('calendar/Calendar.tsx')
  const editor = chunk('calendar/Editor.tsx')
  const appointments = chunk('appointments/Appointments.tsx')
  const meeting = chunk('meet/Meeting.tsx')
  const media = [chunk('talk/call/live.ts'), chunk('talk/call/LiveView.tsx')]
  const assets = new Set<string>()
  const joins: string[] = []
  page.on('request', (request) => {
    const { pathname } = new URL(request.url())
    if (pathname.startsWith('/assets/')) assets.add(pathname)
    const join = pathname.match(/^\/api\/v1\/talk\/meet\/[^/]+\/(call|plugnmeet)$/)
    if (join && request.method() === 'POST') joins.push(join[1])
  })

  const who = unique(info, 'lazy')
  await makeUser(baseURL!, who, { email: `${who}@hearth.test` })
  await signIn(page, who, password)
  await signedIn(page)
  expect(assets).not.toContain(calendar)
  await openApp(page, 'Calendar')
  const create = page.getByRole('main').getByRole('button', { name: 'New event' })
  await expect(create).toBeEnabled()
  expect(assets).toContain(calendar)
  expect(assets).not.toContain(editor)
  await create.click()
  const dialog = page.getByRole('dialog', { name: 'New event' })
  await dialog.getByLabel('Title').fill('Review')
  await dialog.getByRole('button', { name: 'Save', exact: true }).first().click()
  await expect(dialog).toBeHidden()
  expect(assets).toContain(editor)
  expect(assets).not.toContain(appointments)
  await openApp(page, 'Appointments')
  await page.getByRole('button', { name: 'New page' }).click()
  await expect(page.getByRole('group', { name: 'How to meet' })).toBeVisible()
  expect(assets).toContain(appointments)
  expect(assets).not.toContain(meeting)

  // The same public page can lead to either provider. Answer only its
  // view and lobby calls, even on a runner with no media server.
  const link = '/meet/abcdefghijklmnopqrstuv'
  const api = '/api/v1/talk' + link
  let provider: string | undefined = 'plugnmeet'
  await page.route((url) => url.pathname.startsWith(api), (route) => {
    const action = new URL(route.request().url()).pathname.slice(api.length)
    if (!action) return route.fulfill({ json: {
      title: 'Review', startsAt: '2027-01-05T10:00:00Z', organiser: 'Alex', me: 'Gail',
      calls: true, door: false, ended: false, admits: false, organising: false, untilSet: false, lobby: 'ask', provider,
    } })
    if (action === '/call') return route.fulfill({ status: 409, json: { code: 'talk_meeting_lobby' } })
    return route.abort()
  })
  await page.goto(link)
  await expect(page.getByRole('button', { name: 'Join', exact: true })).toBeVisible()
  expect(assets).toContain(meeting)
  provider = undefined
  await page.reload()
  const join = page.getByRole('button', { name: 'Join with audio only' })
  await expect(join).toBeEnabled()
  expect(joins).toEqual([])
  await join.click()
  await expect(page.getByText('Waiting for someone to let you in')).toBeVisible()
  await page.getByRole('button', { name: 'Cancel' }).click()
  await expect(join).toBeEnabled()
  expect(new Set(joins)).toEqual(new Set(['call']))
  expect([...assets].filter((a) => media.includes(a) || a.startsWith('/assets/livekit-client.e2ee.worker-'))).toEqual([])
  expect(policy).toEqual([])
})
