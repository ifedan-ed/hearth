// Putting things into a chat from the + menu (docs/plans/talk.md, section
// 4b): files from the device, sealed on it into the room (Hearth's sealed
// stream under a fresh key that travels inside the message, as stickers
// are), and files of Files, shared with the chat's members as an ordinary
// Hearth share (Can view) and shown as a card. A file too large to seal
// into the chat goes to the person's Talk folder in Files and is shared
// the same way. New documents and whiteboards are made in that folder
// (Talk/<chat>), shared so that every member can change them (they are
// made for the chat to work on), and shown as cards. Its own chunk,
// fetched from the + menu.
import { api, ApiError, csrfToken, type Schemas } from '../../api/client'
import { toast } from '../../ui/ui'
import type { Captured } from '../files/dropcapture'
import { call } from './crypt'
import type { Card, FileRef, Pic } from './media/types'
import { me, roomOf, send } from './store'
import { roomName } from './Talk'

// MAX_SEALED is the largest file sealed into a chat (the server keeps 26
// MiB sealed: internal/talk MaxAttachment); larger ones go through Files.
export const MAX_SEALED = 25 << 20
const TOO_LARGE = 'Files up to 25 MB can be sent from an encrypted folder'

// onlyCopies: an Encrypted chat between servers, where a file goes as a
// copy sealed into it. A share would tell both servers of it.
const onlyCopies = (room: number) => {
  const r = roomOf(room)
  return !!r?.far && !r.standard
}

type FileItem = Schemas['FileItem']

// seal seals bytes into the room: the attachment's id and its key.
async function seal(room: number, bytes: Uint8Array) {
  return call('sealFile', { room, bytes, csrf: csrfToken() })
}

// pictureSize measures a picture the browser can draw (its shown box is
// reserved from it before it opens); 0 x 0 when it cannot. An SVG has no
// bitmap to make, so an <img> measures it (as data:, crypt/picture.ts).
async function pictureSize(f: Blob): Promise<{ w: number; h: number }> {
  try {
    const b = await createImageBitmap(f)
    const out = { w: b.width, h: b.height }
    b.close()
    return out
  } catch {
    if (f.type !== 'image/svg+xml') return { w: 0, h: 0 }
  }
  const { pictureURL } = await import('../../crypt/picture')
  const img = new Image()
  img.src = await pictureURL(f)
  return img.decode().then(() => ({ w: img.naturalWidth, h: img.naturalHeight }), () => ({ w: 0, h: 0 }))
}

// videoSize measures a video's frame, for its box.
function videoSize(f: Blob): Promise<{ w: number; h: number }> {
  return new Promise((resolve) => {
    const v = document.createElement('video')
    const url = URL.createObjectURL(f)
    const done = (w: number, h: number) => (URL.revokeObjectURL(url), resolve({ w, h }))
    v.preload = 'metadata'
    v.onloadedmetadata = () => done(v.videoWidth, v.videoHeight)
    v.onerror = () => done(0, 0)
    v.src = url
  })
}

// Keep files in drop order and warn just once about any folders.
export function sendDropped(room: number, dropped: Captured[]) {
  const files: File[] = []
  let folders = false
  for (const { entry, file } of dropped) {
    if (entry?.isDirectory) folders = true
    else if (file) files.push(file)
  }
  if (folders) toast('Folders cannot be attached')
  return sendDeviceFiles(room, files)
}

// sendDeviceFiles sends files dropped or pasted into a chat, one after
// another, as Upload from device does; one that fails says so and the
// rest still go.
export async function sendDeviceFiles(room: number, files: File[], thread = 0) {
  for (const f of files) await sendDeviceFile(room, f, thread).catch((e: Error) => toast(e.message || 'Not sent'))
}

