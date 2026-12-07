// OpenInOffice is the Files opener for office documents: the editor has
// its own address (/office/<id>), so opening a document goes there, and
// Back or the editor's close returns to the folder, or to from when the
// opener was given one (a Talk chat; read by lib/from.ts).
import { useEffect } from 'react'
import { navigate } from '../../lib/router'
import type { OpenWithProps } from '../../shell/modules'

export function OpenInOffice({ item, from, replace }: OpenWithProps) {
  useEffect(() => navigate(`/office/${item.id}${from ? `?${new URLSearchParams({ from })}` : ''}`, replace), [item.id, from, replace])
  return null
}
