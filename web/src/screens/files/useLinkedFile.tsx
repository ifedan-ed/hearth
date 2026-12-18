// Load the Files registry and its styles only on an explicit open.
import { lazy, Suspense, useCallback, useState } from 'react'

const LinkedFile = lazy(() => import('./LinkedFile'))

export function useLinkedFile() {
  const [target, open] = useState<number | string | null>(null)
  const close = useCallback(() => open(null), [])
  return { open, viewer: target !== null && <Suspense fallback={null}><LinkedFile key={target} target={target} close={close} /></Suspense> }
}
