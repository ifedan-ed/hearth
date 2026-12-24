// Office: documents, spreadsheets and presentations open in Hearth
// Office, full screen inside Hearth's frame (/office/<file id>). This registers the opener for the
// formats the server says open in Office (Boot.office), the New menu's
// and the New menu's new documents, the Office settings and admin
// sections, and the two head starts: an open begun when the button goes
// down, and the editor prepared in the background for listed documents.
// Nothing shows when Office is not available to the person.
import type { Boot } from '../api/client'
import { currentBoot } from '../lib/boot'
import { whenIdle } from '../lib/idle'
import { lazyNamed, lazyScreen, type HearthModule } from '../shell/modules'
import type { Item } from '../screens/files/fapi'

const sections = () => import('../screens/office/Settings')
const newDialog = () => import('../screens/office/NewDocument')
const repairDialog = () => import('../screens/office/Repair')
const early = () => import('../screens/office/early')
const primer = () => import('../screens/office/prime')

// repairable: the kinds the server repairs (internal/officerepair):
// Word, Excel and PowerPoint's documents and templates, plain and with
// macros (docx, docm, dotx, dotm, xlsx, ..., ppsm), and OpenDocument's
// (odt, ott, ods, ots, odp, otp). Written short: it is on the first page.
const repairable = /\.((doc|dot|xls|xlt|ppt|pot|pps)[xm]|o[dt][tsp])$/i

// isOfficeFile: a document Office is for, whatever this server has.
export const isOfficeFile = (name: string) => /\.(doc|dot|xls|xlt|ppt|pot|pps)[xm]?$|\.(o[dt][tsp]|rtf)$/i.test(name)

// on: Office is available to the person.
const on = (b: Boot) => !!b.office?.enabled

// opens says whether a file opens in Office: by its extension, as the
// server's list has it.
export function opens(it: Item, b: Boot | null = currentBoot()): boolean {
  if (it.isDir || !b?.office?.enabled) return false
  const dot = it.name.lastIndexOf('.')
  return dot > 0 && b.office.extensions.includes(it.name.slice(dot + 1).toLowerCase())
}

export const office: HearthModule = {
  id: 'office', name: 'Office', icon: 'doc', order: 96, kind: 'part', route: '/office',
  screen: lazyScreen(() => import('../screens/office/Editor')),
  settings: [
    { id: 'office', title: 'Office', icon: 'doc', order: 28, component: lazyNamed(sections, 'Personal'), visible: () => !!currentBoot()?.office?.enabled },
  ],
  admin: [
    { id: 'office', title: 'Office', icon: 'doc', order: 18, component: lazyNamed(sections, 'Admin') },
  ],
  fileActions: {
    newFile: [
      { id: 'office-document', label: 'New document', icon: 'doc', order: 40, visible: on, dialog: lazyNamed(newDialog, 'NewDocument') },
      { id: 'office-spreadsheet', label: 'New spreadsheet', icon: 'sheet', order: 41, visible: on, dialog: lazyNamed(newDialog, 'NewSpreadsheet') },
      { id: 'office-presentation', label: 'New presentation', icon: 'slides', order: 42, visible: on, dialog: lazyNamed(newDialog, 'NewPresentation') },
    ],
    // One damaged file at a time: a copy beside it, the original kept.
    selection: [{ id: 'office-repair', label: 'Repair a copy', icon: 'repair', order: 60,
      accepts: (items) => items.length === 1 && !items[0].crypt && opens(items[0]) && repairable.test(items[0].name),
      dialog: lazyNamed(repairDialog, 'RepairSelection') }],
    // Before the viewer (order 100): an office file opens in the editor.
    // prepare: the engine's connection and the open request start when the
    // button goes down, or at the open for the editor kept ready
    // (screens/office/early.ts). Comments and chat are the editor's own,
    // inside the document: the details pane leaves out Hearth's for the
    // files this opens (screens/files/Details.tsx, paneSections).
    openWith: [{ id: 'office', order: 50, accepts: opens, component: lazyNamed(() => import('../screens/office/Open'), 'OpenInOffice'),
      prepare: (it, when) => void early().then((m) => m.startFile(it.id, it.name, currentBoot()?.office?.origin, when)) }],
    // A listing with office documents: the editor is prepared in the
    // background while the page is idle (screens/office/prime.ts).
    listed: [{ id: 'office-prime', accepts: (it) => opens(it) && !it.crypt,
      run: (items) => { if (currentBoot()?.office?.prime) whenIdle(() => void primer().then((m) => m.prime(currentBoot()?.office, items.map((i) => i.name)))) } }],
  },
}
