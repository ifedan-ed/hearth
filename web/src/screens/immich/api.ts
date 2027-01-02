// A person's own Immich (internal/httpapi/immich.go): the connection made
// in Settings, what the picker reads, its Favourite and Delete (to
// Immich's trash), and Send to Immich. Every call acts with the person's
// own key on the server. Pictures come through Hearth, cached.
import { api, type Schemas } from '../../api/client'

export type Status = Schemas['ImmichStatus']
export type Month = Schemas['ImmichMonth']
export type Items = Schemas['ImmichItems']
export type Album = Schemas['ImmichAlbum']

const enc = encodeURIComponent

export const immichApi = {
  status: () => api<Status>('GET', '/immich'),
  connect: (url: string, key: string) => api<Status>('PUT', '/immich', { url, key }),
  disconnect: () => api('DELETE', '/immich'),
  admin: () => api<Schemas['ImmichAdminOutputBody']>('GET', '/admin/immich'),
  setDefault: (defaultUrl: string) => api<Schemas['ImmichAdminOutputBody']>('PUT', '/admin/immich', { defaultUrl }),
  months: (album = '') => api<{ months: Month[] | null }>('GET', `/immich/months${album ? `?album=${album}` : ''}`),
  month: (bucket: string, album = '') => api<Items>('GET', `/immich/month?bucket=${bucket}${album ? `&album=${album}` : ''}`),
  albums: () => api<{ albums: Album[] | null }>('GET', '/immich/albums'),
  search: (q: string, page = 1) => api<Schemas['ImmichPage']>('GET', `/immich/search?q=${enc(q)}&page=${page}`),
  favourite: (id: string, favourite: boolean) => api('PUT', `/immich/assets/${id}/favourite`, { favourite }),
  trash: (assets: string[]) => api('POST', '/immich/trash', { assets }),
  send: (file: number) => api<{ url: string; already: boolean }>('POST', '/immich/send', { file }),
}

// A thumbnail's address: with its ThumbHash it is kept by the browser for
// good (a changed picture has another).
export const thumbURL = (id: string, hash: string, size: 'thumbnail' | 'preview' = 'thumbnail') =>
  `/api/v1/immich/assets/${id}/picture/${size}${hash ? `?v=${enc(hash)}` : ''}`

// An album's cover. Not the cover's own thumbnail: Immich may have chosen
// an archived picture, which Hearth does not show.
export const coverURL = (a: Album) => `/api/v1/immich/albums/${a.id}/cover?cover=${a.cover}${a.version ? `&v=${enc(a.version)}` : ''}`

// original fetches a picked photo's original as a File, for the target's
// own upload (Talk, Mail, Notes, Spaces).
export async function original(id: string): Promise<File> {
  const r = await fetch(`/api/v1/immich/assets/${id}/original`, { credentials: 'same-origin' })
  if (!r.ok) throw new Error('Immich did not send the photo')
  const blob = await r.blob()
  const cd = r.headers.get('Content-Disposition') ?? ''
  const whole = /filename\*=UTF-8''([^;]+)/i.exec(cd)?.[1] // with every letter
  const name = whole ? decodeURIComponent(whole) : /filename="([^"]+)"/i.exec(cd)?.[1] ?? `${id}.jpg`
  return new File([blob], name, { type: blob.type || 'image/jpeg' })
}

// isMedia: what Send to Immich takes.
export const isMedia = (mime: string) => mime.startsWith('image/') || mime.startsWith('video/')
