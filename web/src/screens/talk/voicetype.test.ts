import { afterEach, describe, expect, it, vi } from 'vitest'
import { recordType } from './voicetype'

// The recorder's type: MP4 (AAC) wherever the browser records it, so the
// phones' Talk app plays every new voice message; WebM only where MP4 is
// not recorded.
describe('recordType', () => {
  afterEach(() => vi.unstubAllGlobals())
  const browser = (records: (t: string) => boolean) => vi.stubGlobal('MediaRecorder', { isTypeSupported: records })

  it('prefers AAC in MP4 where both are recorded (Chrome)', () => {
    browser(() => true)
    expect(recordType()).toBe('audio/mp4;codecs=mp4a.40.2')
  })
  it('takes plain MP4 where that is all (Safari)', () => {
    browser((t) => t === 'audio/mp4')
    expect(recordType()).toBe('audio/mp4')
  })
  it('falls back to WebM where MP4 is not recorded (Firefox)', () => {
    browser((t) => t.startsWith('audio/webm'))
    expect(recordType()).toBe('audio/webm;codecs=opus')
  })
  it('leaves the choice to the browser when it names none', () => {
    browser(() => false)
    expect(recordType()).toBe('')
  })
})
