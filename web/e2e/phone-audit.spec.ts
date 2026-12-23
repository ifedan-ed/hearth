// The mobile audit's own behaviour around frames (phone-audit.ts): a page
// with a frame on another origin, as Office's editor is, and a frame on
// its own origin, as a mail's body is. The audit must measure the second
// from inside and leave the first alone without the page ever reaching
// into it: WebKit reports every reach, caught or not, as a script error
// ("Blocked a frame with origin ... from accessing a frame with origin
// ..."), which the live audit once filed against Office.
//
// Both origins are made up and served by page.route, so no Hearth server
// is needed:
//
//   E2E_BASE_URL=https://host.test npx playwright test e2e/phone-audit.spec.ts --project desktop --project iphone
import { expect, test } from '@playwright/test'
import { audit } from './phone-audit'

const host = 'https://host.test'
const engine = 'https://engine.test'

// A field under 16 px in each frame: the audit names it in the frame on
// the page's origin and must not see the other.
const field = (label: string) => `<input aria-label="${label}" style="font-size:12px">`
const page = (body: string) => `<!doctype html><html><head><meta name="viewport" content="width=device-width, initial-scale=1"></head><body style="margin:0">${body}</body></html>`

test('the audit measures frames on the page\'s origin and never reaches into others', async ({ page: p }, info) => {
  const errors: string[] = []
  p.on('pageerror', (e) => errors.push(e.message))
  await p.route(`${host}/**`, (r) => {
    const path = new URL(r.request().url()).pathname
    return r.fulfill({
      contentType: 'text/html',
      body: path === '/own'
        ? page(field('own field'))
        : page(`<iframe src="${engine}/editor" title="Editor" style="width:300px;height:160px"></iframe><iframe src="/own" title="Message" style="width:300px;height:160px"></iframe>`),
    })
  })
  await p.route(`${engine}/**`, (r) => r.fulfill({ contentType: 'text/html', body: page(field('engine field')) }))
  await p.goto(`${host}/office`)
  await expect(p.frameLocator('iframe[title=Editor]').getByLabel('engine field')).toBeVisible()
  await expect(p.frameLocator('iframe[title=Message]').getByLabel('own field')).toBeVisible()

  const found = await audit(p, info, 'audit-frames', { focus: false })

  expect(errors, 'no script error from the audit').toEqual([])
  const small = found.filter((f) => f.kind === 'control-font-under-16px').map((f) => f.detail)
  expect(small.some((d) => d.includes('engine field')), 'the other origin\'s field is not measured').toBe(false)
  // The 16 px rule is for touch (a mouse keeps the desktop's density).
  if (info.project.use.hasTouch) expect(small.some((d) => d.includes('own field')), 'the own-origin frame\'s field is measured').toBe(true)
})

