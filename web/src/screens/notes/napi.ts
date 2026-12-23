// Notes' requests (internal/httpapi/notes.go) and the shapes they answer,
// from the generated API types.
import { api, type Schemas } from '../../api/client'

export type Notebook = Schemas['Notebook']
export type Section = Schemas['NoteSection']
export type PageInfo = Schemas['NotePageInfo']
export type Page = Schemas['NotePage']
export type PageRef = Schemas['NotePageRef']
export type Saved = Schemas['NoteSaved']
export type Viewer = Schemas['NoteViewer']
export type Imported = Schemas['NotesImported']
// A paste read by the server: what it found and the blocks to insert.
export type Pasted = { kind: '' | 'html' | 'markdown' | 'table'; blocks: DocJSON[] }
// A document as the editor holds it (ProseMirror JSON).
export type DocJSON = { type: string; attrs?: Record<string, unknown>; content?: DocJSON[]; text?: string; marks?: { type: string; attrs?: Record<string, unknown> }[] }

// The base64 the API uses for bytes, both ways.
import { toB64, fromB64 } from '../../lib/base64'
export { toB64, fromB64 }

const P = '/notes'

export const napi = {
  notebooks: () => api<{ notebooks: Notebook[] }>('GET', `${P}/notebooks`).then((r) => r.notebooks),
  createNotebook: (name: string, kind: 'notebook' | 'diary' = 'notebook') => api<Notebook>('POST', `${P}/notebooks`, { name, kind }),
  // The default folder (Notes in the notebook Notes), made when missing:
  // where a new page made outside a section goes.
  defaultFolder: () => api<Schemas['NoteDefault']>('POST', `${P}/default`),
  updateNotebook: (id: number, s: { name?: string; color?: string; after?: number }) => api('PATCH', `${P}/notebooks/${id}`, s),
  deleteNotebook: (id: number) => api('DELETE', `${P}/notebooks/${id}`),
  createSection: (notebook: number, name: string) => api<Section>('POST', `${P}/notebooks/${notebook}/sections`, { name }),
  updateSection: (id: number, s: { name?: string; color?: string; after?: number }) => api('PATCH', `${P}/sections/${id}`, s),
  deleteSection: (id: number) => api('DELETE', `${P}/sections/${id}`),
  pages: (section: number) => api<{ pages: PageInfo[] }>('GET', `${P}/sections/${section}/pages`).then((r) => r.pages),
  createPage: (section: number, title: string, doc?: DocJSON) => api<Page>('POST', `${P}/sections/${section}/pages`, { title, doc }),
  page: (id: string) => api<Page>('GET', `${P}/pages/${id}`),
  save: (id: string, doc: DocJSON, ystate?: Uint8Array, yseq?: number) =>
    api<Saved>('PUT', `${P}/pages/${id}`, { doc, ystate: ystate ? toB64(ystate) : undefined, yseq }),
  change: (id: string, c: { title?: string; sectionId?: number; after?: string }) => api<Page>('PATCH', `${P}/pages/${id}`, c),
  deletePage: (id: string) => api('DELETE', `${P}/pages/${id}`),
  place: (id: string, sectionId: number) => api('POST', `${P}/pages/${id}/placements`, { sectionId }),
  unplace: (id: string, sectionId: number) => api('DELETE', `${P}/pages/${id}/placements/${sectionId}`),
  addFile: (id: string, file: Blob, name: string) =>
    api<{ src: string; path: string; etag: string }>('POST', `${P}/pages/${id}/files?name=${encodeURIComponent(name)}`, undefined, { raw: file, type: file.type || 'application/octet-stream' }),
  initY: (id: string, state: Uint8Array, etag: string) => api('POST', `${P}/pages/${id}/ystate`, { state: toB64(state), etag }),
  push: (id: string, data: Uint8Array) => api<{ seq: number }>('POST', `${P}/pages/${id}/updates`, { data: toB64(data) }),
  updatesAfter: (id: string, after: number) => api<{ updates: { seq: number; data: string }[]; last: number }>('GET', `${P}/pages/${id}/updates?after=${after}`),
  join: (id: string) => api<{ viewers: Viewer[] }>('POST', `${P}/pages/${id}/presence`).then((r) => r.viewers),
  leave: (id: string) => api('DELETE', `${P}/pages/${id}/presence`),
  search: (q: string) => api<{ pages: PageRef[] }>('GET', `${P}/search?q=${encodeURIComponent(q)}`).then((r) => r.pages),
  recent: () => api<{ pages: PageRef[] }>('GET', `${P}/recent`).then((r) => r.pages),
  byFile: (fileId: number) => api<{ id: string }>('GET', `${P}/by-file/${fileId}`).then((r) => r.id),
  clip: (c: { sectionId: number; url: string; title?: string; html: string; selection?: boolean }) => api<{ id: string }>('POST', `${P}/clip`, c).then((r) => r.id),
  // paste: a clipboard that may be more than words (HTML with a table,
  // Markdown, tab-separated rows) as blocks of a page; kind is empty
  // when there is nothing to convert (internal/notes/paste).
  paste: (html: string, text: string) => api<Pasted>('POST', `${P}/paste`, { html: html || undefined, text: text || undefined }),
  importFile: (kind: string, name: string, file: Blob, onProgress: (sent: number) => void) =>
    api<Imported>('POST', `${P}/import?kind=${kind}&name=${encodeURIComponent(name)}`, undefined, { raw: file, type: 'application/octet-stream', onProgress }),
  importFolder: (path: string, name: string) => api<Imported>('POST', `${P}/import-folder`, { path, name }),
}

