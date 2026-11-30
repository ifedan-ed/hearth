// /pdf is the PDF home; /pdf/<file id> the workspace.
import type { ScreenProps } from '../../shell/modules'
import Home from './Home'
import Workspace from './Workspace'

export default function Screen(props: ScreenProps) {
  return /^\/pdf\/\d+/.test(props.path) ? <Workspace key={props.path} {...props} /> : <Home {...props} />
}
