// OpenInPdf is the Files opener for PDFs: the workspace has its own
// address (/pdf/<id>), so opening a PDF goes there, and Back returns to
// where it was opened (lib/router.tsx, goBack).
import { useEffect } from 'react'
import { navigate } from '../../lib/router'
import type { OpenWithProps } from '../../shell/modules'

export function OpenInPdf({ item, replace }: OpenWithProps) {
  useEffect(() => navigate(`/pdf/${item.id}`, replace), [item.id, replace])
  return null
}
