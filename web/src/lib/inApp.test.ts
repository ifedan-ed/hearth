import { afterEach, describe, expect, it, vi } from 'vitest'

// inApp is read from the user agent when the module loads: each case
// loads it again under the user agent it needs.
async function load(ua: string) {
  vi.resetModules()
  vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue(ua)
  return import('./inApp')
}

type Bridge = { prepare: (n: unknown) => void; open: (p: unknown) => void }
const bridge = () => (window as Window & { hearthApp?: Bridge }).hearthApp

describe('the app bridge', () => {
  afterEach(() => {
    delete (window as Window & { hearthApp?: Bridge }).hearthApp
    vi.restoreAllMocks()
  })

  it('is there only in the app', async () => {
    const m = await load('Mozilla/5.0 Chrome/131')
    m.installAppBridge({ navigate: vi.fn(), prepare: vi.fn() })
    expect(bridge()).toBeUndefined()
  })

  it('opens Hearth paths only, and prepares the names given', async () => {
    const m = await load('Mozilla/5.0 Chrome/131 HearthApp/1.4.0')
    const navigate = vi.fn(), prepare = vi.fn()
    m.installAppBridge({ navigate, prepare })
    bridge()!.open('/office/12')
    bridge()!.open('https://elsewhere.example/x')
    bridge()!.open('//elsewhere.example/x')
    expect(navigate.mock.calls).toEqual([['/office/12']])
    bridge()!.prepare(['Report.docx', 3, 'Sheet.xlsx'])
    bridge()!.prepare('Report.docx')
    expect(prepare.mock.calls).toEqual([[['Report.docx', 'Sheet.xlsx']]])
  })
})
