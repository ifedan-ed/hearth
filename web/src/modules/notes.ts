// Notes (phase 7, internal/notes): OneNote-style notebooks, sections and
// pages, kept as Markdown files in Files. The registration gives the
// app, its section on Home, the header's search, its
// settings (the web clipper, imports) and the opener that sends a page's
// file from Files to Notes.
import { api, type Schemas } from '../api/client'
import { lazyNamed, lazyScreen, pageQuery, type HearthModule, type SearchResult } from '../shell/modules'
import { inFiles, inToday } from '../home/views'

// A page's file: /Notebooks/<notebook>/<section>/<page>.md in one's own
// files (shared notebooks sit elsewhere; they open from Notes).
const isPage = (p: string) => /^\/Notebooks\/[^/]+\/(?!_resources\/)[^/]+\/[^/]+\.md$/i.test(p)

export const notes: HearthModule = {
  id: 'notes', name: 'Notes', icon: 'notes', route: '/notes', order: 60, kind: 'app', group: 'work',
  screen: lazyScreen(() => import('../screens/notes/NotesScreen')),
  sections: [{ id: 'notes', title: 'Notes', icon: 'notes', views: { files: inFiles('side', 50, 'Notes'), today: inToday('side', 20, 'Notes') } }],
  search: [{
    id: 'notes', name: 'Notes', order: 30,
    remote: async (term, _ctx, ask) => {
      const r = await api<Schemas['NotesSearchOutputBody']>('GET', `/notes/search?q=${encodeURIComponent(term)}${pageQuery(ask)}`)
      return { items: (r.pages ?? []).map((p): SearchResult => ({ href: `/notes/p/${p.id}`, title: p.title, sub: `${p.notebook} › ${p.section}`, icon: 'notes' })), next: r.next }
    },
  }],
  settings: [
    { id: 'notes', title: 'Notes', icon: 'notes', order: 45, component: lazyNamed(() => import('../screens/notes/Settings'), 'NotesSettings') },
  ],
  fileActions: {
    openWith: [{ id: 'notes', order: 40, accepts: (it) => !it.isDir && isPage(it.path), component: lazyNamed(() => import('../screens/notes/OpenPage'), 'OpenInNotes') }],
  },
}
