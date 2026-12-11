// The readers: the Library (/reader, in Files' navigation), the reading view
// for EPUB books and PDFs and the audiobook player (/reader/<file id>),
// and read aloud. EPUBs and .m4b audiobooks open in the reader from
// Files; PDFs open in their workspace, which links here. Settings: a person's read-aloud voice; Administration: the
// default one.
import { lazyNamed, lazyScreen, type HearthModule } from '../shell/modules'
import type { Item } from '../screens/files/fapi'

const sections = () => import('../screens/reader/Settings')

// isBook: an EPUB, by type or name, or an audiobook (.m4b, by name). One
// pattern over the type and the name together (the type first, so "^"
// is its start and "$" the name's end): this file is on the first page,
// whose script is at its ceiling, and this is no longer than the two
// tests it replaced.
export const isBook = (it: Item) => !it.isDir && /^application\/epub\+zip|\.(epub|m4b)$/i.test(it.mime + it.name)

export const reader: HearthModule = {
  id: 'reader', name: 'Library', icon: 'book', order: 51, kind: 'part', route: '/reader',
  screen: lazyScreen(() => import('../screens/reader/Reader')),
  // The book being read, for the Copilot beside it ("in this book").
  opened: (path) => {
    const id = Number(/^\/reader\/(\d+)/.exec(path)?.[1])
    return id > 0 ? { file: id, in: 'reader' } : undefined
  },
  // The Library is a view of Files (what one is reading), not an app;
  // its old address leads there. /reader/<file id> stays the reading view.
  moved: [{ from: '/reader', to: '/files/library', exact: true }],
  hosted: {
    host: 'files', path: '/files/library', view: lazyScreen(() => import('../screens/reader/Library')),
    nav: [
      { id: 'library', title: 'Library', icon: 'book', href: '/files/library' },
      { id: 'highlights', title: 'Highlights', icon: 'highlighter', href: '/files/library/highlights' },
    ],
  },
  settings: [
    { id: 'reader', title: 'Reader', icon: 'book', order: 29, component: lazyNamed(sections, 'Personal') },
  ],
  admin: [
    { id: 'reader', title: 'Reader', icon: 'book', order: 19, component: lazyNamed(sections, 'Admin') },
  ],
  fileActions: {
    // Before the viewer (order 100), which only offers a book as a
    // download.
    openWith: [{ id: 'reader', order: 60, accepts: isBook, component: lazyNamed(() => import('../screens/reader/Open'), 'OpenInReader') }],
  },
}
