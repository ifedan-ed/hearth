// Deck (phase 8, internal/deck): boards of stacks of cards, as Nextcloud
// Deck. The registration gives the app, its create entries, the
// dashboard's Upcoming cards (bundled data) and the header's search
// (boards and cards); in the launcher's Organise group after Tasks. The
// board screen's code loads only when Deck opens.
import { lazyScreen, type HearthModule } from '../shell/modules'
import { inFiles, inToday } from '../home/views'

export const deck: HearthModule = {
  id: 'deck', name: 'Deck', icon: 'deck', route: '/deck', order: 65, kind: 'app', group: 'organise',
  screen: lazyScreen(() => import('../screens/deck/DeckScreen')),
  sections: [{ id: 'deck', title: 'Cards', icon: 'deck', views: { files: inFiles('side', 30, 'Cards'), today: inToday('mid', 20, 'Cards') } }],
  search: [{
    id: 'deck', name: 'Deck', order: 32,
    remote: async (term, _ctx, ask) => (await import('../screens/search/remotes')).deck(term, ask),
  }],
  // The ids let the Copilot read "this board" or "this card" (read_board,
  // read_card).
  describe: (path) => {
    const m = /^\/deck\/board\/(\d+)(?:\/card\/(\d+))?/.exec(path)
    if (!m) return 'Deck'
    return m[2] ? `Deck, card ${m[2]} on board ${m[1]}` : `Deck, board ${m[1]}`
  },
}
