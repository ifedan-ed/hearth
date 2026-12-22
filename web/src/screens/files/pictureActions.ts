// What Files offers for the pictures chosen in it, in the row's menu and
// the selection bar: change them all, or make one thing of them. They are
// Files' own table rather than a module's registration (fileActions) so
// that they load with Files and take nothing from the first page; each
// one's dialog loads when it is chosen.
import { currentBoot } from '../../lib/boot'
import { lazyNamed, type SelectionAction } from '../../shell/modules'
import type { Item } from './fapi'
import { isPicture } from './image/kinds'

const pictures = (items: Item[]) => items.length > 0 && items.every((it) => isPicture(it) && !it.crypt)
// A drawing (SVG) has no pixels to put on a page or in a collage.
const photos = (items: Item[]) => pictures(items) && items.every((it) => it.mime !== 'image/svg+xml')

// The most pictures one PDF takes (internal/pdfops, NewPDF).
const MAX_PAGES = 500

// The most pictures a collage has room for (image/collage/layout.ts, MOST).
const MAX_COLLAGE = 16

const edit: SelectionAction = {
  id: 'pictures-batch', label: 'Edit pictures', icon: 'pictures', order: 10, accepts: (items) => !!currentBoot()?.pictures && pictures(items),
  dialog: lazyNamed(() => import('./image/Batch'), 'Batch'),
}
const makes: SelectionAction[] = [
  // One still picture the editor opens (PictureViewer, editable).
  { id: 'pictures-meme', label: 'Make a meme', icon: 'meme', order: 11, accepts: (items) => !!currentBoot()?.pictures && photos(items) && items.length === 1 && items[0].mime !== 'image/gif', dialog: lazyNamed(() => import('./image/Meme'), 'Meme') },
  { id: 'pictures-collage', label: 'Make a collage', icon: 'collage', order: 12, accepts: (items) => !!currentBoot()?.pictures && photos(items) && items.length > 1 && items.length <= MAX_COLLAGE, dialog: lazyNamed(() => import('./image/collage/Collage'), 'Collage') },
  { id: 'pictures-svg', label: 'Turn into SVG', icon: 'vector', order: 13, accepts: (items) => !!currentBoot()?.pictures && photos(items) && items.length === 1, dialog: lazyNamed(() => import('./image/trace/Trace'), 'Trace') },
  { id: 'pictures-pdf', label: 'Make PDF', icon: 'pdf', order: 20, accepts: (items) => !!currentBoot()?.pdf && photos(items) && items.length <= MAX_PAGES, dialog: lazyNamed(() => import('../pdf/Dialogs'), 'PicturesToPdf') },
]

// editPictures changes the pictures themselves; makeOfPictures is what
// can be made of them, apart because a phone's bar shows only its first
// few actions and Move keeps its place there.
export const editPictures = (items: Item[]) => [edit].filter((a) => a.accepts(items))
export const makeOfPictures = (items: Item[]) => makes.filter((a) => a.accepts(items))
