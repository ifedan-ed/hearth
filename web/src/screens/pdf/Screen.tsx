// /pdf is the PDF home; /pdf/<file id> the workspace.
import { useRef } from 'react'
import type { ScreenProps } from '../../shell/modules'
import Home from './Home'
import Workspace from './Workspace'

export default function Screen(props: ScreenProps) {
  // A workspace is one PDF's, but for Save as a copy, which goes on in the
  // copy with everything on screen as it stands (moved, before the address
  // changes).
  const shown = useRef({ path: props.path, n: 0 })
  if (shown.current.path !== props.path) shown.current = { path: props.path, n: shown.current.n + 1 }
  return /^\/pdf\/\d+/.test(props.path)
    ? <Workspace key={shown.current.n} {...props} moved={(to) => { shown.current.path = to }} />
    : <Home {...props} />
}
