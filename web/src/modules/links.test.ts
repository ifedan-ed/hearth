// Every module's addresses, listed in links.cases.json with what someone
// they are not for reads there (says: a line, one of several where it
// depends on what the server has, or null for an address that opens for
// everyone). web/e2e/no-access.spec.ts visits them all as a stranger, a
// guest and a person without the app; this test keeps the list whole: a
// new module fails here until its links are in it.
import { describe, expect, it } from 'vitest'
import { ownerOf } from '../shell/NoAccess'
import { registry } from './index'
import cases from './links.cases.json'

const links = cases as Record<string, { path: string; says: string | string[] | null }[]>
const plain = (path: string) => path.replace(/\?.*/, '')

describe('the links of every module', () => {
  it('lists every module that has an address, and no other', () => {
    expect(Object.keys(links).sort()).toEqual(registry.modules.filter((m) => m.route && m.screen).map((m) => m.id).sort())
    for (const [id, all] of Object.entries(links)) expect(all.length, `${id} needs a link`).toBeGreaterThan(0)
  })

  it('knows whose an address is without the person having the app', () => {
    for (const [id, all] of Object.entries(links)) for (const l of all) expect(ownerOf(registry.modules, plain(l.path))?.id, l.path).toBe(id)
    expect(ownerOf(registry.modules, '/no-such-place')).toBeUndefined()
    expect(ownerOf(registry.modules, '/decks')).toBeUndefined()
  })

  // Spaces, Photos and a form's way through sign-in are asked of the
  // server also for someone whose launcher does not list the app.
  it('opens what an app says it reaches without being listed', () => {
    const none = { apps: [], user: { isAdmin: false } } as never
    for (const [path, id] of [['/spaces/garden/lists/31', 'spaces'], ['/photos', 'photos'], ['/forms/answer/abc', 'forms']]) expect(registry.moduleFor(path, none)?.id, path).toBe(id)
    for (const path of ['/forms/3', '/deck/board/1', '/mail', '/admin/users']) expect(registry.moduleFor(path, none), path).toBeUndefined()
  })
})
