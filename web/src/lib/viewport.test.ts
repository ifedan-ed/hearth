// The phone's keyboard and back gesture (lib/viewport.ts), with the visual
// viewport and the pointer simulated: Playwright's WebKit has no on-screen
// keyboard, so the keyboard inset is proven here.
import { act, createElement } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { installViewport, keyboardInset, useBackCloses } from './viewport'

;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('keyboardInset', () => {
  it('is what the visual viewport no longer shows at the bottom', () => {
    expect(keyboardInset(844, { height: 844, offsetTop: 0, scale: 1 })).toBe(0)
    // iOS: a 336 px keyboard, the page scrolled 40 px up under it.
    expect(keyboardInset(844, { height: 468, offsetTop: 40, scale: 1 })).toBe(336)
  })
  it('is nothing while pinch-zoomed (the viewport is small for that reason)', () => {
    expect(keyboardInset(844, { height: 400, offsetTop: 100, scale: 2 })).toBe(0)
  })
})

describe('installViewport', () => {
  it('writes --kb and brings the focused field above the keyboard', () => {
    const listeners: Record<string, () => void> = {}
    const vv = { height: 844, offsetTop: 0, scale: 1, addEventListener: (t: string, f: () => void) => { listeners[t] = f } }
    vi.stubGlobal('visualViewport', vv)
    vi.stubGlobal('innerHeight', 844)
    vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener: () => {} }))
    installViewport()
    const field = document.createElement('textarea')
    document.body.append(field)
    field.focus()
    field.getBoundingClientRect = () => ({ top: 700, bottom: 740, height: 40 }) as DOMRect
    const seen = vi.fn()
    field.scrollIntoView = seen
    vv.height = 500
    listeners.resize()
    expect(document.documentElement.style.getPropertyValue('--kb')).toBe('344px')
    expect(document.documentElement.style.getPropertyValue('--vv-top')).toBe('0px')
    // Safari pans the page 40 px up: the keyboard is what is left below.
    vv.offsetTop = 40
    listeners.scroll()
    expect(document.documentElement.style.getPropertyValue('--vv-top')).toBe('40px')
    expect(document.documentElement.style.getPropertyValue('--vv-h')).toBe('500px')
    expect(document.documentElement.style.getPropertyValue('--kb')).toBe('304px')
    vv.offsetTop = 0
    expect(seen).toHaveBeenCalledWith({ block: 'center' })
    vv.height = 844
    listeners.resize()
    expect(document.documentElement.style.getPropertyValue('--kb')).toBe('0px')
    field.remove()
    vi.unstubAllGlobals()
  })
})

describe('installViewport while the keyboard is up', () => {
  it('scrolls the focused field into view once, as the keyboard comes, never as the person pans', () => {
    const listeners: Record<string, () => void> = {}
    const vv = { height: 844, offsetTop: 0, scale: 1, addEventListener: (t: string, f: () => void) => { listeners[t] = f } }
    vi.stubGlobal('visualViewport', vv)
    vi.stubGlobal('innerHeight', 844)
    vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener: () => {} }))
    installViewport()
    const field = document.createElement('textarea')
    document.body.append(field)
    field.focus()
    field.getBoundingClientRect = () => ({ top: 700, bottom: 740, height: 40 }) as DOMRect
    const seen = vi.fn()
    field.scrollIntoView = seen
    vv.height = 500
    listeners.resize()
    expect(seen).toHaveBeenCalledTimes(1)
    // The person swipes: the page pans over the keyboard, a frame at a
    // time. --kb follows; nothing is scrolled back.
    for (let top = 10; top <= 300; top += 10) {
      vv.offsetTop = top
      listeners.scroll()
    }
    expect(seen).toHaveBeenCalledTimes(1)
    expect(document.documentElement.style.getPropertyValue('--kb')).toBe('44px')
    vv.offsetTop = 0
    vv.height = 844
    listeners.resize()
    field.remove()
    vi.unstubAllGlobals()
  })
  it('leaves a field taller than what is seen (a long note) to the browser', () => {
    const listeners: Record<string, () => void> = {}
    const vv = { height: 844, offsetTop: 0, scale: 1, addEventListener: (t: string, f: () => void) => { listeners[t] = f } }
    vi.stubGlobal('visualViewport', vv)
    vi.stubGlobal('innerHeight', 844)
    vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener: () => {} }))
    installViewport()
    const note = document.createElement('div')
    note.contentEditable = 'true'
    document.body.append(note)
    note.focus()
    note.getBoundingClientRect = () => ({ top: 100, bottom: 3100, height: 3000 }) as DOMRect
    const seen = vi.fn()
    note.scrollIntoView = seen
    vv.height = 500
    listeners.resize()
    for (let top = 10; top <= 300; top += 10) { vv.offsetTop = top; listeners.scroll() }
    expect(seen).not.toHaveBeenCalled()
    note.remove()
    vi.unstubAllGlobals()
  })
})

