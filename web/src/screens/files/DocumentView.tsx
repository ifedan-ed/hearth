// Read-only attachments use their own authorised URL, or bytes already
// decrypted on this device. Only the explicit download saves a copy.
import { lazy, Suspense, useEffect, useState } from 'react'
import { Button, Dialog, Loading } from '../../ui/ui'

const PdfView = lazy(() => import('./PdfView'))
const TextPreview = lazy(() => import('./TextPreview'))

export { isPDF } from '../../modules/pdf'
export const isOffice = (name: string) => /\.(docx?|odt|rtf|xlsx?|ods|csv|pptx?|odp|odg|vsdx)$/i.test(name)

type Source = { url: string; data?: never; textBytes?: number } | { data: Uint8Array; url?: never; textBytes?: never }

// onSign: a PDF that is not in Files yet can be signed all the same (a mail's
// attachment: saved to Files first, Reader.tsx).
export function DocumentView({ name, download, onClose, onDetails, onSign, ...source }: Source & {
  name: string; download?: string; onClose: () => void; onDetails?: () => void; onSign?: () => void
}) {
  const [local, setLocal] = useState<{ bytes: Uint8Array; url: string }>()
  const [zoom, setZoom] = useState(1)
  const [printAt, setPrintAt] = useState<HTMLElement | null>(null)
  const data = source.data
  useEffect(() => {
    if (!data) {
      setLocal(undefined)
      return
    }
    const url = URL.createObjectURL(new Blob([data.slice()], { type: 'application/pdf' }))
    setLocal({ bytes: data, url })
    return () => URL.revokeObjectURL(url)
  }, [data])
  // An old blob must never appear under the next document's name,
  // even in the render before its replacement URL is ready.
  const href = download || (data && local?.bytes === data ? local.url : undefined)
  return (
    <Dialog open wide="full" page="back" title={name} onClose={onClose}>
      <div className="document-actions">
        {source.textBytes === undefined && (
          <select aria-label="Page zoom" value={zoom} onChange={(e) => setZoom(Number(e.target.value))}>
            <option value="1">Fit width</option>
            {[125, 150, 200, 300].map((n) => <option key={n} value={n / 100}>{n}%</option>)}
          </select>
        )}
        {onSign && <Button icon="signature" onClick={onSign}>Sign</Button>}
        {onDetails && <button className="btn" type="button" onClick={onDetails}>Details</button>}
        {source.textBytes === undefined && <span ref={setPrintAt} />}
        {href && <a className="btn" href={href} download={name}>Download</a>}
      </div>
      <div className="document-pages">
        <Suspense fallback={<Loading />}>
          {source.textBytes !== undefined
            ? <TextPreview key={`${source.url}:${source.textBytes}`} url={source.url} size={source.textBytes} />
            : <PdfView key={source.url} {...source} zoom={zoom} print={{ into: printAt }}
              failure={isOffice(name) ? 'Office preview unavailable. You can download the original document.' : undefined} />}
        </Suspense>
      </div>
    </Dialog>
  )
}

export default DocumentView
