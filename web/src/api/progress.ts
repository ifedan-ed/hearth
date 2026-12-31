// An upload that tells how far it is. Apart from client.ts, which every
// page loads: only an upload needs it.
import { ApiError } from './client'

export type Progress = (sent: number) => void

// sendWithProgress sends a body through XHR, reporting the bytes sent,
// and resolves with the answer whatever its status (the caller reads it).
// A lost connection rejects with ApiError status 0; an abort with
// AbortError.
export function sendWithProgress(method: string, url: string, body: Blob, headers: Record<string, string>, onProgress: Progress, signal?: AbortSignal): Promise<{ status: number; text: string }> {
  return new Promise((resolve, reject) => {
    const x = new XMLHttpRequest()
    x.open(method, url)
    for (const [k, v] of Object.entries(headers)) x.setRequestHeader(k, v)
    x.upload.onprogress = (e) => onProgress(e.loaded)
    x.onload = () => resolve({ status: x.status, text: x.responseText })
    x.onerror = () => reject(new ApiError(0, 'network', 'Connection lost'))
    x.onabort = () => reject(new DOMException('Aborted', 'AbortError'))
    signal?.addEventListener('abort', () => x.abort(), { once: true })
    x.send(body)
  })
}
