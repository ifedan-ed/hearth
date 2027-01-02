// The Files API as the screens use it.
import { api, ApiError, lost, type Schemas } from '../../api/client'
import { download } from '../../lib/download'

export type Item = Schemas['FileItem']
export type Quota = Schemas['Quota']

const enc = encodeURIComponent

export const filesApi = {
  // links: also one's downloads from links still waiting or running
  // (X-Hearth-Links), asked on Files' first listing of a page only.
  list: (p: string, links = false, signal?: AbortSignal) => api<Schemas['ListOutputBody']>('GET', `/files/list?path=${enc(p)}`, undefined,
    { signal, headers: links ? { 'X-Hearth-Links': 'true' } : undefined }),
  stat: (p: string) => api<Item>('GET', `/files/stat?path=${enc(p)}`),
  // An item by id, at its place in one's own tree (internal links).
  byId: (id: number) => api<Item>('GET', `/files/by-id/${id}`),
  // e2ee: end to end from the start (the organisation's encryption
  // policy, O4); its first metadata follows from createFolder.
  mkdir: (p: string, e2ee = false) => api<Item>('POST', '/files/folder', e2ee ? { path: p, e2ee } : { path: p }),
  move: (from: string, to: string, overwrite = false) => api<Item>('POST', '/files/move', { from, to, overwrite }),
  copy: (from: string, to: string, overwrite = false) => api<Item>('POST', '/files/copy', { from, to, overwrite }),
  remove: (p: string) => api<Schemas['DeletedOutputBody'] | undefined>('DELETE', `/files?path=${enc(p)}`),
  // A file the virus scan found something in, deleted for good.
  deleteFinding: (p: string, id: number) => api('DELETE', `/files/findings/${id}?path=${enc(p)}`),
  favourite: (p: string, on: boolean) => api('PUT', '/files/favourite', { path: p, on }),
  setTag: (p: string, tag: string, on: boolean) => api<Schemas['Tag']>('PUT', '/files/tags', { path: p, tag, on }),
  tags: () => api<Schemas['TagsOutputBody']>('GET', '/tags'),
  tagged: (id: number) => api<Schemas['ItemsOutputBody']>('GET', `/tags/${id}/files`),
  recent: () => api<Schemas['ItemsOutputBody']>('GET', '/files/recent'),
  favourites: () => api<Schemas['ItemsOutputBody']>('GET', '/files/favourites'),
  search: (q: string, limit = 20, signal?: AbortSignal) => api<Schemas['SearchFilesOutputBody']>('GET', `/files/search?q=${enc(q)}&limit=${limit}`, undefined, { signal }),
  trash: () => api<Schemas['TrashOutputBody']>('GET', '/trash'),
  restore: (id: number) => api<Item>('POST', `/trash/${id}/restore`),
  purge: (id: number) => api('DELETE', `/trash/${id}`),
  emptyTrash: () => api('DELETE', '/trash'),
  versions: (p: string) => api<Schemas['VersionsOutputBody']>('GET', `/files/versions?path=${enc(p)}`),
  restoreVersion: (p: string, vid: number) => api<Item>('POST', `/files/versions/${vid}/restore`, { path: p }),
  labelVersion: (p: string, vid: number, label: string) => api('PATCH', `/files/versions/${vid}`, { path: p, label }),
  // What changed from a version to the current file, read on the server
  // (internal/versiondiff).
  compareVersion: (p: string, vid: number) => api<Schemas['Comparison']>('GET', `/files/versions/${vid}/compare?path=${enc(p)}`),
  comments: (p: string) => api<Schemas['CommentsOutputBody']>('GET', `/files/comments?path=${enc(p)}`),
  addComment: (p: string, body: string) => api<Schemas['Comment']>('POST', '/files/comments', { path: p, body }),
  editComment: (p: string, id: number, body: string) => api('PATCH', `/files/comments/${id}`, { path: p, body }),
  deleteComment: (p: string, id: number) => api('DELETE', `/files/comments/${id}?path=${enc(p)}`),
  // save replaces a file's content from an editor, only if it is still
  // the version loaded (etag): otherwise 412 "The file changed meanwhile".
  save: (p: string, body: Blob, etag: string, expectedFileId?: number) =>
    api<Item>('PUT', `/files/content?path=${enc(p)}${expectedFileId ? '&expectedFileId=' + expectedFileId : ''}`, undefined,
      { raw: body, type: body.type || 'application/octet-stream', headers: { 'If-Match': etag } }),
  // create writes a new file, refused (409) if one of that name exists.
  create: (p: string, body: Blob) =>
    api<Item>('PUT', `/files/content?overwrite=false&path=${enc(p)}`, undefined, { raw: body, type: body.type || 'application/octet-stream' }),
  activity: (before = 0, p = '') =>
    api<Schemas['ActivityOutputBody']>('GET', `/activity?limit=50&before=${before}${p ? `&path=${enc(p)}` : ''}`),
}

// URLs the browser loads itself (images, media, downloads).
export const urls = {
  content: (p: string, download = false) => `/api/v1/files/content?path=${enc(p)}${download ? '&download=true' : ''}`,
  preview: (p: string, size = 256) => `/api/v1/files/preview?path=${enc(p)}&w=${size}&h=${size}`,
  // By their ids when the paths would make an address too long to send
  // (a proxy refuses one of about 20 KB, and a download says nothing).
  zip: (items: { id: number; path: string }[], name: string) => {
    const at = (each: (it: { id: number; path: string }) => string) => `/api/v1/files/zip?name=${enc(name)}&` + items.map(each).join('&')
    const paths = at((it) => `path=${enc(it.path)}`)
    return paths.length > 8000 ? at((it) => `id=${it.id}`) : paths
  },
  version: (p: string, vid: number) => `/api/v1/files/versions/${vid}/content?path=${enc(p)}`,
}

// download starts a download without leaving the page (lib/download.ts).
export { download }

/** downloadItems downloads what is selected: a file as it is, more (or a
 *  folder) as one zip. A zip takes 1,000 items at most (the server's
 *  rule); false when there are more, nothing being downloaded. */
export function downloadItems(items: { id: number; path: string; isDir?: boolean }[], name: string): boolean {
  if (items.length > 1000) return false
  download(items.length === 1 && !items[0].isDir ? urls.content(items[0].path, true) : urls.zip(items, name))
  return true
}

/** fileText is a file's text; a refusal throws with the server's words. */
export async function fileText(p: string, signal?: AbortSignal): Promise<string> {
  const r = await fetch(urls.content(p), { signal, credentials: 'same-origin' })
  if (r.ok) return r.text()
  const d = await r.json().catch(() => ({}))
  throw new ApiError(r.status, d.code ?? 'error', d.message ?? '')
}

/** What to say of a request that failed: the server's words, or that it
 *  was not reached. */
export const reached = (e: unknown) => (lost(e) ? new ApiError(0, 'network', 'No connection') : e)

// Permission bits (as the server's files.Perm).
export const P = { read: 1, update: 2, create: 4, delete: 8, share: 16 }
export const can = (it: { permissions: number }, bit: number) => (it.permissions & bit) === bit
