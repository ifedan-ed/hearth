// A file the Copilot made and saved (make_workbook): one card under the
// answer with its name, what it holds and where it is, and Show in Files
// and Download. Its own chunk, loaded when a chat first shows one.
import type { ToolStep } from '../capi'
import type { StepViewProps } from './registry'
import { Icon } from '../../../ui/icons'
import './presentation.css'

/** FileView is the data the server sends (tools/documents FileView). */
type FileView = { file?: number; name: string; path?: string; detail: string }

export default function FileCard({ step }: StepViewProps) {
  const v = (step as ToolStep & { view: FileView }).view
  return (
    <section className="cp-deck" data-surface="card" aria-label={v.name}>
      <header className="cp-deck-head">
        <h3 className="cp-deck-title"><Icon name="file" size={18} /> {v.name}</h3>
        <p className="cp-deck-line">{v.path ? `${v.detail} · ${v.path}` : v.detail}</p>
      </header>
      {v.file && v.path && (
        <div className="cp-deck-actions">
          <a className="btn btn-primary" href={`/files/id/${v.file}`}>Show in Files</a>
          <a className="btn btn-secondary" href={`/api/v1/files/content?path=${encodeURIComponent(v.path)}&download=true`} download>Download</a>
        </div>
      )}
    </section>
  )
}
