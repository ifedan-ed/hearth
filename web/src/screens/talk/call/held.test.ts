import { expect, it, vi } from 'vitest'
import { lineOf, notAllowed } from './held'

vi.mock('./live', () => ({ toggleMic: vi.fn(), toggleCamera: vi.fn(), toggleScreen: vi.fn() }))

it('reads what may not be sent from LiveKit’s permission', () => {
  expect(notAllowed(undefined)).toEqual([])
  expect(notAllowed({ canPublish: true, canPublishSources: [] })).toEqual([])
  expect(notAllowed({ canPublish: true, canPublishSources: [2] })).toEqual(['camera', 'screen'])
  expect(notAllowed({ canPublish: false, canPublishSources: [] })).toEqual(['mic', 'camera', 'screen'])
})

it('says what the host turned off', () => {
  expect(lineOf([])).toBe('')
  expect(lineOf(['mic'])).toBe('The host turned off your microphone')
  expect(lineOf(['mic', 'camera', 'screen'])).toBe('The host turned off your microphone, camera and screen sharing')
})
