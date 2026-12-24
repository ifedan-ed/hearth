// The apps a server may switch off (internal/apps) against the modules
// registered here: every module is an app there, a part of one, or named
// below as always there; and a module that is off is gone from every list
// the registry answers.
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { afterEach, describe, expect, it } from 'vitest'
import { setCurrentBoot } from '../lib/boot'
import { registry } from './index'

const source = readFileSync(resolve(__dirname, '../../../internal/apps/apps.go'), 'utf8')
const ids = [...source.matchAll(/^\t\tID: "([a-z]+)", Name:/gm)].map((m) => m[1])
const parts = [...source.matchAll(/Parts: \[\]string\{([^}]*)\}/g)].flatMap((m) => [...m[1].matchAll(/"([^"]+)"/g)].map((x) => x[1]))

// What every app stands on, and what is a tool of Files.
const always = ['home', 'settings', 'help', 'admin', 'theming', 'dictate', 'encryption', 'pictures', 'typst', 'devices', 'backups', 'immich', 'search']

const boot = (off?: string[]) => ({
  apps: registry.all.filter((m) => m.kind === 'app' && !off?.includes(m.id)).map((m) => ({ id: m.id, name: m.name, path: m.route })),
  off, copilot: !off?.includes('copilot'), office: { enabled: true, extensions: ['docx'], edit: [], format: 'ooxml', prime: false }, pdf: {}, user: { isAdmin: true, kind: 'user' },
}) as never

afterEach(() => setCurrentBoot(null as never))

describe('the apps a server offers', () => {
  it('knows every registered module', () => {
    expect(ids.length).toBeGreaterThan(15)
    for (const m of registry.all) expect(ids.includes(m.id) || parts.includes(m.id) || always.includes(m.id), `${m.id}: say what off means for it in internal/apps, or name it here`).toBe(true)
    for (const id of [...ids, ...parts]) expect(registry.all.some((m) => m.id === id), `${id} is no module`).toBe(true)
  })

  it('leaves nothing of an app that is off', () => {
    const user = { isAdmin: true, kind: 'user' } as never
    const on = boot()
    setCurrentBoot(on)
    expect(registry.modules).toEqual(registry.all)
    const pdf = { name: 'a.pdf', path: '/a.pdf', mime: 'application/pdf', isDir: false, size: 1 } as never
    expect(registry.openWith(pdf)?.id).toBe('pdf')
    const off = boot(['pdf', 'signing', 'reader', 'office', 'deck'])
    setCurrentBoot(off)
    expect(registry.openWith(pdf)?.id).not.toBe('pdf')
    expect(registry.newFile(off).map((n) => n.id).filter((id) => /pdf|office/.test(id))).toEqual([])
    expect(registry.hosted('files', off)).toEqual([])
    expect(registry.search(off).some((p) => p.id === 'deck')).toBe(false)
    expect(registry.settings(user, []).some((s) => ['reader', 'office'].includes(s.id))).toBe(false)
    for (const path of ['/pdf', '/reader/3', '/office/3', '/deck']) expect(registry.moduleFor(path, off), path).toBeUndefined()
    // Administration keeps every section, so an app can be set up before
    // it is turned on.
    expect(registry.admin(user).some((s) => s.id === 'office')).toBe(true)
  })
})
