// Play after the network took the audio away: the element is given its
// file again at the place it stopped.
import { afterEach, expect, test, vi } from 'vitest'
import type { Opened } from '../api'
import { player } from './player'

afterEach(() => {
  player.close()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

test('Play after a failure fetches the file again', () => {
  vi.stubGlobal('fetch', vi.fn(async () => new Response('{}')))
  const play = vi.spyOn(HTMLMediaElement.prototype, 'play').mockResolvedValue()
  vi.spyOn(HTMLMediaElement.prototype, 'pause').mockReturnValue()
  vi.spyOn(HTMLMediaElement.prototype, 'load').mockReturnValue()
  vi.spyOn(HTMLMediaElement.prototype, 'canPlayType').mockReturnValue('maybe')
  player.open({
    file: { id: 3, path: '/b.m4b' }, title: 'B', progress: { position: { t: 40 }, percent: 10 },
    audio: { duration: 400, version: 'v', tracks: [{ name: 'b.m4b', mime: 'audio/mp4', start: 0, duration: 400 }], chapters: [] },
  } as unknown as Opened)
  const el = document.getElementById('audiobook-audio') as HTMLAudioElement
  player.play()
  const set = vi.spyOn(el, 'src', 'set')
  el.dispatchEvent(new Event('error'))
  expect(player.get().playing).toBe(false)
  expect(player.get().error).not.toBe('')
  player.play()
  expect(set).toHaveBeenCalledTimes(1)
  expect(set.mock.calls[0][0]).toContain('/reader/3/audio/0')
  expect(player.get()).toMatchObject({ playing: true, time: 40 })
  expect(play).toHaveBeenCalledTimes(2)
  // And from where it stopped, once the file is known again.
  el.dispatchEvent(new Event('loadedmetadata'))
  expect(el.currentTime).toBe(40)
})

test('a place whose save was lost goes out again, never over a later one', async () => {
  vi.useFakeTimers()
  try {
    let down = true
    let server = { position: { t: 200 }, updatedAt: '' }
    const sent: number[] = []
    vi.stubGlobal('fetch', vi.fn(async (_url: string, init?: RequestInit) => {
      if (down) throw new TypeError('no network')
      if (init?.method !== 'PUT') return new Response(JSON.stringify(server))
      sent.push(JSON.parse(String(init.body)).position.t)
      return new Response('{}')
    }))
    vi.spyOn(HTMLMediaElement.prototype, 'pause').mockReturnValue()
    vi.spyOn(HTMLMediaElement.prototype, 'load').mockReturnValue()
    const book = {
      file: { id: 4, path: '/b.m4b' }, title: 'B', progress: { position: { t: 40 }, percent: 10 },
      audio: { duration: 400, version: 'v', tracks: [{ name: 'b.m4b', mime: 'audio/mp4', start: 0, duration: 400 }], chapters: [] },
    } as unknown as Opened
    player.open(book)
    player.seek(50)
    await vi.advanceTimersByTimeAsync(1000)
    down = false
    await vi.advanceTimersByTimeAsync(11_000)
    expect(sent).toEqual([50])

    down = true
    player.seek(60)
    await vi.advanceTimersByTimeAsync(1000)
    down = false
    // Listened to further on a phone; then this page is hidden.
    server = { position: { t: 200 }, updatedAt: '2027-01-02T10:00:00Z' }
    window.dispatchEvent(new Event('pagehide'))
    await vi.advanceTimersByTimeAsync(11_000)
    expect(sent).toEqual([50])
    expect(player.get().time).toBe(200)
  } finally {
    vi.useRealTimers()
  }
})
