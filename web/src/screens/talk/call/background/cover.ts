// The camera's picture with the room behind the person blurred or
// replaced, as a track that is shown and sent in the camera's place. Works
// wherever a page can send a canvas (Firefox too): the camera plays in a
// video element nobody sees, cover.worker.ts finds the person in a frame
// and draws the finished picture, and only that is ever given to the
// track. So no bare frame can leave, whatever fails.
import { backgroundWorker } from '../e2ee'
import { pictureOf } from './choice'
import type { In, Out, Picture } from './cover.worker'

export class Cover {
  // One track for good: another camera, or the same one off and on, goes
  // on in it.
  readonly track: MediaStreamTrack
  private show: (picture: Picture) => void
  private camera = document.createElement('video')
  private source?: MediaStreamTrack
  private worker?: Worker

  // failed: it stopped by itself; no picture comes any more.
  constructor(private background: string, private failed: () => void) {
    [this.track, this.show] = output()
    this.camera.muted = true
    this.camera.playsInline = true
    // Whoever stops the picture means the camera: its light goes out too.
    const stop = this.track.stop.bind(this.track)
    this.track.stop = () => {
      stop()
      this.source?.stop()
      this.end()
    }
  }

  // start covers a camera. It resolves when the first picture is about to
  // be drawn, and fails when none can be.
  async start(source: MediaStreamTrack) {
    this.end()
    this.source = source
    this.camera.srcObject = new MediaStream([source])
    void this.camera.play().catch(() => {})
    const worker = this.worker = backgroundWorker()
    try {
      await new Promise<void>((ready, no) => {
        worker.onerror = () => {
          no(new Error('the background worker stopped'))
          if (this.worker === worker) this.fail()
        }
        worker.onmessage = ({ data }: MessageEvent<Out>) => {
          if (typeof data === 'object') return this.show(data)
          if (data === 'ready') ready()
          void this.next(worker)
        }
        this.change(this.background).catch(no)
      })
    } catch (e) {
      if (this.worker === worker) this.fail()
      throw e
    }
  }

  // change puts something else behind the person, from the next frame on.
  async change(background: string) {
    this.background = background
    const url = pictureOf(background)
    let behind: ImageBitmap | null = null
    if (url) {
      const picture = new Image()
      picture.src = url
      await picture.decode()
      behind = await createImageBitmap(picture)
    }
    if (this.background === background) this.give({ behind }, behind)
  }

  // end stops drawing and lets go of the camera without stopping it.
  end() {
    this.worker?.terminate()
    this.worker = undefined
    this.camera.srcObject = null
  }

  // release ends it for good, and the camera goes on without it.
  release() {
    this.end()
    this.source = undefined
  }

  private fail() {
    this.end()
    this.failed()
  }

  private give(m: In, picture: Picture | null) {
    this.worker?.postMessage(m, picture ? [picture] : [])
  }

  // next hands the worker the camera's newest frame.
  private async next(worker: Worker) {
    // The camera went off; start comes again with the next one.
    if (this.source?.readyState === 'ended') return this.end()
    let frame: Picture | null = null
    try {
      frame = 'VideoFrame' in globalThis ? new VideoFrame(this.camera) : await createImageBitmap(this.camera)
    } catch { /* The camera has no picture yet. */ }
    if (this.worker === worker) this.give({ frame }, frame)
    else frame?.close()
  }
}

// output is the track the pictures go into. Chrome and Edge stop taking a
// canvas's picture while the page is hidden, but have a track that is
// given its frames; the others go on with the canvas.
type Generator = MediaStreamTrack & { writable: WritableStream<VideoFrame> }
function output(): [MediaStreamTrack, (picture: Picture) => void] {
  const Generator = (globalThis as { MediaStreamTrackGenerator?: new (o: { kind: 'video' }) => Generator }).MediaStreamTrackGenerator
  if (Generator) {
    const track = new Generator({ kind: 'video' })
    const frames = track.writable.getWriter()
    return [track, (picture) => void frames.write(picture as VideoFrame).catch(() => picture.close())]
  }
  const canvas = document.createElement('canvas')
  // Firefox takes no stream of a canvas that has no context yet.
  const pen = canvas.getContext('2d')!
  return [canvas.captureStream().getVideoTracks()[0], (picture) => {
    const [width, height] = 'displayWidth' in picture ? [picture.displayWidth, picture.displayHeight] : [picture.width, picture.height]
    if (canvas.width !== width || canvas.height !== height) Object.assign(canvas, { width, height })
    pen.drawImage(picture, 0, 0)
    picture.close()
  }]
}
