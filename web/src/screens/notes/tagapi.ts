// Tags' requests (internal/notes/tags.go) and addresses, for the parts
// that load when tags are used.
import { api, type Schemas } from '../../api/client'

export type Tag = Schemas['NoteTag']

export const tagList = () => api<{ tags: Tag[] }>('GET', '/notes/tags').then((r) => r.tags)
export const tagPages = (tag: string, words: string, cursor: string) =>
  api<Schemas['NotesSearchOutputBody']>('GET', `/notes/search?limit=50&q=${encodeURIComponent(`tag:${tag} ${words}`.trim())}${cursor && '&cursor=' + encodeURIComponent(cursor)}`)
export const renameTag = (from: string, to: string) => api<Schemas['NoteTagRenamed']>('POST', '/notes/tags/rename', { from, to })
export const changeTags = (page: string, c: { addTag?: string; removeTag?: string }) => api<Schemas['NotePage']>('PATCH', `/notes/pages/${page}`, c)
export const tagHref = (tag: string) => `/notes/tags?t=${encodeURIComponent(tag)}`
