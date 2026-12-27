// Unit tests for the web app's small pieces of logic.
import { describe, expect, it, vi } from 'vitest'
import { ago, device, endDate, endDay, initials } from './format'
import { match } from './router'
import { applyTheming, theming } from './theming'
import { b64u } from './webauthn'

describe('router.match', () => {
  it('reads named parts', () => {
    expect(match('/teams/:id', '/teams/42')).toEqual({ id: '42' })
    expect(match('/teams/:id', '/teams/42/')).toEqual({ id: '42' })
    expect(match('/teams/:id/', '/teams/42')).toEqual({ id: '42' })
    expect(match('/', '/')).toEqual({})
    expect(match('/teams/:id', '/teams')).toBeNull()
    expect(match('/teams/:id', '/teams/1/members')).toBeNull()
    expect(match('/teams/:id', '/team/1')).toBeNull()
    expect(match('/x/:a', '/x/a%20b')).toEqual({ a: 'a b' })
  })
})

describe('webauthn base64url', () => {
  it('round-trips every byte value and lengths needing padding', () => {
    for (const n of [0, 1, 2, 3, 31, 32, 256]) {
      const bytes = new Uint8Array(n).map((_, i) => (i * 37) % 256)
      const s = b64u.encode(bytes.buffer)
      expect(s).not.toMatch(/[+/=]/)
      expect(new Uint8Array(b64u.decode(s))).toEqual(bytes)
    }
  })
})

describe('format', () => {
  it('reads the end of a link in UTC, whatever offset it is written with', () => {
    expect(endDay('2027-03-16T00:59:59+01:00')).toBe('2027-03-15')
    expect(endDay()).toBe('')
    expect(endDate('2027-03-15T23:59:59Z')).toBe(new Date(2027, 2, 15).toLocaleDateString())
  })
  it('names devices', () => {
    expect(device('Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0')).toBe('Firefox on Linux')
    expect(device('Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Version/18.0 Mobile/15E148 Safari/604.1')).toBe('Safari on iOS')
    expect(device('Mozilla/5.0 (Windows NT 10.0) AppleWebKit/537.36 Chrome/140.0 Safari/537.36 Edg/140.0')).toBe('Edge on Windows')
    expect(device('')).toBe('Unknown device')
  })
  it('says how long ago', () => {
    const now = Date.parse('2026-11-23T12:00:00Z')
    expect(ago(null, now)).toBe('Never')
    expect(ago('2026-11-23T11:59:50Z', now)).toBe('Just now')
    expect(ago('2026-11-23T11:55:00Z', now)).toMatch(/5 minutes ago/)
    expect(ago('2026-11-23T09:00:00Z', now)).toMatch(/3 hours ago/)
  })
  it('makes initials', () => {
    expect(initials('Ada Lovelace')).toBe('AL')
    expect(initials('dan')).toBe('D')
    expect(initials('  ')).toBe('?')
  })
})

describe('theming', () => {
  it('puts a new theme, font and colours on the page', () => {
    const base = theming()
    applyTheming({ ...base, theme: 'dark-contrast', dyslexiaFont: true, stylesheetUrl: '/api/v1/theming/theme.css?v=1' })
    const root = document.documentElement
    expect(root.dataset.theme).toBe('dark-contrast')
    expect(root.dataset.font).toBe('dyslexia')
    expect(document.querySelector('link[rel="stylesheet"]')?.getAttribute('href')).toBe('/api/v1/theming/theme.css?v=1')
    applyTheming({ ...base, theme: 'system' })
    expect(root.dataset.theme).toBe('system')
    expect(root.dataset.font).toBeUndefined()
    expect(document.querySelector('link[rel="stylesheet"]')).toBeNull()
  })
})

describe('api client', () => {
  it('sends the CSRF token and turns errors into ApiError', async () => {
    const { api, setCsrf, ApiError } = await import('../api/client')
    setCsrf('tok')
    const fetchMock = vi.fn().mockImplementation(async () => new Response(JSON.stringify({ code: 'wrong_code', message: 'Wrong code' }), { status: 401 }))
    vi.stubGlobal('fetch', fetchMock)
    await expect(api('POST', '/auth/signin/totp', { code: '1' })).rejects.toBeInstanceOf(ApiError)
    const [, init] = fetchMock.mock.calls[0]
    expect(init.headers['X-CSRF-Token']).toBe('tok')
    await expect(api('POST', '/auth/signin/totp', { code: '1' })).rejects.toMatchObject({ code: 'wrong_code', status: 401 })
    vi.unstubAllGlobals()
  })
})
