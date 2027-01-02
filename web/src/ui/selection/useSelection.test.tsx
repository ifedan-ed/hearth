// Selecting over rows not fetched yet: what is held is selected at once,
// the rest when it has come, and never over a choice made meanwhile. And
// the arrows a list leaves to the browser.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { useSelection, type SelectionApi } from './useSelection'

let root: Root
let sel: SelectionApi<string>
let held: string[]
let come: () => Promise<void>
const rows = ['a', 'b', 'c', 'd', 'e']
function Use() {
  sel = useSelection({ version: 1, source: {
    count: rows.length, keyAt: (i: number) => held[i], indexOf: (k: string) => held.indexOf(k), partial: held.length < rows.length,
    fetch: () => held.length === rows.length ? undefined : new Promise<void>((ok) => { come = () => act(async () => { held = rows; ok() }) }),
  } })
  return null
}
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  held = ['a', 'b']
  root = createRoot(document.createElement('div'))
  act(() => root.render(<Use />))
})
afterEach(() => { act(() => root.unmount()); vi.unstubAllGlobals() })

test('all: the rows held at once, every row once fetched', async () => {
  act(() => sel.selectAll())
  expect([...sel.keys]).toEqual(['a', 'b'])
  await come()
  expect([...sel.keys]).toEqual(rows)
})

test('a choice made while the rows come stands', async () => {
  act(() => sel.selectAll())
  act(() => sel.clear())
  act(() => sel.toggle(1))
  await come()
  expect([...sel.keys]).toEqual(['b'])
})

test('an arrow with Alt, Ctrl or Cmd is not the list\'s', () => {
  const press = (o: object) => {
    const e = { key: 'ArrowDown', target: document.body, nativeEvent: { composedPath: () => [document.body] }, preventDefault: vi.fn(), ...o }
    act(() => sel.onKeyDown(e as never))
    return e.preventDefault.mock.calls.length
  }
  for (const k of ['altKey', 'ctrlKey', 'metaKey']) expect(press({ [k]: true })).toBe(0)
  expect(press({})).toBe(1)
})
