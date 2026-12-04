// Rules every registration is held to (modules/index.ts): the ones a new
// module is most likely to miss.
import { describe, expect, it } from 'vitest'
import { arrange } from '../shell/appOrder'
import { appGroups } from '../shell/modules'
import { firstPageIcon } from '../ui/icons'
import { registry } from './index'

describe('the registered modules', () => {
  it('every app but the dashboard has a group', () => {
    const groups = new Set(appGroups.map((g) => g.id))
    for (const m of registry.modules.filter((x) => x.kind === 'app')) {
      if (m.id === 'home') expect(m.group, 'the dashboard has none').toBeUndefined()
      else expect(groups.has(m.group!), `${m.id} needs a group`).toBe(true)
    }
    // A part is in no group: it is not in the launcher.
    for (const m of registry.modules.filter((x) => x.kind === 'part')) expect(m.group, `${m.id} is a part`).toBeUndefined()
  })

  // The header, the launcher and Home's first steps are drawn before the
  // rest of the icons have loaded: an icon outside the first page's set
  // shows as an empty square there (Signing's once did). A Home section's
  // icon shows only in Customize, which loads the rest.
  it('draws every header, launcher, panel and first-step icon on the first page', () => {
    for (const m of registry.modules) {
      if (m.kind === 'app' || m.kind === 'page') expect(firstPageIcon(m.icon), `${m.id}: icon ${m.icon}`).toBe(true)
      for (const p of m.panels ?? []) expect(firstPageIcon(p.icon), `${m.id}, panel ${p.id}: icon ${p.icon}`).toBe(true)
      for (const f of m.firstSteps ?? []) expect(firstPageIcon(f.icon), `${m.id}, first step ${f.id}: icon ${f.icon}`).toBe(true)
    }
  })

  it('a hosted part names a host that exists and addresses under its route', () => {
    for (const m of registry.modules) {
      if (!m.hosted) continue
      const host = registry.modules.find((x) => x.id === m.hosted!.host)
      expect(host?.route, `${m.id}: host ${m.hosted.host}`).toBeTruthy()
      expect(m.hosted.path.startsWith(host!.route + '/'), `${m.id}: ${m.hosted.path}`).toBe(true)
      for (const e of m.hosted.nav) expect(e.href.startsWith(m.hosted.path), `${m.id}: ${e.href}`).toBe(true)
    }
  })

  it('keeps every old address leading somewhere a module owns', () => {
    const b = { apps: registry.modules.map((m) => ({ id: m.id, name: m.name, path: m.route ?? '' })), copilot: true, user: { isAdmin: true } } as never
    for (const [from, to] of [
      ['/signing', '/pdf/signing'], ['/signing/sent', '/pdf/signing/sent'], ['/signing/requests/7', '/pdf/signing/requests/7'],
      ['/signing/new', '/pdf/signing/new'], ['/signing/sign', '/pdf/signing/sign'], ['/signing/signatures', '/pdf/signing/signatures'],
      ['/signing/certificates', '/pdf/signing/certificates'], ['/signing/verify', '/pdf/signing/verify'], ['/reader', '/files/library'],
    ]) {
      expect(registry.movedTo(from), from).toBe(to)
      expect(registry.moduleFor(to, b), to).toBeDefined()
    }
    // What did not move still has its owner.
    for (const [path, id] of [['/reader/12', 'reader'], ['/copilot', 'copilot'], ['/copilot/c/3', 'copilot'], ['/copilot/shared/abc', 'copilot'],
      ['/pdf', 'pdf'], ['/pdf/12', 'pdf'], ['/office/12', 'office'], ['/typst/12', 'typst'], ['/files/library', 'files'], ['/pdf/signing/requests/7', 'pdf']]) {
      expect(registry.movedTo(path), path).toBeUndefined()
      expect(registry.moduleFor(path, b)?.id, path).toBe(id)
    }
  })

  // Hearth's order as the server's migration wrote it for the admins'
  // default (internal/db/migrations/00031_app_order.sql, theming
  // DefaultAppOrder). A later app need not be in that list: it takes its
  // place beside its neighbour. But the list must not disagree with the
  // registrations' order, or a fresh instance and "Reset" would differ.
  it('agrees with the default order the migration wrote', () => {
    const written = ['home', 'mail', 'calendar', 'contacts', 'tasks', 'files', 'notes', 'teams', 'spaces', 'pdf', 'passwords']
    const apps = registry.defaultOrder.map((id) => ({ id }))
    expect(arrange(apps, { order: written, hidden: [] }).map((a) => a.id)).toEqual(registry.defaultOrder)
    for (const id of written) expect(registry.defaultOrder, id).toContain(id)
  })
})
