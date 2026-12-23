// The stand-in ArchiveBox (scripts/standin-archivebox: made-up pages),
// offered in Administration and connected by the people a spec names, each
// with the stand-in's key.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { adminPassword, api, password } from './helpers'

export const ARCHIVE = 'https://archive.example.org'
export const ARCHIVE_KEY = 'standin-archivebox-key'

const root = process.env.E2E_WORK_ROOT ?? fileURLToPath(new URL('../../.work/e2e', import.meta.url))

/** Where this run's stand-in listens (scripts/e2e-server.sh writes it). */
export const archiveServer = () => 'http://' + readFileSync(`${root}/archivebox.addr`, 'utf8').trim()

/** Offers the archive (every project the same one) and connects a person,
 *  who then has Saved pages; no name: offers it only. */
export async function savedPagesFor(baseURL: string, username?: string, pw = password) {
  const a = await api(baseURL, 'admin', adminPassword())
  await a.call('PUT', '/admin/saved-pages', { url: ARCHIVE, serverUrl: archiveServer() })
  await a.dispose()
  if (!username) return
  const p = await api(baseURL, username, pw)
  await p.call('PUT', '/saved-pages/connection', { url: ARCHIVE, key: ARCHIVE_KEY })
  await p.dispose()
}