// fileURL is the address of a file a page points at (src relative to the
// page's own file), through Files' content endpoint.
export function fileURL(pagePath: string, src: string): string {
  return '/api/v1/files/content?path=' + encodeURIComponent(resolvePath(pagePath, src))
}

// resolvePath joins a page's folder and a relative path.
export function resolvePath(pagePath: string, src: string): string {
  const parts = pagePath.split('/').slice(0, -1)
  for (const seg of src.split('/')) {
    if (seg === '..') parts.pop()
    else if (seg && seg !== '.') parts.push(seg)
  }
  return parts.join('/') || '/'
}

// Remembered per browser: the last section open (a convenience).
export function lastSection(): number | null {
  try {
    const v = Number(localStorage.getItem('hearth.notes.section'))
    return v > 0 ? v : null
  } catch {
    return null
  }
}
export function rememberSection(id: number) {
  try {
    localStorage.setItem('hearth.notes.section', String(id))
  } catch {
    /* private mode */
  }
}

// Full width (the page's menu): the page fills the pane instead of the
// 860 px sheet. Remembered per browser, as Files' view is: it belongs to
// the screen (a wide monitor at a desk, a laptop elsewhere), not to the
// page or the person.
export function fullWidth(): boolean {
  try {
    return localStorage.getItem('hearth.notes.fullWidth') === '1'
  } catch {
    return false
  }
}
export function rememberFullWidth(on: boolean) {
  try {
    if (on) localStorage.setItem('hearth.notes.fullWidth', '1')
    else localStorage.removeItem('hearth.notes.fullWidth')
  } catch {
    /* private mode */
  }
}

// The notebooks folded away in the navigation, by id: remembered per
// person on this browser (two people sharing a computer fold their own).
const foldKey = (me: number) => `hearth.notes.folded.${me}`
export function foldedBooks(me: number): number[] {
  try {
    const v = JSON.parse(localStorage.getItem(foldKey(me)) ?? '[]')
    return Array.isArray(v) ? v.filter((x): x is number => typeof x === 'number') : []
  } catch {
    return []
  }
}
export function rememberFolded(me: number, ids: number[]) {
  try {
    if (ids.length) localStorage.setItem(foldKey(me), JSON.stringify(ids))
    else localStorage.removeItem(foldKey(me))
  } catch {
    /* private mode */
  }
}

// The diary's section last open here (so opening it again asks for its
// days before the notebooks have loaded), and whether a diary is still
// offered to the person on this browser.
export const lastDiary = () => Number(kept('hearth.notes.diary'))
export const rememberDiary = (section: number) => keep('hearth.notes.diary', String(section))
export const diaryOffered = (me: number) => !kept(`hearth.notes.noDiary.${me}`)
export const refuseDiary = (me: number) => keep(`hearth.notes.noDiary.${me}`, '1')
function kept(key: string): string | null {
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}
function keep(key: string, v: string) {
  try {
    localStorage.setItem(key, v)
  } catch {
    /* private mode */
  }
}
