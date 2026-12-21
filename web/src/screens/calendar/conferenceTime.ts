import { instantOf, parseWall, zoneOrDisplay } from './tz'

// Only run on Save. An all-day or floating event uses its calendar's
// time zone. Clock changes can make a local day longer than 24 hours.
export function conferenceTimeError(start: string, end: string, zone: string | undefined, zoom: boolean, now = Date.now()) {
  const tz = zoneOrDisplay(zone, 'UTC')
  const from = instantOf(parseWall(start), tz)
  const to = instantOf(parseWall(end), tz)
  if (to <= from) return 'Choose an end time after the start for this meeting.'
  if (zoom) {
    if (from <= now) return 'Choose a future start time for Zoom.'
    if (to - from > 86_400_000) return 'Zoom meetings can last up to 24 hours.'
  }
}
