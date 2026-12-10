// Signing's API as its screens use it (internal/signing). Pictures travel
// as base64 PNG inside JSON, as the API's byte fields do.
import { api, type Schemas } from '../../api/client'

export type Mark = Schemas['SignatureMark']
export type Certs = Schemas['SigningCertificates']
export type Request = Schemas['SignRequest']
export type Signer = Schemas['RequestSigner']
export type InboxItem = Schemas['SigningInboxItem']
export type Verification = Schemas['SignatureVerification']
export type SignerView = Schemas['SignerView']
export type Box = Schemas['PageBox']
export type Draft = Schemas['SignDraft']
export type DraftBody = Schemas['DraftBody']
export type FieldKind = 'signature' | 'initials' | 'date' | 'name' | 'text'

export const sapi = {
  marks: () => api<Schemas['MarksOutputBody']>('GET', '/signing/marks').then((r) => r.marks),
  addMark: (role: 'signature' | 'initials', source: 'drawn' | 'typed' | 'image', png: string) =>
    api<Mark>('POST', '/signing/marks', { role, source, png }),
  setDefault: (id: number) => api('PUT', `/signing/marks/${id}/default`),
  removeMark: (id: number) => api('DELETE', `/signing/marks/${id}`),
  certs: () => api<Certs>('GET', '/signing/certificates'),
  issue: () => api<Certs>('POST', '/signing/certificates/hearth'),
  revoke: () => api<Certs>('DELETE', '/signing/certificates/hearth'),
  own: (p12: string, password: string) => api<Certs>('PUT', '/signing/certificates/own', { p12, password }),
  sign: (body: Schemas['SelfSign']) => api<Schemas['SignedFile']>('POST', '/signing/sign', body),
  verify: (file: number) => api<Verification>('GET', `/signing/verify?file=${file}`),
  sent: () => api<Schemas['RequestsOutputBody']>('GET', '/signing/requests').then((r) => r.requests ?? []),
  inbox: () => api<Schemas['InboxOutputBody']>('GET', '/signing/inbox').then((r) => r.items ?? []),
  create: (body: Schemas['NewSignRequest']) => api<Request>('POST', '/signing/requests', body),
  // Drafts: requests being prepared (draftsave.ts); sent through create
  // with draftId.
  drafts: () => api<Schemas['DraftsOutputBody']>('GET', '/signing/drafts').then((r) => r.drafts ?? []),
  draft: (id: number) => api<Draft>('GET', `/signing/drafts/${id}`),
  saveDraft: (body: Schemas['NewSignDraft']) => api<Draft>('POST', '/signing/drafts', body),
  updateDraft: (id: number, body: DraftBody) => api<Draft>('PUT', `/signing/drafts/${id}`, body),
  removeDraft: (id: number) => api('DELETE', `/signing/drafts/${id}`),
  request: (id: number) => api<Request>('GET', `/signing/requests/${id}`),
  remind: (id: number) => api<Request>('POST', `/signing/requests/${id}/remind`),
  addSigner: (id: number, body: Schemas['LateSigner']) => api<Request>('POST', `/signing/requests/${id}/signers`, body),
  assign: (id: number, signer: number, body: Schemas['NewRequestSigner']) => api<Request>('POST', `/signing/requests/${id}/signers/${signer}/assign`, body),
  removePlaceholder: (id: number, signer: number) => api<Request>('DELETE', `/signing/requests/${id}/signers/${signer}`),
  finish: (id: number) => api<Request>('POST', `/signing/requests/${id}/finish`),
  cancel: (id: number) => api<Request>('POST', `/signing/requests/${id}/cancel`),
  remove: (id: number) => api('DELETE', `/signing/requests/${id}`),
  // A signer's link (the public page).
  view: (token: string) => api<SignerView>('GET', `/sign/${token}`),
  signAs: (token: string, body: Schemas['SignerInput']) => api<SignerView>('POST', `/sign/${token}/sign`, body),
  decline: (token: string, reason: string) => api<SignerView>('POST', `/sign/${token}/decline`, { reason }),
  sendCode: (token: string) => api('POST', `/sign/${token}/code`),
  checkCode: (token: string, code: string) => api<SignerView>('POST', `/sign/${token}/verify`, { code }),
  consent: (token: string) => api<SignerView>('POST', `/sign/${token}/consent`),
  paper: (token: string, note: string) => api<SignerView>('POST', `/sign/${token}/paper`, { note }),
  hold: (id: number, hold: boolean) => api<Request>('PUT', `/signing/requests/${id}/hold`, { hold }),
  settings: () => api<SigningSettings>('GET', '/admin/signing'),
  setSettings: (body: Schemas['SigningSettingsInput']) => api<SigningSettings>('PUT', '/admin/signing', body),
  checkQTSP: () => api<Schemas['QTSPCheck']>('POST', '/admin/signing/qtsp-check'),
  previewMail: (kind: MailKind, wording: Schemas['Wording']) =>
    api<{ subject: string; html: string; text: string }>('POST', '/admin/signing/mail-preview', { kind, wording }),
}

export type SigningSettings = Schemas['SigningSettingsView']

export const markURL = (id: number) => `/api/v1/signing/marks/${id}/png`
export const requestDocURL = (id: number) => `/api/v1/signing/requests/${id}/document`
export const linkDocURL = (token: string) => `/api/v1/sign/${token}/document`
export const linkRecordURL = (token: string) => `/api/v1/sign/${token}/record`
export const requestRecordURL = (id: number) => `/api/v1/signing/requests/${id}/record`
export const statementURL = (id: number) => `/api/v1/signing/requests/${id}/statement`

// The identity checks a sender can choose, as the screens name them.
export const verifyWords: Record<string, string> = { link: 'Link only', email_code: 'Email code', account: 'Hearth sign-in' }

// A data: URL's base64 part, as the API takes pictures.
export const base64Of = (dataURL: string) => dataURL.slice(dataURL.indexOf(',') + 1)

// A file read as base64 (certificate files).
export function fileBase64(f: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const r = new FileReader()
    r.onload = () => resolve(base64Of(String(r.result)))
    r.onerror = () => reject(r.error)
    r.readAsDataURL(f)
  })
}

export const statusWords: Record<string, string> = {
  draft: 'Draft', active: 'Waiting for signatures', completed: 'Signed by everyone', declined: 'Declined',
  cancelled: 'Cancelled', expired: 'Expired', waiting: 'Waiting for others', pending: 'To sign', signed: 'Signed', unassigned: 'Not assigned yet',
}

export const fieldWords: Record<FieldKind, string> = { signature: 'Signature', initials: 'Initials', date: 'Date', name: 'Name', text: 'Text' }

export type FileRef = Schemas['FileRef']
export const fileRef = (id: number) => api<FileRef>('GET', `/signing/file?id=${id}`)

// MailKind is one of the signing mails (internal/signing mailtpl.go).
export type MailKind = Schemas['MailText']['kind']
