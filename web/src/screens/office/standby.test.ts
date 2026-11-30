// The editor kept ready on a phone: never in a phone's browser (its memory),
// the phone's editor in Hearth's native apps; and a frame kept ready for one
// kind of screen is not taken by the other.
import { beforeEach, expect, test, vi } from 'vitest'

const api = vi.fn()
let phone = true
vi.mock('../../api/client', () => ({ api: (...a: unknown[]) => api(...a) }))
vi.mock('./api', () => ({ isDark: () => false, isPhone: () => phone }))
vi.mock('./prime', () => ({ affordable: () => true, kindOf: (n: string) => (n.endsWith('.docx') ? 'word' : undefined) }))

const office = { enabled: true, prime: true, origin: 'https://office.example', extensions: ['docx'] } as never

beforeEach(() => {
  api.mockReset()
  api.mockImplementation(() => new Promise(() => {}))
  vi.resetModules()
  phone = true
})

test("a phone's browser keeps none", async () => {
  const { keep } = await import('./standby')
  keep(office, ['a.docx'], true, false)
  expect(api).not.toHaveBeenCalled()
})

test('a phone in the app asks for the phone editor', async () => {
  const { keep } = await import('./standby')
  keep(office, ['a.docx'], true, true)
  expect(api).toHaveBeenCalledWith('POST', '/office/standby', { ext: 'docx', dark: false, phone: true })
})

test("a computer's frame is not a phone's, nor the other way", async () => {
  const { keep, claim } = await import('./standby')
  let answer: (v: unknown) => void = () => {}
  api.mockImplementation(() => new Promise((r) => { answer = r }))
  phone = false
  keep(office, ['a.docx'], false, false)
  answer({ action: 'https://office.example/hosting/wopi/word/edit', config: '{}', engineOrigin: 'https://office.example' })
  await Promise.resolve()
  await Promise.resolve()
  const frame = document.querySelector('iframe.office-standby') as HTMLIFrameElement
  expect(frame).not.toBeNull()
  // The engine's page says it is waiting.
  window.dispatchEvent(new MessageEvent('message', { origin: 'https://office.example', source: frame.contentWindow, data: JSON.stringify({ hearthStandby: 'waiting' }) }))
  const session = { mode: 'edit', engineOrigin: 'https://office.example', name: 'b.docx' } as never
  phone = true
  expect(claim(session)).toBeNull()
  phone = false
  expect(claim(session)).not.toBeNull()
})
