// Read-only attachments use their own authorised URL, or bytes already
// decrypted on this device. Only the explicit download saves a copy.
import { lazy, Suspense, useEffect, useState } from 'react'
import { Dialog, Loading } from '../../ui/ui'
import './document.css'

const PdfView = lazy(() => import('./PdfView'))

export const isPDF = (name: string, mime: string) => /^application\/pdf(?:;|$)/i.test(mime) || /\.pdf$/i.test(name)
export const isOffice = (name: string) => /\.(docx?|odt|rtf|xlsx?|ods|csv|pptx?|odp|odg|vsdx)$/i.test(name)

type Source = { url: string; data?: never } | { data: Uint8Array; url?: never }

export function DocumentView({ name, download, onClose, onDetails, ...source }: Source & {
  name: string; download?: string; onClose: () => void; onDetails?: () => void
}) {
  const [local, setLocal] = useState('')
  const data = source.data
  useEffect(() => {
    if (!data) return
    const url = URL.createObjectURL(new Blob([data.slice()], { type: 'application/pdf' }))
    setLocal(url)
    return () => URL.revokeObjectURL(url)
  }, [data])
  return (
    <Dialog open wide="full" page="back" title={name} onClose={onClose}>
      <div className="document-actions">
        {onDetails && <button className="btn" type="button" onClick={onDetails}>Details</button>}
        {(download || local) && <a className="btn" href={download || local} download={name}>Download</a>}
      </div>
      <div className="document-pages">
        <Suspense fallback={<Loading />}><PdfView key={source.url} {...source}
          failure={isOffice(name) ? 'Office preview unavailable. You can download the original document.' : undefined} /></Suspense>
      </div>
    </Dialog>
  )
}
