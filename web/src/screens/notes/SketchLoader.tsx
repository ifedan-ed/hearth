// SketchLoader opens the sketch editor, loading Excalidraw (about 2 MB)
// only when a sketch is first edited.
import { lazy, Suspense, type ComponentProps } from 'react'
import { Loading } from '../../ui/ui'

// Excalidraw reads where its fonts are when it first loads; set before
// it does, or it fetches them from its CDN (which the page's policy
// refuses).
;(window as unknown as { EXCALIDRAW_ASSET_PATH: string }).EXCALIDRAW_ASSET_PATH = '/assets/excalidraw/'

const Sketch = lazy(() => import('./Sketch'))

export default function SketchLoader(props: ComponentProps<typeof Sketch>) {
  return (
    <Suspense fallback={<div className="sketch-overlay"><Loading /></div>}>
      <Sketch {...props} />
    </Suspense>
  )
}
