// The frame of the pages people open by a link of their own: somebody's
// interview day (MyDay.tsx) and an applicant's choice of a date (Dates.tsx).
import type { ReactNode } from 'react'
import { ApiError } from '../../api/client'
import { ErrorText } from '../../ui/ui'
import { Brand } from '../Brand'
import '../meet/meet.css'
import './interviews.css'

export function Frame({ children }: { children: ReactNode }) {
  return <div className="meet-page iv-page"><header className="meet-bar"><Brand small /></header><main className="iv-mine">{children}</main></div>
}

// Shut is what stands there when the page does not open.
export function Shut({ error }: { error: unknown }) {
  const gone = error instanceof ApiError && [404, 410, 422].includes(error.status)
  return <Frame><div className="meet-card iv-gone"><h1>{gone ? 'This link opens nothing' : 'The page could not be opened'}</h1>{gone ? <p className="meet-muted">Ask the organiser for a new one.</p> : <ErrorText error={error} />}</div></Frame>
}
