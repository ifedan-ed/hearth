// Missing code (lib/stale.ts): one load of the page, then none for a
// minute; offline, once the network is back. A newer build: the next move to another screen
// loads it, once, when nothing on the page would be lost.
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { cleanAddress, forTests, holdPage, isMissingCode, reloadOnce, seenBuild, takeNavigation, watchCode, whenBack } from './stale'

// The page's data element names the build the page is (internal/web).
function setOwnBuild(build: string) {
  document.getElementById('boot')?.remove()
  const el = document.body.appendChild(document.createElement('script'))
  el.id = 'boot'
  el.type = 'application/json'
  el.dataset.build = build
}

let reload: () => void

beforeEach(() => {
  sessionStorage.clear()
  forTests()
  reload = vi.fn<() => void>()
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  document.body.replaceChildren()
  history.replaceState(null, '', '/')
})

test('missing code loads the page again once', () => {
  expect(reloadOnce(1_000_000, reload)).toBe(true)
  expect(reload).toHaveBeenCalledTimes(1)
  // Asked again while that load is under way (several parts wanted the
  // same file): the same load, not a failure to show.
  expect(reloadOnce(1_000_100, reload)).toBe(true)
  expect(reload).toHaveBeenCalledTimes(1)
  // The page that came: still missing, so no second load, and the
  // caller shows the failure.
  forTests()
  expect(reloadOnce(1_030_000, reload)).toBe(false)
  expect(reload).toHaveBeenCalledTimes(1)
  // A later deploy, minutes on: once more.
  expect(reloadOnce(1_090_000, reload)).toBe(true)
  expect(reload).toHaveBeenCalledTimes(2)
})

test('code stopped by leaving the page never loads it again over the leave', () => {
  watchCode()
  window.dispatchEvent(new Event('beforeunload'))
  // The fetches the leave stopped: part of the leave, nothing to show.
  expect(reloadOnce(1_000_000, reload)).toBe(true)
  expect(reload).not.toHaveBeenCalled()
  // The page stayed (its own question kept it) and is used again: a
  // fetch that fails now is missing code once more.
  window.dispatchEvent(new Event('pointerdown'))
  expect(reloadOnce(1_000_000, reload)).toBe(true)
  expect(reload).toHaveBeenCalledTimes(1)
})

test('offline, the load is asked for and waits for the network (whenBack)', () => {
  vi.stubGlobal('navigator', { onLine: false })
  expect(reloadOnce(Date.now(), reload)).toBe(true)
  expect(reload).toHaveBeenCalledTimes(1)
})

test('each engine\'s words for code that could not be fetched are known', () => {
  for (const m of [
    'Importing a module script failed.', // Safari
    'Failed to fetch dynamically imported module: https://cloud.example/assets/Composer-hqf8Rk_m.js', // Chrome
    'error loading dynamically imported module: https://cloud.example/assets/Composer-hqf8Rk_m.js', // Firefox
    'Unable to preload CSS for /assets/Composer-95Xy5lqv.css', // Vite
  ]) expect(isMissingCode(new TypeError(m)), m).toBe(true)
  expect(isMissingCode(new TypeError("undefined is not an object (evaluating 'a.b')"))).toBe(false)
  expect(isMissingCode(null)).toBe(false)
  expect(isMissingCode({ message: { text: 'imported module' } })).toBe(false)
})

test('the mark of a fresh load leaves the address, the rest stays', () => {
  history.replaceState(null, '', '/mail?open=7&_fresh=1#top')
  cleanAddress()
  expect(location.pathname + location.search + location.hash).toBe('/mail?open=7#top')
  cleanAddress()
  expect(location.pathname + location.search + location.hash).toBe('/mail?open=7#top')
})

test('a newer build is loaded at the next move', () => {
  const load = vi.fn<(to: string) => void>()
  setOwnBuild('aaaa')
  // The server names this page's own build: nothing to do.
  seenBuild('aaaa')
  expect(takeNavigation('/files', load)).toBe(false)
  // A deploy: the next move is a load of that address.
  seenBuild('bbbb')
  expect(takeNavigation('/files', load)).toBe(true)
  expect(load).toHaveBeenCalledWith('/files')
  // While that load is under way nothing else is one.
  expect(takeNavigation('/notes', load)).toBe(false)
  // The page that came is the new build's: moves are the app's own again.
  forTests()
  setOwnBuild('bbbb')
  seenBuild('bbbb')
  expect(takeNavigation('/notes', load)).toBe(false)
  expect(load).toHaveBeenCalledTimes(1)
  // A rollback names the earlier build again: the same.
  seenBuild('aaaa')
  expect(takeNavigation('/notes', load)).toBe(true)
})

test('a newer build waits for what the page would lose', () => {
  const load = vi.fn<(to: string) => void>()
  setOwnBuild('aaaa')
  seenBuild('bbbb')
  // Something unsaved (an editor, a call).
  let busy = true
  const release = holdPage(() => busy)
  expect(takeNavigation('/files', load)).toBe(false)
  busy = false
  // A field in use.
  const box = document.body.appendChild(document.createElement('textarea'))
  box.focus()
  expect(takeNavigation('/files', load)).toBe(false)
  box.blur()
  expect(load).not.toHaveBeenCalled()
  expect(takeNavigation('/files', load)).toBe(true)
  release()
})

test('a page held with a question asks before it is left', () => {
  const release = holdPage(() => true, true)
  const leaving = new Event('beforeunload', { cancelable: true })
  window.dispatchEvent(leaving)
  expect(leaving.defaultPrevented).toBe(true)
  release()
  const after = new Event('beforeunload', { cancelable: true })
  window.dispatchEvent(after)
  expect(after.defaultPrevented).toBe(false)
})

