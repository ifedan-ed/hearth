// Files' archives (internal/archives): compress, look inside, extract,
// and the jobs that do the work in the background.
import { api, type Schemas } from '../../../api/client'

export type ArchiveJob = Schemas['ArchiveJob']
export type Listing = Schemas['ArchiveListing']

export const archivesApi = {
  contents: (path: string, password = '') => api<Listing>('POST', '/files/archives/contents', password ? { path, password } : { path }),
  compress: (body: { paths: string[]; name: string; password?: string; store?: boolean }) => api<ArchiveJob>('POST', '/files/archives/compress', body),
  extract: (body: { path: string; into: 'here' | 'folder'; entries?: string[]; password?: string }) => api<ArchiveJob>('POST', '/files/archives/extract', body),
  jobs: () => api<Schemas['ArchiveJobsOutputBody']>('GET', '/files/archives/jobs'),
  cancel: (id: number) => api<ArchiveJob>('POST', `/files/archives/jobs/${id}/cancel`),
}
