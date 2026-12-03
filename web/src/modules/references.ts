// References (internal/references): Hearth's reference library, its own
// alternative to Zotero. An app in the Work group, after Notes and
// before Spaces, since papers and their citations are written there and in
// Office. The header's search finds records in every library the person
// has. Everything it draws, and the search's own code, loads when first
// used; the first page carries only this registration and its icon.
import { lazyNamed, lazyScreen, type HearthModule } from '../shell/modules'

export const references: HearthModule = {
  id: 'references', name: 'References', icon: 'references', route: '/references', order: 62, kind: 'app', group: 'work',
  screen: lazyScreen(() => import('../screens/references/ReferencesScreen')),
  settings: [
    { id: 'references', title: 'References', icon: 'references', order: 28, component: lazyNamed(() => import('../screens/references/Settings'), 'Personal'), visible: (u) => u.kind !== 'guest' },
  ],
  search: [{
    id: 'references', name: 'References', order: 34,
    remote: async (term, _ctx, ask) => (await import('../screens/references/headerSearch')).searchRecords(term, ask),
  }],
  describe: (path) => {
    const m = /\/r\/(\d+)/.exec(path)
    return m ? `References, record ${m[1]}` : 'References'
  },
}
