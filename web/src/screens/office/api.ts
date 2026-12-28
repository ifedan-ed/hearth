// The Office API as the screens use it (internal/office).
import { api, type Schemas } from '../../api/client'
import { inApp } from '../../lib/inApp'
import type { Place } from './place'

export type OfficeSession = Schemas['OfficeSession']
export type Mentioned = Schemas['Mentioned']
export type Kind = 'document' | 'spreadsheet' | 'presentation'
export type RepairResult = Schemas['OfficeRepairOutputBody']

export const officeApi = {
  // app: in Hearth's native apps (lib/inApp.ts) the engine's own header
  // leaves the file's name out (internal/office, OpenRequest.App), as the
  // app's bar shows it. A fact of the page, so every open says it, the
  // early one Files starts (early.ts) as well as the editor's.
  open: (fileId: number, mode: 'edit' | 'view', phone: boolean, dark: boolean, page = false, at?: Place) =>
    api<OfficeSession>('POST', '/office/open', { fileId, mode, phone, dark, at, ...(page ? { page } : {}), ...(inApp ? { app: true } : {}) }),
  openLink: (token: string, path: string, mode: 'edit' | 'view', visitor: string, name: string, phone: boolean, dark: boolean) =>
    api<OfficeSession>('POST', `/public/${encodeURIComponent(token)}/office/open`, { path, mode, visitor, name, phone, dark }),
  create: (folder: string, kind: Kind, name: string, templateId?: number) =>
    api<Schemas['FileItem']>('POST', '/office/new', { folder, kind, name, ...(templateId ? { templateId } : {}) }),
  templates: () => api<Schemas['OfficeTemplatesOutputBody']>('GET', '/office/templates'),
  // A picture of the person's, as a data: address the engine puts in the
  // document.
  picture: (id: number, signal?: AbortSignal) => api<Schemas['OfficePictureOutputBody']>('GET', `/office/pictures/${id}`, undefined, { signal }),
  // Where the engine fetches a file of the person's, for a few minutes.
  source: (fileId: number, kind: 'spreadsheet' | 'document', signal?: AbortSignal) => api<Schemas['OfficeSource']>('POST', '/office/sources', { fileId, kind }, { signal }),
  // People to offer after an @ in a comment, and those a comment names.
  people: (file: number, q: string) => api<Schemas['OfficePeopleOutputBody']>('GET', `/office/files/${file}/people?q=${encodeURIComponent(q)}`),
  mention: (file: number, addresses: string[], comment: string) => api<Mentioned>('POST', `/office/files/${file}/mentions`, { addresses, comment }),
  // The copy last made in a tab (the end of its access token).
  lastCopy: (session: string) => api<Schemas['OfficeCopyOutputBody']>('GET', `/office/copies/${encodeURIComponent(session)}`),
  repair: (file: number) => api<RepairResult>('POST', '/office/repair', { file }),
}

// phone: the engine's phone editor (its touch layout, keyboard and
// formatting sheets) for a phone held either way: up to 720 px wide, or a
// touch screen under 500 px tall (a phone on its side, which the desktop
// editor's small targets do not suit). The same test as the phone rules
// in styles.css and office.css.
export const isPhone = () => matchMedia('(max-width: 720px), (pointer: coarse) and (max-height: 500px)').matches

// isDark (lib/dark.ts): the page is drawn dark now, for the editor's
// "as Hearth" theme.
export { isDark } from '../../lib/dark'
