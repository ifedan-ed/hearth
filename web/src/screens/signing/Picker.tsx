// Picking a PDF from one's files, for the signing screens reached without
// one (the navigation): the shared chooser (files/pick), on the page itself.
import { recentPdfs, isPdfItem } from '../pdf/Pick'
import type { Item } from '../files/fapi'
import { Chooser } from '../files/pick'

export function PdfPicker({ onPick, title }: { onPick: (it: Item) => void; title: string }) {
  return (
    <div className="sign-picker">
      <p>{title}</p>
      <Chooser accept={isPdfItem} recent={recentPdfs} onPick={([it]) => onPick(it)} />
    </div>
  )
}
