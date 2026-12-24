// The person's first-screen data (Boot) as last set, for the module
// registrations that decide what they offer from it (Office offers its
// entries only when the server says it is available) without each screen
// handing it down. main.tsx sets it from the page and App on every change.
import type { Boot } from '../api/client'

let current: Boot | null = null

export function setCurrentBoot(b: Boot) {
  current = b
}

export function currentBoot(): Boot | null {
  return current
}

// offered: the server offers the module (Administration, Apps). For what
// one screen shows of another app; the registry leaves out the rest.
export const offered = (id: string) => !current?.off?.includes(id)
