// Making a signature: drawn with a finger, pen or mouse; typed in one of
// three script faces; or a picture of one's signature, its paper
// background taken out. Each comes out as a PNG with a transparent
// background, cropped to the ink, which is all the server keeps.
//
// Used in a dialog (My signatures, the PDF workspace's Fill & Sign) and on
// the signer's page, so it brings its own styles (maker.css) and the
// shared segmented switch rather than leaning on a screen's stylesheet.
// It is one .stack whose last row is the .actions row: in a dialog on a
// phone that row is the sheet's sticky foot (ui/sheet.css).
import { useRef, useState, type PointerEvent } from 'react'
import '@fontsource/dancing-script/latin-400.css'
import '@fontsource/great-vibes/latin-400.css'
import '@fontsource/caveat/latin-400.css'
import '@fontsource/dancing-script/latin-ext-400.css'
import '@fontsource/great-vibes/latin-ext-400.css'
import '@fontsource/caveat/latin-ext-400.css'
import { Icon } from '../../ui/icons'
import { Button, ErrorText } from '../../ui/ui'
import '../../ui/shared.css'
import './maker.css'

export type Made = { png: string; source: 'drawn' | 'typed' | 'image' }

const faces = [
  { id: 'Dancing Script', label: 'Flowing' },
  { id: 'Great Vibes', label: 'Formal' },
  { id: 'Caveat', label: 'Handwritten' },
]

// INK is the colour signatures are drawn in: a dark blue, as a pen.
const INK = '#1b2a5c'

export function Maker({ initials, onMade, busy }: { initials?: boolean; onMade: (m: Made) => void; busy?: boolean }) {
  const [tab, setTab] = useState<'draw' | 'type' | 'upload'>('draw')
  return (
    <div className="stack sign-maker">
      <div className="segmented" role="tablist" aria-label="How to make it">
        {(['draw', 'type', 'upload'] as const).map((t) => (
          <button key={t} type="button" role="tab" aria-selected={tab === t} onClick={() => setTab(t)}>
            {{ draw: 'Draw', type: 'Type', upload: 'Upload' }[t]}
          </button>
        ))}
      </div>
      {tab === 'draw' && <Draw onMade={onMade} busy={busy} />}
      {tab === 'type' && <Type initials={initials} onMade={onMade} busy={busy} />}
      {tab === 'upload' && <Upload onMade={onMade} busy={busy} />}
    </div>
  )
}

// crop returns the canvas cut to its ink (with a small margin), as PNG.
function crop(c: HTMLCanvasElement): string | null {
  const ctx = c.getContext('2d')!
  const { data, width, height } = ctx.getImageData(0, 0, c.width, c.height)
  let x0 = width, y0 = height, x1 = -1, y1 = -1
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      if (data[(y * width + x) * 4 + 3] > 16) {
        if (x < x0) x0 = x
        if (x > x1) x1 = x
        if (y < y0) y0 = y
        if (y > y1) y1 = y
      }
    }
  }
  if (x1 < 0) return null
  const m = 6
  x0 = Math.max(0, x0 - m); y0 = Math.max(0, y0 - m); x1 = Math.min(width - 1, x1 + m); y1 = Math.min(height - 1, y1 + m)
  const out = document.createElement('canvas')
  out.width = Math.max(8, x1 - x0 + 1)
  out.height = Math.max(8, y1 - y0 + 1)
  out.getContext('2d')!.drawImage(c, x0, y0, out.width, out.height, 0, 0, out.width, out.height)
  return out.toDataURL('image/png')
}

function Draw({ onMade, busy }: { onMade: (m: Made) => void; busy?: boolean }) {
  const ref = useRef<HTMLCanvasElement>(null)
  const last = useRef<{ x: number; y: number } | null>(null)
  const [empty, setEmpty] = useState(true)
  // The canvas takes its drawing size from its box when drawing starts: in
  // a dialog that is still opening it has no size yet when mounted.
  const fit = (c: HTMLCanvasElement) => {
    const r = c.getBoundingClientRect()
    const w = Math.round(r.width * 2), h = Math.round(r.height * 2)
    if (empty && (c.width !== w || c.height !== h)) {
      c.width = w
      c.height = h
    }
  }
  const at = (e: PointerEvent<HTMLCanvasElement>) => {
    const r = e.currentTarget.getBoundingClientRect()
    return { x: ((e.clientX - r.left) / r.width) * e.currentTarget.width, y: ((e.clientY - r.top) / r.height) * e.currentTarget.height }
  }
  const down = (e: PointerEvent<HTMLCanvasElement>) => {
    fit(e.currentTarget)
    e.currentTarget.setPointerCapture(e.pointerId)
    last.current = at(e)
  }
  const move = (e: PointerEvent<HTMLCanvasElement>) => {
    if (!last.current) return
    const p = at(e)
    const ctx = e.currentTarget.getContext('2d')!
    ctx.strokeStyle = INK
    ctx.lineWidth = 5
    ctx.lineCap = 'round'
    ctx.lineJoin = 'round'
    ctx.beginPath()
    ctx.moveTo(last.current.x, last.current.y)
    ctx.lineTo(p.x, p.y)
    ctx.stroke()
    last.current = p
    setEmpty(false)
  }
  const clear = () => {
    const c = ref.current!
    c.getContext('2d')!.clearRect(0, 0, c.width, c.height)
    setEmpty(true)
  }
  return (
    <>
      <canvas ref={ref} className="sign-pad" aria-label="Draw your signature here" data-testid="sign-pad"
        onPointerDown={down} onPointerMove={move} onPointerUp={() => (last.current = null)} onPointerCancel={() => (last.current = null)} />
      <div className="actions">
        <Button onClick={clear} disabled={empty}>Clear</Button>
        <Button kind="primary" busy={busy} disabled={empty} onClick={() => {
          const png = crop(ref.current!)
          if (png) onMade({ png, source: 'drawn' })
        }}>Use this</Button>
      </div>
    </>
  )
}

