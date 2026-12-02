// Office's registration: which files it opens, and its New menu and Create
// row entries only when the server says Office is available.
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Boot } from '../api/client'
import { setCurrentBoot } from '../lib/boot'
import { Registry } from '../shell/modules'
import { paneSections } from '../screens/files/Details'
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

  // An Office document's comments and chat are the editor's own: the
  // details pane leaves Hearth's Comments out for it, and keeps them for
  // every other file and wherever Office is off.
  it("leaves Hearth's comments out of an Office document's details", () => {
    const r = new Registry([files, office])
    const ids = (it: Item) => paneSections(r, it).map((s) => s.id)
    setCurrentBoot(boot(true))
    expect(ids(item('Report.docx'))).toEqual(['sharing', 'activity', 'versions', 'tags'])
    expect(ids(item('notes.txt'))).toContain('comments')
    setCurrentBoot(boot(false))
    expect(ids(item('Report.docx'))).toContain('comments')
  })

  it('offers new documents only when Office is available', () => {
    const r = new Registry([files, office])
    expect(r.newFile(boot(true)).map((n) => n.id)).toContain('office-document')
    expect(r.newFile(boot(false)).map((n) => n.id)).not.toContain('office-document')
    // Without a boot only the entries with no condition are offered; with
    // one, From a link too (not for guests) and Upload folder:
    expect(r.newFile(null).map((n) => n.id)).toEqual(['upload', 'folder', 'text', 'markdown'])
    // Upload folder is there where the browser can pick folders (an input
    // with webkitdirectory; jsdom has none, so it is given one here)...
    withFolderPicker()
    expect(r.newFile(boot(false)).map((n) => n.id)).toEqual(['upload', 'upload-folder', 'link', 'folder', 'text', 'markdown'])
    // ...and never on an iPhone or iPad, whose picker cannot choose a folder.
    vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15')
    expect(r.newFile(boot(false)).map((n) => n.id)).toEqual(['upload', 'link', 'folder', 'text', 'markdown'])
    // An iPad says it is a Mac; its touch screen gives it away.
    vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15')
    Object.defineProperty(navigator, 'maxTouchPoints', { configurable: true, value: 5 })
    expect(r.newFile(boot(false)).map((n) => n.id)).not.toContain('upload-folder')
  })
})

// withFolderPicker gives jsdom's inputs the webkitdirectory property that
// canPickFolders looks for (browsers on computers have it); afterEach takes
// it away again, so no other test sees it (and the iPad's touch points).
function withFolderPicker() {
  Object.defineProperty(HTMLInputElement.prototype, 'webkitdirectory', { configurable: true, writable: true, value: false })
}
afterEach(() => {
  delete (HTMLInputElement.prototype as { webkitdirectory?: boolean }).webkitdirectory
  delete (navigator as { maxTouchPoints?: number }).maxTouchPoints
  vi.restoreAllMocks()
})
