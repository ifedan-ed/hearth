// A picture the Copilot made, in the chat: a figure (draw_figure) or a
// picture from the image model (generate_image, edit_image), drawn under
// the step's line (Step.tsx); the picture is fetched by its key from the
// Copilot's own picture route (internal/httpapi, copilot-picture), drawn
// as an image, never inlined, so an SVG runs nothing here (it was
// sanitised when drawn, too). A figure comes in a light and a dark
// version; the page's theme picks one. Its size is known before it loads
// (the attributes give the box its shape), so the chat does not jump, and
// it is never drawn larger than it is. Pressed, it opens in the picture
// viewer (Lightbox.tsx). A figure delivered into Files links its file
// under it.
import { isDark } from '../../../lib/dark'
import type { ToolStep } from '../capi'
import type { StepViewProps } from './registry'
import './picture.css'

/** PictureView is the data the server sends (tools/pictures, View). */
export type PictureView = { key: string; kind: 'figure' | 'generated'; title: string; alt?: string; width: number; height: number; id: number; file?: number; path?: string }

/** pictureSrc is where a picture is fetched, in the version for the page's theme. */
export function pictureSrc(v: PictureView, dark = isDark()): string {
  return `/api/v1/copilot/pictures/${encodeURIComponent(v.key)}${v.kind === 'figure' && dark ? '?theme=dark' : ''}`
}

/** shared: the chat is someone else's, shown by its link (nothing of it
 * is saved into this person's files from here). */
function shared(): boolean {
  return location.pathname.startsWith('/copilot/shared/')
}

/** Picture is the step view of the tools that make pictures. */
export default function Picture({ step }: StepViewProps) {
  const v = (step as ToolStep & { view: PictureView }).view
  const src = pictureSrc(v)
  return (
    <figure className="cp-picture" data-surface="card" data-kind={v.kind}>
      {/* Opens Hearth's picture viewer (Lightbox.tsx); a press with a key
          held, or the middle button, still opens the picture in a tab. */}
      <a href={src} target="_blank" rel="noopener noreferrer" aria-label={`Open ${v.title}`}
        onClick={(e) => {
          if (e.metaKey || e.ctrlKey || e.shiftKey) return
          e.preventDefault()
          void import('./Lightbox').then((m) => m.showPicture({ src, open: src, download: src + (src.includes('?') ? '&' : '?') + 'download=true', title: v.title, saveKey: shared() ? undefined : v.key }))
        }}>
        <img src={src} width={v.width} height={v.height} alt={v.alt || v.title} loading="lazy" decoding="async"
          style={{ maxWidth: `min(100%, ${v.width}px)` }} />
      </a>
      {/* A figure draws its own title; a made picture is named by its prompt. */}
      {v.kind !== 'figure' && <figcaption>{v.title}</figcaption>}
      {/* A figure delivered as a file (tools/pictures deliverFigure). */}
      {v.file && !shared() && <a className="cp-picture-file" href={`/files/id/${v.file}`}>{v.path}</a>}
    </figure>
  )
}
