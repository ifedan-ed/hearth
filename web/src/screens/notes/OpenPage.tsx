// OpenInNotes is the Files opener for a notebook's page (a .md file in
// /Notebooks/<notebook>/<section>/): it opens in Notes, at its own address.
import { useEffect } from 'react'
import { navigate } from '../../lib/router'
import type { OpenWithProps } from '../../shell/modules'

export function OpenInNotes({ item }: OpenWithProps) {
  useEffect(() => navigate('/notes/file/' + item.id), [item.id])
  return null
}
