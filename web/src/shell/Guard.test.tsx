// The Guard (shell/Guard.tsx): a screen that throws while drawing leaves
// what stands beside it, says so with Reload, reports the error, and is
// tried again when the person goes elsewhere. Without it React takes the
// whole page away, which this test's first case shows. Code that could
// not be fetched loads the page again first, and is said only when that
// load was spent already.
import { act, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { Guard } from './Guard'
import { forTests } from '../lib/stale'

// The page's load, which jsdom cannot do: counted instead.
const loads = vi.hoisted(() => ({ n: 0 }))
vi.mock('../lib/stale', async (original) => {
  const real = await original<typeof import('../lib/stale')>()
  return { ...real, reloadOnce: () => real.reloadOnce(Date.now(), () => { loads.n++ }) }
})

let host: HTMLElement
let root: Root | undefined
let sent: { message: string }[]

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  sent = []
  loads.n = 0
  sessionStorage.clear()
  forTests()
  vi.stubGlobal('fetch', vi.fn(async (_url: string, init: { body: string }) => { sent.push(JSON.parse(init.body)); return new Response(null, { status: 202 }) }))
  // React writes every error it meets to the console; the cases expect them.
  vi.spyOn(console, 'error').mockImplementation(() => {})
  host = document.body.appendChild(document.createElement('div'))
})
afterEach(() => {
  act(() => root?.unmount())
  root = undefined
  host.remove()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

// Screen fails to draw at /search, and at /mail as a screen does when a
// part of it could not be fetched (Safari's words).
function Screen({ at }: { at: string }) {
  if (at === '/search') throw new Error('cannot read the results')
  if (at === '/mail') throw new TypeError('Importing a module script failed.')
  return <p>Files</p>
}

const draw = (page: ReactNode, onUncaughtError?: () => void) => act(() => {
  root ??= createRoot(host, { onUncaughtError })
  root.render(page)
})

test('with no guard a screen that throws takes the page away', () => {
  // Inside act React hands an uncaught error back to the caller (React
  // 19: act rethrows it rather than calling onUncaughtError).
  expect(() => draw(<><header>Hearth</header><Screen at="/search" /></>, () => {})).toThrow('cannot read the results')
  expect(host.textContent).toBe('')
})

test('a guarded screen that throws leaves the header and says so', () => {
  const page = (at: string) => <><header>Hearth</header><Guard at={at}><Screen at={at} /></Guard></>
  draw(page('/search'))
  expect(host.querySelector('header')?.textContent).toBe('Hearth')
  expect(host.querySelector('[role=alert]')?.textContent).toContain('This page could not be shown')
  expect(host.querySelector('button')?.textContent).toBe('Reload')
  expect(sent.map((s) => s.message)).toEqual(['cannot read the results'])
  // Elsewhere, the screen is drawn again.
  draw(page('/files'))
  expect(host.querySelector('[role=alert]')).toBeNull()
  expect(host.textContent).toBe('HearthFiles')
})

test('code that could not be fetched loads the page again, and is said only the second time', () => {
  const page = (at: string) => <><header>Hearth</header><Guard at={at}><Screen at={at} /></Guard></>
  draw(page('/mail'))
  // The first time: the page is loading again, nothing is said or reported.
  expect(loads.n).toBe(1)
  expect(host.querySelector('[role=alert]')).toBeNull()
  expect(host.querySelector('[role=status]')).not.toBeNull()
  expect(host.querySelector('header')?.textContent).toBe('Hearth')
  expect(sent).toEqual([])
  // The page that came fails the same way: said, with Reload, and reported.
  act(() => root?.unmount())
  root = undefined
  forTests()
  draw(page('/mail'))
  expect(loads.n).toBe(1)
  expect(host.querySelector('[role=alert]')?.textContent).toContain('This page could not be shown')
  expect(sent.map((s) => s.message)).toEqual(['Importing a module script failed.'])
})
