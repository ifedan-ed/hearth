// OpenInPdf is the Files opener for PDFs: the workspace has its own
// address (/pdf/<id>), so opening a PDF goes there, and Back returns to
// the folder, or to from when the opener was given one (a space's library).
import { useEffect } from 'react'
import { navigate } from '../../lib/router'
import type { OpenWithProps } from '../../shell/modules'

export function OpenInPdf({ item, from, replace }: OpenWithProps) {
  useEffect(() => navigate(`/pdf/${item.id}${from ? `?${new URLSearchParams({ from })}` : ''}`, replace), [item.id, from, replace])
  return null
}
