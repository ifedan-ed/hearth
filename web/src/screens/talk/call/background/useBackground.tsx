// What both places that choose a background share: what there is to choose
// from, the person's own picture, and what a choice does. Before a call the
// choices are small pictures (Background.tsx), in one entries of
// the camera's menu (InCall.tsx).
import { useRef, useState } from 'react'
import { choose, chosen, ownPicture, ROOMS, setOwn } from './choice'

export type Kind = { id?: string; name: string; url?: string }

export function useBackground(onChange: () => void) {
  // A new object each time: another picture of their own is drawn again.
  const [{ now }, setNow] = useState(() => ({ now: chosen() }))
  const [unread, setUnread] = useState(false)
  const file = useRef<HTMLInputElement>(null)
  const own = ownPicture()
  const settle = () => {
    setNow({ now: chosen() })
    onChange()
  }
  const take = async (picture?: File) => {
    setUnread(false)
    try {
      await setOwn(picture)
      settle()
    } catch {
      setUnread(true)
    }
  }
  const kinds: Kind[] = [{ name: 'None' }, { id: 'blur', name: 'Blur' }, ...ROOMS, ...(own ? [{ id: 'own', name: 'Your picture', url: own }] : [])]
  return {
    now, kinds, own: !!own,
    pick: (id?: string) => {
      choose(id)
      settle()
    },
    // The browser's own file window, behind a button of either place.
    input: <input ref={file} type="file" accept="image/*" hidden aria-label="Background picture" onChange={(e) => {
      const picture = e.target.files?.[0]
      e.target.value = ''
      if (picture) void take(picture)
    }} />,
    add: () => file.current?.click(),
    remove: () => void take(),
    problem: unread ? 'The picture could not be used. Choose another one.' : '',
  }
}
