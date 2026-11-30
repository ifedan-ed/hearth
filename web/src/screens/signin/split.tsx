// The split design (the default): the form on a plain pane, and beside it
// Hearth's own apps as layered cards on a neutral pane: what waits behind
// the form. The other ways in come first, the username and password
// follow in the same view. On a phone the pane becomes a band over the
// form.
//
// The collage is made from the app itself (scripts/signin-collage), one
// picture for light and one for dark, in AVIF and WebP at two sizes with
// their dimensions in collage/manifest.json; it is asked for after the
// form is drawn and has a fixed box, so nothing moves when it arrives.
// An admin's background takes the pane: a picture in place of the
// collage, a colour as the ground the collage stands on.
import { Legal, Lockup, type FrameProps } from './parts'
import { ground, Picture } from './ground'
import manifest from './collage/manifest.json'
import './split.css'

const files = import.meta.glob('./collage/*.{avif,webp}', { eager: true, query: '?url', import: 'default' }) as Record<string, string>
const srcSet = (theme: string, ext: string) => manifest.widths.map((w) => `${files[`./collage/${theme}-${w}.${ext}`]} ${w}w`).join(', ')
const sizes = '(max-width: 860px) 124vw, 68vw'

// One <picture> per theme; the stylesheet shows the one that fits (the
// other is display: none and is never fetched).
function Collage({ theme }: { theme: 'light' | 'dark' }) {
  return (
    <picture className={`sx-collage sx-collage-${theme}`}>
      <source type="image/avif" srcSet={srcSet(theme, 'avif')} sizes={sizes} />
      <img srcSet={srcSet(theme, 'webp')} sizes={sizes} width={manifest.width} height={manifest.height} alt="" decoding="async" loading="lazy" />
    </picture>
  )
}

export function SplitFrame({ title, children, aside }: FrameProps) {
  const g = ground()
  return (
    <div className="sx sx-split">
      <section className="sx-split-pane">
        <header className="sx-split-brand"><Lockup slogan /></header>
        <main className="sx-split-main" key={title}>
          <h1>{title}</h1>
          {children}
          {aside}
        </main>
        <footer className="sx-split-foot"><Legal /></footer>
      </section>
      <div className="sx-split-art" data-ground={g.kind} aria-hidden="true">
        {g.kind === 'image' ? <Picture key={g.url} src={g.url} sizes="(max-width: 860px) 100vw, 58vw" /> : <><Collage theme="light" /><Collage theme="dark" /></>}
      </div>
    </div>
  )
}