function Type({ initials, onMade, busy }: { initials?: boolean; onMade: (m: Made) => void; busy?: boolean }) {
  const [text, setText] = useState('')
  const [face, setFace] = useState(faces[0].id)
  const [error, setError] = useState<unknown>(null)
  const make = async () => {
    try {
      await document.fonts.load(`96px "${face}"`, text)
      const c = document.createElement('canvas')
      const ctx = c.getContext('2d')!
      ctx.font = `96px "${face}"`
      const w = Math.ceil(ctx.measureText(text).width) + 60
      c.width = Math.min(2000, w)
      c.height = 180
      ctx.font = `96px "${face}"`
      ctx.fillStyle = INK
      ctx.textBaseline = 'middle'
      ctx.fillText(text, 30, 95, c.width - 60)
      const png = crop(c)
      if (png) onMade({ png, source: 'typed' })
    } catch (e) {
      setError(e)
    }
  }
  return (
    <>
      <label className="field">
        <span>{initials ? 'Your initials' : 'Your name'}</span>
        <input value={text} maxLength={initials ? 8 : 60} onChange={(e) => setText(e.target.value)} autoComplete="name" />
      </label>
      <div className="sign-faces" role="radiogroup" aria-label="Style">
        {faces.map((f) => (
          <button key={f.id} role="radio" aria-checked={face === f.id} className={'sign-face' + (face === f.id ? ' on' : '')}
            style={{ fontFamily: `"${f.id}"` }} onClick={() => setFace(f.id)} title={f.label}>
            {text || (initials ? 'AB' : 'Your name')}
          </button>
        ))}
      </div>
      <ErrorText error={error} />
      <div className="actions"><Button kind="primary" busy={busy} disabled={!text.trim()} onClick={() => void make()}>Use this</Button></div>
    </>
  )
}

// clean takes a photo or scan of a signature: scaled to at most 1200
// pixels wide, light (paper) pixels made transparent, the rest kept.
function clean(img: HTMLImageElement): string | null {
  const scale = Math.min(1, 1200 / img.naturalWidth, 600 / img.naturalHeight)
  const c = document.createElement('canvas')
  c.width = Math.max(8, Math.round(img.naturalWidth * scale))
  c.height = Math.max(8, Math.round(img.naturalHeight * scale))
  const ctx = c.getContext('2d')!
  ctx.drawImage(img, 0, 0, c.width, c.height)
  const d = ctx.getImageData(0, 0, c.width, c.height)
  for (let i = 0; i < d.data.length; i += 4) {
    const light = (d.data[i] + d.data[i + 1] + d.data[i + 2]) / 3
    if (light > 200) d.data[i + 3] = 0
    else if (light > 150) d.data[i + 3] = Math.round(d.data[i + 3] * (200 - light) / 50)
  }
  ctx.putImageData(d, 0, 0)
  return crop(c)
}

// Upload takes the picture through the app's own button (the file input
// itself is hidden: a browser's bare "Choose file" control is not ours).
function Upload({ onMade, busy }: { onMade: (m: Made) => void; busy?: boolean }) {
  const input = useRef<HTMLInputElement>(null)
  const [preview, setPreview] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const pick = (f: File | undefined) => {
    if (!f) return
    if (!/^image\/(png|jpeg|webp|gif)$/.test(f.type) || f.size > 15 * 1024 * 1024) {
      setError('A PNG, JPEG, WebP or GIF picture of at most 15 MB')
      return
    }
    const url = URL.createObjectURL(f)
    const img = new Image()
    img.onload = () => {
      const png = clean(img)
      URL.revokeObjectURL(url)
      if (png) {
        setPreview(png)
        setError(null)
      } else setError('No signature found in this picture')
    }
    img.onerror = () => setError('This picture cannot be read')
    img.src = url
  }
  return (
    <>
      <input ref={input} type="file" hidden accept="image/png,image/jpeg,image/webp,image/gif" aria-label="A photo or scan on white paper"
        onChange={(e) => { pick(e.target.files?.[0]); e.target.value = '' }} />
      {preview
        ? <img className="sign-preview" src={preview} alt="Your signature, background removed" />
        : <button type="button" className="sign-drop" onClick={() => input.current?.click()}><Icon name="upload" size={20} /><span>A photo or scan on white paper</span></button>}
      {error && <p className="error-text">{error}</p>}
      <div className="actions">
        {preview && <Button onClick={() => input.current?.click()}>Another picture</Button>}
        <Button kind="primary" busy={busy} disabled={!preview} onClick={() => preview && onMade({ png: preview, source: 'image' })}>Use this</Button>
      </div>
    </>
  )
}
