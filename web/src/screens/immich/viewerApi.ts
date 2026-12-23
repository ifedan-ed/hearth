// What the Immich side of Photos asks Hearth beyond the pickers' calls
// (api.ts): apart, so nothing else that offers Immich carries it.
import { api, type Schemas } from '../../api/client'
import type { Items } from './api'

export type Opening = Schemas['ImmichOpening']
export type Person = Schemas['ImmichPerson']
export type Details = Schemas['ImmichDetails']
export type Ways = Schemas['ImmichWays']
export type Page = Schemas['ImmichPage']
type Saved = Schemas['FileItem']

/** The ways to search, as Immich has them. */
export type By = 'meaning' | 'name' | 'description' | 'text'

const enc = encodeURIComponent

export const photosApi = {
  // narrow: '' for the whole timeline, or album=<id>, person=<id>, favourites=true.
  open: (narrow: string) => api<Opening>('GET', `/immich/timeline${narrow && '?' + narrow}`),
  month: (narrow: string, bucket: string) => api<Items>('GET', `/immich/month?bucket=${bucket}${narrow && '&' + narrow}`),
  ways: () => api<Ways>('GET', '/immich/ways'),
  search: (q: string, by: By, page = 1) => api<Page>('GET', `/immich/search?q=${enc(q)}&by=${by}&page=${page}`),
  people: (page: number) => api<Schemas['ImmichPeople']>('GET', `/immich/people?page=${page}`),
  person: (id: string) => api<Person>('GET', `/immich/people/${id}`),
  details: (id: string) => api<Details>('GET', `/immich/assets/${id}`),
  save: (id: string, folder: string) => api<Saved>('POST', `/immich/assets/${id}/save`, { folder }),
}

export const faceURL = (p: Person) => `/api/v1/immich/people/${p.id}/picture${p.version ? `?v=${enc(p.version)}` : ''}`
export const videoURL = (id: string) => `/api/v1/immich/assets/${id}/video`
export const originalURL = (id: string, download = false) => `/api/v1/immich/assets/${id}/original${download ? '?download=true' : ''}`
