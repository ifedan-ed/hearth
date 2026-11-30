// Starting an open ahead: an open the editor kept ready will take asks for
// the engine's page, and only at the open (the page locks the file), while
// any other open starts when the button goes down.
import { beforeEach, expect, test, vi } from 'vitest'

const open = vi.fn()
let fitting = false
vi.mock('./api', () => ({ isDark: () => false, isPhone: () => false, officeApi: { open: (...a: unknown[]) => open(...a) } }))
vi.mock('./standby', () => ({ fits: () => fitting }))

beforeEach(() => {
  open.mockReset()
  open.mockImplementation(() => Promise.resolve({}))
  vi.resetModules()
})

test('kept editor: nothing on the press, the page at the open', async () => {
  const { startFile, take } = await import('./early')
  fitting = true
  startFile(1, 'a.docx', undefined, 'press')
  expect(open).not.toHaveBeenCalled()
  startFile(1, 'a.docx', undefined, 'open')
  expect(open).toHaveBeenCalledWith(1, 'edit', false, false, true)
  // The screen takes that open; no second request.
  await take(1, 'edit', false, false)
  expect(open).toHaveBeenCalledTimes(1)
})

test('no kept editor: the open starts on the press, once', async () => {
  const { startFile } = await import('./early')
  fitting = false
  startFile(2, 'b.docx', undefined, 'press')
  startFile(2, 'b.docx', undefined, 'open')
  expect(open).toHaveBeenCalledTimes(1)
  expect(open).toHaveBeenCalledWith(2, 'edit', false, false, false)
})

test('a press without the page, then the kept editor ready: the open asks again with it', async () => {
  const { startFile } = await import('./early')
  fitting = false
  startFile(3, 'c.docx', undefined, 'press')
  fitting = true
  startFile(3, 'c.docx', undefined, 'open')
  expect(open).toHaveBeenCalledTimes(2)
  expect(open).toHaveBeenLastCalledWith(3, 'edit', false, false, true)
})
