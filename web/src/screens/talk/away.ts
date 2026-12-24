// Whether the person is at this tab, for their presence. Its own chunk,
// fetched a minute after Talk opens: nothing of it is needed for
// the first five minutes.
import { api } from '../../api/client'

// watchAway says "away" after five minutes with the tab hidden or no
// input, and "back" at the next sign of the person.
export function watchAway() {
  let away = false
  let timer: ReturnType<typeof setTimeout> | undefined
  const say = (v: boolean) => {
    if (away === v) return
    away = v
    void api('PUT', '/talk/presence', { away: v }).catch(() => {})
  }
  const active = () => {
    say(false)
    clearTimeout(timer)
    timer = setTimeout(() => say(true), 5 * 60_000)
  }
  for (const e of ['pointerdown', 'keydown', 'focus']) addEventListener(e, active, { passive: true })
  document.addEventListener('visibilitychange', () => (document.visibilityState === 'visible' ? active() : (clearTimeout(timer), (timer = setTimeout(() => say(true), 5 * 60_000)))))
  active()
}
