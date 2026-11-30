// The composer's code, fetched when it is first needed. Mail's lazy
// Composer and the "about to compose" hint share this one import, so a
// press on New message or Reply starts the fetch at pointer-down, the
// tenth of a second before the click opens the composer (the code is
// the editor's, docs/performance.md "Mail: the composer"). Nothing is
// fetched before a person reaches for one of those buttons.
export const loadComposer = () => import('./Composer')

/** Start fetching the composer's code (pointer-down on New message, Reply, Forward). */
export function warmComposer() {
  void loadComposer()
}
