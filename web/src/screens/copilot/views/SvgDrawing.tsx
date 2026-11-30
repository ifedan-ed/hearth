// The body of a write_svg proposal: the card's fields, and the drawing
// itself shown as a picture (an <img> of the sanitised SVG the server
// put in the "Drawing" field, never inlined into the page), so the person
// sees what will be written before confirming.
import type { ProposalViewProps } from './registry'
import './picture.css'

// dataSrc is the drawing as a picture's address. It has no address of its
// own to open in a tab (a data: address cannot be opened there, and a
// blob would run the SVG as a page of Hearth's), so the viewer shows it
// without one; once written it is a file, opened as files are.
const dataSrc = (svg: string) => 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(svg)

/** SvgDrawing is write_svg's proposal body. */
export default function SvgDrawing({ action }: ProposalViewProps) {
  const drawing = action.fields.find((f) => f.label === 'Drawing')?.value ?? ''
  // The fields as the generic card draws them (Confirm.tsx's Fields; not
  // imported, so this chunk needs nothing of the chat's code).
  return (
    <>
      <dl className="cp-fields">
        {action.fields.filter((f) => f.label !== 'Drawing').map((f) => (
          <div key={f.label} className="cp-field">
            <dt>{f.label}</dt>
            <dd>{f.value}</dd>
          </div>
        ))}
      </dl>
      {drawing && (
        <figure className="cp-picture cp-svg-drawing" data-surface="card">
          <button type="button" className="cp-picture-open" aria-label="Open the drawing"
            onClick={() => void import('./Lightbox').then((m) => m.showPicture({ src: dataSrc(drawing), open: '', download: '', title: 'The drawing' }))}>
            <img src={dataSrc(drawing)} alt="The drawing" />
          </button>
        </figure>
      )}
    </>
  )
}
