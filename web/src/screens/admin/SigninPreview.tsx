// The live preview of a sign-in design in Theming: the real sign-in page
// (screens/signin, the same components the signed-out pages use), drawn
// into a frame of its own so that its layout answers to the frame's size
// as it would to a window's (a desktop or a phone), not to this page's.
//
// The frame is an empty same-origin document filled from here (a portal),
// with this page's stylesheets linked into it. No address is loaded into
// it, so the app's rule that it is never framed (frame-ancestors) stays
// whole. The preview is inert: nothing in it takes focus or a press.
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { startSignedOut } from '../signedOut'
import type { Design } from '../signin'
// The size switch is the shared segmented control.
import '../../ui/shared.css'

type Pages = Awaited<ReturnType<typeof startSignedOut>>
// The windows shown: a laptop's and a phone's.
const sizes = { desktop: { w: 1280, h: 800, label: 'Desktop' }, phone: { w: 390, h: 780, label: 'Phone' } } as const
type Size = keyof typeof sizes

export function SigninPreview({ design }: { design: Design }) {
  const [pages, setPages] = useState<Pages | null>(null)
  const [size, setSize] = useState<Size>('desktop')
  const [body, setBody] = useState<HTMLElement | null>(null)
  const [scale, setScale] = useState(1)
  const box = useRef<HTMLDivElement>(null)
  const frame = useRef<HTMLIFrameElement>(null)
  useEffect(() => { void startSignedOut().then(setPages) }, [])

  // The frame's document: this page's theme and stylesheets (the sign-in
  // chunk's are in the head once the chunk is there).
  useEffect(() => {
    const doc = frame.current?.contentDocument
    if (!pages || !doc) return
    const root = document.documentElement
    doc.documentElement.lang = root.lang
    for (const a of ['data-theme', 'data-font']) {
      const v = root.getAttribute(a)
      if (v) doc.documentElement.setAttribute(a, v)
    }
    doc.head.replaceChildren(...[...document.querySelectorAll<HTMLLinkElement>('link[rel="stylesheet"]')].map((l) => Object.assign(doc.createElement('link'), { rel: 'stylesheet', href: l.href })))
    setBody(doc.body)
  }, [pages])

  // The frame keeps a real window's size and is scaled to the room there is.
  useLayoutEffect(() => {
    const el = box.current
    if (!el) return
    const fit = () => setScale(Math.min(1, el.clientWidth / sizes[size].w))
    fit()
    const seen = new ResizeObserver(fit)
    seen.observe(el)
    return () => seen.disconnect()
  }, [size])

  const { w, h } = sizes[size]
  return (
    <div className="signin-preview">
      <div className="segmented" role="tablist" aria-label="Preview size">
        {(Object.keys(sizes) as Size[]).map((s) => <button key={s} type="button" role="tab" aria-selected={s === size} onClick={() => setSize(s)}>{sizes[s].label}</button>)}
      </div>
      <div ref={box} className="signin-preview-box" style={{ height: h * scale }}>
        <iframe ref={frame} title="Sign-in page preview" tabIndex={-1} style={{ width: w, height: h, transform: `scale(${scale})` }} />
      </div>
      {body && pages && createPortal(<div inert><pages.SignIn key={design} design={design} setBoot={() => {}} /></div>, body)}
    </div>
  )
}
