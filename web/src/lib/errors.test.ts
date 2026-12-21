// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest'
import { report } from './errors'

vi.mock('../api/client', () => ({ csrfToken: () => 'test' }))

afterEach(() => {
  vi.unstubAllGlobals()
  history.replaceState(null, '', '/')
})

it('only sends the screen name to the error log, without a Referer', () => {
  const post = vi.fn().mockResolvedValue({})
  vi.stubGlobal('fetch', post)
  history.replaceState(null, '', '/meet/privateInvitation?code=providerReply')
  report('Loading failed')
  const init = post.mock.calls[0][1]
  expect(init.referrerPolicy).toBe('no-referrer')
  expect(JSON.parse(init.body)).toEqual({ message: 'Loading failed', path: '/meet' })
})
