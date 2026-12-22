// Deck's calls to Hearth's API (internal/httpapi/deck.go) and the shapes
// they use. Every call names a board, stack, card, label, comment or
// attachment by id; the server decides access from that id alone.
import { api, ApiError, csrfToken, type Schemas } from '../../api/client'

export type Board = Schemas['DeckBoard']
export type BoardView = Schemas['DeckBoardView']
export type Stack = Schemas['DeckStack']
export type Card = Schemas['DeckCard']
export type Label = Schemas['DeckLabel']
export type ACL = Schemas['DeckACL']
export type Subject = Schemas['DeckSubject']
export type Person = Schemas['DeckPerson']
export type Comment = Schemas['DeckComment']
export type Attachment = Schemas['DeckAttachment']
export type Activity = Schemas['DeckActivity']
export type DueCard = Schemas['DeckDueCard']
export type Trash = Schemas['DeckTrash']
export type CardEdit = Schemas['DeckCardEdit']
export type Imported = Schemas['DeckImported']
export type LinkedCard = Schemas['DeckLinkedCard']
export type CardLinks = Schemas['DeckCardLinks']
export type Notify = BoardView['notify']

// Change is one change to a board as the event stream brings it
// (internal/deck/live.go): rows as they now are, ids of what went.
export type Change = {
  board: number
  by: number
  summary?: boolean
  gone?: boolean
  reload?: boolean
  cards?: Card[]
  stacks?: Stack[]
  labels?: Label[]
  removed: { cards?: number[]; stacks?: number[]; labels?: number[] }
  detail?: number
  acl?: boolean
}

const b = (id: number) => `/deck/boards/${id}`

