// The card design: a white card centred on a quiet page, the brand inside
// the card, one obvious next step (the username, then the password), the
// other ways in on their own row under the card. The manner of
// Microsoft's and Backblaze's sign-in pages. On a phone the card
// dissolves and the page is the form.
//
// An admin's background stands behind the card: a picture full bleed, or
// a colour as the page's ground (on a phone, as a band over the form).
// The legal links stand on a small solid plate, so they read on either.
import { Legal, Lockup, type FrameProps } from './parts'
import { ground, Picture } from './ground'
import './card.css'

export function CardFrame({ title, children, aside }: FrameProps) {
  const g = ground()
  return (
    <div className="sx sx-card" data-ground={g.kind}>
      {g.kind !== 'default' && <div className="sx-card-art" aria-hidden="true">{g.kind === 'image' && <Picture key={g.url} src={g.url} />}</div>}
      <div className="sx-card-centre">
        <main className="sx-card-box">
          <Lockup slogan />
          {/* key: each step slides in as a new view. */}
          <div className="sx-card-step" key={title}>
            <h1>{title}</h1>
            {children}
          </div>
        </main>
        {aside && <div className="sx-card-aside">{aside}</div>}
      </div>
      <footer className="sx-card-foot"><div className="sx-plate"><Legal /></div></footer>
    </div>
  )
}
