// The Picture section of a file's details: its size in pixels, format, colour
// profile, and what the camera wrote (make, lens, exposure, when, where),
// with the place on a map link and actions that remove the place, or
// every detail, as a new version (the pixels are not touched).
import { useEffect, useState } from 'react'
import { useData } from '../../../lib/data'
import { when } from '../../../lib/format'
import { ask, Button, ErrorText, Loading, toast, useAction } from '../../../ui/ui'
import { NotNow } from '../../../ui/waiting'
import { can, P, type Item } from '../fapi'
import { ownFormat, picturesApi, type PictureInfo } from './api'

export function PictureSection({ item, onChanged }: { item: Item; onChanged: () => void }) {
  const [etag, setEtag] = useState(item.etag)
  useEffect(() => setEtag(item.etag), [item.etag])
  const info = useData(() => picturesApi.info(item.id), [item.id, item.etag])
  const strip = useAction(async (what: 'location' | 'all') => {
    const q = what === 'location' ? 'Remove the place from this picture? The version before keeps it.' : 'Remove camera, date and place from this picture? The version before keeps them.'
    if (!(await ask(q, what === 'location' ? 'Remove location' : 'Remove details', false))) return
    // The sidebar's item is the one it was opened with: the new version's
    // etag comes back here, and the details are read again.
    const it = await picturesApi.strip(item.id, etag, what)
    setEtag(it.etag)
    await info.reload()
    toast(what === 'location' ? 'Location removed' : 'Details removed')
    onChanged()
  })
  if (info.error) return <NotNow error={info.error} retry={info.reload} />
  const i = info.data
  if (!i) return <Loading />
  const c = i.camera
  const canStrip = can(item, P.update) && ownFormat(item) !== null && ownFormat(item) !== 'avif'
  return (
    <div className="stack" style={{ gap: 12 }}>
      <dl className="kv">
        <dt>Dimensions</dt><dd>{i.width} × {i.height}{i.width * i.height >= 1e6 ? ` (${(i.width * i.height / 1e6).toFixed(1)} MP)` : ''}</dd>
        <dt>Format</dt><dd>{formatName(i)}</dd>
        {c?.taken && <><dt>Taken</dt><dd>{taken(c.taken)}</dd></>}
        {(c?.make || c?.model) && <><dt>Camera</dt><dd>{camera(c.make, c.model)}</dd></>}
        {c?.lens && <><dt>Lens</dt><dd>{c.lens}</dd></>}
        {c && exposure(c) && <><dt>Exposure</dt><dd>{exposure(c)}</dd></>}
        {c?.location && <><dt>Place</dt><dd>
          <a href={`https://www.openstreetmap.org/?mlat=${c.location.lat}&mlon=${c.location.lon}#map=15/${c.location.lat}/${c.location.lon}`} target="_blank" rel="noreferrer noopener">
            {c.location.lat.toFixed(5)}, {c.location.lon.toFixed(5)}
          </a>
        </dd></>}
      </dl>
      {canStrip && (c?.location || c?.make || c?.taken) && (
        <div className="actions">
          {c?.location && <Button icon="place" busy={strip.busy} onClick={() => void strip.run('location')}>Remove location</Button>}
          <Button busy={strip.busy} onClick={() => void strip.run('all')}>Remove details</Button>
        </div>
      )}
      <ErrorText error={strip.error} />
    </div>
  )
}

function formatName(i: PictureInfo): string {
  const names: Record<string, string> = { jpeg: 'JPEG', png: 'PNG', gif: 'GIF', webp: 'WebP', tiff: 'TIFF', bmp: 'BMP', heif: 'HEIC', avif: 'AVIF', svg: 'SVG' }
  const parts = [names[i.format] ?? i.format]
  if (i.animated) parts.push('animated')
  if (i.colorProfile) parts.push('colour profile')
  return parts.join(', ')
}

// The camera's own clock, as it wrote it (with its offset when known).
function taken(iso: string): string {
  const d = new Date(iso)
  return isNaN(d.getTime()) ? iso : when(d.toISOString())
}

function camera(make?: string, model?: string): string {
  if (make && model && model.toLowerCase().startsWith(make.toLowerCase())) return model
  return [make, model].filter(Boolean).join(' ')
}

function exposure(c: NonNullable<PictureInfo['camera']>): string {
  const p: string[] = []
  if (c.exposure) p.push(c.exposure >= 1 ? `${c.exposure} s` : `1/${Math.round(1 / c.exposure)} s`)
  if (c.fNumber) p.push(`f/${c.fNumber.toFixed(1)}`)
  if (c.iso) p.push(`ISO ${c.iso}`)
  if (c.focalMm) p.push(`${Math.round(c.focalMm)} mm`)
  return p.join(' · ')
}
