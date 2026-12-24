// The way back at the head of a page (Page's back): to where the person came
// from in Hearth, else to parent (lib/router.tsx, goBack).
import { goBack } from '../lib/router'
import { Icon } from './icons'

export function BackButton({ parent }: { parent: string }) {
  return <button type="button" className="back" aria-label="Back" title="Back" onClick={() => goBack(parent)}><Icon name="back" /></button>
}
