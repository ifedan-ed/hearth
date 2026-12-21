// The library or card supplies the authorised URL. Plain text needs
// neither a Files mount nor an Office session.
import { useEffect, useState } from 'react'
import { Loading } from '../../ui/ui'
import { decodeText } from './markdown/refs'
import { TEXT_MAX } from './paths'
import { readTextBytes } from './textBytes'
import './document.css'

type Preview = { text: string } | { message: string }

const unavailable = { message: 'This document is unavailable.' }
const changed = { message: 'The document changed. Open it again to review the new version.' }
const large = { message: `This file exceeds the ${TEXT_MAX / 1024 / 1024} MB text preview limit.` }

async function readText(url: string, size: number, signal: AbortSignal): Promise<Preview> {
  const res = await fetch(url, { signal, credentials: 'same-origin', mode: 'same-origin', redirect: 'error' })
  if (signal.aborted || res.status !== 200 || !res.body) {
    await res.body?.cancel()
    return unavailable
  }
  const bytes = await readTextBytes(res, TEXT_MAX, size)
  if (bytes === 'large') return large
  if (bytes === 'changed') return changed
  const decoded = decodeText(bytes)
  if (!decoded || /[\u0000-\u0008\u000b\u000e-\u001f\u007f]/.test(decoded.text)) {
    return { message: 'This file is binary or uses a different text encoding.' }
  }
  return decoded.text ? { text: decoded.text } : { message: 'This text file is empty.' }
}

// Keyed by the caller so changing documents clears any prior text
// synchronously. An old request cannot publish into a fresh selection.
export default function TextPreview({ url, size }: { url: string; size: number }) {
  const [preview, setPreview] = useState<Preview>()
  useEffect(() => {
    if (size > TEXT_MAX) return
    const ctl = new AbortController()
    void readText(url, size, ctl.signal).catch(() => unavailable).then((result) => {
      if (!ctl.signal.aborted) setPreview(result)
    })
    return () => ctl.abort()
  }, [url, size])
  const result = size > TEXT_MAX ? large : preview
  if (!result) return <Loading />
  if ('message' in result) return <p className="document-text-status" role="status">{result.message}</p>
  return <pre className="document-text" role="region" aria-label="Document text" tabIndex={0} dir="auto">{result.text}</pre>
}
