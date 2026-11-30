// OpenInReader is the Files opener for EPUB books: the reader has its own
// address (/reader/<id>), so opening a book goes there; Back returns to
// the folder.
import { useEffect } from 'react'
import { navigate } from '../../lib/router'
import type { OpenWithProps } from '../../shell/modules'

export function OpenInReader({ item }: OpenWithProps) {
  useEffect(() => navigate('/reader/' + item.id), [item.id])
  return null
}
