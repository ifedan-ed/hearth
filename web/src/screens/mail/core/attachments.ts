/**
 * Getting files into a message, as attachments or as share links from
 * Hearth Files (the Thunderbird FileLink idea). A file from Files becomes
 * an attachment on the server, without passing through the browser.
 *
 * The mail server's limits are read from the JMAP session and checked
 * before anything is uploaded, never learnt from a failed upload:
 * - maxSizeUpload (core): the largest single upload;
 * - maxSizeAttachmentsPerEmail (mail): all attachments of one message;
 * - SIZE (submission extension), when the server states one: the whole
 *   message on the wire, where base64 makes attachments about a third
 *   larger.
 * A file that would break a limit is not uploaded; it waits as "too big"
 * with a one-click switch to a share link, and Send turns any that are
 * left into links, so a large file never blocks sending.
 */
import type { ComposeAttachment } from './compose'
import * as nc from './api'
import { client, connOf, sharedOf, state } from './state'
import { upload } from './outgoing'
import { urls as filesUrls } from '../../files/fapi'

let counter = 0
const nextKey = () => `a${++counter}`

export interface AttachLimits {
  /** Largest single upload, in bytes. */
  upload: number
  /** All attachments of one message, decoded, in bytes. */
  perMessage: number
  /** The whole message on the wire (SMTP SIZE), in bytes. */
  wire: number
}

/** Base64 grows attachments by about a third on the wire. */
const WIRE_FACTOR = 1.37

/** The account's limits from its JMAP session (Infinity where none is stated). */
export function attachLimits(acct: string): AttachLimits {
  const out: AttachLimits = { upload: Infinity, perMessage: Infinity, wire: Infinity }
  try {
    const c = client(acct)
    const positive = (n: unknown) => (typeof n === 'number' && n > 0 ? n : Infinity)
    out.upload = positive((c.session.capabilities['urn:ietf:params:jmap:core'] as Record<string, unknown> | undefined)?.maxSizeUpload)
    const caps = (c.session.accounts[c.accountId] as unknown as { accountCapabilities?: Record<string, Record<string, unknown>> }).accountCapabilities ?? {}
    out.perMessage = positive(caps['urn:ietf:params:jmap:mail']?.maxSizeAttachmentsPerEmail)
    const size = (caps['urn:ietf:params:jmap:submission']?.submissionExtensions as Record<string, string[]> | undefined)?.SIZE?.[0]
    out.wire = positive(size ? Number(size) : undefined)
  } catch {
    // Not connected: no limits to apply here; the server still checks.
  }
  return out
}

/** The most that can be attached to one message, all files together. */
export function attachCap(limits: AttachLimits): number {
  return Math.min(limits.perMessage, limits.wire / WIRE_FACTOR)
}

/** Kept for callers that only need the per-message figure. */
export function attachmentLimit(acct: string): number {
  return attachCap(attachLimits(acct))
}

export function attachedBytes(list: ComposeAttachment[]): number {
  return list.filter((a) => a.mode === 'attach' && a.state !== 'tooBig').reduce((sum, a) => sum + a.size, 0)
}

/** Whether one more file of `size` still fits as an attachment. */
export function fits(size: number, list: ComposeAttachment[], limits: AttachLimits): boolean {
  return size <= limits.upload && attachedBytes(list) + size <= attachCap(limits)
}

/**
 * Decide link or attach for a new file the user did not choose for. Over
 * the admin's link threshold, or over a server limit: link.
 */
export function chooseMode(size: number, list: ComposeAttachment[], threshold: number, limits: AttachLimits): 'attach' | 'link' {
  if (size > threshold) return 'link'
  return fits(size, list, limits) ? 'attach' : 'link'
}

/** The limit a file breaks, for the message on its chip, or null. */
export function limitBroken(size: number, list: ComposeAttachment[], limits: AttachLimits): number | null {
  if (size > limits.upload) return limits.upload
  const cap = attachCap(limits)
  return attachedBytes(list) + size > cap ? cap : null
}

/**
 * A local file too big to attach: uploaded into the person's "Mail
 * attachments" folder with the ordinary (chunked, resumable) upload,
 * then shared read-only. The upload engine is loaded here, on the first
 * such file, so that opening the composer does not fetch it.
 */
async function uploadAndShare(file: File, onProgress: (fraction: number) => void): Promise<nc.ShareLink> {
  const [path, { uploadFile }] = await Promise.all([nc.uploadTarget(file.name), import('../../files/upload')])
  await uploadFile(file, path, { overwrite: false, signal: new AbortController().signal, onProgress: (sent) => onProgress(file.size ? sent / file.size : 1) })
  return nc.createShareLink(path)
}

/**
 * Mutates `item` in place as work progresses (it lives in a reactive list).
 * Attached files become blobs of `acct`, the account the message is sent from.
 */
async function process(item: ComposeAttachment, acct: string) {
  item.state = 'uploading'
  item.error = undefined
  item.progress = undefined
  try {
    if (item.mode === 'attach') {
      if (item.path) {
        const blob = await nc.attachFromFiles(connOf(acct), item.path, sharedOf(acct))
        item.blobId = blob.blobId
        item.type = blob.type
      } else if (item.file) {
        const blob = await upload(acct, item.file, item.file.type)
        item.blobId = blob.blobId
      }
      item.acct = acct
    } else {
      const link = item.path
        ? await nc.createShareLink(item.path)
        : await uploadAndShare(item.file!, (f) => { item.progress = f })
      item.link = link.url
    }
    item.state = 'ready'
  } catch (e) {
    item.state = 'error'
    item.error = nc.messageOf(e)
  }
}

