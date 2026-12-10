// The PDF workspace's API as the screens use it (internal/pdfops).
import { api, ApiError, type Schemas } from '../../api/client'

export type PDFInfo = Schemas['PDFInfo']
export type PDFDoc = Schemas['PDFDoc']
export type PDFOp = Schemas['PDFOp']
export type FileNode = Schemas['FileNode']
// The files a tool made.
export type Made = { files: Schemas['FileItem'][] }
export type Redaction = Schemas['PDFRedaction']
export type Found = Schemas['PDFFound']
export type Redacted = Schemas['PDFRedacted']
export type Comparison = Schemas['PDFComparison']
export type Properties = Schemas['PDFProperties']
export type Stamp = Schemas['PDFStamp']
// A bookmark as the engine lists it (bookmark_list).
export type Bookmark = { path: number[]; title: string; page: number | null; open: boolean; children: Bookmark[] }

// The way back from a block edit (pdfops PDFUndo).
export type PDFUndo = Schemas['PDFUndo']

// A picture on a page, as the engine lists them; rect in points from the
// page's top-left corner.
export type Picture = { image: number; rect: [number, number, number, number]; visible_rect: number[] | null; has_editor_crop?: boolean; kind: string; pixels: [number, number] }
export type Field = { name: string; type: string; value: unknown; page: number; rect: number[] }

// Agreed is what the person accepted when the server asked before a
// change (Workspace's question): that it makes the PDF's signatures
// invalid, or that letters a block's fonts lack are drawn in a matching
// standard face.
export type Agreed = { breakSignatures?: boolean; substitute?: boolean }

const withAgreed = (ops: PDFOp[], a?: Agreed) => (a?.substitute ? ops.map((o) => (o.op === 'edit_block' ? { ...o, substitute: true } : o)) : ops)

export const pdfApi = {
  open: (id: number) => api<PDFInfo>('GET', `/pdf/${id}`),
  recent: () => api<{ files: FileNode[] }>('GET', '/pdf/recent'),
  save: (id: number, etag: string, data: Uint8Array) =>
    api<PDFDoc>('PUT', `/pdf/${id}/content?etag=${encodeURIComponent(etag)}`, undefined, { raw: data as BodyInit, type: 'application/pdf' }),
  // append is save with only what pdf.js appended to the file: the bytes
  // after its first `after`, which hash to `hash` (SHA-256, hex). The
  // server puts them after the file it has; its answer has the way back.
  append: (id: number, etag: string, tail: Uint8Array, after: number, hash: string) =>
    api<PDFDoc>('PUT', `/pdf/${id}/content?etag=${encodeURIComponent(etag)}&after=${after}&hash=${hash}`, undefined, { raw: tail as BodyInit, type: 'application/pdf' }),
  edit: (id: number, etag: string, ops: PDFOp[], agreed?: Agreed) =>
    api<PDFDoc>('POST', `/pdf/${id}/edit`, { etag, ops: withAgreed(ops, agreed), breakSignatures: agreed?.breakSignatures }),
  undo: (id: number, etag: string, undo: PDFUndo) => api<PDFDoc>('POST', `/pdf/${id}/undo`, { etag, undo }),
  images: (id: number, page: number) => api<{ images: Picture[] }>('GET', `/pdf/${id}/images?page=${page}`),
  // where asks the content index which pages have the words (the
  // reader's Find, internal/reader find.go): its state is "ready" when
  // the index has read the file. For the search's reading order only.
  where: (id: number, q: string) => api<{ found: { page?: number }[]; state: string }>('GET', `/reader/${id}/find?q=${encodeURIComponent(q)}`),
  fields: (id: number) => api<{ fields: Field[] }>('GET', `/pdf/${id}/fields`),
  extract: (id: number, pages: number[]) => api<Made>('POST', `/pdf/${id}/extract`, { pages }),
  split: (id: number, how: Schemas['PDFSplit']) => api<Made>('POST', `/pdf/${id}/split`, how),
  merge: (files: number[], folder: string, name: string) => api<FileNode>('POST', '/pdf/merge', { files, folder, name }),
  compress: (id: number, etag: string, preset: 'standard' | 'mobile', signal?: AbortSignal) =>
    api<Schemas['PDFCompressed']>('POST', `/pdf/${id}/compress`, { etag, preset }, { signal }),
  // Queues Recognise text (a background job); its notification says when
  // it is done.
  ocr: (id: number, etag: string, force: boolean, agreed?: Agreed) =>
    api<{ recognising: boolean }>('POST', `/pdf/${id}/ocr`, { etag, force, breakSignatures: agreed?.breakSignatures }),
  preview: (id: number, r: Redaction) => api<{ found: Found[] }>('POST', `/pdf/${id}/redact/preview`, r),
  redact: (id: number, r: Redaction) => api<Redacted>('POST', `/pdf/${id}/redact`, r),
  exportTo: (id: number, format: string, signal?: AbortSignal) => api<FileNode>('POST', `/pdf/${id}/export`, { format }, { signal }),
  toImages: (id: number, b: Schemas['PDFImages'], signal?: AbortSignal) => api<FileNode>('POST', `/pdf/${id}/to-images`, b, { signal }),
  layout: (id: number, b: Schemas['PDFLayout'], signal?: AbortSignal) => api<FileNode>('POST', `/pdf/${id}/layout`, b, { signal }),
  protect: (id: number, b: Schemas['PDFProtect'], signal?: AbortSignal) => api<FileNode>('POST', `/pdf/${id}/protect`, b, { signal }),
  unprotect: (id: number, etag: string, password: string, agreed?: Agreed) =>
    api<PDFDoc>('POST', `/pdf/${id}/unprotect`, { etag, password, breakSignatures: agreed?.breakSignatures }),
  repair: (id: number, etag: string, agreed?: Agreed, signal?: AbortSignal) =>
    api<Schemas['PDFRepaired']>('POST', `/pdf/${id}/repair`, { etag, breakSignatures: agreed?.breakSignatures }, { signal }),
  blank: (id: number, signal?: AbortSignal) => api<Schemas['PDFBlank']>('GET', `/pdf/${id}/blank`, undefined, { signal }),
  properties: (id: number) => api<Properties>('GET', `/pdf/${id}/properties`),
  saveAttachments: (id: number, which: number[]) => api<Made>('POST', `/pdf/${id}/attachments/save`, { which }),
  compare: (id: number, other: { other?: number; version?: number }, signal?: AbortSignal) => api<Comparison>('POST', `/pdf/${id}/compare`, other, { signal }),
  create: (n: Schemas['NewPDF']) => api<FileNode>('POST', '/pdf/new', n),
  convert: (file: number) => api<FileNode>('POST', '/pdf/convert', { file }),
}

