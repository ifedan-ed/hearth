// Photos, the app (/photos): the timeline of all of a person's pictures
// and videos, wherever they are in Files (OwnTimeline.tsx, which a folder
// in Files shows too), and Upload, which puts new ones in a folder.
//
// With an Immich connected it has a switch, "Hearth | Immich", kept on the
// device: Immich's side (screens/immich/ImmichPhotos.tsx) is a chunk of its
// own, fetched when it is chosen, and draws with this side's timeline and
// viewer. Upload is not there: Hearth sends Immich only what is already in
// Files (Send to Immich).
//
// No navigation column: the views there are (All, Archived, Hidden;
// Immich's All, Favourites, Albums, People) are in the bar's menu, and the
// photos have the window's whole width.
import { lazy, Suspense, useEffect, useState, type MouseEvent } from 'react'
import { currentBoot } from '../../lib/boot'
import { navigate } from '../../lib/router'
import { lazyScreen, type ScreenProps } from '../../shell/modules'
import { AppFrame } from '../../ui/layout'
import { Button } from '../../ui/ui'
import '../../ui/shared.css'
import OwnTimeline from './OwnTimeline'

const ImmichPhotos = lazyScreen(() => import('../immich/ImmichPhotos'))
// Files' uploader and folder picker, fetched on the first press of Upload.
const Upload = lazy(() => import('./Upload'))
// Which side was used last on this device.
const SIDE = 'photos.immich'

export default function Photos({ path }: ScreenProps) {
  const [immich, setImmich] = useState(() => { try { return localStorage.getItem(SIDE) === '1' } catch { return false } })
  // Upload's menu, while it is open; and whether it ever was: what is going
  // up keeps going, and stays on screen, on either side.
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const [uploads, setUploads] = useState(false)
  // Addresses under /photos from before (/photos/favourites).
  useEffect(() => { if (path !== '/photos') navigate('/photos', true) }, [path])
  const connected = !!currentBoot()?.immich
  const pick = (on: boolean) => {
    try { localStorage.setItem(SIDE, on ? '1' : '0') } catch { /* private window */ }
    navigate('/photos', true)
    setImmich(on)
  }
  const sides = connected && (
    <div className="segmented ft-sides" role="tablist" aria-label="Photos from">
      {['Hearth', 'Immich'].map((name, i) => <button key={name} type="button" role="tab" aria-selected={immich === !!i} onClick={() => pick(!!i)}>{name}</button>)}
    </div>
  )
  const upload = (e: MouseEvent) => {
    const r = e.currentTarget.getBoundingClientRect()
    setUploads(true)
    setMenu({ x: r.left, y: r.bottom + 4 })
  }
  return (
    <AppFrame className="photos-app">
      <h1 className="sr-only">Photos</h1>
      {connected && immich ? <ImmichPhotos sides={sides} /> : (
        <OwnTimeline dir="/" lead={sides}
          tail={<Button kind="primary" icon="upload" className="ph-upload" aria-haspopup="menu" onClick={upload}>Upload</Button>}
          empty={<Button icon="upload" aria-haspopup="menu" onClick={upload}>Upload</Button>} />
      )}
      {uploads && <Suspense fallback={null}><Upload at={menu} close={() => setMenu(null)} /></Suspense>}
    </AppFrame>
  )
}
