// The photo design: a landscape full bleed, a different one each day, and
// a crisp solid card on the left edge with the brand set in a serif
// inside it. Nothing is written on the picture: the caption and the
// legal links stand on a small solid plate at the foot. A passkey is the
// one primary action; the password form is one press away. On a phone
// the photo is the top of the page and the form a sheet over its foot.
//
// The picture never holds the form back: the page paints on the
// picture's mean colour, a 32px blurred placeholder follows with the
// code, and the picture itself (AVIF, or JPEG where a browser has no
// AVIF, at the window's size) fades in when it has arrived. An admin's
// background takes the daily picture's place: their picture, or their
// colour as the page's ground.
//
// The serif (Source Serif 4, fonts/LICENCES.md) sets the name and the
// heading only; everything else is the app's own system font.
import { useState } from 'react'
import { preload } from 'react-dom'
import { Legal, Lockup, type FrameProps } from './parts'
import { ground, Picture } from './ground'
import { photos, type Photo } from './photos'
import serif from './fonts/source-serif-4-display.woff2?url'
import './fonts/source-serif-4-display.css'
import './photo.css'

const files = import.meta.glob('./photos/*.{avif,jpg}', { eager: true, query: '?url', import: 'default' }) as Record<string, string>
const widths = [960, 1600, 2400]
const srcSet = (slug: string) => widths.map((w) => `${files[`./photos/${slug}-${w}.avif`]} ${w}w`).join(', ')

// today's picture: one a day, in turn.
function todays(): Photo {
  return photos[Math.floor(Date.now() / 86_400_000) % photos.length]
}

export function PhotoFrame({ title, children, aside }: FrameProps) {
  preload(serif, { as: 'font', type: 'font/woff2', crossOrigin: 'anonymous' })
  const g = ground()
  // One picture for the life of the page, also across its steps.
  const [photo] = useState(todays)
  const daily = g.kind === 'default'
  return (
    <div className="sx sx-photo" data-ground={g.kind}>
      <div className="sx-photo-art" data-photo={daily ? photo.slug : undefined} aria-hidden="true">
        {daily && <img className="sx-photo-placeholder" src={photo.placeholder} alt="" />}
        {daily && <Picture src={files[`./photos/${photo.slug}-1600.jpg`]} sources={[{ type: 'image/avif', srcSet: srcSet(photo.slug) }]} />}
        {g.kind === 'image' && <Picture key={g.url} src={g.url} />}
      </div>
      <main className="sx-photo-card">
        <Lockup slogan />
        <div className="sx-photo-step" key={title}>
          <h1>{title}</h1>
          {children}
          {aside}
        </div>
      </main>
      <footer className="sx-photo-foot">
        <div className="sx-plate">
          {daily && <p className="sx-photo-credit">{photo.title} <span aria-hidden="true">·</span> <span className="sx-photo-by">Photo: <a href={photo.source} rel="noreferrer">{photo.by}</a></span></p>}
          <Legal />
        </div>
      </footer>
    </div>
  )
}
