// OpenInPdf is the Files opener for PDFs: the workspace has its own
// address (/pdf/<id>), so opening a PDF goes there, and Back returns to
// the folder.
import { useEffect } from 'react'
import { navigate } from '../../lib/router'
import type { OpenWithProps } from '../../shell/modules'

export function OpenInPdf({ item }: OpenWithProps) {
  useEffect(() => navigate('/pdf/' + item.id), [item.id])
  return null
}