export const dapi = {
  boards: async () => (await api<Schemas['DeckBoardsOutBody']>('GET', '/deck/boards')).boards ?? [],
  createBoard: (title: string, color: string) => api<Board>('POST', '/deck/boards', { title, color }),
  board: (id: number) => api<BoardView>('GET', b(id)),
  updateBoard: (id: number, e: Schemas['DeckBoardEdit']) => api<Board>('PATCH', b(id), e),
  deleteBoard: (id: number) => api('DELETE', b(id)),
  restoreBoard: (id: number) => api<Board>('POST', b(id) + '/restore'),
  duplicateBoard: (id: number) => api<Board>('POST', b(id) + '/duplicate'),
  exportURL: (id: number) => `/api/v1${b(id)}/export`,
  archived: async (id: number) => (await api<Schemas['DeckCardsOutBody']>('GET', b(id) + '/archived')).cards ?? [],
  trash: (id: number) => api<Trash>('GET', b(id) + '/trash'),
  boardActivity: async (id: number, before = 0) => (await api<Schemas['DeckActivityOutBody']>('GET', `${b(id)}/activity?before=${before}`)).activity ?? [],
  importFile: async (file: Blob) => {
    const r = await fetch('/api/v1/deck/import', { method: 'POST', body: file, credentials: 'same-origin', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrfToken() } })
    const d = await r.json().catch(() => ({}))
    if (!r.ok) throw new ApiError(r.status, d.code ?? 'error', d.message ?? r.statusText)
    return d as Imported
  },
  upcoming: async () => (await api<Schemas['DeckDueOutBody']>('GET', '/deck/upcoming')).cards ?? [],
  search: (q: string) => api<Schemas['DeckFoundPage']>('GET', `/deck/search?q=${encodeURIComponent(q)}`),

  share: (id: number, e: Schemas['DeckShareEdit']) => api<ACL>('POST', b(id) + '/acl', e),
  updateShare: (id: number, acl: number, e: Schemas['DeckShareEdit']) => api('PATCH', `${b(id)}/acl/${acl}`, e),
  unshare: (id: number, acl: number) => api('DELETE', `${b(id)}/acl/${acl}`),
  leave: (id: number) => api('DELETE', b(id) + '/membership'),

  createLabel: (id: number, title: string, color: string) => api<Label>('POST', b(id) + '/labels', { title, color }),
  updateLabel: (label: number, title: string, color: string) => api<Label>('PATCH', `/deck/labels/${label}`, { title, color }),
  deleteLabel: (label: number) => api('DELETE', `/deck/labels/${label}`),

  createStack: (id: number, title: string) => api<Stack>('POST', b(id) + '/stacks', { title }),
  renameStack: (stack: number, title: string) => api<Stack>('PATCH', `/deck/stacks/${stack}`, { title }),
  moveStack: async (stack: number, after: number) => (await api<Schemas['DeckStacksOutBody']>('POST', `/deck/stacks/${stack}/move`, { after })).stacks ?? [],
  deleteStack: (stack: number) => api('DELETE', `/deck/stacks/${stack}`),
  restoreStack: (stack: number) => api('POST', `/deck/stacks/${stack}/restore`),
  archiveStack: (stack: number) => api<Schemas['DeckCountOutBody']>('POST', `/deck/stacks/${stack}/archive`),

  createCard: (stack: number, title: string, opts: { after?: number; first?: boolean } = {}) => api<Card>('POST', `/deck/stacks/${stack}/cards`, { title, ...opts }),
  card: (card: number) => api<Card>('GET', `/deck/cards/${card}`),
  updateCard: (card: number, e: CardEdit) => api<Card>('PATCH', `/deck/cards/${card}`, e),
  setLabels: (card: number, labels: number[]) => api<Card>('PUT', `/deck/cards/${card}/labels`, { labels }),
  setAssignees: (card: number, assignees: Subject[]) => api<Card>('PUT', `/deck/cards/${card}/assignees`, { assignees }),
  moveCard: async (card: number, stackId: number, after: number) => (await api<Schemas['DeckCardsOutBody']>('POST', `/deck/cards/${card}/move`, { stackId, after })).cards ?? [],
  deleteCard: (card: number) => api('DELETE', `/deck/cards/${card}`),
  restoreCard: (card: number) => api<Card>('POST', `/deck/cards/${card}/restore`),
  cardActivity: async (card: number) => (await api<Schemas['DeckActivityOutBody']>('GET', `/deck/cards/${card}/activity`)).activity ?? [],

  comments: async (card: number) => (await api<Schemas['DeckCommentsOutBody']>('GET', `/deck/cards/${card}/comments`)).comments ?? [],
  addComment: (card: number, body: string) => api<Comment>('POST', `/deck/cards/${card}/comments`, { body }),
  editComment: (id: number, body: string) => api('PATCH', `/deck/comments/${id}`, { body }),
  deleteComment: (id: number) => api('DELETE', `/deck/comments/${id}`),

  attachments: async (card: number) => (await api<Schemas['DeckAttachmentsOutBody']>('GET', `/deck/cards/${card}/attachments`)).attachments ?? [],
  attach: (card: number, path: string, expectedFileId: number) => api<Attachment>('POST', `/deck/cards/${card}/attachments`, { path, expectedFileId }),
  upload: async (card: number, file: File) => {
    const r = await fetch(`/api/v1/deck/cards/${card}/upload?name=${encodeURIComponent(file.name)}`, {
      method: 'PUT', body: file, credentials: 'same-origin', headers: { 'Content-Type': 'application/octet-stream', 'X-CSRF-Token': csrfToken() },
    })
    const d = await r.json().catch(() => ({}))
    if (!r.ok) throw new ApiError(r.status, d.code ?? 'error', d.message ?? r.statusText)
    return d as Attachment
  },
  setCover: (card: number, attachment: number) => api<Card>('PUT', `/deck/cards/${card}/cover`, { attachment }),
  // thumbURL is an attached picture's thumbnail (a cover; the list), at
  // a width the tile draws sharply on a 2x screen.
  thumbURL: (id: number, w = 320) => `/api/v1/deck/attachments/${id}/preview?w=${w}`,
  links: (card: number) => api<CardLinks>('GET', `/deck/cards/${card}/links`),
  link: (card: number, other: number) => api('POST', `/deck/cards/${card}/links`, { card: other }),
  unlink: (card: number, other: number) => api('DELETE', `/deck/cards/${card}/links/${other}`),
  setNotify: (board: number, notify: Notify) => api('PUT', `${b(board)}/notify`, { notify }),
  contentURL: (id: number, download = false) => `/api/v1/deck/attachments/${id}/content${download ? '?download=true' : ''}`,
  saveToFiles: (id: number, folder: string) => api<Schemas['FileNode']>('POST', `/deck/attachments/${id}/save`, { folder }),
  detach: (id: number) => api('DELETE', `/deck/attachments/${id}`),
}