// Each layout rule (docs/design.md, "Phone", rule 10) fires on a page made
// with exactly that fault and stays quiet on the same page done right, so
// a rule that stops seeing its fault fails here rather than passing every
// screen. Phones only: the rules are for touch at phone widths.
const tokens = `<style>
:root { --safe-top: env(safe-area-inset-top, 0px); --safe-bottom: env(safe-area-inset-bottom, 0px); --kb: 0px; }
body { margin: 0; font: 14px/20px system-ui; background: #fff; color: #242424; }
button { min-width: 44px; min-height: 44px; font: inherit; }
input { font-size: 16px; min-height: 44px; box-sizing: border-box; }
</style>`
const cases: { kind: string; bad: string; good: string }[] = [
  { kind: 'no-way-out',
    bad: '<div style="position:fixed;inset:0;background:#fff"><h2>Edit event</h2><button>Save</button></div>',
    good: '<div style="position:fixed;inset:0;background:#fff"><button aria-label="Close">x</button><h2>Edit event</h2><button>Save</button></div>' },
  { kind: 'primary-out-of-view',
    bad: '<dialog open style="position:fixed;inset:auto 0 0;width:100vw;max-width:100vw;margin:0;padding:0;border:0;max-height:300px;overflow:auto"><button aria-label="Close">x</button><div style="height:600px"></div><button class="btn-primary">Save</button></dialog>',
    good: '<dialog open style="position:fixed;inset:auto 0 0;width:100vw;max-width:100vw;margin:0;padding:0;border:0;max-height:300px;overflow:auto"><button aria-label="Close">x</button><div style="height:600px"></div><div style="position:sticky;bottom:0;background:#fff"><button class="btn-primary">Save</button></div></dialog>' },
  { kind: 'dialog-not-sheet',
    bad: '<dialog open style="width:240px;padding:16px"><button aria-label="Close">x</button></dialog>',
    good: '<dialog open style="position:fixed;inset:auto 0 0;width:100vw;max-width:100vw;margin:0;border:0;padding:16px;box-sizing:border-box"><button aria-label="Close">x</button></dialog>' },
  { kind: 'gutter-under-16px',
    bad: '<main style="padding:60px 6px"><h1>Booking pages</h1><input aria-label="Name" style="width:100%"></main>',
    good: '<main style="padding:60px 16px"><h1>Booking pages</h1><input aria-label="Name" style="width:100%"></main>' },
  { kind: 'type-oversized',
    bad: '<main style="padding:60px 16px"><h1 style="font-size:28px">Edit event</h1></main>',
    good: '<main style="padding:60px 16px"><h1 style="font-size:20px">Edit event</h1></main>' },
  { kind: 'type-off-ramp',
    bad: '<main style="padding:60px 16px"><p style="font-size:15px">Times in Berlin</p></main>',
    good: '<main style="padding:60px 16px"><p style="font-size:14px">Times in Berlin</p></main>' },
  { kind: 'field-oversized',
    bad: '<main style="padding:60px 16px"><input aria-label="Title" style="height:64px;width:100%"></main>',
    good: '<main style="padding:60px 16px"><input aria-label="Title" style="height:44px;width:100%"></main>' },
  { kind: 'read-only-looks-editable',
    bad: '<main style="padding:60px 16px"><input aria-label="Username" value="ada" disabled style="border:1px solid #999"></main>',
    good: '<main style="padding:60px 16px"><span>Username</span> <b>ada</b></main>' },
  { kind: 'text-overlap',
    bad: '<main style="padding:60px 16px"><div style="height:20px"><span>notes.txt</span></div><div style="margin-top:-20px"><span>Documents</span></div></main>',
    good: '<main style="padding:60px 16px"><div><span>notes.txt</span></div><div><span>Documents</span></div></main>' },
  { kind: 'crosses-divider',
    bad: '<main style="padding:60px 16px"><div role="row" style="height:40px;border-bottom:1px solid #ccc"><div>Club plans</div><div style="height:22px">Olu Sharer</div></div></main>',
    good: '<main style="padding:60px 16px"><div role="row" style="min-height:40px;border-bottom:1px solid #ccc"><div>Club plans</div><div style="height:22px">Olu Sharer</div></div></main>' },
  { kind: 'text-crushed',
    bad: '<main style="padding:60px 16px;display:flex"><h1 style="flex:0 0 20px;min-width:0;overflow-wrap:anywhere;font-size:20px">Design crew of the year</h1></main>',
    good: '<main style="padding:60px 16px;display:flex;flex-wrap:wrap"><h1 style="flex:1 1 6em;font-size:20px">Design crew of the year</h1></main>' },
  { kind: 'words-off-centre',
    bad: '<main style="padding:60px 16px"><a href="/x" style="display:block;min-height:44px;font-size:14px;line-height:20px">Consultation</a></main>',
    good: '<main style="padding:60px 16px"><a href="/x" style="display:flex;align-items:center;min-height:44px;font-size:14px;line-height:20px">Consultation</a></main>' },
  { kind: 'words-off-centre',
    bad: '<main style="padding:60px 16px;display:flex;width:60px"><button style="padding:0 16px;min-width:44px;white-space:nowrap;font-size:14px">Documents</button></main>',
    good: '<main style="padding:60px 16px;display:flex;width:60px"><button style="flex:none;padding:0 16px;min-width:44px;white-space:nowrap;font-size:14px">Documents</button></main>' },
  { kind: 'past-its-column',
    bad: '<main style="padding:60px 16px"><div style="width:40px;height:80px;position:relative"><div class="ev-block" style="position:absolute;left:20px;width:44px;height:44px">Tea</div></div></main>',
    good: '<main style="padding:60px 16px"><div style="width:40px;height:80px;position:relative"><div class="ev-block" style="position:absolute;left:20px;width:20px;height:44px">Tea</div></div></main>' },
  { kind: 'title-cut',
    bad: '<header style="display:flex;padding:60px 16px 0"><a class="topbar-current" href="/admin" style="min-width:0;overflow:hidden;white-space:nowrap;text-overflow:ellipsis;font-size:20px;width:80px">Administration</a></header>',
    good: '<header style="display:flex;padding:60px 16px 0"><a class="topbar-current" href="/admin" aria-label="Administration" style="min-width:0;overflow:hidden;white-space:nowrap;text-overflow:ellipsis;font-size:20px;width:80px">Admin</a></header>' },
  { kind: 'under-home-indicator',
    bad: '<div style="position:fixed;left:16px;right:16px;bottom:0"><button>Save</button></div>',
    good: '<div style="position:fixed;left:16px;right:16px;bottom:0;padding-bottom:var(--safe-bottom)"><button>Save</button></div>' },
  { kind: 'under-notch',
    bad: '<div style="position:fixed;left:16px;top:0"><button>Back</button></div>',
    good: '<div style="position:fixed;left:16px;top:var(--safe-top)"><button>Back</button></div>' },
  { kind: 'under-keyboard',
    bad: '<main style="padding:60px 16px"><input aria-label="Name"></main><div style="position:fixed;left:16px;bottom:calc(var(--safe-bottom))"><button>Save</button></div>',
    good: '<main style="padding:60px 16px"><input aria-label="Name"></main><div style="position:fixed;left:16px;bottom:calc(var(--safe-bottom) + var(--kb))"><button>Save</button></div>' },
  { kind: 'low-contrast',
    bad: '<main style="padding:60px 16px"><p style="color:#aaa">Last seen</p></main>',
    good: '<main style="padding:60px 16px"><p style="color:#616161">Last seen</p></main>' },
]

for (const [i, c] of cases.entries()) {
  const again = cases.findIndex((x) => x.kind === c.kind) < i ? ' (again)' : ''
  test(`the audit's ${c.kind} rule fires on its fault only${again}`, async ({ page: p }, info) => {
    test.skip(!info.project.use.hasTouch || (info.project.use.viewport?.width ?? 1440) >= 720, 'a phone rule')
    const kinds = async (body: string) => {
      await p.route(`${host}/**`, (r) => r.fulfill({ contentType: 'text/html', body: page(tokens + body) }))
      await p.goto(`${host}/rule`)
      const found = await audit(p, info, `rule-${c.kind}`, { dark: false })
      await p.unroute(`${host}/**`)
      return found.map((f) => f.kind)
    }
    expect(await kinds(c.bad), 'the fault is found').toContain(c.kind)
    expect(await kinds(c.good), 'the same page done right passes').not.toContain(c.kind)
  })
}
