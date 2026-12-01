// Office's registration: which files it opens, and its New menu and Create
// row entries only when the server says Office is available.
import { describe, expect, it } from 'vitest'
import type { Boot } from '../api/client'
import { Registry } from '../shell/modules'
import type { Item } from '../screens/files/fapi'
import { office, opens } from './office'
import { files } from './files'

const boot = (enabled: boolean) => ({
  signedIn: true, unread: 0, confirmed: false, mailUnread: 0,
  apps: [{ id: 'files', name: 'Files', path: '/files' }],
  office: { enabled, extensions: ['docx', 'xlsx', 'odt'], edit: ['docx'], format: 'ooxml' },
}) as unknown as Boot
const item = (name: string, isDir = false) => ({ id: 1, name, path: '/' + name, isDir }) as unknown as Item

describe('Office', () => {
  it('opens the formats the server lists, by extension, never folders', () => {
    expect(opens(item('Report.DOCX'), boot(true))).toBe(true)
    expect(opens(item('budget.xlsx'), boot(true))).toBe(true)
    expect(opens(item('notes.txt'), boot(true))).toBe(false)
    expect(opens(item('docx'), boot(true))).toBe(false)
    expect(opens(item('x.docx', true), boot(true))).toBe(false)
    expect(opens(item('Report.docx'), boot(false))).toBe(false)
    expect(opens(item('Report.docx'), null)).toBe(false)
  })

  it('offers new documents only when Office is available', () => {
    const r = new Registry([files, office])
    expect(r.newFile(boot(true)).map((n) => n.id)).toContain('office-document')
    expect(r.newFile(boot(false)).map((n) => n.id)).not.toContain('office-document')
    expect(r.newFile(null).map((n) => n.id)).toEqual(['upload', 'upload-folder', 'folder', 'text', 'markdown'])
  })
})
