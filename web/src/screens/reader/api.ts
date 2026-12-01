// The readers' API as the screens use it (internal/reader), and the small
// sums both readers share: progress through a book, sentences to read.
import { api, ApiError, csrfToken, type Schemas } from '../../api/client'

export type Opened = Schemas['Opened']
export type Mark = Schemas['ReaderMark']
export type TOCEntry = Schemas['TOCEntry']
export type LibraryItem = Schemas['LibraryItem']
export type ReaderSettings = Schemas['Mine']
// Search is what a search inside the file found; its places are Found
// (view.ts) as the views use them.
export type Search = { found: import('./view').Found[]; more: boolean; state: string; reason?: string }
export type Color = 'yellow' | 'green' | 'blue' | 'pink' | 'purple'
export const COLORS: Color[] = ['yellow', 'green', 'blue', 'pink', 'purple']
// How a highlight is drawn: a colour behind the words, a line under them,
// or a line through them.
export type Style = 'highlight' | 'underline' | 'strike'
export const STYLES: Style[] = ['highlight', 'underline', 'strike']
export type Bookmark = { id: number; position: EpubPosition | PdfPosition; percent: number; label: string; created: string }
export type HubMark = Mark & { fileId: number; title: string; kind: string; where: string }
export type Shelf = { id: number; name: string; files: number }

// Where a mark is: an EPUB's chapter and text offsets in it (and the
// chapter's title, for the highlights hub), or a PDF's page and boxes on
// it (fractions of the page, top-left origin).
export type EpubAnchor = { chapter: number; start: number; end: number; label?: string }
export type PdfAnchor = { page: number; rects: [number, number, number, number][] }
// offset: the first character on screen (text.ts firstShown), which finds
// the place again at any text size; at, the fraction of the chapter's
// height, is kept for places saved before it.
export type EpubPosition = { chapter: number; at: number; offset?: number }
export type PdfPosition = { page: number; at: number }

const base = (id: number) => `/reader/${id}`

export const readerApi = {
  library: () => api<Schemas['ReaderLibraryOutputBody']>('GET', '/reader/library'),
  open: (id: number) => api<Opened>('POST', base(id) + '/open'),
  forget: (id: number) => api('DELETE', base(id)),
  chapter: (id: number, n: number) => api<Schemas['ReaderChapterOutputBody']>('GET', `${base(id)}/chapters/${n}`),
  progress: (id: number, position: EpubPosition | PdfPosition, percent: number, title?: string) =>
    api('PUT', base(id) + '/progress', { position, percent: Math.max(0, Math.min(100, percent)), ...(title ? { title } : {}) }),
  addMark: (id: number, anchor: EpubAnchor | PdfAnchor, quote: string, color: Color, style: Style, note = '') =>
    api<Mark>('POST', base(id) + '/marks', { anchor, quote: quote.slice(0, 5000), color, style, note }),
  changeMark: (id: number, mark: number, note: string, color: string, style: string) => api<Mark>('PUT', `${base(id)}/marks/${mark}`, { note, color, style }),
  addBookmark: (id: number, position: EpubPosition | PdfPosition, percent: number, label: string) =>
    api<Bookmark>('POST', base(id) + '/bookmarks', { position, percent: Math.max(0, Math.min(100, percent)), label: label.slice(0, 200) }),
  deleteBookmark: (id: number, b: number) => api('DELETE', `${base(id)}/bookmarks/${b}`),
  hub: (q: { q?: string; color?: string; beforeAt?: string; beforeId?: number }) => {
    const p = new URLSearchParams()
    for (const [k, v] of Object.entries(q)) if (v !== undefined && v !== '') p.set(k, String(v))
    return api<{ marks: HubMark[]; more: boolean }>('GET', '/reader/library/highlights?' + p.toString())
  },
  // exportUrl is where a browser downloads highlights (file 0: every file's).
  exportUrl: (file: number, format: 'md' | 'csv' | 'json') => `/api/v1/reader/library/highlights/export?file=${file}&format=${format}`,
  toNotes: (file: number, section: number) => api<{ page: string }>('POST', '/reader/library/highlights/notes', { file, section }),
  shelves: () => api<{ shelves: Shelf[] }>('GET', '/reader/library/shelves'),
  addShelf: (name: string) => api<Shelf>('POST', '/reader/library/shelves', { name }),
  renameShelf: (id: number, name: string) => api('PUT', `/reader/library/shelves/${id}`, { name }),
  deleteShelf: (id: number) => api('DELETE', `/reader/library/shelves/${id}`),
  shelve: (shelf: number, file: number, on: boolean) => api(on ? 'PUT' : 'DELETE', `/reader/library/shelves/${shelf}/files/${file}`),
  deleteMark: (id: number, mark: number) => api('DELETE', `${base(id)}/marks/${mark}`),
  find: (id: number, q: string) => api<Search>('GET', `${base(id)}/find?q=${encodeURIComponent(q)}`),
  // librarySearch finds words in the text of one's books and PDFs (internal/reader search.go).
  librarySearch: (q: string, signal?: AbortSignal) => api<Schemas['LibrarySearch']>('GET', `/reader/library/search?q=${encodeURIComponent(q)}`, undefined, { signal }),
  settings: () => api<ReaderSettings>('GET', '/me/reader'),
  saveSettings: (s: ReaderSettings) =>
    api<ReaderSettings>('PUT', '/me/reader', { model: s.model, voice: s.voice, speed: s.speed, theme: s.theme, fontSize: s.fontSize, width: s.width,
      face: s.face, lineHeight: s.lineHeight, margins: s.margins, flow: s.flow, translateTo: s.translateTo }),
}

