// Notes' section of Settings: the web clipper and imports.
import { lazy, Suspense, useState } from 'react'
import { useUsable } from '../../lib/usable'
import { SettingRow, SettingsGroup, SettingsPad } from '../../shell/Sections'
import { Button } from '../../ui/ui'
import './notes.css'

const Clipper = lazy(() => import('./Clipper'))
const ImportDialog = lazy(() => import('./Import').then((m) => ({ default: m.ImportDialog })))

export function NotesSettings() {
  const [importing, setImporting] = useState(false)
  useUsable()
  return (
    <div className="stack">
      <SettingsGroup title="Web clipper" className="note-settings">
        <SettingsPad><Suspense><Clipper name="Clip to Hearth" /></Suspense></SettingsPad>
      </SettingsGroup>
      <SettingsGroup>
        <SettingRow title="Import"><Button onClick={() => setImporting(true)}>Import notes</Button></SettingRow>
      </SettingsGroup>
      {importing && <Suspense><ImportDialog open onClose={() => setImporting(false)} /></Suspense>}
    </div>
  )
}
