// The page's side of collage.worker.ts: one worker for one collage, ended
// with it or when the person leaves.
import type { Answer } from './collage.worker'
import type { Job } from './layout'
import { pictureWorker } from '../worker'

export function drawCollage(job: Job, onDone: (pictures: number) => void, signal: AbortSignal): Promise<Blob> {
  return new Promise((resolve, reject) => {
    const worker = pictureWorker('collage')
    const end = (settle: () => void) => { worker.terminate(); settle() }
    signal.addEventListener('abort', () => end(() => reject(signal.reason)))
    worker.onerror = () => end(() => reject(new Error('The collage could not be drawn')))
    worker.onmessage = ({ data }: MessageEvent<Answer>) => {
      if ('done' in data) onDone(data.done)
      else if ('blob' in data) end(() => resolve(data.blob))
      else end(() => reject(new Error(data.error)))
    }
    worker.postMessage(job)
  })
}
