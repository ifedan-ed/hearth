// The Immich picker: closed while the chosen photos are fetched, it hands
// over none; a month that could not be read can be asked for again.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { ImmichPicker } from './Picker'

const had = vi.hoisted(() => ({ original: vi.fn(), month: vi.fn() }))
vi.mock('./api', async (real) => ({
  ...await real<object>(),
  original: had.original,
  immichApi: { status: async () => ({}), months: async () => ({ months: [{ bucket: '2026-11-01', count: 2 }] }), month: had.month },
}))

const items = { ids: ['a', 'b'], hashes: ['', ''], flags: [0, 0] }
let host: HTMLElement
let root: Root
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  // Every month is in view.
  vi.stubGlobal('IntersectionObserver', class {
    constructor(private readonly seen: (es: { isIntersecting: boolean }[]) => void) {}
    observe() { this.seen([{ isIntersecting: true }]) }
    disconnect() {}
  })
  HTMLDialogElement.prototype.showModal ??= function (this: HTMLDialogElement) { this.open = true }
  HTMLDialogElement.prototype.close ??= function (this: HTMLDialogElement) { this.open = false }
  had.original.mockReset()
  had.month.mockReset().mockResolvedValue(items)
  host = document.body.appendChild(document.createElement('div'))
  root = createRoot(host)
})
afterEach(async () => {
  await act(async () => root.unmount())
  host.remove()
  vi.unstubAllGlobals()
})

const tiles = () => [...document.querySelectorAll<HTMLElement>('[role="option"]')]
const show = async (multiple: boolean, onPick: (f: File[]) => void) => {
  await act(async () => root.render(<ImmichPicker multiple={multiple} onClose={() => {}} onPick={onPick} />))
  await vi.waitFor(() => expect(tiles()).toHaveLength(2))
}

test('closed while fetching: nothing is handed over', async () => {
  let arrive: (f: File) => void = () => {}
  had.original.mockImplementation(() => new Promise<File>((done) => { arrive = done }))
  const onPick = vi.fn()
  await show(false, onPick)
  await act(async () => tiles()[0].click())
  // A second press while the first photo is on its way takes no second one.
  await act(async () => tiles()[1].click())
  expect(had.original).toHaveBeenCalledTimes(1)
  await act(async () => root.render(null))
  await act(async () => arrive(new File(['x'], 'a.jpg')))
  expect(onPick).not.toHaveBeenCalled()
})

test('a month that could not be read says so and is asked for again', async () => {
  had.month.mockRejectedValueOnce(new Error('Immich is away'))
  await act(async () => root.render(<ImmichPicker onClose={() => {}} onPick={() => {}} />))
  const again = () => [...document.querySelectorAll('button')].find((b) => b.textContent === 'Try again')
  await vi.waitFor(() => expect(again()).toBeTruthy())
  await act(async () => again()!.click())
  await vi.waitFor(() => expect(tiles()).toHaveLength(2))
})