// Look up (internal/dict, internal/translate): the languages it gives
// words in, a word's definitions and dictionary translations, and a
// phrase's translation, streamed.
export type Lang = 'es' | 'fr' | 'en'
export const LANGS: [Lang, string][] = [['es', 'Spanish'], ['fr', 'French'], ['en', 'English']]
export type Found = Schemas['WordLookup']

// lookup asks the dictionaries about the selected words. from is the
// book's language when it says one Look up knows.
export const lookup = (q: string, to: Lang, from?: Lang, signal?: AbortSignal) => {
  const p = new URLSearchParams({ q: q.slice(0, 200), to })
  if (from) p.set('from', from)
  return api<Found>('GET', '/reader/lookup?' + p.toString(), undefined, { signal })
}

// translate streams a phrase's translation: onPiece is called with the
// text so far as each sentence or batch comes back.
export async function translate(text: string, to: Lang, from: Lang | undefined, onPiece: (soFar: string) => void, signal?: AbortSignal): Promise<string> {
  const res = await fetch('/api/v1/reader/translate', {
    method: 'POST', credentials: 'same-origin', signal,
    headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrfToken() },
    body: JSON.stringify({ text, to, ...(from ? { from } : {}) }),
  })
  if (!res.ok || !res.body) {
    const data = await res.json().catch(() => ({}))
    throw new ApiError(res.status, data.code ?? 'error', data.message ?? res.statusText)
  }
  const reader = res.body.pipeThrough(new TextDecoderStream()).getReader()
  let buf = ''
  let out = ''
  for (;;) {
    const { value, done } = await reader.read()
    if (done) break
    buf += value
    let nl = buf.indexOf('\n')
    for (; nl >= 0; nl = buf.indexOf('\n')) {
      const line = JSON.parse(buf.slice(0, nl)) as { text?: string; done?: boolean; error?: { code: string; message: string } }
      buf = buf.slice(nl + 1)
      if (line.error) throw new ApiError(502, line.error.code, line.error.message)
      if (line.text) onPiece((out += line.text))
      if (line.done) return out
    }
  }
  return out
}

