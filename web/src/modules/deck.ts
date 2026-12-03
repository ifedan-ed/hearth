// Deck (phase 8, internal/deck): boards of stacks of cards, as Nextcloud
// Deck. The registration gives the app, its create entries, the
// dashboard's Upcoming cards (bundled data) and the header's search
// (boards and cards); in the launcher's Organise group after Tasks. The
// board screen's code loads only when Deck opens.
import { api, type Schemas } from '../api/client'
import { lazyScreen, pageQuery, type HearthModule, type SearchResult } from '../shell/modules'
import { inFiles, inToday } from '../home/views'

export const deck: HearthModule = {
  id: 'deck', name: 'Deck', icon: 'deck', route: '/deck', order: 65, kind: 'app', group: 'organise',
  screen: lazyScreen(() => import('../screens/deck/DeckScreen')),
  sections: [{ id: 'deck', title: 'Cards', icon: 'deck', views: { files: inFiles('side', 30, 'Cards'), today: inToday('mid', 20, 'Cards') } }],
  search: [{
    id: 'deck', name: 'Deck', order: 32,
    remote: async (term, _ctx, ask) => {
      const r = await api<Schemas['DeckFoundPage']>('GET', `/deck/search?q=${encodeURIComponent(term)}${pageQuery(ask)}`)
      // The boards come with the first page; the header shows three.
      const boards = (r.boards ?? []).slice(0, ask.paged ? undefined : 3).map((b): SearchResult => ({ href: `/deck/board/${b.id}`, title: b.title, sub: 'Board', icon: 'deck' }))
      const cards = (r.cards ?? []).map((c): SearchResult => ({ href: `/deck/board/${c.boardId}/card/${c.id}`, title: c.title, sub: `${c.board} › ${c.stack}`, icon: 'deck' }))
      return { items: [...boards, ...cards], next: r.next }
    },
  }],
  // The ids let the Copilot read "this board" or "this card" (read_board,
  // read_card).
  describe: (path) => {
    const m = /^\/deck\/board\/(\d+)(?:\/card\/(\d+))?/.exec(path)
    if (!m) return 'Deck'
    return m[2] ? `Deck, card ${m[2]} on board ${m[1]}` : `Deck, board ${m[1]}`
  },
}
