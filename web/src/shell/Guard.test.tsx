// The Guard (shell/Guard.tsx): a screen that throws while drawing leaves
// what stands beside it, says so with Reload, reports the error, and is
// tried again when the person goes elsewhere. Without it React takes the
// whole page away, which this test's first case shows.
import { act, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { Guard } from './Guard'

let host: HTMLElement
let root: Root | undefined
let sent: { message: string }[]

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  sent = []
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

// Screen fails to draw at /search, as a screen whose code is gone does.
function Screen({ at }: { at: string }) {
  if (at === '/search') throw new Error('error loading dynamically imported module')
  return <p>Files</p>
}

const draw = (page: ReactNode, onUncaughtError?: () => void) => act(() => {
  root ??= createRoot(host, { onUncaughtError })
  root.render(page)
})

test('with no guard a screen that throws takes the page away', () => {
  // Inside act React hands an uncaught error back to the caller (React
  // 19: act rethrows it rather than calling onUncaughtError).
  expect(() => draw(<><header>Hearth</header><Screen at="/search" /></>, () => {})).toThrow('error loading dynamically imported module')
  expect(host.textContent).toBe('')
})

test('a guarded screen that throws leaves the header and says so', () => {
  const page = (at: string) => <><header>Hearth</header><Guard at={at}><Screen at={at} /></Guard></>
  draw(page('/search'))
  expect(host.querySelector('header')?.textContent).toBe('Hearth')
  expect(host.querySelector('[role=alert]')?.textContent).toContain('This page could not be shown')
  expect(host.querySelector('button')?.textContent).toBe('Reload')
  expect(sent.map((s) => s.message)).toEqual(['error loading dynamically imported module'])
  // Elsewhere, the screen is drawn again.
  draw(page('/files'))
  expect(host.querySelector('[role=alert]')).toBeNull()
  expect(host.textContent).toBe('HearthFiles')
})
