/**
 * Contact details from a sender's signature: phone, job title, company,
 * address and website. Only proposes; the user checks them in a dialog
 * before anything is saved to Hearth Contacts.
 *
 * The signature is the block after the "-- " delimiter (RFC 3676) or after
 * a closing line ("Best regards", "Thanks", ...), within the message's own
 * text (quoted history is cut off first). Lines are then sorted by what
 * they look like; when unsure, a field stays empty rather than guessed.
 */

export interface SignatureDetails {
  name: string
  phone: string
  title: string
  org: string
  address: string
  url: string
}

const CLOSINGS = /^(best|kind|warm|many)?\s*(regards|wishes)|^(best|thanks|thank you|many thanks|cheers|sincerely|yours( sincerely| truly)?|greetings|mit freundlichen grüßen|viele grüße|cordialement|saludos)[,.!]?$/i
const PHONE_LABEL = /^(?:tel(?:ephone)?|phone|mobile|mob|cell|direct|office|m|t|p|ph|w|work)\s*[:.]?\s*/i
const PHONE = /^\+?[\d\s().\-/]{7,}$/
const COMPANY = /\b(ltd|limited|plc|inc|llc|gmbh|ag|sa|sas|bv|nv|oy|ab|as|co\.?|corp(?:oration)?|company|group|partners|university|school|hospital|clinic|foundation|agency|bank)\b\.?/i
const STREET = /\b\d+[a-z]?\s+[^\d,]*\b(street|st|road|rd|avenue|ave|lane|ln|way|close|crescent|drive|dr|boulevard|blvd|place|pl|square|sq|court|ct|terrace|strasse|straße|str|weg|platz|allee|rue|calle)\b\.?|\b(street|road|avenue|strasse|straße|weg|platz|rue)\s+\d+/i
/** A postcode line: "10117 Berlin", "75008 Paris", "Oxford OX1 4AB", "Austin, TX 78701". */
const isPostcodeLine = (l: string) => /^\d{4,5}\s+\p{Lu}/u.test(l) || /\b[A-Z]{1,2}\d[A-Z\d]?\s*\d[A-Z]{2}$/.test(l) || /\b[A-Z]{2}\s+\d{5}(-\d{4})?$/.test(l)
const URL = /^(https?:\/\/|www\.)\S+$/i

/** The message's own text, without quoted history. */
function ownText(text: string): string[] {
  const lines: string[] = []
  for (const raw of text.replace(/\r\n/g, '\n').split('\n')) {
    if (/^\s*>/.test(raw)) continue
    if (/^On .+ wrote:\s*$/.test(raw) || /^-{2,}\s*(Original|Forwarded) Message/i.test(raw) || /^From:\s.+/.test(raw)) break
    lines.push(raw.trim())
  }
  return lines
}

/** The signature block: after "-- ", else after the last closing line. */
function block(lines: string[]): string[] {
  let start = lines.findIndex((l) => l === '--' || l === '-- ')
  if (start === -1) {
    for (let i = lines.length - 1; i >= 0; i--) {
      if (CLOSINGS.test(lines[i])) { start = i; break }
    }
  }
  if (start === -1) return []
  return lines.slice(start + 1).filter((l) => l !== '').slice(0, 10)
}

const looksLikeName = (line: string) => /^\p{Lu}[\p{L}'.-]+(\s+\p{Lu}[\p{L}'.-]+){0,3}$/u.test(line) && line.length <= 40

export function readSignature(text: string, sender: { name: string | null, email: string }): SignatureDetails | null {
  const lines = block(ownText(text))
  if (lines.length === 0) return null
  const out: SignatureDetails = { name: sender.name?.trim() ?? '', phone: '', title: '', org: '', address: '', url: '' }
  const rest: string[] = []
  const addressParts: string[] = []
  let streetish: string | null = null
  for (const line of lines) {
    const unlabelled = line.replace(PHONE_LABEL, '')
    const digits = unlabelled.replace(/\D/g, '')
    if (!out.phone && PHONE.test(unlabelled) && digits.length >= 7 && digits.length <= 15) {
      out.phone = unlabelled.replace(/\s+/g, ' ').trim()
      continue
    }
    if (line.includes('@')) continue
    if (!out.url && URL.test(line)) {
      out.url = line
      continue
    }
    if (STREET.test(line)) {
      addressParts.push(line)
      continue
    }
    if (isPostcodeLine(line)) {
      // The line before a postcode line is the street ("Unter den Linden 5").
      if (addressParts.length === 0 && streetish) addressParts.push(streetish)
      addressParts.push(line)
      continue
    }
    if (/\d/.test(line)) {
      streetish = line
      continue
    }
    rest.push(line)
  }
  out.address = addressParts.join(', ')
  // The first line that is the sender's name (or looks like a name) is the name.
  const nameIndex = rest.findIndex((l) => (out.name && l.toLowerCase() === out.name.toLowerCase()) || (!out.name && looksLikeName(l)))
  if (nameIndex !== -1) {
    if (!out.name) out.name = rest[nameIndex]
    rest.splice(0, nameIndex + 1)
  } else if (rest.length > 1 && looksLikeName(rest[0])) {
    // The display name and the signature can differ ("ACME Support" vs
    // "Jane Doe"); a name-like first line is still the person's name.
    // A full name in the signature beats a display name that does not contain it.
    const full = rest[0].split(/\s+/).length >= 2
    if (!out.name || out.name.includes('@') || (full && !out.name.toLowerCase().includes(rest[0].toLowerCase()))) out.name = rest[0]
    rest.shift()
  }
  // Title and company: "Head of Sales | Contoso", "Head of Sales, Contoso Ltd", or two lines.
  const first = rest[0] ?? ''
  const split = first.split(/\s*[|·•]\s*|\s+at\s+|,\s+(?=[^,]*\b(?:ltd|limited|plc|inc|llc|gmbh|ag|bv|corp|company|group)\b)/i)
  if (split.length >= 2) {
    out.title = split[0]
    out.org = split.slice(1).join(', ')
  } else if (first) {
    if (COMPANY.test(first)) {
      out.org = first
    } else {
      // A job title, then the company on the next line.
      out.title = first
      if (rest[1]) out.org = rest[1]
    }
  }
  const found = out.phone || out.title || out.org || out.address || out.url
  return found ? out : null
}
