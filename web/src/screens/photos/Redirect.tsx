// Old Photos addresses (/photos, /photos/favourites, ...) open Files'
// Timeline view over all of Files, replacing the address so Back does not
// return here.
import { useEffect } from 'react'
import { navigate } from '../../lib/router'

export default function PhotosRedirect() {
  useEffect(() => { navigate('/files?view=timeline', true) }, [])
  return null
}
