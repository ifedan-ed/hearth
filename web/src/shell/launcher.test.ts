// The launcher's rules (shell/launcher.ts): recent apps, what the find
// field matches and in what order, and the arrow keys.
import { describe, expect, it } from 'vitest'
import { find, recentApps, remember, step, RECENT_SHOWN } from './launcher'
import type { HearthModule, SearchResult } from './modules'

const app = (id: string, name: string): HearthModule => ({ id, name, icon: 'file', order: 0, kind: 'app', route: `/${id}` })
const apps = [app('home', 'Dashboard'), app('files', 'Files'), app('mail', 'Mail'), app('notes', 'Notes'), app('contacts', 'Contacts'), app('calendar', 'Calendar')]

describe('recent apps', () => {
  it('keeps the newest first, each once', () => {
    expect(remember(['files', 'mail'], 'mail')).toEqual(['mail', 'files'])
    expect(remember([], 'notes')).toEqual(['notes'])
    expect(remember(['a', 'b', 'c', 'd', 'e', 'f', 'g', 'h'], 'z')).toHaveLength(8)
  })
  it('leaves out the open app, apps the person no longer shows, and all past the row', () => {
    expect(recentApps(apps, ['files', 'gone', 'mail', 'notes'], 'files').map((a) => a.id)).toEqual(['mail', 'notes'])
    expect(recentApps(apps, apps.map((a) => a.id), undefined)).toHaveLength(RECENT_SHOWN)
    expect(recentApps(apps, [], 'files')).toEqual([])
  })
})

describe('find', () => {
  const files: SearchResult[] = [
    { href: '/files/all/Notes%20from%20Monday.md', title: 'Notes from Monday.md', sub: '/', icon: 'file' },
    { href: '/files/all/Budget.csv', title: 'Budget.csv', sub: '/Finance', icon: 'file' },
    { href: '/files/all/Notes%20from%20Monday.md', title: 'Notes from Monday.md', sub: '/', icon: 'file' },
  ]
  it('finds nothing for an empty term', () => {
    expect(find('  ', apps, files)).toEqual([])
  })
  it('lists apps first (those that start with the term before the rest), then files once each, and nothing to make', () => {
    expect(find('no', apps, files).map((f) => f.key)).toEqual(['app-notes', 'file-/files/all/Notes%20from%20Monday.md'])
    // "Calendar" starts with it; "Contacts" does too; "Dashboard" does not hold it.
    expect(find('c', apps, []).map((f) => f.title)).toEqual(['Contacts', 'Calendar'])
    expect(find('al', apps, []).map((f) => f.title)).toEqual(['Calendar'])
  })
  it('matches any case and says what each result is', () => {
    const got = find('BUDGET', apps, files)
    expect(got).toHaveLength(1)
    expect(got[0]).toMatchObject({ href: '/files/all/Budget.csv', sub: '/Finance' })
    expect(find('monday', apps, files)[0]).toMatchObject({ sub: 'File' })
    expect(find('mail', apps, files)[0]).toMatchObject({ href: '/mail', sub: 'App' })
  })
})

describe('arrow keys', () => {
  it('take the first item from nothing selected', () => {
    expect(step(-1, 'ArrowDown', 9, 4)).toBe(0)
    expect(step(-1, 'ArrowRight', 0, 4)).toBe(-1)
  })
  it('move by one sideways and by a row up and down, never past an end', () => {
    expect(step(0, 'ArrowRight', 9, 4)).toBe(1)
    expect(step(1, 'ArrowLeft', 9, 4)).toBe(0)
    expect(step(0, 'ArrowLeft', 9, 4)).toBe(0)
    expect(step(1, 'ArrowDown', 9, 4)).toBe(5)
    expect(step(5, 'ArrowUp', 9, 4)).toBe(1)
    // The last row is short: no tile under the sixth.
    expect(step(6, 'ArrowDown', 9, 4)).toBe(6)
    expect(step(8, 'ArrowRight', 9, 4)).toBe(8)
  })
  it('walk a list one at a time', () => {
    expect(step(0, 'ArrowDown', 3, 1)).toBe(1)
    expect(step(2, 'ArrowDown', 3, 1)).toBe(2)
    expect(step(1, 'ArrowUp', 3, 1)).toBe(0)
  })
})
