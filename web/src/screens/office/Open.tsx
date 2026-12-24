// OpenInOffice is the Files opener for office documents: the editor has
// its own address (/office/<id>), so opening a document goes there, and
// Back or the editor's close returns to where it was opened (lib/router.tsx,
// goBack).
import { useEffect } from 'react'
import { navigate } from '../../lib/router'
import type { OpenWithProps } from '../../shell/modules'

export function OpenInOffice({ item, replace }: OpenWithProps) {
  useEffect(() => navigate(`/office/${item.id}`, replace), [item.id, replace])
  return null
}
