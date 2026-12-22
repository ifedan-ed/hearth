// Draws the collage that is saved, away from the page: one picture at a
// time fetched, decoded, drawn and let go, so that sixteen photos take
// the memory of one, then the sheet as a JPEG. It says how many are done.
import { placed, type Job } from './layout'

export type Answer = { done: number } | { blob: Blob } | { error: string }
const say = (a: Answer) => postMessage(a)

onmessage = async ({ data: job }: MessageEvent<Job>) => {
  try {
    const sheet = new OffscreenCanvas(job.w, job.h)
    const g = sheet.getContext('2d', { alpha: false })!
    g.fillStyle = job.background
    g.fillRect(0, 0, job.w, job.h)
    g.imageSmoothingQuality = 'high'
    for (const [i, { url, cell, view }] of job.pictures.entries()) {
      const r = await fetch(url)
      if (!r.ok) throw new Error('A picture could not be read')
      const pic = await createImageBitmap(await r.blob())
      const p = placed({ w: pic.width, h: pic.height }, cell, view)
      g.save()
      g.beginPath()
      g.roundRect(cell.x, cell.y, cell.w, cell.h, job.round)
      g.clip()
      g.drawImage(pic, cell.x + p.x, cell.y + p.y, p.w, p.h)
      g.restore()
      pic.close()
      say({ done: i + 1 })
    }
    say({ blob: await sheet.convertToBlob({ type: 'image/jpeg', quality: 0.92 }) })
  } catch (e) {
    say({ error: e instanceof Error ? e.message : 'The collage could not be drawn' })
  }
}
