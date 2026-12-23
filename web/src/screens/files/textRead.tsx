// Plain text, Markdown and Typst read the same selected revision. Typst
// saves through its live session, so opening it needs no local draft,
// save or conflict handling.
import { useCallback, useEffect, useRef, useState } from 'react'
import { ApiError } from '../../api/client'
import { Button, ErrorText } from '../../ui/ui'
import { download, urls, type Item } from './fapi'
import { decodeText, type FileText } from './markdown/refs'
import { TEXT_MAX } from './paths'
import { readTextBytes } from './textBytes'

// Loaded is the file as last read or saved: its text and the version
// (ETag) a save must still find.
export type Loaded = FileText & { etag: string; size: number; unreadable?: boolean }

// TextSource reads and writes a file's text somewhere other than Files'
// plain content: an end-to-end folder (sealedText.ts), where the bytes are
// opened and sealed on this device. Everything that would show the text,
// or the file's name, to the server is off while one is given.
export type TextSource = {
  read: () => Promise<{ bytes: Uint8Array; etag: string }>
  save: (content: Blob, etag: string) => Promise<{ etag: string; size: number }>
  // create makes a new file beside this one.
  create: (name: string, content: Blob) => Promise<Item>
  download: () => void
}

const selectedURL = (path: string, id: number, save: boolean, tag?: string) =>
  urls.content(path, save) + '&expectedFileId=' + id + (tag ? '&expectedEtag=' + encodeURIComponent(tag) : '')

export function downloadText(item: Item, tag?: string) {
  download(selectedURL(item.path, item.id, true, tag))
}

const revisionChanged = () => new ApiError(412, 'text_changed', 'The file changed. Reload to see the latest version.')
export const textUnavailable = () => new ApiError(404, 'text_unavailable', 'The file is no longer available here.')

function loaded(bytes: Uint8Array, etag: string): Loaded {
  const t = decodeText(bytes)
  // Not UTF-8: shown as well as it can be, never edited.
  if (!t) return { text: new TextDecoder().decode(bytes), bom: false, crlf: false, etag, size: bytes.length, unreadable: true }
  return { ...t, etag, size: bytes.length }
}

export function useTextRead(item: Item, maxBytes = TEXT_MAX, source?: TextSource) {
  const [file, setFile] = useState<Loaded | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [editing, setEditing] = useState(false)
  const selection = useRef<AbortController | null>(null)

  // The first read pins the selected version. Only an explicit reload
  // accepts a newer version, and even then it must be the same file.
  const load = useCallback(async (signal: AbortSignal, expected?: string): Promise<Loaded> => {
    if (source) {
      const { bytes, etag } = await source.read()
      if (bytes.length > maxBytes) throw new ApiError(413, 'text_large', 'This file is too large to open here.')
      return loaded(bytes, etag)
    }
    const url = selectedURL(item.path, item.id, false, expected)
    const res = await fetch(url, { signal, credentials: 'same-origin', cache: 'no-store', redirect: 'error' })
    // A proxy that compresses the response marks the same version weak
    // (W/"…"): the bytes are Hearth's, only encoded for the trip. Pin the
    // bare tag either way, or every compressed file reads as changed.
    const etag = res.headers.get('ETag')?.replace(/^(W\/)?"|"$/g, '')
    if (signal.aborted || res.status !== 200 || !etag || (expected && etag !== expected)) {
      await res.body?.cancel()
      if (res.status === 404) throw textUnavailable()
      if (res.status === 412 || (etag && expected && etag !== expected)) throw revisionChanged()
      throw new ApiError(res.status, 'error', 'The file could not be read')
    }
    const bytes = await readTextBytes(res, maxBytes, expected ? item.size : undefined)
    if (bytes === 'large') throw new ApiError(413, 'text_large', 'This file is too large to open here.')
    if (bytes === 'changed') throw revisionChanged()
    return loaded(bytes, etag)
  }, [item.id, item.path, item.size, maxBytes, source])

  const read = useCallback((tag?: string) => {
    selection.current?.abort()
    const ctl = new AbortController()
    selection.current = ctl
    setFile(null)
    setEditing(false)
    setError(null)
    load(ctl.signal, tag).then((f) => {
      if (!ctl.signal.aborted) setFile(f)
    }, (e) => { if (!ctl.signal.aborted) setError(e) })
  }, [load])

  useEffect(() => {
    read(item.etag)
    return () => selection.current?.abort()
  }, [read, item.etag])

  return { file, setFile, editing, setEditing, error, setError, selection, load, reload: () => read() }
}

// A text reader covers the page. A live editor saves its own changes
// but still consumes Ctrl/Cmd+S so the browser won't save the page.
export function useTextKeys(close: () => void, editing: boolean, save?: () => void) {
  useEffect(() => {
    const k = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !document.querySelector('dialog[open]')) {
        e.preventDefault()
        close()
      } else if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's' && editing) {
        e.preventDefault()
        save?.()
      }
    }
    addEventListener('keydown', k)
    return () => removeEventListener('keydown', k)
  }, [close, editing, save])
  useEffect(() => {
    document.body.style.overflow = 'hidden'
    return () => { document.body.style.overflow = '' }
  }, [])
}

export function TextReadAlert({ error, reload }: { error: unknown; reload: () => void }) {
  if (!error) return null
  return (
    <div className="md-alert" role="alert">
      {error instanceof ApiError && error.code === 'text_changed' ? (
        <><span>{error.message}</span><Button onClick={reload}>Reload</Button></>
      ) : <ErrorText error={error} />}
    </div>
  )
}
