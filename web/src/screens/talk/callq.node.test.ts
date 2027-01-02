import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { sample, summary } from '../../../golive/callq'

// The go-live call check's own judgement (web/golive/callq.ts): in a call
// of three, each of the others has to be heard and seen, whoever is last.

type Flow = { sound: boolean; picture: boolean }
const both: Flow = { sound: true, picture: true }

beforeEach(() => { vi.useFakeTimers() })
afterEach(() => {
  vi.useRealTimers()
  delete (window as any).callq
  delete (window as any).hearthCall
})

// judge samples a made-up call for 25 seconds: what flows grows with time.
async function judge(others: Record<string, Flow>) {
  const began = Date.now()
  const track = (kind: 'audio' | 'video', flows: boolean, id: string) => ({
    kind, source: kind === 'audio' ? 'microphone' : 'camera', trackSid: `${id}-${kind}`, isSubscribed: true, isEnabled: true,
    track: {
      getRTCStatsReport: async () => {
        const n = flows ? Date.now() - began : 0
        return new Map([['in', {
          type: 'inbound-rtp', ssrc: 1, bytesReceived: n, totalAudioEnergy: n, totalSamplesReceived: n, framesDecoded: n,
          frameWidth: flows ? 640 : 0, frameHeight: flows ? 360 : 0, framesPerSecond: flows ? 30 : 0,
        }]])
      },
    },
  })
  ;(window as any).hearthCall = {
    state: 'connected', localParticipant: { identity: 'me', getTrackPublication: () => undefined },
    remoteParticipants: new Map(Object.entries(others).map(([id, f]) => [id, {
      identity: id, name: id, trackPublications: new Map([['a', track('audio', f.sound, id)], ['v', track('video', f.picture, id)]]),
    }])),
  }
  const page = { evaluate: async (fn: () => unknown) => fn() } as any
  await sample(page)
  await vi.advanceTimersByTimeAsync(25_000)
  const s = await summary(page, 'me', began)
  return { audioOk: s.audioOk, videoOk: s.videoOk, width: s.width }
}

test('everybody heard and seen', async () => {
  expect(await judge({ ana: both, ben: both })).toEqual({ audioOk: true, videoOk: true, width: 640 })
})

test.each([['first', ['ana', 'ben']], ['last', ['ben', 'ana']]])('one of two silent and without a picture, listed %s', async (_, order) => {
  const call = Object.fromEntries(order.map((id) => [id, id === 'ana' ? { sound: false, picture: false } : both]))
  expect(await judge(call)).toEqual({ audioOk: false, videoOk: false, width: 0 })
})

test('nobody else in the call', async () => {
  expect(await judge({})).toMatchObject({ audioOk: false, videoOk: false })
})