export function addLocalFiles(list: ComposeAttachment[], files: FileList | File[], acct: string) {
  const limits = attachLimits(acct)
  for (const file of Array.from(files)) {
    const item: ComposeAttachment = {
      key: nextKey(), name: file.name, type: file.type || 'application/octet-stream', size: file.size, file,
      mode: chooseMode(file.size, list, state.linkThresholdBytes, limits), state: 'uploading',
    }
    list.push(item)
    void process(list[list.length - 1], acct)
  }
}

export function addHearthFiles(list: ComposeAttachment[], nodes: { path: string, basename: string, size?: number, mime?: string }[], mode: 'attach' | 'link' | 'auto', acct: string) {
  const limits = attachLimits(acct)
  for (const node of nodes) {
    const size = node.size ?? 0
    const item: ComposeAttachment = {
      key: nextKey(), name: node.basename, type: node.mime ?? 'application/octet-stream', size, path: node.path,
      mode: mode === 'auto' ? chooseMode(size, list, state.linkThresholdBytes, limits) : mode, state: 'uploading',
    }
    // "Attach" was asked for a file the server would refuse: do not try.
    // It waits with the limit shown and a one-click switch to a link.
    const broken = item.mode === 'attach' ? limitBroken(size, list, limits) : null
    list.push(item)
    if (broken !== null) {
      const waiting = list[list.length - 1]
      waiting.state = 'tooBig'
      waiting.limit = broken
      continue
    }
    void process(list[list.length - 1], acct)
  }
}

/**
 * Turn every file that is too big to attach into a share link (Send does
 * this for files still waiting). Resolves when all links exist.
 */
export async function linkTooBig(list: ComposeAttachment[], acct: string) {
  await Promise.all(list.filter((a) => a.state === 'tooBig').map((a) => {
    a.mode = 'link'
    return process(a, acct)
  }))
}

/** Switch a file between attachment and link, redoing the upload as needed. */
export function switchMode(item: ComposeAttachment, acct: string, list: ComposeAttachment[] = []) {
  if (item.state === 'tooBig') {
    item.mode = 'link'
    void process(item, acct)
    return
  }
  const toAttach = item.mode === 'link'
  if (toAttach) {
    const broken = limitBroken(item.size, list.filter((a) => a !== item), attachLimits(acct))
    if (broken !== null) {
      item.limit = broken
      return
    }
  }
  item.mode = item.mode === 'attach' ? 'link' : 'attach'
  if ((item.mode === 'attach' && item.blobId) || (item.mode === 'link' && item.link)) return
  void process(item, acct)
}

export function retry(item: ComposeAttachment, acct: string) {
  void process(item, acct)
}

/** A Content-ID for a picture in the text, unique enough for one message. */
const newCid = () => `${crypto.randomUUID()}@hearth`

/**
 * A picture put into the text (pasted, dropped, picked): kept as an
 * inline part of the message and uploaded to the sending mailbox at once,
 * as attachments are. Returns the address the editor shows it by.
 */
export function addPicture(list: ComposeAttachment[], source: { file: File } | { path: string, name: string, size: number, mime: string }, acct: string): string {
  const item: ComposeAttachment = 'file' in source
    ? { key: nextKey(), name: source.file.name || 'picture.png', type: source.file.type, size: source.file.size, file: source.file, mode: 'attach', state: 'uploading',
      cid: newCid(), src: URL.createObjectURL(source.file) }
    : { key: nextKey(), name: source.name, type: source.mime, size: source.size, path: source.path, mode: 'attach', state: 'uploading',
      cid: newCid(), src: filesUrls.content(source.path) }
  list.push(item)
  void process(list[list.length - 1], acct)
  return item.src!
}

/** Pictures the text shows from Hearth (a signature's) or as data, rather than as parts of this message. */
const BORROWED = /<img [^>]*src="((?:\/api\/v1\/mail\/signature-pictures\/[0-9a-f-]{36})|(?:data:image\/(?:png|jpeg|gif|webp);base64,[A-Za-z0-9+/=]+))"/g

/**
 * A picture held as data (BORROWED's base64 form), as a blob. Read here:
 * the page's policy refuses a fetch of a data: address, which left a
 * message quoting such a picture unsaved and unsendable.
 */
function dataBlob(src: string): Blob {
  const comma = src.indexOf(',')
  const bytes = Uint8Array.from(atob(src.slice(comma + 1)), (c) => c.charCodeAt(0))
  return new Blob([bytes], { type: src.slice(5, src.indexOf(';')) })
}

/**
 * Before a save or a send: each picture the text shows from elsewhere (a
 * signature's picture in Hearth, a pasted picture held as data) becomes
 * an inline part of the message too, so the mail program shows it with
 * nothing to fetch. Each is fetched and uploaded once per message.
 */
export async function bringPictures(list: ComposeAttachment[], html: string, acct: string) {
  const have = new Set(list.map((a) => a.src))
  const wanted = new Set<string>()
  for (const m of html.matchAll(BORROWED)) if (!have.has(m[1])) wanted.add(m[1])
  await Promise.all([...wanted].map(async (src) => {
    const blob = src.startsWith('data:') ? dataBlob(src) : await (await fetch(src, { credentials: 'same-origin' })).blob()
    const type = blob.type || 'image/png'
    const file = new File([blob], `picture.${type.split('/')[1] ?? 'png'}`, { type })
    list.push({ key: nextKey(), name: file.name, type, size: file.size, file, mode: 'attach', state: 'uploading', cid: newCid(), src })
    await process(list[list.length - 1], acct)
  }))
}
