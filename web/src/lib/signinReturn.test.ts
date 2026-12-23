// Where signing in comes back to (signinReturn.ts), by each way that
// leaves the page: once each, never an old one, never another site.
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { keepForMail, keepForSwitch, restoreReturn, returnFromMail, returnFromSwitch, returnFromTrip, returnPath } from './signinReturn'

const at = () => location.pathname + location.search
const go = (to: string) => history.replaceState(null, '', to)

beforeEach(() => {
  sessionStorage.clear()
  localStorage.clear()
  go('/')
})
afterEach(() => vi.useRealTimers())

test('a refused round trip comes back to the link', () => {
  go('/spaces/garden/lists/31?item=4')
  expect(returnPath()).toBe('/spaces/garden/lists/31?item=4')
  go('/?sso=cancelled')
  returnFromTrip()
  expect(at()).toBe('/spaces/garden/lists/31?item=4')
  go('/?sso=cancelled')
  returnFromTrip()
  expect(at()).toBe('/')
})

test('a long address keeps its query for the screen it opens', () => {
  const long = '/mail/compose?uri=' + 'x'.repeat(3000)
  go(long)
  expect(returnPath()).toBe('/mail/compose')
  go('/mail/compose')
  restoreReturn()
  expect(at()).toBe(long)
})

test('switching account comes back, a plain visit to the start page does not', () => {
  go('/deck/board/7')
  returnPath()
  go('/')
  returnFromSwitch()
  expect(at()).toBe('/')
  go('/deck/board/7')
  keepForSwitch()
  go('/')
  returnFromSwitch()
  expect(at()).toBe('/deck/board/7')
})

test("a mail's link comes back to where the mail was asked for, within the hour", () => {
  go('/forms/3')
  keepForMail()
  go('/')
  returnFromMail()
  expect(at()).toBe('/forms/3')
  keepForMail()
  go('/')
  vi.useFakeTimers({ now: Date.now() + 61 * 60_000 })
  returnFromMail()
  expect(at()).toBe('/')
})

test('nothing but an address of this site is followed', () => {
  for (const to of ['//evil.example/x', '/\\\\evil.example', 'https://evil.example', 7]) {
    localStorage.setItem('hearth:signin-return-mailed', JSON.stringify({ to, at: Date.now() }))
    returnFromMail()
    expect(at()).toBe('/')
  }
  localStorage.setItem('hearth:signin-return-mailed', 'not json')
  returnFromMail()
  expect(at()).toBe('/')
})