// sendDeviceFile sends one file from the device: sealed into the chat,
// or, larger than MAX_SEALED, through Files. sealed: never through Files,
// where Hearth could read it (a file of an end-to-end folder).
export async function sendDeviceFile(room: number, f: File, thread = 0, sealed = false) {
  if (f.size > MAX_SEALED) {
    if (sealed) throw new ApiError(0, 'talk_too_large', TOO_LARGE)
    if (onlyCopies(room)) throw tooLarge()
    const item = await uploadToTalkFolder(room, f)
    await shareIntoChat(room, item, thread)
    return
  }
  const bytes = new Uint8Array(await f.arrayBuffer())
  const { EVERYWHERE, HEAD, typeOf } = await import('./media/Rich')
  // The browser's type, else what the name or the first bytes say.
  const mime = typeOf(f.name, f.type, bytes.subarray(0, HEAD)) || 'application/octet-stream'
  const typed = new Blob([f], { type: mime })
  const { id, key } = await seal(room, bytes)
  bytes.fill(0)
  const measured = mime.startsWith('image/') ? await pictureSize(typed) : null
  if (EVERYWHERE.test(mime)) {
    const { w, h } = measured!
    if (w && h) {
      const pic: Pic = { id, key, mime, w, h, name: f.name }
      await send(room, '', { pic }, undefined, thread)
      return
    }
  }
  const file: FileRef = { id, key, mime, name: f.name, size: f.size }
  if (measured?.w && measured.h) Object.assign(file, measured)
  if (mime.startsWith('video/')) Object.assign(file, await videoSize(typed))
  await send(room, '', { file }, undefined, thread)
}

const tooLarge = () => new ApiError(0, 'talk_too_large', 'Files up to 25 MB can be sent in this chat')

// talkFolder is the person's folder for a chat's files, made if missing:
// /Talk/<chat's name>.
export async function talkFolder(room: number): Promise<string> {
  const r = roomOf(room)
  const name = (r ? roomName(r) : `Chat ${room}`).replace(/[/\\]/g, '-').trim() || `Chat ${room}`
  for (const path of ['/Talk', `/Talk/${name}`]) {
    await api('POST', '/files/folder', { path }).catch((e: { status?: number }) => {
      if (e.status !== 409) throw e
    })
  }
  return `/Talk/${name}`
}

// uploadToTalkFolder puts a file into the chat's Talk folder.
export const uploadToTalkFolder = async (room: number, f: File) => putNew(await talkFolder(room), f)

// putNew puts a file into a folder of Files (a free name if its own is
// taken).
export async function putNew(folder: string, f: File): Promise<FileItem> {
  const dir = folder.replace(/\/+$/, '')
  const dot = f.name.lastIndexOf('.')
  const stem = dot > 0 ? f.name.slice(0, dot) : f.name
  const ext = dot > 0 ? f.name.slice(dot) : ''
  for (let n = 1; n < 100; n++) {
    const path = `${dir}/${n === 1 ? f.name : `${stem} (${n})${ext}`}`
    const res = await fetch(`/api/v1/files/content?overwrite=false&path=${encodeURIComponent(path)}`, {
      method: 'PUT', credentials: 'same-origin', body: f, headers: { 'X-CSRF-Token': csrfToken() },
    })
    if (res.status === 409) continue
    const data = await res.json().catch(() => ({}))
    if (!res.ok) throw new Error(data.message || 'The file was not uploaded')
    return data as FileItem
  }
  throw new Error('No free name in the folder')
}

// The share's rights on a file (internal/files Perm): Can view, and Can
// edit (read and change).
export const CAN_VIEW = 1
export const CAN_EDIT = 1 | 2