describe('useBackCloses', () => {
  let host: HTMLDivElement
  beforeEach(() => {
    host = document.createElement('div')
    document.body.append(host)
    history.replaceState(null, '', '/files')
  })
  afterEach(() => {
    host.remove()
    vi.unstubAllGlobals()
  })
  const pointer = (coarse: boolean) => vi.stubGlobal('matchMedia', (q: string) => ({ matches: coarse && q.includes('coarse') }))

  function Overlay({ open, close }: { open: boolean; close: () => void }) {
    useBackCloses(open, close)
    return null
  }

  it('on a touch screen, an open overlay is closed by back', async () => {
    pointer(true)
    const close = vi.fn()
    const root = createRoot(host)
    await act(async () => root.render(createElement(Overlay, { open: true, close })))
    expect(history.state?.overlay).toBeGreaterThan(0)
    await act(async () => {
      history.back()
      await new Promise((r) => addEventListener('popstate', r, { once: true }))
    })
    expect(close).toHaveBeenCalledTimes(1)
    expect(history.state?.overlay).toBeUndefined()
    root.unmount()
  })

  it('closed another way, its entry stays and the next back steps over it', async () => {
    pointer(true)
    history.replaceState({ page: 'files' }, '', '/files')
    history.pushState(null, '', '/files/all/Docs')
    const root = createRoot(host)
    await act(async () => root.render(createElement(Overlay, { open: true, close: () => {} })))
    const id = history.state?.overlay
    await act(async () => root.render(createElement(Overlay, { open: false, close: () => {} })))
    // Nothing stepped back on its own: a step now could undo what comes next.
    expect(history.state?.overlay).toBe(id)
    // One back lands under the left entry, closes nothing, and steps on.
    await act(async () => {
      history.back()
      await new Promise((r) => addEventListener('popstate', r, { once: true }))
      await new Promise((r) => addEventListener('popstate', r, { once: true }))
    })
    expect(location.pathname).toBe('/files')
    root.unmount()
  })

  it.each([false, true])('one Back skips consecutive closed dialogs and closes only the top live panel (dialog still open: %s)', async (stillOpen) => {
    pointer(true)
    history.pushState(null, '', '/files/all/Docs')
    const panel = vi.fn()
    const dialog = vi.fn()
    function Panel({ show }: { show: boolean }) {
      useBackCloses(true, panel)
      useBackCloses(show, dialog)
      return null
    }
    const root = createRoot(host)
    const render = (show: boolean) => act(async () => root.render(createElement(Panel, { show })))
    try {
      await render(false)
      const id = history.state.overlay
      // Two successive dialogs picked and dismissed with their buttons.
      await render(true)
      await render(false)
      await render(true)
      await render(false)
      if (stillOpen) await render(true)
      await act(async () => {
        history.back()
        await vi.waitFor(() => expect(stillOpen ? dialog : panel).toHaveBeenCalledTimes(1))
      })
      expect(stillOpen ? panel : dialog).not.toHaveBeenCalled()
      expect(history.state?.overlay).toBe(stillOpen ? id : undefined)
      expect(location.pathname).toBe('/files/all/Docs')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('a close that goes elsewhere (a task panel to its list) replaces the entry back landed on', async () => {
    pointer(true)
    const { navigate } = await import('./router')
    history.replaceState(null, '', '/tasks/t/1')
    const root = createRoot(host)
    await act(async () => root.render(createElement(Overlay, { open: true, close: () => navigate('/tasks') })))
    const length = history.length
    await act(async () => {
      history.back()
      await new Promise((r) => addEventListener('popstate', r, { once: true }))
    })
    expect(location.pathname).toBe('/tasks')
    expect(history.length).toBe(length)
    root.unmount()
  })

  it('steps past a closed sidebar to replace the editor with the saved page', async () => {
    pointer(true)
    const { navigate } = await import('./router')
    history.replaceState(null, '', '/spaces/team/pages')
    history.pushState(null, '', '/spaces/team/pages/1?edit=1')
    function Editor({ sidebar }: { sidebar: boolean }) {
      useBackCloses(sidebar, () => {})
      useBackCloses(true, () => navigate('/spaces/team/pages/1', true))
      return null
    }
    const root = createRoot(host)
    await act(async () => root.render(createElement(Editor, { sidebar: true })))
    await act(async () => root.render(createElement(Editor, { sidebar: false })))
    try {
      await act(async () => {
        history.back()
        await new Promise((r) => addEventListener('popstate', r, { once: true }))
        await new Promise((r) => addEventListener('popstate', r, { once: true }))
      })
      expect(location.pathname + location.search).toBe('/spaces/team/pages/1')
      await act(async () => {
        history.back()
        await new Promise((r) => addEventListener('popstate', r, { once: true }))
      })
      expect(location.pathname + location.search).toBe('/spaces/team/pages')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('with a mouse, history is left alone', async () => {
    pointer(false)
    const root = createRoot(host)
    await act(async () => root.render(createElement(Overlay, { open: true, close: () => {} })))
    expect(history.state).toBeNull()
    root.unmount()
  })
})
