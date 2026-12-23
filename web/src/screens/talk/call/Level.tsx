// The microphone's level bar: it moves when the microphone hears
// something. Drawn straight on the element, so listening costs no React
// work.
import { useEffect, useRef } from 'react'
import { listen } from './hear'
import './level.css'

export default function Level({ track }: { track?: MediaStreamTrack }) {
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const el = ref.current
    if (!el || !track) return
    let said = 0
    const show = (level: number) => {
      ;(el.firstElementChild as HTMLElement).style.transform = `scaleX(${level})`
      // In tenths, so a screen reader's tree is not rewritten each time.
      const tenth = Math.round(level * 10) * 10
      if (tenth !== said) el.setAttribute('aria-valuenow', String(said = tenth))
    }
    const stop = listen(track, show)
    return () => {
      stop()
      show(0)
    }
  }, [track])
  return <div ref={ref} className="mic-level" role="meter" aria-label="Microphone level" aria-valuemin={0} aria-valuemax={100} aria-valuenow={0}><span /></div>
}
