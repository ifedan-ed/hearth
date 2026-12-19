// PDF: the workspace for PDFs (/pdf/<file id>), the PDF home (/pdf) and
// the tools that start in Files. PDFs open in the workspace when the
// server has the PDF engine (Boot.pdf); without it they open in the plain
// viewer as before. Registers the opener, New PDF and New PDF form in
// Files' New menu,
// Create-row entries for a new PDF and merging, and the PDF tab of a
// file's details (open in the tools, or convert an office file). In
// Files it marks PDFs that need a signature or have fields to fill, and
// adds "Needs my signature" to Files' navigation.
import type { Boot } from '../api/client'
import { currentBoot } from '../lib/boot'
import { lazyNamed, lazyScreen, type HearthModule } from '../shell/modules'
import type { Item } from '../screens/files/fapi'

const on = (b: Boot) => !!b.pdf
const dialogs = () => import('../screens/pdf/Dialogs')
export const isPDF = (name: string, mime?: string) => /\.pdf$/i.test(name) || mime === 'application/pdf'
const opensPdf = (it: Item) => !it.isDir && !!currentBoot()?.pdf && isPDF(it.name, it.mime)
const convertible = /\.(docx?|odt|rtf|txt|xlsx?|ods|csv|pptx?|odp|odg|vsdx)$/i

export const pdf: HearthModule = {
  id: 'pdf', name: 'PDF', icon: 'pdf', order: 110, kind: 'app', group: 'tools', route: '/pdf',
  screen: lazyScreen(() => import('../screens/pdf/Screen')),
  // The PDF open in the workspace, for the Copilot beside it.
  opened: (path) => {
    const id = Number(/^\/pdf\/(\d+)/.exec(path)?.[1])
    return id > 0 ? { file: id, in: 'pdf' } : undefined
  },
  // The tools that start without a document open their dialog over the
  // PDF home; Signing adds its own section below these (modules/signing.ts).
  nav: [
    { id: 'recent', title: 'Recent', icon: 'clock', href: '/pdf' },
    { id: 'merge', title: 'Merge', icon: 'merge', href: '/pdf?tool=merge' },
    { id: 'convert', title: 'Convert to PDF', icon: 'convert', href: '/pdf?tool=convert' },
  ],
  hosted: {
    host: 'files', path: '/files/to-sign', view: lazyScreen(() => import('../screens/pdf/ToSign')),
    nav: [{ id: 'to-sign', title: 'Needs my signature', icon: 'signature', href: '/files/to-sign' }],
  },
  fileActions: {
    newFile: [
      { id: 'pdf-new', label: 'New PDF', icon: 'pdf', order: 45, visible: on, dialog: lazyNamed(dialogs, 'NewPdf') },
      // A fillable form, made in Prepare form (docs/plans/prepare-form.md).
      { id: 'pdf-form', label: 'New PDF form', icon: 'formField', order: 46, visible: on, dialog: lazyNamed(dialogs, 'NewPdfForm') },
    ],
    // Before the viewer (order 100): a PDF opens in the workspace.
    openWith: [{ id: 'pdf', order: 60, accepts: opensPdf, component: lazyNamed(() => import('../screens/pdf/Open'), 'OpenInPdf') }],
    badges: [{ id: 'pdf-needs', order: 10, accepts: opensPdf, load: (items) => import('../screens/pdf/needs').then((m) => m.badges(items)) }],
    details: [{
      id: 'pdf', label: 'PDF', order: 70,
      accepts: (it) => opensPdf(it) || (!it.isDir && !!currentBoot()?.pdf?.convert && convertible.test(it.name)),
      component: lazyNamed(() => import('../screens/pdf/FilesTab'), 'PdfSection'),
    }],
  },
}
