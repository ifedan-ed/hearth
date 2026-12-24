// Search answers with made-up things of every kind, for the pictures
// (search-look.spec) and the measuring (search-speed.spec): the real
// server signs the person in and serves the app, and only the searches'
// own answers are made up in the page, each after its own wait, so a run
// draws and measures the same thing every time.
import type { Page } from '@playwright/test'

/** Waits in milliseconds by search route; a route not named answers at once. */
export type Waits = Record<string, number>

/** The waits of a busy but healthy server: names first, words inside files after, mail last. */
export const usual: Waits = { files: 25, notes: 25, deck: 20, search: 15, references: 25, talk: 40, spaces: 20, index: 180, mail: 700 }

/**
 * mockSearch answers every search from the page itself for terms that
 * begin "bud"; any other term finds nothing. fails: a route that answers
 * with an error. state: what the index says of itself.
 */
export async function mockSearch(page: Page, waits: Waits = usual, { fails = '', state = 'on' } = {}) {
  await page.addInitScript(({ waits, fails, state }) => {
    const day = 86400_000, ago = (d: number) => new Date(Date.now() - d * day).toISOString()
    const marks = (text: string, term: string) => {
      const out: [number, number][] = [], low = text.toLowerCase()
      for (let i = low.indexOf(term); i >= 0; i = low.indexOf(term, i + 1)) out.push([i, i + term.length + (/^\w*/.exec(text.slice(i + term.length))?.[0].length ?? 0)])
      return out
    }
    const file = (id: number, path: string, mime: string, d: number, more = {}) => ({
      id, path, name: path.slice(path.lastIndexOf('/') + 1), isDir: false, mime, mtime: ago(d), etag: 'e', size: 24_000, permissions: 31, comments: 0, favourite: false, preview: false, tags: [], ...more,
    })
    const text = 'text/plain', sheet = 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'
    const slides = 'application/vnd.openxmlformats-officedocument.presentationml.presentation', doc = 'application/vnd.openxmlformats-officedocument.wordprocessingml.document'
    const files = [
      file(11, '/Projects/budget 2027.txt', text, 0.1), file(12, '/Projects/Budget 2027.xlsx', sheet, 2), file(13, '/Finance/Budget', '', 6, { isDir: true }),
      file(14, '/Finance/Board/Budget presentation.pptx', slides, 12), file(15, '/Finance/2026/Budget 2026 final.pdf', 'application/pdf', 340),
      file(16, '/Pictures/Whiteboard, budget day.jpg', 'image/jpeg', 40),
    ]
    const hit = (kind: string, ref: string, title: string, place: string, link: string, d: number, passage: string, term: string, more: { mime?: string; page?: number } = {}) => ({
      doc: Number(ref) || 1, kind, ref, title, path: `${place}/${title}`, link, date: ago(d), mime: more.mime ?? '', size: 9000, words: 900,
      passages: [{ n: 0, text: passage, marks: marks(passage, term), ...(more.page && { page: more.page }) }],
    })
    const inside = (term: string) => [
      hit('file', '11', 'budget 2027.txt', '/Projects', '/files/all/Projects/budget%202027.txt', 0.1, 'The budget for 2027 keeps the workshop open on Saturdays.', term, { mime: text }),
      hit('file', '21', 'Annual report.pdf', '/Finance/2026', '/files/all/Finance/2026/Annual%20report.pdf', 21, 'The roof took a third of the budget, and the trustees agreed to spread the rest over two years.', term, { mime: 'application/pdf', page: 12 }),
      hit('file', '22', 'Minutes, 3 December.docx', '/Projects/Board', '/files/all/Projects/Board/Minutes%2C%203%20December.docx', 20, 'Priya went through the budget line by line; the van is put off until the spring.', term, { mime: doc }),
      hit('note', '31', 'Trustees, what they asked', '/Work/Meetings', '/notes/p/n2', 9, 'Can the budget carry a second apprentice from September?', term),
      hit('task', '41', 'Send Sam the revised budget', '/Personal', '/tasks/t/3/send-sam', 1, 'Send Sam the revised budget before Friday', term),
      hit('page', '51', 'How we plan the year', '/Workshop', '/spaces/workshop/pages/51', 64, 'Every team sends its budget wishes by the end of October.', term),
    ]
    const events = (term: string) => [
      hit('event', '61', 'Budget review', '/Work', `/calendar/day/${ago(-6).slice(0, 10)}`, 3, 'Budget review with the trustees, Room 2', term),
      hit('event', '62', 'Trustees\u2019 meeting', '/Work', `/calendar/day/${ago(-27).slice(0, 10)}`, 3, 'Agree the budget and the opening hours', term),
    ]
    const answers: Record<string, (term: string, found: boolean, q: URLSearchParams) => unknown> = {
      files: (_, f) => ({ items: f ? files : [] }),
      index: (t, f, q) => ({ contents: state, meaning: 'off', hits: !f || state === 'off' ? [] : q.get('kind') === 'event' ? events(t) : q.get('kind') === 'contact' ? [] : inside(t).filter((h) => !q.get('kind') || q.get('kind') === h.kind) }),
      mail: (_, f) => ({ results: f ? [
        { account: 1, emailId: 'm1', threadId: 't1', subject: 'Re: Budget for the workshop', from: { name: 'Sam Okafor', email: 'sam@example.org' }, preview: 'Thanks, the budget looks right to me now. Two small things about the van', receivedAt: ago(0.2), meaning: false },
        { account: 1, emailId: 'm2', threadId: 't2', subject: 'Trustees on Thursday', from: { name: 'Priya Nair', email: 'priya@example.org' }, preview: 'Could you bring the printed budget, please? The projector is still away', receivedAt: ago(4), meaning: false },
        { account: 1, emailId: 'm3', threadId: 't3', subject: 'Your budget airline booking', from: { name: 'Northwind Travel', email: 'news@example.com' }, preview: 'Booking reference K7PD2Q', receivedAt: ago(75), meaning: false },
      ] : [] }),
      notes: (_, f) => ({ pages: f ? [{ id: 'n1', title: 'Budget questions', notebook: 'Work', section: 'Meetings' }] : [] }),
      deck: (_, f) => ({ boards: [], cards: f ? [{ id: 5, boardId: 2, board: 'Workshop', stack: 'This month', title: 'Budget: compare the two quotes' }] : [] }),
      references: (_, f) => ({ items: f ? [{ id: 9, library: 1, title: 'Household budgets and saving in small towns', authors: 'Adeyemi, Clarke', container: 'Journal of Example Studies', year: 2024 }] : [] }),
      talk: (_, f) => ({ found: f ? [{ room: 4, roomKind: 'group', roomName: 'Workshop team', sender: 2, seq: 88, at: ago(0.05), snippet: 'I put the new <<budget>> in Projects, have a look when you can' }] : [] }),
      spaces: () => ({ spaces: [] }),
      search: (_, f) => ({ teams: f ? [{ id: 3, name: 'Budget group' }] : [], people: [] }),
    }
    const real = window.fetch.bind(window)
    const w = window as unknown as { searchAsked: string[] }
    w.searchAsked = []
    window.fetch = async (input, init) => {
      const url = new URL(input instanceof Request ? input.url : String(input), location.href)
      const route = url.pathname.replace('/api/v1/', '').replace('/search', '')
      const q = url.searchParams
      if (!url.pathname.startsWith('/api/v1/') || !q.has('q') || !(route in answers)) return real(input, init)
      w.searchAsked.push(route)
      await new Promise((r) => setTimeout(r, (waits as Record<string, number>)[route] ?? 0))
      const term = q.get('q')!.toLowerCase()
      if (route === fails) return new Response('{"code":"unavailable","message":"Not available"}', { status: 503, headers: { 'Content-Type': 'application/json' } })
      return new Response(JSON.stringify(answers[route](term, term.startsWith('bud'), q)), { headers: { 'Content-Type': 'application/json' } })
    }
  }, { waits, fails, state })
}
