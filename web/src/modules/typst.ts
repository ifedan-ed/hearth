// Typst documents in Files: a .typ file opens in its own viewer (the
// pages, compiled in the browser) with an editor beside them; "New Typst
// document" in Files' New menu, with a
// letter, a report and a CV to start from. Not an app of its own: it
// lives in Files. Everything loads only when used: the opener and the
// compiler when a .typ file opens, the editor on Edit, the dialog on New.
// Export to PDF happens on the server and shows when it is set up
// (Boot.documents; screens/files/ExportPDF.tsx). /typst/<file id> shows
// one document at its own address, for the native apps' web view
// (screens/files/typst/Route.tsx).
import { lazyNamed, lazyScreen, type HearthModule } from '../shell/modules'
import { TEXT_MAX } from '../screens/files/paths'

const entry = () => import('../screens/files/typst/entry')

export const isTypst = (name: string) => /\.typ$/i.test(name)

export const typst: HearthModule = {
  id: 'typst', name: 'Typst', icon: 'code', order: 97, kind: 'part', route: '/typst',
  screen: lazyScreen(() => import('../screens/files/typst/Route')),
  fileActions: {
    newFile: [{ id: 'typst', label: 'New Typst document', icon: 'code', order: 43, dialog: lazyNamed(entry, 'NewTypst') }],
    // Before Markdown (90) and the plain viewer (100). A source too large
    // to edit in the browser downloads instead.
    openWith: [{ id: 'typst', order: 85, accepts: (it) => !it.isDir && isTypst(it.name) && it.size <= TEXT_MAX && !it.crypt, component: lazyNamed(entry, 'TypstFile') }],
  },
  // The package mirror (Typst Universe), for admins.
  admin: [{ id: 'typst-packages', title: 'Typst packages', icon: 'code', order: 48, component: lazyNamed(() => import('../screens/admin/TypstPackages'), 'TypstPackages') }],
}