// Deck's board colours, as its colour picker offers them.
export const COLORS = ['0082c9', '31cc7c', 'ff7a66', 'f1db50', '7c31cc', 'cc317c', '3794ac', '8b6dd6', 'e9322d', '1e8e3e', '6b6b6b', 'c98879']

// checklist counts a description's Markdown checkboxes ("- [ ] item",
// "- [x] item"), as a card's tile shows "1/3".
export function checklist(text: string): { done: number; total: number } {
  let done = 0
  let total = 0
  for (const line of text.split('\n')) {
    const m = /^\s*[-*+]\s+\[([ xX])\]\s/.exec(line)
    if (!m) continue
    total++
    if (m[1] !== ' ') done++
  }
  return { done, total }
}

// toggleItem ticks or unticks the n-th checkbox of a description.
export function toggleItem(text: string, n: number): string {
  let i = -1
  return text.split('\n').map((line) => {
    const m = /^(\s*[-*+]\s+\[)([ xX])(\]\s)/.exec(line)
    if (!m) return line
    i++
    if (i !== n) return line
    return m[1] + (m[2] === ' ' ? 'x' : ' ') + m[3] + line.slice(m[0].length)
  }).join('\n')
}

// dueState says how a due date stands: overdue (red), due within a day
// (orange), or later.
export function dueState(due: string | undefined, done: boolean, now = Date.now()): 'overdue' | 'soon' | 'later' | 'done' | null {
  if (!due) return null
  if (done) return 'done'
  const t = Date.parse(due)
  if (t < now) return 'overdue'
  if (t - now < 864e5) return 'soon'
  return 'later'
}

// spanText is a card's dates as its tile says them: the due date alone,
// or "3 Mar – tomorrow" when the card has a start too; a start alone
// reads "Starts 3 Mar".
export function spanText(start: string | undefined, due: string | undefined, now = new Date()): string {
  const short = (iso: string) => {
    const d = new Date(iso)
    return d.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: d.getFullYear() === now.getFullYear() ? undefined : 'numeric' })
  }
  if (start && due) return `${short(start)} – ${dueText(due, now)}`
  if (start) return `Starts ${short(start)}`
  return due ? dueText(due, now) : ''
}

// dueText is a due date as a tile says it: "today 17:00", "tomorrow",
// "in 3 days", "2 days ago", or the date.
export function dueText(due: string, now = new Date()): string {
  const d = new Date(due)
  const day = (x: Date) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime()
  const diff = Math.round((day(d) - day(now)) / 864e5)
  const time = d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
  if (diff === 0) return `today ${time}`
  if (diff === 1) return 'tomorrow'
  if (diff === -1) return 'yesterday'
  if (diff > 1 && diff < 7) return `in ${diff} days`
  if (diff < -1 && diff > -7) return `${-diff} days ago`
  return d.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: d.getFullYear() === now.getFullYear() ? undefined : 'numeric' })
}

// textOn picks dark or white text for a label's colour (WCAG contrast).
export function textOn(hex: string): string {
  const n = parseInt(hex, 16)
  const lin = (c: number) => {
    const s = c / 255
    return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4
  }
  const l = 0.2126 * lin(n >> 16) + 0.7152 * lin((n >> 8) & 255) + 0.0722 * lin(n & 255)
  return (l + 0.05) / 0.05 > 1.05 / (l + 0.05) ? '#1f1f1f' : '#ffffff'
}
