// The call's and the meeting page's icons, drawn by Hearth as fine lines
// (1.5 wide, round ends) on the same 24 square as the others: the round
// controls of a call are large, and the general set's solid shapes stood
// heavy in them (docs/design.md, "Talk"). A module of its own, loaded with
// what shows them.
import { Icon, type IconName } from './icons'

const phone = 'M6.7 4h2.2a1 1 0 0 1 .95.68l.95 2.8a1 1 0 0 1-.3 1.06L9.2 9.7a11.5 11.5 0 0 0 5.1 5.1l1.16-1.3a1 1 0 0 1 1.06-.3l2.8.95a1 1 0 0 1 .68.95v2.2A2.7 2.7 0 0 1 17.3 20 13.3 13.3 0 0 1 4 6.7 2.7 2.7 0 0 1 6.7 4Z'
const micStand = 'M5.5 11a6.5 6.5 0 0 0 13 0M12 17.5V21'

export const lines: Partial<Record<IconName, string>> = {
  // A board on its stand, with a line drawn on it.
  sketch: 'M4.5 4h15A1.5 1.5 0 0 1 21 5.5v9a1.5 1.5 0 0 1-1.5 1.5h-15A1.5 1.5 0 0 1 3 14.5v-9A1.5 1.5 0 0 1 4.5 4ZM7 12.2c1.2-3.6 2.7-4.4 3.5-2.4s1.7 2.6 2.9.6 2.1-1.9 3.6-1.4M9.2 16l-1.7 4.5M14.8 16l1.7 4.5',
  micOn: 'M12 3a3 3 0 0 1 3 3v5a3 3 0 0 1-6 0V6a3 3 0 0 1 3-3Z' + micStand,
  micOff: 'M9.1 5.3A3 3 0 0 1 15 6v5.2M9 9.2V11a3 3 0 0 0 4.7 2.5M5.5 11a6.5 6.5 0 0 0 10.7 5M18.5 11a6.5 6.5 0 0 1-.7 2.9M12 17.5V21M4 4l16 16',
  video: 'M5.5 6.5h7A2.5 2.5 0 0 1 15 9v6a2.5 2.5 0 0 1-2.5 2.5h-7A2.5 2.5 0 0 1 3 15V9a2.5 2.5 0 0 1 2.5-2.5ZM15 10.7l4.7-2.9a.85.85 0 0 1 1.3.72v6.96a.85.85 0 0 1-1.3.72L15 13.3',
  videoOff: 'M9.8 6.5h2.7A2.5 2.5 0 0 1 15 9v2.7M14.6 16.4a2.5 2.5 0 0 1-2.1 1.1h-7A2.5 2.5 0 0 1 3 15V9a2.5 2.5 0 0 1 2.7-2.5M15 10.7l4.7-2.9a.85.85 0 0 1 1.3.72v6.96a.85.85 0 0 1-.2.55M4 4l16 16',
  cameraFlip: 'M4 10.5A8.2 8.2 0 0 1 18.6 7M19 3.5V7h-3.5M20 13.5A8.2 8.2 0 0 1 5.4 17M5 20.5V17h3.5M12 9.3a2.7 2.7 0 1 1 0 5.4 2.7 2.7 0 0 1 0-5.4Z',
  screenShare: 'M5 4.5h14a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-8a2 2 0 0 1 2-2ZM8.5 20h7M12 13.5V8M9.5 10.3 12 7.8l2.5 2.5',
  hand: 'M8 12.8V6.2a1.4 1.4 0 0 1 2.8 0V11M10.8 11V4.4a1.4 1.4 0 0 1 2.8 0V11M13.6 11V5.7a1.4 1.4 0 0 1 2.8 0V12M16.4 12V8.6a1.4 1.4 0 0 1 2.8 0v5.9a6.5 6.5 0 0 1-6.5 6.5h-.5a6.5 6.5 0 0 1-5.3-2.7l-3-4.2a1.45 1.45 0 0 1 2.3-1.76L8 14.6',
  people: 'M9 5a3.2 3.2 0 1 1 0 6.4A3.2 3.2 0 0 1 9 5ZM3 19a6 6 0 0 1 12 0M15.6 5.4a3.2 3.2 0 0 1 0 5.6M17.3 13.6A6 6 0 0 1 21 19',
  chat: 'M5.5 4.5h13A2.5 2.5 0 0 1 21 7v7.5a2.5 2.5 0 0 1-2.5 2.5h-7L7 20.5V17H5.5A2.5 2.5 0 0 1 3 14.5V7a2.5 2.5 0 0 1 2.5-2.5Z',
  devices: 'M4 7.5h8.7M17.3 7.5H20M15 5.2a2.3 2.3 0 1 1 0 4.6 2.3 2.3 0 0 1 0-4.6ZM4 16.5h2.7M11.3 16.5H20M9 14.2a2.3 2.3 0 1 1 0 4.6 2.3 2.3 0 0 1 0-4.6Z',
  phone,
  hangUp: phone,
  gridView: 'M5 4h4.5a1 1 0 0 1 1 1v4.5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1ZM14.5 4H19a1 1 0 0 1 1 1v4.5a1 1 0 0 1-1 1h-4.5a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1ZM5 13.5h4.5a1 1 0 0 1 1 1V19a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1v-4.5a1 1 0 0 1 1-1ZM14.5 13.5H19a1 1 0 0 1 1 1V19a1 1 0 0 1-1 1h-4.5a1 1 0 0 1-1-1v-4.5a1 1 0 0 1 1-1Z',
  speakerView: 'M4.5 5h9A1.5 1.5 0 0 1 15 6.5v11a1.5 1.5 0 0 1-1.5 1.5h-9A1.5 1.5 0 0 1 3 17.5v-11A1.5 1.5 0 0 1 4.5 5ZM18.5 6H21M18.5 12H21M18.5 18H21',
  expand: 'M14 4h6v6M20 4l-6.5 6.5M10 20H4v-6M4 20l6.5-6.5',
  shrink: 'M20 10h-6V4M14 10l6.5-6.5M4 14h6v6M10 14l-6.5 6.5',
  lock: 'M7 10.5h10a1.5 1.5 0 0 1 1.5 1.5v6.5A1.5 1.5 0 0 1 17 20H7a1.5 1.5 0 0 1-1.5-1.5V12A1.5 1.5 0 0 1 7 10.5ZM8.5 10.5V7.5a3.5 3.5 0 0 1 7 0v3',
  shareSound: 'M4 9.5h3L11.5 6v12L7 14.5H4a.5.5 0 0 1-.5-.5v-4a.5.5 0 0 1 .5-.5ZM15 9a4.3 4.3 0 0 1 0 6M17.7 6.5a7.8 7.8 0 0 1 0 11',
  chevronDown: 'M7 10l5 5 5-5',
  chevronLeft: 'M14 7l-5 5 5 5',
  chevron: 'M10 7l5 5-5 5',
}

// LineIcon stands where Icon does; a name without a line drawing is the
// general set's.
export function LineIcon({ name, size = 20, label }: { name: IconName; size?: number; label?: string }) {
  const d = lines[name]
  if (!d) return <Icon name={name} size={size} label={label} />
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={1.5} strokeLinecap="round" strokeLinejoin="round"
      aria-hidden={label ? undefined : true} role={label ? 'img' : undefined} aria-label={label} className="icon">
      {/* Hang up is the phone, laid down. */}
      <path d={d} transform={name === 'hangUp' ? 'rotate(135 12 12)' : undefined} />
    </svg>
  )
}
