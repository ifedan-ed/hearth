// The + menu goes away when nothing came of what was chosen in it.
import { act, createElement } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { Room } from './store'

const m = vi.hoisted(() => ({ talkFolder: vi.fn(), toast: vi.fn() }))
vi.mock('./attach', () => ({ CAN_EDIT: 3, sendDeviceFiles: vi.fn(), shareIntoChat: vi.fn(), talkFolder: m.talkFolder, uploadToTalkFolder: vi.fn() }))
vi.mock('../../lib/boot', () => ({ currentBoot: () => ({ office: { enabled: true } }) }))
vi.mock('../../ui/ui', () => ({ toast: m.toast }))
vi.mock('./picker', () => ({ default: () => null }))
const { PlusMenu } = await import('./plus')

globalThis.IS_REACT_ACT_ENVIRONMENT = true
let root: Root
const onClose = vi.fn()
beforeEach(async () => {
  vi.clearAllMocks()
  document.body.innerHTML = '<div></div>'
  root = createRoot(document.querySelector('div')!)
  await act(async () => root.render(createElement(PlusMenu, { anchor: { left: 0, right: 40, top: 500, bottom: 540 } as DOMRect, room: { id: 3 } as Room, onClose, onOpen: () => {} })))
})
afterEach(() => act(() => root.unmount()))

const choose = (label: string) => act(async () => {
  [...document.querySelectorAll<HTMLButtonElement>('.rowmenu button')].find((b) => b.textContent === label)!.click()
  await new Promise((r) => setTimeout(r, 10))
})

it('goes when the system’s file window is cancelled', async () => {
  await choose('Upload from device')
  expect(onClose).not.toHaveBeenCalled()
  await act(async () => document.querySelector('input[type=file]')!.dispatchEvent(new Event('cancel', { bubbles: true })))
  expect(onClose).toHaveBeenCalledOnce()
})

it('can be closed even where the browser does not tell of that', async () => {
  await choose('Upload from device')
  await act(async () => {
    document.querySelector<HTMLElement>('.menu-scrim')!.click()
    await new Promise((r) => setTimeout(r, 10))
  })
  expect(onClose).toHaveBeenCalledOnce()
})

it('goes when the chat’s folder cannot be made', async () => {
  m.talkFolder.mockRejectedValue(new Error('No connection'))
  await choose('New document')
  expect(m.toast).toHaveBeenCalledWith('No connection')
  expect(onClose).toHaveBeenCalledOnce()
})
