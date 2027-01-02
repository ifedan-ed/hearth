// Export for the documents Files opens in their own editors (a .typ
// file, a Markdown file): the server compiles the saved file through
// Typst (internal/docpdf) and the PDF is saved beside it or downloaded.
// A .typ file also downloads as PNG or SVG pictures (one per page; a
// .zip when there are several) and as HTML, the formats typst makes
// itself (Maintainer, 2026-11-25: "Keep the exports Typst supports only");
// typst's HTML is marked experimental, as typst marks it.
// Shown only when the server has Typst (Boot.documents). With unsaved
// changes the person is told to save first: the server exports what is
// in Files, never a draft it has not seen.
import { useState } from 'react'
import { ApiError, api, type Schemas } from '../../api/client'
import { currentBoot } from '../../lib/boot'
import { Button, IconButton, toast } from '../../ui/ui'
import { RowMenu } from '../../ui/rowmenu'
import type { Item } from './fapi'

type Saved = Schemas['DocumentSavedOutputBody']

export const pdfURL = (it: Item) => `/api/v1/documents/${it.id}/pdf`
const exportURL = (it: Item, format: string) => `/api/v1/documents/${it.id}/export/${format}`

export function ExportPDF({ item, dirty, onError, more, labeled }: { item: Item; dirty: boolean; labeled?: boolean; onError?: (e: unknown) => void; more?: boolean }) {
  const [at, setAt] = useState<{ x: number; y: number } | null>(null)
  const [busy, setBusy] = useState(false)
  if (!currentBoot()?.documents || item.crypt) return null
  const fail = (e: unknown) => (onError ? onError(e) : toast(e instanceof ApiError ? e.message : 'The PDF could not be made'))
  const save = async () => {
    setBusy(true)
    try {
      const r = await api<Saved>('POST', `/documents/${item.id}/pdf`)
      toast(`Saved ${r.file.name}`)
    } catch (e) {
      fail(e)
    } finally {
      setBusy(false)
    }
  }
  // The download is fetched first, so a refusal (the document's errors, a
  // limit) is shown here rather than as a broken download.
  const get = async (format = 'pdf') => {
    setBusy(true)
    try {
      const res = await fetch(format === 'pdf' ? pdfURL(item) : exportURL(item, format), { credentials: 'same-origin' })
      if (!res.ok) {
        const body = await res.json().catch(() => ({}))
        throw new ApiError(res.status, body.code ?? 'error', body.message ?? 'The PDF could not be made')
      }
      const url = URL.createObjectURL(await res.blob())
      const a = document.createElement('a')
      a.href = url
      // The server names the file (a .zip for pictures of several pages).
      const named = res.headers.get('Content-Disposition') ?? ''
      const whole = /filename\*=UTF-8''([^;]+)/i.exec(named)?.[1] // with every letter
      a.download = (whole ? decodeURIComponent(whole) : /filename="([^"]+)"/.exec(named)?.[1]) ?? item.name.replace(/\.[^.]+$/, '') + '.' + format
      a.click()
      setTimeout(() => URL.revokeObjectURL(url), 10_000)
    } catch (e) {
      fail(e)
    } finally {
      setBusy(false)
    }
  }
  const open = (e: React.MouseEvent) => {
    if (dirty) {
      toast('Save first: the PDF is made from the saved file')
      return
    }
    const r = (e.currentTarget as HTMLElement).getBoundingClientRect()
    setAt({ x: r.left, y: r.bottom + 4 })
  }
  return (
    <>
      {labeled
        ? <Button kind="ghost" icon="exportFile" busy={busy} onClick={open}>Export</Button>
        : <IconButton icon="exportFile" label="Export" aria-busy={busy} disabled={busy} onClick={open} />}
      {at && <RowMenu at={at} close={() => setAt(null)} actions={[
        { label: 'Save PDF beside it', icon: 'save', run: () => void save() },
        { label: 'Download PDF', icon: 'download', run: () => void get() },
        ...(more ? [
          { label: 'Download PNG', icon: 'download' as const, run: () => void get('png') },
          { label: 'Download SVG', icon: 'download' as const, run: () => void get('svg') },
          { label: 'Download HTML (experimental)', icon: 'download' as const, run: () => void get('html') },
        ] : []),
      ]} />}
    </>
  )
}
