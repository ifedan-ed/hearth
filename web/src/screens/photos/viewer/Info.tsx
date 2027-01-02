// The viewer's details panel: when the photo was taken (with the zone it
// was taken in), its file, what took it, and what the side it is from adds
// (rows). Its own chunk (Viewer.tsx fetches it as it opens).
import type { ReactNode } from 'react'
import { Icon } from '../../../ui/icons'
import { IconButton } from '../../../ui/ui'
import { Link } from '../../../lib/router'
import { clock } from '../timeline/Timeline'
import { local, type Facts } from './Viewer'

type LinkTo = { href: string; text: string }

export default function Info({ d, video, link, rows, onClose }: { d: Facts; video: boolean; link?: LinkTo; rows?: ReactNode; onClose: () => void }) {
  return (
    <aside className="ph-info" aria-label="Details">
      <header>
        <h2>Details</h2>
        <IconButton icon="x" label="Close details" onClick={onClose} />
      </header>
      <dl>
        <Row icon="calendar" label={longWhen(d)} sub={zone(d)} />
        <Row icon={video ? 'video' : 'image'} label={d.name} sub={[size(d.size), d.width && d.height ? `${d.width} × ${d.height}` : '', video && d.durationMs ? clock(d.durationMs) : ''].filter(Boolean).join(' · ')}
          link={link} />
        {rows}
        {(d.cameraMake || d.cameraModel) && <Row icon="camera" label={[d.cameraMake, d.cameraModel].filter(Boolean).join(' ')} sub={[d.lens, exposure(d.exif)].filter(Boolean).join(' · ')} />}
      </dl>
    </aside>
  )
}

export function Row({ icon, label, sub, link }: { icon: Parameters<typeof Icon>[0]['name']; label: string; sub?: string; link?: LinkTo }) {
  return (
    <div className="ph-info-row">
      <Icon name={icon} size={20} />
      <div>
        <dt>{label}</dt>
        {sub && <dd>{sub}</dd>}
        {link && <dd><Link href={link.href}>{link.text}</Link></dd>}
      </div>
    </div>
  )
}

function longWhen(d: Facts) {
  return local(d).toLocaleString(undefined, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric', hour: 'numeric', minute: '2-digit', timeZone: 'UTC' })
}
function zone(d: Facts) {
  if (d.dateSource === 'file') return 'Date from the file'
  if (d.offset === undefined || d.offset === null) return ''
  const o = d.offset
  const sign = o < 0 ? '−' : '+'
  const a = Math.abs(o)
  return `UTC${sign}${Math.floor(a / 60)}${a % 60 ? ':' + String(a % 60).padStart(2, '0') : ''}`
}
function size(n: number) {
  if (n < 1024 * 1024) return `${Math.max(1, Math.round(n / 1024))} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}
function exposure(x: Record<string, unknown> | undefined | null) {
  if (!x) return ''
  const parts = []
  if (x.exposure) parts.push(`${x.exposure} s`)
  if (x.fNumber) parts.push(`ƒ/${x.fNumber}`)
  if (x.iso) parts.push(`ISO ${x.iso}`)
  if (x.focalLength) parts.push(`${x.focalLength} mm`)
  return parts.join(' · ')
}
