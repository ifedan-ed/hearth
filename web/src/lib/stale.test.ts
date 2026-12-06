// Missing code (lib/stale.ts): one load of the page, then none for a
// minute; none offline.
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { reloadOnce } from './stale'

let reload: () => void

beforeEach(() => {
  sessionStorage.clear()
  reload = vi.fn<() => void>()
})
afterEach(() => vi.unstubAllGlobals())

test('missing code loads the page again once', () => {
  expect(reloadOnce(1_000_000, reload)).toBe(true)
  expect(reload).toHaveBeenCalledTimes(1)
  // Still missing after the load: no second one, the caller shows the failure.
  expect(reloadOnce(1_030_000, reload)).toBe(false)
  expect(reload).toHaveBeenCalledTimes(1)
  // A later deploy, minutes on: once more.
  expect(reloadOnce(1_090_000, reload)).toBe(true)
  expect(reload).toHaveBeenCalledTimes(2)
})

test('offline, the page is not loaded again', () => {
  vi.stubGlobal('navigator', { onLine: false })
  expect(reloadOnce(Date.now(), reload)).toBe(false)
  expect(reload).not.toHaveBeenCalled()
})
