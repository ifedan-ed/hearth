// Which files offer Request signatures.
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import type { Boot } from '../../api/client'
import { setCurrentBoot } from '../../lib/boot'
import type { Item } from '../files/fapi'
import { mayRequest, maySign } from './request'

const boot = (kind: string, pdf: boolean) => ({ user: { id: 1, kind }, pdf: pdf ? {} : undefined }) as unknown as Boot
const file = (over: Partial<Item> = {}) => ({ id: 1, name: 'Lease.pdf', path: '/Lease.pdf', isDir: false, mime: 'application/pdf', permissions: 31, ...over }) as Item

describe('Request signatures', () => {
  beforeEach(() => setCurrentBoot(boot('user', true)))
  afterEach(() => setCurrentBoot(null as unknown as Boot))

  it('is offered on a PDF that one may share', () => {
    expect(mayRequest(file())).toBe(true)
    expect(mayRequest(file({ permissions: 1 | 16 }))).toBe(true)
    expect(mayRequest(file({ permissions: 1 }))).toBe(false)
    // One may sign it, as a copy, where a copy can be made.
    expect(maySign(file({ permissions: 1 }))).toBe(true)
    expect(maySign(file({ permissions: 1, foreign: true, mount: 'share' }))).toBe(true)
    expect(maySign(file({ permissions: 1, foreign: true }))).toBe(false)
    expect(maySign(file({ permissions: 3, foreign: true }))).toBe(true)
    setCurrentBoot(boot('guest', true))
    expect(maySign(file({ permissions: 1, foreign: true, mount: 'share' }))).toBe(false)
    expect(maySign(file({ permissions: 3, foreign: true, mount: 'share' }))).toBe(true)
    setCurrentBoot(boot('user', true))
    expect(mayRequest(file({ permissions: 15 }))).toBe(false)
    expect(mayRequest(file({ name: 'Lease.docx', mime: '' }))).toBe(false)
    expect(mayRequest(file({ name: 'Folder.pdf', isDir: true }))).toBe(false)
  })

  it('is not offered on a file encrypted end to end', () => {
    expect(mayRequest(file({ crypt: { root: '/Sealed', rootId: 2, mode: 'e2ee', state: 'on', done: 0, total: 0, own: false } }))).toBe(false)
  })

  it('needs the PDF engine, and is not for guests', () => {
    setCurrentBoot(boot('user', false))
    expect(mayRequest(file())).toBe(false)
    setCurrentBoot(boot('guest', true))
    expect(mayRequest(file())).toBe(false)
  })
})
