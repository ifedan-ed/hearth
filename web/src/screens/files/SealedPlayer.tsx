// Sound and video of an end-to-end folder, played as they download
// (crypt/stream.ts, playInFrame). The player is drawn into a frame whose
// page only the relay gives, because a service worker answers for pages
// under its own address alone.
import { useState } from 'react'
import { createPortal } from 'react-dom'
import { FRAME } from '../../crypt/stream'

type Props = { kind: 'video' | 'audio'; src: string; name: string; onError: () => void }

export function Player({ kind, src, name, onError }: Props) {
  return kind === 'video' ? <video src={src} controls autoPlay playsInline aria-label={name} onError={onError} />
    : <audio src={src} controls autoPlay aria-label={name} onError={onError} />
}

// onMissing: the frame's page is not the relay's (it was not in the way of
// the request after all), so nothing can play in it.
export function FramedPlayer({ onMissing, ...p }: Props & { onMissing: () => void }) {
  const [body, setBody] = useState<HTMLElement | null>(null)
  return (
    <>
      <iframe className="sealed-player" src={FRAME} title={p.name} allow="autoplay; fullscreen; picture-in-picture"
        onLoad={(e) => {
          const doc = e.currentTarget.contentDocument
          if (doc?.documentElement.dataset.relay === 'player') setBody(doc.body)
          else onMissing()
        }} />
      {body && createPortal(<Player {...p} />, body)}
    </>
  )
}
