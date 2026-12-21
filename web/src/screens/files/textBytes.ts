// Bound the decoded response, even with compression or no Content-Length.
// On first open the listing also gives the exact size. An explicit reload
// can accept a new size, so grow the buffer only as bytes arrive.
export async function readTextBytes(res: Response, limit: number, size?: number): Promise<Uint8Array | 'large' | 'changed'> {
  if (!res.body) return 'changed'
  const reader = res.body.getReader()
  try {
    if (size !== undefined && size > limit) return 'large'
    if (!res.headers.has('Content-Encoding') && Number(res.headers.get('Content-Length')) > limit) return 'large'
    let bytes = new Uint8Array(size ?? 0)
    let at = 0
    for (;;) {
      const { done, value } = await reader.read()
      if (done) break
      const end = at + value.length
      if (end > limit) return 'large'
      if (end > bytes.length) {
        if (size !== undefined) return 'changed'
        const next = new Uint8Array(Math.min(limit, Math.max(end, bytes.length * 2)))
        next.set(bytes)
        bytes = next
      }
      bytes.set(value, at)
      at = end
    }
    return size !== undefined && at !== size ? 'changed' : bytes.subarray(0, at)
  } finally {
    await reader.cancel().catch(() => {})
  }
}
