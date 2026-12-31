// The admins' notice while the virus scanner does not answer and uploads
// are refused. The server says so in the event stream's hello (on every
// connect) and with a "scanner" event when it changes, and sends either
// only to admins, so the notice comes and goes by itself and nobody else
// ever sees it (they see the upload error alone).
//
// Only the listening is here, from the start (the hello comes on
// connect); the notice itself, with its styles, loads when it first
// shows (ScannerNotice.tsx), so the first page does not carry it.
import { lazy, Suspense, useEffect, useState } from 'react'
import { on } from '../lib/events'

const Notice = lazy(() => import('./ScannerNotice'))

export function ScannerBanner() {
  const [down, setDown] = useState(false)
  useEffect(() => {
    const offs = [
      on('hello', (d) => setDown(d.scannerDown === true)),
      on('scanner', (d) => setDown(d.down === true)),
    ]
    return () => offs.forEach((f) => f())
  }, [])
  if (!down) return null
  return <Suspense fallback={null}><Notice onHide={() => setDown(false)} /></Suspense>
}
