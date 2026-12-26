// What the message field gets when it takes the focus: the shared marks
// and pasting (ui/markdown/write/format), files pasted and, in a Standard chat, the card
// of a link being written (previews.tsx, fetched with the first link).
import { attach as marks } from '../../ui/markdown/write/format'

export { FormatBar } from '../../ui/markdown/write/format'

const watched = new WeakSet<HTMLTextAreaElement>()

export function attach(el: HTMLTextAreaElement, room: { id: number; standard: boolean }, thread: number) {
  marks(el)
  if (watched.has(el)) return
  watched.add(el)
  // Files on the clipboard (a screenshot, files copied) are sent.
  el.addEventListener('paste', (e) => {
    const files = Array.from(e.clipboardData?.files ?? [])
    if (!files.length) return
    e.preventDefault()
    void import('./attach').then((a) => a.sendDeviceFiles(room.id, files, thread))
  })
  if (!room.standard) return
  const link = () => {
    if (!/https:\/\/./i.test(el.value)) return
    el.removeEventListener('input', link)
    void import('./previews').then((p) => p.watch(el, room.id, thread), () => {})
  }
  el.addEventListener('input', link)
  link()
}
