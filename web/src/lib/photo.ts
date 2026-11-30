// How a background photo comes onto the signed-out pages
// (screens/signin/ground.tsx). The page paints at once on the background's
// colour; the photo is shown when it has arrived: at once when the browser
// already had it (no fade: it was never missing), faded in when it came
// later.
export type PhotoState = 'loading' | 'cached' | 'loaded'

// arrived says whether an image element already holds its picture (from
// the cache, or fetched before the app drew). A broken image is "complete"
// with no width, and stays hidden.
export function arrived(img: Pick<HTMLImageElement, 'complete' | 'naturalWidth'> | null): boolean {
  return !!img && img.complete && img.naturalWidth > 0
}

// onLoad is the state after the picture's load event: a photo that was
// there from the start stays "cached", so it never fades in twice.
export function onLoad(state: PhotoState): PhotoState {
  return state === 'loading' ? 'loaded' : state
}
