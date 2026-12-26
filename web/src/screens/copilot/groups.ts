// The headings of the chat history (History.tsx): Today, Yesterday, This
// week, then months. The days are those of the person's time zone.
import type { ChatInfo } from './capi'

/** byTime puts chats, newest first, under their headings (zone undefined: the device's). */
export function byTime(chats: ChatInfo[], zone?: string, now = new Date()) {
  // A date written 2026-12-08, so that days can be counted.
  const date = new Intl.DateTimeFormat('sv', { timeZone: zone })
  const today = date.format(now)
  const groups: { name: string; chats: ChatInfo[] }[] = []
  for (const c of chats) {
    const at = new Date(c.updatedAt), day = date.format(at)
    const ago = (Date.parse(today) - Date.parse(day)) / 864e5
    const name = ago < 1 ? 'Today' : ago < 2 ? 'Yesterday' : ago < 7 ? 'This week'
      : at.toLocaleDateString([], { timeZone: zone, month: 'long', year: day.slice(0, 4) === today.slice(0, 4) ? undefined : 'numeric' })
    const last = groups.at(-1)
    if (last?.name === name) last.chats.push(c)
    else groups.push({ name, chats: [c] })
  }
  return groups
}
