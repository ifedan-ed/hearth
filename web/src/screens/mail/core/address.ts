/** Address helpers: display names, parsing typed input, avatar colours. */
import type { EmailAddress } from './types'

export function displayName(a: EmailAddress | null | undefined): string {
  if (!a) return ''
  const name = (a.name ?? '').trim().replace(/^"(.*)"$/, '$1')
  return name || a.email
}

/** "Ann, Bob and 3 more" style list for compact rows. */
export function namesOf(list: EmailAddress[] | null | undefined, max = 2): string {
  if (!list || list.length === 0) return ''
  const names = list.map((a) => displayName(a).split(/\s+/)[0] || a.email)
  if (names.length <= max) return names.join(', ')
  return `${names.slice(0, max).join(', ')} +${names.length - max}`
}

/** Full RFC 5322 style "Name <addr>" for copying and plain-text quoting. */
export function formatAddress(a: EmailAddress): string {
  return a.name ? `${a.name} <${a.email}>` : a.email
}

const EMAIL_RE = /^[^\s@<>(),;:"]+@[^\s@<>(),;:"]+\.[^\s@<>(),;:"]+$/

export function isEmail(value: string): boolean {
  return EMAIL_RE.test(value.trim())
}

/**
 * Parse what someone typed or pasted into a recipient field:
 * `ann@x.org, "Bob B" <bob@y.org>; carl@z.org`, or one a line. Pieces that are not an
 * address are returned in `rest` so the field can keep them as text.
 */
export function parseAddressList(input: string): { addresses: EmailAddress[], rest: string } {
  const addresses: EmailAddress[] = []
  const rest: string[] = []
  const pieces = input.match(/("[^"]*"|[^,;\r\n])+/g) ?? []
  for (const raw of pieces) {
    const piece = raw.trim()
    if (!piece) continue
    const angle = piece.match(/^(.*)<([^>]+)>$/)
    if (angle && isEmail(angle[2])) {
      const name = angle[1].trim().replace(/^"(.*)"$/, '$1').trim()
      addresses.push({ name: name || null, email: angle[2].trim() })
    } else if (isEmail(piece)) {
      addresses.push({ name: null, email: piece })
    } else {
      rest.push(piece)
    }
  }
  return { addresses, rest: rest.join(', ') }
}

/**
 * Take the addresses typed and not yet made chips (by header: To, Cc, Bcc)
 * into a draft. What is no address comes back as the reason not to send:
 * sent anyway, the message went without that person and nobody was told.
 */
export function takeAddresses(draft: { to: EmailAddress[], cc: EmailAddress[], bcc: EmailAddress[] }, typed: Record<string, string>): string {
  for (const [label, list] of [['To', draft.to], ['Cc', draft.cc], ['Bcc', draft.bcc]] as const) {
    const { addresses, rest } = parseAddressList(typed[label] ?? '')
    for (const a of addresses) if (!list.some((x) => x.email.toLowerCase() === a.email.toLowerCase())) list.push(a)
    if (rest) return `${label}: “${rest}” is not an email address.`
  }
  return ''
}

/** Up to two initials for the avatar. */
export function initials(a: EmailAddress | null | undefined): string {
  const given = (a?.name ?? '').trim().replace(/^"(.*)"$/, '$1')
  // Without a name, the address's local part stands in ("zed@x.org" -> Z),
  // not the whole address, whose domain would add a second letter.
  const name = given || (a?.email ?? '').split('@')[0]
  if (!name) return '?'
  const words = name.replace(/[^\p{L}\p{N}\s]/gu, ' ').trim().split(/\s+/).filter(Boolean)
  if (words.length === 0) return name[0].toUpperCase()
  if (words.length === 1) return words[0].slice(0, 1).toUpperCase()
  return (words[0][0] + words[words.length - 1][0]).toUpperCase()
}

/**
 * A stable hue per address, so a person keeps their colour everywhere.
 * FNV-1a over the lower-cased address.
 */
export function hueOf(email: string): number {
  let h = 0x811c9dc5
  for (const ch of email.toLowerCase()) {
    h ^= ch.codePointAt(0) ?? 0
    h = Math.imul(h, 0x01000193)
  }
  return (h >>> 0) % 360
}
