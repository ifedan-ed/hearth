// What the message field gets when it takes the focus: the shared marks
// and pasting (ui/markdown/write/format) and, in a Standard chat, the card
// of a link being written (previews.tsx, fetched with the first link).
import { attach as marks } from '../../ui/markdown/write/format'

export { FormatBar } from '../../ui/markdown/write/format'

const watched = new WeakSet<HTMLTextAreaElement>()

export function attach(el: HTMLTextAreaElement, room: { id: number; standard: boolean }, thread: number) {
  marks(el)
  if (!room.standard || watched.has(el)) return
  watched.add(el)
  const link = () => {
    if (!/https:\/\/./i.test(el.value)) return
    el.removeEventListener('input', link)
    void import('./previews').then((p) => p.watch(el, room.id, thread), () => {})
  }
  el.addEventListener('input', link)
  link()
}