// The patterns redaction can find, as people read them.
export const patterns: [string, string][] = [
  ['email', 'Email addresses'], ['phone', 'Phone numbers'], ['date', 'Dates'],
  ['credit-card', 'Card numbers'], ['iban', 'IBANs'], ['ssn', 'US social security numbers'],
]

// Office files that convert to PDF (internal/pdfops ConvertExts).
export const convertible = /\.(docx?|odt|rtf|txt|xlsx?|ods|csv|pptx?|odp|odg|vsdx)$/i

export const isPdf = (name: string, mime?: string) => /\.pdf$/i.test(name) || mime === 'application/pdf'

// A file's folder, from its path.
export const folderOf = (p: string) => p.slice(0, p.lastIndexOf('/')) || '/'

// size writes bytes for people.
export function size(n: number) {
  if (n < 1024) return `${n} B`
  if (n < 1 << 20) return `${(n / 1024).toFixed(0)} KB`
  return `${(n / (1 << 20)).toFixed(1)} MB`
}

// saveMarks sends what pdf.js wrote (saveDocument: the file it opened,
// `base` bytes long, with its changes appended) as the PDF's next
// version: only the appended part when the browser can hash the rest
// (crypto.subtle: a secure page), so a highlight in a 300 MB scan is a
// few kilobytes up the line. The whole file otherwise, and when the
// server's file is not the one appended to.
export async function saveMarks(id: number, etag: string, data: Uint8Array, base: number): Promise<PDFDoc> {
  if (base > 0 && data.length > base && globalThis.crypto?.subtle) {
    try {
      const sum = new Uint8Array(await crypto.subtle.digest('SHA-256', data.subarray(0, base) as BufferSource))
      const hash = Array.from(sum, (b) => b.toString(16).padStart(2, '0')).join('')
      return await pdfApi.append(id, etag, data.subarray(base), base, hash)
    } catch (e) {
      if (!(e instanceof ApiError) || e.code !== 'not_appended') throw e
    }
  }
  return pdfApi.save(id, etag, data)
}
