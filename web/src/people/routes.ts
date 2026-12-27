// Where a person card's buttons go.

/** "Schedule a meeting": Calendar's new event with them invited (screens/calendar/Calendar.tsx reads the address). */
export const scheduleHref = (email: string) => `/calendar/new?attendee=${encodeURIComponent(email)}`

/** "Send mail": Hearth's own composer, to them. */
export const mailHref = (email: string) => `/mail/compose?to=${encodeURIComponent(email)}`
