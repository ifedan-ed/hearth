// Where a person card's buttons go, set by the shell (Shell.tsx) at start.
// Kept apart from PersonCard.tsx so setting them does not put the card
// (and its styles) on the first page: the card loads with the screens
// that show people.

// scheduleRoute is where "Schedule a meeting" goes, with the attendee's
// address.
let schedule: ((email: string) => string) | null = null
export function setScheduleRoute(f: ((email: string) => string) | null) {
  schedule = f
}
// scheduleHref is the address for a meeting with email, if set.
export const scheduleHref = (email: string) => (schedule ? schedule(email) : undefined)

// mailRoute is where "Send mail" goes: Hearth's own composer, so writing
// to someone never leaves the suite for another app.
let mail: ((email: string) => string) | null = null
export function setMailRoute(f: ((email: string) => string) | null) {
  mail = f
}
// mailHref is the address for writing to email, if set.
export const mailHref = (email: string) => (mail ? mail(email) : undefined)
