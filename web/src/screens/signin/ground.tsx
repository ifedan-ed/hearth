// What the admins put behind the signed-out pages (Theming, Background):
// nothing of their own (each design then draws its own ground), a colour,
// or a picture. Every design shows it where no words stand: nothing is
// ever written on a picture or a coloured ground, so no text depends on
// what an admin uploads.
import { useLayoutEffect, useRef, useState } from 'react'
import { arrived, onLoad, type PhotoState } from '../../lib/photo'
import { theming } from '../../lib/theming'

export type Ground = { kind: 'default' } | { kind: 'color' } | { kind: 'image'; url: string }

// ground is the instance's. The colour itself reaches the stylesheets as
// --signin-ground (internal/theming, css.go), so it is not carried here.
export function ground(): Ground {
  const bg = theming().background
  if (bg.kind === 'image' && bg.url) return { kind: 'image', url: bg.url }
  return bg.kind === 'color' ? { kind: 'color' } : { kind: 'default' }
}

type Sources = { type: string; srcSet: string }[]

// Picture never holds the form back: the page stands on a colour, and
// the picture fades in once it has arrived, or is simply there when the
// browser already had it (lib/photo.ts has the rules). `sources` offers
// newer formats and sizes before the plain `src`.
export function Picture({ src, sources = [], sizes = '100vw' }: { src: string; sources?: Sources; sizes?: string }) {
  const ref = useRef<HTMLImageElement>(null)
  const [state, setState] = useState<PhotoState>('loading')
  useLayoutEffect(() => {
    if (arrived(ref.current)) setState('cached')
  }, [])
  return (
    <picture>
      {sources.map((s) => <source key={s.type} type={s.type} srcSet={s.srcSet} sizes={sizes} />)}
      <img ref={ref} className="sx-picture" data-state={state} src={src} alt="" decoding="async" onLoad={() => setState(onLoad)} />
    </picture>
  )
}
