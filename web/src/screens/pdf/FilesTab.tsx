// The PDF section of a file's details in Files: for a PDF, the way into the
// workspace and its quick tools; for a document, spreadsheet or
// presentation, "Convert to PDF".
import { useState } from 'react'
import { navigate } from '../../lib/router'
import { Button, ErrorText } from '../../ui/ui'
import type { Item } from '../files/fapi'
import { convertible, isPdf, pdfApi } from './api'
import { useStop } from './stop'

export function PdfSection({ item, onChanged }: { item: Item; onChanged: () => void }) {
  const [error, setError] = useState<unknown>(null)
  const signal = useStop()
  const [busy, setBusy] = useState(false)
  if (isPdf(item.name, item.mime)) {
    return (
      <div className="pdf-tab">
        <Button kind="primary" icon="pdf" onClick={() => navigate(`/pdf/${item.id}`)}>Open in the PDF tools</Button>
      </div>
    )
  }
  return (
    <div className="pdf-tab">
      <Button kind="primary" icon="convert" busy={busy} disabled={!convertible.test(item.name)} onClick={async () => {
        setBusy(true)
        try {
          const n = await pdfApi.convert(item.id, signal())
          onChanged()
          navigate(`/pdf/${n.id}`)
        } catch (e) { setError(e) } finally { setBusy(false) }
      }}>Convert to PDF</Button>
      <ErrorText error={error} />
    </div>
  )
}
