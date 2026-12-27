// The one rule for the way back (router.tsx, goBack): to the page the
// person came from in Hearth, as it was left; with none, to the natural
// parent. The browser's own history carries it, so it is a real one here.
import { act, useEffect, useLayoutEffect } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { useKept } from './kept'
import { arrival, cameFrom, goBack, navigate, usePath } from './router'
import { useBackCloses } from './viewport'

let host: HTMLElement
let root: Root
let setWords: (v: string) => void

// List keeps the words it is searched by; Editor covers its page.
function List() {
  const [words, set] = useKept('words', '')
  setWords = set
  return <output>{words}</output>
}
const closed = vi.fn()
function Editor() {
  useBackCloses(true, closed, true)
  return null
}
function Screens() {
  const path = usePath()
  return path === '/list' ? <List /> : path === '/editor' ? <Editor /> : null
}

const settle = () => act(async () => { await new Promise((r) => setTimeout(r, 30)) })
const go = async (to: string, replace = false) => { act(() => navigate(to, replace)); await settle() }
const back = async (parent = '/parent') => { act(() => goBack(parent)); await settle() }
const browserBack = async () => { act(() => history.back()); await settle() }

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  vi.stubGlobal('scrollTo', vi.fn())
  closed.mockReset()
  // Opened from outside: no page of Hearth's before it.
  history.pushState(null, '', '/list')
  host = document.body.appendChild(document.createElement('div'))
  root = createRoot(host)
  act(() => root.render(<Screens />))
})
afterEach(() => {
  act(() => root.unmount())
  host.remove()
  vi.unstubAllGlobals()
})

test('back to where one came from, as it was; from outside, to the parent', async () => {
  await go('/file')
  expect(cameFrom()).toBe('/list')
  await back()
  expect(location.pathname).toBe('/list')
  expect(cameFrom()).toBe('')
  const length = history.length
  await back()
  expect(location.pathname).toBe('/parent')
  // In its place: the browser's Back then leaves Hearth, not to the page again.
  expect(history.length).toBe(length)
})

test('what a list was searched by is there on Back, and gone on a fresh visit', async () => {
  // (The list itself reached by a link, so it starts empty.)
  await go('/elsewhere')
  await go('/list')
  act(() => setWords('gravel'))
  await go('/file')
  await back()
  expect(arrival()).toBe('pop')
  expect(host.textContent).toBe('gravel')
  await go('/file')
  await go('/list')
  expect(host.textContent).toBe('')
  await browserBack()
  await browserBack()
  expect(host.textContent).toBe('gravel')
})

test('Back leaves a page past what covers it, without closing that first', async () => {
  await go('/editor')
  expect(history.state.overlay).toBeGreaterThan(0)
  await back()
  expect(location.pathname).toBe('/list')
  expect(closed).not.toHaveBeenCalled()
  // The browser's Back closes it, and stays.
  await go('/editor')
  await browserBack()
  expect(location.pathname).toBe('/editor')
  expect(closed).toHaveBeenCalledTimes(1)
})

test('what covers a page takes no entry over another, when Back left the page as it was drawn', async () => {
  function Late() {
    useLayoutEffect(() => history.replaceState(null, '', '/list'), [])
    return <Editor />
  }
  await go('/file')
  const length = history.length
  act(() => root.render(<Late />))
  expect(history.length).toBe(length)
  expect(history.state?.overlay).toBeUndefined()
})

test('a panel closed to the list it was opened from steps back to it', async () => {
  await go('/list/item')
  const length = history.length
  await go('/list', true)
  expect(location.pathname).toBe('/list')
  expect(history.state?.at).toBeUndefined()
  expect(history.length).toBe(length)
  // To another list it takes the panel's place.
  await go('/list/item')
  await go('/other', true)
  expect(cameFrom()).toBe('/list')
})

test('a navigation asked for as a page is being left goes on from where it lands', async () => {
  await go('/file')
  act(() => {
    goBack('/parent')
    navigate('/next')
  })
  await settle()
  expect(location.pathname).toBe('/next')
  expect(cameFrom()).toBe('/list')
})

test('the page below has the address it had last, also when a panel over it was closed in between', async () => {
  // A thread opened from its list covers the chat (its panel an overlay),
  // is closed, and opened again from the chat.
  await go('/editor')
  await go('/chat', true)
  await go('/chat/thread')
  expect(cameFrom()).toBe('/chat')
  await back()
  expect(location.pathname).toBe('/chat')
  await back()
  expect(location.pathname).toBe('/list')
})

test('a screen hears of a move its own parts made as it was drawn', async () => {
  function Part() {
    useEffect(() => navigate('/moved', true, true), [])
    return null
  }
  function Whole() {
    return <><output>{usePath()}</output><Part /></>
  }
  act(() => root.render(<Whole />))
  await settle()
  expect(host.textContent).toBe('/moved')
})
