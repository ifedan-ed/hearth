// A list's place while other rows take the place of the ones on screen
// (place.ts, still): the row looked at stays where it stands, also when
// the new rows come before the old ones' own effects have run.
import { useState } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, test, vi } from 'vitest'
import { signature, usePlace } from './place'

const H = 50
let change = (_: number[]) => {}
let still = () => {}

function List() {
  const [ids, setIds] = useState([1, 2, 3, 4])
  const place = usePlace({ list: 'l', sig: signature(ids), ready: true, version: ids, locate: (id) => { const i = ids.indexOf(id); return i < 0 ? null : i * H }, focus: () => {} })
  change = setIds
  still = () => place.still(() => 3)
  return <p>{ids.join()}</p>
}

test('the row looked at stays, however late the effects run', async () => {
  let y = 100
  vi.stubGlobal('scrollY', y)
  vi.spyOn(window, 'scrollTo').mockImplementation(((o: ScrollToOptions) => { y = o.top!; vi.stubGlobal('scrollY', y) }) as typeof window.scrollTo)
  const at = document.createElement('div')
  const root = createRoot(at)
  root.render(<List />)
  await vi.waitFor(() => expect(at.textContent).toBe('1,2,3,4'))
  await new Promise((r) => setTimeout(r, 20))
  // The observer hears of rows as they are drawn, before their effects.
  const drawn = new MutationObserver(() => {
    if (at.textContent !== '9,1,2,3,4') return
    still()
    change([7, 8, 9, 1, 2, 3, 4])
  })
  drawn.observe(at, { subtree: true, childList: true, characterData: true })
  still()
  change([9, 1, 2, 3, 4])
  await vi.waitFor(() => expect(at.textContent).toBe('7,8,9,1,2,3,4'))
  await vi.waitFor(() => expect(y).toBe(250))
  drawn.disconnect()
  root.unmount()
})
