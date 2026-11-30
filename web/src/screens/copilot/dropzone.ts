// Files dropped anywhere on the chat column go to the composer
// (Composer.tsx fetches this after it is drawn). The column is marked
// while files are dragged over it (copilot.css .cp-dropping).

/** watchDrops sends files dropped on zone to add; the result stops it. */
export function watchDrops(zone: HTMLElement, add: (files: File[]) => void): () => void {
  const over = (e: DragEvent) => {
    if (!e.dataTransfer?.types.includes('Files')) return
    e.preventDefault()
    zone.classList.add('cp-dropping')
  }
  const leave = (e: DragEvent) => {
    if (!zone.contains(e.relatedTarget as Node)) zone.classList.remove('cp-dropping')
  }
  const take = (e: DragEvent) => {
    zone.classList.remove('cp-dropping')
    if (!e.dataTransfer?.files.length) return
    e.preventDefault()
    add([...e.dataTransfer.files])
  }
  zone.addEventListener('dragover', over)
  zone.addEventListener('dragleave', leave)
  zone.addEventListener('drop', take)
  return () => {
    zone.removeEventListener('dragover', over)
    zone.removeEventListener('dragleave', leave)
    zone.removeEventListener('drop', take)
  }
}
