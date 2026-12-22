// OpenInReader is the Files opener for EPUB books: the reader has its own
// address (/reader/<id>), so opening a book goes there; Back returns to
// the folder, or to from when the opener was given one.
import { useEffect } from 'react'
import { navigate } from '../../lib/router'
import type { OpenWithProps } from '../../shell/modules'

export function OpenInReader({ item, from, replace }: OpenWithProps) {
  useEffect(() => navigate(`/reader/${item.id}${from ? `?${new URLSearchParams({ from })}` : ''}`, replace), [item.id, from, replace])
  return null
}