// langOf is a book's language as Look up knows it ("es-MX" is es), or
// undefined.
export function langOf(code?: string): Lang | undefined {
  const l = code?.toLowerCase().split(/[-_]/)[0]
  return l === 'es' || l === 'fr' || l === 'en' ? l : undefined
}

// speak fetches one piece of text read aloud, as audio.
export const speak = (text: string, signal?: AbortSignal) => audio('/api/v1/reader/speech', { text }, signal)

// sample fetches the settings' sample sentence in a model's voice.
export const sample = (model: string, voice: string, signal?: AbortSignal) => audio('/api/v1/reader/voices/sample', { model, voice }, signal)

// audio posts JSON and takes audio back. It is not JSON, so it does not
// go through api(); the CSRF token goes along by hand. The Copilot's read
// aloud (copilot/aloud.ts) posts through it too.
export async function audio(path: string, body: unknown, signal?: AbortSignal): Promise<Blob> {
  const res = await fetch(path, {
    method: 'POST', credentials: 'same-origin', signal,
    headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrfToken() },
    body: JSON.stringify(body),
  })
  if (!res.ok) {
    const data = await res.json().catch(() => ({}))
    throw new ApiError(res.status, data.code ?? 'error', data.message ?? res.statusText)
  }
  return res.blob()
}

// epubPercent is how far through a book a place is, weighing each chapter
// by its size.
export function epubPercent(weights: number[], p: EpubPosition): number {
  const total = weights.reduce((a, b) => a + b, 0) || 1
  const before = weights.slice(0, p.chapter).reduce((a, b) => a + b, 0)
  return ((before + (weights[p.chapter] ?? 0) * p.at) / total) * 100
}

// pdfPercent is how far through a PDF a place is.
export function pdfPercent(pages: number, p: PdfPosition): number {
  return pages ? ((p.page - 1 + p.at) / pages) * 100 : 0
}

// A piece of text to read aloud, and where it starts and ends in the text
// it came from.
export type Piece = { text: string; start: number; end: number }

// sentences cuts text into the pieces read aloud one at a time: sentences,
// with very short ones joined to the next (a model reads "I." oddly, and
// each request costs a pause), and very long ones cut at a comma or a
// space (the server takes at most 2000 characters).
export function sentences(text: string, lang = 'en'): Piece[] {
  const out: Piece[] = []
  const seg = typeof Intl !== 'undefined' && 'Segmenter' in Intl ? new Intl.Segmenter(lang, { granularity: 'sentence' }) : null
  const parts: { start: number; end: number }[] = []
  if (seg) {
    for (const s of seg.segment(text)) parts.push({ start: s.index, end: s.index + s.segment.length })
  } else {
    const re = /[^.!?]+[.!?]+["')\]]*\s*|[^.!?]+$/g
    for (let m = re.exec(text); m; m = re.exec(text)) parts.push({ start: m.index, end: m.index + m[0].length })
  }
  let pending: { start: number; end: number } | null = null
  const push = (start: number, end: number) => {
    // Trim the white space off both ends, keeping the offsets true.
    while (start < end && /\s/.test(text[start])) start++
    while (end > start && /\s/.test(text[end - 1])) end--
    if (end > start && /[\p{L}\p{N}]/u.test(text.slice(start, end))) out.push({ text: text.slice(start, end), start, end })
  }
  for (const p of parts) {
    const span: { start: number; end: number } = pending ? { start: pending.start, end: p.end } : p
    if (text.slice(span.start, span.end).trim().length < 24) {
      pending = span
      continue
    }
    pending = null
    // Long sentences: cut near 600 characters.
    let s = span.start
    while (span.end - s > 700) {
      const window = text.slice(s, s + 600)
      const cut = Math.max(window.lastIndexOf(', '), window.lastIndexOf('; '), window.lastIndexOf(' '))
      const at = cut > 200 ? s + cut + 1 : s + 600
      push(s, at)
      s = at
    }
    push(s, span.end)
  }
  if (pending) push(pending.start, pending.end)
  return out
}
