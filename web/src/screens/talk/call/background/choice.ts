// What stands behind the person in their camera's picture: nothing of it
// changed (undefined), the room blurred, one of Hearth's drawn rooms, or
// their own picture. Kept in this browser with the devices (picks.ts), so
// a meeting's page and every call use the same.
import { keep, picks } from '../picks'
import hills from './rooms/hills.svg?url&no-inline'
import plain from './rooms/plain.svg?url&no-inline'
import shelves from './rooms/shelves.svg?url&no-inline'
import study from './rooms/study.svg?url&no-inline'

export const ROOMS = [
  { id: 'plain', name: 'Plain wall', url: plain },
  { id: 'study', name: 'Study', url: study },
  { id: 'shelves', name: 'Bookshelf', url: shelves },
  { id: 'hills', name: 'Hills', url: hills },
]

// offered: where the browser can send a canvas as a camera and draw in a
// worker. Not in Safari (nor any browser on an iPhone), whose engine plays
// no video that is not seen on the page, which is how the camera is read.
export const offered = () => 'OffscreenCanvas' in globalThis && 'captureStream' in HTMLCanvasElement.prototype
  && !/^((?!chrome|android).)*safari/i.test(navigator.userAgent)

const OWN = 'hearth.callPicture'
export const ownPicture = () => {
  try {
    return localStorage.getItem(OWN) ?? undefined
  } catch {
    return undefined
  }
}

export const chosen = () => picks().background
export const choose = (background?: string) => keep({ background })

// pictureOf is the picture behind the person; none is blur.
export const pictureOf = (background: string) => background === 'own' ? ownPicture() : ROOMS.find((r) => r.id === background)?.url

// setOwn keeps a picture of the person's, cut to a camera's shape, and
// chooses it. Without one the kept picture goes.
export async function setOwn(file?: File) {
  if (!file) {
    localStorage.removeItem(OWN)
    if (chosen() === 'own') choose()
    return
  }
  const picture = await createImageBitmap(file)
  const canvas = Object.assign(document.createElement('canvas'), { width: 1280, height: 720 })
  const by = Math.max(1280 / picture.width, 720 / picture.height)
  const [w, h] = [picture.width * by, picture.height * by]
  canvas.getContext('2d')!.drawImage(picture, (1280 - w) / 2, (720 - h) / 2, w, h)
  picture.close()
  localStorage.setItem(OWN, canvas.toDataURL('image/jpeg', 0.85))
  choose('own')
}
