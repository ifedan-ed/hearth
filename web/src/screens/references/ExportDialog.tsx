import { useState } from 'react'
import { Button, Dialog } from '../../ui/ui'
import { rapi } from './rapi'

const FORMATS: [string, string][] = [
  ['ris', 'RIS'], ['bibtex', 'BibTeX'], ['biblatex', 'BibLaTeX'], ['csljson', 'CSL JSON'], ['endnotexml', 'EndNote XML'], ['zoterordf', 'Zotero RDF'],
]

export default function ExportDialog({ lib, collection, ids, onClose }: { lib: number; collection: number; ids?: number[]; onClose: () => void }) {
  const [format, setFormat] = useState('ris')
  const what = ids?.length ? (ids.length === 1 ? '1 reference' : `${ids.length} references`) : collection ? 'This collection' : 'The whole library'
  return (
    <Dialog open title="Export" onClose={onClose}>
      <p className="muted">{what}</p>
      <fieldset className="ref-formats">
        <legend className="sr-only">Format</legend>
        {FORMATS.map(([v, label]) => (
          <label key={v}><input type="radio" name="format" value={v} checked={format === v} onChange={() => setFormat(v)} />{label}</label>
        ))}
      </fieldset>
      <div className="actions">
        <Button kind="ghost" onClick={onClose}>Cancel</Button>
        <a className="btn btn-primary" href={rapi.exportURL(lib, format, { collection: ids?.length ? undefined : collection, ids })} download onClick={onClose}>Export</a>
      </div>
    </Dialog>
  )
}