test('only a path of this site is loaded as a page', () => {
  const load = vi.fn<(to: string) => void>()
  setOwnBuild('aaaa')
  seenBuild('bbbb')
  // The router goes on by itself (its pushState refuses another site).
  for (const to of ['https://evil.example/', '//evil.example/x', '/\\evil.example', '/\t/evil.example', '/\n/evil.example', 'javascript:alert(1)', 'data:text/html,x', 'mailto:a@b.example', 'files', '?q=1', '']) {
    expect(takeNavigation(to, load), JSON.stringify(to)).toBe(false)
  }
  expect(load).not.toHaveBeenCalled()
  expect(takeNavigation('/files/a b?details=3#x', load)).toBe(true)
  expect(load).toHaveBeenCalledWith('/files/a b?details=3#x')
})

// preloadError is Vite's announcement of a failed import, with what
// failed as its payload.
function preloadError(payload: unknown) {
  window.dispatchEvent(Object.assign(new Event('vite:preloadError', { cancelable: true }), { payload }))
}

test('only missing code loads the page again, not what the code did once it came', () => {
  // The load asks the server first (whenBack): counted here.
  const asked = vi.fn<(to: string) => Promise<Response>>(() => new Promise<Response>(() => {}))
  vi.stubGlobal('fetch', asked)
  watchCode()
  // The build folds import(x).then(use) into the loader's call, so an
  // error of the use is announced too: a closed PDF asked for its outline.
  preloadError(new TypeError("Cannot read properties of null (reading 'sendWithPromise')"))
  preloadError(undefined)
  expect(asked).not.toHaveBeenCalled()
  expect(sessionStorage.getItem('hearth-reloaded')).toBeNull()
  // A field in use: not then either.
  const box = document.body.appendChild(document.createElement('input'))
  box.focus()
  preloadError(new TypeError('Importing a module script failed.'))
  expect(asked).not.toHaveBeenCalled()
  box.blur()
  preloadError(new TypeError('Importing a module script failed.'))
  expect(asked).toHaveBeenCalledTimes(1)
  // The page's own address, without the mark of the load to come.
  expect(asked.mock.calls[0][0]).toBe(location.href)
  expect(location.href).not.toContain('_fresh')
})

test('an answer at once loads the page, even with a field in use', async () => {
  history.replaceState(null, '', '/search?q=boat')
  const go = vi.fn<(to: URL) => void>()
  vi.stubGlobal('fetch', vi.fn(() => Promise.resolve(new Response('<!doctype html>'))))
  // The header's search box keeps the focus as its screen is opened.
  const box = document.body.appendChild(document.createElement('input'))
  box.focus()
  vi.stubGlobal('location', { href: location.href, replace: go })
  whenBack()
  await vi.waitFor(() => expect(go).toHaveBeenCalledTimes(1))
  expect(go.mock.calls[0][0].search).toBe('?q=boat&_fresh=1')
  box.remove()
})

test('the load waits until the server answers, and then for a field in use', async () => {
  vi.useFakeTimers()
  history.replaceState(null, '', '/files?sort=name')
  const go = vi.fn<(to: URL) => void>()
  // Cannot be reached, then a proxy's 503, then the server itself.
  const answers: (() => Promise<Response>)[] = [
    () => Promise.reject(new TypeError('Load failed')),
    () => Promise.resolve(new Response('Back in a minute', { status: 503 })),
    () => Promise.resolve(new Response('<!doctype html>')),
    () => Promise.resolve(new Response('<!doctype html>')),
  ]
  const asked = vi.fn<(to: string) => Promise<Response>>(() => answers.shift()!())
  vi.stubGlobal('fetch', asked)
  vi.stubGlobal('location', { href: location.href, replace: go })
  whenBack()
  await vi.advanceTimersByTimeAsync(0)
  expect(asked).toHaveBeenCalledTimes(1)
  expect(go).not.toHaveBeenCalled()
  // Asked again after a second, then two.
  await vi.advanceTimersByTimeAsync(999)
  expect(asked).toHaveBeenCalledTimes(1)
  await vi.advanceTimersByTimeAsync(1)
  expect(asked).toHaveBeenCalledTimes(2)
  // It answers now, but a field is in use: the page stays under it.
  const box = document.body.appendChild(document.createElement('textarea'))
  box.focus()
  await vi.advanceTimersByTimeAsync(2000)
  expect(asked).toHaveBeenCalledTimes(3)
  expect(go).not.toHaveBeenCalled()
  box.blur()
  await vi.advanceTimersByTimeAsync(4000)
  expect(asked).toHaveBeenCalledTimes(4)
  expect(go).toHaveBeenCalledTimes(1)
  const to = go.mock.calls[0][0]
  expect(to.pathname + to.search).toBe('/files?sort=name&_fresh=1')
  // And no more asking once the page is on its way.
  await vi.advanceTimersByTimeAsync(60_000)
  expect(asked).toHaveBeenCalledTimes(4)
})

test('a page that had to wait is not loaded over what is not saved yet', async () => {
  vi.useFakeTimers()
  const go = vi.fn<(to: URL) => void>()
  const answers = [() => Promise.reject(new TypeError('Load failed'))]
  vi.stubGlobal('fetch', vi.fn(() => answers.shift()?.() ?? Promise.resolve(new Response('<!doctype html>'))))
  vi.stubGlobal('location', { href: location.href, replace: go })
  const release = holdPage(() => true)
  whenBack()
  await vi.advanceTimersByTimeAsync(10_000)
  expect(go).not.toHaveBeenCalled()
  release()
  await vi.advanceTimersByTimeAsync(15_000)
  expect(go).toHaveBeenCalledTimes(1)
})
