// "Repair a copy": a damaged document, spreadsheet or presentation is
// repaired on the server (internal/officerepair) and the copy saved
// beside it as "name (repaired).docx"; the original is not changed. The
// repair starts as the dialog opens (choosing the entry is the request),
// and the dialog then names the copy and lists what it lacks, with the
// way to open it. Reached from the file's menu in Files and from the
// editor when a file does not open.
import { useEffect, useRef, useState } from 'react'
import { navigate } from '../../lib/router'
import type { SelectionDialogProps } from '../../shell/modules'
import { Button, Dialog, ErrorText, Loading } from '../../ui/ui'
import { officeApi, type RepairResult } from './api'
import './office.css'

export function RepairDialog({ fileId, onDone, onClose }: { fileId: number; onDone?: () => void; onClose: () => void }) {
  const [result, setResult] = useState<RepairResult | null>(null)
  const [error, setError] = useState<unknown>(null)
  // One request per dialog, also under React's double effects in
  // development.
  const started = useRef(false)
  useEffect(() => {
    if (started.current) return
    started.current = true
    officeApi.repair(fileId).then(
      (r) => { setResult(r); if (r.file) onDone?.() },
      (e) => setError(e),
    )
  }, [fileId, onDone])
  const copy = result?.file
  return (
    <Dialog open title="Repair a copy" onClose={onClose}>
      <div className="stack office-repair" aria-live="polite">
        {!result && !error && <div className="office-repair-busy"><Loading /></div>}
        <ErrorText error={error} />
        {result?.intact && <p>No damage found</p>}
        {copy && (
          <>
            <p className="office-repair-name">{copy.name}</p>
            {result.lost.length > 0 && (
              <ul className="office-repair-lost" aria-label="Not recovered">
                {result.lost.map((l) => <li key={l}>{l}</li>)}
              </ul>
            )}
          </>
        )}
        <div className="actions">
          <Button onClick={onClose}>{result || error ? 'Done' : 'Cancel'}</Button>
          {copy && <Button kind="primary" icon="doc" onClick={() => { onClose(); navigate(`/office/${copy.id}`) }}>Open</Button>}
        </div>
      </div>
    </Dialog>
  )
}

// RepairSelection is the entry in Files' menus (one file chosen).
export function RepairSelection({ items, onDone, onClose }: SelectionDialogProps) {
  return <RepairDialog fileId={items[0].id} onDone={onDone} onClose={onClose} />
}
