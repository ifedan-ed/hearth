// A PDF version compared with the current file through the PDF engine's
// own comparison (POST /pdf/{id}/compare, the engine's compare.rs), drawn
// by the PDF workspace's view: both documents' pages side by side with
// the changed words tinted and the changes listed by page, the same as
// the PDF workspace's Compare tool. Versions offers it instead of a text
// redline: it also sees what moved or changed in a page's look.
import { lazy, Suspense } from 'react'
import { useData } from '../../../lib/data'
import { Dialog, ErrorText, Loading } from '../../../ui/ui'
import { pdfApi } from '../../pdf/api'
import { urls, type Item } from '../fapi'

const CompareView = lazy(() => import('../../pdf/Compare'))

export function PdfVersionCompare({ item, version, onClose }: { item: Item; version: number; onClose: () => void }) {
  const { data, error } = useData(() => pdfApi.compare(item.id, { version }), [item.id, item.etag, version])
  const waiting = (
    <Dialog open title="Compare with current" onClose={onClose}>
      {error ? <ErrorText error={error} /> : <Loading />}
    </Dialog>
  )
  if (!data) return waiting
  return (
    <Suspense fallback={waiting}>
      <CompareView result={data} oldUrl={urls.version(item.path, version)} newUrl={urls.content(item.path) + '&v=' + encodeURIComponent(item.etag)} onClose={onClose} />
    </Suspense>
  )
}
