// A drawing on a proposal's card (a field the server marks as a picture:
// write_svg's drawing, the SVG create_file writes): the sanitised SVG the
// server put in the field, shown as a picture (an <img>, never inlined
// into the page, so nothing in it runs or loads), pressed to open it in
// the picture viewer. Its own chunk with the pictures' styles, loaded
// when a card first shows a drawing.
import './picture.css'

// dataSrc is the drawing as a picture's address. It has no address of its
// own to open in a tab (a data: address cannot be opened there, and a
// blob would run the SVG as a page of Hearth's), so the viewer shows it
// without one; once written it is a file, opened as files are.
export const dataSrc = (svg: string) => 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(svg)

/** Drawing is one picture field of a card; label names it. */
export default function Drawing({ svg, label }: { svg: string; label: string }) {
  const src = dataSrc(svg)
  return (
    <figure className="cp-picture cp-svg-drawing" data-surface="card">
      <button type="button" className="cp-picture-open" aria-label={`Open the ${label.toLowerCase()}`}
        onClick={() => void import('./Lightbox').then((m) => m.showPicture({ src, open: '', download: '', title: label }))}>
        <img src={src} alt={label} />
      </button>
    </figure>
  )
}