// shareWithMembers shares a file of the person's with every member of the
// chat but them, and gives the share of each of another server, by address.
// On retry, keep existing grants without widening them.
export async function shareWithMembers(room: number, item: FileItem, permissions = CAN_VIEW) {
  // The server checks the selection before granting access. A response
  // check alone would leave a different file shared at the old path.
  const { path, id: expectedFileId } = item
  if (!Number.isSafeInteger(expectedFileId) || expectedFileId <= 0) throw new Error('Message not sent. Choose the file again.')
  const d = await api<Schemas['TalkDetails']>('GET', `/talk/rooms/${room}`)
  const others = d.members.filter((m) => m.user !== me())
  // Somebody of another server is named by their address, an @ before it.
  const address = (m: (typeof others)[number]) => (m.username.startsWith('@') ? m.username.slice(1) : '')
  const shares: Record<string, string> = {}
  const share = (m: (typeof others)[number]) =>
    api<Schemas['Share']>('POST', '/shares', { path, expectedFileId, permissions, ...(address(m) ? { type: 'remote', with: address(m) } : { type: 'user', withId: m.user }) })
  const grants: PromiseSettledResult<Schemas['Share']>[] = []
  // A browser refuses thousands of requests at once.
  for (let i = 0; i < others.length; i += 100) grants.push(...await Promise.allSettled(others.slice(i, i + 100).map(share)))
  const covers = (s: Schemas['Share']) => s.fileId === item.id && (s.permissions & permissions) === permissions &&
    (!s.expiresAt || Date.parse(s.expiresAt) > Date.now())
  let existing: Schemas['Share'][] | undefined
  for (const [i, grant] of grants.entries()) {
    const far = address(others[i])
    if (grant.status === 'fulfilled' && covers(grant.value)) {
      if (far) shares[far] = String(grant.value.id)
      continue
    }
    if (grant.status === 'rejected' && grant.reason instanceof ApiError && grant.reason.code === 'share_file_changed') {
      throw new Error('Message not sent. A different file is at that location. Choose the file again.')
    }
    // The one whose file it is has it.
    if (grant.status === 'rejected' && grant.reason instanceof ApiError && grant.reason.code === 'share_owner') continue
    if (grant.status === 'rejected' && grant.reason instanceof ApiError && grant.reason.code === 'share_exists') {
      existing ??= (await api<Schemas['SharesOutputBody']>('GET', `/shares?path=${encodeURIComponent(path)}`)).shares
      const had = existing.find((s) => (far ? s.type === 'remote' && s.with.toLowerCase() === far : s.type === 'user' && s.withId === others[i].user) && covers(s))
      if (had) {
        if (far) shares[far] = String(had.id)
        continue
      }
    }
    throw new Error('Message not sent. Could not share with everyone. Some people may already have access.')
  }
  return shares
}

// kindOf is how a card of this file opens.
function cardKind(item: FileItem): Card['kind'] {
  if (/\.excalidraw\.png$/i.test(item.name)) return 'sketch'
  if (/\.(docx|odt|xlsx|ods|pptx|odp|md|txt)$/i.test(item.name)) return 'document'
  return 'file'
}

// shareIntoChat shares a file with the chat's members and sends its card.
// permissions: CAN_EDIT for a file made for the chat.
export async function shareIntoChat(room: number, item: FileItem, thread = 0, permissions = CAN_VIEW) {
  if (onlyCopies(room)) {
    if (item.size > MAX_SEALED) throw tooLarge()
    const res = await fetch(`/api/v1/files/content?path=${encodeURIComponent(item.path)}`, { credentials: 'same-origin' })
    if (!res.ok) throw new Error('The file could not be opened')
    return sendDeviceFile(room, new File([await res.blob()], item.name, { type: item.mime }), thread)
  }
  const shares = await shareWithMembers(room, item, permissions)
  const card: Card = { kind: cardKind(item), title: item.name, sub: fileSize(item.size), url: `/files/id/${item.id}`, file: item.id, mime: item.mime, path: item.path, by: me(), ...(Object.keys(shares).length ? { shares } : {}) }
  await send(room, '', { card }, undefined, thread)
}

// fileSize is a size for people.
export function fileSize(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${Math.round(n / 1024)} KB`
  return `${(n / 1024 / 1024).toFixed(n < 10 * 1024 * 1024 ? 1 : 0)} MB`
}
