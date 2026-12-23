// The module registry's rules: which apps a person sees, which module owns
// a path, the order of sections, and which opener takes a file.
import { describe, expect, it } from 'vitest'
import type { Boot } from '../api/client'
import type { Item } from '../screens/files/fapi'
import { Registry, type HearthModule } from './modules'

const Screen = () => null
const mod = (m: Partial<HearthModule> & { id: string }): HearthModule => ({ name: m.id, icon: 'folder', order: 50, kind: 'app', route: '/' + m.id, screen: Screen, ...m })

const boot = (apps: string[], admin = false) => ({
  signedIn: true, unread: 0, confirmed: false, mailUnread: 0,
  apps: apps.map((id) => ({ id, name: id.toUpperCase(), path: '/' + id })),
  user: { id: 1, username: 'u', displayName: 'U', email: '', isAdmin: admin, kind: 'user', groups: [] },
}) as unknown as Boot

describe('Registry', () => {
  const files = mod({ id: 'files', order: 20, settings: [{ id: 'storage', title: 'Storage', icon: 'monitor', order: 60, component: Screen, visible: (u) => u.kind !== 'guest' }] })
  const mail = mod({ id: 'mail', order: 10, group: 'communicate' })
  const admin = mod({ id: 'admin', kind: 'page', route: '/admin', visible: (u) => u.isAdmin })
  const settings = mod({ id: 'settings', kind: 'page', route: '/settings', settings: [{ id: 'profile', title: 'Profile', icon: 'user', order: 10, component: Screen }] })
  const part = mod({ id: 'theming', kind: 'part', route: undefined, screen: undefined, admin: [{ id: 'theming', title: 'Theming', icon: 'palette', order: 15, component: Screen }] })
  const r = new Registry([files, mail, admin, settings, part])

  it('lists the apps the server lists, in the modules order, with its names', () => {
    expect(r.apps(boot(['files', 'mail'])).map((a) => [a.id, a.name])).toEqual([['mail', 'MAIL'], ['files', 'FILES']])
    expect(r.apps(boot(['files'])).map((a) => a.id)).toEqual(['files'])
  })

  it('routes a path to its module, only if the person may open it', () => {
    expect(r.moduleFor('/files/all/x', boot(['files']))?.id).toBe('files')
    expect(r.moduleFor('/mail', boot(['files']))).toBeUndefined()
    expect(r.moduleFor('/admin/users', boot([]))).toBeUndefined()
    expect(r.moduleFor('/admin/users', boot([], true))?.id).toBe('admin')
    expect(r.moduleFor('/settings/profile', boot([]))?.id).toBe('settings')
  })

  it('gathers sections from every module', () => {
    const u = boot([]).user!
    expect(r.settings(u, ['files']).map((s) => s.id)).toEqual(['profile', 'storage'])
    expect(r.settings({ ...u, kind: 'guest' }, ['files']).map((s) => s.id)).toEqual(['profile'])
    // An app the person does not have brings no settings.
    expect(r.settings(u, []).map((s) => s.id)).toEqual(['profile'])
    // Admin sections are admins'; a group's admin sees only the ones
    // marked for them (Invitations).
    expect(r.admin({ ...u, isAdmin: true }).map((s) => s.id)).toEqual(['theming'])
    expect(r.admin({ ...u, isAdmin: false, groupAdmin: true }).map((s) => s.id)).toEqual([])
  })

  it('opens a file with the first opener that takes it', () => {
    const viewer = { id: 'viewer', order: 100, accepts: () => true, component: Screen }
    const office = { id: 'office', order: 10, accepts: (it: Item) => it.name.endsWith('.docx'), component: Screen }
    const rr = new Registry([mod({ id: 'files', fileActions: { openWith: [viewer] } }), mod({ id: 'office', fileActions: { openWith: [office] } })])
    expect(rr.openWith({ name: 'a.docx' } as Item)?.id).toBe('office')
    expect(rr.openWith({ name: 'a.png' } as Item)?.id).toBe('viewer')
  })

  it('lists the apps in the person\'s order and leaves the hidden ones out', () => {
    const b = { ...boot(['files', 'mail']), theming: { apps: { order: ['files', 'mail'], hidden: ['mail'] } } } as unknown as Boot
    expect(r.allApps(b).map((a) => a.id)).toEqual(['files', 'mail'])
    expect(r.apps(b).map((a) => a.id)).toEqual(['files'])
    // A hidden app still opens by its address.
    expect(r.moduleFor('/mail', b)?.id).toBe('mail')
    // The order a caller gives wins over the page's (a change just saved).
    expect(r.apps(b, { order: ['mail', 'files'], hidden: [] }).map((a) => a.id)).toEqual(['mail', 'files'])
    expect(r.defaultOrder).toEqual(['mail', 'files'])
  })

  it('groups the launcher\'s apps; a part is in no group and a group with no apps is left out', () => {
    const cal = mod({ id: 'calendar', order: 20, group: 'organise' })
    const f = mod({ id: 'files', order: 50, group: 'work' })
    const office = mod({ id: 'office', kind: 'part' })
    const home = mod({ id: 'home', order: 0, route: '/' })
    const rr = new Registry([office, f, cal, mail, home])
    expect(rr.menu(boot(['home', 'mail', 'calendar', 'files'])).map((g) => [g.id, g.apps.map((a) => a.id)])).toEqual([
      ['communicate', ['mail']],
      ['organise', ['calendar']],
      ['work', ['files']],
    ])
    expect(rr.menu(boot(['home', 'mail'])).map((g) => g.id)).toEqual(['communicate'])
    // A hidden app leaves its group.
    const hidden = { ...boot(['mail', 'calendar']), theming: { apps: { order: [], hidden: ['calendar'] } } } as unknown as Boot
    expect(rr.menu(hidden).map((g) => g.id)).toEqual(['communicate'])
  })

  it('finds what other modules show inside a host, and where a moved address now is', () => {
    const pdf = mod({ id: 'pdf', order: 110, group: 'tools' })
    const signing = mod({ id: 'signing', kind: 'part', route: undefined, screen: undefined, order: 111,
      moved: [{ from: '/signing', to: '/pdf/signing' }],
      hosted: { host: 'pdf', caption: 'Signing', path: '/pdf/signing', view: Screen, nav: [{ id: 'to-sign', title: 'To sign', icon: 'inbox', href: '/pdf/signing' }] } })
    const reader = mod({ id: 'reader', kind: 'part', route: '/reader', moved: [{ from: '/reader', to: '/files/library', exact: true }] })
    const rr = new Registry([pdf, signing, reader])
    expect(rr.hosted('pdf', boot([])).map((h) => h.caption)).toEqual(['Signing'])
    expect(rr.hosted('files', boot([]))).toEqual([])
    expect(rr.hostedFor('pdf', '/pdf/signing/requests/3', boot([]))?.path).toBe('/pdf/signing')
    expect(rr.hostedFor('pdf', '/pdf/signing', boot([]))?.path).toBe('/pdf/signing')
    expect(rr.hostedFor('pdf', '/pdf/12', boot([]))).toBeUndefined()
    expect(rr.hostedFor('pdf', '/pdf/signingx', boot([]))).toBeUndefined()
    // The host owns the guest's addresses.
    expect(rr.moduleFor('/pdf/signing/sent', boot(['pdf']))?.id).toBe('pdf')
    expect(rr.movedTo('/signing')).toBe('/pdf/signing')
    expect(rr.movedTo('/signing/requests/3')).toBe('/pdf/signing/requests/3')
    expect(rr.movedTo('/signings')).toBeUndefined()
    expect(rr.movedTo('/reader')).toBe('/files/library')
    expect(rr.movedTo('/reader/12')).toBeUndefined()
    expect(rr.movedTo('/pdf/signing')).toBeUndefined()
  })

  it('opens a part with a screen only when it is available', () => {
    const copilot = mod({ id: 'copilot', kind: 'part', available: (b) => b.copilot })
    const rr = new Registry([copilot])
    expect(rr.moduleFor('/copilot/c/1', { ...boot([]), copilot: true })?.id).toBe('copilot')
    expect(rr.moduleFor('/copilot', { ...boot([]), copilot: false })).toBeUndefined()
  })

  it('leaves a part that is not there for the person out of its host', () => {
    const saved = mod({ id: 'saved', kind: 'part', route: undefined, screen: undefined, available: (b) => !!b.savedPages,
      hosted: { host: 'files', path: '/files/saved', view: Screen, nav: [] } })
    const rr = new Registry([files, saved])
    const named = { ...boot(['files']), savedPages: true }
    expect(rr.hostedFor('files', '/files/saved/1', named)?.path).toBe('/files/saved')
    expect(rr.hosted('files', boot(['files']))).toEqual([])
  })

  it('refuses a module registered twice', () => {
    expect(() => new Registry([files, files])).toThrow(/twice/)
  })
})
